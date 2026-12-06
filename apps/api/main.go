package main

import (
	"context"
	"log"
	"net/http"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	cfg := LoadConfig()
	if err := cfg.ValidateSecurity(); err != nil {
		log.Fatalf("security config: %v", err)
	}

	db, err := OpenDB(cfg.DBPath)
	if err != nil {
		log.Fatalf("db open: %v", err)
	}
	defer db.Close()
	if !cfg.AllowPaperTrading {
		ResetSimulatedBalances(db)
		if !cfg.SeedDemoLaunches {
			PurgeDemoLaunches(db)
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	hub := NewEventHub()
	lighter := NewLighterClient(cfg)
	candles := NewCandleStore(db, lighter, hub)
	stream := NewLighterStream(cfg.LighterWSURL, lighter, candles, hub)
	lighter.AttachRealtime(candles, stream)

	lighter.SyncOnce(ctx)
	evmRelay := NewEvmIndexerClient(cfg.EvmIndexerURL, hub)
	if evmRelay.Enabled() {
		evmRelay.StartRelay(ctx)
	} else {
		go lighter.CheckEvmRPC(ctx)
	}
	lighter.StartPolling(ctx)
	stream.Start(ctx)
	candles.Start(ctx, cfg.EnableBackfill)

	eng := NewEngine(cfg, db, lighter, hub)
	stream.SetAccountUpdateHook(eng.HandleWSAccountUpdate)
	eng.SeedInitialEcosystem()
	eng.vaults.Start(ctx)
	eng.StartCycleLoop(ctx)
	eng.StartReconcileLoop(ctx)

	bot := NewBot(cfg, eng, lighter, hub)
	lighter.AttachDiscoveryHooks(hub, func(newPerps []LighterPerpMarket, newSpots []LighterSpotMarket) {
		if bot.emojis != nil {
			bot.emojis.WarmNewMarkets(ctx, newPerps, newSpots)
		}
	})
	bot.Start(ctx)
	depositWatcher := NewDepositWatcher(db, eng, lighter, hub, bot)
	eng.AttachDepositWatcher(depositWatcher)
	go depositWatcher.Start(ctx)
	go PrewarmPnLCardAssets()
	go bot.PrewarmActiveWallets(ctx)
	if bot.emojis != nil {
		go bot.emojis.PrewarmWebAvatars(ctx, lighter)
	}

	srv := &http.Server{
		Addr:              cfg.Host + ":" + cfg.Port,
		Handler:           NewRouter(cfg, eng, lighter, hub, bot.emojis),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		<-ctx.Done()
		shCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shCtx)
	}()

	log.Printf("lightfun-api listening on %s (settlement=%s creationFee=$%.2f vaultPoolTarget=%d)",
		srv.Addr, eng.settlement.Mode(), cfg.LaunchCreationFeeUSDC, cfg.VaultPoolTarget)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("server: %v", err)
	}
}
