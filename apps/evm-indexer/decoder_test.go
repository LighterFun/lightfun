package main

import (
	"math"
	"math/big"
	"testing"
)

func TestDecodeUniV2SwapAndSync(t *testing.T) {
	// Real Lighter EVM Devnet Swap log from WETH/TKA pool (block 367845)
	topics := []string{
		TopicUniV2Swap,
		"0x00000000000000000000000035dbac8f22ca04d2be8c84aaaa2a11106bca4e87",
		"0x00000000000000000000000035dbac8f22ca04d2be8c84aaaa2a11106bca4e87",
	}
	data := "0x0000000000000000000000000000000000000000000000000000048c27395000" +
		"0000000000000000000000000000000000000000000000000000000000000000" +
		"0000000000000000000000000000000000000000000000000000000000000000" +
		"000000000000000000000000000000000000000000000000269a7b674c37ac71c"

	// Pad 4th word to 64 hex chars cleanly (trim extra leading 0 if any)
	data = "0x0000000000000000000000000000000000000000000000000000048c27395000" +
		"0000000000000000000000000000000000000000000000000000000000000000" +
		"0000000000000000000000000000000000000000000000000000000000000000" +
		"00000000000000000000000000000000000000000000000269a7b674c37ac71c"

	sw, ok := DecodeUniV2Swap(topics, data)
	if !ok {
		t.Fatalf("expected UniV2 swap decode success")
	}
	if sw.Sender != "0x35dbac8f22ca04d2be8c84aaaa2a11106bca4e87" {
		t.Fatalf("unexpected sender: %s", sw.Sender)
	}
	if sw.Amount0In.Cmp(big.NewInt(5000000000000)) != 0 {
		t.Fatalf("unexpected amount0In: %s", sw.Amount0In.String())
	}
	if sw.Amount1Out.Sign() <= 0 {
		t.Fatalf("expected positive amount1Out")
	}

	syncData := "0x00000000000000000000000000000000000000000000000000000000000f4240" +
		"0000000000000000000000000000000000000000000000000de0b6b3a7640000"
	r0, r1, ok := DecodeUniV2Sync(syncData)
	if !ok || r0.Int64() != 1_000_000 || bigIntToFloat(r1, 18) != 1.0 {
		t.Fatalf("unexpected sync decode: r0=%v r1=%v", r0, r1)
	}
}

func TestSolveTwoHopTokenUSDPrices(t *testing.T) {
	cfg := LoadConfig()
	oracle := NewRefPriceOracle(cfg, nil)
	oracle.ethUsd = 2000.0
	oracle.litUsd = 2.5

	tka := "0xd406c5e35a52f1e81e79dd84ff34e2d78a3adf81"
	tkb := "0xa2594f049bf37aab27215ae744b3716c53ce7198"

	pools := []PoolGraphEntry{
		{
			Address:  "0xa986b1af9f6aa19d6d6cdf65b960bdc97773bc92",
			DexType:  "UNIV2",
			Token0:   cfg.WETHAddress,
			Token1:   tka,
			Reserve0: 1.0,    // 1 WETH = $2000
			Reserve1: 1000.0, // 1000 TKA => TKA = $2.00
		},
		{
			Address:  "0x97eb0a4a86bd59bf5543001831db9c2ffd1a8a0c",
			DexType:  "UNIV2",
			Token0:   tkb,
			Token1:   tka,
			Reserve0: 200.0, // 200 TKB
			Reserve1: 600.0, // 600 TKA ($1200) => TKB = $6.00
		},
	}

	px, liq := SolveTokenUSDPrices(oracle, pools)
	if math.Abs(px[tka]-2.0) > 1e-6 {
		t.Fatalf("expected TKA=$2.00, got %.6f", px[tka])
	}
	if math.Abs(px[tkb]-6.0) > 1e-6 {
		t.Fatalf("expected TKB=$6.00 (2-hop), got %.6f", px[tkb])
	}
	if math.Abs(liq[pools[0].Address]-4000.0) > 1e-3 {
		t.Fatalf("expected WETH/TKA TVL=$4000, got %.2f", liq[pools[0].Address])
	}
	if math.Abs(liq[pools[1].Address]-2400.0) > 1e-3 {
		t.Fatalf("expected TKB/TKA TVL=$2400, got %.2f", liq[pools[1].Address])
	}
}

func TestTraderMovingAverageAccounting(t *testing.T) {
	// Buy 100 @ $2.00 ($200) -> Buy 100 @ $4.00 ($400) => avgBuy = $3.00
	bt, bu, bc, st, su, sc, avg, pnl, vol := ComputeTraderAccountingStep(0, 0, 0, 0, 0, 0, 0, 0, 0, "BUY", 100, 200, 2.0)
	bt, bu, bc, st, su, sc, avg, pnl, vol = ComputeTraderAccountingStep(bt, bu, bc, st, su, sc, avg, pnl, vol, "BUY", 100, 400, 4.0)
	if math.Abs(avg-3.0) > 1e-6 || bc != 2 {
		t.Fatalf("expected avg=$3.00 buyCount=2, got avg=%.4f bc=%d", avg, bc)
	}
	// Sell 50 @ $5.00 ($250) => realized PnL = (5 - 3) * 50 = +$100
	bt, bu, bc, st, su, sc, avg, pnl, vol = ComputeTraderAccountingStep(bt, bu, bc, st, su, sc, avg, pnl, vol, "SELL", 50, 250, 5.0)
	if math.Abs(pnl-100.0) > 1e-6 || sc != 1 || math.Abs(vol-850.0) > 1e-6 {
		t.Fatalf("expected realizedPnl=$100 sellCount=1 vol=$850, got pnl=%.4f sc=%d vol=%.2f", pnl, sc, vol)
	}
}
