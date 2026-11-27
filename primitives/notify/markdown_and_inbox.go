package notify

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Standard channel name constants compatible with string channel parameters and ChannelConfig.Name.
const (
	ChannelMail    = "mail"
	ChannelEmail   = "email"
	ChannelInApp   = "in_app"
	ChannelSMS     = "sms"
	ChannelPush    = "push"
	ChannelWebhook = "webhook"
	ChannelChat    = "chat"
)

// ChannelFormattedContent contains safe, channel-tailored representations of a Markdown notification.
type ChannelFormattedContent struct {
	Channel              string `json:"channel"`
	Title                string `json:"title"`
	Subject              string `json:"subject,omitempty"`
	TextBody             string `json:"text_body"`
	HTMLBody             string `json:"html_body,omitempty"`
	MarkdownBody         string `json:"markdown_body,omitempty"`
	ActionURL            string `json:"action_url,omitempty"`
	ContentType          string `json:"content_type,omitempty"`
	MultipartAlternative bool   `json:"multipart_alternative,omitempty"`
}

// ToRenderedContent converts ChannelFormattedContent into a RenderedContent value for ContentRenderer pipelines.
func (c ChannelFormattedContent) ToRenderedContent() RenderedContent {
	return RenderedContent{
		Title:                c.Title,
		Body:                 c.TextBody,
		HTMLBody:             c.HTMLBody,
		MarkdownBody:         c.MarkdownBody,
		ActionURL:            c.ActionURL,
		ContentType:          c.ContentType,
		MultipartAlternative: c.MultipartAlternative,
	}
}

// SanitizeNotificationURL strictly validates a notification link or action URL.
// Only http://, https:// (with non-empty host), and mailto: (with '@' address) URLs are allowed.
// Unsafe schemes (javascript:, vbscript:, data:, file:, blob:), control characters, whitespace,
// and attribute-breaking characters are rejected by returning an empty string.
func SanitizeNotificationURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	for _, r := range trimmed {
		if r <= 0x20 || r == 0x7f || unicode.IsControl(r) {
			return ""
		}
	}
	if strings.ContainsAny(trimmed, "<>\"'`") {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return ""
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		if u.Host == "" {
			return ""
		}
		return trimmed
	case "mailto":
		if u.Host != "" || u.Opaque == "" || !strings.Contains(u.Opaque, "@") {
			return ""
		}
		return trimmed
	default:
		return ""
	}
}

func canonicalChannelKind(channel string) string {
	switch strings.ToLower(strings.TrimSpace(channel)) {
	case "mail", "email":
		return "mail"
	case "in_app", "inapp", "in-app", "database":
		return "in_app"
	case "sms", "voice", "phone":
		return "sms"
	case "push", "mobile_push", "web_push":
		return "push"
	case "webhook":
		return "webhook"
	case "chat", "slack", "teams", "discord":
		return "chat"
	default:
		return "other"
	}
}

func isInAppChannelName(channel string) bool {
	return canonicalChannelKind(channel) == "in_app"
}

func escapeAngleBrackets(s string) string {
	if !strings.ContainsAny(s, "<>") {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s) + 16)
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '<':
			sb.WriteString("&lt;")
		case '>':
			sb.WriteString("&gt;")
		default:
			sb.WriteByte(s[i])
		}
	}
	return sb.String()
}

func normalizeSingleLineRaw(s string) string {
	if s == "" {
		return ""
	}
	var sb strings.Builder
	sb.Grow(len(s))
	lastSpace := true
	for _, r := range s {
		if r == 0 {
			continue
		}
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			if !lastSpace {
				sb.WriteByte(' ')
				lastSpace = true
			}
			continue
		}
		sb.WriteRune(r)
		lastSpace = false
	}
	return strings.TrimSpace(sb.String())
}

// stripInlineMarkdownRaw removes inline Markdown markers while preserving raw runes (for subsequent single-pass escaping).
func stripInlineMarkdownRaw(s string, includeLinkURL bool) string {
	var sb strings.Builder
	sb.Grow(len(s))
	i := 0
	for i < len(s) {
		// Inline code `...`
		if s[i] == '`' {
			end := strings.IndexByte(s[i+1:], '`')
			if end >= 0 {
				sb.WriteString(s[i+1 : i+1+end])
				i += end + 2
				continue
			}
		}
		// Inline link [label](url)
		if s[i] == '[' {
			if label, rawURL, consumed, ok := parseMarkdownLinkAt(s[i:]); ok {
				cleanLabel := stripInlineMarkdownRaw(label, false)
				safeURL := SanitizeNotificationURL(rawURL)
				if includeLinkURL && safeURL != "" {
					if cleanLabel == "" || cleanLabel == safeURL {
						sb.WriteString(safeURL)
					} else {
						sb.WriteString(cleanLabel)
						sb.WriteString(" (")
						sb.WriteString(safeURL)
						sb.WriteByte(')')
					}
				} else {
					sb.WriteString(cleanLabel)
				}
				i += consumed
				continue
			}
		}
		// Bold **...** or __...__
		if i+3 < len(s) && ((s[i] == '*' && s[i+1] == '*') || (s[i] == '_' && s[i+1] == '_')) {
			delim := s[i : i+2]
			if end := strings.Index(s[i+2:], delim); end > 0 {
				sb.WriteString(stripInlineMarkdownRaw(s[i+2:i+2+end], includeLinkURL))
				i += end + 4
				continue
			}
		}
		// Italic *...* or word-bounded _..._
		if s[i] == '*' || (s[i] == '_' && isWordBoundaryBefore(s, i)) {
			ch := s[i]
			if end := findClosingEmphasis(s[i+1:], ch); end > 0 {
				sb.WriteString(stripInlineMarkdownRaw(s[i+1:i+1+end], includeLinkURL))
				i += end + 2
				continue
			}
		}
		sb.WriteByte(s[i])
		i++
	}
	return sb.String()
}

func isASCIIWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func isWordBoundaryBefore(s string, idx int) bool {
	if idx <= 0 {
		return true
	}
	return !isASCIIWordByte(s[idx-1])
}

func findClosingEmphasis(rest string, ch byte) int {
	for i := 0; i < len(rest); i++ {
		if rest[i] == ch {
			if ch == '_' && i+1 < len(rest) && isASCIIWordByte(rest[i+1]) {
				continue
			}
			return i
		}
	}
	return -1
}

// parseMarkdownLinkAt parses "[label](url)" at the start of s, returning (label, url, bytesConsumed, ok).
func parseMarkdownLinkAt(s string) (string, string, int, bool) {
	if len(s) < 4 || s[0] != '[' {
		return "", "", 0, false
	}
	bracketDepth := 0
	closeBracket := -1
	for i := 0; i < len(s); i++ {
		if s[i] == '`' {
			if end := strings.IndexByte(s[i+1:], '`'); end >= 0 {
				i += end + 1
				continue
			}
		}
		if s[i] == '[' {
			bracketDepth++
		} else if s[i] == ']' {
			bracketDepth--
			if bracketDepth == 0 {
				closeBracket = i
				break
			}
		}
	}
	if closeBracket < 0 || closeBracket+1 >= len(s) || s[closeBracket+1] != '(' {
		return "", "", 0, false
	}
	urlStart := closeBracket + 2
	parenDepth := 1
	closeParen := -1
	for i := urlStart; i < len(s); i++ {
		if s[i] == '(' {
			parenDepth++
		} else if s[i] == ')' {
			parenDepth--
			if parenDepth == 0 {
				closeParen = i
				break
			}
		}
	}
	if closeParen < 0 {
		return "", "", 0, false
	}
	return s[1:closeBracket], s[urlStart:closeParen], closeParen + 1, true
}

func renderInlineHTML(s string) string {
	var sb strings.Builder
	sb.Grow(len(s) + 32)
	i := 0
	for i < len(s) {
		// Inline code `...`
		if s[i] == '`' {
			if end := strings.IndexByte(s[i+1:], '`'); end >= 0 {
				sb.WriteString("<code>")
				sb.WriteString(html.EscapeString(s[i+1 : i+1+end]))
				sb.WriteString("</code>")
				i += end + 2
				continue
			}
		}
		// Inline link [label](url)
		if s[i] == '[' {
			if label, rawURL, consumed, ok := parseMarkdownLinkAt(s[i:]); ok {
				safeURL := SanitizeNotificationURL(rawURL)
				renderedLabel := renderInlineHTML(label)
				if safeURL != "" {
					if renderedLabel == "" {
						renderedLabel = html.EscapeString(safeURL)
					}
					sb.WriteString(`<a href="`)
					sb.WriteString(html.EscapeString(safeURL))
					sb.WriteString(`" rel="noopener noreferrer">`)
					sb.WriteString(renderedLabel)
					sb.WriteString("</a>")
				} else {
					sb.WriteString(renderedLabel)
				}
				i += consumed
				continue
			}
		}
		// Bold **...** or __...__
		if i+3 < len(s) && ((s[i] == '*' && s[i+1] == '*') || (s[i] == '_' && s[i+1] == '_')) {
			delim := s[i : i+2]
			if end := strings.Index(s[i+2:], delim); end > 0 {
				sb.WriteString("<strong>")
				sb.WriteString(renderInlineHTML(s[i+2 : i+2+end]))
				sb.WriteString("</strong>")
				i += end + 4
				continue
			}
		}
		// Italic *...* or word-bounded _..._
		if s[i] == '*' || (s[i] == '_' && isWordBoundaryBefore(s, i)) {
			ch := s[i]
			if end := findClosingEmphasis(s[i+1:], ch); end > 0 {
				sb.WriteString("<em>")
				sb.WriteString(renderInlineHTML(s[i+1 : i+1+end]))
				sb.WriteString("</em>")
				i += end + 2
				continue
			}
		}

		// Accumulate plain text run and HTML-escape in one pass
		start := i
		i++
		for i < len(s) && s[i] != '`' && s[i] != '[' && s[i] != '*' && s[i] != '_' {
			i++
		}
		sb.WriteString(html.EscapeString(s[start:i]))
	}
	return sb.String()
}

func sanitizeInlineMarkdown(s string) string {
	var sb strings.Builder
	sb.Grow(len(s) + 16)
	i := 0
	for i < len(s) {
		if s[i] == '`' {
			if end := strings.IndexByte(s[i+1:], '`'); end >= 0 {
				sb.WriteByte('`')
				sb.WriteString(escapeAngleBrackets(s[i+1 : i+1+end]))
				sb.WriteByte('`')
				i += end + 2
				continue
			}
		}
		if s[i] == '[' {
			if label, rawURL, consumed, ok := parseMarkdownLinkAt(s[i:]); ok {
				safeURL := SanitizeNotificationURL(rawURL)
				safeLabel := sanitizeInlineMarkdown(label)
				if safeURL != "" {
					sb.WriteByte('[')
					sb.WriteString(safeLabel)
					sb.WriteString("](")
					sb.WriteString(safeURL)
					sb.WriteByte(')')
				} else {
					sb.WriteString(safeLabel)
				}
				i += consumed
				continue
			}
		}
		start := i
		i++
		for i < len(s) && s[i] != '`' && s[i] != '[' {
			i++
		}
		sb.WriteString(escapeAngleBrackets(s[start:i]))
	}
	return sb.String()
}

type mdBlockKind int

const (
	mdBlockParagraph mdBlockKind = iota
	mdBlockHeading
	mdBlockList
	mdBlockQuote
	mdBlockCode
)

type mdBlock struct {
	kind  mdBlockKind
	level int
	lines []string
}

func parseMarkdownBlocks(markdownBody string) []mdBlock {
	normalized := strings.ReplaceAll(markdownBody, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	normalized = strings.ReplaceAll(normalized, "\x00", "")
	if strings.TrimSpace(normalized) == "" {
		return nil
	}

	rawLines := strings.Split(normalized, "\n")
	var blocks []mdBlock
	var paraLines []string
	var listItems []string

	flushPara := func() {
		if len(paraLines) > 0 {
			blocks = append(blocks, mdBlock{kind: mdBlockParagraph, lines: paraLines})
			paraLines = nil
		}
	}
	flushList := func() {
		if len(listItems) > 0 {
			blocks = append(blocks, mdBlock{kind: mdBlockList, lines: listItems})
			listItems = nil
		}
	}

	for i := 0; i < len(rawLines); i++ {
		line := rawLines[i]
		trimmed := strings.TrimSpace(line)

		// Fenced code block ```
		if strings.HasPrefix(trimmed, "```") {
			flushPara()
			flushList()
			var codeLines []string
			i++
			for i < len(rawLines) {
				if strings.HasPrefix(strings.TrimSpace(rawLines[i]), "```") {
					break
				}
				codeLines = append(codeLines, rawLines[i])
				i++
			}
			blocks = append(blocks, mdBlock{kind: mdBlockCode, lines: codeLines})
			continue
		}

		if trimmed == "" {
			flushPara()
			flushList()
			continue
		}

		// Heading # .. ######
		if trimmed[0] == '#' {
			lvl := 0
			for lvl < len(trimmed) && lvl < 6 && trimmed[lvl] == '#' {
				lvl++
			}
			if lvl > 0 && (lvl == len(trimmed) || trimmed[lvl] == ' ' || trimmed[lvl] == '\t') {
				flushPara()
				flushList()
				hText := strings.TrimSpace(trimmed[lvl:])
				if hText != "" {
					blocks = append(blocks, mdBlock{kind: mdBlockHeading, level: lvl, lines: []string{hText}})
				}
				continue
			}
		}

		// Unordered list "- item" or "* item"
		if (strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ")) && len(trimmed) > 2 {
			flushPara()
			listItems = append(listItems, strings.TrimSpace(trimmed[2:]))
			continue
		}

		// Blockquote "> quote"
		if trimmed[0] == '>' && (len(trimmed) == 1 || trimmed[1] == ' ' || trimmed[1] == '\t') {
			flushPara()
			flushList()
			qText := strings.TrimSpace(trimmed[1:])
			if qText != "" {
				blocks = append(blocks, mdBlock{kind: mdBlockQuote, lines: []string{qText}})
			}
			continue
		}

		flushList()
		paraLines = append(paraLines, trimmed)
	}
	flushPara()
	flushList()
	return blocks
}

func renderBlocksHTML(blocks []mdBlock) string {
	if len(blocks) == 0 {
		return ""
	}
	var sb strings.Builder
	for _, b := range blocks {
		switch b.kind {
		case mdBlockHeading:
			lvl := b.level
			if lvl < 1 {
				lvl = 1
			} else if lvl > 6 {
				lvl = 6
			}
			tag := "h" + strconv.Itoa(lvl)
			sb.WriteByte('<')
			sb.WriteString(tag)
			sb.WriteByte('>')
			sb.WriteString(renderInlineHTML(b.lines[0]))
			sb.WriteString("</")
			sb.WriteString(tag)
			sb.WriteByte('>')
		case mdBlockList:
			sb.WriteString("<ul>")
			for _, item := range b.lines {
				sb.WriteString("<li>")
				sb.WriteString(renderInlineHTML(item))
				sb.WriteString("</li>")
			}
			sb.WriteString("</ul>")
		case mdBlockQuote:
			sb.WriteString("<blockquote><p>")
			sb.WriteString(renderInlineHTML(b.lines[0]))
			sb.WriteString("</p></blockquote>")
		case mdBlockCode:
			sb.WriteString("<pre><code>")
			sb.WriteString(html.EscapeString(strings.Join(b.lines, "\n")))
			sb.WriteString("</code></pre>")
		case mdBlockParagraph:
			sb.WriteString("<p>")
			sb.WriteString(renderInlineHTML(strings.Join(b.lines, " ")))
			sb.WriteString("</p>")
		}
	}
	return sb.String()
}

func renderBlocksPlain(blocks []mdBlock, includeLinkURL bool, singleLine bool) string {
	if len(blocks) == 0 {
		return ""
	}
	var parts []string
	for _, b := range blocks {
		switch b.kind {
		case mdBlockHeading, mdBlockQuote:
			txt := escapeAngleBrackets(stripInlineMarkdownRaw(b.lines[0], includeLinkURL))
			if txt != "" {
				parts = append(parts, txt)
			}
		case mdBlockList:
			if singleLine {
				for _, item := range b.lines {
					txt := escapeAngleBrackets(stripInlineMarkdownRaw(item, includeLinkURL))
					if txt != "" {
						parts = append(parts, txt)
					}
				}
			} else {
				var items []string
				for _, item := range b.lines {
					txt := escapeAngleBrackets(stripInlineMarkdownRaw(item, includeLinkURL))
					if txt != "" {
						items = append(items, "- "+txt)
					}
				}
				if len(items) > 0 {
					parts = append(parts, strings.Join(items, "\n"))
				}
			}
		case mdBlockCode:
			if singleLine {
				txt := escapeAngleBrackets(normalizeSingleLineRaw(strings.Join(b.lines, " ")))
				if txt != "" {
					parts = append(parts, txt)
				}
			} else {
				txt := escapeAngleBrackets(strings.Join(b.lines, "\n"))
				if strings.TrimSpace(txt) != "" {
					parts = append(parts, txt)
				}
			}
		case mdBlockParagraph:
			joined := strings.Join(b.lines, " ")
			txt := escapeAngleBrackets(stripInlineMarkdownRaw(joined, includeLinkURL))
			if txt != "" {
				parts = append(parts, txt)
			}
		}
	}
	if singleLine {
		return normalizeSingleLineRaw(strings.Join(parts, " "))
	}
	return strings.Join(parts, "\n\n")
}

func renderBlocksSanitizedMarkdown(blocks []mdBlock) string {
	if len(blocks) == 0 {
		return ""
	}
	var parts []string
	for _, b := range blocks {
		switch b.kind {
		case mdBlockHeading:
			parts = append(parts, strings.Repeat("#", b.level)+" "+sanitizeInlineMarkdown(b.lines[0]))
		case mdBlockList:
			var items []string
			for _, item := range b.lines {
				items = append(items, "- "+sanitizeInlineMarkdown(item))
			}
			parts = append(parts, strings.Join(items, "\n"))
		case mdBlockQuote:
			parts = append(parts, "> "+sanitizeInlineMarkdown(b.lines[0]))
		case mdBlockCode:
			parts = append(parts, "```\n"+escapeAngleBrackets(strings.Join(b.lines, "\n"))+"\n```")
		case mdBlockParagraph:
			parts = append(parts, sanitizeInlineMarkdown(strings.Join(b.lines, "\n")))
		}
	}
	return strings.Join(parts, "\n\n")
}

// FormatMarkdownForChannel safely formats title, markdownBody, and actionURL for the target channel:
//   - "mail" / "email": safe escaped HTML body + clean plain-text body ("label (https://...)" + action URL)
//     with ContentType "multipart/alternative" and MultipartAlternative: true.
//   - "in_app" / "inapp" / "database": safe sanitized HTML fragment + sanitized Markdown + plain-text fallback
//     + sanitized ActionURL.
//   - "sms" & "push": clean stripped plain-text ("Title: body — url", omitting empty/unsafe parts) with all
//     Markdown syntax removed.
//   - "webhook" & "chat" / "slack" / "teams": structured Markdown with heading/bold title, sanitized links,
//     and action link + clean plain-text fallback.
func FormatMarkdownForChannel(channel string, title, markdownBody string, actionURL string) ChannelFormattedContent {
	normChannel := strings.ToLower(strings.TrimSpace(channel))
	kind := canonicalChannelKind(normChannel)
	safeActionURL := SanitizeNotificationURL(actionURL)

	rawTitleSingle := normalizeSingleLineRaw(stripInlineMarkdownRaw(title, false))
	safePlainTitle := escapeAngleBrackets(rawTitleSingle)
	safeHTMLTitle := html.EscapeString(rawTitleSingle)

	blocks := parseMarkdownBlocks(markdownBody)

	switch kind {
	case "mail":
		var htmlBuilder strings.Builder
		htmlBuilder.WriteString(`<div class="rawgo-notification">`)
		if safeHTMLTitle != "" {
			htmlBuilder.WriteString("<h2>")
			htmlBuilder.WriteString(safeHTMLTitle)
			htmlBuilder.WriteString("</h2>")
		}
		htmlBuilder.WriteString(renderBlocksHTML(blocks))
		if safeActionURL != "" {
			escURL := html.EscapeString(safeActionURL)
			htmlBuilder.WriteString(`<p><a href="`)
			htmlBuilder.WriteString(escURL)
			htmlBuilder.WriteString(`" rel="noopener noreferrer">`)
			htmlBuilder.WriteString(escURL)
			htmlBuilder.WriteString("</a></p>")
		}
		htmlBuilder.WriteString("</div>")

		plainBody := renderBlocksPlain(blocks, true, false)
		var textParts []string
		if safePlainTitle != "" {
			textParts = append(textParts, safePlainTitle)
		}
		if plainBody != "" {
			textParts = append(textParts, plainBody)
		}
		if safeActionURL != "" {
			textParts = append(textParts, safeActionURL)
		}

		return ChannelFormattedContent{
			Channel:              normChannel,
			Title:                safePlainTitle,
			Subject:              safePlainTitle,
			TextBody:             strings.Join(textParts, "\n\n"),
			HTMLBody:             htmlBuilder.String(),
			MarkdownBody:         renderBlocksSanitizedMarkdown(blocks),
			ActionURL:            safeActionURL,
			ContentType:          "multipart/alternative",
			MultipartAlternative: true,
		}

	case "in_app":
		fragmentHTML := renderBlocksHTML(blocks)
		if fragmentHTML == "" && safeHTMLTitle != "" {
			fragmentHTML = "<p>" + safeHTMLTitle + "</p>"
		}
		plainFallback := renderBlocksPlain(blocks, true, false)
		if plainFallback == "" {
			plainFallback = safePlainTitle
		}
		return ChannelFormattedContent{
			Channel:              normChannel,
			Title:                safePlainTitle,
			Subject:              safePlainTitle,
			TextBody:             plainFallback,
			HTMLBody:             fragmentHTML,
			MarkdownBody:         renderBlocksSanitizedMarkdown(blocks),
			ActionURL:            safeActionURL,
			ContentType:          "text/html",
			MultipartAlternative: false,
		}

	case "sms", "push":
		strippedBody := renderBlocksPlain(blocks, false, true)
		var base string
		switch {
		case safePlainTitle != "" && strippedBody != "":
			base = safePlainTitle + ": " + strippedBody
		case safePlainTitle != "":
			base = safePlainTitle
		default:
			base = strippedBody
		}
		if safeActionURL != "" {
			if base != "" {
				base = base + " — " + safeActionURL
			} else {
				base = safeActionURL
			}
		}
		return ChannelFormattedContent{
			Channel:              normChannel,
			Title:                safePlainTitle,
			Subject:              safePlainTitle,
			TextBody:             base,
			ActionURL:            safeActionURL,
			ContentType:          "text/plain",
			MultipartAlternative: false,
		}

	case "webhook", "chat":
		sanitizedMD := renderBlocksSanitizedMarkdown(blocks)
		var mdParts []string
		if safePlainTitle != "" {
			mdParts = append(mdParts, "### **"+safePlainTitle+"**")
		}
		if sanitizedMD != "" {
			mdParts = append(mdParts, sanitizedMD)
		}
		if safeActionURL != "" {
			mdParts = append(mdParts, "[Open Link]("+safeActionURL+")")
		}

		plainBody := renderBlocksPlain(blocks, true, false)
		var textParts []string
		if safePlainTitle != "" {
			textParts = append(textParts, safePlainTitle)
		}
		if plainBody != "" {
			textParts = append(textParts, plainBody)
		}
		if safeActionURL != "" {
			textParts = append(textParts, safeActionURL)
		}

		return ChannelFormattedContent{
			Channel:              normChannel,
			Title:                safePlainTitle,
			Subject:              safePlainTitle,
			TextBody:             strings.Join(textParts, "\n\n"),
			MarkdownBody:         strings.Join(mdParts, "\n\n"),
			ActionURL:            safeActionURL,
			ContentType:          "text/markdown",
			MultipartAlternative: false,
		}

	default:
		plainBody := renderBlocksPlain(blocks, true, false)
		return ChannelFormattedContent{
			Channel:              normChannel,
			Title:                safePlainTitle,
			Subject:              safePlainTitle,
			TextBody:             plainBody,
			HTMLBody:             renderBlocksHTML(blocks),
			MarkdownBody:         renderBlocksSanitizedMarkdown(blocks),
			ActionURL:            safeActionURL,
			ContentType:          "text/plain",
			MultipartAlternative: false,
		}
	}
}

// Template defines a reusable plain-text or Markdown notification template for TemplateRenderer.
type Template struct {
	ID           string `json:"id"`
	Locale       string `json:"locale,omitempty"`
	Title        string `json:"title"`
	Body         string `json:"body,omitempty"`
	MarkdownBody string `json:"markdown_body,omitempty"`
	ActionURL    string `json:"action_url,omitempty"`
}

// TemplateRenderer is a thread-safe ContentRenderer supporting localized plain-text and Markdown templates.
type TemplateRenderer struct {
	mu        sync.RWMutex
	templates map[string]Template
}

// NewTemplateRenderer constructs an empty TemplateRenderer.
func NewTemplateRenderer() *TemplateRenderer {
	return &TemplateRenderer{
		templates: make(map[string]Template),
	}
}

func templateLookupKey(id, locale string) string {
	return strings.TrimSpace(id) + "\x00" + strings.ToLower(strings.TrimSpace(locale))
}

// Register stores or updates a Template by ID (and optional Locale).
func (tr *TemplateRenderer) Register(tmpl Template) error {
	id := strings.TrimSpace(tmpl.ID)
	if id == "" {
		return ErrInvalidConfig
	}
	tmpl.ID = id
	tr.mu.Lock()
	defer tr.mu.Unlock()
	tr.templates[templateLookupKey(id, tmpl.Locale)] = tmpl
	return nil
}

func interpolatePlaceholders(raw string, payload any, meta map[string]string) string {
	if raw == "" || !strings.Contains(raw, "{{") {
		return raw
	}
	lookup := func(key string) (string, bool) {
		switch p := payload.(type) {
		case map[string]string:
			if v, ok := p[key]; ok {
				return v, true
			}
		case map[string]any:
			if v, ok := p[key]; ok && v != nil {
				return fmt.Sprint(v), true
			}
		}
		if meta != nil {
			if v, ok := meta[key]; ok {
				return v, true
			}
		}
		return "", false
	}

	var sb strings.Builder
	sb.Grow(len(raw))
	rest := raw
	for {
		openIdx := strings.Index(rest, "{{")
		if openIdx < 0 {
			sb.WriteString(rest)
			break
		}
		sb.WriteString(rest[:openIdx])
		afterOpen := rest[openIdx+2:]
		closeIdx := strings.Index(afterOpen, "}}")
		if closeIdx < 0 {
			sb.WriteString(rest[openIdx:])
			break
		}
		key := strings.TrimSpace(afterOpen[:closeIdx])
		if val, ok := lookup(key); ok {
			sb.WriteString(val)
		}
		rest = afterOpen[closeIdx+2:]
	}
	return sb.String()
}

// RenderContent resolves req.TemplateID (with locale fallback) and formats Markdown content per channel.
func (tr *TemplateRenderer) RenderContent(ctx context.Context, req RenderRequest) (RenderedContent, error) {
	if err := ctx.Err(); err != nil {
		return RenderedContent{}, err
	}
	title := req.Title
	body := req.Body
	mdBody := req.MarkdownBody
	actionURL := req.ActionURL

	if tmplID := strings.TrimSpace(req.TemplateID); tmplID != "" {
		tr.mu.RLock()
		tmpl, ok := tr.templates[templateLookupKey(tmplID, req.Locale)]
		if !ok && req.Locale != "" {
			tmpl, ok = tr.templates[templateLookupKey(tmplID, "")]
		}
		tr.mu.RUnlock()
		if !ok {
			return RenderedContent{}, fmt.Errorf("%w: unknown template %q", ErrRenderFailed, tmplID)
		}
		if title == "" {
			title = interpolatePlaceholders(tmpl.Title, req.Payload, req.Metadata)
		}
		if body == "" {
			body = interpolatePlaceholders(tmpl.Body, req.Payload, req.Metadata)
		}
		if mdBody == "" {
			mdBody = interpolatePlaceholders(tmpl.MarkdownBody, req.Payload, req.Metadata)
		}
		if actionURL == "" {
			actionURL = interpolatePlaceholders(tmpl.ActionURL, req.Payload, req.Metadata)
		}
	}

	if mdBody != "" {
		formatted := FormatMarkdownForChannel(req.Channel, title, mdBody, actionURL)
		rc := formatted.ToRenderedContent()
		if body != "" {
			rc.Body = body
		}
		return rc, nil
	}

	return RenderedContent{
		Title:     title,
		Body:      body,
		ActionURL: actionURL,
	}, nil
}

// InboxPageOptions configures filtering and deterministic pagination for InboxStore.ListInboxPage.
type InboxPageOptions struct {
	Limit            int       `json:"limit,omitempty"`
	Offset           int       `json:"offset,omitempty"`
	Cursor           string    `json:"cursor,omitempty"`
	UnreadOnly       bool      `json:"unread_only,omitempty"`
	IncludeDismissed bool      `json:"include_dismissed,omitempty"`
	Now              time.Time `json:"-"`
}

// InboxPage contains a single page of recipient-scoped notifications and summary counts.
type InboxPage struct {
	Items       []Notification `json:"items"`
	NextCursor  string         `json:"next_cursor,omitempty"`
	HasMore     bool           `json:"has_more"`
	TotalCount  int            `json:"total_count"`
	UnreadCount int            `json:"unread_count"`
}

// InboxStore defines thread-safe, tenant-isolated storage operations for recipient in-app notifications.
type InboxStore interface {
	StoreInbox(n Notification) error
	ListInbox(tenantID, recipientID string) ([]Notification, error)
	ListInboxPage(tenantID, recipientID string, opts InboxPageOptions) (InboxPage, error)
	UnreadCount(tenantID, recipientID string) (int, error)
	MarkRead(tenantID, recipientID, notificationID string, readAt time.Time) (bool, error)
	MarkUnread(tenantID, recipientID, notificationID string) (bool, error)
	MarkAllRead(tenantID, recipientID string, readAt time.Time) (int, error)
	Dismiss(tenantID, recipientID, notificationID string) (bool, error)
	PruneExpired(now time.Time) (int, error)
	Count() int
}

// inboxDetailAccessor preserves exact v0.1/v0.2 sentinel error semantics (ErrNotFound vs ErrCrossTenantAccess
// vs ErrForbiddenRecipient) on Dispatcher.GetForTenantRecipient and Dispatcher.MarkReadForTenantRecipient.
type inboxDetailAccessor interface {
	getDetailed(tenantID, recipientID, notificationID string) (Notification, error)
	markReadDetailed(tenantID, recipientID, notificationID string, readAt time.Time) (Notification, error)
}

func encodeInboxCursor(n *Notification) string {
	raw := strconv.FormatInt(n.CreatedAt.UTC().UnixNano(), 10) + ":" + n.ID
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func decodeInboxCursor(cursor string) (int64, string, error) {
	decoded, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(cursor))
	if err != nil {
		return 0, "", fmt.Errorf("%w: malformed inbox cursor", ErrInvalidNotification)
	}
	parts := strings.SplitN(string(decoded), ":", 2)
	if len(parts) != 2 || parts[1] == "" {
		return 0, "", fmt.Errorf("%w: malformed inbox cursor", ErrInvalidNotification)
	}
	tsNano, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return 0, "", fmt.Errorf("%w: malformed inbox cursor timestamp", ErrInvalidNotification)
	}
	return tsNano, parts[1], nil
}

func isInboxItemExpired(n *Notification, now time.Time) bool {
	return n.ExpiresAt != nil && !now.Before(*n.ExpiresAt)
}

// MemoryInboxStore is a bounded, thread-safe, tenant-isolated in-memory InboxStore.
type MemoryInboxStore struct {
	mu       sync.RWMutex
	maxItems int
	items    map[string]*Notification
	order    []string
	onMutate func(items map[string]*Notification, order []string) error
}

// NewMemoryInboxStore creates a bounded thread-safe in-memory InboxStore.
func NewMemoryInboxStore(maxItems int) *MemoryInboxStore {
	if maxItems <= 0 {
		maxItems = 10000
	}
	return &MemoryInboxStore{
		maxItems: maxItems,
		items:    make(map[string]*Notification),
	}
}

func (s *MemoryInboxStore) evictLocked() {
	if s.maxItems <= 0 || len(s.order) <= s.maxItems {
		return
	}
	excess := len(s.order) - s.maxItems
	for i := 0; i < excess; i++ {
		delete(s.items, s.order[i])
	}
	s.order = append([]string(nil), s.order[excess:]...)
}

func (s *MemoryInboxStore) persistIfConfiguredLocked() error {
	if s.onMutate == nil {
		return nil
	}
	return s.onMutate(s.items, s.order)
}

// StoreInbox stores or updates a recipient notification inside the bounded inbox.
func (s *MemoryInboxStore) StoreInbox(n Notification) error {
	id := strings.TrimSpace(n.ID)
	recip := strings.TrimSpace(n.RecipientID)
	if id == "" || recip == "" {
		return ErrInvalidNotification
	}
	cp := n.Clone()
	cp.ID = id
	cp.TenantID = strings.TrimSpace(cp.TenantID)
	cp.RecipientID = recip
	if cp.CreatedAt.IsZero() {
		cp.CreatedAt = time.Now().UTC()
	} else {
		cp.CreatedAt = cp.CreatedAt.UTC()
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.items[id]; !exists {
		s.order = append(s.order, id)
	}
	s.items[id] = &cp
	s.evictLocked()
	return s.persistIfConfiguredLocked()
}

// ListInbox returns all active (non-dismissed, non-expired) notifications for (tenantID, recipientID), newest first.
func (s *MemoryInboxStore) ListInbox(tenantID, recipientID string) ([]Notification, error) {
	page, err := s.ListInboxPage(tenantID, recipientID, InboxPageOptions{
		Now: time.Now().UTC(),
	})
	if err != nil {
		return nil, err
	}
	if !page.HasMore {
		return page.Items, nil
	}
	// When recipient has more than default page Limit, ListInbox returns all active items.
	tenantID = strings.TrimSpace(tenantID)
	recipientID = strings.TrimSpace(recipientID)
	if recipientID == "" {
		return nil, nil
	}
	now := time.Now().UTC()
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []Notification
	for i := len(s.order) - 1; i >= 0; i-- {
		n, ok := s.items[s.order[i]]
		if !ok || n.RecipientID != recipientID || n.TenantID != tenantID {
			continue
		}
		if n.Dismissed || isInboxItemExpired(n, now) {
			continue
		}
		out = append(out, n.Clone())
	}
	return out, nil
}

// ListInboxPage returns a deterministically paginated view of notifications for (tenantID, recipientID), newest first.
func (s *MemoryInboxStore) ListInboxPage(tenantID, recipientID string, opts InboxPageOptions) (InboxPage, error) {
	tenantID = strings.TrimSpace(tenantID)
	recipientID = strings.TrimSpace(recipientID)
	if recipientID == "" {
		return InboxPage{}, nil
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}

	var cursorTime int64
	var cursorID string
	if strings.TrimSpace(opts.Cursor) != "" {
		var err error
		cursorTime, cursorID, err = decodeInboxCursor(opts.Cursor)
		if err != nil {
			return InboxPage{}, err
		}
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	var filtered []*Notification
	unreadCount := 0
	for i := len(s.order) - 1; i >= 0; i-- {
		n, ok := s.items[s.order[i]]
		if !ok || n.RecipientID != recipientID || n.TenantID != tenantID {
			continue
		}
		if isInboxItemExpired(n, now) {
			continue
		}
		if !n.Dismissed && !n.Read {
			unreadCount++
		}
		if !opts.IncludeDismissed && n.Dismissed {
			continue
		}
		if opts.UnreadOnly && n.Read {
			continue
		}
		filtered = append(filtered, n)
	}

	totalCount := len(filtered)
	start := 0
	if cursorID != "" {
		foundIdx := -1
		for idx, n := range filtered {
			if n.ID == cursorID {
				foundIdx = idx
				break
			}
		}
		if foundIdx >= 0 {
			start = foundIdx + 1
		} else {
			// Cursor target was marked read or dismissed since previous page; resume after its timestamp position.
			start = len(filtered)
			for idx, n := range filtered {
				nNano := n.CreatedAt.UTC().UnixNano()
				if nNano < cursorTime || (nNano == cursorTime && n.ID < cursorID) {
					start = idx
					break
				}
			}
		}
	} else if opts.Offset > 0 {
		start = opts.Offset
	}

	if start < 0 {
		start = 0
	}
	if start >= totalCount {
		return InboxPage{
			Items:       nil,
			HasMore:     false,
			TotalCount:  totalCount,
			UnreadCount: unreadCount,
		}, nil
	}

	limit := opts.Limit
	if limit <= 0 {
		limit = 50
	}
	end := start + limit
	hasMore := false
	nextCursor := ""
	if end < totalCount {
		hasMore = true
		nextCursor = encodeInboxCursor(filtered[end-1])
	} else {
		end = totalCount
	}

	items := make([]Notification, end-start)
	for i := start; i < end; i++ {
		items[i-start] = filtered[i].Clone()
	}

	return InboxPage{
		Items:       items,
		NextCursor:  nextCursor,
		HasMore:     hasMore,
		TotalCount:  totalCount,
		UnreadCount: unreadCount,
	}, nil
}

// UnreadCount returns the number of active (non-dismissed, non-expired, unread) notifications for (tenantID, recipientID).
func (s *MemoryInboxStore) UnreadCount(tenantID, recipientID string) (int, error) {
	tenantID = strings.TrimSpace(tenantID)
	recipientID = strings.TrimSpace(recipientID)
	if recipientID == "" {
		return 0, nil
	}
	now := time.Now().UTC()
	s.mu.RLock()
	defer s.mu.RUnlock()
	count := 0
	for _, id := range s.order {
		n, ok := s.items[id]
		if !ok || n.RecipientID != recipientID || n.TenantID != tenantID {
			continue
		}
		if n.Dismissed || n.Read || isInboxItemExpired(n, now) {
			continue
		}
		count++
	}
	return count, nil
}

// MarkRead marks notificationID as read if and only if it belongs to (tenantID, recipientID).
func (s *MemoryInboxStore) MarkRead(tenantID, recipientID, notificationID string, readAt time.Time) (bool, error) {
	tenantID = strings.TrimSpace(tenantID)
	recipientID = strings.TrimSpace(recipientID)
	notificationID = strings.TrimSpace(notificationID)
	if recipientID == "" || notificationID == "" {
		return false, nil
	}
	if readAt.IsZero() {
		readAt = time.Now().UTC()
	} else {
		readAt = readAt.UTC()
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	n, ok := s.items[notificationID]
	if !ok || n.TenantID != tenantID || n.RecipientID != recipientID {
		return false, nil
	}
	if !n.Read {
		t := readAt
		n.Read = true
		n.ReadAt = &t
		if err := s.persistIfConfiguredLocked(); err != nil {
			return false, err
		}
	}
	return true, nil
}

// MarkUnread marks notificationID as unread if and only if it belongs to (tenantID, recipientID).
func (s *MemoryInboxStore) MarkUnread(tenantID, recipientID, notificationID string) (bool, error) {
	tenantID = strings.TrimSpace(tenantID)
	recipientID = strings.TrimSpace(recipientID)
	notificationID = strings.TrimSpace(notificationID)
	if recipientID == "" || notificationID == "" {
		return false, nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	n, ok := s.items[notificationID]
	if !ok || n.TenantID != tenantID || n.RecipientID != recipientID {
		return false, nil
	}
	if n.Read || n.ReadAt != nil {
		n.Read = false
		n.ReadAt = nil
		if err := s.persistIfConfiguredLocked(); err != nil {
			return false, err
		}
	}
	return true, nil
}

// MarkAllRead marks all active unread notifications for (tenantID, recipientID) as read, returning the updated count.
func (s *MemoryInboxStore) MarkAllRead(tenantID, recipientID string, readAt time.Time) (int, error) {
	tenantID = strings.TrimSpace(tenantID)
	recipientID = strings.TrimSpace(recipientID)
	if recipientID == "" {
		return 0, nil
	}
	if readAt.IsZero() {
		readAt = time.Now().UTC()
	} else {
		readAt = readAt.UTC()
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	updated := 0
	for _, id := range s.order {
		n, ok := s.items[id]
		if !ok || n.TenantID != tenantID || n.RecipientID != recipientID {
			continue
		}
		if n.Dismissed || n.Read || isInboxItemExpired(n, readAt) {
			continue
		}
		t := readAt
		n.Read = true
		n.ReadAt = &t
		updated++
	}
	if updated > 0 {
		if err := s.persistIfConfiguredLocked(); err != nil {
			return 0, err
		}
	}
	return updated, nil
}

// Dismiss marks notificationID as dismissed for (tenantID, recipientID).
func (s *MemoryInboxStore) Dismiss(tenantID, recipientID, notificationID string) (bool, error) {
	tenantID = strings.TrimSpace(tenantID)
	recipientID = strings.TrimSpace(recipientID)
	notificationID = strings.TrimSpace(notificationID)
	if recipientID == "" || notificationID == "" {
		return false, nil
	}
	now := time.Now().UTC()

	s.mu.Lock()
	defer s.mu.Unlock()
	n, ok := s.items[notificationID]
	if !ok || n.TenantID != tenantID || n.RecipientID != recipientID {
		return false, nil
	}
	if !n.Dismissed {
		n.Dismissed = true
		n.DismissedAt = &now
		if err := s.persistIfConfiguredLocked(); err != nil {
			return false, err
		}
	}
	return true, nil
}

// PruneExpired removes all notifications whose ExpiresAt timestamp is at or before now.
func (s *MemoryInboxStore) PruneExpired(now time.Time) (int, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	pruned := 0
	writeIdx := 0
	for _, id := range s.order {
		n, ok := s.items[id]
		if !ok {
			continue
		}
		if isInboxItemExpired(n, now) {
			delete(s.items, id)
			pruned++
			continue
		}
		s.order[writeIdx] = id
		writeIdx++
	}
	s.order = s.order[:writeIdx]
	if pruned > 0 {
		if err := s.persistIfConfiguredLocked(); err != nil {
			return pruned, err
		}
	}
	return pruned, nil
}

// Count returns the total number of stored notifications across all recipients.
func (s *MemoryInboxStore) Count() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.items)
}

func (s *MemoryInboxStore) getDetailed(tenantID, recipientID, notificationID string) (Notification, error) {
	tenantID = strings.TrimSpace(tenantID)
	recipientID = strings.TrimSpace(recipientID)
	s.mu.RLock()
	defer s.mu.RUnlock()
	n, ok := s.items[notificationID]
	if !ok {
		return Notification{}, ErrNotFound
	}
	if n.TenantID != tenantID {
		return Notification{}, ErrCrossTenantAccess
	}
	if n.RecipientID != recipientID || recipientID == "" {
		return Notification{}, ErrForbiddenRecipient
	}
	return n.Clone(), nil
}

func (s *MemoryInboxStore) markReadDetailed(tenantID, recipientID, notificationID string, readAt time.Time) (Notification, error) {
	tenantID = strings.TrimSpace(tenantID)
	recipientID = strings.TrimSpace(recipientID)
	if readAt.IsZero() {
		readAt = time.Now().UTC()
	} else {
		readAt = readAt.UTC()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	n, ok := s.items[notificationID]
	if !ok {
		return Notification{}, ErrNotFound
	}
	if n.TenantID != tenantID {
		return Notification{}, ErrCrossTenantAccess
	}
	if n.RecipientID != recipientID || recipientID == "" {
		return Notification{}, ErrForbiddenRecipient
	}
	if !n.Read {
		t := readAt
		n.Read = true
		n.ReadAt = &t
		if err := s.persistIfConfiguredLocked(); err != nil {
			return Notification{}, err
		}
	}
	return n.Clone(), nil
}

// FileInboxStore is a durable, crash-safe JSON InboxStore using write-to-temp-file + fsync +
// atomic os.Rename in the same directory with 0600 permissions.
type FileInboxStore struct {
	filePath string
	mem      *MemoryInboxStore
}

// NewFileInboxStore opens or initializes a durable JSON-backed FileInboxStore at filePath.
func NewFileInboxStore(filePath string, maxItems int) (*FileInboxStore, error) {
	cleaned := strings.TrimSpace(filePath)
	if cleaned == "" {
		return nil, fmt.Errorf("%w: inbox file path cannot be empty", ErrInvalidConfig)
	}
	dir := filepath.Dir(cleaned)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("notify: create inbox directory: %w", err)
	}

	mem := NewMemoryInboxStore(maxItems)
	fs := &FileInboxStore{
		filePath: cleaned,
		mem:      mem,
	}

	if err := fs.loadFromDisk(); err != nil {
		return nil, err
	}
	mem.onMutate = fs.atomicWriteSnapshot
	return fs, nil
}

func (fs *FileInboxStore) loadFromDisk() error {
	raw, err := os.ReadFile(fs.filePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("notify: read inbox file: %w", err)
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil
	}
	var list []*Notification
	if err := json.Unmarshal(raw, &list); err != nil {
		return fmt.Errorf("notify: decode inbox file: %w", err)
	}
	for _, n := range list {
		if n == nil || strings.TrimSpace(n.ID) == "" || strings.TrimSpace(n.RecipientID) == "" {
			continue
		}
		cp := n.Clone()
		cp.ID = strings.TrimSpace(cp.ID)
		cp.TenantID = strings.TrimSpace(cp.TenantID)
		cp.RecipientID = strings.TrimSpace(cp.RecipientID)
		if _, exists := fs.mem.items[cp.ID]; !exists {
			fs.mem.order = append(fs.mem.order, cp.ID)
		}
		fs.mem.items[cp.ID] = &cp
	}
	fs.mem.evictLocked()
	return nil
}

func (fs *FileInboxStore) atomicWriteSnapshot(items map[string]*Notification, order []string) error {
	list := make([]*Notification, 0, len(order))
	for _, id := range order {
		if n, ok := items[id]; ok {
			list = append(list, n)
		}
	}
	encoded, err := json.Marshal(list)
	if err != nil {
		return fmt.Errorf("notify: encode inbox snapshot: %w", err)
	}

	dir := filepath.Dir(fs.filePath)
	base := filepath.Base(fs.filePath)
	tmpFile, err := os.CreateTemp(dir, base+".*.tmp")
	if err != nil {
		return fmt.Errorf("notify: create inbox temp file: %w", err)
	}
	tmpName := tmpFile.Name()
	cleanup := func() {
		_ = tmpFile.Close()
		_ = os.Remove(tmpName)
	}

	if err := tmpFile.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("notify: chmod inbox temp file: %w", err)
	}
	if _, err := tmpFile.Write(encoded); err != nil {
		cleanup()
		return fmt.Errorf("notify: write inbox temp file: %w", err)
	}
	if err := tmpFile.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("notify: fsync inbox temp file: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("notify: close inbox temp file: %w", err)
	}
	if err := os.Rename(tmpName, fs.filePath); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("notify: atomic rename inbox file: %w", err)
	}
	return nil
}

// StoreInbox persists n into the durable file-backed inbox.
func (fs *FileInboxStore) StoreInbox(n Notification) error {
	return fs.mem.StoreInbox(n)
}

// ListInbox returns all active notifications for (tenantID, recipientID), newest first.
func (fs *FileInboxStore) ListInbox(tenantID, recipientID string) ([]Notification, error) {
	return fs.mem.ListInbox(tenantID, recipientID)
}

// ListInboxPage returns a paginated inbox view for (tenantID, recipientID).
func (fs *FileInboxStore) ListInboxPage(tenantID, recipientID string, opts InboxPageOptions) (InboxPage, error) {
	return fs.mem.ListInboxPage(tenantID, recipientID, opts)
}

// UnreadCount returns the active unread count for (tenantID, recipientID).
func (fs *FileInboxStore) UnreadCount(tenantID, recipientID string) (int, error) {
	return fs.mem.UnreadCount(tenantID, recipientID)
}

// MarkRead marks notificationID as read for (tenantID, recipientID) and flushes to disk.
func (fs *FileInboxStore) MarkRead(tenantID, recipientID, notificationID string, readAt time.Time) (bool, error) {
	return fs.mem.MarkRead(tenantID, recipientID, notificationID, readAt)
}

// MarkUnread marks notificationID as unread for (tenantID, recipientID) and flushes to disk.
func (fs *FileInboxStore) MarkUnread(tenantID, recipientID, notificationID string) (bool, error) {
	return fs.mem.MarkUnread(tenantID, recipientID, notificationID)
}

// MarkAllRead marks all active unread notifications for (tenantID, recipientID) as read and flushes to disk.
func (fs *FileInboxStore) MarkAllRead(tenantID, recipientID string, readAt time.Time) (int, error) {
	return fs.mem.MarkAllRead(tenantID, recipientID, readAt)
}

// Dismiss marks notificationID as dismissed for (tenantID, recipientID) and flushes to disk.
func (fs *FileInboxStore) Dismiss(tenantID, recipientID, notificationID string) (bool, error) {
	return fs.mem.Dismiss(tenantID, recipientID, notificationID)
}

// PruneExpired removes expired notifications and flushes to disk.
func (fs *FileInboxStore) PruneExpired(now time.Time) (int, error) {
	return fs.mem.PruneExpired(now)
}

// Count returns total stored notifications.
func (fs *FileInboxStore) Count() int {
	return fs.mem.Count()
}

func (fs *FileInboxStore) getDetailed(tenantID, recipientID, notificationID string) (Notification, error) {
	return fs.mem.getDetailed(tenantID, recipientID, notificationID)
}

func (fs *FileInboxStore) markReadDetailed(tenantID, recipientID, notificationID string, readAt time.Time) (Notification, error) {
	return fs.mem.markReadDetailed(tenantID, recipientID, notificationID, readAt)
}

// ChannelRateLimit configures a per-channel token bucket (RatePerSecond refill rate and Burst capacity).
type ChannelRateLimit struct {
	RatePerSecond float64 `json:"rate_per_second"`
	Burst         int     `json:"burst"`
}

type channelTokenBucket struct {
	rate       float64
	burst      int
	tokens     float64
	lastRefill time.Time
}

func (b *channelTokenBucket) refillLocked(now time.Time) {
	if b.lastRefill.IsZero() {
		b.lastRefill = now
		return
	}
	if now.After(b.lastRefill) {
		if b.rate > 0 {
			elapsed := now.Sub(b.lastRefill).Seconds()
			b.tokens += elapsed * b.rate
			maxTokens := float64(b.burst)
			if b.tokens > maxTokens {
				b.tokens = maxTokens
			}
		}
		b.lastRefill = now
	}
}

// ChannelRateLimiter enforces independent thread-safe token-bucket rate limits per outbound channel.
type ChannelRateLimiter struct {
	mu      sync.Mutex
	buckets map[string]*channelTokenBucket
}

func normalizeLimiterChannel(channel string) string {
	return strings.ToLower(strings.TrimSpace(channel))
}

// NewChannelRateLimiter creates a thread-safe per-channel token-bucket rate limiter.
// Channels without a configured entry in limits are unlimited.
func NewChannelRateLimiter(limits map[string]ChannelRateLimit) *ChannelRateLimiter {
	rl := &ChannelRateLimiter{
		buckets: make(map[string]*channelTokenBucket, len(limits)),
	}
	for ch, lim := range limits {
		rl.SetLimit(ch, lim.RatePerSecond, lim.Burst)
	}
	return rl
}

// SetLimit sets or updates the token-bucket rate limit for channel.
// Passing ratePerSec <= 0 and burst <= 0 removes any rate limit on channel.
func (rl *ChannelRateLimiter) SetLimit(channel string, ratePerSec float64, burst int) {
	if rl == nil {
		return
	}
	key := normalizeLimiterChannel(channel)
	if key == "" {
		return
	}

	rl.mu.Lock()
	defer rl.mu.Unlock()
	if rl.buckets == nil {
		rl.buckets = make(map[string]*channelTokenBucket)
	}
	if ratePerSec <= 0 && burst <= 0 {
		delete(rl.buckets, key)
		return
	}
	if ratePerSec < 0 {
		ratePerSec = 0
	}
	if burst <= 0 {
		burst = 1
	}
	rl.buckets[key] = &channelTokenBucket{
		rate:   ratePerSec,
		burst:  burst,
		tokens: float64(burst),
	}
}

func (rl *ChannelRateLimiter) findBucketLocked(channel string) (*channelTokenBucket, bool) {
	key := normalizeLimiterChannel(channel)
	if key == "" {
		return nil, false
	}
	if b, ok := rl.buckets[key]; ok {
		return b, true
	}
	canon := canonicalChannelKind(key)
	if canon != "other" && canon != key {
		if b, ok := rl.buckets[canon]; ok {
			return b, true
		}
	}
	if canon == "mail" && key == "mail" {
		if b, ok := rl.buckets["email"]; ok {
			return b, true
		}
	}
	return nil, false
}

// LimitFor returns the configured ChannelRateLimit for channel, if any.
func (rl *ChannelRateLimiter) LimitFor(channel string) (ChannelRateLimit, bool) {
	if rl == nil {
		return ChannelRateLimit{}, false
	}
	rl.mu.Lock()
	defer rl.mu.Unlock()
	b, ok := rl.findBucketLocked(channel)
	if !ok {
		return ChannelRateLimit{}, false
	}
	return ChannelRateLimit{RatePerSecond: b.rate, Burst: b.burst}, true
}

// Allow reports whether 1 outbound dispatch on channel is allowed at timestamp now, consuming 1 token if allowed.
func (rl *ChannelRateLimiter) Allow(channel string, now time.Time) bool {
	allowed, _ := rl.Reserve(channel, now)
	return allowed
}

// Reserve attempts to consume 1 token for channel at timestamp now.
// When throttled, Reserve returns (false, retryAfter) where retryAfter is the delay until 1 token refills
// (or 0 if RatePerSecond == 0).
func (rl *ChannelRateLimiter) Reserve(channel string, now time.Time) (bool, time.Duration) {
	if rl == nil {
		return true, 0
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}

	rl.mu.Lock()
	defer rl.mu.Unlock()
	b, ok := rl.findBucketLocked(channel)
	if !ok {
		return true, 0
	}
	b.refillLocked(now)
	if b.tokens >= 1.0 {
		b.tokens -= 1.0
		return true, 0
	}
	if b.rate <= 0 {
		return false, 0
	}
	needed := 1.0 - b.tokens
	waitNs := math.Ceil((needed / b.rate) * float64(time.Second))
	return false, time.Duration(waitNs)
}

// Wait blocks until 1 token is available for channel or ctx is canceled / exceeds its deadline.
func (rl *ChannelRateLimiter) Wait(ctx context.Context, channel string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if rl == nil {
		return nil
	}

	for {
		now := time.Now().UTC()
		allowed, retryAfter := rl.Reserve(channel, now)
		if allowed {
			return nil
		}
		if retryAfter <= 0 {
			return ErrChannelRateLimited
		}
		if dl, hasDeadline := ctx.Deadline(); hasDeadline && time.Now().Add(retryAfter).After(dl) {
			return context.DeadlineExceeded
		}

		timer := time.NewTimer(retryAfter)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}
