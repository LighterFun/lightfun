package main

import (
	"bytes"
	_ "embed"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"strings"
	"sync"
	"time"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

//go:embed fonts/SpaceGrotesk-Regular.ttf
var spaceGroteskRegularTTF []byte

//go:embed fonts/SpaceGrotesk-Medium.ttf
var spaceGroteskMediumTTF []byte

//go:embed fonts/SpaceGrotesk-Bold.ttf
var spaceGroteskBoldTTF []byte

type fontWeight int

const (
	weightRegular fontWeight = iota
	weightMedium
	weightBold
)

type fontFaceKey struct {
	w    fontWeight
	size int
}

var (
	fontInitOnce sync.Once
	sgRegular    *opentype.Font
	sgMedium     *opentype.Font
	sgBold       *opentype.Font

	fontDrawMu sync.Mutex
	fontFaces  = make(map[fontFaceKey]font.Face)
)

func initSpaceGroteskFonts() {
	fontInitOnce.Do(func() {
		sgRegular, _ = opentype.Parse(spaceGroteskRegularTTF)
		sgMedium, _ = opentype.Parse(spaceGroteskMediumTTF)
		sgBold, _ = opentype.Parse(spaceGroteskBoldTTF)
	})
}

func getFaceLocked(w fontWeight, size int) font.Face {
	initSpaceGroteskFonts()
	if size < 8 {
		size = 8
	}
	key := fontFaceKey{w: w, size: size}
	if f, ok := fontFaces[key]; ok {
		return f
	}
	var parsed *opentype.Font
	switch w {
	case weightBold:
		parsed = sgBold
	case weightMedium:
		parsed = sgMedium
	default:
		parsed = sgRegular
	}
	if parsed == nil {
		parsed = sgRegular
	}
	if parsed == nil {
		return nil
	}
	f, err := opentype.NewFace(parsed, &opentype.FaceOptions{
		Size:    float64(size),
		DPI:     72,
		Hinting: font.HintingFull,
	})
	if err != nil {
		return nil
	}
	fontFaces[key] = f
	return f
}

func measureTextPx(text string, size int, w fontWeight) int {
	fontDrawMu.Lock()
	defer fontDrawMu.Unlock()
	face := getFaceLocked(w, size)
	if face == nil {
		return len(text) * (size / 2)
	}
	return font.MeasureString(face, text).Ceil()
}

func drawTextTop(img *image.RGBA, x, topY int, text string, size int, w fontWeight, c color.RGBA) {
	fontDrawMu.Lock()
	defer fontDrawMu.Unlock()
	face := getFaceLocked(w, size)
	if face == nil {
		return
	}
	ascent := face.Metrics().Ascent.Ceil()
	d := &font.Drawer{
		Dst:  img,
		Src:  image.NewUniform(c),
		Face: face,
		Dot:  fixed.P(x, topY+ascent),
	}
	d.DrawString(text)
}

func drawTextRightTop(img *image.RGBA, rightX, topY int, text string, size int, w fontWeight, c color.RGBA) {
	fontDrawMu.Lock()
	defer fontDrawMu.Unlock()
	face := getFaceLocked(w, size)
	if face == nil {
		return
	}
	width := font.MeasureString(face, text).Ceil()
	ascent := face.Metrics().Ascent.Ceil()
	d := &font.Drawer{
		Dst:  img,
		Src:  image.NewUniform(c),
		Face: face,
		Dot:  fixed.P(rightX-width, topY+ascent),
	}
	d.DrawString(text)
}

func hasUpperOrDigit(s string) bool {
	for _, r := range s {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			return true
		}
	}
	return false
}

// opticalCenterBaselineLocked returns the baseline Y so that the visual vertical center
// of text aligns precisely with centerY (using cap-height reference "H0" for labels with
// digits/capitals so commas or descenders never skew the optical midline).
func opticalCenterBaselineLocked(face font.Face, text string, centerY int) int {
	ref := text
	if hasUpperOrDigit(text) {
		ref = "H0"
	}
	bounds, _ := font.BoundString(face, ref)
	midOffset := (bounds.Min.Y + bounds.Max.Y) / 2
	return centerY - midOffset.Round()
}

func drawTextMidY(img *image.RGBA, x, centerY int, text string, size int, w fontWeight, c color.RGBA) {
	fontDrawMu.Lock()
	defer fontDrawMu.Unlock()
	face := getFaceLocked(w, size)
	if face == nil {
		return
	}
	baselineY := opticalCenterBaselineLocked(face, text, centerY)
	d := &font.Drawer{
		Dst:  img,
		Src:  image.NewUniform(c),
		Face: face,
		Dot:  fixed.P(x, baselineY),
	}
	d.DrawString(text)
}

func drawTextRightMidY(img *image.RGBA, rightX, centerY int, text string, size int, w fontWeight, c color.RGBA) int {
	fontDrawMu.Lock()
	defer fontDrawMu.Unlock()
	face := getFaceLocked(w, size)
	if face == nil {
		return rightX
	}
	width := font.MeasureString(face, text).Ceil()
	startX := rightX - width
	baselineY := opticalCenterBaselineLocked(face, text, centerY)
	d := &font.Drawer{
		Dst:  img,
		Src:  image.NewUniform(c),
		Face: face,
		Dot:  fixed.P(startX, baselineY),
	}
	d.DrawString(text)
	return startX
}

func drawTextCenterMidY(img *image.RGBA, centerX, centerY int, text string, size int, w fontWeight, c color.RGBA) {
	fontDrawMu.Lock()
	defer fontDrawMu.Unlock()
	face := getFaceLocked(w, size)
	if face == nil {
		return
	}
	width := font.MeasureString(face, text).Ceil()
	baselineY := opticalCenterBaselineLocked(face, text, centerY)
	d := &font.Drawer{
		Dst:  img,
		Src:  image.NewUniform(c),
		Face: face,
		Dot:  fixed.P(centerX-width/2, baselineY),
	}
	d.DrawString(text)
}

func drawTextCenterInBox(img *image.RGBA, x0, y0, x1, y1 int, text string, size int, w fontWeight, c color.RGBA) {
	fontDrawMu.Lock()
	defer fontDrawMu.Unlock()
	face := getFaceLocked(w, size)
	if face == nil {
		return
	}
	width := font.MeasureString(face, text).Ceil()
	x := x0 + (x1-x0-width)/2
	centerY := (y0 + y1) / 2
	baselineY := opticalCenterBaselineLocked(face, text, centerY)
	d := &font.Drawer{
		Dst:  img,
		Src:  image.NewUniform(c),
		Face: face,
		Dot:  fixed.P(x, baselineY),
	}
	d.DrawString(text)
}

var (
	// Neutral obsidian dark surfaces minimize YCbCr 4:2:0 chroma artifacts in Telegram JPEG compression.
	colBg     = color.RGBA{9, 9, 11, 255}
	colCard   = color.RGBA{14, 14, 17, 255}
	colBorder = color.RGBA{36, 37, 42, 255}
	colGrid   = color.RGBA{25, 26, 30, 255}
	colWhite  = color.RGBA{244, 245, 248, 255}
	colMuted  = color.RGBA{142, 145, 156, 255}
	colCyan   = color.RGBA{69, 243, 255, 255}
	colGreen  = color.RGBA{60, 255, 178, 255}
	colRed    = color.RGBA{255, 51, 92, 255}
	colGold   = color.RGBA{245, 201, 92, 255}
)

// RenderTokenChartPNG generates a dark-mode LightFun terminal chart PNG with volume and entry overlay.
func RenderTokenChartPNG(d *LaunchDetail, avgEntry float64, tf ...string) ([]byte, error) {
	return RenderTokenChartWithIconPNG(d, avgEntry, nil, tf...)
}

type chartRenderOpts struct {
	Symbol      string
	Subtitle    string
	TF          string
	Candles     []LighterCandle
	Icon        image.Image
	ChangePct   float64
	HasChange   bool
	FormatValue func(float64) string
	HeaderValue string
	EntryValue  float64
	RightAnchor bool
}

func launchTimeframeMs(tf string) int64 {
	switch strings.ToLower(strings.TrimSpace(tf)) {
	case "1s":
		return 1000
	case "30s":
		return 30_000
	case "1m":
		return 60_000
	case "5m":
		return 5 * 60_000
	case "15m":
		return 15 * 60_000
	case "30m":
		return 30 * 60_000
	case "1h":
		return 60 * 60_000
	case "4h":
		return 4 * 60 * 60_000
	case "1d":
		return 24 * 60 * 60_000
	default:
		return 5 * 60_000
	}
}

func buildLaunchCandles(d *LaunchDetail, tf string) (candles []LighterCandle, mult float64, useMcap bool, chgPct float64) {
	pts := make([]PricePoint, 0, len(d.PriceSeries)+2)
	for _, p := range d.PriceSeries {
		if p.PriceUsdc > 0 {
			pts = append(pts, p)
		}
	}
	if len(pts) == 0 {
		px := d.PriceUsdc
		if px <= 0 {
			px = 0.00001
		}
		ts0 := d.CreatedAt
		ts1 := d.UpdatedAt
		if ts1 <= ts0 {
			ts1 = ts0
		}
		pts = []PricePoint{{Ts: ts0, PriceUsdc: px}, {Ts: ts1, PriceUsdc: px}}
	}
	if d.PriceUsdc > 0 && math.Abs(pts[len(pts)-1].PriceUsdc-d.PriceUsdc)/math.Max(1e-18, d.PriceUsdc) > 1e-6 {
		ts := d.UpdatedAt
		if ts < pts[len(pts)-1].Ts {
			ts = pts[len(pts)-1].Ts
		}
		pts = append(pts, PricePoint{Ts: ts, PriceUsdc: d.PriceUsdc})
	}

	if pts[0].PriceUsdc > 0 {
		lastPx := pts[len(pts)-1].PriceUsdc
		if d.PriceUsdc > 0 {
			lastPx = d.PriceUsdc
		}
		chgPct = ((lastPx - pts[0].PriceUsdc) / pts[0].PriceUsdc) * 100
	}

	mult = 1.0
	if d.TotalSupply > 0 {
		mult = d.TotalSupply
		useMcap = true
	} else if d.PriceUsdc > 0 && d.MarketCapUsdc > 0 {
		mult = d.MarketCapUsdc / d.PriceUsdc
		useMcap = true
	}

	// First try real OHLCV bucketing by the requested timeframe
	bucketMs := launchTimeframeMs(tf)
	bucketed := make([]LighterCandle, 0, len(pts))
	for _, pt := range pts {
		val := pt.PriceUsdc * mult
		if val <= 0 {
			continue
		}
		bTs := pt.Ts
		if bTs > 0 && bucketMs > 0 {
			bTs = (bTs / bucketMs) * bucketMs
		}
		if len(bucketed) == 0 {
			bucketed = append(bucketed, LighterCandle{T: bTs, O: val, H: val, L: val, C: val, V: pt.VolumeUsdc, Q: pt.VolumeUsdc})
			continue
		}
		last := &bucketed[len(bucketed)-1]
		if bTs == last.T {
			if val > last.H {
				last.H = val
			}
			if val < last.L {
				last.L = val
			}
			last.C = val
			last.V += pt.VolumeUsdc
			last.Q += pt.VolumeUsdc
		} else {
			openVal := last.C
			hi := math.Max(openVal, val)
			lo := math.Min(openVal, val)
			bucketed = append(bucketed, LighterCandle{T: bTs, O: openVal, H: hi, L: lo, C: val, V: pt.VolumeUsdc, Q: pt.VolumeUsdc})
		}
	}

	// For young tokens where all trades landed in 1-2 buckets, render one clean candle per trade step
	if len(bucketed) < 3 && len(pts) >= 2 {
		stepped := make([]LighterCandle, 0, len(pts))
		prevVal := pts[0].PriceUsdc * mult
		for i, pt := range pts {
			val := pt.PriceUsdc * mult
			if val <= 0 {
				continue
			}
			o := prevVal
			if i == 0 {
				o = val
			}
			hi := math.Max(o, val)
			lo := math.Min(o, val)
			stepped = append(stepped, LighterCandle{T: pt.Ts, O: o, H: hi, L: lo, C: val, V: pt.VolumeUsdc, Q: pt.VolumeUsdc})
			prevVal = val
		}
		if len(stepped) > 0 {
			candles = stepped
			return candles, mult, useMcap, chgPct
		}
	}

	return bucketed, mult, useMcap, chgPct
}

// RenderTokenChartWithIconPNG generates a dark-mode LightFun terminal OHLCV candlestick chart PNG
// in the exact same visual language as Perps & Spot charts (with Market Cap Y-axis, High/Low arrows, and X-axis dates).
func RenderTokenChartWithIconPNG(d *LaunchDetail, avgEntry float64, icon image.Image, tf ...string) ([]byte, error) {
	if d == nil {
		return nil, fmt.Errorf("nil launch detail")
	}
	tfLabel := "5m"
	if len(tf) > 0 && strings.TrimSpace(tf[0]) != "" {
		tfLabel = strings.ToLower(strings.TrimSpace(tf[0]))
	}
	candles, mult, useMcap, chgPct := buildLaunchCandles(d, tfLabel)
	if len(candles) == 0 {
		return nil, fmt.Errorf("no launch points")
	}
	fmtFn := fmtChartPrice
	headerVal := ""
	if useMcap {
		fmtFn = fmtCompactUSD
		if d.MarketCapUsdc > 0 {
			headerVal = fmtCompactUSD(d.MarketCapUsdc)
		}
	}
	entryVal := 0.0
	if avgEntry > 0 {
		entryVal = avgEntry * mult
	}
	return renderUnifiedCandlesChart(chartRenderOpts{
		Symbol:      d.Symbol,
		Subtitle:    modeLabelShort(d.Mode),
		TF:          tfLabel,
		Candles:     candles,
		Icon:        icon,
		ChangePct:   chgPct,
		HasChange:   true,
		FormatValue: fmtFn,
		HeaderValue: headerVal,
		EntryValue:  entryVal,
		RightAnchor: true,
	})
}

// RenderCandlesChartPNG renders a dark-mode OHLCV candlestick chart for any Lighter Core perp or spot market.
// Optional change24h overrides the header change percentage with live 24h market change.
func RenderCandlesChartPNG(symbol, subtitle, tf string, candles []LighterCandle, change24h ...float64) ([]byte, error) {
	return RenderCandlesChartWithIconPNG(symbol, subtitle, tf, candles, nil, change24h...)
}

// RenderCandlesChartWithIconPNG renders a dark-mode HD OHLCV candlestick chart with optional token avatar in the header.
func RenderCandlesChartWithIconPNG(symbol, subtitle, tf string, candles []LighterCandle, icon image.Image, change24h ...float64) ([]byte, error) {
	opts := chartRenderOpts{
		Symbol:      symbol,
		Subtitle:    cleanSubtitleForChart(subtitle),
		TF:          tf,
		Candles:     candles,
		Icon:        icon,
		FormatValue: fmtChartPrice,
	}
	if len(change24h) > 0 && !math.IsNaN(change24h[0]) && !math.IsInf(change24h[0], 0) {
		opts.ChangePct = change24h[0]
		opts.HasChange = true
	}
	return renderUnifiedCandlesChart(opts)
}

func renderUnifiedCandlesChart(opts chartRenderOpts) ([]byte, error) {
	const W, H = 1280, 720
	const padL, padT, padB, rightEdge = 36, 110, 626, W - 36
	const xAxisY, botLabelY = 650, 688
	const chartR = 14
	img := image.NewRGBA(image.Rect(0, 0, W, H))
	fillRect(img, 0, 0, W, H, colBg)

	fmtVal := opts.FormatValue
	if fmtVal == nil {
		fmtVal = fmtChartPrice
	}

	valid := make([]LighterCandle, 0, len(opts.Candles))
	for _, c := range opts.Candles {
		if c.O > 0 && c.H > 0 && c.L > 0 && c.C > 0 {
			valid = append(valid, c)
		}
	}
	candles := valid
	if len(candles) > 84 {
		candles = candles[len(candles)-84:]
	}
	if len(candles) == 0 {
		return nil, fmt.Errorf("no candles")
	}

	last := candles[len(candles)-1]
	first := candles[0]
	chg := 0.0
	if opts.HasChange {
		chg = opts.ChangePct
	} else if first.O > 0 {
		chg = ((last.C - first.O) / first.O) * 100
	}
	chgCol := colGreen
	chgSign := "+"
	if chg < 0 {
		chgCol = colRed
		chgSign = ""
	}

	minP, maxP, maxV := candles[0].L, candles[0].H, 0.0
	highIdx, lowIdx := 0, 0
	highVal, lowVal := candles[0].H, candles[0].L
	for i, c := range candles {
		if c.H >= highVal {
			highVal = c.H
			highIdx = i
		}
		if c.L <= lowVal {
			lowVal = c.L
			lowIdx = i
		}
		if c.L < minP {
			minP = c.L
		}
		if c.H > maxP {
			maxP = c.H
		}
		v := c.Q
		if v <= 0 {
			v = c.V
		}
		if v > maxV {
			maxV = v
		}
	}
	if opts.EntryValue > 0 {
		if opts.EntryValue < minP {
			minP = opts.EntryValue
		}
		if opts.EntryValue > maxP {
			maxP = opts.EntryValue
		}
	}
	if maxP <= minP {
		pad := math.Max(minP*0.04, 1e-6)
		minP = math.Max(0, minP-pad)
		maxP += pad
	} else {
		pad := (maxP - minP) * 0.08
		minP = math.Max(0, minP-pad)
		maxP += pad
	}

	pxStr := fmtVal(last.C)
	if strings.TrimSpace(opts.HeaderValue) != "" {
		pxStr = strings.TrimSpace(opts.HeaderValue)
	}
	yAxis := measureChartYAxisLayout(rightEdge, minP, maxP, pxStr, fmtVal)
	padR := yAxis.padR

	// Full-canvas LightFun Horizon Pixel Curtain OLED background
	drawHorizonOledBackground(img, 0, 0, W, H, chgCol, chg == 0, 1.0)

	// Unified header: [AVATAR] [SYMBOL] [meta · tf] on left, [24h change] [BIG PRICE/MCAP] on right — flush with rightEdge
	const headerMidY = 58
	symX := padL
	if opts.Icon != nil {
		const iconSize = 46
		drawAvatarIcon(img, opts.Icon, padL, headerMidY-iconSize/2, iconSize)
		symX = padL + iconSize + 16
	}
	symLabel := strings.ToUpper(strings.TrimSpace(opts.Symbol))
	drawTextMidY(img, symX, headerMidY, symLabel, 44, weightBold, colWhite)

	subClean := strings.TrimSpace(opts.Subtitle)
	tfClean := strings.ToLower(strings.TrimSpace(opts.TF))
	metaParts := make([]string, 0, 2)
	if subClean != "" {
		metaParts = append(metaParts, subClean)
	}
	if tfClean != "" {
		metaParts = append(metaParts, tfClean)
	}
	if len(metaParts) > 0 {
		metaX := symX + measureTextPx(symLabel, 44, weightBold) + 18
		drawTextMidY(img, metaX, headerMidY, strings.Join(metaParts, " · "), 22, weightMedium, colMuted)
	}

	chgStr := fmt.Sprintf("%s%.2f%%", chgSign, chg)
	pxStartX := drawTextRightMidY(img, rightEdge, headerMidY, pxStr, 46, weightBold, colWhite)
	drawTextRightMidY(img, pxStartX-20, headerMidY, chgStr, 24, weightBold, chgCol)

	// Clean solid chart container matching outer canvas colBg with anti-aliased rounded corners (no OLED dots inside chart)
	fillRoundedRect(img, padL, padT, padR, padB, chartR, colBg)

	const insetX = 4
	const plotTopPad = 46
	const plotBotPad = 76
	plotH := float64(padB - padT - plotTopPad - plotBotPad)
	plotW := float64((padR - 1) - (padL + 1) - 2*insetX)
	toY := func(p float64) int {
		norm := (p - minP) / math.Max(1e-18, maxP-minP)
		return padT + plotTopPad + int(math.Round((1-norm)*plotH))
	}

	ly := toY(last.C)
	pillCenterY := maxInt(padT+18, minInt(padB-18, ly))

	for i := 0; i <= 5; i++ {
		frac := float64(i) / 5.0
		y := padT + plotTopPad + int(math.Round(frac*plotH))
		drawHLineClippedRounded(img, padL+1, padR-1, y, padL+1, padT+1, padR-1, padB-1, chartR-1, colGrid)
		if int(math.Abs(float64(y-pillCenterY))) >= 32 {
			drawTextMidY(img, yAxis.axisTextX, y, fmtVal(maxP-frac*(maxP-minP)), chartAxisFontSize, weightMedium, colMuted)
		}
	}

	// Candle horizontal layout: edge-to-edge normally; for brand-new tokens with few candles,
	// cap slot width and right-anchor near the live price axis (TradingView/Chainzy style).
	step := plotW / float64(len(candles))
	startX := float64(padL + 1 + insetX)
	if opts.RightAnchor {
		const maxSlotW = 24.0
		if step > maxSlotW {
			step = maxSlotW
			rightPad := maxSlotW * 0.5
			startX = float64(padR-1-insetX) - rightPad - float64(len(candles))*step
			if startX < float64(padL+1+insetX) {
				startX = float64(padL + 1 + insetX)
			}
		}
	}
	bodyHalf := int(math.Floor(step * 0.34))
	if bodyHalf < 2 {
		bodyHalf = 2
	}
	if bodyHalf > 8 {
		bodyHalf = 8
	}
	candleCenterX := func(i int) int {
		return int(math.Round(startX + (float64(i)+0.5)*step))
	}

	for i, c := range candles {
		cx := candleCenterX(i)
		col := colGreen
		if c.C < c.O {
			col = colRed
		}
		x0 := maxInt(padL+2, cx-bodyHalf)
		x1 := minInt(padR-2, cx+bodyHalf)
		if x1 <= x0 {
			x1 = x0 + 2
		}
		if maxV > 0 {
			v := c.Q
			if v <= 0 {
				v = c.V
			}
			bh := int(math.Round((v / maxV) * 46))
			if bh >= 1 {
				fillRectAlphaClippedRounded(img, x0, padB-2-bh, x1, padB-2, padL+1, padT+1, padR-1, padB-1, chartR-1, color.RGBA{col.R, col.G, col.B, 52})
			}
		}
		yh, yl := toY(c.H), toY(c.L)
		yo, yc := toY(c.O), toY(c.C)
		// Centered 2px wick matches even-width 2*bodyHalf candle bodies cleanly with zero JPEG shimmer.
		if bodyHalf >= 3 {
			fillRect(img, cx-1, yh, cx+1, yl+1, col)
		} else {
			drawVLine(img, cx, yh, yl+1, col)
		}
		top := minInt(yo, yc)
		bot := maxInt(yo, yc)
		if bot-top < 2 {
			bot = top + 2
		}
		fillRect(img, x0, top, x1, bot, col)
	}

	// Optional user average entry dashed line
	if opts.EntryValue > 0 {
		ey := toY(opts.EntryValue)
		for x := padL + 4; x < padR-4; x += 12 {
			drawHLineClippedRounded(img, x, minInt(x+6, padR-4), ey, padL+1, padT+1, padR-1, padB-1, chartR-1, color.RGBA{colCyan.R, colCyan.G, colCyan.B, 180})
		}
		drawTextMidY(img, padL+14, maxInt(padT+18, ey-16), "ENTRY "+fmtVal(opts.EntryValue), 15, weightBold, colCyan)
	}

	// Dashed current-price guide inside chart
	dashCol := color.RGBA{chgCol.R, chgCol.G, chgCol.B, 165}
	for x := padL + 4; x < padR-4; x += 10 {
		drawHLineClippedRounded(img, x, minInt(x+5, padR-4), ly, padL+1, padT+1, padR-1, padB-1, chartR-1, dashCol)
	}

	// High & Low arrows + price labels (pointing down at High wick, pointing up at Low wick)
	drawChartExtremePoint(img, candleCenterX(highIdx), toY(highVal), fmtVal(highVal), true, padL, padT, padR, padB)
	if lowIdx != highIdx || math.Abs(highVal-lowVal) > 1e-12 {
		drawChartExtremePoint(img, candleCenterX(lowIdx), toY(lowVal), fmtVal(lowVal), false, padL, padT, padR, padB)
	}

	// Crisp anti-aliased rounded border on top
	strokeRoundedRect(img, padL, padT, padR, padB, chartR, colBorder)

	// Snug current-price pill aligned with header rightEdge; its text starts at yAxis.axisTextX
	// so every leading "$" on the Y-axis sits on the exact same vertical line as the pill's "$".
	fillRoundedRect(img, yAxis.pillX0, pillCenterY-16, yAxis.pillX1, pillCenterY+16, 6, chgCol)
	calloutTextCol := colBg
	if chgCol == colRed {
		calloutTextCol = colWhite
	}
	drawTextMidY(img, yAxis.axisTextX, pillCenterY, pxStr, chartAxisFontSize, weightBold, calloutTextCol)

	// X-axis date labels (first date flush with left edge padL, evenly spaced across chart to padR)
	tsList := make([]int64, len(candles))
	for i, c := range candles {
		tsList[i] = c.T
	}
	drawChartXAxisDates(img, tsList, candleCenterX, padL, padR, xAxisY, tfClean)

	// Bottom-left aligned flush with chart left edge
	drawTextMidY(img, padL, botLabelY, "@LightFun_Bot", 16, weightMedium, colMuted)

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

const (
	chartAxisFontSize = 17
	chartPillPadX     = 10
	chartAxisGap      = 14
)

type chartYAxisLayout struct {
	padR      int
	pillX0    int
	pillX1    int
	axisTextX int
}

// measureChartYAxisLayout computes the right edge of the chart plot box, the live-price pill bounds,
// and the shared left text anchor (axisTextX) so that the current-price pill stays anchored on the
// right while all Y-axis tick labels start at the exact same horizontal X as the pill's "$" sign.
func measureChartYAxisLayout(rightEdge int, minP, maxP float64, currentPriceStr string, fmtVal func(float64) string) chartYAxisLayout {
	if fmtVal == nil {
		fmtVal = fmtChartPrice
	}
	pillTextW := measureTextPx(currentPriceStr, chartAxisFontSize, weightBold)
	pillW := pillTextW + 2*chartPillPadX

	maxTickW := 0
	for i := 0; i <= 5; i++ {
		frac := float64(i) / 5.0
		val := maxP - frac*(maxP-minP)
		if w := measureTextPx(fmtVal(val), chartAxisFontSize, weightMedium); w > maxTickW {
			maxTickW = w
		}
	}

	axisSpanW := maxInt(pillW, chartPillPadX+maxTickW)
	padR := rightEdge - axisSpanW - chartAxisGap
	padR = maxInt(940, minInt(rightEdge-80, padR))

	pillX0 := maxInt(padR+chartAxisGap, rightEdge-axisSpanW)
	pillX1 := pillX0 + pillW
	axisTextX := pillX0 + chartPillPadX
	return chartYAxisLayout{
		padR:      padR,
		pillX0:    pillX0,
		pillX1:    pillX1,
		axisTextX: axisTextX,
	}
}

// drawChartVerticalArrow draws a crisp white directional arrow (12px tall: 6px triangle head + 6px stem).
// pointDown=true places the tip at (centerX, tipY) pointing downward (for High);
// pointDown=false places the tip at (centerX, tipY) pointing upward (for Low).
func drawChartVerticalArrow(img *image.RGBA, centerX, tipY int, pointDown bool, c color.RGBA) {
	const headH = 6
	const stemH = 6
	if pointDown {
		for step := 0; step < headH; step++ {
			fillRect(img, centerX-1-step, tipY-step, centerX+1+step, tipY-step+1, c)
		}
		fillRect(img, centerX-1, tipY-headH-stemH+1, centerX+1, tipY-headH+1, c)
		return
	}
	for step := 0; step < headH; step++ {
		fillRect(img, centerX-1-step, tipY+step, centerX+1+step, tipY+step+1, c)
	}
	fillRect(img, centerX-1, tipY+headH, centerX+1, tipY+headH+stemH, c)
}

// drawChartExtremePoint renders a High (pointing down) or Low (pointing up) vertical arrow and price tag.
func drawChartExtremePoint(img *image.RGBA, anchorX, wickY int, label string, isHigh bool, padL, padT, padR, padB int) {
	if strings.TrimSpace(label) == "" {
		return
	}
	const (
		fontSize = 15
		tipGap   = 7
		labelOff = 22
	)
	anchorX = maxInt(padL+10, minInt(padR-10, anchorX))
	labelW := measureTextPx(label, fontSize, weightMedium)
	minCX := padL + 14 + labelW/2
	maxCX := padR - 14 - labelW/2
	labelX := anchorX
	if minCX <= maxCX {
		labelX = maxInt(minCX, minInt(maxCX, labelX))
	}

	if isHigh {
		tipY := maxInt(padT+38, wickY-tipGap)
		drawChartVerticalArrow(img, anchorX, tipY, true, colWhite)
		drawTextCenterMidY(img, labelX, tipY-labelOff, label, fontSize, weightMedium, colWhite)
		return
	}
	tipY := minInt(padB-38, wickY+tipGap)
	drawChartVerticalArrow(img, anchorX, tipY, false, colWhite)
	drawTextCenterMidY(img, labelX, tipY+labelOff, label, fontSize, weightMedium, colWhite)
}

func candleTimeUTC(ts int64) time.Time {
	if ts <= 0 {
		return time.Time{}
	}
	if ts < 1_000_000_000_000 {
		return time.Unix(ts, 0).UTC()
	}
	return time.UnixMilli(ts).UTC()
}

// drawChartXAxisDates renders evenly spaced, timeframe-aware UTC date/time labels along the bottom
// of the chart, with the first label flush-left at padL and the last flush-right at padR.
func drawChartXAxisDates(img *image.RGBA, timestamps []int64, centerX func(int) int, padL, padR, axisY int, tf string) {
	n := len(timestamps)
	if n == 0 {
		return
	}
	firstT := candleTimeUTC(timestamps[0])
	lastT := candleTimeUTC(timestamps[n-1])
	if firstT.IsZero() {
		return
	}
	const fontSize = 15
	if n < 2 || lastT.IsZero() || lastT.Sub(firstT) < 2*time.Second {
		drawTextMidY(img, padL, axisY, firstT.Format("Jan 2, 15:04"), fontSize, weightMedium, colMuted)
		return
	}
	span := lastT.Sub(firstT)
	sameYear := firstT.Year() == lastT.Year()

	const targetTicks = 6
	candidates := make([]int, 0, targetTicks)
	if n <= targetTicks {
		for i := 0; i < n; i++ {
			candidates = append(candidates, i)
		}
	} else {
		for k := 0; k < targetTicks; k++ {
			idx := int(math.Round(float64(k) * float64(n-1) / float64(targetTicks-1)))
			if len(candidates) == 0 || candidates[len(candidates)-1] != idx {
				candidates = append(candidates, idx)
			}
		}
	}
	if len(candidates) < 2 {
		drawTextMidY(img, padL, axisY, firstT.Format("Jan 2, 15:04"), fontSize, weightMedium, colMuted)
		return
	}

	const minGapPx = 24
	labels := make([]string, len(candidates))
	widths := make([]int, len(candidates))
	var prevPrinted time.Time
	for i, idx := range candidates {
		t := candleTimeUTC(timestamps[idx])
		lbl := formatChartXAxisLabel(t, prevPrinted, i == 0, sameYear, span, tf)
		labels[i] = lbl
		widths[i] = measureTextPx(lbl, fontSize, weightMedium)
		prevPrinted = t
	}

	// First label flush-left under the left edge of the chart
	drawTextMidY(img, padL, axisY, labels[0], fontSize, weightMedium, colMuted)
	prevRightX := padL + widths[0]
	prevDrawnLbl := labels[0]

	// Reserve space for the last label flush-right under the right edge of the chart
	lastIdx := len(candidates) - 1
	lastLeftX := padR - widths[lastIdx]
	drawLast := labels[lastIdx] != labels[0]

	// Evenly distributed middle labels (skip duplicates or any that would collide)
	for i := 1; i < lastIdx; i++ {
		if labels[i] == prevDrawnLbl || (drawLast && labels[i] == labels[lastIdx]) {
			continue
		}
		cx := centerX(candidates[i])
		lx := cx - widths[i]/2
		rx := lx + widths[i]
		if lx < prevRightX+minGapPx {
			continue
		}
		if drawLast && rx > lastLeftX-minGapPx {
			continue
		}
		drawTextCenterMidY(img, cx, axisY, labels[i], fontSize, weightMedium, colMuted)
		prevRightX = rx
		prevDrawnLbl = labels[i]
	}

	if drawLast && labels[lastIdx] != prevDrawnLbl && lastLeftX >= prevRightX+minGapPx {
		drawTextRightMidY(img, padR, axisY, labels[lastIdx], fontSize, weightMedium, colMuted)
	}
}

func formatChartXAxisLabel(t, prev time.Time, isFirst, sameYear bool, span time.Duration, tf string) string {
	tfClean := strings.ToLower(strings.TrimSpace(tf))
	dayChanged := prev.IsZero() || t.Format("2006-01-02") != prev.Format("2006-01-02")
	yearChanged := prev.IsZero() || t.Year() != prev.Year()
	isMidnight := t.Hour() == 0 && t.Minute() == 0

	switch {
	case tfClean == "1d" || tfClean == "1w" || span >= 20*24*time.Hour:
		if !sameYear && (isFirst || yearChanged) {
			return t.Format("Jan 2 '06")
		}
		return t.Format("Jan 2")

	case tfClean == "1h" || tfClean == "4h" || span >= 36*time.Hour:
		if isFirst || dayChanged {
			if isMidnight {
				return t.Format("Jan 2")
			}
			return t.Format("Jan 2, 15:04")
		}
		return t.Format("15:04")

	case tfClean == "1s" || tfClean == "30s" || span < 10*time.Minute:
		if isFirst {
			return t.Format("Jan 2, 15:04:05")
		}
		if dayChanged {
			return t.Format("Jan 2, 15:04")
		}
		return t.Format("15:04:05")

	default:
		// 1m, 5m, 15m, 30m
		if isFirst {
			return t.Format("Jan 2, 15:04")
		}
		if dayChanged {
			if isMidnight {
				return t.Format("Jan 2")
			}
			return t.Format("Jan 2, 15:04")
		}
		return t.Format("15:04")
	}
}

func cleanSubtitleForChart(subtitle string) string {
	s := strings.TrimSpace(subtitle)
	upper := strings.ToUpper(s)
	if strings.HasPrefix(upper, "PERP ") {
		return strings.ToLower(strings.TrimSpace(s[5:]))
	}
	if upper == "PERP" {
		return "Perp"
	}
	if upper == "SPOT" {
		return "Spot"
	}
	return s
}

func modeLabelShort(mode string) string {
	switch mode {
	case "EVM_PERP_BACKED":
		return "Perp-Backed"
	case "CORE_TICKER_LAUNCH":
		return "Core"
	default:
		return "Spot Rewards"
	}
}

func fmtChartPrice(p float64) string {
	if p <= 0 {
		return "$0.00"
	}
	if p >= 1000 {
		raw := fmt.Sprintf("%.1f", p)
		parts := strings.SplitN(raw, ".", 2)
		intPart := addCommas(parts[0])
		if len(parts) == 2 {
			return "$" + intPart + "." + parts[1]
		}
		return "$" + intPart
	}
	return fmtPriceShort(p)
}

func addCommas(digits string) string {
	n := len(digits)
	if n <= 3 {
		return digits
	}
	var b strings.Builder
	rem := n % 3
	if rem > 0 {
		b.WriteString(digits[:rem])
		b.WriteByte(',')
	}
	for i := rem; i < n; i += 3 {
		if i > rem {
			b.WriteByte(',')
		}
		b.WriteString(digits[i : i+3])
	}
	return b.String()
}

// RenderPnLCardPNG renders a shareable LightFun PnL flex card PNG for a position.
func RenderPnLCardPNG(pos *PortfolioPosition, walletAddr string) ([]byte, error) {
	const W, H = 900, 480
	img := image.NewRGBA(image.Rect(0, 0, W, H))
	fillRect(img, 0, 0, W, H, colBg)

	isProfit := pos.UnrealizedPnlUsdc >= 0
	hero := colGreen
	if !isProfit {
		hero = colRed
	}

	// Full-canvas LightFun Horizon Pixel Curtain OLED background
	drawHorizonOledBackground(img, 0, 0, W, H, hero, false, 1.15)

	// Inner rounded frame
	strokeRoundedRect(img, 18, 18, W-18, H-18, 16, colBorder)

	// Brand & Realm pill
	drawTextMidY(img, 42, 48, "LIGHTFUN TERMINAL", 14, weightBold, colCyan)
	realmTag := "LIGHTER EVM"
	realmCol := colCyan
	if pos.Realm == "LIGHTER_CORE" {
		realmTag = "LIGHTER CORE"
		realmCol = colGold
	}
	pillW := measureTextPx(realmTag, 12, weightBold) + 22
	fillRoundedRect(img, W-42-pillW, 34, W-42, 60, 6, color.RGBA{realmCol.R, realmCol.G, realmCol.B, 34})
	strokeRoundedRect(img, W-42-pillW, 34, W-42, 60, 6, color.RGBA{realmCol.R, realmCol.G, realmCol.B, 140})
	drawTextCenterInBox(img, W-42-pillW, 34, W-42, 60, realmTag, 12, weightBold, realmCol)

	// Symbol title
	drawTextTop(img, 42, 86, "$"+strings.ToUpper(pos.Symbol), 36, weightBold, colWhite)

	// Huge ROI % hero
	sign := "+"
	if pos.UnrealizedPnlPct < 0 {
		sign = ""
	}
	roiStr := fmt.Sprintf("%s%.1f%%", sign, pos.UnrealizedPnlPct)
	drawTextTop(img, 40, 146, roiStr, 72, weightBold, hero)

	usdSign := "+"
	if pos.UnrealizedPnlUsdc < 0 {
		usdSign = "-"
	}
	pnlLine := fmt.Sprintf("%s$%.2f USDC", usdSign, math.Abs(pos.UnrealizedPnlUsdc))
	drawTextTop(img, 44, 240, pnlLine, 24, weightBold, hero)

	// 3-column metrics panel (clean solid rounded box matching colBg without dots inside)
	panelY := 308
	fillRoundedRect(img, 42, panelY, W-42, 402, 12, colBg)
	strokeRoundedRect(img, 42, panelY, W-42, 402, 12, colBorder)

	drawMetricCol(img, 64, panelY+18, "INVESTED", fmtCompactUSD(pos.CostBasisUsdc), colWhite)
	drawMetricCol(img, 336, panelY+18, "VALUE", fmtCompactUSD(pos.ValueUsdc), colWhite)
	drawMetricCol(img, 608, panelY+18, "MARKET CAP", fmtCompactUSD(pos.MarketCapUsdc), colCyan)

	// Footer
	drawTextTop(img, 42, 424, "WALLET "+shortAddrStr(walletAddr), 13, weightMedium, colMuted)
	wm := "TRADE ON @LIGHTFUN_BOT"
	drawTextRightTop(img, W-42, 424, wm, 13, weightBold, colWhite)

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// RenderCorePnLCardPNG renders a shareable PnL card for a Lighter Core Perp or Spot position with token avatar.
func RenderCorePnLCardPNG(pos *CorePositionView, walletAddr string, icon image.Image) ([]byte, error) {
	const W, H = 960, 520
	img := image.NewRGBA(image.Rect(0, 0, W, H))
	fillRect(img, 0, 0, W, H, colBg)

	isProfit := pos.UnrealizedPnlUsd >= 0
	hero := colGreen
	if !isProfit {
		hero = colRed
	}

	// Full-canvas LightFun Horizon Pixel Curtain OLED background
	drawHorizonOledBackground(img, 0, 0, W, H, hero, false, 1.15)

	strokeRoundedRect(img, 20, 20, W-20, H-20, 16, colBorder)

	// Header: [Avatar] [SYMBOL] [LONG 10X / SPOT]
	const headerMidY = 74
	symX := 48
	if icon != nil {
		const iconSize = 48
		drawAvatarIcon(img, icon, 48, headerMidY-iconSize/2, iconSize)
		symX = 48 + iconSize + 16
	}
	symTitle := strings.ToUpper(strings.TrimSpace(pos.Symbol))
	drawTextMidY(img, symX, headerMidY, symTitle, 38, weightBold, colWhite)

	badge := "SPOT"
	badgeCol := colCyan
	if pos.MarketKind == "PERP" {
		levStr := fmt.Sprintf("%.0fX", math.Max(1, pos.Leverage))
		badge = strings.ToUpper(pos.Side) + " " + levStr
		if strings.EqualFold(pos.Side, "SHORT") {
			badgeCol = colRed
		} else {
			badgeCol = colGreen
		}
	}
	badgeW := measureTextPx(badge, 16, weightBold) + 28
	bx0 := symX + measureTextPx(symTitle, 38, weightBold) + 18
	fillRoundedRect(img, bx0, headerMidY-16, bx0+badgeW, headerMidY+16, 6, color.RGBA{badgeCol.R, badgeCol.G, badgeCol.B, 34})
	drawTextCenterInBox(img, bx0, headerMidY-16, bx0+badgeW, headerMidY+16, badge, 16, weightBold, badgeCol)

	drawTextRightMidY(img, W-48, headerMidY, "LIGHTER CORE", 15, weightBold, colMuted)

	// Huge ROI % + USD PnL
	sign := "+"
	if pos.UnrealizedPnlPct < 0 {
		sign = ""
	}
	roiStr := fmt.Sprintf("%s%.1f%%", sign, pos.UnrealizedPnlPct)
	drawTextTop(img, 46, 138, roiStr, 80, weightBold, hero)

	usdSign := "+"
	if pos.UnrealizedPnlUsd < 0 {
		usdSign = "-"
	}
	pnlLine := fmt.Sprintf("%s$%.2f USDC", usdSign, math.Abs(pos.UnrealizedPnlUsd))
	drawTextTop(img, 50, 240, pnlLine, 26, weightBold, hero)

	// 3-column metrics panel (clean solid rounded box matching colBg without dots inside)
	panelY := 318
	fillRoundedRect(img, 48, panelY, W-48, 420, 12, colBg)
	strokeRoundedRect(img, 48, panelY, W-48, 420, 12, colBorder)

	drawMetricCol(img, 74, panelY+20, "ENTRY PRICE", fmtChartPrice(pos.EntryPrice), colWhite)
	drawMetricCol(img, 368, panelY+20, "MARK PRICE", fmtChartPrice(pos.MarkPrice), colWhite)
	drawMetricCol(img, 662, panelY+20, "POSITION VALUE", fmtCompactUSD(pos.NotionalUsd), colCyan)

	// Footer
	drawTextMidY(img, 48, 468, "@LightFun_Bot", 16, weightMedium, colMuted)
	drawTextRightMidY(img, W-48, 468, "WALLET "+shortAddrStr(walletAddr), 15, weightMedium, colMuted)

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func drawMetricCol(img *image.RGBA, x, y int, label, val string, valCol color.RGBA) {
	drawTextTop(img, x, y, label, 12, weightMedium, colMuted)
	drawTextTop(img, x, y+24, val, 24, weightBold, valCol)
}

func modeAccentColor(mode string) color.RGBA {
	switch mode {
	case "EVM_PERP_BACKED":
		return colGreen
	case "CORE_TICKER_LAUNCH":
		return colGold
	default:
		return colCyan
	}
}

// --- Low-level crisp drawing primitives ---

// --- LightFun Signature Bayer-4x4 OLED Pixel-Matrix Wave Backgrounds ---

var bayer4Matrix = [4][4]float64{
	{0, 8, 2, 10},
	{12, 4, 14, 6},
	{3, 11, 1, 9},
	{15, 7, 13, 5},
}

func smoothstepF(edge0, edge1, x float64) float64 {
	if edge1 <= edge0 {
		return 0
	}
	t := (x - edge0) / (edge1 - edge0)
	if t < 0 {
		t = 0
	} else if t > 1 {
		t = 1
	}
	return t * t * (3 - 2*t)
}

func hash2dNorm(x, y int) float64 {
	n := uint32(x)*374761393 + uint32(y)*668265263
	n = (n ^ (n >> 13)) * 1274126177
	return float64(n^(n>>16)) / 4294967295.0
}

// drawHorizonOledBackground renders LightFun's full-canvas Horizon Pixel Curtain:
// a quiet uniform OLED micro-dot matrix across the entire card paired with an organic
// Bayer-4x4 dithered pixel curtain rising softly from the bottom floor and right edge.
// Pure discrete square dots (zero un-dithered dark gradients) keep Telegram JPEG Q80 spotless.
func drawHorizonOledBackground(img *image.RGBA, x0, y0, x1, y1 int, accent color.RGBA, isFlat bool, intensity float64) {
	w := float64(x1 - x0)
	h := float64(y1 - y0)
	if w <= 0 || h <= 0 {
		return
	}
	if intensity <= 0 {
		intensity = 1.0
	}

	dotCol := accent
	accentGain := intensity
	if isFlat {
		dotCol = color.RGBA{136, 142, 162, 255}
		accentGain = intensity * 0.55
	} else if accent == colRed {
		dotCol = color.RGBA{255, 52, 74, 255}
		accentGain = intensity * 1.28
	}

	const pitch = 10
	cols := int(math.Ceil(w / pitch))
	rows := int(math.Ceil(h / pitch))
	for r := 0; r < rows; r++ {
		cy := float64(r)*pitch + pitch*0.5
		ny := cy / h
		for c := 0; c < cols; c++ {
			cx := float64(c)*pitch + pitch*0.5
			nx := cx / w
			px := x0 + int(math.Round(cx))
			py := y0 + int(math.Round(cy))
			if px-1 < x0 || px+2 > x1 || py-1 < y0 || py+2 > y1 {
				continue
			}

			// Wave-modulated floor curtain + right-side ambient falloff
			floorWave := 0.08 * math.Sin(nx*math.Pi*2.3+0.5)
			bottomEnv := smoothstepF(0.28+floorWave, 1.0, ny)
			rightEnv := smoothstepF(0.45, 1.0, nx) * (1.0 - smoothstepF(0.05, 0.55, ny)) * 0.85
			env := math.Max(bottomEnv*0.88, rightEnv)

			thresh := bayer4Matrix[r&3][c&3] / 16.0
			isWave := env*0.56 >= thresh

			if isWave && env > 0.05 {
				ripple := 0.72 + 0.28*math.Sin(float64(c)*0.30-float64(r)*0.22)
				alphaF := math.Min(0.44, (0.04+0.165*env*ripple)*accentGain)
				a := uint8(math.Round(255.0 * alphaF))
				if a >= 3 {
					fillRectAlpha(img, px-1, py-1, px+2, py+2, color.RGBA{dotCol.R, dotCol.G, dotCol.B, a})
				}
			} else if hash2dNorm(c, r) >= 0.16 {
				a := uint8(math.Round(255.0 * (0.028 + 0.025*env)))
				if a >= 2 {
					fillRectAlpha(img, px-1, py-1, px+1, py+1, color.RGBA{255, 255, 255, a})
				}
			}
		}
	}
}

func drawAvatarIcon(dst *image.RGBA, icon image.Image, x, y, size int) {
	if dst == nil || icon == nil || icon.Bounds().Empty() || size <= 0 {
		return
	}
	rect := image.Rect(x, y, x+size, y+size)
	xdraw.CatmullRom.Scale(dst, rect, icon, icon.Bounds(), draw.Over, nil)
}

func fillRect(img *image.RGBA, x0, y0, x1, y1 int, c color.RGBA) {
	b := img.Bounds()
	x0 = maxInt(x0, b.Min.X)
	y0 = maxInt(y0, b.Min.Y)
	x1 = minInt(x1, b.Max.X)
	y1 = minInt(y1, b.Max.Y)
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			img.SetRGBA(x, y, c)
		}
	}
}

func sdfRoundedBox(x, y, x0, y0, x1, y1, r int) float64 {
	rf := float64(maxInt(0, r))
	cx := float64(x0+x1) * 0.5
	cy := float64(y0+y1) * 0.5
	hx := math.Max(0, float64(x1-x0)*0.5-rf)
	hy := math.Max(0, float64(y1-y0)*0.5-rf)
	qx := math.Abs(float64(x)+0.5-cx) - hx
	qy := math.Abs(float64(y)+0.5-cy) - hy
	return math.Hypot(math.Max(qx, 0), math.Max(qy, 0)) + math.Min(math.Max(qx, qy), 0) - rf
}

func fillRoundedRect(img *image.RGBA, x0, y0, x1, y1, r int, c color.RGBA) {
	b := img.Bounds()
	rx0 := maxInt(x0, b.Min.X)
	ry0 := maxInt(y0, b.Min.Y)
	rx1 := minInt(x1, b.Max.X)
	ry1 := minInt(y1, b.Max.Y)
	if r <= 0 {
		fillRectAlpha(img, rx0, ry0, rx1, ry1, c)
		return
	}
	for y := ry0; y < ry1; y++ {
		for x := rx0; x < rx1; x++ {
			d := sdfRoundedBox(x, y, x0, y0, x1, y1, r)
			if d >= 0.5 {
				continue
			}
			if d <= -0.5 {
				blendPixel(img, x, y, c)
				continue
			}
			cov := 0.5 - d
			a := uint8(math.Round(float64(c.A) * cov))
			if a > 0 {
				blendPixel(img, x, y, color.RGBA{c.R, c.G, c.B, a})
			}
		}
	}
}

func strokeRoundedRect(img *image.RGBA, x0, y0, x1, y1, r int, c color.RGBA) {
	b := img.Bounds()
	rx0 := maxInt(x0-1, b.Min.X)
	ry0 := maxInt(y0-1, b.Min.Y)
	rx1 := minInt(x1+1, b.Max.X)
	ry1 := minInt(y1+1, b.Max.Y)
	for y := ry0; y < ry1; y++ {
		for x := rx0; x < rx1; x++ {
			if x > x0+r+2 && x < x1-r-2 && y > y0+2 && y < y1-2 {
				continue
			}
			d := sdfRoundedBox(x, y, x0, y0, x1, y1, r)
			dist := math.Abs(d + 0.5)
			if dist >= 1.0 {
				continue
			}
			cov := 1.0 - dist
			a := uint8(math.Round(float64(c.A) * cov))
			if a > 0 {
				blendPixel(img, x, y, color.RGBA{c.R, c.G, c.B, a})
			}
		}
	}
}

func drawHLineClippedRounded(img *image.RGBA, x0, x1, y, bx0, by0, bx1, by1, r int, c color.RGBA) {
	for x := x0; x < x1; x++ {
		if sdfRoundedBox(x, y, bx0, by0, bx1, by1, r) > 0 {
			continue
		}
		blendPixel(img, x, y, c)
	}
}

func fillRectAlphaClippedRounded(img *image.RGBA, x0, y0, x1, y1, bx0, by0, bx1, by1, r int, c color.RGBA) {
	b := img.Bounds()
	rx0 := maxInt(x0, b.Min.X)
	ry0 := maxInt(y0, b.Min.Y)
	rx1 := minInt(x1, b.Max.X)
	ry1 := minInt(y1, b.Max.Y)
	for y := ry0; y < ry1; y++ {
		for x := rx0; x < rx1; x++ {
			if sdfRoundedBox(x, y, bx0, by0, bx1, by1, r) > 0 {
				continue
			}
			blendPixel(img, x, y, c)
		}
	}
}

func fillRectAlpha(img *image.RGBA, x0, y0, x1, y1 int, c color.RGBA) {
	b := img.Bounds()
	x0 = maxInt(x0, b.Min.X)
	y0 = maxInt(y0, b.Min.Y)
	x1 = minInt(x1, b.Max.X)
	y1 = minInt(y1, b.Max.Y)
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			blendPixel(img, x, y, c)
		}
	}
}

func strokeRect(img *image.RGBA, x0, y0, x1, y1 int, c color.RGBA) {
	drawHLine(img, x0, x1, y0, c)
	drawHLine(img, x0, x1, y1-1, c)
	drawVLine(img, x0, y0, y1, c)
	drawVLine(img, x1-1, y0, y1, c)
}

func drawHLine(img *image.RGBA, x0, x1, y int, c color.RGBA) {
	for x := x0; x < x1; x++ {
		blendPixel(img, x, y, c)
	}
}

func drawVLine(img *image.RGBA, x, y0, y1 int, c color.RGBA) {
	for y := y0; y < y1; y++ {
		blendPixel(img, x, y, c)
	}
}

func drawThickLine(img *image.RGBA, x0, y0, x1, y1, radius int, c color.RGBA) {
	dx := math.Abs(float64(x1 - x0))
	dy := math.Abs(float64(y1 - y0))
	steps := int(math.Max(dx, dy))
	if steps == 0 {
		fillCircle(img, x0, y0, radius, c)
		return
	}
	for i := 0; i <= steps; i++ {
		t := float64(i) / float64(steps)
		x := int(math.Round(float64(x0) + t*float64(x1-x0)))
		y := int(math.Round(float64(y0) + t*float64(y1-y0)))
		fillCircle(img, x, y, radius, c)
	}
}

func fillCircle(img *image.RGBA, cx, cy, r int, c color.RGBA) {
	r2 := r * r
	for dy := -r; dy <= r; dy++ {
		for dx := -r; dx <= r; dx++ {
			if dx*dx+dy*dy <= r2 {
				blendPixel(img, cx+dx, cy+dy, c)
			}
		}
	}
}

func blendPixel(img *image.RGBA, x, y int, c color.RGBA) {
	if !image.Pt(x, y).In(img.Bounds()) {
		return
	}
	if c.A == 255 {
		img.SetRGBA(x, y, c)
		return
	}
	if c.A == 0 {
		return
	}
	dst := img.RGBAAt(x, y)
	a := uint32(c.A)
	inv := 255 - a
	img.SetRGBA(x, y, color.RGBA{
		R: uint8((uint32(c.R)*a + uint32(dst.R)*inv) / 255),
		G: uint8((uint32(c.G)*a + uint32(dst.G)*inv) / 255),
		B: uint8((uint32(c.B)*a + uint32(dst.B)*inv) / 255),
		A: 255,
	})
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func shortAddrStr(a string) string {
	if len(a) <= 12 {
		return a
	}
	return a[:6] + "..." + a[len(a)-4:]
}

func fmtCompactUSD(v float64) string {
	av := math.Abs(v)
	sign := ""
	if v < 0 {
		sign = "-"
	}
	switch {
	case av >= 1_000_000_000:
		return fmt.Sprintf("%s$%.2fB", sign, av/1_000_000_000)
	case av >= 1_000_000:
		return fmt.Sprintf("%s$%.2fM", sign, av/1_000_000)
	case av >= 1_000:
		return fmt.Sprintf("%s$%.2fK", sign, av/1_000)
	default:
		return fmt.Sprintf("%s$%.2f", sign, av)
	}
}

func fmtPriceShort(p float64) string {
	switch {
	case p <= 0:
		return "$0.00"
	case p >= 1000:
		return fmt.Sprintf("$%.1f", p)
	case p >= 1:
		return fmt.Sprintf("$%.4f", p)
	case p >= 0.0001:
		return fmt.Sprintf("$%.6f", p)
	default:
		return fmt.Sprintf("$%.8f", p)
	}
}
