package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

type tgClient struct {
	token   string
	baseURL string
	http    *http.Client
	poll    *http.Client
	db      *sql.DB

	photoMu    sync.RWMutex
	photoCache map[[32]byte]string // sha256(png) -> Telegram file_id
}

func newTgClient(token string) *tgClient {
	transport := &http.Transport{
		MaxIdleConns:        128,
		MaxIdleConnsPerHost: 64,
		IdleConnTimeout:     90 * time.Second,
		ForceAttemptHTTP2:   true,
	}
	return &tgClient{
		token:      token,
		baseURL:    "https://api.telegram.org/bot" + token,
		http:       &http.Client{Timeout: 15 * time.Second, Transport: transport},
		poll:       &http.Client{Timeout: 45 * time.Second, Transport: transport},
		photoCache: make(map[[32]byte]string),
	}
}

// AttachDB loads persisted Telegram photo file_ids (e.g. /start home banner) into RAM so even
// the very first command after a server restart sends pure JSON with zero multipart upload delay.
func (c *tgClient) AttachDB(db *sql.DB) {
	if c == nil || db == nil {
		return
	}
	c.db = db
	rows, err := db.Query(`SELECT sha256, file_id FROM tg_photo_cache ORDER BY updated_at DESC LIMIT 256`)
	if err != nil {
		return
	}
	defer rows.Close()
	c.photoMu.Lock()
	for rows.Next() {
		var hexHash, fid string
		if rows.Scan(&hexHash, &fid) == nil && len(hexHash) == 64 && fid != "" {
			if raw, dErr := hex.DecodeString(hexHash); dErr == nil && len(raw) == 32 {
				var key [32]byte
				copy(key[:], raw)
				c.photoCache[key] = fid
			}
		}
	}
	c.photoMu.Unlock()
}

type tgUpdate struct {
	UpdateID      int64            `json:"update_id"`
	Message       *tgMessage       `json:"message,omitempty"`
	CallbackQuery *tgCallbackQuery `json:"callback_query,omitempty"`
}

type tgPhotoSize struct {
	FileID   string `json:"file_id"`
	Width    int    `json:"width,omitempty"`
	Height   int    `json:"height,omitempty"`
	FileSize int    `json:"file_size,omitempty"`
}

type tgMessage struct {
	MessageID   int64          `json:"message_id"`
	From        *tgUser        `json:"from,omitempty"`
	Chat        tgChat         `json:"chat"`
	Text        string         `json:"text,omitempty"`
	Caption     string         `json:"caption,omitempty"`
	Photo       []tgPhotoSize  `json:"photo,omitempty"`
	RichMessage map[string]any `json:"rich_message,omitempty"`
}

type tgChat struct {
	ID   int64  `json:"id"`
	Type string `json:"type"`
}

type tgUser struct {
	ID        int64  `json:"id"`
	Username  string `json:"username,omitempty"`
	FirstName string `json:"first_name,omitempty"`
	LastName  string `json:"last_name,omitempty"`
	IsBot     bool   `json:"is_bot,omitempty"`
}

type tgCallbackQuery struct {
	ID      string     `json:"id"`
	From    tgUser     `json:"from"`
	Message *tgMessage `json:"message,omitempty"`
	Data    string     `json:"data,omitempty"`
}

type tgBotCommand struct {
	Command     string `json:"command"`
	Description string `json:"description"`
}

type tgAPIResponse struct {
	OK          bool            `json:"ok"`
	Result      json.RawMessage `json:"result"`
	Description string          `json:"description"`
	ErrorCode   int             `json:"error_code"`
}

func (c *tgClient) callJSON(ctx context.Context, method string, payload any, out any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	client := c.http
	if method == "getUpdates" {
		client = c.poll
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/"+method, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	var apiResp tgAPIResponse
	if err := json.NewDecoder(resp.Body).Decode(&apiResp); err != nil {
		return err
	}
	if !apiResp.OK {
		return fmt.Errorf("telegram %s (%d): %s", method, apiResp.ErrorCode, apiResp.Description)
	}
	if out != nil && len(apiResp.Result) > 0 {
		return json.Unmarshal(apiResp.Result, out)
	}
	return nil
}

func (c *tgClient) callMultipart(ctx context.Context, method string, body *bytes.Buffer, contentType string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/"+method, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", contentType)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	var apiResp tgAPIResponse
	if err := json.NewDecoder(resp.Body).Decode(&apiResp); err != nil {
		return err
	}
	if !apiResp.OK {
		return fmt.Errorf("telegram %s (%d): %s", method, apiResp.ErrorCode, apiResp.Description)
	}
	if out != nil && len(apiResp.Result) > 0 {
		return json.Unmarshal(apiResp.Result, out)
	}
	return nil
}

func (c *tgClient) getMe(ctx context.Context) (string, error) {
	var me struct {
		Username string `json:"username"`
	}
	err := c.callJSON(ctx, "getMe", map[string]any{}, &me)
	return me.Username, err
}

func (c *tgClient) deleteWebhook(ctx context.Context) error {
	return c.callJSON(ctx, "deleteWebhook", map[string]any{"drop_pending_updates": false}, nil)
}

func (c *tgClient) setScopedCommands(ctx context.Context, scopeType string, cmds []tgBotCommand) error {
	p := map[string]any{"commands": cmds}
	if scopeType != "" {
		p["scope"] = map[string]string{"type": scopeType}
	}
	return c.callJSON(ctx, "setMyCommands", p, nil)
}

func (c *tgClient) getUpdates(ctx context.Context, offset int64, timeoutSec int) ([]tgUpdate, error) {
	var updates []tgUpdate
	err := c.callJSON(ctx, "getUpdates", map[string]any{
		"offset":          offset,
		"timeout":         timeoutSec,
		"allowed_updates": []string{"message", "callback_query"},
	}, &updates)
	return updates, err
}

func (c *tgClient) rememberPhotoFileID(digest [32]byte, msg *tgMessage) {
	if msg == nil || msg.RichMessage == nil {
		return
	}
	blocks, _ := msg.RichMessage["blocks"].([]any)
	for _, raw := range blocks {
		blk, _ := raw.(map[string]any)
		if blk["type"] != "photo" {
			continue
		}
		photos, _ := blk["photo"].([]any)
		for i := len(photos) - 1; i >= 0; i-- {
			ph, _ := photos[i].(map[string]any)
			if fid, ok := ph["file_id"].(string); ok && fid != "" {
				c.photoMu.Lock()
				if len(c.photoCache) >= 256 {
					c.photoCache = make(map[[32]byte]string)
				}
				c.photoCache[digest] = fid
				c.photoMu.Unlock()
				if c.db != nil {
					hexKey := hex.EncodeToString(digest[:])
					go func(k, v string) {
						_, _ = c.db.Exec(`INSERT INTO tg_photo_cache (sha256, file_id, updated_at) VALUES (?, ?, ?)
							ON CONFLICT(sha256) DO UPDATE SET file_id=excluded.file_id, updated_at=excluded.updated_at`,
							k, v, time.Now().UnixMilli())
					}(hexKey, fid)
				}
				return
			}
		}
	}
}

func (c *tgClient) cachedPhotoFileID(digest [32]byte) string {
	c.photoMu.RLock()
	fid := c.photoCache[digest]
	c.photoMu.RUnlock()
	return fid
}

// sendRich sends a Telegram Rich Message (supporting inline copy buttons, clickable links,
// colored action buttons, and optional embedded photo with top button row) with transparent fallback.
func (c *tgClient) sendRich(ctx context.Context, chatID int64, text string, topRows, rows [][]tgButton, photo []byte, filename string) (int64, error) {
	if len(photo) > 0 {
		digest := sha256.Sum256(photo)
		if fid := c.cachedPhotoFileID(digest); fid != "" {
			rm := buildRichMessage(text, topRows, rows, fid)
			var msg tgMessage
			if err := c.callJSON(ctx, "sendRichMessage", map[string]any{"chat_id": chatID, "rich_message": rm}, &msg); err == nil {
				return msg.MessageID, nil
			}
		}
		rm := buildRichMessage(text, topRows, rows, "attach://photo")
		rawRM, _ := json.Marshal(rm)
		var body bytes.Buffer
		w := multipart.NewWriter(&body)
		_ = w.WriteField("chat_id", strconv.FormatInt(chatID, 10))
		_ = w.WriteField("rich_message", string(rawRM))
		part, err := w.CreateFormFile("photo", filename)
		if err == nil {
			_, _ = part.Write(photo)
			_ = w.Close()
			var msg tgMessage
			if err := c.callMultipart(ctx, "sendRichMessage", &body, w.FormDataContentType(), &msg); err == nil {
				c.rememberPhotoFileID(digest, &msg)
				return msg.MessageID, nil
			}
		}
		// Fallback to standard sendPhoto
		allRows := append(append([][]tgButton(nil), topRows...), rows...)
		return 0, c.sendPhoto(ctx, chatID, filename, photo, stripRichTags(text), allRows)
	}

	rm := buildRichMessage(text, nil, rows, "")
	var msg tgMessage
	richErr := c.callJSON(ctx, "sendRichMessage", map[string]any{"chat_id": chatID, "rich_message": rm}, &msg)
	if richErr == nil {
		return msg.MessageID, nil
	}
	id, err := c.sendMessage(ctx, chatID, stripRichTags(text), rows)
	if err != nil {
		log.Printf("telegram sendRich failed (chat=%d): rich=%v fallback=%v", chatID, richErr, err)
	}
	return id, err
}

// editRich edits an existing message in place as a Telegram Rich Message (including optional embedded chart photo).
func (c *tgClient) editRich(ctx context.Context, chatID, msgID int64, text string, topRows, rows [][]tgButton, photo []byte, filename string) error {
	if msgID <= 0 {
		_, err := c.sendRich(ctx, chatID, text, topRows, rows, photo, filename)
		return err
	}
	if len(photo) > 0 {
		digest := sha256.Sum256(photo)
		if fid := c.cachedPhotoFileID(digest); fid != "" {
			rm := buildRichMessage(text, topRows, rows, fid)
			err := c.callJSON(ctx, "editMessageText", map[string]any{
				"chat_id":      chatID,
				"message_id":   msgID,
				"rich_message": rm,
			}, nil)
			if err == nil || strings.Contains(err.Error(), "message is not modified") {
				return nil
			}
		}
		rm := buildRichMessage(text, topRows, rows, "attach://photo")
		rawRM, _ := json.Marshal(rm)
		var body bytes.Buffer
		w := multipart.NewWriter(&body)
		_ = w.WriteField("chat_id", strconv.FormatInt(chatID, 10))
		_ = w.WriteField("message_id", strconv.FormatInt(msgID, 10))
		_ = w.WriteField("rich_message", string(rawRM))
		if part, err := w.CreateFormFile("photo", filename); err == nil {
			_, _ = part.Write(photo)
			_ = w.Close()
			var msg tgMessage
			err := c.callMultipart(ctx, "editMessageText", &body, w.FormDataContentType(), &msg)
			if err == nil {
				c.rememberPhotoFileID(digest, &msg)
				return nil
			}
			if strings.Contains(err.Error(), "message is not modified") {
				return nil
			}
		}
		// Fallback: send fresh message if existing message cannot convert to photo rich message
		_, err := c.sendRich(ctx, chatID, text, topRows, rows, photo, filename)
		return err
	}

	rm := buildRichMessage(text, nil, rows, "")
	richErr := c.callJSON(ctx, "editMessageText", map[string]any{
		"chat_id":      chatID,
		"message_id":   msgID,
		"rich_message": rm,
	}, nil)
	if richErr == nil || strings.Contains(richErr.Error(), "message is not modified") {
		return nil
	}
	err := c.editMessage(ctx, chatID, msgID, stripRichTags(text), rows)
	if err != nil {
		log.Printf("telegram editRich failed (chat=%d msg=%d): rich=%v fallback=%v", chatID, msgID, richErr, err)
	}
	return err
}

func (c *tgClient) sendMessage(ctx context.Context, chatID int64, text string, kb [][]tgButton) (int64, error) {
	p := map[string]any{
		"chat_id":                  chatID,
		"text":                     text,
		"parse_mode":               "HTML",
		"disable_web_page_preview": true,
	}
	if len(kb) > 0 {
		p["reply_markup"] = standardInlineMarkup(kb)
	}
	var msg tgMessage
	err := c.callJSON(ctx, "sendMessage", p, &msg)
	return msg.MessageID, err
}

func (c *tgClient) sendMessageThread(ctx context.Context, chatID, threadID int64, text string) (int64, error) {
	p := map[string]any{
		"chat_id":                  chatID,
		"text":                     text,
		"parse_mode":               "HTML",
		"disable_web_page_preview": true,
	}
	if threadID > 0 {
		p["message_thread_id"] = threadID
	}
	var msg tgMessage
	err := c.callJSON(ctx, "sendMessage", p, &msg)
	return msg.MessageID, err
}

func (c *tgClient) sendForceReply(ctx context.Context, chatID int64, text string) (int64, error) {
	p := map[string]any{
		"chat_id":                  chatID,
		"text":                     text,
		"parse_mode":               "HTML",
		"disable_web_page_preview": true,
		"reply_markup": map[string]any{
			"force_reply": true,
			"selective":   true,
		},
	}
	var msg tgMessage
	err := c.callJSON(ctx, "sendMessage", p, &msg)
	return msg.MessageID, err
}

func (c *tgClient) sendRichWithPhotoFileID(ctx context.Context, chatID int64, text string, rows [][]tgButton, photoFileID string) (int64, error) {
	rm := buildRichMessage(text, nil, rows, photoFileID)
	var msg tgMessage
	if err := c.callJSON(ctx, "sendRichMessage", map[string]any{"chat_id": chatID, "rich_message": rm}, &msg); err == nil {
		return msg.MessageID, nil
	}
	p := map[string]any{
		"chat_id":    chatID,
		"photo":      photoFileID,
		"caption":    stripRichTags(text),
		"parse_mode": "HTML",
	}
	if len(rows) > 0 {
		p["reply_markup"] = standardInlineMarkup(rows)
	}
	err := c.callJSON(ctx, "sendPhoto", p, &msg)
	return msg.MessageID, err
}

func (c *tgClient) editRichWithPhotoFileID(ctx context.Context, chatID, msgID int64, text string, rows [][]tgButton, photoFileID string) error {
	rm := buildRichMessage(text, nil, rows, photoFileID)
	err := c.callJSON(ctx, "editMessageText", map[string]any{
		"chat_id":      chatID,
		"message_id":   msgID,
		"rich_message": rm,
	}, nil)
	if err == nil || strings.Contains(err.Error(), "message is not modified") {
		return nil
	}
	p := map[string]any{
		"chat_id":    chatID,
		"message_id": msgID,
		"caption":    stripRichTags(text),
		"parse_mode": "HTML",
	}
	if len(rows) > 0 {
		p["reply_markup"] = standardInlineMarkup(rows)
	}
	err2 := c.callJSON(ctx, "editMessageCaption", p, nil)
	if err2 != nil && strings.Contains(err2.Error(), "message is not modified") {
		return nil
	}
	return err2
}

func (c *tgClient) downloadFile(ctx context.Context, fileID string) ([]byte, string, error) {
	if c == nil || c.token == "" || strings.TrimSpace(fileID) == "" {
		return nil, "", errors.New("telegram file download unavailable")
	}
	var out struct {
		FilePath string `json:"file_path"`
	}
	if err := c.callJSON(ctx, "getFile", map[string]any{"file_id": fileID}, &out); err != nil {
		return nil, "", err
	}
	if strings.TrimSpace(out.FilePath) == "" {
		return nil, "", errors.New("telegram file_path missing")
	}
	dlURL := fmt.Sprintf("https://api.telegram.org/file/bot%s/%s", c.token, strings.TrimPrefix(out.FilePath, "/"))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
	if err != nil {
		return nil, "", err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("telegram file status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 5<<20))
	if err != nil {
		return nil, "", err
	}
	ext := ".jpg"
	low := strings.ToLower(out.FilePath)
	switch {
	case strings.HasSuffix(low, ".png"):
		ext = ".png"
	case strings.HasSuffix(low, ".webp"):
		ext = ".webp"
	case strings.HasSuffix(low, ".jpeg"):
		ext = ".jpg"
	}
	return data, ext, nil
}

func (c *tgClient) editMessage(ctx context.Context, chatID, msgID int64, text string, kb [][]tgButton) error {
	p := map[string]any{
		"chat_id":                  chatID,
		"message_id":               msgID,
		"text":                     text,
		"parse_mode":               "HTML",
		"disable_web_page_preview": true,
	}
	if len(kb) > 0 {
		p["reply_markup"] = standardInlineMarkup(kb)
	}
	err := c.callJSON(ctx, "editMessageText", p, nil)
	if err != nil && strings.Contains(err.Error(), "message is not modified") {
		return nil
	}
	return err
}

func (c *tgClient) answerCallback(ctx context.Context, cbID, text string, alert bool) {
	if cbID == "" {
		return
	}
	p := map[string]any{"callback_query_id": cbID}
	if text != "" {
		p["text"] = text
		p["show_alert"] = alert
	}
	_ = c.callJSON(ctx, "answerCallbackQuery", p, nil)
}

func (c *tgClient) deleteMessage(ctx context.Context, chatID, msgID int64) {
	if msgID == 0 {
		return
	}
	_ = c.callJSON(ctx, "deleteMessage", map[string]any{
		"chat_id":    chatID,
		"message_id": msgID,
	}, nil)
}

func (c *tgClient) sendPhoto(ctx context.Context, chatID int64, filename string, pngData []byte, caption string, kb [][]tgButton) error {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	_ = w.WriteField("chat_id", strconv.FormatInt(chatID, 10))
	if caption != "" {
		_ = w.WriteField("caption", caption)
		_ = w.WriteField("parse_mode", "HTML")
	}
	if len(kb) > 0 {
		if raw, err := json.Marshal(standardInlineMarkup(kb)); err == nil {
			_ = w.WriteField("reply_markup", string(raw))
		}
	}
	part, err := w.CreateFormFile("photo", filename)
	if err != nil {
		return err
	}
	if _, err := io.Copy(part, bytes.NewReader(pngData)); err != nil {
		return err
	}
	_ = w.Close()

	return c.callMultipart(ctx, "sendPhoto", &body, w.FormDataContentType(), nil)
}

type tgSticker struct {
	FileID        string `json:"file_id"`
	FileUniqueID  string `json:"file_unique_id"`
	CustomEmojiID string `json:"custom_emoji_id"`
	Emoji         string `json:"emoji"`
}

type tgStickerSet struct {
	Name     string      `json:"name"`
	Title    string      `json:"title"`
	Stickers []tgSticker `json:"stickers"`
}

func (c *tgClient) uploadStickerFile(ctx context.Context, ownerID int64, pngBytes []byte) (string, error) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	_ = w.WriteField("user_id", strconv.FormatInt(ownerID, 10))
	_ = w.WriteField("sticker_format", "static")
	part, err := w.CreateFormFile("sticker", "lightfun-emoji.png")
	if err != nil {
		return "", err
	}
	if _, err := part.Write(pngBytes); err != nil {
		return "", err
	}
	if err := w.Close(); err != nil {
		return "", err
	}
	var out struct {
		FileID string `json:"file_id"`
	}
	if err := c.callMultipart(ctx, "uploadStickerFile", &body, w.FormDataContentType(), &out); err != nil {
		return "", err
	}
	if strings.TrimSpace(out.FileID) == "" {
		return "", errors.New("telegram uploadStickerFile returned empty file_id")
	}
	return out.FileID, nil
}

func (c *tgClient) getStickerSet(ctx context.Context, name string) (tgStickerSet, bool, error) {
	var set tgStickerSet
	err := c.callJSON(ctx, "getStickerSet", map[string]any{"name": name}, &set)
	if err != nil {
		if isStickerSetMissingErr(err) {
			return tgStickerSet{}, false, nil
		}
		return tgStickerSet{}, false, err
	}
	if strings.TrimSpace(set.Name) == "" {
		return tgStickerSet{}, false, nil
	}
	return set, true, nil
}

func (c *tgClient) createNewStickerSet(ctx context.Context, ownerID int64, packName, title, fileID, fallbackEmoji string) error {
	if strings.TrimSpace(fallbackEmoji) == "" {
		fallbackEmoji = "🪙"
	}
	payload := map[string]any{
		"user_id":          ownerID,
		"name":             packName,
		"title":            title,
		"sticker_type":     "custom_emoji",
		"needs_repainting": false,
		"stickers": []map[string]any{{
			"sticker":    fileID,
			"format":     "static",
			"emoji_list": []string{fallbackEmoji},
		}},
	}
	return c.callJSON(ctx, "createNewStickerSet", payload, nil)
}

func (c *tgClient) addStickerToSet(ctx context.Context, ownerID int64, packName, fileID, fallbackEmoji string) error {
	if strings.TrimSpace(fallbackEmoji) == "" {
		fallbackEmoji = "🪙"
	}
	payload := map[string]any{
		"user_id": ownerID,
		"name":    packName,
		"sticker": map[string]any{
			"sticker":    fileID,
			"format":     "static",
			"emoji_list": []string{fallbackEmoji},
		},
	}
	return c.callJSON(ctx, "addStickerToSet", payload, nil)
}

func isStickerSetMissingErr(err error) bool {
	if err == nil {
		return false
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "stickerset_invalid") || strings.Contains(low, "sticker set not found")
}

func isStickerPackFullErr(err error) bool {
	if err == nil {
		return false
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "stickers_too_much")
}

func parseTelegramRetryAfter(err error) time.Duration {
	if err == nil {
		return 0
	}
	msg := strings.ToLower(err.Error())
	idx := strings.Index(msg, "retry after ")
	if idx < 0 {
		return 0
	}
	rest := strings.TrimSpace(msg[idx+len("retry after "):])
	var digits strings.Builder
	for _, r := range rest {
		if r >= '0' && r <= '9' {
			digits.WriteRune(r)
		} else {
			break
		}
	}
	sec, convErr := strconv.Atoi(digits.String())
	if convErr != nil || sec <= 0 {
		return 0
	}
	return time.Duration(sec) * time.Second
}

// Start launches Telegram long-polling and EventHub live notification listener.
func (b *Bot) Start(ctx context.Context) {
	if b.cfg.TelegramBotToken == "" {
		log.Printf("telegram bot disabled (TELEGRAM_BOT_TOKEN not set)")
		return
	}

	if err := b.tg.deleteWebhook(ctx); err != nil {
		log.Printf("telegram deleteWebhook warn: %v", err)
	}
	if uname, err := b.tg.getMe(ctx); err == nil && uname != "" {
		b.botUsername = uname
		log.Printf("telegram bot connected: @%s", uname)
	} else if err != nil {
		log.Printf("telegram getMe error: %v", err)
		return
	}

	privateCmds := []tgBotCommand{
		{Command: "start", Description: "Open LightFun menu"},
		{Command: "positions", Description: "Open positions and PnL across wallets"},
		{Command: "perps", Description: "Lighter Core Perps markets"},
		{Command: "spot", Description: "Lighter Core Spot markets"},
		{Command: "evm", Description: "LighterEVM markets"},
		{Command: "lightfun", Description: "LightFun markets"},
		{Command: "wallet", Description: "Manage active wallet"},
		{Command: "wallets", Description: "Manage all wallets"},
		{Command: "bridge", Description: "Bridge In & Bridge Out USDC"},
		{Command: "launch", Description: "Launch a new token"},
		{Command: "chart", Description: "Token or Perp chart (e.g. /chart BTC 15m)"},
		{Command: "pnl", Description: "Share PNL card"},
		{Command: "settings", Description: "Configure buy/sell presets and slippage"},
	}
	groupCmds := []tgBotCommand{
		{Command: "chart", Description: "Chart for any token or Lighter perp (e.g. /chart BTC 15m)"},
		{Command: "p", Description: "Token price, MCap, volume & bonding progress"},
		{Command: "pnl", Description: "Share your PNL card for a token"},
		{Command: "perps", Description: "Lighter Core Perps markets"},
		{Command: "spot", Description: "Lighter Core Spot markets"},
		{Command: "evm", Description: "LighterEVM markets"},
		{Command: "lightfun", Description: "LightFun markets"},
	}
	_ = b.tg.setScopedCommands(ctx, "all_private_chats", privateCmds)
	_ = b.tg.setScopedCommands(ctx, "all_group_chats", groupCmds)

	if b.emojis != nil {
		b.emojis.SetBotIdentity(b.botUsername, b.cfg.TelegramEmojiOwnerID)
		go b.emojis.PrewarmMarkets(ctx, b.lighter)
	}

	go b.listenEvents(ctx)
	go b.pollLoop(ctx)
}

func (b *Bot) pollLoop(ctx context.Context) {
	var offset int64
	backoff := time.Second
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		updates, err := b.tg.getUpdates(ctx, offset, 25)
		if err != nil {
			if errors.Is(err, context.Canceled) || ctx.Err() != nil {
				return
			}
			log.Printf("telegram poll err: %v", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			if backoff < 10*time.Second {
				backoff *= 2
			}
			continue
		}
		backoff = time.Second
		for _, upd := range updates {
			if upd.UpdateID >= offset {
				offset = upd.UpdateID + 1
			}
			u := upd
			go b.handleUpdate(ctx, u)
		}
	}
}

func (b *Bot) listenEvents(ctx context.Context) {
	ch := b.hub.Subscribe()
	defer b.hub.Unsubscribe(ch)

	for {
		select {
		case <-ctx.Done():
			return
		case raw, ok := <-ch:
			if !ok {
				return
			}
			var ev struct {
				Type    string         `json:"type"`
				Payload map[string]any `json:"payload"`
			}
			if json.Unmarshal(raw, &ev) != nil {
				continue
			}
			b.handleHubEvent(ctx, ev.Type, ev.Payload)
		}
	}
}

func (b *Bot) handleHubEvent(ctx context.Context, evType string, p map[string]any) {
	switch evType {
	case "LAUNCH_CREATED", "REWARDS_CLAIMED", "PRICE_ALERT_TRIGGERED", "ORDER_FILLED", "ORDER_FAILED":
		// Launch alerts, reward drops, price alerts, and limit order alerts are disabled in Telegram bot.
		return
	}
}

func strField(m map[string]any, k string) string {
	if v, ok := m[k]; ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

func floatField(m map[string]any, k string) float64 {
	if v, ok := m[k]; ok {
		if f, ok := v.(float64); ok {
			return f
		}
	}
	return 0
}
