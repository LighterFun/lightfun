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

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/math/fixed"
)

//go:embed assets/pnl_banner_texture.png
var pnlBannerTexturePNG []byte

const (
	pnlCardW = 1360
	pnlCardH = 758
)

// PnLCardSpec holds all normalized presentation inputs for a LightFun shareable PNL card
// (shared across Perps, Spot, and LightFun Launchpad positions).
type PnLCardSpec struct {
	Symbol       string
	BadgeText    string
	BadgeColor   color.RGBA
	Icon         image.Image
	PnlUsd       float64
	AvgEntryText string
	InvestedUsd  float64
	TotalUsd     float64
	DeltaPct     float64
	HasDelta     bool
}

type vec2 struct {
	x, y float64
}

var (
	pnlMasterBgOnce sync.Once
	pnlMasterBg     *image.RGBA

	pnlBrandLogoOnce sync.Once
	pnlBrandLogo     *image.RGBA
)

// --- Exact LightFun SVG Vector Curves (170 x 256 coordinate space from lightfun.svg) ---

func sampleCubic(p0, p1, p2, p3 vec2, steps int) []vec2 {
	out := make([]vec2, 0, steps)
	for i := 1; i <= steps; i++ {
		t := float64(i) / float64(steps)
		mt := 1.0 - t
		x := mt*mt*mt*p0.x + 3*mt*mt*t*p1.x + 3*mt*t*t*p2.x + t*t*t*p3.x
		y := mt*mt*mt*p0.y + 3*mt*mt*t*p1.y + 3*mt*t*t*p2.y + t*t*t*p3.y
		out = append(out, vec2{x, y})
	}
	return out
}

func sampleQuad(p0, p1, p2 vec2, steps int) []vec2 {
	out := make([]vec2, 0, steps)
	for i := 1; i <= steps; i++ {
		t := float64(i) / float64(steps)
		mt := 1.0 - t
		x := mt*mt*p0.x + 2*mt*t*p1.x + t*t*p2.x
		y := mt*mt*p0.y + 2*mt*t*p1.y + t*t*p2.y
		out = append(out, vec2{x, y})
	}
	return out
}

func sampleLine(p0, p1 vec2, steps int) []vec2 {
	out := make([]vec2, 0, steps)
	for i := 1; i <= steps; i++ {
		t := float64(i) / float64(steps)
		out = append(out, vec2{p0.x + (p1.x-p0.x)*t, p0.y + (p1.y-p0.y)*t})
	}
	return out
}

func buildLightFunFlamePolys(steps int) (outer, eyeL, eyeR []vec2) {
	// Outer silhouette from lightfun.svg (170x256)
	p := vec2{0, 117.8}
	outer = append(outer, p)
	addLine := func(to vec2) {
		outer = append(outer, sampleLine(p, to, maxInt(4, steps/4))...)
		p = to
	}
	addCubic := func(c1, c2, to vec2) {
		outer = append(outer, sampleCubic(p, c1, c2, to, steps)...)
		p = to
	}
	addQuad := func(c1, to vec2) {
		outer = append(outer, sampleQuad(p, c1, to, steps)...)
		p = to
	}

	addLine(vec2{22.3, 147.3})
	addCubic(vec2{29.5, 102.4}, vec2{32.7, 52.8}, vec2{32.7, 0})
	addLine(vec2{79.6, 90.9})
	addQuad(vec2{89.5, 71.8}, vec2{95.5, 50})
	addCubic(vec2{112.5, 70.2}, vec2{125.8, 95.4}, vec2{134.3, 124.3})
	addQuad(vec2{144.8, 105.8}, vec2{150.8, 84.9})
	addCubic(vec2{160.2, 112.4}, vec2{170, 139.8}, vec2{170, 168})
	addCubic(vec2{170, 215.8}, vec2{132, 256}, vec2{85, 256})
	addCubic(vec2{38, 256}, vec2{0, 215.8}, vec2{0, 168})
	addLine(vec2{0, 117.8})

	// Left eye (exact mirror symmetry with right eye)
	el0, el1 := vec2{40.8, 165.8}, vec2{78.5, 197.4}
	eyeL = append(eyeL, el0)
	eyeL = append(eyeL, sampleLine(el0, el1, maxInt(6, steps/3))...)
	eyeL = append(eyeL, sampleCubic(el1, vec2{68.6, 210.4}, vec2{51.4, 207.3}, el0, steps)...)

	// Right eye
	er0, er1 := vec2{136.8, 165.8}, vec2{99.1, 197.4}
	eyeR = append(eyeR, er0)
	eyeR = append(eyeR, sampleLine(er0, er1, maxInt(6, steps/3))...)
	eyeR = append(eyeR, sampleCubic(er1, vec2{109.0, 210.4}, vec2{126.2, 207.3}, er0, steps)...)

	return outer, eyeL, eyeR
}

func transformPoly(pts []vec2, cx, cy, scale, angleRad float64) []vec2 {
	cosA, sinA := math.Cos(angleRad), math.Sin(angleRad)
	out := make([]vec2, len(pts))
	for i, pt := range pts {
		lx := (pt.x - 85.0) * scale
		ly := (pt.y - 128.0) * scale
		out[i] = vec2{
			x: cx + lx*cosA - ly*sinA,
			y: cy + lx*sinA + ly*cosA,
		}
	}
	return out
}

// polySignedDist returns exact Euclidean signed distance from (px, py) to closed polygon pts.
// Negative inside, positive outside.
func polySignedDist(px, py float64, pts []vec2) float64 {
	n := len(pts)
	if n < 3 {
		return 1e9
	}
	minDist2 := 1e18
	inside := false
	j := n - 1
	for i := 0; i < n; i++ {
		ax, ay := pts[j].x, pts[j].y
		bx, by := pts[i].x, pts[i].y
		// Point-to-segment squared distance
		ex, ey := bx-ax, by-ay
		wx, wy := px-ax, py-ay
		denom := ex*ex + ey*ey
		t := 0.0
		if denom > 1e-12 {
			t = (wx*ex + wy*ey) / denom
			if t < 0 {
				t = 0
			} else if t > 1 {
				t = 1
			}
		}
		dx := wx - ex*t
		dy := wy - ey*t
		d2 := dx*dx + dy*dy
		if d2 < minDist2 {
			minDist2 = d2
		}
		// Even-odd ray crossing
		if (ay > py) != (by > py) {
			xInt := ax + (py-ay)*(bx-ax)/(by-ay)
			if px < xInt {
				inside = !inside
			}
		}
		j = i
	}
	d := math.Sqrt(minDist2)
	if inside {
		return -d
	}
	return d
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func lerpF(a, b, t float64) float64 {
	return a + (b-a)*t
}

type colorStop struct {
	t float64
	c color.RGBA
}

func sampleGradient(stops []colorStop, t float64) color.RGBA {
	t = clamp01(t)
	if len(stops) == 0 {
		return color.RGBA{0, 0, 0, 255}
	}
	if t <= stops[0].t {
		return stops[0].c
	}
	for i := 1; i < len(stops); i++ {
		if t <= stops[i].t {
			span := stops[i].t - stops[i-1].t
			f := 0.0
			if span > 1e-9 {
				f = (t - stops[i-1].t) / span
			}
			a, b := stops[i-1].c, stops[i].c
			return color.RGBA{
				R: uint8(math.Round(lerpF(float64(a.R), float64(b.R), f))),
				G: uint8(math.Round(lerpF(float64(a.G), float64(b.G), f))),
				B: uint8(math.Round(lerpF(float64(a.B), float64(b.B), f))),
				A: uint8(math.Round(lerpF(float64(a.A), float64(b.A), f))),
			}
		}
	}
	return stops[len(stops)-1].c
}

func decodePnLBannerTexture() image.Image {
	img, err := png.Decode(bytes.NewReader(pnlBannerTexturePNG))
	if err != nil {
		return nil
	}
	return img
}

func drawCoverImage(dst *image.RGBA, src image.Image, biasX float64, alpha float64) {
	if src == nil || alpha <= 0 {
		return
	}
	sb := src.Bounds()
	sw, sh := float64(sb.Dx()), float64(sb.Dy())
	dw, dh := float64(dst.Bounds().Dx()), float64(dst.Bounds().Dy())
	if sw <= 0 || sh <= 0 {
		return
	}
	scale := math.Max(dw/sw, dh/sh)
	nw := int(math.Round(sw * scale))
	nh := int(math.Round(sh * scale))
	scaled := image.NewRGBA(image.Rect(0, 0, nw, nh))
	xdraw.CatmullRom.Scale(scaled, scaled.Bounds(), src, sb, draw.Src, nil)

	ox := int(math.Round((float64(nw) - dw) * biasX))
	oy := int(math.Round((float64(nh) - dh) * 0.5))
	aByte := uint8(math.Round(clamp01(alpha) * 255))
	for y := 0; y < dst.Bounds().Dy(); y++ {
		sy := y + oy
		if sy < 0 || sy >= nh {
			continue
		}
		for x := 0; x < dst.Bounds().Dx(); x++ {
			sx := x + ox
			if sx < 0 || sx >= nw {
				continue
			}
			c := scaled.RGBAAt(sx, sy)
			c.A = uint8((uint32(c.A) * uint32(aByte)) / 255)
			blendPixel(dst, x, y, c)
		}
	}
}

func drawRadialLight(dst *image.RGBA, cx, cy, rx, ry float64, col color.RGBA, intensity float64) {
	if rx <= 0 || ry <= 0 || intensity <= 0 {
		return
	}
	b := dst.Bounds()
	x0 := maxInt(b.Min.X, int(math.Floor(cx-rx)))
	x1 := minInt(b.Max.X, int(math.Ceil(cx+rx)))
	y0 := maxInt(b.Min.Y, int(math.Floor(cy-ry)))
	y1 := minInt(b.Max.Y, int(math.Ceil(cy+ry)))
	for y := y0; y < y1; y++ {
		dy := (float64(y) + 0.5 - cy) / ry
		dy2 := dy * dy
		if dy2 >= 1 {
			continue
		}
		for x := x0; x < x1; x++ {
			dx := (float64(x) + 0.5 - cx) / rx
			d := math.Sqrt(dx*dx + dy2)
			if d >= 1 {
				continue
			}
			// Smooth cubic atmospheric falloff
			fall := (1 - d) * (1 - d) * (1 - 0.35*d)
			a := uint8(math.Round(clamp01(fall*intensity) * 255))
			if a > 0 {
				blendPixel(dst, x, y, color.RGBA{col.R, col.G, col.B, a})
			}
		}
	}
}

func pnlHash(n float64) float64 {
	v := math.Sin(n*127.1+311.7) * 43758.5453123
	return v - math.Floor(v)
}

// drawPnLPixelWeave draws a muted perspective horizon of cyan micro-LED squares
// inspired by the Introducing LightFun video, focused on the right floor.
func drawPnLPixelWeave(dst *image.RGBA) {
	const (
		rows      = 26
		cols      = 128
		baseY     = 615.0
		amp       = 44.0
		phase     = -1.25
		focus     = 0.78
		intensity = 0.40
	)
	cyan := color.RGBA{69, 243, 255, 255}
	for j := 0; j < rows; j++ {
		v := float64(j) / float64(rows-1)
		edge := math.Pow(math.Sin(math.Pi*v), 0.65)
		for i := -2; i < cols; i++ {
			u := float64(i) / float64(cols-4)
			// Quiet left floor so AVG Entry / Invested / Total stay pristine
			leftMask := smoothstepF(0.32, 0.62, u)
			if leftMask <= 0.01 {
				continue
			}
			a := u*8.4 + v*2.65 + phase
			ridge := math.Sin(a) + 0.36*math.Sin(u*12.7-v*4.5+phase)
			px := u*(pnlCardW+80) - 40 + (v-0.5)*76
			py := baseY + (v-0.48)*(68+v*78) + amp*ridge
			fold := 0.12 + 0.88*math.Pow(math.Max(0, math.Cos(a+0.58)), 2.2)
			spotlight := 0.24 + 0.76*math.Exp(-((u-focus)*(u-focus))/0.22)
			level := (0.025 + fold*0.52) * edge * spotlight * intensity * leftMask * (0.72 + 0.28*pnlHash(float64(j*137+i)))
			if level < 0.016 {
				continue
			}
			sz := int(math.Round(1.4 + v*2.0 + level*1.2))
			if sz < 2 {
				sz = 2
			}
			alpha := uint8(math.Round(clamp01(level) * 255))
			x0 := int(math.Round(px))
			y0 := int(math.Round(py))
			fillRectAlpha(dst, x0, y0, x0+sz, y0+sz, color.RGBA{cyan.R, cyan.G, cyan.B, alpha})
		}
	}
}

// drawPnLFireflies renders LightFun's glowing pixel fireflies ("светлячки") with soft halos
// and delicate vertical ember trails across the atmospheric space while keeping left text clear.
func drawPnLFireflies(dst *image.RGBA, foregroundPass bool) {
	type fireflySpec struct {
		x, y     float64
		size     int
		haloR    float64
		trailLen int
		bright   float64
		col      color.RGBA
	}

	cyan := color.RGBA{72, 244, 255, 255}
	mint := color.RGBA{86, 248, 206, 255}
	ice := color.RGBA{222, 250, 252, 255}

	var list []fireflySpec
	if !foregroundPass {
		// Curated + deterministic background field of fireflies across right & perimeter
		for i := 0; i < 42; i++ {
			r1 := pnlHash(float64(2026 + i*17))
			r2 := pnlHash(float64(4093 + i*31))
			r3 := pnlHash(float64(8191 + i*47))
			r4 := pnlHash(float64(12289 + i*53))

			// Weight density toward the right half and upper/lower atmosphere
			var fx, fy float64
			if i < 30 {
				fx = 680 + r1*660
				fy = 36 + r2*685
			} else {
				// Subtle sparse accents in upper-middle & top-right edge (never behind main text)
				fx = 320 + r1*520
				fy = 24 + r2*145
			}
			// Guard main typography column (left side x < 720, y > 150)
			if fx < 710 && fy > 155 {
				continue
			}

			col := cyan
			if i%5 == 0 {
				col = ice
			} else if i%3 == 0 {
				col = mint
			}
			sz := 3
			if r3 > 0.72 {
				sz = 4
			} else if r3 < 0.28 {
				sz = 2
			}
			trail := 0
			if r4 > 0.42 {
				trail = 2 + int(r4*4)
			}
			list = append(list, fireflySpec{
				x:        math.Round(fx/6) * 6,
				y:        math.Round(fy/6) * 6,
				size:     sz,
				haloR:    float64(sz)*3.6 + r3*10.0,
				trailLen: trail,
				bright:   0.26 + r3*0.48,
				col:      col,
			})
		}
	} else {
		// Curated crisp fireflies framing the 3D mascot silhouette (avoiding the metal face itself)
		curated := []fireflySpec{
			{x: 842, y: 118, size: 4, haloR: 22, trailLen: 4, bright: 0.72, col: cyan},
			{x: 762, y: 204, size: 3, haloR: 16, trailLen: 3, bright: 0.50, col: ice},
			{x: 780, y: 516, size: 4, haloR: 18, trailLen: 4, bright: 0.58, col: mint},
			{x: 834, y: 654, size: 3, haloR: 15, trailLen: 3, bright: 0.46, col: cyan},
			{x: 1266, y: 156, size: 4, haloR: 22, trailLen: 4, bright: 0.70, col: cyan},
			{x: 1314, y: 278, size: 3, haloR: 16, trailLen: 3, bright: 0.52, col: ice},
			{x: 1018, y: 74, size: 3, haloR: 16, trailLen: 3, bright: 0.56, col: cyan},
			{x: 1152, y: 104, size: 3, haloR: 17, trailLen: 2, bright: 0.50, col: ice},
			{x: 734, y: 318, size: 3, haloR: 14, trailLen: 2, bright: 0.38, col: cyan},
			{x: 1218, y: 66, size: 3, haloR: 14, trailLen: 2, bright: 0.44, col: mint},
		}
		list = curated
	}

	for _, f := range list {
		cx := f.x + float64(f.size)*0.5
		cy := f.y + float64(f.size)*0.5
		// Soft radial glow halo
		drawRadialLight(dst, cx, cy, f.haloR, f.haloR, f.col, f.bright*0.34)
		// Bright pixel core
		coreA := uint8(math.Round(clamp01(f.bright*0.92) * 255))
		x0, y0 := int(math.Round(f.x)), int(math.Round(f.y))
		fillRectAlpha(dst, x0, y0, x0+f.size, y0+f.size, color.RGBA{f.col.R, f.col.G, f.col.B, coreA})
		// Delicate upward/downward fading pixel ember trail
		stepY := f.size + 4
		for k := 1; k <= f.trailLen; k++ {
			fade := math.Pow(1.0-float64(k)/float64(f.trailLen+1), 1.8)
			ta := uint8(math.Round(clamp01(f.bright*0.62*fade) * 255))
			if ta < 6 {
				continue
			}
			ts := f.size
			if k >= f.trailLen-1 && ts > 2 {
				ts--
			}
			ty := y0 + k*stepY
			fillRectAlpha(dst, x0, ty, x0+ts, ty+ts, color.RGBA{f.col.R, f.col.G, f.col.B, ta})
		}
	}
}

// draw3DMetallicFlame renders LightFun's milled 3D metallic flame relief on the right side.
// Both eyes are cleanly and symmetrically carved through the metallic body with matching
// recessed inner chamfers — completely avoiding extrusion occlusion of the right eye.
func draw3DMetallicFlame(dst *image.RGBA, bannerTex image.Image) {
	outerBase, eyeLBase, eyeRBase := buildLightFunFlamePolys(44)

	// Positioned majestically on the right side like the Introducing LightFun frame
	const (
		cx       = 1078.0
		cy       = 428.0
		scale    = 2.66 // height ≈ 681 px on 758 px canvas
		angleRad = -0.115
	)
	outer := transformPoly(outerBase, cx, cy, scale, angleRad)
	eyeL := transformPoly(eyeLBase, cx, cy, scale, angleRad)
	eyeR := transformPoly(eyeRBase, cx, cy, scale, angleRad)

	// Compute tight bounding box covering shadow + 3D extrusion + bevel
	minX, minY := pnlCardW, pnlCardH
	maxX, maxY := 0, 0
	for _, pt := range outer {
		if int(pt.x)-55 < minX {
			minX = int(pt.x) - 55
		}
		if int(pt.y)-55 < minY {
			minY = int(pt.y) - 55
		}
		if int(pt.x)+75 > maxX {
			maxX = int(pt.x) + 75
		}
		if int(pt.y)+85 > maxY {
			maxY = int(pt.y) + 85
		}
	}
	minX = maxInt(0, minX)
	minY = maxInt(0, minY)
	maxX = minInt(pnlCardW, maxX)
	maxY = minInt(pnlCardH, maxY)
	bw := maxX - minX
	bh := maxY - minY
	if bw <= 0 || bh <= 0 {
		return
	}

	// Precompute exact SDF grids once for ultra-smooth normal-mapped 3D metallic bevels
	sdfOuter := make([]float64, bw*bh)
	sdfEyeL := make([]float64, bw*bh)
	sdfEyeR := make([]float64, bw*bh)
	for ly := 0; ly < bh; ly++ {
		py := float64(minY+ly) + 0.5
		row := ly * bw
		for lx := 0; lx < bw; lx++ {
			px := float64(minX+lx) + 0.5
			sdfOuter[row+lx] = polySignedDist(px, py, outer)
			sdfEyeL[row+lx] = polySignedDist(px, py, eyeL)
			sdfEyeR[row+lx] = polySignedDist(px, py, eyeR)
		}
	}
	sampleGrid := func(grid []float64, x, y int) float64 {
		if x < 0 {
			x = 0
		} else if x >= bw {
			x = bw - 1
		}
		if y < 0 {
			y = 0
		} else if y >= bh {
			y = bh - 1
		}
		return grid[y*bw+x]
	}

	// Prepare scaled banner texture for muted ASCII face imprint
	var faceTex *image.RGBA
	if bannerTex != nil {
		faceTex = image.NewRGBA(image.Rect(0, 0, bw, bh))
		xdraw.CatmullRom.Scale(faceTex, faceTex.Bounds(), bannerTex, bannerTex.Bounds(), draw.Src, nil)
	}

	// Muted dark titanium metallic extrusion gradient (subtle, refined, never neon)
	extrudeStops := []colorStop{
		{0.00, color.RGBA{38, 66, 70, 255}},
		{0.10, color.RGBA{102, 156, 158, 255}},
		{0.22, color.RGBA{16, 44, 49, 255}},
		{0.50, color.RGBA{7, 17, 21, 255}},
		{0.72, color.RGBA{18, 56, 61, 255}},
		{0.84, color.RGBA{64, 110, 113, 255}},
		{1.00, color.RGBA{9, 23, 28, 255}},
	}

	// Pass 1: Grounded soft 3D drop shadow on the background
	const (
		shOffX = 24
		shOffY = 30
		shRad  = 34.0
	)
	for ly := 0; ly < bh; ly++ {
		sy := ly - shOffY
		if sy < 0 || sy >= bh {
			continue
		}
		for lx := 0; lx < bw; lx++ {
			sx := lx - shOffX
			if sx < 0 || sx >= bw {
				continue
			}
			d := sdfOuter[sy*bw+sx]
			if d < shRad {
				t := 1.0 - clamp01((d+6.0)/(shRad+6.0))
				a := uint8(math.Round(t * t * 0.58 * 255))
				if a > 0 {
					blendPixel(dst, minX+lx, minY+ly, color.RGBA{2, 5, 8, a})
				}
			}
		}
	}

	// Pass 2: 3D milled metallic extrusion body (outer silhouette ONLY — never fills the eyes!)
	const (
		extSteps = 32
		extDX    = 20.0
		extDY    = 24.0
	)
	for s := extSteps; s >= 1; s-- {
		frac := float64(s) / float64(extSteps)
		ox := int(math.Round(extDX * frac))
		oy := int(math.Round(extDY * frac))
		// Slight darkening deeper into the extruded depth for realistic ambient occlusion
		depthShade := 0.56 + 0.44*(1.0-frac)
		for ly := 0; ly < bh; ly++ {
			sy := ly - oy
			if sy < 0 || sy >= bh {
				continue
			}
			for lx := 0; lx < bw; lx++ {
				sx := lx - ox
				if sx < 0 || sx >= bw {
					continue
				}
				dOut := sdfOuter[sy*bw+sx]
				if dOut > 0.7 {
					continue
				}
				// Skip front-face interior (drawn crisply in Pass 3) and never bleed into front eye cutouts
				frontOut := sdfOuter[ly*bw+lx]
				if frontOut < -1.0 {
					continue
				}
				cov := clamp01(0.5 - dOut)
				if cov <= 0.01 {
					continue
				}
				// Diagonal brushed-metal parameter across the flame body
				gT := clamp01((float64(sx)*0.60 + float64(sy)*0.72) / float64(bw+bh) * 1.45)
				mc := sampleGradient(extrudeStops, gT)
				// Subtle metallic ridge sheen near the upper front rim of the extrusion
				rimBoost := 1.0 + 0.18*math.Exp(-frac*5.0)
				r := uint8(math.Min(255, math.Round(float64(mc.R)*depthShade*rimBoost)))
				g := uint8(math.Min(255, math.Round(float64(mc.G)*depthShade*rimBoost)))
				b := uint8(math.Min(255, math.Round(float64(mc.B)*depthShade*rimBoost)))
				blendPixel(dst, minX+lx, minY+ly, color.RGBA{r, g, b, uint8(math.Round(cov * 255))})
			}
		}
	}

	// Pass 3: Muted brushed-metal front face + true SDF normal-mapped metallic bevels + symmetrical hollow eyes
	// Two directional studio lights for milled-titanium sheen
	l1x, l1y, l1z := -0.60, -0.72, 0.52
	l1Len := math.Sqrt(l1x*l1x + l1y*l1y + l1z*l1z)
	l1x, l1y, l1z = l1x/l1Len, l1y/l1Len, l1z/l1Len

	l2x, l2y, l2z := 0.72, -0.30, 0.48
	l2Len := math.Sqrt(l2x*l2x + l2y*l2y + l2z*l2z)
	l2x, l2y, l2z = l2x/l2Len, l2y/l2Len, l2z/l2Len

	// Halfway vector for Blinn-Phong specular with viewer at (0,0,1)
	h1x, h1y, h1z := l1x, l1y, l1z+1.0
	h1Len := math.Sqrt(h1x*h1x + h1y*h1y + h1z*h1z)
	h1x, h1y, h1z = h1x/h1Len, h1y/h1Len, h1z/h1Len

	h2x, h2y, h2z := l2x, l2y, l2z+1.0
	h2Len := math.Sqrt(h2x*h2x + h2y*h2y + h2z*h2z)
	h2x, h2y, h2z = h2x/h2Len, h2y/h2Len, h2z/h2Len

	faceStops := []colorStop{
		{0.00, color.RGBA{22, 54, 58, 255}},
		{0.38, color.RGBA{8, 20, 24, 255}},
		{0.78, color.RGBA{12, 31, 35, 255}},
		{1.00, color.RGBA{22, 52, 55, 255}},
	}

	const (
		outerBevelW = 10.5
		eyeBevelW   = 7.0
	)

	for ly := 0; ly < bh; ly++ {
		for lx := 0; lx < bw; lx++ {
			idx := ly*bw + lx
			dOut := sdfOuter[idx]
			if dOut > 1.2 {
				continue
			}
			dEL := sdfEyeL[idx]
			dER := sdfEyeR[idx]
			dEye := math.Min(dEL, dER) // < 0 inside EITHER eye

			// Inside either eye socket: clean symmetrical hollow cutout with subtle dark inner recess + thin inner rim shadow
			if dEye < 0.0 && dOut < 0.0 {
				eyeDepth := -dEye // positive inside eye
				// Soft darkened glass/recess shadow over the ASCII background (both eyes 100% identical!)
				recessAlpha := 0.56 + 0.24*math.Exp(-eyeDepth/4.5)
				// Subtle recessed inner titanium wall right along the eye inner edge (first 3.5px)
				if eyeDepth < 3.8 {
					wallT := 1.0 - eyeDepth/3.8
					// Compute eye normal for symmetrical inner bevel glint
					gx := (sampleGrid(sdfEyeL, lx+1, ly) - sampleGrid(sdfEyeL, lx-1, ly)) * 0.5
					gy := (sampleGrid(sdfEyeL, lx, ly+1) - sampleGrid(sdfEyeL, lx, ly-1)) * 0.5
					if dER < dEL {
						gx = (sampleGrid(sdfEyeR, lx+1, ly) - sampleGrid(sdfEyeR, lx-1, ly)) * 0.5
						gy = (sampleGrid(sdfEyeR, lx, ly+1) - sampleGrid(sdfEyeR, lx, ly-1)) * 0.5
					}
					gLen := math.Hypot(gx, gy)
					if gLen > 1e-6 {
						gx /= gLen
						gy /= gLen
					}
					// Inward-facing rim light
					rim := clamp01((-gx)*l1x + (-gy)*l1y + 0.35)
					wr := uint8(math.Round(10 + rim*58*wallT))
					wg := uint8(math.Round(24 + rim*96*wallT))
					wb := uint8(math.Round(28 + rim*98*wallT))
					blendPixel(dst, minX+lx, minY+ly, color.RGBA{wr, wg, wb, uint8(math.Round((0.68 + 0.22*wallT) * 255))})
				} else {
					blendPixel(dst, minX+lx, minY+ly, color.RGBA{4, 10, 14, uint8(math.Round(recessAlpha * 255))})
				}
				continue
			}

			// Combined solid flame SDF (d < 0 inside metal, d = 0 at outer edge OR either eye edge)
			dCombined := math.Max(dOut, -dEye)
			cov := clamp01(0.5 - dCombined)
			if cov <= 0.01 {
				continue
			}

			// Base muted obsidian-teal metallic face gradient
			uFace := clamp01((float64(lx)*0.55 + float64(ly)*0.85) / float64(bw+bh) * 1.35)
			baseCol := sampleGradient(faceStops, uFace)
			rf, gf, bf := float64(baseCol.R), float64(baseCol.G), float64(baseCol.B)

			// Subtle diagonal brushed metal anisotropy across the face
			brush := math.Sin(float64(lx)*0.22+float64(ly)*0.16)*0.5 + 0.5
			rf += brush * 3.0
			gf += brush * 5.0
			bf += brush * 5.5

			// Blend subtle ASCII banner texture onto the muted face
			if faceTex != nil {
				tc := faceTex.RGBAAt(lx, ly)
				const texMix = 0.34
				rf = lerpF(rf, float64(tc.R)*1.15, texMix)
				gf = lerpF(gf, float64(tc.G)*1.20, texMix)
				bf = lerpF(bf, float64(tc.B)*1.22, texMix)
			}

			// True 3D metallic chamfer bevel on BOTH outer edge and BOTH eyes!
			isEyeEdge := (-dEye) > dOut
			bevelW := outerBevelW
			if isEyeEdge {
				bevelW = eyeBevelW
			}
			edgeDist := -dCombined // distance inward from nearest edge (>= 0)
			if edgeDist >= 0 && edgeDist < bevelW {
				// Compute exact 2D gradient of combined SDF for the bevel slope direction
				dRight := math.Max(sampleGrid(sdfOuter, lx+1, ly), -math.Min(sampleGrid(sdfEyeL, lx+1, ly), sampleGrid(sdfEyeR, lx+1, ly)))
				dLeft := math.Max(sampleGrid(sdfOuter, lx-1, ly), -math.Min(sampleGrid(sdfEyeL, lx-1, ly), sampleGrid(sdfEyeR, lx-1, ly)))
				dDown := math.Max(sampleGrid(sdfOuter, lx, ly+1), -math.Min(sampleGrid(sdfEyeL, lx, ly+1), sampleGrid(sdfEyeR, lx, ly+1)))
				dUp := math.Max(sampleGrid(sdfOuter, lx, ly-1), -math.Min(sampleGrid(sdfEyeL, lx, ly-1), sampleGrid(sdfEyeR, lx, ly-1)))
				gx := (dRight - dLeft) * 0.5
				gy := (dDown - dUp) * 0.5
				gLen := math.Hypot(gx, gy)
				if gLen > 1e-6 {
					gx /= gLen
					gy /= gLen
				}

				// Smooth chamfer tilt: steep near edge (t=1), flat toward interior (t=0)
				t := 1.0 - edgeDist/bevelW
				slope := math.Sin(t*math.Pi*0.5) * 1.18
				nz := 1.0
				nLen := math.Sqrt(gx*gx*slope*slope + gy*gy*slope*slope + nz*nz)
				nx, ny, nz := (gx*slope)/nLen, (gy*slope)/nLen, nz/nLen

				// Blinn-Phong metallic shading (muted cool titanium + crisp silver-cyan specular edge)
				diff1 := math.Max(0, nx*l1x+ny*l1y+nz*l1z)
				diff2 := math.Max(0, nx*l2x+ny*l2y+nz*l2z)
				spec1 := math.Pow(math.Max(0, nx*h1x+ny*h1y+nz*h1z), 18.0)
				spec2 := math.Pow(math.Max(0, nx*h2x+ny*h2y+nz*h2z), 14.0)

				// Muted brushed titanium bevel tint
				bevR := 12.0 + diff1*48.0 + diff2*20.0 + spec1*138.0 + spec2*62.0
				bevG := 28.0 + diff1*82.0 + diff2*38.0 + spec1*178.0 + spec2*96.0
				bevB := 32.0 + diff1*84.0 + diff2*40.0 + spec1*180.0 + spec2*100.0

				mixBevel := math.Pow(t, 0.72) * 0.88
				rf = lerpF(rf, bevR, mixBevel)
				gf = lerpF(gf, bevG, mixBevel)
				bf = lerpF(bf, bevB, mixBevel)

				// Precision hairline metallic outline right on the milled crest (outer + both eyes)
				if edgeDist < 2.2 {
					rimCrest := 1.0 - edgeDist/2.2
					lightFactor := 0.34 + 0.66*clamp01(diff1*0.85+diff2*0.45+spec1*0.7)
					// Slightly subtler outline on eyes so they feel crisp yet balanced
					if isEyeEdge {
						lightFactor *= 0.86
					}
					strokeR := 66.0 + 102.0*lightFactor
					strokeG := 112.0 + 114.0*lightFactor
					strokeB := 116.0 + 112.0*lightFactor
					rf = lerpF(rf, strokeR, rimCrest*0.72)
					gf = lerpF(gf, strokeG, rimCrest*0.72)
					bf = lerpF(bf, strokeB, rimCrest*0.72)
				}
			}

			outCol := color.RGBA{
				R: uint8(math.Min(255, math.Max(0, math.Round(rf)))),
				G: uint8(math.Min(255, math.Max(0, math.Round(gf)))),
				B: uint8(math.Min(255, math.Max(0, math.Round(bf)))),
				A: uint8(math.Round(cov * 255)),
			}
			blendPixel(dst, minX+lx, minY+ly, outCol)
		}
	}
}

// getPnLBrandFlameIcon pre-renders a razor-sharp anti-aliased cyan LightFun flame logo
// for the top-left "LightFun" brand header (exact lightfun.svg proportions).
func getPnLBrandFlameIcon() *image.RGBA {
	pnlBrandLogoOnce.Do(func() {
		const (
			iw = 36
			ih = 52
		)
		outerBase, eyeLBase, eyeRBase := buildLightFunFlamePolys(36)
		scale := 46.0 / 256.0
		outer := transformPoly(outerBase, float64(iw)/2, float64(ih)/2, scale, 0)
		eyeL := transformPoly(eyeLBase, float64(iw)/2, float64(ih)/2, scale, 0)
		eyeR := transformPoly(eyeRBase, float64(iw)/2, float64(ih)/2, scale, 0)

		icon := image.NewRGBA(image.Rect(0, 0, iw, ih))
		for y := 0; y < ih; y++ {
			py := float64(y) + 0.5
			for x := 0; x < iw; x++ {
				px := float64(x) + 0.5
				dOut := polySignedDist(px, py, outer)
				dEye := math.Min(polySignedDist(px, py, eyeL), polySignedDist(px, py, eyeR))
				d := math.Max(dOut, -dEye)
				cov := clamp01(0.5 - d)
				if cov <= 0.01 {
					continue
				}
				// Subtle top-to-bottom cyan sheen (#6cf9ff -> #39e8f5)
				t := float64(y) / float64(ih)
				r := uint8(math.Round(lerpF(112, 54, t)))
				g := uint8(math.Round(lerpF(252, 232, t)))
				b := uint8(math.Round(lerpF(255, 246, t)))
				a := uint8(math.Round(cov * 255))
				icon.SetRGBA(x, y, color.RGBA{r, g, b, a})
			}
		}
		pnlBrandLogo = icon
	})
	return pnlBrandLogo
}

// getPnLCardMasterBg renders and caches the full LightFun PNL card background
// (ASCII texture + obsidian left veil + cyan ambient glow + pixel wave + 3D metallic mascot + fireflies).
func getPnLCardMasterBg() *image.RGBA {
	pnlMasterBgOnce.Do(func() {
		bg := image.NewRGBA(image.Rect(0, 0, pnlCardW, pnlCardH))
		night := color.RGBA{6, 9, 14, 255}
		fillRect(bg, 0, 0, pnlCardW, pnlCardH, night)

		tex := decodePnLBannerTexture()
		if tex != nil {
			drawCoverImage(bg, tex, 0.72, 0.88)
		}

		// Smooth horizontal obsidian readability veil on the left half (clean dark stage behind numbers)
		for y := 0; y < pnlCardH; y++ {
			ny := float64(y) / float64(pnlCardH)
			// Subtle top/bottom vignette
			vEdge := 0.14 * (1.0 - math.Sin(ny*math.Pi))
			for x := 0; x < pnlCardW; x++ {
				nx := float64(x) / float64(pnlCardW)
				leftFade := 0.84 * (1.0 - smoothstepF(0.10, 0.76, nx))
				a := clamp01(leftFade + vEdge)
				if a > 0.01 {
					blendPixel(bg, x, y, color.RGBA{6, 10, 14, uint8(math.Round(a * 255))})
				}
			}
		}

		// Subtle cyan ambient glow behind the right-side 3D mascot
		drawRadialLight(bg, 1075, 425, 460, 400, color.RGBA{69, 243, 255, 255}, 0.115)
		drawRadialLight(bg, 940, 715, 520, 190, color.RGBA{42, 212, 200, 255}, 0.075)

		// Perspective cyan pixel wave across bottom-right floor
		drawPnLPixelWeave(bg)

		// Background field of glowing fireflies ("светлячки")
		drawPnLFireflies(bg, false)

		// Muted 3D milled metallic LightFun mascot (symmetrical sharp eyes + metallic bevel rim)
		draw3DMetallicFlame(bg, tex)

		// Subtle foreground firefly accents framing the 3D mascot
		drawPnLFireflies(bg, true)

		pnlMasterBg = bg
	})
	return pnlMasterBg
}

// --- High-craft Circular Avatar, Triangle Arrow, and Pill Helpers ---

func drawCircularAvatar(dst *image.RGBA, icon image.Image, symbol string, x, y, size int) {
	if size <= 0 {
		return
	}
	cx := float64(x) + float64(size)*0.5
	cy := float64(y) + float64(size)*0.5
	r := float64(size) * 0.5

	// Prepare cover-scaled icon if present
	var scaled *image.RGBA
	if icon != nil && !icon.Bounds().Empty() {
		sb := icon.Bounds()
		sw, sh := sb.Dx(), sb.Dy()
		// Center-crop to square
		crop := sb
		if sw > sh {
			pad := (sw - sh) / 2
			crop = image.Rect(sb.Min.X+pad, sb.Min.Y, sb.Min.X+pad+sh, sb.Max.Y)
		} else if sh > sw {
			pad := (sh - sw) / 2
			crop = image.Rect(sb.Min.X, sb.Min.Y+pad, sb.Max.X, sb.Min.Y+pad+sw)
		}
		scaled = image.NewRGBA(image.Rect(0, 0, size, size))
		// Dark obsidian backing for transparent PNG token logos
		fillRect(scaled, 0, 0, size, size, color.RGBA{12, 18, 24, 255})
		xdraw.CatmullRom.Scale(scaled, scaled.Bounds(), icon, crop, draw.Over, nil)
	}

	// Render anti-aliased circle (icon or dark-teal monogram fallback)
	for dy := 0; dy < size; dy++ {
		py := float64(y+dy) + 0.5
		for dx := 0; dx < size; dx++ {
			px := float64(x+dx) + 0.5
			dist := math.Hypot(px-cx, py-cy)
			cov := clamp01(r - dist + 0.5)
			if cov <= 0.01 {
				continue
			}
			var c color.RGBA
			if scaled != nil {
				c = scaled.RGBAAt(dx, dy)
			} else {
				// Clean dark-teal metallic fallback circle
				t := float64(dy) / float64(size)
				c = color.RGBA{
					R: uint8(math.Round(lerpF(20, 10, t))),
					G: uint8(math.Round(lerpF(48, 26, t))),
					B: uint8(math.Round(lerpF(54, 32, t))),
					A: 255,
				}
			}
			c.A = uint8(math.Round(float64(c.A) * cov))
			blendPixel(dst, x+dx, y+dy, c)
		}
	}

	// Subtle crisp 1.5px rim ring around avatar
	for dy := -2; dy <= size+1; dy++ {
		py := float64(y+dy) + 0.5
		for dx := -2; dx <= size+1; dx++ {
			px := float64(x+dx) + 0.5
			dist := math.Hypot(px-cx, py-cy)
			ring := 1.0 - math.Abs(dist-(r-0.6))/1.4
			if ring > 0 {
				blendPixel(dst, x+dx, y+dy, color.RGBA{215, 244, 246, uint8(math.Round(ring * 46))})
			}
		}
	}

	// Fallback monogram if no icon image
	if scaled == nil {
		clean := strings.TrimLeft(strings.TrimSpace(symbol), "$")
		letter := "?"
		if len(clean) > 0 {
			letter = strings.ToUpper(clean[:1])
		}
		drawTextCenterInBox(dst, x, y, x+size, y+size, letter, size*46/100, weightBold, color.RGBA{72, 244, 255, 255})
	}
}

// drawFilledTriangle draws a razor-sharp anti-aliased ▲ or ▼ indicator (matching Chainzy's delta arrow).
func drawFilledTriangle(dst *image.RGBA, x0, y0, w, h int, up bool, c color.RGBA) {
	if w <= 0 || h <= 0 {
		return
	}
	var pts []vec2
	if up {
		pts = []vec2{
			{float64(x0) + float64(w)*0.5, float64(y0)},
			{float64(x0 + w), float64(y0 + h)},
			{float64(x0), float64(y0 + h)},
		}
	} else {
		pts = []vec2{
			{float64(x0), float64(y0)},
			{float64(x0 + w), float64(y0)},
			{float64(x0) + float64(w)*0.5, float64(y0 + h)},
		}
	}
	for y := y0 - 1; y <= y0+h+1; y++ {
		for x := x0 - 1; x <= x0+w+1; x++ {
			d := polySignedDist(float64(x)+0.5, float64(y)+0.5, pts)
			cov := clamp01(0.5 - d)
			if cov > 0.01 {
				blendPixel(dst, x, y, color.RGBA{c.R, c.G, c.B, uint8(math.Round(float64(c.A) * cov))})
			}
		}
	}
}

func drawTextTrackedMidY(img *image.RGBA, x, centerY int, text string, size int, w fontWeight, trackPx float64, c color.RGBA) int {
	if text == "" {
		return x
	}
	fontDrawMu.Lock()
	defer fontDrawMu.Unlock()
	face := getFaceLocked(w, size)
	if face == nil {
		return x
	}
	baselineY := opticalCenterBaselineLocked(face, text, centerY)
	curX := float64(x)
	d := &font.Drawer{
		Dst:  img,
		Src:  image.NewUniform(c),
		Face: face,
	}
	var prev rune
	for i, r := range text {
		if i > 0 {
			curX += float64(face.Kern(prev, r)) / 64.0
			curX += trackPx
		}
		d.Dot = fixed.Point26_6{
			X: fixed.Int26_6(math.Round(curX * 64)),
			Y: fixed.I(baselineY),
		}
		d.DrawString(string(r))
		if adv, ok := face.GlyphAdvance(r); ok {
			curX += float64(adv) / 64.0
		}
		prev = r
	}
	return int(math.Round(curX))
}

func measureTextTrackedPx(text string, size int, w fontWeight, trackPx float64) int {
	if text == "" {
		return 0
	}
	fontDrawMu.Lock()
	defer fontDrawMu.Unlock()
	face := getFaceLocked(w, size)
	if face == nil {
		return len(text) * (size / 2)
	}
	curX := 0.0
	var prev rune
	for i, r := range text {
		if i > 0 {
			curX += float64(face.Kern(prev, r)) / 64.0
			curX += trackPx
		}
		if adv, ok := face.GlyphAdvance(r); ok {
			curX += float64(adv) / 64.0
		}
		prev = r
	}
	return int(math.Ceil(curX))
}

// --- Clean Chainzy-Inspired Number Formatting ---

func trimZeroDecimal(s string) string {
	if !strings.Contains(s, ".") {
		return s
	}
	s = strings.TrimRight(s, "0")
	return strings.TrimRight(s, ".")
}

func fmtPnLCompactNum(v float64, decimals int) string {
	av := math.Abs(v)
	if av >= 1_000_000_000 {
		return trimZeroDecimal(fmt.Sprintf("%.*f", decimals, av/1_000_000_000)) + "B"
	}
	if av >= 1_000_000 {
		return trimZeroDecimal(fmt.Sprintf("%.*f", decimals, av/1_000_000)) + "M"
	}
	if av >= 1_000 {
		return trimZeroDecimal(fmt.Sprintf("%.*f", decimals, av/1_000)) + "K"
	}
	if av >= 100 {
		return addCommas(fmt.Sprintf("%.0f", av))
	}
	return fmt.Sprintf("%.2f", av)
}

func fmtPnLHeroUSD(absVal float64) string {
	av := math.Abs(absVal)
	switch {
	case av >= 1_000_000:
		return "$" + trimZeroDecimal(fmt.Sprintf("%.2f", av/1_000_000)) + "M"
	case av >= 100:
		return "$" + addCommas(fmt.Sprintf("%.0f", av))
	default:
		return fmt.Sprintf("$%.2f", av)
	}
}

func fmtPnLStatUSD(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "-"
	}
	if v < 0 {
		return "−$" + fmtPnLCompactNum(math.Abs(v), 1)
	}
	return "$" + fmtPnLCompactNum(v, 1)
}

func fmtPnLEntryPrice(p float64) string {
	if p <= 0 || math.IsNaN(p) || math.IsInf(p, 0) {
		return "-"
	}
	switch {
	case p >= 10_000:
		return "$" + addCommas(fmt.Sprintf("%.0f", p))
	case p >= 1_000:
		s := fmt.Sprintf("%.2f", p)
		parts := strings.SplitN(s, ".", 2)
		dec := strings.TrimRight(parts[1], "0")
		if dec == "" {
			return "$" + addCommas(parts[0])
		}
		return "$" + addCommas(parts[0]) + "." + dec
	case p >= 1:
		s := fmt.Sprintf("%.4f", p)
		parts := strings.SplitN(s, ".", 2)
		dec := strings.TrimRight(parts[1], "0")
		if len(dec) < 2 {
			dec = parts[1][:2]
		}
		return "$" + parts[0] + "." + dec
	case p >= 0.01:
		return "$" + trimZeroDecimal(fmt.Sprintf("%.4f", p))
	case p >= 0.0001:
		return "$" + trimZeroDecimal(fmt.Sprintf("%.6f", p))
	default:
		return "$" + trimZeroDecimal(fmt.Sprintf("%.8f", p))
	}
}

func fmtPnLDeltaPct(pct float64) string {
	av := math.Abs(pct)
	if math.IsNaN(av) || math.IsInf(av, 0) {
		return ""
	}
	if av >= 1_000 {
		return addCommas(fmt.Sprintf("%.0f", av)) + "%"
	}
	if av >= 100 {
		return trimZeroDecimal(fmt.Sprintf("%.1f", av)) + "%"
	}
	if av >= 10 {
		return trimZeroDecimal(fmt.Sprintf("%.1f", av)) + "%"
	}
	return trimZeroDecimal(fmt.Sprintf("%.1f", av)) + "%"
}

// RenderUnifiedPnLCardPNG renders the canonical LightFun 1360x758 shareable PNL card
// (Chainzy-style clean layout + LightFun ASCII/fireflies + 3D milled metallic mascot).
func RenderUnifiedPnLCardPNG(spec PnLCardSpec) ([]byte, error) {
	master := getPnLCardMasterBg()
	img := image.NewRGBA(image.Rect(0, 0, pnlCardW, pnlCardH))
	draw.Draw(img, img.Bounds(), master, image.Point{}, draw.Src)

	const leftX = 64
	profitCol := color.RGBA{60, 255, 178, 255} // #3cffb2 LightFun mint
	lossCol := color.RGBA{255, 84, 112, 255}   // #ff5470 vivid coral loss
	whiteCol := color.RGBA{244, 248, 248, 255} // #f4f8f8 crisp white
	mutedCol := color.RGBA{144, 166, 170, 255} // #90a6aa cool slate label

	// 1. Top-left brand lockup: [Flame Icon] LightFun
	const brandMidY = 72
	brandIcon := getPnLBrandFlameIcon()
	if brandIcon != nil {
		b := brandIcon.Bounds()
		draw.Draw(img, image.Rect(leftX, brandMidY-b.Dy()/2-1, leftX+b.Dx(), brandMidY-b.Dy()/2-1+b.Dy()), brandIcon, b.Min, draw.Over)
		drawTextTrackedMidY(img, leftX+b.Dx()+12, brandMidY, "LightFun", 42, weightBold, -1.4, whiteCol)
	} else {
		drawTextTrackedMidY(img, leftX, brandMidY, "LightFun", 42, weightBold, -1.4, whiteCol)
	}

	// 2. Asset Row: [Avatar] [SYMBOL] [Optional Badge] — all cleanly aligned on one row!
	const (
		assetMidY  = 230
		avatarSize = 86
	)
	drawCircularAvatar(img, spec.Icon, spec.Symbol, leftX, assetMidY-avatarSize/2, avatarSize)

	sym := strings.TrimSpace(spec.Symbol)
	if sym == "" {
		sym = "TOKEN"
	}
	symX := leftX + avatarSize + 22
	symSize := 76
	symTrack := -2.2
	maxSymW := 520
	if spec.BadgeText != "" {
		maxSymW = 365
	}
	for symSize > 44 && measureTextTrackedPx(sym, symSize, weightBold, symTrack) > maxSymW {
		symSize -= 4
	}
	symEndX := drawTextTrackedMidY(img, symX, assetMidY, sym, symSize, weightBold, symTrack, whiteCol)

	if badge := strings.TrimSpace(spec.BadgeText); badge != "" {
		bc := spec.BadgeColor
		if bc.A == 0 {
			bc = colCyan
		}
		const (
			badgeFontSize = 26
			badgePadX     = 18
			badgeH        = 46
		)
		bw := measureTextTrackedPx(badge, badgeFontSize, weightBold, 0.2) + badgePadX*2
		bx0 := symEndX + 20
		by0 := assetMidY - badgeH/2
		bx1 := bx0 + bw
		by1 := by0 + badgeH
		fillRoundedRect(img, bx0, by0, bx1, by1, 10, color.RGBA{bc.R, bc.G, bc.B, 34})
		strokeRoundedRect(img, bx0, by0, bx1, by1, 10, color.RGBA{bc.R, bc.G, bc.B, 96})
		drawTextCenterInBox(img, bx0, by0, bx1, by1, badge, badgeFontSize, weightBold, bc)
	}

	// 3. Giant Hero PNL Dollar Amount (Chainzy rhythm: medium sign + huge bold USD value)
	const heroMidY = 408
	isLoss := spec.PnlUsd < -0.0049
	isProfit := spec.PnlUsd >= 0.005
	heroCol := profitCol
	if isLoss {
		heroCol = lossCol
	} else if !isProfit {
		heroCol = whiteCol
	}

	heroStr := fmtPnLHeroUSD(spec.PnlUsd)
	heroFontSize := 132
	heroTrack := -4.8
	signFontSize := 92
	signText := ""
	if isProfit {
		signText = "+"
	} else if isLoss {
		signText = "−"
	}

	// Ensure hero PNL never collides with the 3D mascot (safe right boundary ~ 775px)
	const maxHeroW = 710
	for heroFontSize > 74 {
		w := measureTextTrackedPx(heroStr, heroFontSize, weightBold, heroTrack)
		if signText != "" {
			w += measureTextPx(signText, signFontSize, weightMedium) + 14
		}
		if w <= maxHeroW {
			break
		}
		heroFontSize -= 6
		signFontSize = int(math.Round(float64(heroFontSize) * 0.70))
		heroTrack = -float64(heroFontSize) * 0.036
	}

	curHeroX := leftX
	if signText != "" {
		sw := measureTextPx(signText, signFontSize, weightMedium)
		drawTextMidY(img, curHeroX, heroMidY, signText, signFontSize, weightMedium, heroCol)
		curHeroX += sw + 14
	}
	drawTextTrackedMidY(img, curHeroX, heroMidY, heroStr, heroFontSize, weightBold, heroTrack, heroCol)

	// 4. Bottom 3-Column Metrics: AVG Entry | Invested | Total (with ▲ / ▼ % right next to Total)
	const (
		statLabelMidY = 596
		statValueMidY = 648
		labelSize     = 29
		valSize       = 44
		deltaFontSize = 33
	)

	avgText := strings.TrimSpace(spec.AvgEntryText)
	if avgText == "" {
		avgText = "-"
	}
	invText := fmtPnLStatUSD(spec.InvestedUsd)
	totText := fmtPnLStatUSD(spec.TotalUsd)

	// Dynamic anti-overlap column spacing (clean Chainzy proportions with safe minimum gaps)
	col1X := leftX
	col1W := maxInt(measureTextPx("AVG Entry", labelSize, weightMedium), measureTextTrackedPx(avgText, valSize, weightMedium, -0.6))
	col2X := maxInt(304, col1X+col1W+56)
	col2W := maxInt(measureTextPx("Invested", labelSize, weightMedium), measureTextTrackedPx(invText, valSize, weightMedium, -0.6))
	col3X := maxInt(528, col2X+col2W+56)

	// Column 1: AVG Entry
	drawTextMidY(img, col1X, statLabelMidY, "AVG Entry", labelSize, weightMedium, mutedCol)
	drawTextTrackedMidY(img, col1X, statValueMidY, avgText, valSize, weightMedium, -0.6, whiteCol)

	// Column 2: Invested
	drawTextMidY(img, col2X, statLabelMidY, "Invested", labelSize, weightMedium, mutedCol)
	drawTextTrackedMidY(img, col2X, statValueMidY, invText, valSize, weightMedium, -0.6, whiteCol)

	// Column 3: Total + inline ▲ / ▼ %
	drawTextMidY(img, col3X, statLabelMidY, "Total", labelSize, weightMedium, mutedCol)
	totEndX := drawTextTrackedMidY(img, col3X, statValueMidY, totText, valSize, weightMedium, -0.6, whiteCol)

	if spec.HasDelta {
		pctStr := fmtPnLDeltaPct(spec.DeltaPct)
		if pctStr != "" {
			deltaCol := profitCol
			up := true
			if spec.DeltaPct < 0 {
				deltaCol = lossCol
				up = false
			}
			dx := totEndX + 14
			if math.Abs(spec.DeltaPct) >= 0.005 {
				const triW, triH = 15, 13
				drawFilledTriangle(img, dx, statValueMidY-triH/2+2, triW, triH, up, deltaCol)
				dx += triW + 7
			}
			drawTextTrackedMidY(img, dx, statValueMidY+2, pctStr, deltaFontSize, weightMedium, -0.4, deltaCol)
		}
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// RenderPnLCardPNG renders a LightFun Launchpad position PNL card (backward-compatible signature).
func RenderPnLCardPNG(pos *PortfolioPosition, walletAddr string) ([]byte, error) {
	return RenderPnLCardWithIconPNG(pos, walletAddr, nil)
}

// RenderPnLCardWithIconPNG renders a LightFun Launchpad token PNL card with its circular avatar.
func RenderPnLCardWithIconPNG(pos *PortfolioPosition, _ string, icon image.Image) ([]byte, error) {
	if pos == nil {
		return nil, fmt.Errorf("nil position")
	}
	invested := pos.CostBasisUsdc
	if invested <= 0 {
		invested = pos.BoughtUsdc
	}
	if invested <= 0 && pos.ValueUsdc-pos.UnrealizedPnlUsdc > 0 {
		invested = pos.ValueUsdc - pos.UnrealizedPnlUsdc
	}
	total := pos.ValueUsdc
	pnlUsd := pos.UnrealizedPnlUsdc
	pnlPct := pos.UnrealizedPnlPct
	hasDelta := !math.IsNaN(pnlPct) && !math.IsInf(pnlPct, 0)
	if invested > 0 && (!hasDelta || (pnlPct == 0 && math.Abs(pnlUsd) > 0.005)) {
		pnlPct = (pnlUsd / invested) * 100
		hasDelta = !math.IsNaN(pnlPct) && !math.IsInf(pnlPct, 0)
	}

	// Chainzy-style AVG Entry Market Cap for LightFun launchpad tokens
	avgEntryText := "-"
	if pos.AvgEntryPriceUsdc > 0 && pos.PriceUsdc > 0 && pos.MarketCapUsdc > 0 {
		entryMcap := pos.AvgEntryPriceUsdc * (pos.MarketCapUsdc / pos.PriceUsdc)
		avgEntryText = fmtPnLStatUSD(entryMcap)
	} else if pos.AvgEntryPriceUsdc > 0 {
		avgEntryText = fmtPnLEntryPrice(pos.AvgEntryPriceUsdc)
	} else if pos.MarketCapUsdc > 0 {
		avgEntryText = fmtPnLStatUSD(pos.MarketCapUsdc)
	}

	sym := strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(pos.Symbol)), "$")
	if sym == "" {
		sym = "TOKEN"
	}

	return RenderUnifiedPnLCardPNG(PnLCardSpec{
		Symbol:       "$" + sym,
		Icon:         icon,
		PnlUsd:       pnlUsd,
		AvgEntryText: avgEntryText,
		InvestedUsd:  invested,
		TotalUsd:     total,
		DeltaPct:     pnlPct,
		HasDelta:     hasDelta,
	})
}

// RenderCorePnLCardPNG renders a Lighter Core Perp or Spot PNL card with circular token avatar.
func RenderCorePnLCardPNG(pos *CorePositionView, _ string, icon image.Image) ([]byte, error) {
	if pos == nil {
		return nil, fmt.Errorf("nil position")
	}
	isPerp := strings.EqualFold(pos.MarketKind, "PERP")
	pnlUsd := pos.UnrealizedPnlUsd

	var (
		sym       string
		badgeText string
		badgeCol  color.RGBA
		invested  float64
		total     float64
	)

	if isPerp {
		sym = strings.ToUpper(strings.TrimSpace(pos.Symbol))
		lev := math.Max(1, math.Round(pos.Leverage))
		side := strings.ToUpper(strings.TrimSpace(pos.Side))
		if side == "" {
			side = "LONG"
		}
		badgeText = fmt.Sprintf("%s %.0fX", side, lev)
		if side == "SHORT" {
			badgeCol = color.RGBA{255, 84, 112, 255}
		} else {
			badgeCol = color.RGBA{60, 255, 178, 255}
		}
		invested = pos.MarginUsd
		if invested <= 0 && pos.NotionalUsd > 0 {
			invested = pos.NotionalUsd / math.Max(1, pos.Leverage)
		}
		total = invested + pnlUsd
		if total < 0 {
			total = 0
		}
	} else {
		base := strings.SplitN(strings.TrimSpace(pos.Symbol), "/", 2)[0]
		sym = strings.ToUpper(strings.TrimSpace(base))
		badgeText = "SPOT"
		badgeCol = color.RGBA{69, 243, 255, 255}
		if pos.EntryPrice > 0 && pos.SizeBase > 0 {
			invested = pos.EntryPrice * pos.SizeBase
		} else if pos.NotionalUsd-pnlUsd > 0 {
			invested = pos.NotionalUsd - pnlUsd
		} else {
			invested = pos.NotionalUsd
		}
		total = pos.NotionalUsd
	}

	pnlPct := pos.UnrealizedPnlPct
	hasDelta := !math.IsNaN(pnlPct) && !math.IsInf(pnlPct, 0)
	if invested > 0 && (!hasDelta || (pnlPct == 0 && math.Abs(pnlUsd) > 0.005)) {
		pnlPct = (pnlUsd / invested) * 100
		hasDelta = !math.IsNaN(pnlPct) && !math.IsInf(pnlPct, 0)
	}

	avgEntry := pos.EntryPrice
	if avgEntry <= 0 && pos.SizeBase > 0 && invested > 0 {
		avgEntry = invested / pos.SizeBase
	}

	return RenderUnifiedPnLCardPNG(PnLCardSpec{
		Symbol:       sym,
		BadgeText:    badgeText,
		BadgeColor:   badgeCol,
		Icon:         icon,
		PnlUsd:       pnlUsd,
		AvgEntryText: fmtPnLEntryPrice(avgEntry),
		InvestedUsd:  invested,
		TotalUsd:     total,
		DeltaPct:     pnlPct,
		HasDelta:     hasDelta,
	})
}
