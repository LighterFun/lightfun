package main

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

func NewRouter(cfg Config, eng *Engine, lighter *LighterClient, hub *EventHub, emojiOpt ...*EmojiPackManager) http.Handler {
	mux := http.NewServeMux()
	var emojis *EmojiPackManager
	if len(emojiOpt) > 0 {
		emojis = emojiOpt[0]
	}
	evmIdx := NewEvmIndexerClient(cfg.EvmIndexerURL, hub)

	mux.HandleFunc("GET /uploads/{filename}", func(w http.ResponseWriter, r *http.Request) {
		name := filepath.Base(strings.TrimSpace(r.PathValue("filename")))
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
			writeErr(w, http.StatusBadRequest, "invalid filename")
			return
		}
		uploadsDir := filepath.Join(filepath.Dir(cfg.DBPath), "uploads")
		fullPath := filepath.Join(uploadsDir, name)
		data, err := os.ReadFile(fullPath)
		if err != nil {
			writeErr(w, http.StatusNotFound, "file not found")
			return
		}
		ct := "image/jpeg"
		switch strings.ToLower(filepath.Ext(name)) {
		case ".png":
			ct = "image/png"
		case ".webp":
			ct = "image/webp"
		}
		w.Header().Set("Content-Type", ct)
		w.Header().Set("Cache-Control", "public, max-age=604800")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
	})

	mux.HandleFunc("GET /api/avatars/bundle", func(w http.ResponseWriter, r *http.Request) {
		if emojis == nil {
			writeErr(w, http.StatusNotFound, "avatars unavailable")
			return
		}
		raw, etag := emojis.GetWebAvatarBundle()
		if len(raw) == 0 {
			writeJSON(w, http.StatusOK, map[string]any{"items": map[string]string{}, "count": 0})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "public, max-age=3600, stale-while-revalidate=86400")
		if etag != "" {
			w.Header().Set("ETag", etag)
			if strings.TrimSpace(r.Header.Get("If-None-Match")) == etag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(raw)
	})

	mux.HandleFunc("GET /api/avatars/{kind}/{symbol}", func(w http.ResponseWriter, r *http.Request) {
		if emojis == nil {
			writeErr(w, http.StatusNotFound, "avatars unavailable")
			return
		}
		kind := strings.ToLower(strings.TrimSpace(r.PathValue("kind")))
		if kind != "perp" && kind != "perps" && kind != "spot" {
			writeErr(w, http.StatusBadRequest, "invalid kind")
			return
		}
		sym := strings.TrimSpace(r.PathValue("symbol"))
		if sym == "" || len(sym) > 32 {
			writeErr(w, http.StatusBadRequest, "invalid symbol")
			return
		}
		pngBytes, err := emojis.GetAvatarPNG(r.Context(), kind, sym)
		if err != nil || len(pngBytes) == 0 {
			writeErr(w, http.StatusNotFound, "avatar not found")
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "public, max-age=604800, stale-while-revalidate=86400")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(pngBytes)
	})

	// Shareable LightFun PNL card PNGs (same canonical renderer as @LightFun_Bot)
	mux.HandleFunc("GET /api/pnl-card/core", func(w http.ResponseWriter, r *http.Request) {
		addr := strings.TrimSpace(r.URL.Query().Get("address"))
		if !evmAddrRe.MatchString(addr) {
			writeErr(w, http.StatusBadRequest, "invalid wallet address")
			return
		}
		mid, err := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("marketId")))
		if err != nil || mid < 0 {
			writeErr(w, http.StatusBadRequest, "invalid marketId")
			return
		}
		kind := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("kind")))
		if kind != "SPOT" {
			kind = "PERP"
		}
		pos := eng.GetCorePositionForMarketFast(r.Context(), addr, mid, kind)
		if pos == nil || pos.SizeBase <= 1e-10 {
			writeErr(w, http.StatusNotFound, "position not found")
			return
		}
		// Sync with freshest live mark/last price so card matches the web positions table exactly
		livePx := pos.MarkPrice
		if kind == "PERP" {
			if p := lighter.FindPerpByID(mid); p != nil && p.MarkPrice > 0 {
				livePx = p.MarkPrice
			}
		} else {
			if s := lighter.FindSpotByID(mid); s != nil && s.LastTradePrice > 0 {
				livePx = s.LastTradePrice
			}
		}
		if livePx > 0 && pos.EntryPrice > 0 {
			pos.MarkPrice = livePx
			pos.NotionalUsd = math.Abs(pos.SizeBase) * livePx
			diff := livePx - pos.EntryPrice
			if strings.EqualFold(pos.Side, "SHORT") {
				diff = pos.EntryPrice - livePx
			}
			pos.UnrealizedPnlUsd = diff * math.Abs(pos.SizeBase)
			totalPnlUsd := pos.UnrealizedPnlUsd + pos.RealizedPnlUsd
			basis := pos.MarginUsd
			if kind == "SPOT" || basis <= 0 {
				basis = pos.EntryPrice * math.Abs(pos.SizeBase)
			}
			if basis > 0 {
				pos.UnrealizedPnlPct = (totalPnlUsd / basis) * 100
			}
		}

		var icon image.Image
		if emojis != nil {
			aCtx, cancel := context.WithTimeout(r.Context(), 1200*time.Millisecond)
			defer cancel()
			if kind == "SPOT" {
				base := strings.SplitN(pos.Symbol, "/", 2)[0]
				icon = emojis.GetCachedAvatarImage(aCtx, "spot", base)
			} else {
				icon = emojis.GetCachedAvatarImage(aCtx, "perp", pos.Symbol)
			}
		}

		pngBytes, rErr := RenderCorePnLCardPNG(pos, addr, icon)
		if rErr != nil {
			writeErr(w, http.StatusInternalServerError, "failed to render PNL card")
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(pngBytes)
	})

	mux.HandleFunc("GET /api/pnl-card/launch", func(w http.ResponseWriter, r *http.Request) {
		addr := strings.TrimSpace(r.URL.Query().Get("address"))
		if !evmAddrRe.MatchString(addr) {
			writeErr(w, http.StatusBadRequest, "invalid wallet address")
			return
		}
		launchID := strings.TrimSpace(r.URL.Query().Get("launchId"))
		if launchID == "" {
			writeErr(w, http.StatusBadRequest, "launchId required")
			return
		}
		pos, err := eng.GetPositionForLaunch(addr, launchID)
		if err != nil || pos == nil || pos.Balance <= 1e-6 {
			writeErr(w, http.StatusNotFound, "position not found")
			return
		}
		var icon image.Image
		if detail, dErr := eng.GetLaunchDetail(launchID); dErr == nil && detail != nil {
			icon = resolveLaunchAvatarImage(r.Context(), cfg.DBPath, emojis, detail)
		}
		pngBytes, rErr := RenderPnLCardWithIconPNG(pos, addr, icon)
		if rErr != nil {
			writeErr(w, http.StatusInternalServerError, "failed to render PNL card")
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(pngBytes)
	})

	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":             true,
			"service":        "lightfun-api",
			"ts":             time.Now().UnixMilli(),
			"settlementMode": eng.settlement.Mode(),
			"creationFee":    cfg.LaunchCreationFeeUSDC,
			"vaultPool":      eng.vaults.Status(),
			"partner":        eng.PartnerStatus(),
			"lighterSync":    lighter.Status(),
			"evm":            lighter.CheckEvmRPC(r.Context()),
		})
	})

	mux.HandleFunc("GET /api/vaults/status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, eng.vaults.Status())
	})

	requireAdmin := func(r *http.Request) bool {
		if cfg.AdminAPIToken == "" {
			return false
		}
		auth := strings.TrimSpace(r.Header.Get("Authorization"))
		const prefix = "Bearer "
		if !strings.HasPrefix(auth, prefix) {
			return false
		}
		return strings.TrimSpace(strings.TrimPrefix(auth, prefix)) == cfg.AdminAPIToken
	}

	mux.HandleFunc("POST /api/admin/vaults/register", func(w http.ResponseWriter, r *http.Request) {
		if !requireAdmin(r) {
			writeErr(w, http.StatusUnauthorized, "admin authorization required")
			return
		}
		var body struct {
			PrivateKey string `json:"privateKey"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		v, err := eng.vaults.RegisterManualVault(r.Context(), body.PrivateKey)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, v)
	})

	mux.HandleFunc("GET /api/admin/vaults/reconcile", func(w http.ResponseWriter, r *http.Request) {
		if !requireAdmin(r) {
			writeErr(w, http.StatusUnauthorized, "admin authorization required")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"vaultPool": eng.vaults.Status(),
			"items":     eng.ReconcileLiveVaults(r.Context()),
		})
	})

	mux.HandleFunc("GET /api/devnet/info", func(w http.ResponseWriter, r *http.Request) {
		if health, ok := evmIdx.FetchHealth(r.Context()); ok {
			health["configured"] = true
			writeJSON(w, http.StatusOK, health)
			return
		}
		writeJSON(w, http.StatusOK, lighter.CheckEvmRPC(r.Context()))
	})

	mux.HandleFunc("GET /api/evm/config", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, eng.GetEvmPublicConfig(r.Context()))
	})

	var (
		marketsSnapMu  sync.RWMutex
		marketsSnapRaw []byte
		marketsSnapAt  time.Time
	)
	mux.HandleFunc("GET /api/markets", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		typ := q.Get("type")
		cat := q.Get("category")
		search := strings.ToLower(strings.TrimSpace(q.Get("search")))

		// Fast path: serve pre-serialized full markets snapshot straight from RAM (<0.5ms)
		if typ == "" && (cat == "" || cat == "ALL") && search == "" {
			marketsSnapMu.RLock()
			cachedRaw := marketsSnapRaw
			fresh := len(cachedRaw) > 0 && time.Since(marketsSnapAt) < 1200*time.Millisecond
			marketsSnapMu.RUnlock()
			if fresh {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Cache-Control", "public, max-age=1, stale-while-revalidate=5")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(cachedRaw)
				return
			}
			payload := map[string]any{
				"status": lighter.Status(),
				"perps":  lighter.GetPerps(),
				"spots":  lighter.GetSpots(),
			}
			if raw, err := json.Marshal(payload); err == nil {
				marketsSnapMu.Lock()
				marketsSnapRaw = raw
				marketsSnapAt = time.Now()
				marketsSnapMu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Cache-Control", "public, max-age=1, stale-while-revalidate=5")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(raw)
				return
			}
		}

		perps := lighter.GetPerps()
		spots := lighter.GetSpots()

		if typ == "spot" {
			perps = []LighterPerpMarket{}
		} else {
			filtered := make([]LighterPerpMarket, 0, len(perps))
			for _, p := range perps {
				if cat != "" && cat != "ALL" && p.Category != cat {
					continue
				}
				if search != "" && !strings.Contains(strings.ToLower(p.Symbol), search) {
					continue
				}
				filtered = append(filtered, p)
			}
			perps = filtered
		}

		if typ == "perp" {
			spots = []LighterSpotMarket{}
		} else if search != "" {
			filtered := make([]LighterSpotMarket, 0, len(spots))
			for _, s := range spots {
				if strings.Contains(strings.ToLower(s.Symbol), search) || strings.Contains(strings.ToLower(s.BaseSymbol), search) {
					filtered = append(filtered, s)
				}
			}
			spots = filtered
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"status": lighter.Status(),
			"perps":  perps,
			"spots":  spots,
		})
	})

	mux.HandleFunc("POST /api/markets/sync", func(w http.ResponseWriter, r *http.Request) {
		lighter.SyncOnce(r.Context())
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": lighter.Status()})
	})

	mux.HandleFunc("GET /api/markets/funding", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"items": lighter.GetFundingRates(),
		})
	})

	mux.HandleFunc("GET /api/evm/tokens", func(w http.ResponseWriter, r *http.Request) {
		if evmIdx.ProxyGet(w, r, "/v1/tokens") {
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"items": lighter.GetEvmEcosystemTokens(),
		})
	})

	mux.HandleFunc("GET /api/evm/tokens/{address}", func(w http.ResponseWriter, r *http.Request) {
		addr := escapePathSeg(r.PathValue("address"))
		if evmIdx.ProxyGet(w, r, "/v1/tokens/"+addr) {
			return
		}
		writeErr(w, http.StatusServiceUnavailable, "EVM indexer unavailable")
	})

	mux.HandleFunc("GET /api/evm/tokens/{address}/trades", func(w http.ResponseWriter, r *http.Request) {
		addr := escapePathSeg(r.PathValue("address"))
		if evmIdx.ProxyGet(w, r, "/v1/tokens/"+addr+"/trades") {
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": []any{}})
	})

	mux.HandleFunc("GET /api/evm/tokens/{address}/candles", func(w http.ResponseWriter, r *http.Request) {
		addr := escapePathSeg(r.PathValue("address"))
		if evmIdx.ProxyGet(w, r, "/v1/tokens/"+addr+"/candles") {
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": []any{}})
	})

	mux.HandleFunc("GET /api/evm/tokens/{address}/holders", func(w http.ResponseWriter, r *http.Request) {
		addr := escapePathSeg(r.PathValue("address"))
		if evmIdx.ProxyGet(w, r, "/v1/tokens/"+addr+"/holders") {
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": []any{}})
	})

	mux.HandleFunc("GET /api/evm/tokens/{address}/traders", func(w http.ResponseWriter, r *http.Request) {
		addr := escapePathSeg(r.PathValue("address"))
		if evmIdx.ProxyGet(w, r, "/v1/tokens/"+addr+"/traders") {
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": []any{}})
	})

	mux.HandleFunc("GET /api/markets/{marketId}", func(w http.ResponseWriter, r *http.Request) {
		mid, err := strconv.Atoi(r.PathValue("marketId"))
		if err != nil || mid < 0 {
			writeErr(w, http.StatusBadRequest, "valid marketId required")
			return
		}
		perp := lighter.FindPerpByID(mid)
		spot := lighter.FindSpotByID(mid)
		if perp == nil && spot == nil {
			writeErr(w, http.StatusNotFound, "market not found")
			return
		}
		var book OrderBookSnapshot
		var trades []MarketTrade
		var wg sync.WaitGroup
		wg.Add(2)
		if lighter.stream != nil {
			go func() {
				defer wg.Done()
				book = lighter.stream.GetOrderBook(r.Context(), mid)
			}()
			go func() {
				defer wg.Done()
				trades = lighter.stream.GetRecentTrades(r.Context(), mid)
			}()
		} else {
			go func() {
				defer wg.Done()
				book, _ = lighter.FetchOrderBookREST(r.Context(), mid, 25)
			}()
			go func() {
				defer wg.Done()
				trades, _ = lighter.FetchRecentTradesREST(r.Context(), mid, 40)
			}()
		}
		wg.Wait()
		kind := "PERP"
		if spot != nil {
			kind = "SPOT"
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"marketId":  mid,
			"kind":      kind,
			"perp":      perp,
			"spot":      spot,
			"orderBook": book,
			"trades":    trades,
		})
	})

	mux.HandleFunc("GET /api/markets/{marketId}/orderbook", func(w http.ResponseWriter, r *http.Request) {
		mid, err := strconv.Atoi(r.PathValue("marketId"))
		if err != nil || mid < 0 {
			writeErr(w, http.StatusBadRequest, "valid marketId required")
			return
		}
		if lighter.stream != nil {
			writeJSON(w, http.StatusOK, lighter.stream.GetOrderBook(r.Context(), mid))
			return
		}
		book, err := lighter.FetchOrderBookREST(r.Context(), mid, 25)
		if err != nil {
			writeErr(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, book)
	})

	mux.HandleFunc("GET /api/markets/{marketId}/trades", func(w http.ResponseWriter, r *http.Request) {
		mid, err := strconv.Atoi(r.PathValue("marketId"))
		if err != nil || mid < 0 {
			writeErr(w, http.StatusBadRequest, "valid marketId required")
			return
		}
		if lighter.stream != nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"marketId": mid,
				"trades":   lighter.stream.GetRecentTrades(r.Context(), mid),
			})
			return
		}
		trades, err := lighter.FetchRecentTradesREST(r.Context(), mid, 40)
		if err != nil {
			writeErr(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"marketId": mid, "trades": trades})
	})

	mux.HandleFunc("GET /api/markets/{marketId}/candles/bundle", func(w http.ResponseWriter, r *http.Request) {
		mid, err := strconv.Atoi(r.PathValue("marketId"))
		if err != nil || mid < 0 {
			writeErr(w, http.StatusBadRequest, "valid marketId required")
			return
		}
		countBack, _ := strconv.Atoi(r.URL.Query().Get("countBack"))
		if countBack <= 0 {
			countBack = 350
		}
		bundle := lighter.GetCandlesBundle(r.Context(), mid, countBack)
		writeJSON(w, http.StatusOK, map[string]any{
			"marketId":   mid,
			"countBack":  countBack,
			"timeframes": bundle,
		})
	})

	mux.HandleFunc("GET /api/markets/{marketId}/candles", func(w http.ResponseWriter, r *http.Request) {
		mid, err := strconv.Atoi(r.PathValue("marketId"))
		if err != nil || mid < 0 {
			writeErr(w, http.StatusBadRequest, "valid marketId required")
			return
		}
		res := r.URL.Query().Get("resolution")
		if res == "" {
			res = "5m"
		}
		countBack, _ := strconv.Atoi(r.URL.Query().Get("countBack"))
		if countBack <= 0 {
			countBack = 200
		}
		var endTsMs int64
		if rawEnd := strings.TrimSpace(r.URL.Query().Get("endTs")); rawEnd != "" {
			if parsed, pErr := strconv.ParseInt(rawEnd, 10, 64); pErr == nil && parsed > 0 {
				endTsMs = parsed
			}
		}
		candles, err := lighter.GetCandlesBefore(r.Context(), mid, res, countBack, endTsMs)
		if err != nil {
			writeErr(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"marketId": mid, "resolution": res, "candles": candles})
	})

	// --- Non-Custodial Web Wallet Trading Sessions (Lighter Core API Key #5 + HMAC Session) ---

	mux.HandleFunc("GET /api/web/session/status", func(w http.ResponseWriter, r *http.Request) {
		addr := strings.TrimSpace(r.URL.Query().Get("address"))
		verified := extractVerifiedWebAddress(r, cfg.WalletEncKey)
		st, err := eng.GetWebSessionStatus(r.Context(), addr, verified)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, st)
	})

	mux.HandleFunc("POST /api/web/session/prepare", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Address string `json:"address"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		prep, err := eng.PrepareWebSessionAuth(r.Context(), body.Address)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, prep)
	})

	mux.HandleFunc("POST /api/web/session/verify", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			IntentID string `json:"intentId"`
			Address  string `json:"address"`
			L1Sig    string `json:"l1Sig"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		res, err := eng.VerifyWebSessionAuth(r.Context(), body.IntentID, body.Address, body.L1Sig)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, res)
	})

	// --- Lighter Core Direct Trading (Perps & Spot) & Portfolio ---

	mux.HandleFunc("POST /api/core/order", func(w http.ResponseWriter, r *http.Request) {
		var in CoreOrderInput
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		in.CallerTelegramID = extractVerifiedTelegramID(r, cfg.TelegramBotToken)
		in.VerifiedWebAddress = extractVerifiedWebAddress(r, cfg.WalletEncKey)
		rec, err := eng.PlaceCoreOrder(r.Context(), in)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		port, _ := eng.GetCorePortfolio(r.Context(), in.Address)
		writeJSON(w, http.StatusOK, map[string]any{"order": rec, "portfolio": port})
	})

	mux.HandleFunc("POST /api/core/close", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Address    string  `json:"address"`
			MarketID   int     `json:"marketId"`
			MarketKind string  `json:"marketKind"`
			Pct        float64 `json:"pct"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		callerTgID := extractVerifiedTelegramID(r, cfg.TelegramBotToken)
		verifiedWebAddr := extractVerifiedWebAddress(r, cfg.WalletEncKey)
		rec, err := eng.CloseCorePositionForCaller(r.Context(), callerTgID, verifiedWebAddr, body.Address, body.MarketID, body.MarketKind, body.Pct)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		port, _ := eng.GetCorePortfolio(r.Context(), body.Address)
		writeJSON(w, http.StatusOK, map[string]any{"order": rec, "portfolio": port})
	})

	mux.HandleFunc("GET /api/core/portfolio/{address}", func(w http.ResponseWriter, r *http.Request) {
		port, err := eng.GetCorePortfolio(r.Context(), r.PathValue("address"))
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, port)
	})

	mux.HandleFunc("POST /api/core/leverage", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Address    string  `json:"address"`
			MarketID   int     `json:"marketId"`
			Leverage   float64 `json:"leverage"`
			MarginMode string  `json:"marginMode"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		callerTgID := extractVerifiedTelegramID(r, cfg.TelegramBotToken)
		verifiedWebAddr := extractVerifiedWebAddress(r, cfg.WalletEncKey)
		txHash, applied, err := eng.UpdateCoreLeverageForCaller(r.Context(), callerTgID, verifiedWebAddr, body.Address, body.MarketID, body.Leverage, body.MarginMode)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":             true,
			"txHash":         txHash,
			"appliedOnChain": applied,
		})
	})

	mux.HandleFunc("POST /api/core/account-mode", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Address string `json:"address"`
			Mode    string `json:"mode"` // UNIFIED | STANDARD
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		callerTgID := extractVerifiedTelegramID(r, cfg.TelegramBotToken)
		verifiedWebAddr := extractVerifiedWebAddress(r, cfg.WalletEncKey)
		txHash, tradingMode, applied, err := eng.UpdateCoreAccountModeForCaller(r.Context(), callerTgID, verifiedWebAddr, body.Address, body.Mode)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		port, _ := eng.GetCorePortfolio(r.Context(), body.Address)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":                 true,
			"txHash":             txHash,
			"accountTradingMode": tradingMode,
			"appliedOnChain":     applied,
			"portfolio":          port,
		})
	})

	mux.HandleFunc("POST /api/core/tpsl", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Address  string  `json:"address"`
			MarketID int     `json:"marketId"`
			TpPrice  float64 `json:"tpPrice"`
			SlPrice  float64 `json:"slPrice"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		callerTgID := extractVerifiedTelegramID(r, cfg.TelegramBotToken)
		verifiedWebAddr := extractVerifiedWebAddress(r, cfg.WalletEncKey)
		orders, err := eng.SetCoreTpSlForCaller(r.Context(), callerTgID, verifiedWebAddr, body.Address, body.MarketID, body.TpPrice, body.SlPrice)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		port, _ := eng.GetCorePortfolio(r.Context(), body.Address)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":        true,
			"orders":    orders,
			"portfolio": port,
		})
	})

	mux.HandleFunc("POST /api/core/tpsl/cancel", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Address string `json:"address"`
			OrderID string `json:"orderId"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		callerTgID := extractVerifiedTelegramID(r, cfg.TelegramBotToken)
		verifiedWebAddr := extractVerifiedWebAddress(r, cfg.WalletEncKey)
		if err := eng.CancelCoreTpSlForCaller(r.Context(), callerTgID, verifiedWebAddr, body.Address, body.OrderID); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		port, _ := eng.GetCorePortfolio(r.Context(), body.Address)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":        true,
			"portfolio": port,
		})
	})

	// --- Real Cross-Chain Deposit Intents, Spot <-> Perps Route, and L1 Withdraw ---

	mux.HandleFunc("GET /api/bridge/networks", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"networks":         lighter.GetDepositNetworks(r.Context()),
			"l1BridgeContract": LighterEthereumL1Bridge,
			"evmInteropMgr":    LighterEvmInteropMgr,
			"evmChainId":       cfg.EvmChainID,
			"wUsdcAddress":     cfg.WUSDCAddress,
		})
	})

	mux.HandleFunc("POST /api/bridge/deposit-intent", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ChainID     string  `json:"chainId"`
			FromAddress string  `json:"fromAddress"`
			AmountUsdc  float64 `json:"amountUsdc"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		res, err := lighter.CreateDepositIntent(r.Context(), body.ChainID, body.FromAddress, body.AmountUsdc)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		callerTgID := extractVerifiedTelegramID(r, cfg.TelegramBotToken)
		eng.WatchDeposit(r.Context(), body.FromAddress, callerTgID, "", "Perps", res.IntentAddress)
		writeJSON(w, http.StatusOK, res)
	})

	mux.HandleFunc("POST /api/bridge/core-route", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Address    string  `json:"address"`
			FromRoute  string  `json:"fromRoute"`
			ToRoute    string  `json:"toRoute"`
			AmountUsdc float64 `json:"amountUsdc"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		callerTgID := extractVerifiedTelegramID(r, cfg.TelegramBotToken)
		res, err := eng.TransferCoreRouteForUser(r.Context(), callerTgID, body.Address, body.FromRoute, body.ToRoute, body.AmountUsdc)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, res)
	})

	mux.HandleFunc("POST /api/bridge/core-route/prepare", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Address    string  `json:"address"`
			FromRoute  string  `json:"fromRoute"`
			ToRoute    string  `json:"toRoute"`
			AmountUsdc float64 `json:"amountUsdc"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		verifiedWebAddr := extractVerifiedWebAddress(r, cfg.WalletEncKey)
		prep, err := eng.PrepareWebCoreRoute(r.Context(), verifiedWebAddr, body.Address, body.FromRoute, body.ToRoute, body.AmountUsdc)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, prep)
	})

	mux.HandleFunc("POST /api/bridge/core-route/submit", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			IntentID string `json:"intentId"`
			L1Sig    string `json:"l1Sig"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		verifiedWebAddr := extractVerifiedWebAddress(r, cfg.WalletEncKey)
		res, err := eng.SubmitSignedWebCoreRoute(r.Context(), verifiedWebAddr, body.IntentID, body.L1Sig)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, res)
	})

	mux.HandleFunc("POST /api/bridge/withdraw-l1", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Address    string  `json:"address"`
			Route      string  `json:"route"`
			AmountUsdc float64 `json:"amountUsdc"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		callerTgID := extractVerifiedTelegramID(r, cfg.TelegramBotToken)
		verifiedWebAddr := extractVerifiedWebAddress(r, cfg.WalletEncKey)
		txHash, mode, err := eng.WithdrawCoreToL1ForCaller(r.Context(), callerTgID, verifiedWebAddr, body.Address, body.Route, body.AmountUsdc)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"txHash": txHash, "executionMode": mode})
	})

	mux.HandleFunc("GET /api/launches", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		items, err := eng.ListLaunches(q.Get("mode"), q.Get("search"), q.Get("sort"))
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	})

	mux.HandleFunc("POST /api/launches", func(w http.ResponseWriter, r *http.Request) {
		var in CreateLaunchInput
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		in.CallerTelegramID = extractVerifiedTelegramID(r, cfg.TelegramBotToken)
		in.VerifiedWebAddress = extractVerifiedWebAddress(r, cfg.WalletEncKey)
		detail, err := eng.CreateLaunch(in)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, detail)
	})

	mux.HandleFunc("POST /api/launches/prepare", func(w http.ResponseWriter, r *http.Request) {
		var in CreateLaunchInput
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		in.CallerTelegramID = extractVerifiedTelegramID(r, cfg.TelegramBotToken)
		in.VerifiedWebAddress = extractVerifiedWebAddress(r, cfg.WalletEncKey)
		prep, err := eng.PrepareWebLaunch(r.Context(), in)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, prep)
	})

	mux.HandleFunc("POST /api/launches/submit", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			IntentID string `json:"intentId"`
			L1Sig    string `json:"l1Sig"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		verifiedWebAddr := extractVerifiedWebAddress(r, cfg.WalletEncKey)
		detail, err := eng.SubmitSignedWebLaunch(r.Context(), verifiedWebAddr, body.IntentID, body.L1Sig)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, detail)
	})

	mux.HandleFunc("GET /api/launches/{id}", func(w http.ResponseWriter, r *http.Request) {
		detail, err := eng.GetLaunchDetail(r.PathValue("id"))
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if detail == nil {
			writeErr(w, http.StatusNotFound, "launch not found")
			return
		}
		writeJSON(w, http.StatusOK, detail)
	})

	mux.HandleFunc("GET /api/tokens/resolve/{query}", func(w http.ResponseWriter, r *http.Request) {
		detail, err := eng.ResolveLaunch(r.PathValue("query"))
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if detail == nil {
			writeErr(w, http.StatusNotFound, "launch not found")
			return
		}
		writeJSON(w, http.StatusOK, detail)
	})

	mux.HandleFunc("GET /api/wallets/{address}/balances", func(w http.ResponseWriter, r *http.Request) {
		ov, err := eng.GetWalletOverview(r.Context(), r.PathValue("address"))
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, ov)
	})

	mux.HandleFunc("POST /api/wallets/{address}/bridge", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			FromRealm  string  `json:"fromRealm"`
			ToRealm    string  `json:"toRealm"`
			AmountUsdc float64 `json:"amountUsdc"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		callerTgID := extractVerifiedTelegramID(r, cfg.TelegramBotToken)
		bt, err := eng.BridgeUSDCForUser(callerTgID, r.PathValue("address"), body.FromRealm, body.ToRealm, body.AmountUsdc)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		ov, _ := eng.GetWalletOverview(r.Context(), r.PathValue("address"))
		writeJSON(w, http.StatusOK, map[string]any{"transfer": bt, "wallet": ov})
	})

	mux.HandleFunc("POST /api/wallets/{address}/faucet", func(w http.ResponseWriter, r *http.Request) {
		evmAdd, coreAdd, err := eng.FaucetTopUp(r.PathValue("address"))
		if err != nil {
			writeErr(w, http.StatusTooManyRequests, err.Error())
			return
		}
		ov, _ := eng.GetWalletOverview(r.Context(), r.PathValue("address"))
		writeJSON(w, http.StatusOK, map[string]any{"addedEvmUsdc": evmAdd, "addedCoreUsdc": coreAdd, "wallet": ov})
	})

	mux.HandleFunc("GET /api/orders", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		items, err := eng.ListLimitOrders(q.Get("address"), q.Get("launchId"), q.Get("status"))
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	})

	mux.HandleFunc("POST /api/orders", func(w http.ResponseWriter, r *http.Request) {
		var in CreateOrderInput
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		in.TelegramID = extractVerifiedTelegramID(r, cfg.TelegramBotToken)
		ord, err := eng.CreateLimitOrder(in)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, ord)
	})

	mux.HandleFunc("DELETE /api/orders/{id}", func(w http.ResponseWriter, r *http.Request) {
		if err := eng.CancelLimitOrder(r.PathValue("id"), r.URL.Query().Get("address")); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	mux.HandleFunc("GET /api/launches/{id}/quote", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		side := "BUY"
		if q.Get("side") == "SELL" {
			side = "SELL"
		}
		amt, err := strconv.ParseFloat(q.Get("amount"), 64)
		if err != nil || amt <= 0 {
			writeErr(w, http.StatusBadRequest, "positive amount required")
			return
		}
		quote, err := eng.PreviewTrade(r.PathValue("id"), side, amt)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, quote)
	})

	mux.HandleFunc("POST /api/launches/{id}/trade", func(w http.ResponseWriter, r *http.Request) {
		var in TradeRequestInput
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		in.CallerTelegramID = extractVerifiedTelegramID(r, cfg.TelegramBotToken)
		in.VerifiedWebAddress = extractVerifiedWebAddress(r, cfg.WalletEncKey)
		trade, launch, err := eng.ExecuteTrade(r.PathValue("id"), in)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"trade": trade, "launch": launch})
	})

	mux.HandleFunc("POST /api/launches/{id}/trade/prepare", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			TraderAddress string  `json:"traderAddress"`
			AmountUsdc    float64 `json:"amountUsdc"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		verifiedWebAddr := extractVerifiedWebAddress(r, cfg.WalletEncKey)
		prep, err := eng.PrepareWebBuy(r.Context(), verifiedWebAddr, r.PathValue("id"), body.TraderAddress, body.AmountUsdc)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, prep)
	})

	mux.HandleFunc("POST /api/launches/{id}/trade/submit", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			IntentID     string `json:"intentId"`
			L1Sig        string `json:"l1Sig"`
			SignedTxInfo string `json:"signedTxInfo"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		verifiedWebAddr := extractVerifiedWebAddress(r, cfg.WalletEncKey)
		trade, launch, err := eng.SubmitSignedWebBuy(r.Context(), verifiedWebAddr, r.PathValue("id"), body.IntentID, body.L1Sig, body.SignedTxInfo)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"trade": trade, "launch": launch})
	})

	mux.HandleFunc("GET /api/launches/{id}/migration-snapshot", func(w http.ResponseWriter, r *http.Request) {
		snap, err := eng.ExportMigrationSnapshot(r.Context(), r.PathValue("id"))
		if err != nil {
			writeErr(w, http.StatusNotFound, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, snap)
	})

	mux.HandleFunc("POST /api/launches/{id}/migrate-evm", func(w http.ResponseWriter, r *http.Request) {
		var body MigrateEvmRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		verifiedWebAddr := extractVerifiedWebAddress(r, cfg.WalletEncKey)
		res, err := eng.ExecuteEvmMigration(r.Context(), r.PathValue("id"), verifiedWebAddr, body)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, res)
	})

	mux.HandleFunc("POST /api/launches/{id}/rewards/claim", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			HolderAddress string `json:"holderAddress"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		callerTgID := extractVerifiedTelegramID(r, cfg.TelegramBotToken)
		verifiedWebAddr := extractVerifiedWebAddress(r, cfg.WalletEncKey)
		res, err := eng.ClaimRewardsForCaller(r.PathValue("id"), body.HolderAddress, callerTgID, verifiedWebAddr)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, res)
	})

	mux.HandleFunc("GET /api/stream", func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			writeErr(w, http.StatusInternalServerError, "streaming unsupported")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache, no-transform")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("Access-Control-Allow-Origin", "*")

		// Parse optional topic subscriptions: ?topics=launches,markets,market:1,wallet:0x...
		rawTopics := strings.TrimSpace(r.URL.Query().Get("topics"))
		var topics []string
		var watchedIDs []int
		var watchedWallets []string
		if rawTopics != "" {
			for _, t := range strings.Split(rawTopics, ",") {
				t = strings.TrimSpace(strings.ToLower(t))
				if t == "" {
					continue
				}
				topics = append(topics, t)
				if strings.HasPrefix(t, "market:") {
					if mid, err := strconv.Atoi(strings.TrimPrefix(t, "market:")); err == nil && mid >= 0 {
						watchedIDs = append(watchedIDs, mid)
					}
				} else if strings.HasPrefix(t, "wallet:") {
					addr := strings.TrimPrefix(t, "wallet:")
					if evmAddrRe.MatchString(addr) {
						watchedWallets = append(watchedWallets, addr)
					}
				}
			}
		}

		// Activate upstream Lighter WebSocket channels on-demand for any subscribed market:{id} and wallet:{addr}
		var relMu sync.Mutex
		var releases []func()
		streamClosed := false
		addRelease := func(fn func()) {
			if fn == nil {
				return
			}
			relMu.Lock()
			if streamClosed {
				relMu.Unlock()
				fn()
				return
			}
			releases = append(releases, fn)
			relMu.Unlock()
		}
		if lighter.stream != nil {
			for _, mid := range watchedIDs {
				addRelease(lighter.stream.WatchMarket(mid))
			}
			for _, wAddr := range watchedWallets {
				addr := wAddr
				if cached, ok := lighter.GetCachedCoreAccount(addr); ok && cached.Found && cached.AccountIndex > 0 {
					addRelease(lighter.stream.WatchAccount(addr, cached.AccountIndex))
				} else {
					go func() {
						snap := lighter.FetchCoreAccount(r.Context(), addr)
						if snap.Found && snap.AccountIndex > 0 {
							addRelease(lighter.stream.WatchAccount(addr, snap.AccountIndex))
						}
					}()
				}
			}
		}
		defer func() {
			relMu.Lock()
			streamClosed = true
			toRelease := releases
			releases = nil
			relMu.Unlock()
			for _, rel := range toRelease {
				rel()
			}
		}()

		ch := hub.Subscribe(topics...)
		defer hub.Unsubscribe(ch)

		_, _ = fmt.Fprintf(w, "data: {\"type\":\"CONNECTED\",\"ts\":%d}\n\n", time.Now().UnixMilli())
		flusher.Flush()

		// Push instant cached orderbook + recent trades snapshots for watched markets (zero wait)
		if lighter.stream != nil && len(watchedIDs) > 0 {
			for _, mid := range watchedIDs {
				book := lighter.stream.GetOrderBook(r.Context(), mid)
				if len(book.Asks) > 0 || len(book.Bids) > 0 {
					if b, err := json.Marshal(map[string]any{
						"type":    "ORDERBOOK_UPDATE",
						"topic":   fmt.Sprintf("market:%d", mid),
						"payload": book,
						"ts":      time.Now().UnixMilli(),
					}); err == nil {
						_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
					}
				}
				if trs := lighter.stream.GetRecentTrades(r.Context(), mid); len(trs) > 0 {
					if b, err := json.Marshal(map[string]any{
						"type":    "MARKET_TRADE",
						"topic":   fmt.Sprintf("market:%d", mid),
						"payload": map[string]any{"marketId": mid, "trades": trs[:minInt(len(trs), 30)]},
						"ts":      time.Now().UnixMilli(),
					}); err == nil {
						_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
					}
				}
			}
			flusher.Flush()
		}

		ping := time.NewTicker(20 * time.Second)
		defer ping.Stop()

		for {
			select {
			case <-r.Context().Done():
				return
			case msg, ok := <-ch:
				if !ok {
					return
				}
				_, _ = fmt.Fprintf(w, "data: %s\n\n", msg)
				flusher.Flush()
			case <-ping.C:
				_, _ = fmt.Fprintf(w, ": ping %d\n\n", time.Now().UnixMilli())
				flusher.Flush()
			}
		}
	})

	if cfg.ServeStatic && cfg.WebDistDir != "" {
		fs := http.FileServer(http.Dir(cfg.WebDistDir))
		indexPath := filepath.Join(cfg.WebDistDir, "index.html")
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/api") {
				writeErr(w, http.StatusNotFound, "not found")
				return
			}
			clean := filepath.Clean(strings.TrimPrefix(r.URL.Path, "/"))
			if clean != "." && clean != "" {
				if st, err := os.Stat(filepath.Join(cfg.WebDistDir, clean)); err == nil && !st.IsDir() {
					lowerPath := strings.ToLower(r.URL.Path)
					if strings.HasPrefix(r.URL.Path, "/assets/") || strings.HasPrefix(r.URL.Path, "/fonts/") {
						w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
					} else if strings.HasPrefix(r.URL.Path, "/tokens/") ||
						strings.HasSuffix(lowerPath, ".webp") ||
						strings.HasSuffix(lowerPath, ".png") ||
						strings.HasSuffix(lowerPath, ".ico") ||
						strings.HasSuffix(lowerPath, ".svg") {
						w.Header().Set("Cache-Control", "public, max-age=604800, stale-while-revalidate=86400")
					}
					fs.ServeHTTP(w, r)
					return
				}
			}
			w.Header().Set("Cache-Control", "no-cache")
			http.ServeFile(w, r, indexPath)
		})
	}

	return withCORS(withGzip(mux))
}

var gzipWriterPool = sync.Pool{
	New: func() any {
		gw, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
		return gw
	},
}

type gzipResponseWriter struct {
	http.ResponseWriter
	gw        *gzip.Writer
	wroteBody bool
	noBody    bool
}

func (g *gzipResponseWriter) WriteHeader(code int) {
	if code == http.StatusNoContent || code == http.StatusNotModified {
		g.noBody = true
		g.Header().Del("Content-Encoding")
	} else {
		g.Header().Del("Content-Length")
	}
	g.ResponseWriter.WriteHeader(code)
}

func (g *gzipResponseWriter) Write(b []byte) (int, error) {
	if g.noBody {
		return 0, nil
	}
	g.wroteBody = true
	return g.gw.Write(b)
}

func shouldSkipGzip(path string) bool {
	if strings.HasPrefix(path, "/api/stream") ||
		strings.HasPrefix(path, "/api/avatars/") && path != "/api/avatars/bundle" ||
		strings.HasPrefix(path, "/api/pnl-card/") ||
		strings.HasPrefix(path, "/uploads/") {
		return true
	}
	lower := strings.ToLower(path)
	return strings.HasSuffix(lower, ".png") ||
		strings.HasSuffix(lower, ".jpg") ||
		strings.HasSuffix(lower, ".jpeg") ||
		strings.HasSuffix(lower, ".webp") ||
		strings.HasSuffix(lower, ".woff2") ||
		strings.HasSuffix(lower, ".ico")
}

func withGzip(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead || r.Method == http.MethodOptions ||
			!strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") ||
			shouldSkipGzip(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Add("Vary", "Accept-Encoding")
		w.Header().Set("Content-Encoding", "gzip")
		gw := gzipWriterPool.Get().(*gzip.Writer)
		gw.Reset(w)
		grw := &gzipResponseWriter{ResponseWriter: w, gw: gw}
		defer func() {
			if grw.wroteBody {
				_ = gw.Close()
			}
			gw.Reset(io.Discard)
			gzipWriterPool.Put(gw)
		}()
		next.ServeHTTP(grw, r)
	})
}

func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Telegram-Init-Data, X-LightFun-Session")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
