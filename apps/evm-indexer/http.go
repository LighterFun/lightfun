package main

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
)

func NewHTTPHandler(idx *Indexer, store *Store, sse *SSEHub) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /v1/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, idx.Health(r.Context()))
	})

	mux.HandleFunc("GET /v1/tokens", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		items, err := store.ListTokens(r.Context(), q.Get("search"), q.Get("sort"))
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"chainId": idx.cfg.EvmChainID,
			"count":   len(items),
			"items":   items,
		})
	})

	mux.HandleFunc("GET /v1/tokens/{address}", func(w http.ResponseWriter, r *http.Request) {
		addr := strings.TrimSpace(r.PathValue("address"))
		detail, err := store.GetTokenDetail(r.Context(), addr)
		if err != nil {
			writeErr(w, http.StatusNotFound, "token not found")
			return
		}
		writeJSON(w, http.StatusOK, detail)
	})

	mux.HandleFunc("GET /v1/tokens/{address}/trades", func(w http.ResponseWriter, r *http.Request) {
		resolved, err := store.ResolveTokenAddress(r.Context(), r.PathValue("address"))
		if err != nil {
			writeErr(w, http.StatusNotFound, "token not found")
			return
		}
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		items, err := store.GetTokenTrades(r.Context(), resolved, limit)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	})

	mux.HandleFunc("GET /v1/tokens/{address}/candles", func(w http.ResponseWriter, r *http.Request) {
		resolved, err := store.ResolveTokenAddress(r.Context(), r.PathValue("address"))
		if err != nil {
			writeErr(w, http.StatusNotFound, "token not found")
			return
		}
		tf := strings.TrimSpace(r.URL.Query().Get("tf"))
		if tf == "" {
			tf = "15m"
		}
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		var endTsMs int64
		if rawEnd := strings.TrimSpace(r.URL.Query().Get("endTs")); rawEnd != "" {
			if parsed, pErr := strconv.ParseInt(rawEnd, 10, 64); pErr == nil && parsed > 0 {
				if parsed < 1e12 {
					parsed *= 1000
				}
				endTsMs = parsed
			}
		}
		items, err := store.GetTokenCandlesBefore(r.Context(), resolved, tf, limit, endTsMs)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"tf": tf, "items": items})
	})

	mux.HandleFunc("GET /v1/tokens/{address}/holders", func(w http.ResponseWriter, r *http.Request) {
		resolved, err := store.ResolveTokenAddress(r.Context(), r.PathValue("address"))
		if err != nil {
			writeErr(w, http.StatusNotFound, "token not found")
			return
		}
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		items, err := store.GetTokenHolders(r.Context(), resolved, limit)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	})

	mux.HandleFunc("GET /v1/tokens/{address}/traders", func(w http.ResponseWriter, r *http.Request) {
		resolved, err := store.ResolveTokenAddress(r.Context(), r.PathValue("address"))
		if err != nil {
			writeErr(w, http.StatusNotFound, "token not found")
			return
		}
		q := r.URL.Query()
		limit, _ := strconv.Atoi(q.Get("limit"))
		items, err := store.GetTokenTraders(r.Context(), resolved, q.Get("sort"), limit)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	})

	mux.Handle("GET /v1/stream", sse)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		mux.ServeHTTP(w, r)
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
