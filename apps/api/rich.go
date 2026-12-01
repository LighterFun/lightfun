package main

import (
	"html"
	"strings"
)

const richPhotoID = "card_photo"

// Custom Telegram emoji IDs shared across Chainzy / LightFun bot buttons and cards.
const (
	emojiBack     = "5362072935966195148"
	emojiConfirm  = "5260726538302660868"
	emojiCancel   = "5260342697075416641"
	emojiRefresh  = "5870898832509767745"
	emojiClose    = "5260342697075416641"
	emojiWallet   = "5258204546391351475"
	emojiBridge   = "5258115571848846212"
	emojiSettings = "5258096772776991776"
	emojiWebsite  = "5260730055880876557"
	emojiChat     = "5260535596941582167"
	emojiPNL      = "5258254475386167466"
	emojiShort    = "5305452214599314921"
	emojiLong     = "5305757436450201094"
	emojiSearch   = "5429571366384842791"
	emojiAction   = "5274008024585871702"
	emojiDelete   = "5258130763148172425"
	emojiUSDC     = "5233318526625820270"
	emojiPnLPos   = "5397737455333973774"
	emojiPnLNeg   = "5397712956840517510"
)

// tgButton represents an interactive button rendered in either Telegram Rich Messages
// (<tg-button>) or standard inline keyboards with custom emoji icons.
type tgButton struct {
	Text         string `json:"text"`
	IconID       string `json:"icon_custom_emoji_id,omitempty"`
	Style        string `json:"style,omitempty"` // primary | success | danger | link
	CallbackData string `json:"callback_data,omitempty"`
	URL          string `json:"url,omitempty"`
	CopyText     string `json:"copy_text,omitempty"`
	Disabled     bool   `json:"disabled,omitempty"`
}

func customEmojiHTML(id, fallback string) string {
	if strings.TrimSpace(id) == "" {
		return html.EscapeString(fallback)
	}
	return `<tg-emoji emoji-id="` + html.EscapeString(id) + `">` + html.EscapeString(fallback) + `</tg-emoji>`
}

func emojiTag(id string) string {
	return customEmojiHTML(id, customEmojiFallback(id))
}

func customEmojiFallback(id string) string {
	switch id {
	case emojiBack:
		return "⬅️"
	case emojiConfirm:
		return "✅"
	case emojiCancel:
		return "❌"
	case emojiRefresh:
		return "🔄"
	case emojiWallet:
		return "👛"
	case emojiBridge:
		return "🌉"
	case emojiSettings:
		return "⚙️"
	case emojiWebsite:
		return "🔗"
	case emojiChat:
		return "💬"
	case emojiPNL, emojiLong, emojiPnLPos:
		return "📈"
	case emojiShort, emojiPnLNeg:
		return "📉"
	case emojiSearch:
		return "🔎"
	case emojiDelete:
		return "🗑️"
	case emojiUSDC:
		return "💵"
	default:
		return "✨"
	}
}

// resolveButtonIcon strips any accidental Unicode prefix and resolves the canonical custom emoji ID.
func resolveButtonIcon(b tgButton) (label string, iconID string) {
	label = strings.TrimSpace(b.Text)
	if b.IconID != "" {
		return label, b.IconID
	}

	lower := strings.ToLower(label)
	switch {
	case lower == "back" || strings.HasPrefix(lower, "back "):
		return label, emojiBack
	case lower == "refresh" || strings.HasPrefix(lower, "refresh "):
		return label, emojiRefresh
	case lower == "close" || strings.HasPrefix(lower, "close "):
		return label, emojiClose
	case lower == "cancel" || strings.HasPrefix(lower, "cancel "):
		return label, emojiCancel
	case lower == "confirm" || strings.HasPrefix(lower, "confirm "):
		return label, emojiConfirm
	case lower == "wallet" || lower == "wallets" || strings.HasPrefix(lower, "wallet ") || strings.HasPrefix(lower, "wallets "):
		return label, emojiWallet
	case lower == "bridge" || lower == "lighter core" || lower == "lighter evm" || lower == "lightfun core" || lower == "external evm" || strings.Contains(lower, "⇄") || strings.Contains(lower, "→"):
		return label, emojiBridge
	case lower == "settings":
		return label, emojiSettings
	case lower == "delete wallet" || strings.HasPrefix(lower, "delete "):
		return label, emojiDelete
	case lower == "pnl card" || lower == "perps" || lower == "spot" || strings.HasPrefix(lower, "chart "):
		return label, emojiPNL
	case lower == "deposit" || strings.HasPrefix(lower, "deposit "):
		return label, emojiBridge
	case lower == "open lightfun" || lower == "lightfun web" || lower == "market page" || lower == "trading page" || lower == "explorer" || strings.HasPrefix(lower, "open @") || strings.Contains(lower, "faucet"):
		return label, emojiWebsite
	case lower == "launch" || lower == "lightfun" || strings.HasPrefix(lower, "launch ") ||
		lower == "create wallet" || lower == "import key" ||
		lower == "link web wallet":
		return label, emojiAction
	case lower == "auctions" || lower == "search" || strings.HasPrefix(lower, "search ") || strings.HasPrefix(lower, "claim "):
		return label, emojiSearch
	case strings.HasPrefix(lower, "long "):
		return strings.TrimSpace(label[5:]), emojiLong
	case strings.HasPrefix(lower, "short "):
		return strings.TrimSpace(label[6:]), emojiShort
	case lower == "alert" || lower == "alerts":
		return label, emojiChat
	default:
		return label, ""
	}
}

func renderRichButtonLabel(b tgButton) string {
	label, iconID := resolveButtonIcon(b)
	var out strings.Builder
	if iconID != "" {
		out.WriteString(customEmojiHTML(iconID, customEmojiFallback(iconID)))
		if label != "" {
			out.WriteByte(' ')
		}
	}

	// Render trailing "USDC" inside BUY/LONG/SHORT buttons with the custom USDC emoji (Chainzy pattern).
	fields := strings.Fields(label)
	if len(fields) >= 2 &&
		(strings.EqualFold(fields[0], "BUY") || strings.EqualFold(fields[0], "LONG") || strings.EqualFold(fields[0], "SHORT")) &&
		strings.EqualFold(fields[len(fields)-1], "USDC") {
		prefix := strings.TrimSpace(label[:len(label)-len(fields[len(fields)-1])])
		out.WriteString(html.EscapeString(prefix))
		out.WriteByte(' ')
		out.WriteString(emojiTag(emojiUSDC))
		return out.String()
	}

	out.WriteString(html.EscapeString(label))
	return out.String()
}

// shortAddress formats a 0x EVM address as 0x1234...567890.
func shortAddress(addr string) string {
	s := strings.TrimSpace(addr)
	if len(s) == 42 && (strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X")) {
		return "0x" + s[2:6] + "..." + s[len(s)-6:]
	}
	return s
}

// copyAddrHTML renders an inline tap-to-copy button for a complete 0x EVM address.
func copyAddrHTML(addr string) string {
	s := strings.TrimSpace(addr)
	if s == "" {
		return ""
	}
	if !evmAddrRe.MatchString(s) {
		return "<code>" + html.EscapeString(s) + "</code>"
	}
	return richButtonHTML(tgButton{
		Text:     shortAddress(s),
		CopyText: s,
	})
}

// linkBtnHTML renders a clickable inline text link backed by callback_data.
func linkBtnHTML(label, callbackData string) string {
	if callbackData == "" {
		return html.EscapeString(label)
	}
	return richButtonHTML(tgButton{
		Text:         label,
		Style:        "link",
		CallbackData: callbackData,
	})
}

func richButtonHTML(b tgButton) string {
	var attr strings.Builder
	switch b.Style {
	case "primary", "success", "danger", "link":
		attr.WriteString(` style="`)
		attr.WriteString(b.Style)
		attr.WriteByte('"')
	}
	switch {
	case b.CallbackData != "":
		attr.WriteString(` type="callback_data" data="`)
		attr.WriteString(html.EscapeString(b.CallbackData))
		attr.WriteByte('"')
	case b.URL != "":
		attr.WriteString(` type="url" url="`)
		attr.WriteString(html.EscapeString(b.URL))
		attr.WriteByte('"')
	case b.CopyText != "":
		attr.WriteString(` type="copy_text" text="`)
		attr.WriteString(html.EscapeString(b.CopyText))
		attr.WriteByte('"')
	default:
		attr.WriteString(` type="disabled"`)
	}
	content := html.EscapeString(b.Text)
	if b.Style != "link" && b.CopyText == "" {
		content = renderRichButtonLabel(b)
	}
	return "<tg-button" + attr.String() + ">" + content + "</tg-button>"
}

// buildRichMessage creates a Telegram Rich Message payload with optional photo,
// top button row (e.g. chart timeframes), line-per-paragraph body, and action button rows.
func buildRichMessage(bodyLines string, topRows [][]tgButton, rows [][]tgButton, photoSource string) map[string]any {
	var out strings.Builder
	photoSource = strings.TrimSpace(photoSource)
	if photoSource != "" {
		if strings.HasPrefix(photoSource, "https://") || strings.HasPrefix(photoSource, "http://") {
			out.WriteString(`<img src="`)
			out.WriteString(html.EscapeString(photoSource))
			out.WriteString(`"/>`)
		} else {
			out.WriteString(`<img src="tg://photo?id=`)
			out.WriteString(richPhotoID)
			out.WriteString(`"/>`)
		}
		writeRichButtonRows(&out, topRows)
	}

	if bodyLines != "" {
		for _, line := range strings.Split(strings.ReplaceAll(bodyLines, "\r\n", "\n"), "\n") {
			out.WriteString("<p>")
			if strings.TrimSpace(line) == "" {
				out.WriteString("&nbsp;")
			} else {
				out.WriteString(line)
			}
			out.WriteString("</p>")
		}
	}
	writeRichButtonRows(&out, rows)

	msg := map[string]any{
		"html":                  out.String(),
		"skip_entity_detection": true,
	}
	if photoSource != "" && !strings.HasPrefix(photoSource, "https://") && !strings.HasPrefix(photoSource, "http://") {
		msg["media"] = []map[string]any{{
			"id": richPhotoID,
			"media": map[string]any{
				"type":  "photo",
				"media": photoSource,
			},
		}}
	}
	return msg
}

func writeRichButtonRows(out *strings.Builder, rows [][]tgButton) {
	for _, row := range rows {
		if len(row) == 0 {
			continue
		}
		out.WriteString("<tg-button-row>")
		for _, btn := range row {
			out.WriteString(richButtonHTML(btn))
		}
		out.WriteString("</tg-button-row>")
	}
}

// standardInlineMarkup converts tgButton rows to standard Bot API inline_keyboard fallback,
// preserving custom emoji icons (icon_custom_emoji_id) and styles.
func standardInlineMarkup(rows [][]tgButton) map[string]any {
	out := make([][]map[string]any, 0, len(rows))
	for _, row := range rows {
		if len(row) == 0 {
			continue
		}
		r := make([]map[string]any, 0, len(row))
		for _, b := range row {
			label, iconID := resolveButtonIcon(b)
			item := map[string]any{"text": label}
			if iconID != "" {
				item["icon_custom_emoji_id"] = iconID
			}
			if b.Style == "primary" || b.Style == "success" || b.Style == "danger" {
				item["style"] = b.Style
			}
			switch {
			case b.CallbackData != "":
				item["callback_data"] = b.CallbackData
			case b.URL != "":
				item["url"] = b.URL
			case b.CopyText != "":
				item["copy_text"] = map[string]string{"text": b.CopyText}
			default:
				item["callback_data"] = "noop"
			}
			r = append(r, item)
		}
		out = append(out, r)
	}
	return map[string]any{"inline_keyboard": out}
}

// stripRichTags converts inline <tg-button> tags to clean HTML if falling back to sendMessage.
func stripRichTags(s string) string {
	for {
		start := strings.Index(s, "<tg-button")
		if start < 0 {
			break
		}
		gt := strings.IndexByte(s[start:], '>')
		if gt < 0 {
			break
		}
		end := strings.Index(s[start+gt:], "</tg-button>")
		if end < 0 {
			break
		}
		inner := s[start+gt+1 : start+gt+end]
		s = s[:start] + "<code>" + inner + "</code>" + s[start+gt+end+len("</tg-button>"):]
	}
	return s
}

func treeRows(values []string) []string {
	out := make([]string, 0, len(values))
	for i, v := range values {
		conn := "<b>├</b> "
		if i == len(values)-1 {
			conn = "<b>└</b> "
		}
		out = append(out, conn+v)
	}
	return out
}
