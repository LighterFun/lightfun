package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/sha3"
)

// Canonical EVM Event Topic0 signatures
const (
	TopicTransfer      = "0xddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef"
	TopicUniV2Pair     = "0x0d3648bd0f6ba80134a33ba9275ac585d9d315f0ad8355cddefde31afa28d0e9"
	TopicUniV2Swap     = "0xd78ad95fa46c994b6551d0da85fc275fe613ce37657fb8d5e3d130840159d822"
	TopicUniV2Sync     = "0x1c411e9a96e071241c2f21f7726b17ae89e3cab4c78be50e062b03a9fffbbad1"
	TopicUniV2Mint     = "0x4c209b5fc8ad50758f13e2e1088ba56a560dff690a1c6fef26394f4c03821c4f"
	TopicUniV2Burn     = "0xdccd412f0b1252819cb1fd330b93224ca42612892bb3f4f789976e6d81936496"
	TopicUniV3Pool     = "0x783cca1c0412dd0d695e784568c96da2e9c22ff989357a2e8b1d9b2b4e6b7118"
	TopicUniV3Swap     = "0xc42079f94a6350d7e6235f29174924f928cc2ac818eb64fed8004e115fbcca67"
	TopicUniV3Mint     = "0x7a53080ba414158be7ec69b987b5fb7d07dee101fe85488f0853ae16239d0bde"
	TopicUniV3Burn     = "0x0c396cd989a39f4459b5fa1aed6a9a8dcdbc45908acfd67e028cd568da98982c"
	ZeroAddress        = "0x0000000000000000000000000000000000000000"
)

var AllTrackedTopics = []string{
	TopicUniV2Pair,
	TopicUniV3Pool,
	TopicUniV2Swap,
	TopicUniV3Swap,
	TopicUniV2Sync,
	TopicUniV2Mint,
	TopicUniV2Burn,
	TopicUniV3Mint,
	TopicUniV3Burn,
	TopicTransfer,
}

type RPCLog struct {
	Address     string   `json:"address"`
	Topics      []string `json:"topics"`
	Data        string   `json:"data"`
	BlockNumber string   `json:"blockNumber"`
	BlockHash   string   `json:"blockHash"`
	TxHash      string   `json:"transactionHash"`
	LogIndex    string   `json:"logIndex"`
	Removed     bool     `json:"removed"`
}

type RPCBlockHeader struct {
	Number     string `json:"number"`
	Hash       string `json:"hash"`
	ParentHash string `json:"parentHash"`
	Timestamp  string `json:"timestamp"`
}

type RPCClient struct {
	rpcURL string
	http   *http.Client

	mu         sync.RWMutex
	blockTs    map[int64]int64
	txFrom     map[string]string
}

func NewRPCClient(rpcURL string) *RPCClient {
	return &RPCClient{
		rpcURL: rpcURL,
		http: &http.Client{
			Timeout: 10 * time.Second,
			Transport: &http.Transport{
				MaxIdleConns:        32,
				MaxIdleConnsPerHost: 16,
				IdleConnTimeout:     60 * time.Second,
			},
		},
		blockTs: make(map[int64]int64, 512),
		txFrom:  make(map[string]string, 512),
	}
}

func (r *RPCClient) Call(ctx context.Context, method string, params any, out any) error {
	payload := map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  params,
		"id":      1,
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.rpcURL, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := r.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	var env struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		return err
	}
	if env.Error != nil {
		return fmt.Errorf("rpc %s error %d: %s", method, env.Error.Code, env.Error.Message)
	}
	if out != nil && len(env.Result) > 0 && string(env.Result) != "null" {
		return json.Unmarshal(env.Result, out)
	}
	return nil
}

func (r *RPCClient) BlockNumber(ctx context.Context) (int64, error) {
	var hexNum string
	if err := r.Call(ctx, "eth_blockNumber", []any{}, &hexNum); err != nil {
		return 0, err
	}
	return parseHexInt64(hexNum)
}

func (r *RPCClient) BlockHeader(ctx context.Context, blockNum int64) (*RPCBlockHeader, error) {
	var hdr RPCBlockHeader
	if err := r.Call(ctx, "eth_getBlockByNumber", []any{fmt.Sprintf("0x%x", blockNum), false}, &hdr); err != nil {
		return nil, err
	}
	if hdr.Hash == "" {
		return nil, errors.New("block not found")
	}
	if tsSec, err := parseHexInt64(hdr.Timestamp); err == nil && tsSec > 0 {
		r.RememberBlockTime(blockNum, tsSec*1000)
	}
	return &hdr, nil
}

func (r *RPCClient) RememberBlockTime(blockNum, tsMs int64) {
	if blockNum <= 0 || tsMs <= 0 {
		return
	}
	r.mu.Lock()
	if len(r.blockTs) > 4096 {
		clear(r.blockTs)
	}
	r.blockTs[blockNum] = tsMs
	r.mu.Unlock()
}

func (r *RPCClient) BlockTimestampMs(ctx context.Context, blockNum int64) int64 {
	r.mu.RLock()
	if ts, ok := r.blockTs[blockNum]; ok {
		r.mu.RUnlock()
		return ts
	}
	r.mu.RUnlock()

	hdr, err := r.BlockHeader(ctx, blockNum)
	if err == nil && hdr != nil {
		if tsSec, err := parseHexInt64(hdr.Timestamp); err == nil && tsSec > 0 {
			return tsSec * 1000
		}
	}
	return time.Now().UnixMilli()
}

func (r *RPCClient) TxFrom(ctx context.Context, txHash string) string {
	txHash = strings.ToLower(strings.TrimSpace(txHash))
	if txHash == "" {
		return ""
	}
	r.mu.RLock()
	if from, ok := r.txFrom[txHash]; ok {
		r.mu.RUnlock()
		return from
	}
	r.mu.RUnlock()

	var tx struct {
		From string `json:"from"`
	}
	if err := r.Call(ctx, "eth_getTransactionByHash", []any{txHash}, &tx); err == nil && isEvmAddress(tx.From) {
		low := strings.ToLower(tx.From)
		r.mu.Lock()
		if len(r.txFrom) > 4096 {
			clear(r.txFrom)
		}
		r.txFrom[txHash] = low
		r.mu.Unlock()
		return low
	}
	return ""
}

func (r *RPCClient) GetLogs(ctx context.Context, fromBlock, toBlock int64, topics []string) ([]RPCLog, error) {
	filter := map[string]any{
		"fromBlock": fmt.Sprintf("0x%x", fromBlock),
		"toBlock":   fmt.Sprintf("0x%x", toBlock),
	}
	if len(topics) > 0 {
		filter["topics"] = []any{topics}
	}
	var logs []RPCLog
	if err := r.Call(ctx, "eth_getLogs", []any{filter}, &logs); err != nil {
		return nil, err
	}
	return logs, nil
}

func (r *RPCClient) EthCall(ctx context.Context, to, data string) (string, error) {
	var res string
	err := r.Call(ctx, "eth_call", []any{map[string]string{"to": to, "data": data}, "latest"}, &res)
	return res, err
}

// ERC-20 metadata fetch via eth_call
type TokenMeta struct {
	Symbol         string
	Name           string
	Decimals       int
	TotalSupplyRaw *big.Int
}

func (r *RPCClient) FetchERC20Meta(ctx context.Context, addr string) (*TokenMeta, error) {
	symHex, err := r.EthCall(ctx, addr, "0x95d89b41") // symbol()
	if err != nil {
		return nil, err
	}
	sym := decodeABIString(symHex)
	if sym == "" {
		return nil, errors.New("empty symbol")
	}
	nameHex, _ := r.EthCall(ctx, addr, "0x06fdde03") // name()
	name := decodeABIString(nameHex)
	if name == "" {
		name = sym
	}
	decHex, err := r.EthCall(ctx, addr, "0x313ce567") // decimals()
	dec := 18
	if err == nil {
		if d := parseHexBigInt(decHex); d != nil && d.IsInt64() {
			v := int(d.Int64())
			if v >= 0 && v <= 36 {
				dec = v
			}
		}
	}
	supHex, _ := r.EthCall(ctx, addr, "0x18160ddd") // totalSupply()
	sup := parseHexBigInt(supHex)
	if sup == nil {
		sup = big.NewInt(0)
	}
	return &TokenMeta{
		Symbol:         sym,
		Name:           name,
		Decimals:       dec,
		TotalSupplyRaw: sup,
	}, nil
}

// UniV2 / UniV3 pool introspection via eth_call
type PoolIntrospection struct {
	DexType      string
	Factory      string
	Token0       string
	Token1       string
	FeeBps       int
	Reserve0Raw  *big.Int
	Reserve1Raw  *big.Int
	SqrtPriceX96 *big.Int
	Tick         int
	LiquidityRaw *big.Int
}

func (r *RPCClient) IntrospectPool(ctx context.Context, poolAddr string) (*PoolIntrospection, error) {
	t0Hex, err := r.EthCall(ctx, poolAddr, "0x0dfe1681") // token0()
	if err != nil {
		return nil, err
	}
	t1Hex, err := r.EthCall(ctx, poolAddr, "0xd21220a7") // token1()
	if err != nil {
		return nil, err
	}
	t0 := decodeABIAddress(t0Hex)
	t1 := decodeABIAddress(t1Hex)
	if !isEvmAddress(t0) || !isEvmAddress(t1) || t0 == ZeroAddress || t1 == ZeroAddress {
		return nil, errors.New("not a valid pair/pool")
	}
	facHex, _ := r.EthCall(ctx, poolAddr, "0xc45a0155") // factory()
	fac := decodeABIAddress(facHex)

	// Try UniV2 getReserves() first
	resHex, err := r.EthCall(ctx, poolAddr, "0x0902f1ac")
	if err == nil {
		raw := stripHexPrefix(resHex)
		if len(raw) >= 128 {
			r0 := parseHexWordUnsigned(raw[0:64])
			r1 := parseHexWordUnsigned(raw[64:128])
			return &PoolIntrospection{
				DexType:      "UNIV2",
				Factory:      fac,
				Token0:       t0,
				Token1:       t1,
				FeeBps:       30,
				Reserve0Raw:  r0,
				Reserve1Raw:  r1,
				LiquidityRaw: big.NewInt(0),
			}, nil
		}
	}

	// Try UniV3 slot0() + fee() + liquidity()
	slotHex, err := r.EthCall(ctx, poolAddr, "0x3850c7bd")
	if err == nil {
		raw := stripHexPrefix(slotHex)
		if len(raw) >= 128 {
			sqrtP := parseHexWordUnsigned(raw[0:64])
			tick := int(parseHexWordSigned(raw[64:128]).Int64())
			feeBps := 30
			if feeHex, ferr := r.EthCall(ctx, poolAddr, "0xddca3f43"); ferr == nil {
				if f := parseHexBigInt(feeHex); f != nil && f.IsInt64() {
					// UniV3 fee is in 1e-6 (e.g. 3000 = 30 bps, 500 = 5 bps)
					feeBps = int(f.Int64() / 100)
				}
			}
			liq := big.NewInt(0)
			if liqHex, lerr := r.EthCall(ctx, poolAddr, "0x1a686502"); lerr == nil {
				if l := parseHexBigInt(liqHex); l != nil {
					liq = l
				}
			}
			// Also fetch actual ERC-20 balances held by the V3 pool for TVL accounting
			r0 := r.BalanceOf(ctx, t0, poolAddr)
			r1 := r.BalanceOf(ctx, t1, poolAddr)
			return &PoolIntrospection{
				DexType:      "UNIV3",
				Factory:      fac,
				Token0:       t0,
				Token1:       t1,
				FeeBps:       feeBps,
				Reserve0Raw:  r0,
				Reserve1Raw:  r1,
				SqrtPriceX96: sqrtP,
				Tick:         tick,
				LiquidityRaw: liq,
			}, nil
		}
	}

	return nil, errors.New("unknown pool ABI")
}

func (r *RPCClient) BalanceOf(ctx context.Context, tokenAddr, holderAddr string) *big.Int {
	holderClean := strings.TrimPrefix(strings.ToLower(holderAddr), "0x")
	if len(holderClean) != 40 {
		return big.NewInt(0)
	}
	data := "0x70a08231" + strings.Repeat("0", 24) + holderClean
	res, err := r.EthCall(ctx, tokenAddr, data)
	if err != nil {
		return big.NewInt(0)
	}
	b := parseHexBigInt(res)
	if b == nil {
		return big.NewInt(0)
	}
	return b
}

// --- Pure ABI & Numeric Decoders (unit-tested) ---

type DecodedUniV2Swap struct {
	Sender     string
	To         string
	Amount0In  *big.Int
	Amount1In  *big.Int
	Amount0Out *big.Int
	Amount1Out *big.Int
}

func DecodeUniV2Swap(topics []string, dataHex string) (*DecodedUniV2Swap, bool) {
	if len(topics) < 3 {
		return nil, false
	}
	raw := stripHexPrefix(dataHex)
	if len(raw) < 256 {
		return nil, false
	}
	return &DecodedUniV2Swap{
		Sender:     topicAddress(topics[1]),
		To:         topicAddress(topics[2]),
		Amount0In:  parseHexWordUnsigned(raw[0:64]),
		Amount1In:  parseHexWordUnsigned(raw[64:128]),
		Amount0Out: parseHexWordUnsigned(raw[128:192]),
		Amount1Out: parseHexWordUnsigned(raw[192:256]),
	}, true
}

type DecodedUniV3Swap struct {
	Sender       string
	Recipient    string
	Amount0      *big.Int
	Amount1      *big.Int
	SqrtPriceX96 *big.Int
	Liquidity    *big.Int
	Tick         int
}

func DecodeUniV3Swap(topics []string, dataHex string) (*DecodedUniV3Swap, bool) {
	if len(topics) < 3 {
		return nil, false
	}
	raw := stripHexPrefix(dataHex)
	if len(raw) < 320 {
		return nil, false
	}
	return &DecodedUniV3Swap{
		Sender:       topicAddress(topics[1]),
		Recipient:    topicAddress(topics[2]),
		Amount0:      parseHexWordSigned(raw[0:64]),
		Amount1:      parseHexWordSigned(raw[64:128]),
		SqrtPriceX96: parseHexWordUnsigned(raw[128:192]),
		Liquidity:    parseHexWordUnsigned(raw[192:256]),
		Tick:         int(parseHexWordSigned(raw[256:320]).Int64()),
	}, true
}

func DecodeUniV2Sync(dataHex string) (*big.Int, *big.Int, bool) {
	raw := stripHexPrefix(dataHex)
	if len(raw) < 128 {
		return nil, nil, false
	}
	return parseHexWordUnsigned(raw[0:64]), parseHexWordUnsigned(raw[64:128]), true
}

type DecodedTransfer struct {
	From  string
	To    string
	Value *big.Int
}

func DecodeERC20Transfer(topics []string, dataHex string) (*DecodedTransfer, bool) {
	// Strictly ERC-20 Transfer has 3 topics (topic0, from, to) + 32-byte value in data.
	// ERC-721 Transfer has 4 topics (tokenId indexed) — skip NFTs automatically!
	if len(topics) != 3 {
		return nil, false
	}
	raw := stripHexPrefix(dataHex)
	if len(raw) < 64 {
		return nil, false
	}
	return &DecodedTransfer{
		From:  topicAddress(topics[1]),
		To:    topicAddress(topics[2]),
		Value: parseHexWordUnsigned(raw[0:64]),
	}, true
}

func DecodeUniV2PairCreated(topics []string, dataHex string) (token0, token1, pair string, ok bool) {
	if len(topics) < 3 {
		return "", "", "", false
	}
	raw := stripHexPrefix(dataHex)
	if len(raw) < 64 {
		return "", "", "", false
	}
	return topicAddress(topics[1]), topicAddress(topics[2]), decodeABIAddress(raw[0:64]), true
}

func DecodeUniV3PoolCreated(topics []string, dataHex string) (token0, token1, pool string, feeBps int, ok bool) {
	if len(topics) < 4 {
		return "", "", "", 0, false
	}
	raw := stripHexPrefix(dataHex)
	if len(raw) < 128 {
		return "", "", "", 0, false
	}
	feeRaw := parseHexWordUnsigned(stripHexPrefix(topics[3]))
	return topicAddress(topics[1]), topicAddress(topics[2]), decodeABIAddress(raw[64:128]), int(feeRaw.Int64() / 100), true
}

func stripHexPrefix(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
		return s[2:]
	}
	return s
}

func parseHexInt64(s string) (int64, error) {
	clean := stripHexPrefix(s)
	if clean == "" {
		return 0, nil
	}
	return strconv.ParseInt(clean, 16, 64)
}

func parseHexBigInt(s string) *big.Int {
	clean := stripHexPrefix(s)
	if clean == "" {
		return nil
	}
	bi, ok := new(big.Int).SetString(clean, 16)
	if !ok {
		return nil
	}
	return bi
}

func parseHexWordUnsigned(word64 string) *big.Int {
	bi, ok := new(big.Int).SetString(word64, 16)
	if !ok {
		return big.NewInt(0)
	}
	return bi
}

var two256 = new(big.Int).Lsh(big.NewInt(1), 256)
var two255 = new(big.Int).Lsh(big.NewInt(1), 255)

func parseHexWordSigned(word64 string) *big.Int {
	bi := parseHexWordUnsigned(word64)
	if bi.Cmp(two255) >= 0 {
		bi.Sub(bi, two256)
	}
	return bi
}

func topicAddress(topic string) string {
	clean := strings.ToLower(stripHexPrefix(topic))
	if len(clean) < 40 {
		return ZeroAddress
	}
	return "0x" + clean[len(clean)-40:]
}

func decodeABIAddress(hexVal string) string {
	clean := strings.ToLower(stripHexPrefix(hexVal))
	if len(clean) < 40 {
		return ""
	}
	return "0x" + clean[len(clean)-40:]
}

func decodeABIString(hexVal string) string {
	clean := stripHexPrefix(hexVal)
	b, err := hex.DecodeString(clean)
	if err != nil || len(b) == 0 {
		return ""
	}
	// Dynamic string encoding: offset(32) + length(32) + bytes
	if len(b) >= 64 {
		offset := new(big.Int).SetBytes(b[0:32]).Int64()
		if offset >= 32 && offset+32 <= int64(len(b)) {
			length := new(big.Int).SetBytes(b[offset : offset+32]).Int64()
			if length > 0 && offset+32+length <= int64(len(b)) {
				return sanitizeASCII(string(b[offset+32 : offset+32+length]))
			}
		}
	}
	// Fallback: bytes32 null-padded string (MKR-style ERC-20)
	return sanitizeASCII(string(bytes.TrimRight(b, "\x00")))
}

func sanitizeASCII(s string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(s) {
		if r >= 32 && r <= 126 {
			b.WriteRune(r)
		}
	}
	out := strings.TrimSpace(b.String())
	if len(out) > 64 {
		return out[:64]
	}
	return out
}

func isEvmAddress(s string) bool {
	s = strings.TrimSpace(s)
	if len(s) != 42 || (!strings.HasPrefix(s, "0x") && !strings.HasPrefix(s, "0X")) {
		return false
	}
	for _, ch := range s[2:] {
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')) {
			return false
		}
	}
	return true
}

func toEIP55(addr string) string {
	low := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(addr), "0x"))
	if len(low) != 40 {
		return addr
	}
	h := sha3.NewLegacyKeccak256()
	_, _ = h.Write([]byte(low))
	sum := hex.EncodeToString(h.Sum(nil))
	var out strings.Builder
	out.Grow(42)
	out.WriteString("0x")
	for i := 0; i < 40; i++ {
		c := low[i]
		if c >= 'a' && c <= 'f' && sum[i] >= '8' {
			out.WriteByte(c - 32)
		} else {
			out.WriteByte(c)
		}
	}
	return out.String()
}

func bigIntToFloat(bi *big.Int, decimals int) float64 {
	if bi == nil || bi.Sign() == 0 {
		return 0
	}
	bf := new(big.Float).SetPrec(128).SetInt(bi)
	if decimals > 0 {
		bf.Quo(bf, new(big.Float).SetPrec(128).SetFloat64(math.Pow10(decimals)))
	}
	v, _ := bf.Float64()
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}

func sqrtPriceX96ToPrice(sqrtPriceX96 *big.Int, dec0, dec1 int) float64 {
	if sqrtPriceX96 == nil || sqrtPriceX96.Sign() <= 0 {
		return 0
	}
	// price(token0 in token1) = (sqrtPriceX96 / 2^96)^2 * 10^(dec0 - dec1)
	f := new(big.Float).SetPrec(128).SetInt(sqrtPriceX96)
	q96 := new(big.Float).SetPrec(128).SetInt(new(big.Int).Lsh(big.NewInt(1), 96))
	ratio := new(big.Float).SetPrec(128).Quo(f, q96)
	price := new(big.Float).SetPrec(128).Mul(ratio, ratio)
	diff := dec0 - dec1
	if diff != 0 {
		price.Mul(price, new(big.Float).SetPrec(128).SetFloat64(math.Pow10(diff)))
	}
	v, _ := price.Float64()
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return 0
	}
	return v
}
