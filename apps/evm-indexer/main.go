package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	cfg := LoadConfig()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	// Wait gracefully for PostgreSQL on cold container start
	var store *Store
	var err error
	for attempt := 1; attempt <= 20; attempt++ {
		store, err = NewStore(ctx, cfg)
		if err == nil {
			break
		}
		log.Printf("[startup] waiting for PostgreSQL (attempt %d/20): %v", attempt, err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(1500 * time.Millisecond):
		}
	}
	if err != nil {
		log.Fatalf("[startup] PostgreSQL unavailable: %v", err)
	}
	defer store.Close()

	sse := NewSSEHub()
	rpc := NewRPCClient(cfg.EvmRPCHTTP)

	var idx *Indexer
	oracle := NewRefPriceOracle(cfg, func() {
		if idx != nil {
			idx.RefreshPricingFromOracle()
		}
	})
	idx = NewIndexer(cfg, store, rpc, oracle, sse)

	oracle.Start(ctx)
	go idx.Start(ctx)

	srv := &http.Server{
		Addr:              cfg.Host + ":" + cfg.Port,
		Handler:           NewHTTPHandler(idx, store, sse),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Printf("[http] lighter-evm-indexer listening on %s (chain=%d, ws=%s)", srv.Addr, cfg.EvmChainID, cfg.EvmRPCWS)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("[http] server error: %v", err)
		}
	}()

	<-ctx.Done()
	log.Printf("[shutdown] draining server...")
	shCtx, shCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shCancel()
	_ = srv.Shutdown(shCtx)
}
