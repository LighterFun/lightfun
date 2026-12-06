package main

import (
	"bytes"
	"image"
	"image/color"
	_ "image/jpeg"
	"image/png"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/image/font"
)

func TestChartYAxisDollarAlignmentWithCurrentPricePill(t *testing.T) {
	// Verify left side-bearing of "$" in Medium vs Bold at chartAxisFontSize
	fontDrawMu.Lock()
	medFace := getFaceLocked(weightMedium, chartAxisFontSize)
	boldFace := getFaceLocked(weightBold, chartAxisFontSize)
	medBounds, _ := font.BoundString(medFace, "$")
	boldBounds, _ := font.BoundString(boldFace, "$")
	fontDrawMu.Unlock()
	t.Logf("$ bounds at %dpx: medium Min.X=%v (%dpx), bold Min.X=%v (%dpx)",
		chartAxisFontSize, medBounds.Min.X, medBounds.Min.X.Floor(), boldBounds.Min.X, boldBounds.Min.X.Floor())

	now := time.Date(2026, 12, 1, 16, 42, 0, 0, time.UTC).UnixMilli()

	// Helper: find leftmost inked pixel X in a horizontal band [y0, y1) inside [xMin, xMax)
	// matching a predicate on RGBA color.
	findLeftmostX := func(img *image.RGBA, xMin, xMax, y0, y1 int, match func(color.RGBA) bool) int {
		for x := xMin; x < xMax; x++ {
			for y := y0; y < y1; y++ {
				if match(img.RGBAAt(x, y)) {
					return x
				}
			}
		}
		return -1
	}

	// Helper: render a chart and inspect pixel-level alignment between the pill's "$" and every visible Y-axis tick's "$".
	verifyChart := func(t *testing.T, name string, opts chartRenderOpts, minP, maxP float64, pxStr string, savePath string) {
		t.Helper()
		raw, err := renderUnifiedCandlesChart(opts)
		if err != nil {
			t.Fatalf("%s: render failed: %v", name, err)
		}
		if savePath != "" {
			if err := os.WriteFile(savePath, raw, 0o644); err != nil {
				t.Fatalf("%s: write preview failed: %v", name, err)
			}
		}
		dec, err := png.Decode(bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("%s: decode png: %v", name, err)
		}
		rgba, ok := dec.(*image.RGBA)
		if !ok {
			t.Fatalf("%s: expected *image.RGBA", name)
		}

		const W, padT, padB, rightEdge = 1280, 110, 626, 1280 - 36
		const plotTopPad, plotBotPad = 46, 76
		plotH := float64(padB - padT - plotTopPad - plotBotPad)

		layout := measureChartYAxisLayout(rightEdge, minP, maxP, pxStr, opts.FormatValue)
		if layout.pillX0 < layout.padR+chartAxisGap {
			t.Fatalf("%s: pill overlaps chart gap: padR=%d pillX0=%d", name, layout.padR, layout.pillX0)
		}
		if layout.pillX1 > rightEdge {
			t.Fatalf("%s: pill exceeds rightEdge: pillX1=%d rightEdge=%d", name, layout.pillX1, rightEdge)
		}

		// Locate pill vertical band and leftmost dark text pixel inside the bright green/red pill.
		lastC := opts.Candles[len(opts.Candles)-1].C
		norm := (lastC - minP) / math.Max(1e-18, maxP-minP)
		ly := padT + plotTopPad + int(math.Round((1-norm)*plotH))
		pillCenterY := maxInt(padT+18, minInt(padB-18, ly))

		// Compare normalized text ink coverage (0..1) so Bold dark-on-green and Medium grey-on-black
		// are measured at the exact same coverage threshold (50% = visual stroke edge).
		pillCoverage := func(c color.RGBA) float64 {
			if opts.HasChange && opts.ChangePct < 0 {
				// colWhite (244) over colRed (255,51,92) -> green channel goes 51 -> 244
				return float64(int(c.G)-int(colRed.G)) / float64(int(colWhite.G)-int(colRed.G))
			}
			// colBg (9) over colGreen (60,255,178) -> green channel goes 255 -> 9
			return float64(int(colGreen.G)-int(c.G)) / float64(int(colGreen.G)-int(colBg.G))
		}
		tickCoverage := func(c color.RGBA) float64 {
			// colMuted (142,145,156) over colBg (9,9,11) -> sum goes 29 -> 443
			return float64(int(c.R)+int(c.G)+int(c.B)-29) / float64(int(colMuted.R)+int(colMuted.G)+int(colMuted.B)-29)
		}

		pillTextLeftX := findLeftmostX(rgba, layout.pillX0+2, layout.pillX1-2, pillCenterY-10, pillCenterY+11, func(c color.RGBA) bool {
			return pillCoverage(c) >= 0.5
		})
		if pillTextLeftX < 0 {
			t.Fatalf("%s: could not locate pill text pixels", name)
		}

		// Verify every visible Y-axis tick label starts at the exact same pixel X as the pill text
		// and does not exceed rightEdge.
		checkedTicks := 0
		for i := 0; i <= 5; i++ {
			frac := float64(i) / 5.0
			y := padT + plotTopPad + int(math.Round(frac*plotH))
			if int(math.Abs(float64(y-pillCenterY))) < 32 {
				continue
			}
			tickLeftX := findLeftmostX(rgba, layout.padR+4, W, y-10, y+11, func(c color.RGBA) bool {
				return tickCoverage(c) >= 0.5
			})
			if tickLeftX < 0 {
				t.Fatalf("%s: tick %d at y=%d not found", name, i, y)
			}
			if tickLeftX != pillTextLeftX {
				t.Errorf("%s: tick %d (y=%d) leftmost 50%%-ink pixel X=%d != pill leftmost 50%%-ink pixel X=%d (layout.axisTextX=%d)",
					name, i, y, tickLeftX, pillTextLeftX, layout.axisTextX)
			}
			// Check rightmost inked pixel does not exceed rightEdge (+1px AA tolerance)
			tickRightX := -1
			for x := W - 1; x >= layout.padR+4; x-- {
				for yy := y - 10; yy < y+11; yy++ {
					if tickCoverage(rgba.RGBAAt(x, yy)) >= 0.5 {
						tickRightX = x
						break
					}
				}
				if tickRightX >= 0 {
					break
				}
			}
			if tickRightX > rightEdge+1 {
				t.Errorf("%s: tick %d rightmost pixel X=%d exceeds rightEdge=%d", name, i, tickRightX, rightEdge)
			}
			checkedTicks++
		}
		if checkedTicks < 4 {
			t.Fatalf("%s: expected at least 4 visible ticks, checked %d", name, checkedTicks)
		}
		t.Logf("%s: OK (padR=%d pill=[%d,%d] axisTextX=%d pillInkX=%d ticks=%d)",
			name, layout.padR, layout.pillX0, layout.pillX1, layout.axisTextX, pillTextLeftX, checkedTicks)
	}

	// 1. Exact BTC5X flat chart case from user screenshot ($24.99K)
	btc5xCandles := []LighterCandle{
		{T: now, O: 24990, H: 24990, L: 24990, C: 24990},
		{T: now + 300_000, O: 24990, H: 24990, L: 24990, C: 24990},
	}
	flatPad := 24990 * 0.04
	verifyChart(t, "BTC5X_flat_24.99K", chartRenderOpts{
		Symbol:      "BTC5X",
		Subtitle:    "Perp-Backed",
		TF:          "5m",
		Candles:     btc5xCandles,
		ChangePct:   0,
		HasChange:   true,
		FormatValue: fmtCompactUSD,
		HeaderValue: "$24.99K",
		RightAnchor: true,
	}, 24990-flatPad, 24990+flatPad, "$24.99K", os.Getenv("CHART_PREVIEW_BTC5X"))

	// 2. Digit-boundary crossing ($98.50K pill vs $102.50K top tick)
	crossCandles := []LighterCandle{
		{T: now, O: 96000, H: 102000, L: 95000, C: 98500},
		{T: now + 300_000, O: 98500, H: 102500, L: 96000, C: 98500},
	}
	crossPad := (102500.0 - 95000.0) * 0.08
	verifyChart(t, "boundary_98.5K_to_102.5K", chartRenderOpts{
		Symbol:      "TEST",
		Subtitle:    "Perp-Backed",
		TF:          "5m",
		Candles:     crossCandles,
		ChangePct:   2.6,
		HasChange:   true,
		FormatValue: fmtCompactUSD,
		RightAnchor: true,
	}, 95000-crossPad, 102500+crossPad, "$98.50K", os.Getenv("CHART_PREVIEW_CROSS"))

	// 3. Price format crossing $1,000 ($1,005.0 pill vs $995.xxxx wider tick)
	fmtCrossCandles := []LighterCandle{
		{T: now, O: 996, H: 1010, L: 995, C: 1005},
		{T: now + 300_000, O: 1005, H: 1012, L: 998, C: 1005},
	}
	fmtPad := (1012.0 - 995.0) * 0.08
	verifyChart(t, "perp_1005_vs_995_decimals", chartRenderOpts{
		Symbol:      "ETH",
		Subtitle:    "50x",
		TF:          "15m",
		Candles:     fmtCrossCandles,
		ChangePct:   0.9,
		HasChange:   true,
		FormatValue: fmtChartPrice,
	}, 995-fmtPad, 1012+fmtPad, "$1,005.0", os.Getenv("CHART_PREVIEW_PERP"))

	// 4. Negative change (red pill with white text)
	redCandles := []LighterCandle{
		{T: now, O: 62000, H: 62500, L: 60000, C: 60400},
		{T: now + 300_000, O: 60400, H: 61000, L: 59800, C: 60100},
	}
	redPad := (62500.0 - 59800.0) * 0.08
	verifyChart(t, "perp_red_pill", chartRenderOpts{
		Symbol:      "BTC",
		Subtitle:    "50x",
		TF:          "15m",
		Candles:     redCandles,
		ChangePct:   -3.06,
		HasChange:   true,
		FormatValue: fmtChartPrice,
	}, 59800-redPad, 62500+redPad, "$60,100.0", "")
}

func loadOptionalIcon(pathOrURL string) image.Image {
	if pathOrURL == "" {
		return nil
	}
	if len(pathOrURL) > 8 && (pathOrURL[:7] == "http://" || pathOrURL[:8] == "https://") {
		c := &http.Client{Timeout: 5 * time.Second}
		resp, err := c.Get(pathOrURL)
		if err != nil {
			return nil
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil
		}
		img, _, err := image.Decode(resp.Body)
		if err != nil {
			return nil
		}
		return img
	}
	raw, err := os.ReadFile(pathOrURL)
	if err != nil {
		return nil
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	return img
}

func TestRenderUnifiedPnLCards(t *testing.T) {
	previewDir := os.Getenv("PNL_PREVIEW_DIR")
	var litIcon, btcIcon, lfunIcon image.Image
	if previewDir != "" {
		_ = os.MkdirAll(previewDir, 0o755)
		litIcon = loadOptionalIcon("https://assets.lighter.xyz/fe/token/lit.png")
		btcIcon = loadOptionalIcon("https://assets.lighter.xyz/fe/token/btc.png")
		lfunIcon = loadOptionalIcon(filepath.Join("..", "web", "public", "tokens", "lfun.png"))
	}

	cases := []struct {
		name   string
		render func() ([]byte, error)
	}{
		{
			name: "pnl_perp_profit",
			render: func() ([]byte, error) {
				return RenderCorePnLCardPNG(&CorePositionView{
					MarketID:         120,
					Symbol:           "LIT",
					MarketKind:       "PERP",
					Side:             "LONG",
					SizeBase:         23600,
					EntryPrice:       2.1101,
					MarkPrice:        4.2148,
					NotionalUsd:      99469,
					MarginUsd:        10000,
					Leverage:         5,
					UnrealizedPnlUsd: 49670,
					UnrealizedPnlPct: 496.7,
				}, "0x1234567890abcdef1234567890abcdef12345678", litIcon)
			},
		},
		{
			name: "pnl_perp_loss",
			render: func() ([]byte, error) {
				return RenderCorePnLCardPNG(&CorePositionView{
					MarketID:         1,
					Symbol:           "BTC",
					MarketKind:       "PERP",
					Side:             "SHORT",
					SizeBase:         1.15,
					EntryPrice:       43250,
					MarkPrice:        44328,
					NotionalUsd:      50977,
					MarginUsd:        5000,
					Leverage:         10,
					UnrealizedPnlUsd: -1240,
					UnrealizedPnlPct: -24.8,
				}, "0x1234567890abcdef1234567890abcdef12345678", btcIcon)
			},
		},
		{
			name: "pnl_spot",
			render: func() ([]byte, error) {
				return RenderCorePnLCardPNG(&CorePositionView{
					MarketID:         2049,
					Symbol:           "LIT/USDC",
					MarketKind:       "SPOT",
					Side:             "SPOT",
					SizeBase:         1265.95,
					EntryPrice:       1.9748,
					MarkPrice:        3.4282,
					NotionalUsd:      4340,
					UnrealizedPnlUsd: 1840,
					UnrealizedPnlPct: 73.6,
				}, "0x1234567890abcdef1234567890abcdef12345678", litIcon)
			},
		},
		{
			name: "pnl_lightfun",
			render: func() ([]byte, error) {
				return RenderPnLCardWithIconPNG(&PortfolioPosition{
					LaunchID:          "lnch_lfun_demo",
					Symbol:            "LFUN",
					Name:              "LightFun",
					Mode:              "EVM_PERP_BACKED",
					Realm:             "LIGHTER_CORE",
					Balance:           25_000_000,
					PriceUsdc:         0.0001679,
					MarketCapUsdc:     167900,
					ValueUsdc:         4197,
					AvgEntryPriceUsdc: 0.00003204,
					CostBasisUsdc:     801,
					UnrealizedPnlUsdc: 3396,
					UnrealizedPnlPct:  424.0,
				}, "0x1234567890abcdef1234567890abcdef12345678", lfunIcon)
			},
		},
	}

	for _, tc := range cases {
		raw, err := tc.render()
		if err != nil {
			t.Fatalf("%s: render failed: %v", tc.name, err)
		}
		dec, err := png.Decode(bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("%s: decode failed: %v", tc.name, err)
		}
		if dec.Bounds().Dx() != pnlCardW || dec.Bounds().Dy() != pnlCardH {
			t.Fatalf("%s: unexpected size %dx%d, want %dx%d", tc.name, dec.Bounds().Dx(), dec.Bounds().Dy(), pnlCardW, pnlCardH)
		}
		if previewDir != "" {
			outPath := filepath.Join(previewDir, tc.name+".png")
			if err := os.WriteFile(outPath, raw, 0o644); err != nil {
				t.Fatalf("%s: write preview failed: %v", tc.name, err)
			}
			t.Logf("%s saved to %s (%d bytes)", tc.name, outPath, len(raw))
		}
	}
}

func TestRenderPnLBackgroundVariants(t *testing.T) {
	outDir := os.Getenv("PNL_VARIANTS_DIR")
	if outDir == "" {
		t.Skip("PNL_VARIANTS_DIR not set")
	}
	_ = os.MkdirAll(outDir, 0o755)
	litIcon := loadOptionalIcon("https://assets.lighter.xyz/fe/token/lit.png")

	spec := PnLCardSpec{
		Symbol:       "LIT",
		BadgeText:    "LONG 5X",
		BadgeColor:   color.RGBA{60, 255, 178, 255},
		Icon:         litIcon,
		PnlUsd:       49670,
		AvgEntryText: "$2.1101",
		InvestedUsd:  10000,
		TotalUsd:     59670,
		DeltaPct:     496.7,
		HasDelta:     true,
	}

	for _, style := range []string{"oled_clean", "oled_swarm", "hybrid_soft"} {
		bg := buildPnLCardBgVariant(style)
		raw, err := renderUnifiedPnLCardWithBg(spec, bg)
		if err != nil {
			t.Fatalf("%s: %v", style, err)
		}
		outPath := filepath.Join(outDir, "pnl_variant_"+style+".png")
		if err := os.WriteFile(outPath, raw, 0o644); err != nil {
			t.Fatalf("%s write: %v", style, err)
		}
		t.Logf("%s saved to %s (%d bytes)", style, outPath, len(raw))
	}
}
