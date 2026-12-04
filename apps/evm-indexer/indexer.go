package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"math/big"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

type Indexer struct {
	cfg    Config
	store  *Store
	rpc    *RPCClient
	oracle *RefPriceOracle
	sse    *SSEHub
	http   *http.Client

	mu             sync.RWMutex
	tokens         map[string]TokenRecord
	pools          map[string]PoolRecord
	nonTokenAddrs  map[string]bool // negative cache so non-ERC20 contracts aren't eth_called repeatedly
	latestBlock    int64
	latestHash     string
	latestTimeMs   int64
	lastCursorSave time.Time

	wsConnected atomic.Bool
	backfilled  atomic.Bool
}

func NewIndexer(cfg Config, store *Store, rpc *RPCClient, oracle *RefPriceOracle, sse *SSEHub) *Indexer {
	return &Indexer{
		cfg:           cfg,
		store:         store,
		rpc:           rpc,
		oracle:        oracle,
		sse:           sse,
		http:          &http.Client{Timeout: 12 * time.Second},
		tokens:        make(map[string]TokenRecord),
		pools:         make(map[string]PoolRecord),
		nonTokenAddrs: make(map[string]bool),
	}
}

func (idx *Indexer) Health(ctx context.Context) IndexerHealth {
	st, _ := idx.store.GetState(ctx)
	toks, pools, trades := idx.store.Counts(ctx)
	ethPx, litPx := idx.oracle.Get()

	idx.mu.RLock()
	blk := idx.latestBlock
	hash := idx.latestHash
	blkTime := idx.latestTimeMs
	idx.mu.RUnlock()

	if st.LastBlockNumber > blk {
		blk = st.LastBlockNumber
		hash = st.LastBlockHash
		blkTime = st.LastBlockTime
	}

	wsUp := idx.wsConnected.Load()
	mode := "WSS_SUBSCRIPTION_LIVE"
	if !wsUp {
		mode = "RECONNECTING"
	}

	return IndexerHealth{
		Service:        "lighter-evm-indexer",
		ChainID:        idx.cfg.EvmChainID,
		Reachable:      wsUp || blk > 0,
		WSConnected:    wsUp,
		Backfilled:     st.Backfilled || idx.backfilled.Load(),
		LatestBlock:    blk,
		LatestHash:     hash,
		LastBlockTime:  blkTime,
		TokensCount:    toks,
		PoolsCount:     pools,
		TradesCount:    trades,
		EthRefPriceUsd: ethPx,
		LitRefPriceUsd: litPx,
		RPCURL:         idx.cfg.EvmRPCHTTP,
		WSURL:          idx.cfg.EvmRPCWS,
		ExplorerURL:    idx.cfg.EvmExplorerURL,
		FaucetURL:      idx.cfg.EvmFaucetURL,
		Mode:           mode,
	}
}

func (idx *Indexer) RefreshPricingFromOracle() {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if err := idx.store.RecomputeAllPricing(ctx, idx.oracle); err == nil {
		if list, err := idx.store.ListTokens(ctx, "", "liquidity"); err == nil {
			idx.sse.Publish("TOKENS_SNAPSHOT", list)
		}
	}
}

func (idx *Indexer) Start(ctx context.Context) {
	// Load cached tokens & pools from PostgreSQL into RAM
	if tm, err := idx.store.GetTokenMetaMap(ctx); err == nil {
		idx.mu.Lock()
		idx.tokens = tm
		idx.mu.Unlock()
	}
	if pm, err := idx.store.GetAllPoolsMap(ctx); err == nil {
		idx.mu.Lock()
		idx.pools = pm
		idx.mu.Unlock()
	}

	// Ensure base predeploy quote tokens always exist
	idx.ensureBaseTokens(ctx)

	st, err := idx.store.GetState(ctx)
	if err == nil {
		idx.mu.Lock()
		idx.latestBlock = st.LastBlockNumber
		idx.latestHash = st.LastBlockHash
		idx.latestTimeMs = st.LastBlockTime
		idx.mu.Unlock()
		if st.Backfilled {
			idx.backfilled.Store(true)
		}
	}

	// One-time historical backfill on fresh database (tokens, pools, past swaps, candles, traders, holders)
	if !idx.backfilled.Load() {
		log.Printf("[indexer] starting one-time historical backfill from %s", idx.cfg.EvmExplorerURL)
		if err := idx.runInitialBackfill(ctx); err != nil {
			log.Printf("[indexer] backfill warning: %v", err)
		}
	}

	// Start continuous WebSocket subscription loop (zero HTTP polling!)
	go idx.wsLoop(ctx)
}

func (idx *Indexer) ensureBaseTokens(ctx context.Context) {
	bases := []struct {
		addr string
		sym  string
		name string
		dec  int
	}{
		{idx.cfg.WUSDCAddress, "wUSDC", "Bridged USDC", 6},
		{idx.cfg.WETHAddress, "WETH", "Wrapped Ether", 18},
		{idx.cfg.LITEvmAddress, "LIT", "Lighter", 18},
	}
	for _, b := range bases {
		if !isEvmAddress(b.addr) {
			continue
		}
		meta, err := idx.rpc.FetchERC20Meta(ctx, b.addr)
		rec := TokenRecord{
			Address:      b.addr,
			Symbol:       b.sym,
			Name:         b.name,
			Decimals:     b.dec,
			IsQuoteAsset: true,
		}
		if err == nil && meta != nil {
			rec.Symbol = meta.Symbol
			rec.Name = meta.Name
			rec.Decimals = meta.Decimals
			rec.TotalSupplyRaw = meta.TotalSupplyRaw
			rec.TotalSupply = bigIntToFloat(meta.TotalSupplyRaw, meta.Decimals)
		}
		_ = idx.store.UpsertToken(ctx, rec)
		idx.mu.Lock()
		idx.tokens[b.addr] = rec
		idx.mu.Unlock()
	}
}

// --- One-Time Blockscout Historical Backfill ---

type bsTokenItem struct {
	AddressHash  string `json:"address_hash"`
	Address      string `json:"address"`
	Symbol       string `json:"symbol"`
	Name         string `json:"name"`
	Decimals     string `json:"decimals"`
	TotalSupply  string `json:"total_supply"`
	HoldersCount string `json:"holders_count"`
}

type bsLogItem struct {
	Address struct {
		Hash string `json:"hash"`
	} `json:"address"`
	BlockNumber int64     `json:"block_number"`
	BlockHash   string    `json:"block_hash"`
	Data        string    `json:"data"`
	Index       int       `json:"index"`
	Topics      []*string `json:"topics"`
	TxHash      string    `json:"transaction_hash"`
}

func (idx *Indexer) fetchBlockscoutJSON(ctx context.Context, rawURL string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "LightFun-EvmIndexer/1.0")
	resp, err := idx.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("blockscout HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(dst)
}

func appendPageParams(baseURL string, next map[string]any) string {
	if len(next) == 0 {
		return ""
	}
	u, err := url.Parse(baseURL)
	if err != nil {
		return ""
	}
	q := u.Query()
	for k, v := range next {
		q.Set(k, fmt.Sprint(v))
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func (idx *Indexer) runInitialBackfill(ctx context.Context) error {
	base := idx.cfg.EvmExplorerURL
	if base == "" {
		return nil
	}

	// 1. Fetch ALL pages of ERC-20 tokens from Blockscout
	var allItems []bsTokenItem
	pageURL := base + "/api/v2/tokens?type=ERC-20"
	for page := 0; page < 20 && pageURL != ""; page++ {
		var resp struct {
			Items          []bsTokenItem  `json:"items"`
			NextPageParams map[string]any `json:"next_page_params"`
		}
		if err := idx.fetchBlockscoutJSON(ctx, pageURL, &resp); err != nil {
			log.Printf("[backfill] tokens page %d error: %v", page, err)
			break
		}
		allItems = append(allItems, resp.Items...)
		pageURL = appendPageParams(base+"/api/v2/tokens?type=ERC-20", resp.NextPageParams)
	}

	// 2. Partition into regular ERC-20 tokens vs DEX LP pools (e.g. UNI-V2)
	poolAddrs := make([]string, 0)
	regularTokens := make([]TokenRecord, 0, len(allItems))
	for _, it := range allItems {
		addr := strings.ToLower(strings.TrimSpace(it.AddressHash))
		if addr == "" {
			addr = strings.ToLower(strings.TrimSpace(it.Address))
		}
		if !isEvmAddress(addr) {
			continue
		}
		sym := strings.TrimSpace(it.Symbol)
		if strings.EqualFold(sym, "UNI-V2") || strings.EqualFold(sym, "SLP") || strings.EqualFold(sym, "CAKE-LP") {
			poolAddrs = append(poolAddrs, addr)
			continue
		}
		dec, err := strconv.Atoi(strings.TrimSpace(it.Decimals))
		if err != nil || dec < 0 || dec > 36 {
			dec = 18
		}
		supRaw, _ := new(big.Int).SetString(strings.TrimSpace(it.TotalSupply), 10)
		if supRaw == nil {
			supRaw = big.NewInt(0)
		}
		name := strings.TrimSpace(it.Name)
		if name == "" {
			name = sym
		}
		rec := TokenRecord{
			Address:        addr,
			Symbol:         sym,
			Name:           name,
			Decimals:       dec,
			TotalSupplyRaw: supRaw,
			TotalSupply:    bigIntToFloat(supRaw, dec),
			IsQuoteAsset:   idx.oracle.IsBaseQuote(addr),
		}
		_ = idx.store.UpsertToken(ctx, rec)
		idx.mu.Lock()
		idx.tokens[addr] = rec
		idx.mu.Unlock()
		regularTokens = append(regularTokens, rec)
	}

	// 3. Introspect every discovered pool via eth_call (token0, token1, reserves, factory)
	discoveredPools := make([]PoolRecord, 0, len(poolAddrs))
	poolSet := make(map[string]bool, len(poolAddrs))
	for _, pAddr := range poolAddrs {
		pRec, ok := idx.ensurePool(ctx, pAddr, 0)
		if ok {
			discoveredPools = append(discoveredPools, pRec)
			poolSet[pAddr] = true
		}
	}

	// Compute initial USD prices from current pool reserves before replaying historical swaps
	_ = idx.store.RecomputeAllPricing(ctx, idx.oracle)

	// Sort pools so base-quoted pools (WETH/TKA) replay BEFORE hop-2 pools (TKB/TKA)
	sort.Slice(discoveredPools, func(i, j int) bool {
		pi := max(idx.oracle.QuotePriority(discoveredPools[i].Token0), idx.oracle.QuotePriority(discoveredPools[i].Token1))
		pj := max(idx.oracle.QuotePriority(discoveredPools[j].Token0), idx.oracle.QuotePriority(discoveredPools[j].Token1))
		return pi > pj
	})

	// 4. Backfill historical Swap logs for every pool from Blockscout (chronological order!)
	totalSwaps := 0
	for _, p := range discoveredPools {
		var logs []bsLogItem
		lURL := fmt.Sprintf("%s/api/v2/addresses/%s/logs", base, toEIP55(p.Address))
		for page := 0; page < 15 && lURL != ""; page++ {
			var resp struct {
				Items          []bsLogItem    `json:"items"`
				NextPageParams map[string]any `json:"next_page_params"`
			}
			if err := idx.fetchBlockscoutJSON(ctx, lURL, &resp); err != nil {
				break
			}
			logs = append(logs, resp.Items...)
			lURL = appendPageParams(fmt.Sprintf("%s/api/v2/addresses/%s/logs", base, toEIP55(p.Address)), resp.NextPageParams)
		}
		// Sort oldest-first so moving-average cost basis and candles build in exact chronological order
		sort.Slice(logs, func(i, j int) bool {
			if logs[i].BlockNumber != logs[j].BlockNumber {
				return logs[i].BlockNumber < logs[j].BlockNumber
			}
			return logs[i].Index < logs[j].Index
		})

		for _, lg := range logs {
			topics := make([]string, 0, len(lg.Topics))
			for _, t := range lg.Topics {
				if t != nil && strings.TrimSpace(*t) != "" {
					topics = append(topics, strings.ToLower(strings.TrimSpace(*t)))
				}
			}
			if len(topics) == 0 {
				continue
			}
			if topics[0] != TopicUniV2Swap && topics[0] != TopicUniV3Swap {
				continue
			}
			rpcLog := RPCLog{
				Address:     p.Address,
				Topics:      topics,
				Data:        lg.Data,
				BlockNumber: fmt.Sprintf("0x%x", lg.BlockNumber),
				BlockHash:   lg.BlockHash,
				TxHash:      lg.TxHash,
				LogIndex:    fmt.Sprintf("0x%x", lg.Index),
			}
			if idx.handleLog(ctx, rpcLog, true) {
				totalSwaps++
			}
		}
	}

	// 5. Backfill exact current holders per token from Blockscout (zero raw Transfer archive!)
	for _, tok := range regularTokens {
		hURL := fmt.Sprintf("%s/api/v2/tokens/%s/holders", base, toEIP55(tok.Address))
		for page := 0; page < 4 && hURL != ""; page++ {
			var resp struct {
				Items []struct {
					Address struct {
						Hash string `json:"hash"`
					} `json:"address"`
					Value string `json:"value"`
				} `json:"items"`
				NextPageParams map[string]any `json:"next_page_params"`
			}
			if err := idx.fetchBlockscoutJSON(ctx, hURL, &resp); err != nil {
				break
			}
			for _, h := range resp.Items {
				holdAddr := strings.ToLower(strings.TrimSpace(h.Address.Hash))
				balRaw, _ := new(big.Int).SetString(strings.TrimSpace(h.Value), 10)
				if isEvmAddress(holdAddr) && balRaw != nil && balRaw.Sign() > 0 {
					_ = idx.store.UpsertHolderSnapshot(ctx, tok.Address, holdAddr, balRaw, tok.Decimals, poolSet[holdAddr])
				}
			}
			hURL = appendPageParams(fmt.Sprintf("%s/api/v2/tokens/%s/holders", base, toEIP55(tok.Address)), resp.NextPageParams)
		}
		_ = idx.store.RefreshTokenHolderStats(ctx, tok.Address)
	}

	// 6. Final pricing & 24h rollups + stamp durable cursor at current chain head
	_ = idx.store.RecomputeAllPricing(ctx, idx.oracle)

	headNum, err := idx.rpc.BlockNumber(ctx)
	headHash := ""
	headTime := time.Now().UnixMilli()
	if err == nil && headNum > 0 {
		if hdr, herr := idx.rpc.BlockHeader(ctx, headNum); herr == nil && hdr != nil {
			headHash = hdr.Hash
			if ts, terr := parseHexInt64(hdr.Timestamp); terr == nil && ts > 0 {
				headTime = ts * 1000
			}
		}
	}

	if err := idx.store.SetBackfilled(ctx, headNum, headHash, headTime); err != nil {
		return err
	}
	idx.mu.Lock()
	idx.latestBlock = headNum
	idx.latestHash = headHash
	idx.latestTimeMs = headTime
	idx.lastCursorSave = time.Now()
	idx.mu.Unlock()
	idx.backfilled.Store(true)

	log.Printf("[backfill] complete: %d tokens, %d pools, %d historical swaps indexed; cursor at block #%d",
		len(regularTokens), len(discoveredPools), totalSwaps, headNum)
	return nil
}

// --- Pure WebSocket Live Subscription Loop (Zero Polling!) ---

func (idx *Indexer) wsLoop(ctx context.Context) {
	backoff := 2 * time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		// Before opening/resuming live WS, seamlessly catch up any missed blocks from durable cursor
		idx.catchUpGap(ctx)

		err := idx.runWSSession(ctx)
		idx.wsConnected.Store(false)
		if err != nil && ctx.Err() == nil {
			log.Printf("[ws] disconnected (%v), reconnecting in %s", err, backoff)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
			if backoff < 30*time.Second {
				backoff *= 2
			}
		}
	}
}

func (idx *Indexer) catchUpGap(ctx context.Context) {
	st, err := idx.store.GetState(ctx)
	if err != nil || st.LastBlockNumber <= 0 {
		return
	}
	head, err := idx.rpc.BlockNumber(ctx)
	if err != nil || head <= st.LastBlockNumber {
		return
	}
	gap := head - st.LastBlockNumber
	if gap > 20_000 {
		log.Printf("[recovery] large gap (%d blocks), clamping catch-up to latest 5000 blocks", gap)
		st.LastBlockNumber = head - 5000
	}
	log.Printf("[recovery] catching up %d missed blocks (#%d -> #%d) via filtered eth_getLogs",
		head-st.LastBlockNumber, st.LastBlockNumber+1, head)

	step := idx.cfg.MaxLogRange
	if step <= 0 || step > 950 {
		step = 950
	}
	anyChanged := false
	for from := st.LastBlockNumber + 1; from <= head; from += step {
		if ctx.Err() != nil {
			return
		}
		to := from + step - 1
		if to > head {
			to = head
		}
		logs, err := idx.rpc.GetLogs(ctx, from, to, AllTrackedTopics)
		if err != nil {
			log.Printf("[recovery] eth_getLogs %d..%d err: %v", from, to, err)
			return
		}
		for _, lg := range logs {
			if idx.handleLog(ctx, lg, false) {
				anyChanged = true
			}
		}
		_, _ = idx.store.AdvanceCursor(ctx, to, "", "", time.Now().UnixMilli())
	}
	if anyChanged {
		_ = idx.store.RecomputeAllPricing(ctx, idx.oracle)
	}
}

func (idx *Indexer) runWSSession(ctx context.Context) error {
	dialer := websocket.Dialer{HandshakeTimeout: 10 * time.Second}
	conn, _, err := dialer.DialContext(ctx, idx.cfg.EvmRPCWS, nil)
	if err != nil {
		return err
	}
	defer conn.Close()

	// Subscribe #1: newHeads (for live block cursor, exact timestamps, and reorg parentHash detection)
	if err := conn.WriteJSON(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "eth_subscribe",
		"params":  []any{"newHeads"},
	}); err != nil {
		return err
	}
	// Subscribe #2: filtered logs (ONLY DEX + ERC-20 events; empty blocks send zero log traffic!)
	if err := conn.WriteJSON(map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "eth_subscribe",
		"params": []any{"logs", map[string]any{
			"topics": []any{AllTrackedTopics},
		}},
	}); err != nil {
		return err
	}

	var headsSubID, logsSubID string
	idx.wsConnected.Store(true)
	log.Printf("[ws] subscribed to %s (newHeads + filtered DEX/ERC20 logs)", idx.cfg.EvmRPCWS)

	// Keepalive ping goroutine
	pingDone := make(chan struct{})
	defer close(pingDone)
	var writeMu sync.Mutex
	go func() {
		t := time.NewTicker(25 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-pingDone:
				return
			case <-ctx.Done():
				return
			case <-t.C:
				writeMu.Lock()
				_ = conn.WriteControl(websocket.PingMessage, []byte("ping"), time.Now().Add(5*time.Second))
				writeMu.Unlock()
			}
		}
	}()

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		_ = conn.SetReadDeadline(time.Now().Add(45 * time.Second))
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return err
		}

		var env struct {
			ID     int             `json:"id"`
			Result string          `json:"result"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(raw, &env) != nil {
			continue
		}

		if env.ID == 1 && env.Result != "" {
			headsSubID = env.Result
			continue
		}
		if env.ID == 2 && env.Result != "" {
			logsSubID = env.Result
			continue
		}
		if env.Method != "eth_subscription" || len(env.Params) == 0 {
			continue
		}

		var sub struct {
			Subscription string          `json:"subscription"`
			Result       json.RawMessage `json:"result"`
		}
		if json.Unmarshal(env.Params, &sub) != nil {
			continue
		}

		switch sub.Subscription {
		case headsSubID:
			var hdr RPCBlockHeader
			if json.Unmarshal(sub.Result, &hdr) == nil {
				idx.handleNewHead(ctx, hdr)
			}
		case logsSubID:
			var lg RPCLog
			if json.Unmarshal(sub.Result, &lg) == nil {
				if idx.handleLog(ctx, lg, false) {
					_ = idx.store.RecomputeAllPricing(ctx, idx.oracle)
					if blk, err := parseHexInt64(lg.BlockNumber); err == nil && blk > 0 {
						_, _ = idx.store.AdvanceCursor(ctx, blk, lg.BlockHash, "", idx.rpc.BlockTimestampMs(ctx, blk))
						idx.mu.Lock()
						idx.lastCursorSave = time.Now()
						idx.mu.Unlock()
					}
					if list, err := idx.store.ListTokens(ctx, "", "liquidity"); err == nil {
						idx.sse.Publish("TOKENS_SNAPSHOT", list)
					}
				}
			}
		}
	}
}

func (idx *Indexer) handleNewHead(ctx context.Context, hdr RPCBlockHeader) {
	blkNum, err := parseHexInt64(hdr.Number)
	if err != nil || blkNum <= 0 {
		return
	}
	tsSec, _ := parseHexInt64(hdr.Timestamp)
	tsMs := tsSec * 1000
	if tsMs <= 0 {
		tsMs = time.Now().UnixMilli()
	}
	idx.rpc.RememberBlockTime(blkNum, tsMs)

	idx.mu.Lock()
	prevNum := idx.latestBlock
	prevHash := idx.latestHash
	shouldFlushCursor := time.Since(idx.lastCursorSave) >= 15*time.Second
	idx.latestBlock = blkNum
	idx.latestHash = strings.ToLower(hdr.Hash)
	idx.latestTimeMs = tsMs
	if shouldFlushCursor {
		idx.lastCursorSave = time.Now()
	}
	idx.mu.Unlock()

	// Detect shallow reorg in RAM immediately without saving empty blocks
	if prevNum == blkNum-1 && prevHash != "" && hdr.ParentHash != "" && !strings.EqualFold(prevHash, hdr.ParentHash) {
		log.Printf("[reorg] detected parent mismatch at block #%d (expected %s, got %s)", blkNum, prevHash, hdr.ParentHash)
		shouldFlushCursor = true
	}

	if shouldFlushCursor {
		// Only updates the single cursor row + bounded 128-header ring; never stores empty blocks!
		_, _ = idx.store.AdvanceCursor(ctx, blkNum, hdr.Hash, hdr.ParentHash, tsMs)
	}

	idx.sse.Publish("HEAD", map[string]any{
		"blockNumber": blkNum,
		"blockHash":   strings.ToLower(hdr.Hash),
		"timestamp":   tsMs,
	})
}

// --- Canonical Event Processor (Shared by Backfill, Recovery, and Hot WS!) ---

func (idx *Indexer) handleLog(ctx context.Context, lg RPCLog, isBackfill bool) bool {
	if lg.Removed || len(lg.Topics) == 0 {
		return false
	}
	topic0 := strings.ToLower(lg.Topics[0])
	addr := strings.ToLower(strings.TrimSpace(lg.Address))
	blkNum, _ := parseHexInt64(lg.BlockNumber)
	logIdx64, _ := parseHexInt64(lg.LogIndex)
	logIdx := int(logIdx64)

	switch topic0 {
	case TopicUniV2Pair:
		_, _, pair, ok := DecodeUniV2PairCreated(lg.Topics, lg.Data)
		if !ok || !isEvmAddress(pair) {
			return false
		}
		_, created := idx.ensurePool(ctx, pair, blkNum)
		return created

	case TopicUniV3Pool:
		_, _, pool, _, ok := DecodeUniV3PoolCreated(lg.Topics, lg.Data)
		if !ok || !isEvmAddress(pool) {
			return false
		}
		_, created := idx.ensurePool(ctx, pool, blkNum)
		return created

	case TopicUniV2Sync:
		pool, ok := idx.ensurePool(ctx, addr, blkNum)
		if !ok {
			return false
		}
		r0Raw, r1Raw, ok := DecodeUniV2Sync(lg.Data)
		if !ok {
			return false
		}
		t0, _ := idx.ensureToken(ctx, pool.Token0, blkNum)
		t1, _ := idx.ensureToken(ctx, pool.Token1, blkNum)
		r0 := bigIntToFloat(r0Raw, t0.Decimals)
		r1 := bigIntToFloat(r1Raw, t1.Decimals)
		_ = idx.store.UpdatePoolReservesV2(ctx, pool.Address, r0Raw, r1Raw, r0, r1)
		idx.mu.Lock()
		pCopy := idx.pools[pool.Address]
		pCopy.Reserve0 = r0
		pCopy.Reserve1 = r1
		idx.pools[pool.Address] = pCopy
		idx.mu.Unlock()
		return true

	case TopicUniV2Swap:
		return idx.handleUniV2Swap(ctx, lg, addr, blkNum, logIdx, isBackfill)

	case TopicUniV3Swap:
		return idx.handleUniV3Swap(ctx, lg, addr, blkNum, logIdx, isBackfill)

	case TopicTransfer:
		if isBackfill {
			return false
		}
		tr, ok := DecodeERC20Transfer(lg.Topics, lg.Data)
		if !ok || tr.Value == nil || tr.Value.Sign() <= 0 {
			return false
		}
		// Skip known LP pool tokens (we don't list UNI-V2 LP receipts as tradable tokens)
		idx.mu.RLock()
		_, isPoolAddr := idx.pools[addr]
		idx.mu.RUnlock()
		if isPoolAddr {
			return false
		}
		tok, ok := idx.ensureToken(ctx, addr, blkNum)
		if !ok {
			return false
		}
		tsMs := idx.rpc.BlockTimestampMs(ctx, blkNum)
		knownPools := idx.poolSetSnapshot()
		if err := idx.store.ApplyTransfer(ctx, tok.Address, tr.From, tr.To, tr.Value, tok.Decimals, tsMs, knownPools); err != nil {
			return false
		}
		return true
	}

	return false
}

func (idx *Indexer) handleUniV2Swap(ctx context.Context, lg RPCLog, poolAddr string, blkNum int64, logIdx int, isBackfill bool) bool {
	pool, ok := idx.ensurePool(ctx, poolAddr, blkNum)
	if !ok {
		return false
	}
	sw, ok := DecodeUniV2Swap(lg.Topics, lg.Data)
	if !ok {
		return false
	}
	t0, ok0 := idx.ensureToken(ctx, pool.Token0, blkNum)
	t1, ok1 := idx.ensureToken(ctx, pool.Token1, blkNum)
	if !ok0 || !ok1 {
		return false
	}

	// Net flows: >0 means token went INTO pool, <0 means token came OUT of pool
	a0In := bigIntToFloat(sw.Amount0In, t0.Decimals)
	a0Out := bigIntToFloat(sw.Amount0Out, t0.Decimals)
	a1In := bigIntToFloat(sw.Amount1In, t1.Decimals)
	a1Out := bigIntToFloat(sw.Amount1Out, t1.Decimals)

	net0 := a0In - a0Out
	net1 := a1In - a1Out
	if math.Abs(net0) <= 0 || math.Abs(net1) <= 0 {
		return false
	}

	// Determine base (traded token) vs quote token
	baseTok, quoteTok, baseIsToken0 := idx.chooseBaseQuote(ctx, t0, t1)
	var amtBase, amtQuote float64
	var side string
	if baseIsToken0 {
		amtBase = math.Abs(net0)
		amtQuote = math.Abs(net1)
		// If user sent quote INTO pool (net1 > 0) and received base OUT (net0 < 0) => BUY
		if net0 < 0 {
			side = "BUY"
		} else {
			side = "SELL"
		}
	} else {
		amtBase = math.Abs(net1)
		amtQuote = math.Abs(net0)
		if net1 < 0 {
			side = "BUY"
		} else {
			side = "SELL"
		}
	}

	quoteUsd := idx.resolveQuoteUSD(ctx, quoteTok.Address)
	priceQuote := amtQuote / amtBase
	priceUsd := priceQuote * quoteUsd
	amtUsd := amtQuote * quoteUsd
	if priceUsd <= 0 {
		return false
	}

	trader := idx.rpc.TxFrom(ctx, lg.TxHash)
	if !isEvmAddress(trader) {
		trader = sw.To
		if !isEvmAddress(trader) {
			trader = sw.Sender
		}
	}
	tsMs := idx.rpc.BlockTimestampMs(ctx, blkNum)

	tr := TradeInput{
		TxHash:       lg.TxHash,
		LogIndex:     logIdx,
		BlockNumber:  blkNum,
		TimestampMs:  tsMs,
		PoolAddress:  pool.Address,
		TokenAddress: baseTok.Address,
		QuoteAddress: quoteTok.Address,
		QuoteSymbol:  quoteTok.Symbol,
		Side:         side,
		Trader:       trader,
		AmountToken:  amtBase,
		AmountQuote:  amtQuote,
		AmountUsd:    amtUsd,
		PriceUsd:     priceUsd,
		PriceQuote:   priceQuote,
	}
	inserted, err := idx.store.ApplyTrade(ctx, tr)
	if err != nil || !inserted {
		return false
	}

	if !isBackfill {
		idx.sse.Publish("TRADE", TradeView{
			ID:           fmt.Sprintf("%s:%d", strings.ToLower(tr.TxHash), tr.LogIndex),
			TxHash:       strings.ToLower(tr.TxHash),
			LogIndex:     tr.LogIndex,
			BlockNumber:  tr.BlockNumber,
			Timestamp:    tr.TimestampMs,
			PoolAddress:  toEIP55(tr.PoolAddress),
			TokenAddress: toEIP55(tr.TokenAddress),
			QuoteSymbol:  tr.QuoteSymbol,
			Side:         tr.Side,
			Trader:       toEIP55(tr.Trader),
			AmountToken:  tr.AmountToken,
			AmountQuote:  tr.AmountQuote,
			AmountUsd:    tr.AmountUsd,
			PriceUsd:     tr.PriceUsd,
			PriceQuote:   tr.PriceQuote,
			ExplorerURL:  idx.cfg.EvmExplorerURL + "/tx/" + strings.ToLower(tr.TxHash),
		})
	}
	return true
}

func (idx *Indexer) handleUniV3Swap(ctx context.Context, lg RPCLog, poolAddr string, blkNum int64, logIdx int, isBackfill bool) bool {
	pool, ok := idx.ensurePool(ctx, poolAddr, blkNum)
	if !ok {
		return false
	}
	sw, ok := DecodeUniV3Swap(lg.Topics, lg.Data)
	if !ok {
		return false
	}
	t0, ok0 := idx.ensureToken(ctx, pool.Token0, blkNum)
	t1, ok1 := idx.ensureToken(ctx, pool.Token1, blkNum)
	if !ok0 || !ok1 {
		return false
	}

	// Update V3 pool sqrtPriceX96, tick, liquidity & live ERC-20 pool balances
	if !isBackfill {
		r0Raw := idx.rpc.BalanceOf(ctx, t0.Address, pool.Address)
		r1Raw := idx.rpc.BalanceOf(ctx, t1.Address, pool.Address)
		_ = idx.store.UpdatePoolStateV3(ctx, pool.Address, sw.SqrtPriceX96, sw.Tick, sw.Liquidity,
			r0Raw, r1Raw, bigIntToFloat(r0Raw, t0.Decimals), bigIntToFloat(r1Raw, t1.Decimals))
	}

	// UniV3 sign convention: >0 means pool RECEIVED token (trader paid), <0 means pool SENT token (trader bought)
	amt0 := bigIntToFloat(new(big.Int).Abs(sw.Amount0), t0.Decimals)
	amt1 := bigIntToFloat(new(big.Int).Abs(sw.Amount1), t1.Decimals)
	if amt0 <= 0 || amt1 <= 0 {
		return false
	}

	baseTok, quoteTok, baseIsToken0 := idx.chooseBaseQuote(ctx, t0, t1)
	var amtBase, amtQuote float64
	var side string
	if baseIsToken0 {
		amtBase, amtQuote = amt0, amt1
		if sw.Amount0.Sign() < 0 {
			side = "BUY"
		} else {
			side = "SELL"
		}
	} else {
		amtBase, amtQuote = amt1, amt0
		if sw.Amount1.Sign() < 0 {
			side = "BUY"
		} else {
			side = "SELL"
		}
	}

	quoteUsd := idx.resolveQuoteUSD(ctx, quoteTok.Address)
	priceQuote := amtQuote / amtBase
	priceUsd := priceQuote * quoteUsd
	amtUsd := amtQuote * quoteUsd
	if priceUsd <= 0 {
		return false
	}

	trader := idx.rpc.TxFrom(ctx, lg.TxHash)
	if !isEvmAddress(trader) {
		trader = sw.Recipient
	}
	tsMs := idx.rpc.BlockTimestampMs(ctx, blkNum)

	tr := TradeInput{
		TxHash:       lg.TxHash,
		LogIndex:     logIdx,
		BlockNumber:  blkNum,
		TimestampMs:  tsMs,
		PoolAddress:  pool.Address,
		TokenAddress: baseTok.Address,
		QuoteAddress: quoteTok.Address,
		QuoteSymbol:  quoteTok.Symbol,
		Side:         side,
		Trader:       trader,
		AmountToken:  amtBase,
		AmountQuote:  amtQuote,
		AmountUsd:    amtUsd,
		PriceUsd:     priceUsd,
		PriceQuote:   priceQuote,
	}
	inserted, err := idx.store.ApplyTrade(ctx, tr)
	if err != nil || !inserted {
		return false
	}
	if !isBackfill {
		idx.sse.Publish("TRADE", TradeView{
			ID:           fmt.Sprintf("%s:%d", strings.ToLower(tr.TxHash), tr.LogIndex),
			TxHash:       strings.ToLower(tr.TxHash),
			LogIndex:     tr.LogIndex,
			BlockNumber:  tr.BlockNumber,
			Timestamp:    tr.TimestampMs,
			PoolAddress:  toEIP55(tr.PoolAddress),
			TokenAddress: toEIP55(tr.TokenAddress),
			QuoteSymbol:  tr.QuoteSymbol,
			Side:         tr.Side,
			Trader:       toEIP55(tr.Trader),
			AmountToken:  tr.AmountToken,
			AmountQuote:  tr.AmountQuote,
			AmountUsd:    tr.AmountUsd,
			PriceUsd:     tr.PriceUsd,
			PriceQuote:   tr.PriceQuote,
			ExplorerURL:  idx.cfg.EvmExplorerURL + "/tx/" + strings.ToLower(tr.TxHash),
		})
	}
	return true
}

func (idx *Indexer) chooseBaseQuote(ctx context.Context, t0, t1 TokenRecord) (base, quote TokenRecord, baseIsToken0 bool) {
	p0 := idx.oracle.QuotePriority(t0.Address)
	p1 := idx.oracle.QuotePriority(t1.Address)
	if p1 > p0 {
		return t0, t1, true
	}
	if p0 > p1 {
		return t1, t0, false
	}
	// Neither is a direct base quote (e.g. TKB/TKA): pick whichever token already has a known USD price from another pool!
	u0 := idx.resolveQuoteUSD(ctx, t0.Address)
	u1 := idx.resolveQuoteUSD(ctx, t1.Address)
	if u1 > 0 && u0 <= 0 {
		return t0, t1, true
	}
	if u0 > 0 && u1 <= 0 {
		return t1, t0, false
	}
	// Fallback deterministic tie-breaker: token0 is base, token1 is quote
	return t0, t1, true
}

func (idx *Indexer) resolveQuoteUSD(ctx context.Context, addr string) float64 {
	if px, ok := idx.oracle.BaseAssetUSD(addr); ok {
		return px
	}
	var pxPtr *float64
	_ = idx.store.pool.QueryRow(ctx, `SELECT price_usd FROM evm_tokens WHERE address = $1`, strings.ToLower(addr)).Scan(&pxPtr)
	if pxPtr != nil && *pxPtr > 0 {
		return *pxPtr
	}
	return 0
}

func (idx *Indexer) ensureToken(ctx context.Context, addr string, blkNum int64) (TokenRecord, bool) {
	low := strings.ToLower(strings.TrimSpace(addr))
	if !isEvmAddress(low) || low == ZeroAddress {
		return TokenRecord{}, false
	}
	idx.mu.RLock()
	if t, ok := idx.tokens[low]; ok {
		idx.mu.RUnlock()
		return t, true
	}
	if idx.nonTokenAddrs[low] {
		idx.mu.RUnlock()
		return TokenRecord{}, false
	}
	idx.mu.RUnlock()

	meta, err := idx.rpc.FetchERC20Meta(ctx, low)
	if err != nil || meta == nil {
		idx.mu.Lock()
		idx.nonTokenAddrs[low] = true
		idx.mu.Unlock()
		return TokenRecord{}, false
	}
	// Never register raw AMM LP tokens as regular tokens
	if strings.EqualFold(meta.Symbol, "UNI-V2") || strings.EqualFold(meta.Symbol, "SLP") || strings.EqualFold(meta.Symbol, "CAKE-LP") {
		idx.mu.Lock()
		idx.nonTokenAddrs[low] = true
		idx.mu.Unlock()
		return TokenRecord{}, false
	}
	rec := TokenRecord{
		Address:        low,
		Symbol:         meta.Symbol,
		Name:           meta.Name,
		Decimals:       meta.Decimals,
		TotalSupplyRaw: meta.TotalSupplyRaw,
		TotalSupply:    bigIntToFloat(meta.TotalSupplyRaw, meta.Decimals),
		IsQuoteAsset:   idx.oracle.IsBaseQuote(low),
		CreatedBlock:   blkNum,
		CreatedAt:      time.Now().UnixMilli(),
	}
	if err := idx.store.UpsertToken(ctx, rec); err != nil {
		return TokenRecord{}, false
	}
	idx.mu.Lock()
	idx.tokens[low] = rec
	idx.mu.Unlock()
	return rec, true
}

func (idx *Indexer) ensurePool(ctx context.Context, addr string, blkNum int64) (PoolRecord, bool) {
	low := strings.ToLower(strings.TrimSpace(addr))
	if !isEvmAddress(low) || low == ZeroAddress {
		return PoolRecord{}, false
	}
	idx.mu.RLock()
	if p, ok := idx.pools[low]; ok {
		idx.mu.RUnlock()
		return p, true
	}
	idx.mu.RUnlock()

	info, err := idx.rpc.IntrospectPool(ctx, low)
	if err != nil || info == nil {
		return PoolRecord{}, false
	}
	t0, ok0 := idx.ensureToken(ctx, info.Token0, blkNum)
	t1, ok1 := idx.ensureToken(ctx, info.Token1, blkNum)
	if !ok0 || !ok1 {
		return PoolRecord{}, false
	}
	sqrtStr := ""
	if info.SqrtPriceX96 != nil && info.SqrtPriceX96.Sign() > 0 {
		sqrtStr = info.SqrtPriceX96.String()
	}
	pRec := PoolRecord{
		Address:      low,
		DexType:      info.DexType,
		Factory:      info.Factory,
		Token0:       t0.Address,
		Token1:       t1.Address,
		FeeBps:       info.FeeBps,
		Reserve0Raw:  info.Reserve0Raw,
		Reserve1Raw:  info.Reserve1Raw,
		Reserve0:     bigIntToFloat(info.Reserve0Raw, t0.Decimals),
		Reserve1:     bigIntToFloat(info.Reserve1Raw, t1.Decimals),
		SqrtPriceX96: sqrtStr,
		Tick:         info.Tick,
		LiquidityRaw: info.LiquidityRaw,
		CreatedBlock: blkNum,
	}
	if err := idx.store.UpsertPool(ctx, pRec); err != nil {
		return PoolRecord{}, false
	}
	idx.mu.Lock()
	idx.pools[low] = pRec
	idx.mu.Unlock()
	log.Printf("[pool] registered %s %s/%s (%s) reserves=%.4f / %.4f",
		pRec.DexType, t0.Symbol, t1.Symbol, toEIP55(low), pRec.Reserve0, pRec.Reserve1)
	return pRec, true
}

func (idx *Indexer) poolSetSnapshot() map[string]bool {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	out := make(map[string]bool, len(idx.pools))
	for k := range idx.pools {
		out[k] = true
	}
	return out
}
