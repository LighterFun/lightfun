package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"image"
	"image/color"
	"image/draw"
	_ "image/jpeg"
	"image/png"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/srwiley/oksvg"
	"github.com/srwiley/rasterx"
	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const (
	emojiNamespacePerps    = "perps"
	emojiNamespaceSpot     = "spot"
	usdcEmojiEntityKey     = "perps:usdc_padded"
	lightFunEmojiEntityKey = "perps:lightfun_logo"
	lighterEmojiEntityKey  = "perps:lighter_iconmark"
	navPrevEmojiEntityKey  = "perps:nav_prev"
	navNextEmojiEntityKey  = "perps:nav_next"

	emojiPackMaxStickers = 200
	emojiCanvasSize      = 100
	emojiCanvasInset     = 10
	avatarCanvasSize     = 256

	lighterAssetsTokenBase = "https://assets.lighter.xyz/fe/token"

	// Official LightFun flame iconmark (transparent background; both eye cutouts wound opposite
	// to the outer flame so oksvg NonZero and EvenOdd renderers both cut out both eyes cleanly).
	lightFunLogoSVG = `<svg xmlns="http://www.w3.org/2000/svg" width="170" height="256" viewBox="0 0 170 256"><path fill="#4DFFFF" fill-rule="evenodd" d="M 0 117.8 L 22.3 147.3 C 29.5 102.4 32.7 52.8 32.7 0 L 79.6 90.9 Q 89.5 71.8 95.5 50 C 112.5 70.2 125.8 95.4 134.3 124.3 Q 144.8 105.8 150.8 84.9 C 160.2 112.4 170 139.8 170 168 C 170 215.8 132 256 85 256 C 38 256 0 215.8 0 168 Z M 40.8 165.8 C 51.4 207.3 68.6 210.4 78.5 197.4 L 40.8 165.8 Z M 136.8 165.8 L 99.1 197.4 C 109 210.4 126.2 207.3 136.8 165.8 Z"/></svg>`

	// Official Lighter iconmark (design/lightfun/light_iconmark.svg, transparent background).
	lighterIconmarkSVG = `<svg width="106" height="192" viewBox="0 0 106 192" fill="none" xmlns="http://www.w3.org/2000/svg"><path d="M0 191.99L45.8955 152.759V0L0 41.3726V191.99Z" fill="#F3F3F3"/><path d="M59.8846 192L105.78 152.845V92.001L59.8846 133.258V192Z" fill="#F3F3F3"/></svg>`

	// Minimalist pagination arrow chevrons (transparent background, padded safe margins).
	navPrevArrowSVG = `<svg xmlns="http://www.w3.org/2000/svg" width="256" height="256" viewBox="0 0 256 256"><path fill="#F3F3F3" d="M158 58 L88 128 L158 198 L174 182 L120 128 L174 74 Z"/></svg>`
	navNextArrowSVG = `<svg xmlns="http://www.w3.org/2000/svg" width="256" height="256" viewBox="0 0 256 256"><path fill="#F3F3F3" d="M98 58 L168 128 L98 198 L82 182 L136 128 L82 74 Z"/></svg>`
)

var (
	svgMaskBlockRe = regexp.MustCompile(`(?is)<mask\b[^>]*>.*?</mask>`)
	svgMaskAttrRe  = regexp.MustCompile(`(?i)\s+mask="url\([^)]*\)"`)
	nonSlugRe      = regexp.MustCompile(`[^a-z0-9_]+`)
)

type emojiPackRecord struct {
	Namespace    string
	Sequence     int
	PackName     string
	Title        string
	StickerCount int
	Status       string
}

type EmojiPackManager struct {
	db       *sql.DB
	tg       *tgClient
	http     *http.Client
	cacheDir string

	mu          sync.RWMutex
	ownerID     int64
	botUsername string
	emojiIDs         map[string]string      // "ns\x00key" -> custom_emoji_id
	avatars          map[string]image.Image // "ns\x00key" -> 256x256 RGBA image
	avatarPNGs       map[string][]byte      // "ns\x00key" -> cached PNG bytes for fast web serving
	avatarThumbs     map[string]string      // "PERP:BTC" / "SPOT:LIT" -> 56x56 data URI
	avatarBundleJSON []byte                 // pre-serialized JSON for GET /api/avatars/bundle
	avatarBundleETag string                 // strong ETag for GET /api/avatars/bundle
	usdcBadge        image.Image

	uploadMu sync.Mutex // serializes Telegram sticker-set mutations so before/after diff is exact
	inFlight map[string]chan struct{}
	flMu     sync.Mutex
}

func NewEmojiPackManager(db *sql.DB, tg *tgClient, cfg Config) *EmojiPackManager {
	dir := strings.TrimSpace(cfg.AvatarCacheDir)
	if dir != "" {
		_ = os.MkdirAll(dir, 0o755)
	}
	m := &EmojiPackManager{
		db: db,
		tg: tg,
		http: &http.Client{
			Timeout: 8 * time.Second,
			Transport: &http.Transport{
				MaxIdleConns:        64,
				MaxIdleConnsPerHost: 32,
				IdleConnTimeout:     90 * time.Second,
				ForceAttemptHTTP2:   true,
			},
		},
		cacheDir:     dir,
		ownerID:      cfg.TelegramEmojiOwnerID,
		botUsername:  strings.TrimPrefix(strings.TrimSpace(cfg.TelegramBotUsername), "@"),
		emojiIDs:     make(map[string]string),
		avatars:      make(map[string]image.Image),
		avatarPNGs:   make(map[string][]byte),
		avatarThumbs: make(map[string]string),
		inFlight:     make(map[string]chan struct{}),
	}
	m.hydrateFromDB()
	m.loadWebAvatarBundleFromDisk()
	return m
}

func emojiCacheKey(ns, key string) string {
	return strings.ToLower(strings.TrimSpace(ns)) + "\x00" + strings.ToLower(strings.TrimSpace(key))
}

func perpEmojiKey(symbol string) string {
	return "perps:" + strings.ToLower(strings.TrimSpace(symbol))
}

func spotEmojiKey(baseSymbol, quoteSymbol string) string {
	b := strings.ToLower(strings.TrimSpace(baseSymbol))
	q := strings.ToLower(strings.TrimSpace(quoteSymbol))
	if q == "" {
		q = "usdc"
	}
	return "spot:" + b + "_" + q
}

func (m *EmojiPackManager) SetBotIdentity(username string, fallbackOwnerID int64) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if u := strings.TrimPrefix(strings.TrimSpace(username), "@"); u != "" {
		m.botUsername = u
	}
	if m.ownerID <= 0 && fallbackOwnerID > 0 {
		m.ownerID = fallbackOwnerID
	}
}

func (m *EmojiPackManager) ResolveOwnerID() int64 {
	if m == nil {
		return 0
	}
	m.mu.RLock()
	id := m.ownerID
	m.mu.RUnlock()
	if id > 0 {
		return id
	}
	if m.db != nil {
		var firstID int64
		if err := m.db.QueryRow(`SELECT telegram_id FROM tg_users ORDER BY created_at ASC LIMIT 1`).Scan(&firstID); err == nil && firstID > 0 {
			m.mu.Lock()
			if m.ownerID <= 0 {
				m.ownerID = firstID
			}
			id = m.ownerID
			m.mu.Unlock()
		}
	}
	return id
}

func (m *EmojiPackManager) hydrateFromDB() {
	if m == nil || m.db == nil {
		return
	}
	rows, err := m.db.Query(`SELECT namespace, entity_key, custom_emoji_id FROM tg_custom_emojis WHERE custom_emoji_id != ''`)
	if err != nil {
		return
	}
	defer rows.Close()
	m.mu.Lock()
	for rows.Next() {
		var ns, key, eid string
		if rows.Scan(&ns, &key, &eid) == nil && strings.TrimSpace(eid) != "" {
			clean := strings.TrimSpace(eid)
			m.emojiIDs[emojiCacheKey(ns, key)] = clean
			if strings.EqualFold(ns, emojiNamespacePerps) {
				switch strings.ToLower(strings.TrimSpace(key)) {
				case usdcEmojiEntityKey:
					setActiveUSDCEmojiID(clean)
				case lightFunEmojiEntityKey:
					setActiveLightFunEmojiID(clean)
				case lighterEmojiEntityKey:
					setActiveLighterEmojiID(clean)
				case navPrevEmojiEntityKey:
					setActivePrevEmojiID(clean)
				case navNextEmojiEntityKey:
					setActiveNextEmojiID(clean)
				}
			}
		}
	}
	m.mu.Unlock()
}

// EnsureUSDCEmoji guarantees LightFun's own padded 100x100 USDC custom emoji (10px safe margin,
// never clipped on Telegram clients) and activates it globally for emojiTag(emojiUSDC).
func (m *EmojiPackManager) EnsureUSDCEmoji(ctx context.Context) string {
	if m == nil {
		return ""
	}
	if id := m.GetEmojiID(emojiNamespacePerps, usdcEmojiEntityKey); id != "" {
		setActiveUSDCEmojiID(id)
		return id
	}
	img := m.getUsdcBadge(ctx)
	if img == nil {
		img = renderFallbackMonogramAvatar("$", false)
	}
	id := m.ensureUploadedEmoji(ctx, emojiNamespacePerps, usdcEmojiEntityKey, lighterAssetsTokenBase+"/usdc.png", img, false)
	if id != "" {
		setActiveUSDCEmojiID(id)
	}
	return id
}

// EnsureLightFunEmoji guarantees LightFun's official transparent flame logo in our Telegram emoji pack.
func (m *EmojiPackManager) EnsureLightFunEmoji(ctx context.Context) string {
	if m == nil {
		return ""
	}
	if id := m.GetEmojiID(emojiNamespacePerps, lightFunEmojiEntityKey); id != "" {
		setActiveLightFunEmojiID(id)
		return id
	}
	img := renderBrandLogo256(lightFunLogoSVG)
	if img == nil {
		return ""
	}
	id := m.ensureUploadedEmoji(ctx, emojiNamespacePerps, lightFunEmojiEntityKey, "embedded://lightfun.svg", img, false)
	if id != "" {
		setActiveLightFunEmojiID(id)
	}
	return id
}

// EnsureLighterEmoji guarantees Lighter's official transparent iconmark (light_iconmark.svg) in our Telegram emoji pack.
func (m *EmojiPackManager) EnsureLighterEmoji(ctx context.Context) string {
	if m == nil {
		return ""
	}
	if id := m.GetEmojiID(emojiNamespacePerps, lighterEmojiEntityKey); id != "" {
		setActiveLighterEmojiID(id)
		return id
	}
	img := renderBrandLogo256(lighterIconmarkSVG)
	if img == nil {
		return ""
	}
	id := m.ensureUploadedEmoji(ctx, emojiNamespacePerps, lighterEmojiEntityKey, "embedded://light_iconmark.svg", img, false)
	if id != "" {
		setActiveLighterEmojiID(id)
	}
	return id
}

// EnsureNavPrevEmoji registers the clean white left pagination chevron in our Telegram emoji pack.
func (m *EmojiPackManager) EnsureNavPrevEmoji(ctx context.Context) string {
	if m == nil {
		return ""
	}
	if id := m.GetEmojiID(emojiNamespacePerps, navPrevEmojiEntityKey); id != "" {
		setActivePrevEmojiID(id)
		return id
	}
	img := renderBrandLogo256(navPrevArrowSVG)
	if img == nil {
		return ""
	}
	id := m.ensureUploadedEmoji(ctx, emojiNamespacePerps, navPrevEmojiEntityKey, "embedded://nav_prev.svg", img, false)
	if id != "" {
		setActivePrevEmojiID(id)
	}
	return id
}

// EnsureNavNextEmoji registers the clean white right pagination chevron in our Telegram emoji pack.
func (m *EmojiPackManager) EnsureNavNextEmoji(ctx context.Context) string {
	if m == nil {
		return ""
	}
	if id := m.GetEmojiID(emojiNamespacePerps, navNextEmojiEntityKey); id != "" {
		setActiveNextEmojiID(id)
		return id
	}
	img := renderBrandLogo256(navNextArrowSVG)
	if img == nil {
		return ""
	}
	id := m.ensureUploadedEmoji(ctx, emojiNamespacePerps, navNextEmojiEntityKey, "embedded://nav_next.svg", img, false)
	if id != "" {
		setActiveNextEmojiID(id)
	}
	return id
}

func renderBrandLogo256(svgRaw string) image.Image {
	img := decodeRasterOrSVG([]byte(svgRaw))
	if img == nil {
		return nil
	}
	return normalizeAvatar256(img, true)
}

func (m *EmojiPackManager) GetEmojiID(ns, key string) string {
	if m == nil {
		return ""
	}
	m.mu.RLock()
	id := m.emojiIDs[emojiCacheKey(ns, key)]
	m.mu.RUnlock()
	return id
}

func (m *EmojiPackManager) PerpEmojiID(symbol string) string {
	return m.GetEmojiID(emojiNamespacePerps, perpEmojiKey(symbol))
}

func (m *EmojiPackManager) SpotEmojiID(baseSymbol, quoteSymbol string) string {
	return m.GetEmojiID(emojiNamespaceSpot, spotEmojiKey(baseSymbol, quoteSymbol))
}

func (m *EmojiPackManager) PerpEmojiHTML(symbol string) string {
	if id := m.PerpEmojiID(symbol); id != "" {
		return customEmojiHTML(id, "🪙")
	}
	return "🪙"
}

func (m *EmojiPackManager) SpotEmojiHTML(baseSymbol, quoteSymbol string) string {
	if id := m.SpotEmojiID(baseSymbol, quoteSymbol); id != "" {
		return customEmojiHTML(id, "🪙")
	}
	return "🪙"
}

// SyncExistingPacks queries Telegram getStickerSet for LightFun's packs so we stay
// aligned with the remote Telegram custom emoji packs across restarts.
func (m *EmojiPackManager) SyncExistingPacks(ctx context.Context) {
	if m == nil || m.tg == nil || m.tg.token == "" || m.db == nil {
		return
	}
	m.mu.RLock()
	uname := m.botUsername
	m.mu.RUnlock()
	if uname == "" {
		return
	}
	for _, ns := range []string{emojiNamespacePerps, emojiNamespaceSpot} {
		for seq := 1; seq <= 20; seq++ {
			packName := buildLightFunPackName(ns, seq, uname)
			set, exists, err := m.tg.getStickerSet(ctx, packName)
			if err != nil {
				break
			}
			if !exists {
				break
			}
			status := "open"
			if len(set.Stickers) >= emojiPackMaxStickers {
				status = "full"
			}
			title := set.Title
			if title == "" {
				title = buildLightFunPackTitle(ns, seq)
			}
			_, _ = m.db.Exec(`
				INSERT INTO tg_custom_emoji_packs (namespace, sequence, pack_name, title, sticker_count, status, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT(namespace, sequence) DO UPDATE SET
					pack_name=excluded.pack_name, title=excluded.title,
					sticker_count=excluded.sticker_count, status=excluded.status, updated_at=excluded.updated_at
			`, ns, seq, set.Name, title, len(set.Stickers), status, time.Now().UnixMilli())
			log.Printf("telegram emoji pack synced: %s (%d stickers, %s)", set.Name, len(set.Stickers), status)
		}
	}
}

// PrewarmMarkets gently syncs custom emoji avatars for all Lighter Spot and Perp
// markets in the background, skipping already-registered markets immediately.
func (m *EmojiPackManager) PrewarmMarkets(ctx context.Context, lighter *LighterClient) {
	if m == nil || lighter == nil {
		return
	}
	m.SyncExistingPacks(ctx)

	// Always ensure our own padded brand & USDC custom emojis first so UI headers & buttons never clip.
	brandEnsures := []struct {
		key string
		fn  func(context.Context) string
	}{
		{usdcEmojiEntityKey, m.EnsureUSDCEmoji},
		{lightFunEmojiEntityKey, m.EnsureLightFunEmoji},
		{lighterEmojiEntityKey, m.EnsureLighterEmoji},
		{navPrevEmojiEntityKey, m.EnsureNavPrevEmoji},
		{navNextEmojiEntityKey, m.EnsureNavNextEmoji},
	}
	for _, item := range brandEnsures {
		if ctx.Err() != nil {
			return
		}
		had := m.GetEmojiID(emojiNamespacePerps, item.key) != ""
		item.fn(ctx)
		if !had {
			if !sleepCtx(ctx, 700*time.Millisecond) {
				return
			}
		}
	}

	m.WarmNewMarkets(ctx, lighter.GetPerps(), lighter.GetSpots())
}

// WarmNewMarkets immediately caches web PNG avatars and registers Telegram custom emojis
// for newly discovered Lighter Spot and Perp listings without requiring a restart.
func (m *EmojiPackManager) WarmNewMarkets(ctx context.Context, perps []LighterPerpMarket, spots []LighterSpotMarket) {
	if m == nil || (len(perps) == 0 && len(spots) == 0) {
		return
	}
	for _, s := range spots {
		if ctx.Err() != nil {
			return
		}
		if strings.TrimSpace(s.BaseSymbol) == "" {
			continue
		}
		reqCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		_, _ = m.GetAvatarPNG(reqCtx, "spot", s.BaseSymbol)
		m.ensureThumbLoaded(reqCtx, "spot", s.BaseSymbol)
		had := m.SpotEmojiID(s.BaseSymbol, s.QuoteSymbol) != ""
		m.EnsureSpotEmoji(reqCtx, s.BaseSymbol, s.QuoteSymbol)
		cancel()
		if !had {
			if !sleepCtx(ctx, 700*time.Millisecond) {
				return
			}
		}
	}

	for _, p := range perps {
		if ctx.Err() != nil {
			return
		}
		if strings.TrimSpace(p.Symbol) == "" {
			continue
		}
		reqCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		_, _ = m.GetAvatarPNG(reqCtx, "perp", p.Symbol)
		m.ensureThumbLoaded(reqCtx, "perp", p.Symbol)
		had := m.PerpEmojiID(p.Symbol) != ""
		m.EnsurePerpEmoji(reqCtx, p.Symbol)
		cancel()
		if !had {
			if !sleepCtx(ctx, 700*time.Millisecond) {
				return
			}
		}
	}
	m.rebuildWebAvatarBundle(true)
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// EnsurePerpEmoji guarantees both the cached avatar image (for charts) and the Telegram custom emoji ID.
func (m *EmojiPackManager) EnsurePerpEmoji(ctx context.Context, symbol string) (image.Image, string) {
	if m == nil {
		return nil, ""
	}
	key := perpEmojiKey(symbol)
	img, srcURL := m.GetPerpAvatar(ctx, symbol)
	if id := m.GetEmojiID(emojiNamespacePerps, key); id != "" {
		return img, id
	}
	if img == nil {
		return nil, ""
	}
	id := m.ensureUploadedEmoji(ctx, emojiNamespacePerps, key, srcURL, img, false)
	return img, id
}

// EnsureSpotEmoji guarantees both the cached spot pair avatar image (for charts) and the Telegram custom emoji ID.
func (m *EmojiPackManager) EnsureSpotEmoji(ctx context.Context, baseSymbol, quoteSymbol string) (image.Image, string) {
	if m == nil {
		return nil, ""
	}
	key := spotEmojiKey(baseSymbol, quoteSymbol)
	img, srcURL := m.GetSpotAvatar(ctx, baseSymbol, quoteSymbol)
	if id := m.GetEmojiID(emojiNamespaceSpot, key); id != "" {
		return img, id
	}
	if img == nil {
		return nil, ""
	}
	id := m.ensureUploadedEmoji(ctx, emojiNamespaceSpot, key, srcURL, img, true)
	return img, id
}

func (m *EmojiPackManager) GetPerpAvatar(ctx context.Context, symbol string) (image.Image, string) {
	if m == nil {
		return nil, ""
	}
	key := perpEmojiKey(symbol)
	cacheK := emojiCacheKey(emojiNamespacePerps, key)
	m.mu.RLock()
	cached := m.avatars[cacheK]
	m.mu.RUnlock()
	if cached != nil {
		return cached, lighterPerpPrimaryURL(symbol)
	}
	if diskImg := m.loadAvatarFromDisk(emojiNamespacePerps, key); diskImg != nil {
		m.mu.Lock()
		m.avatars[cacheK] = diskImg
		m.mu.Unlock()
		return diskImg, lighterPerpPrimaryURL(symbol)
	}

	candidates := perpAvatarCandidates(symbol)
	var decoded image.Image
	var usedURL string
	for _, u := range candidates {
		if img := m.fetchAndDecodeImage(ctx, u); img != nil {
			decoded = normalizeAvatar256(img, false)
			usedURL = u
			break
		}
	}
	if decoded == nil {
		decoded = renderFallbackMonogramAvatar(symbol, false)
		usedURL = "generated://perp/" + strings.ToLower(strings.TrimSpace(symbol))
		return decoded, usedURL
	}
	m.mu.Lock()
	m.avatars[cacheK] = decoded
	m.mu.Unlock()
	m.saveAvatarToDisk(emojiNamespacePerps, key, decoded)
	return decoded, usedURL
}

func (m *EmojiPackManager) GetSpotAvatar(ctx context.Context, baseSymbol, quoteSymbol string) (image.Image, string) {
	if m == nil {
		return nil, ""
	}
	if strings.TrimSpace(quoteSymbol) == "" {
		quoteSymbol = "USDC"
	}
	key := spotEmojiKey(baseSymbol, quoteSymbol)
	cacheK := emojiCacheKey(emojiNamespaceSpot, key)
	m.mu.RLock()
	cached := m.avatars[cacheK]
	m.mu.RUnlock()
	if cached != nil {
		return cached, lighterSpotPrimaryURL(baseSymbol, quoteSymbol)
	}
	if diskImg := m.loadAvatarFromDisk(emojiNamespaceSpot, key); diskImg != nil {
		m.mu.Lock()
		m.avatars[cacheK] = diskImg
		m.mu.Unlock()
		return diskImg, lighterSpotPrimaryURL(baseSymbol, quoteSymbol)
	}

	// 1. Prefer Lighter's official combined spot-pair icon (e.g. litUsdc.png / litUsdc.svg)
	var decoded image.Image
	var usedURL string
	for _, u := range spotPairAvatarCandidates(baseSymbol, quoteSymbol) {
		if img := m.fetchAndDecodeImage(ctx, u); img != nil {
			decoded = normalizeAvatar256(img, true)
			usedURL = u
			break
		}
	}
	// 2. Otherwise fetch the base token icon and composite the official USDC pair badge
	isGenerated := false
	if decoded == nil {
		var baseImg image.Image
		for _, u := range spotBaseAvatarCandidates(baseSymbol) {
			if img := m.fetchAndDecodeImage(ctx, u); img != nil {
				baseImg = normalizeAvatar256(img, false)
				usedURL = u + "+usdc"
				break
			}
		}
		if baseImg == nil {
			baseImg = renderFallbackMonogramAvatar(baseSymbol, true)
			usedURL = "generated://spot/" + strings.ToLower(strings.TrimSpace(baseSymbol))
			isGenerated = true
		}
		if alreadyHasUsdcCornerBadge(baseImg) {
			decoded = normalizeAvatar256(baseImg, true)
		} else {
			decoded = m.compositeSpotPairBadge(ctx, baseImg)
		}
	}

	if isGenerated {
		return decoded, usedURL
	}
	m.mu.Lock()
	m.avatars[cacheK] = decoded
	m.mu.Unlock()
	m.saveAvatarToDisk(emojiNamespaceSpot, key, decoded)
	return decoded, usedURL
}

// PrewarmWebAvatars loads existing disk avatars into RAM, fetches any missing Spot/Perp
// market PNG avatars in parallel, and builds the single-request 56x56 web avatar bundle.
func (m *EmojiPackManager) PrewarmWebAvatars(ctx context.Context, lighter *LighterClient) {
	if m == nil || lighter == nil {
		return
	}
	type avatarJob struct {
		kind   string
		symbol string
	}
	spots := lighter.GetSpots()
	perps := lighter.GetPerps()
	jobs := make([]avatarJob, 0, len(spots)+len(perps))
	for _, s := range spots {
		if strings.TrimSpace(s.BaseSymbol) != "" {
			jobs = append(jobs, avatarJob{kind: "spot", symbol: s.BaseSymbol})
		}
	}
	for _, p := range perps {
		if strings.TrimSpace(p.Symbol) != "" {
			jobs = append(jobs, avatarJob{kind: "perp", symbol: p.Symbol})
		}
	}
	if len(jobs) == 0 {
		return
	}

	const workers = 12
	ch := make(chan avatarJob, len(jobs))
	for _, j := range jobs {
		ch <- j
	}
	close(ch)

	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			for j := range ch {
				if ctx.Err() != nil {
					return
				}
				reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
				_, _ = m.GetAvatarPNG(reqCtx, j.kind, j.symbol)
				m.ensureThumbLoaded(reqCtx, j.kind, j.symbol)
				cancel()
			}
		}()
	}
	wg.Wait()
	m.rebuildWebAvatarBundle(true)
}

func webAvatarThumbKey(kind, symbol string) string {
	k := "PERP"
	if strings.EqualFold(strings.TrimSpace(kind), "spot") {
		k = "SPOT"
	}
	base := strings.ToUpper(strings.TrimSpace(strings.SplitN(symbol, "/", 2)[0]))
	if base == "" {
		return ""
	}
	return k + ":" + base
}

func encodeAvatarThumbDataURI(src image.Image) string {
	if src == nil || src.Bounds().Empty() {
		return ""
	}
	const thumbSz = 56
	dst := image.NewRGBA(image.Rect(0, 0, thumbSz, thumbSz))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Over, nil)
	var buf bytes.Buffer
	buf.Grow(4096)
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	if err := enc.Encode(&buf, dst); err != nil {
		return ""
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

func (m *EmojiPackManager) ensureThumbLoaded(ctx context.Context, kind, symbol string) {
	if m == nil {
		return
	}
	tk := webAvatarThumbKey(kind, symbol)
	if tk == "" {
		return
	}
	m.mu.RLock()
	_, exists := m.avatarThumbs[tk]
	m.mu.RUnlock()
	if exists {
		return
	}
	img := m.GetCachedAvatarImage(ctx, kind, symbol)
	if img == nil {
		return
	}
	uri := encodeAvatarThumbDataURI(img)
	if uri == "" {
		return
	}
	m.mu.Lock()
	m.avatarThumbs[tk] = uri
	m.mu.Unlock()
}

func (m *EmojiPackManager) webAvatarBundleDiskPath() string {
	if m == nil || m.cacheDir == "" {
		return ""
	}
	return filepath.Join(m.cacheDir, "_web_bundle_56_v1.json")
}

func (m *EmojiPackManager) loadWebAvatarBundleFromDisk() {
	p := m.webAvatarBundleDiskPath()
	if p == "" {
		return
	}
	raw, err := os.ReadFile(p)
	if err != nil || len(raw) < 16 {
		return
	}
	var parsed struct {
		Items map[string]string `json:"items"`
	}
	if json.Unmarshal(raw, &parsed) != nil || len(parsed.Items) == 0 {
		return
	}
	sum := sha256.Sum256(raw)
	etag := `"av-` + hex.EncodeToString(sum[:8]) + `"`
	m.mu.Lock()
	for k, v := range parsed.Items {
		m.avatarThumbs[k] = v
	}
	m.avatarBundleJSON = raw
	m.avatarBundleETag = etag
	m.mu.Unlock()
}

func (m *EmojiPackManager) rebuildWebAvatarBundle(saveDisk bool) {
	if m == nil {
		return
	}
	m.mu.RLock()
	if len(m.avatarThumbs) == 0 {
		m.mu.RUnlock()
		return
	}
	itemsCopy := make(map[string]string, len(m.avatarThumbs))
	for k, v := range m.avatarThumbs {
		itemsCopy[k] = v
	}
	m.mu.RUnlock()

	raw, err := json.Marshal(map[string]any{
		"items": itemsCopy,
		"count": len(itemsCopy),
	})
	if err != nil || len(raw) == 0 {
		return
	}
	sum := sha256.Sum256(raw)
	etag := `"av-` + hex.EncodeToString(sum[:8]) + `"`

	m.mu.Lock()
	changed := etag != m.avatarBundleETag
	m.avatarBundleJSON = raw
	m.avatarBundleETag = etag
	m.mu.Unlock()

	if saveDisk && changed {
		if p := m.webAvatarBundleDiskPath(); p != "" {
			_ = os.WriteFile(p, raw, 0o644)
		}
	}
}

// GetWebAvatarBundle returns the pre-serialized JSON payload and strong ETag of all 56x56
// market avatar data URIs straight from RAM so browsers hydrate every icon in a single request.
func (m *EmojiPackManager) GetWebAvatarBundle() ([]byte, string) {
	if m == nil {
		return nil, ""
	}
	m.mu.RLock()
	raw := m.avatarBundleJSON
	etag := m.avatarBundleETag
	m.mu.RUnlock()
	return raw, etag
}

// GetCachedAvatarImage returns the already-decoded 256x256 image.Image from RAM (zero PNG decode
// overhead on hot paths like PNL card rendering), lazily populating RAM from cached bytes if needed.
func (m *EmojiPackManager) GetCachedAvatarImage(ctx context.Context, kind, symbol string) image.Image {
	if m == nil {
		return nil
	}
	sym := strings.TrimSpace(symbol)
	if sym == "" {
		return nil
	}
	isSpot := strings.EqualFold(strings.TrimSpace(kind), "spot")
	var ns, key string
	if isSpot {
		base, quote := sym, "USDC"
		if parts := strings.SplitN(sym, "/", 2); len(parts) == 2 {
			base, quote = parts[0], parts[1]
		}
		ns = emojiNamespaceSpot
		key = spotEmojiKey(base, quote)
	} else {
		ns = emojiNamespacePerps
		key = perpEmojiKey(sym)
	}
	cacheK := emojiCacheKey(ns, key)

	m.mu.RLock()
	if img := m.avatars[cacheK]; img != nil {
		m.mu.RUnlock()
		return img
	}
	pngRaw := m.avatarPNGs[cacheK]
	m.mu.RUnlock()

	if len(pngRaw) > 0 {
		if img, _, err := image.Decode(bytes.NewReader(pngRaw)); err == nil && img != nil {
			m.mu.Lock()
			m.avatars[cacheK] = img
			m.mu.Unlock()
			return img
		}
	}
	if isSpot {
		base, quote := sym, "USDC"
		if parts := strings.SplitN(sym, "/", 2); len(parts) == 2 {
			base, quote = parts[0], parts[1]
		}
		img, _ := m.GetSpotAvatar(ctx, base, quote)
		return img
	}
	img, _ := m.GetPerpAvatar(ctx, sym)
	return img
}

// GetAvatarPNG returns cached 256x256 PNG bytes for any perp or spot market (including
// the composited USDC pair badge for spot markets), ready for HTTP serving.
func (m *EmojiPackManager) GetAvatarPNG(ctx context.Context, kind, symbol string) ([]byte, error) {
	if m == nil {
		return nil, errors.New("avatar manager unavailable")
	}
	sym := strings.TrimSpace(symbol)
	if sym == "" {
		return nil, errors.New("symbol required")
	}
	isSpot := strings.EqualFold(strings.TrimSpace(kind), "spot")
	var ns, key string
	if isSpot {
		base, quote := sym, "USDC"
		if parts := strings.SplitN(sym, "/", 2); len(parts) == 2 {
			base, quote = parts[0], parts[1]
		}
		ns = emojiNamespaceSpot
		key = spotEmojiKey(base, quote)
	} else {
		ns = emojiNamespacePerps
		key = perpEmojiKey(sym)
	}
	cacheK := emojiCacheKey(ns, key)

	m.mu.RLock()
	if b, ok := m.avatarPNGs[cacheK]; ok && len(b) > 0 {
		m.mu.RUnlock()
		return b, nil
	}
	m.mu.RUnlock()

	// Fast path: serve raw cached PNG straight from disk without decode/re-encode
	if raw := m.loadAvatarBytesFromDisk(ns, key); len(raw) > 0 {
		m.mu.Lock()
		m.avatarPNGs[cacheK] = raw
		m.mu.Unlock()
		return raw, nil
	}

	// Singleflight deduplication for concurrent cold avatar fetches
	flightK := "png:" + cacheK
	m.flMu.Lock()
	if ch, busy := m.inFlight[flightK]; busy {
		m.flMu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		m.mu.RLock()
		b := m.avatarPNGs[cacheK]
		m.mu.RUnlock()
		if len(b) > 0 {
			return b, nil
		}
		return nil, errors.New("avatar not found")
	}
	ch := make(chan struct{})
	m.inFlight[flightK] = ch
	m.flMu.Unlock()
	defer func() {
		m.flMu.Lock()
		delete(m.inFlight, flightK)
		close(ch)
		m.flMu.Unlock()
	}()

	// Re-check RAM after acquiring flight lock
	m.mu.RLock()
	if b, ok := m.avatarPNGs[cacheK]; ok && len(b) > 0 {
		m.mu.RUnlock()
		return b, nil
	}
	m.mu.RUnlock()

	var img image.Image
	if isSpot {
		base, quote := sym, "USDC"
		if parts := strings.SplitN(sym, "/", 2); len(parts) == 2 {
			base, quote = parts[0], parts[1]
		}
		img, _ = m.GetSpotAvatar(ctx, base, quote)
	} else {
		img, _ = m.GetPerpAvatar(ctx, sym)
	}
	if img == nil {
		return nil, errors.New("avatar not found")
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	out := buf.Bytes()
	m.mu.Lock()
	m.avatarPNGs[cacheK] = out
	m.mu.Unlock()
	return out, nil
}

func lighterPerpPrimaryURL(symbol string) string {
	return lighterAssetsTokenBase + "/" + strings.ToLower(strings.TrimSpace(symbol)) + ".svg"
}

func lighterSpotPrimaryURL(base, quote string) string {
	return lighterAssetsTokenBase + "/" + strings.ToLower(strings.TrimSpace(base)) + titleTokenPart(quote) + ".svg"
}

func titleTokenPart(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return "Usdc"
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func perpAvatarCandidates(symbol string) []string {
	symLower := strings.ToLower(strings.TrimSpace(symbol))
	symUpper := strings.ToUpper(strings.TrimSpace(symbol))
	urls := []string{
		lighterAssetsTokenBase + "/" + symLower + ".png",
		lighterAssetsTokenBase + "/" + symLower + ".svg",
	}
	if strings.HasPrefix(symLower, "1000") && len(symLower) > 4 {
		stripped := symLower[4:]
		urls = append(urls,
			lighterAssetsTokenBase+"/"+stripped+".png",
			lighterAssetsTokenBase+"/"+stripped+".svg",
		)
	}
	urls = append(urls, "https://app.hyperliquid.xyz/coins/"+symUpper+".svg")
	return urls
}

func spotPairAvatarCandidates(baseSymbol, quoteSymbol string) []string {
	baseLower := strings.ToLower(strings.TrimSpace(baseSymbol))
	qTitle := titleTokenPart(quoteSymbol)
	return []string{
		lighterAssetsTokenBase + "/" + baseLower + qTitle + ".png",
		lighterAssetsTokenBase + "/" + baseLower + qTitle + ".svg",
	}
}

func spotBaseAvatarCandidates(baseSymbol string) []string {
	baseLower := strings.ToLower(strings.TrimSpace(baseSymbol))
	baseUpper := strings.ToUpper(strings.TrimSpace(baseSymbol))
	// Prefer official Lighter PNGs first (including stripped Robinhood prefix like rhSPY -> spy.png)
	// before SVG fallbacks to avoid broken SVG masks/clip-paths.
	urls := []string{
		lighterAssetsTokenBase + "/" + baseLower + ".png",
	}
	if strings.HasPrefix(baseLower, "rh") && len(baseLower) > 2 {
		stripped := baseLower[2:]
		urls = append(urls, lighterAssetsTokenBase+"/"+stripped+".png")
	}
	urls = append(urls, lighterAssetsTokenBase+"/"+baseLower+".svg")
	if strings.HasPrefix(baseLower, "rh") && len(baseLower) > 2 {
		stripped := baseLower[2:]
		urls = append(urls, lighterAssetsTokenBase+"/"+stripped+".svg")
	}
	urls = append(urls, "https://app.hyperliquid.xyz/coins/"+baseUpper+".svg")
	return urls
}

func (m *EmojiPackManager) fetchAndDecodeImage(ctx context.Context, rawURL string) image.Image {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", "LightFunBot/1.0")
	resp, err := m.http.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil || len(raw) < 16 {
		return nil
	}
	return decodeRasterOrSVG(raw)
}

func decodeRasterOrSVG(raw []byte) image.Image {
	if img, _, err := image.Decode(bytes.NewReader(raw)); err == nil && img != nil && !img.Bounds().Empty() {
		return img
	}
	trimmed := bytes.TrimSpace(raw)
	if !bytes.Contains(trimmed[:minInt(len(trimmed), 256)], []byte("<svg")) {
		return nil
	}
	// Strip Figma luminance <mask> blocks so oksvg does not paint opaque white cover rectangles.
	cleaned := svgMaskBlockRe.ReplaceAll(raw, nil)
	cleaned = svgMaskAttrRe.ReplaceAll(cleaned, nil)
	icon, err := oksvg.ReadIconStream(bytes.NewReader(cleaned))
	if err != nil || icon == nil || icon.ViewBox.W <= 0 || icon.ViewBox.H <= 0 {
		return nil
	}
	dst := image.NewRGBA(image.Rect(0, 0, avatarCanvasSize, avatarCanvasSize))
	// Preserve SVG aspect ratio centered cleanly inside the square canvas so icons never stretch or clip.
	vw, vh := icon.ViewBox.W, icon.ViewBox.H
	scale := math.Min(float64(avatarCanvasSize)/vw, float64(avatarCanvasSize)/vh)
	tw, th := vw*scale, vh*scale
	ox := (float64(avatarCanvasSize) - tw) / 2
	oy := (float64(avatarCanvasSize) - th) / 2
	icon.SetTarget(ox, oy, tw, th)
	scanner := rasterx.NewScannerGV(avatarCanvasSize, avatarCanvasSize, dst, dst.Bounds())
	raster := rasterx.NewDasher(avatarCanvasSize, avatarCanvasSize, scanner)
	icon.Draw(raster, 1.0)
	return dst
}

// normalizeAvatar256 scales any decoded image cleanly to 256x256 RGBA and applies an
// anti-aliased circular mask if the source corners are opaque (e.g. unclipped SVGs).
func normalizeAvatar256(src image.Image, preservePairShape bool) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, avatarCanvasSize, avatarCanvasSize))
	sb := src.Bounds()
	// Fit preserving aspect ratio centered inside 256x256
	sw, sh := float64(sb.Dx()), float64(sb.Dy())
	if sw <= 0 || sh <= 0 {
		return dst
	}
	scale := math.Min(float64(avatarCanvasSize)/sw, float64(avatarCanvasSize)/sh)
	tw := maxInt(1, int(math.Round(sw*scale)))
	th := maxInt(1, int(math.Round(sh*scale)))
	ox := (avatarCanvasSize - tw) / 2
	oy := (avatarCanvasSize - th) / 2
	xdraw.CatmullRom.Scale(dst, image.Rect(ox, oy, ox+tw, oy+th), src, sb, draw.Over, nil)

	if !preservePairShape && hasOpaqueCorners(dst) {
		applyCircleMask(dst, float64(avatarCanvasSize)/2, float64(avatarCanvasSize)/2, float64(avatarCanvasSize)/2-1)
	}
	return dst
}

func hasOpaqueCorners(img *image.RGBA) bool {
	b := img.Bounds()
	pts := []image.Point{
		{b.Min.X + 2, b.Min.Y + 2},
		{b.Max.X - 3, b.Min.Y + 2},
		{b.Min.X + 2, b.Max.Y - 3},
		{b.Max.X - 3, b.Max.Y - 3},
	}
	opaque := 0
	for _, p := range pts {
		if img.RGBAAt(p.X, p.Y).A > 200 {
			opaque++
		}
	}
	return opaque >= 3
}

func applyCircleMask(img *image.RGBA, cx, cy, r float64) {
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		dy := float64(y) + 0.5 - cy
		for x := b.Min.X; x < b.Max.X; x++ {
			dx := float64(x) + 0.5 - cx
			dist := math.Hypot(dx, dy)
			if dist <= r-0.75 {
				continue
			}
			if dist >= r+0.75 {
				img.SetRGBA(x, y, color.RGBA{})
				continue
			}
			cov := (r + 0.75 - dist) / 1.5
			c := img.RGBAAt(x, y)
			img.SetRGBA(x, y, color.RGBA{
				R: uint8(math.Round(float64(c.R) * cov)),
				G: uint8(math.Round(float64(c.G) * cov)),
				B: uint8(math.Round(float64(c.B) * cov)),
				A: uint8(math.Round(float64(c.A) * cov)),
			})
		}
	}
}

func (m *EmojiPackManager) getUsdcBadge(ctx context.Context) image.Image {
	m.mu.RLock()
	badge := m.usdcBadge
	m.mu.RUnlock()
	if badge != nil {
		return badge
	}
	img := m.fetchAndDecodeImage(ctx, lighterAssetsTokenBase+"/usdc.png")
	if img == nil {
		img = m.fetchAndDecodeImage(ctx, lighterAssetsTokenBase+"/usdc.svg")
	}
	if img != nil {
		norm := normalizeAvatar256(img, false)
		m.mu.Lock()
		m.usdcBadge = norm
		m.mu.Unlock()
		return norm
	}
	return nil
}

func alreadyHasUsdcCornerBadge(img image.Image) bool {
	if img == nil {
		return false
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < 32 || h < 32 {
		return false
	}
	blueHits := 0
	for dy := int(float64(h) * 0.72); dy < int(float64(h)*0.94); dy += maxInt(1, h/32) {
		for dx := int(float64(w) * 0.72); dx < int(float64(w)*0.94); dx += maxInt(1, w/32) {
			r, g, bl, a := img.At(b.Min.X+dx, b.Min.Y+dy).RGBA()
			r8, g8, b8, a8 := r>>8, g>>8, bl>>8, a>>8
			if a8 > 180 && b8 > 150 && b8 > r8+70 && b8 > g8+25 {
				blueHits++
			}
		}
	}
	return blueHits >= 4
}

// compositeSpotPairBadge places a mini USDC circle badge behind the bottom-right corner
// of a base token icon (matching Lighter's official litUsdc.png / ethUsdc.png pair look
// cleanly on both dark and light Telegram themes).
func (m *EmojiPackManager) compositeSpotPairBadge(ctx context.Context, base image.Image) *image.RGBA {
	out := image.NewRGBA(image.Rect(0, 0, avatarCanvasSize, avatarCanvasSize))
	const badgeSize = 104
	const bx = avatarCanvasSize - badgeSize - 4
	const by = avatarCanvasSize - badgeSize - 4
	bcx := float64(bx) + float64(badgeSize)/2
	bcy := float64(by) + float64(badgeSize)/2

	if badge := m.getUsdcBadge(ctx); badge != nil {
		xdraw.CatmullRom.Scale(out, image.Rect(bx, by, bx+badgeSize, by+badgeSize), badge, badge.Bounds(), draw.Over, nil)
	} else {
		for y := by; y < by+badgeSize; y++ {
			for x := bx; x < bx+badgeSize; x++ {
				if math.Hypot(float64(x)+0.5-bcx, float64(y)+0.5-bcy) <= float64(badgeSize)/2 {
					out.SetRGBA(x, y, color.RGBA{39, 117, 202, 255})
				}
			}
		}
		drawTextCenterInBox(out, bx, by, bx+badgeSize, by+badgeSize, "$", 56, weightBold, colWhite)
	}

	const baseSize = 204
	xdraw.CatmullRom.Scale(out, image.Rect(8, 8, 8+baseSize, 8+baseSize), base, base.Bounds(), draw.Over, nil)
	return out
}

func renderFallbackMonogramAvatar(symbol string, isSpot bool) *image.RGBA {
	out := image.NewRGBA(image.Rect(0, 0, avatarCanvasSize, avatarCanvasSize))
	clean := strings.ToUpper(strings.TrimSpace(symbol))
	if clean == "" {
		clean = "?"
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(clean))
	palette := []color.RGBA{
		{36, 98, 235, 255},
		{16, 163, 127, 255},
		{139, 92, 246, 255},
		{234, 88, 12, 255},
		{219, 39, 119, 255},
		{14, 165, 233, 255},
	}
	bg := palette[int(h.Sum32())%len(palette)]
	cx, cy, r := float64(avatarCanvasSize)/2, float64(avatarCanvasSize)/2, float64(avatarCanvasSize)/2-2
	for y := 0; y < avatarCanvasSize; y++ {
		for x := 0; x < avatarCanvasSize; x++ {
			dist := math.Hypot(float64(x)+0.5-cx, float64(y)+0.5-cy)
			if dist <= r {
				out.SetRGBA(x, y, bg)
			}
		}
	}
	label := clean
	if len(label) > 3 {
		label = label[:3]
	}
	fontSize := 92
	if len(label) == 3 {
		fontSize = 70
	}
	if isSpot {
		fontSize -= 6
	}
	drawTextCenterInBox(out, 0, 0, avatarCanvasSize, avatarCanvasSize, label, fontSize, weightBold, colWhite)
	return out
}

// buildCustomEmoji100PNG renders a Telegram-compliant 100x100 static custom emoji PNG
// with a guaranteed 10px transparent safe margin on every side so Telegram clients never clip edges.
func buildCustomEmoji100PNG(src image.Image) ([]byte, error) {
	canvas := image.NewNRGBA(image.Rect(0, 0, emojiCanvasSize, emojiCanvasSize))
	sb := src.Bounds()
	sw, sh := float64(sb.Dx()), float64(sb.Dy())
	if sw > 0 && sh > 0 {
		inner := float64(emojiCanvasSize - 2*emojiCanvasInset)
		scale := math.Min(inner/sw, inner/sh)
		tw := maxInt(1, int(math.Round(sw*scale)))
		th := maxInt(1, int(math.Round(sh*scale)))
		ox := (emojiCanvasSize - tw) / 2
		oy := (emojiCanvasSize - th) / 2
		dstRect := image.Rect(ox, oy, ox+tw, oy+th)
		xdraw.CatmullRom.Scale(canvas, dstRect, src, sb, draw.Over, nil)
	}

	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	if err := enc.Encode(&buf, canvas); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (m *EmojiPackManager) ensureUploadedEmoji(ctx context.Context, ns, key, srcURL string, img image.Image, _ bool) string {
	if m == nil || m.tg == nil || m.tg.token == "" || m.db == nil || img == nil {
		return ""
	}
	ownerID := m.ResolveOwnerID()
	m.mu.RLock()
	uname := m.botUsername
	m.mu.RUnlock()
	if ownerID <= 0 || uname == "" {
		return ""
	}

	cacheK := emojiCacheKey(ns, key)
	// Per-key singleflight deduplication
	m.flMu.Lock()
	if ch, busy := m.inFlight[cacheK]; busy {
		m.flMu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
		}
		return m.GetEmojiID(ns, key)
	}
	ch := make(chan struct{})
	m.inFlight[cacheK] = ch
	m.flMu.Unlock()
	defer func() {
		m.flMu.Lock()
		delete(m.inFlight, cacheK)
		close(ch)
		m.flMu.Unlock()
	}()

	if id := m.GetEmojiID(ns, key); id != "" {
		return id
	}

	pngBytes, err := buildCustomEmoji100PNG(img)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(pngBytes)
	shaHex := hex.EncodeToString(sum[:])

	// Serialize Telegram pack mutations so before/after sticker list diff is always deterministic.
	m.uploadMu.Lock()
	defer m.uploadMu.Unlock()

	if id := m.GetEmojiID(ns, key); id != "" {
		return id
	}

	// Reuse existing emoji ID in DB if identical rendered artwork already exists in this namespace.
	var existingID, existingPack, existingFileID, existingUnique string
	if err := m.db.QueryRow(`
		SELECT custom_emoji_id, pack_name, file_id, file_unique_id
		FROM tg_custom_emojis
		WHERE namespace=? AND source_sha256=? AND custom_emoji_id != ''
		LIMIT 1
	`, ns, shaHex).Scan(&existingID, &existingPack, &existingFileID, &existingUnique); err == nil && existingID != "" {
		m.saveEmojiBinding(ns, key, srcURL, shaHex, existingPack, existingFileID, existingUnique, existingID)
		return existingID
	}

	fileID, err := m.tg.uploadStickerFile(ctx, ownerID, pngBytes)
	if err != nil {
		if wait := parseTelegramRetryAfter(err); wait > 0 {
			sleepCtx(ctx, wait+time.Second)
		}
		log.Printf("telegram emoji uploadStickerFile (%s/%s) err: %v", ns, key, err)
		return ""
	}

	for attempt := 0; attempt < 4; attempt++ {
		pack, err := m.openOrCreatePackRecord(ns, uname)
		if err != nil {
			log.Printf("telegram emoji openPack (%s) err: %v", ns, err)
			return ""
		}
		beforeSet, exists, err := m.tg.getStickerSet(ctx, pack.PackName)
		if err != nil {
			log.Printf("telegram emoji getStickerSet (%s) err: %v", pack.PackName, err)
			return ""
		}
		if exists {
			if len(beforeSet.Stickers) >= emojiPackMaxStickers {
				m.markPackFull(ns, pack.Sequence)
				continue
			}
			if err := m.tg.addStickerToSet(ctx, ownerID, pack.PackName, fileID, "🪙"); err != nil {
				if isStickerPackFullErr(err) {
					m.markPackFull(ns, pack.Sequence)
					continue
				}
				if wait := parseTelegramRetryAfter(err); wait > 0 {
					sleepCtx(ctx, wait+time.Second)
				}
				log.Printf("telegram emoji addStickerToSet (%s/%s) err: %v", pack.PackName, key, err)
				return ""
			}
		} else {
			if err := m.tg.createNewStickerSet(ctx, ownerID, pack.PackName, pack.Title, fileID, "🪙"); err != nil {
				if wait := parseTelegramRetryAfter(err); wait > 0 {
					sleepCtx(ctx, wait+time.Second)
				}
				log.Printf("telegram emoji createNewStickerSet (%s/%s) err: %v", pack.PackName, key, err)
				return ""
			}
		}

		afterSet, ok, err := m.tg.getStickerSet(ctx, pack.PackName)
		if err != nil || !ok {
			log.Printf("telegram emoji getStickerSet after add (%s) err: %v", pack.PackName, err)
			return ""
		}
		added, found := findAddedSticker(beforeSet.Stickers, afterSet.Stickers)
		if !found || strings.TrimSpace(added.CustomEmojiID) == "" {
			log.Printf("telegram emoji delta missing for %s/%s in pack %s", ns, key, pack.PackName)
			return ""
		}

		m.updatePackCount(ns, pack.Sequence, len(afterSet.Stickers))
		m.saveEmojiBinding(ns, key, srcURL, shaHex, pack.PackName, added.FileID, added.FileUniqueID, added.CustomEmojiID)
		log.Printf("telegram custom emoji registered: %s -> %s (pack %s, #%d)", key, added.CustomEmojiID, pack.PackName, len(afterSet.Stickers))
		return added.CustomEmojiID
	}
	return ""
}

func findAddedSticker(before, after []tgSticker) (tgSticker, bool) {
	seen := make(map[string]struct{}, len(before))
	for _, s := range before {
		if s.CustomEmojiID != "" {
			seen[s.CustomEmojiID] = struct{}{}
		} else if s.FileUniqueID != "" {
			seen[s.FileUniqueID] = struct{}{}
		}
	}
	for i := len(after) - 1; i >= 0; i-- {
		s := after[i]
		k := s.CustomEmojiID
		if k == "" {
			k = s.FileUniqueID
		}
		if _, ok := seen[k]; !ok && s.CustomEmojiID != "" {
			return s, true
		}
	}
	if len(before) == 0 && len(after) > 0 && after[len(after)-1].CustomEmojiID != "" {
		return after[len(after)-1], true
	}
	return tgSticker{}, false
}

func (m *EmojiPackManager) openOrCreatePackRecord(ns, botUsername string) (emojiPackRecord, error) {
	var rec emojiPackRecord
	err := m.db.QueryRow(`
		SELECT namespace, sequence, pack_name, title, sticker_count, status
		FROM tg_custom_emoji_packs
		WHERE namespace=? AND status != 'full' AND sticker_count < ?
		ORDER BY sequence ASC LIMIT 1
	`, ns, emojiPackMaxStickers).Scan(&rec.Namespace, &rec.Sequence, &rec.PackName, &rec.Title, &rec.StickerCount, &rec.Status)
	if err == nil {
		return rec, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return emojiPackRecord{}, err
	}

	var maxSeq int
	_ = m.db.QueryRow(`SELECT COALESCE(MAX(sequence), 0) FROM tg_custom_emoji_packs WHERE namespace=?`, ns).Scan(&maxSeq)
	seq := maxSeq + 1
	rec = emojiPackRecord{
		Namespace: ns,
		Sequence:  seq,
		PackName:  buildLightFunPackName(ns, seq, botUsername),
		Title:     buildLightFunPackTitle(ns, seq),
		Status:    "open",
	}
	_, err = m.db.Exec(`
		INSERT INTO tg_custom_emoji_packs (namespace, sequence, pack_name, title, sticker_count, status, updated_at)
		VALUES (?, ?, ?, ?, 0, 'open', ?)
	`, rec.Namespace, rec.Sequence, rec.PackName, rec.Title, time.Now().UnixMilli())
	return rec, err
}

func (m *EmojiPackManager) markPackFull(ns string, seq int) {
	_, _ = m.db.Exec(`UPDATE tg_custom_emoji_packs SET sticker_count=?, status='full', updated_at=? WHERE namespace=? AND sequence=?`,
		emojiPackMaxStickers, time.Now().UnixMilli(), ns, seq)
}

func (m *EmojiPackManager) updatePackCount(ns string, seq, count int) {
	status := "open"
	if count >= emojiPackMaxStickers {
		status = "full"
	}
	_, _ = m.db.Exec(`UPDATE tg_custom_emoji_packs SET sticker_count=?, status=?, updated_at=? WHERE namespace=? AND sequence=?`,
		count, status, time.Now().UnixMilli(), ns, seq)
}

func (m *EmojiPackManager) saveEmojiBinding(ns, key, srcURL, shaHex, packName, fileID, fileUniqueID, customEmojiID string) {
	_, _ = m.db.Exec(`
		INSERT INTO tg_custom_emojis (namespace, entity_key, source_url, source_sha256, pack_name, file_id, file_unique_id, custom_emoji_id, fallback_emoji, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, '🪙', ?)
		ON CONFLICT(namespace, entity_key) DO UPDATE SET
			source_url=excluded.source_url, source_sha256=excluded.source_sha256, pack_name=excluded.pack_name,
			file_id=excluded.file_id, file_unique_id=excluded.file_unique_id, custom_emoji_id=excluded.custom_emoji_id,
			updated_at=excluded.updated_at
	`, ns, key, srcURL, shaHex, packName, fileID, fileUniqueID, customEmojiID, time.Now().UnixMilli())

	m.mu.Lock()
	m.emojiIDs[emojiCacheKey(ns, key)] = customEmojiID
	m.mu.Unlock()
}

func buildLightFunPackName(ns string, seq int, botUsername string) string {
	prefix := "lightfun_perps_v1"
	if ns == emojiNamespaceSpot {
		prefix = "lightfun_spot_v1"
	}
	u := nonSlugRe.ReplaceAllString(strings.ToLower(strings.TrimPrefix(strings.TrimSpace(botUsername), "@")), "_")
	u = strings.Trim(u, "_")
	return fmt.Sprintf("%s_%04d_by_%s", prefix, seq, u)
}

func buildLightFunPackTitle(ns string, seq int) string {
	if ns == emojiNamespaceSpot {
		return fmt.Sprintf("LightFun Spot %d", seq)
	}
	return fmt.Sprintf("LightFun Perps %d", seq)
}

func (m *EmojiPackManager) avatarDiskPath(ns, key string) string {
	if m.cacheDir == "" {
		return ""
	}
	safe := nonSlugRe.ReplaceAllString(strings.ToLower(ns+"_"+key), "_")
	return filepath.Join(m.cacheDir, safe+".png")
}

func (m *EmojiPackManager) loadAvatarBytesFromDisk(ns, key string) []byte {
	p := m.avatarDiskPath(ns, key)
	if p == "" {
		return nil
	}
	raw, err := os.ReadFile(p)
	if err != nil || len(raw) < 8 || !bytes.Equal(raw[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		return nil
	}
	return raw
}

func (m *EmojiPackManager) loadAvatarFromDisk(ns, key string) image.Image {
	p := m.avatarDiskPath(ns, key)
	if p == "" {
		return nil
	}
	f, err := os.Open(p)
	if err != nil {
		return nil
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		return nil
	}
	return img
}

func (m *EmojiPackManager) saveAvatarToDisk(ns, key string, img image.Image) {
	p := m.avatarDiskPath(ns, key)
	if p == "" || img == nil {
		return
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return
	}
	_ = os.WriteFile(p, buf.Bytes(), 0o644)
}
