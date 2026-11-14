package mail

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/url"
	"strings"
	"sync"
	texttemplate "text/template"
	"unicode"
	"unicode/utf8"
)

const componentFenceInfo = "rawgo-mail-component"

// InferDirection returns DirectionRTL for right-to-left locales (such as Arabic "ar",
// Hebrew "he"/"iw", Persian "fa", Urdu "ur", Pashto "ps", Sindhi "sd", Yiddish "yi")
// and DirectionLTR otherwise.
func InferDirection(locale string) Direction {
	norm := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(locale, "_", "-")))
	if norm == "" {
		return DirectionLTR
	}
	parts := strings.Split(norm, "-")
	primary := parts[0]
	switch primary {
	case "ar", "he", "iw", "fa", "ur", "ps", "sd", "yi", "dv", "ug":
		return DirectionRTL
	}
	for _, sub := range parts[1:] {
		if sub == "arab" || sub == "hebr" || sub == "thaa" {
			return DirectionRTL
		}
	}
	return DirectionLTR
}

func sanitizeLocaleTag(locale string) (string, error) {
	if err := rejectCRLF(locale); err != nil {
		return "", err
	}
	trimmed := strings.TrimSpace(strings.ReplaceAll(locale, "_", "-"))
	if trimmed == "" {
		return "en", nil
	}
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		if !isAlpha && !isDigit && c != '-' {
			return "", fmt.Errorf("%w: invalid locale tag %q", ErrInvalidMessage, locale)
		}
	}
	return trimmed, nil
}

// SanitizeMailURL strips control-character and whitespace obfuscation and allows ONLY
// explicit http://, https://, and mailto: URLs. Unsafe schemes (javascript:, vbscript:,
// data:, file:, protocol-relative //, or unknown schemes) are rejected with ("", false).
func SanitizeMailURL(rawURL string) (string, bool) {
	if rawURL == "" {
		return "", false
	}

	// Strip ASCII control characters, zero-width characters, and surrounding whitespace
	// before inspecting scheme so tricks like "\tJaVaScRiPt:..." or "java\nscript:..." are caught.
	var cleanedBuf strings.Builder
	cleanedBuf.Grow(len(rawURL))
	for _, r := range rawURL {
		if r <= 0x1F || r == 0x7F || unicode.IsControl(r) {
			continue
		}
		switch r {
		case '\u200b', '\u200c', '\u200d', '\ufeff':
			continue
		}
		cleanedBuf.WriteRune(r)
	}
	cleaned := strings.TrimSpace(cleanedBuf.String())
	if cleaned == "" {
		return "", false
	}

	// Also verify HTML-unescaped form does not smuggle a non-whitelisted scheme via entities.
	unescaped := strings.TrimSpace(html.UnescapeString(cleaned))
	lowerUnescaped := strings.ToLower(unescaped)
	if !strings.HasPrefix(lowerUnescaped, "https://") &&
		!strings.HasPrefix(lowerUnescaped, "http://") &&
		!strings.HasPrefix(lowerUnescaped, "mailto:") {
		return "", false
	}

	lowerCleaned := strings.ToLower(cleaned)
	if !strings.HasPrefix(lowerCleaned, "https://") &&
		!strings.HasPrefix(lowerCleaned, "http://") &&
		!strings.HasPrefix(lowerCleaned, "mailto:") {
		return "", false
	}
	if strings.ContainsAny(cleaned, " \t\r\n<>\"'`") {
		return "", false
	}

	parsed, err := url.Parse(cleaned)
	if err != nil {
		return "", false
	}
	scheme := strings.ToLower(parsed.Scheme)
	switch scheme {
	case "http", "https":
		if parsed.Host == "" || parsed.Hostname() == "" {
			return "", false
		}
		if strings.ContainsAny(parsed.Host, " \t\r\n<>\"'\\") {
			return "", false
		}
		parsed.Scheme = scheme
		out := parsed.String()
		if strings.ContainsAny(out, " \t\r\n<>\"'`") {
			return "", false
		}
		return out, true
	case "mailto":
		rest := cleaned[len("mailto:"):]
		if rest == "" {
			return "", false
		}
		addrPart := rest
		queryPart := ""
		if qIdx := strings.IndexByte(rest, '?'); qIdx >= 0 {
			addrPart = rest[:qIdx]
			queryPart = rest[qIdx:]
		}
		cleanAddr, aerr := parseCleanAddr(addrPart)
		if aerr != nil || cleanAddr == "" {
			return "", false
		}
		if strings.ContainsAny(queryPart, " \t\r\n<>\"'`") {
			return "", false
		}
		return "mailto:" + cleanAddr + queryPart, true
	default:
		return "", false
	}
}

func sanitizeHexOrNamedColor(raw, fallback string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return fallback
	}
	if s[0] == '#' {
		if len(s) != 4 && len(s) != 7 && len(s) != 9 {
			return fallback
		}
		for i := 1; i < len(s); i++ {
			c := s[i]
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
				return fallback
			}
		}
		return s
	}
	if len(s) > 20 {
		return fallback
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return fallback
		}
	}
	return s
}

// ============================================================================
// Branded Email Layouts & Reusable Safe Components
// ============================================================================

// ButtonLink records a sanitized CTA button rendered inside a Markdown email so the
// layout can emit a plain-URL subcopy fallback section for restricted email clients.
type ButtonLink struct {
	Label string
	URL   string
}

// MailLayout configures the branded HTML and plain-text wrapper around a Markdown email body.
type MailLayout struct {
	AppName         string
	LogoURL         string
	LogoAlt         string
	BrandURL        string
	AccentColor     string
	FooterText      string
	CompanyAddress  string
	UnsubscribeURL  string
	UnsubscribeText string
	SubcopyTemplate string
	Locale          string
	Direction       Direction
}

// DefaultMailLayout returns an email-client-safe branded MailLayout with inline CSS defaults.
func DefaultMailLayout(appName ...string) MailLayout {
	name := "RawGo"
	if len(appName) > 0 && strings.TrimSpace(appName[0]) != "" {
		name = strings.TrimSpace(appName[0])
	}
	return MailLayout{
		AppName:     name,
		AccentColor: "#2563eb",
		FooterText:  "© " + name + ". All rights reserved.",
		Locale:      "en",
		Direction:   DirectionLTR,
	}
}

type componentPayload struct {
	Kind       string     `json:"kind"`
	Label      string     `json:"label,omitempty"`
	URL        string     `json:"url,omitempty"`
	Variant    string     `json:"variant,omitempty"`
	Content    string     `json:"content,omitempty"`
	Headers    []string   `json:"headers,omitempty"`
	Rows       [][]string `json:"rows,omitempty"`
	Alignments []string   `json:"alignments,omitempty"`
	Code       string     `json:"code,omitempty"`
}

// MailComponent represents a reusable, XSS-safe email component providing both inline-styled
// HTML and plain-text representations, plus a safe directive String() form for embedding
// directly in Markdown templates or documents.
type MailComponent struct {
	kind      string
	html      string
	text      string
	directive string
	label     string
	safeURL   string
}

// MarkdownComponent is an alias for MailComponent.
type MarkdownComponent = MailComponent

// HTML returns the inline-styled, HTML-escaped email markup for this component.
func (c MailComponent) HTML() string { return c.html }

// Text returns the plain-text fallback representation for this component.
func (c MailComponent) Text() string { return c.text }

// String returns a safe fenced directive marker understood by the Markdown email renderer.
func (c MailComponent) String() string { return c.directive }

// Label returns the button label if this component is a button.
func (c MailComponent) Label() string { return c.label }

// SafeURL returns the sanitized URL if this component is a button with an allowed URL.
func (c MailComponent) SafeURL() string { return c.safeURL }

func encodeComponentDirective(p componentPayload) string {
	raw, _ := json.Marshal(p)
	b64 := base64.StdEncoding.EncodeToString(raw)
	return "\n```" + componentFenceInfo + "\n" + b64 + "\n```\n"
}

func buttonVariantColor(variant, accentColor string) string {
	switch strings.ToLower(strings.TrimSpace(variant)) {
	case "success", "green":
		return "#16a34a"
	case "danger", "error", "red":
		return "#dc2626"
	case "secondary", "muted", "gray", "grey":
		return "#4b5563"
	default:
		return sanitizeHexOrNamedColor(accentColor, "#2563eb")
	}
}

func renderButtonWithContext(label, rawURL, variant string, ctx *mdRenderContext) (string, string, string, bool) {
	cleanLabel := strings.TrimSpace(label)
	if cleanLabel == "" {
		cleanLabel = "Open Link"
	}
	escLabel := html.EscapeString(cleanLabel)
	safeURL, ok := SanitizeMailURL(rawURL)
	align := "left"
	if ctx != nil && ctx.dir == DirectionRTL {
		align = "right"
	}
	accent := "#2563eb"
	if ctx != nil && ctx.accentColor != "" {
		accent = ctx.accentColor
	}
	bgColor := buttonVariantColor(variant, accent)

	if !ok {
		// Unsafe or malformed URL: emit neutral non-clickable label without href or unsafe URL!
		htmlOut := fmt.Sprintf(
			`<table role="presentation" class="mail-button mail-button-disabled" cellpadding="0" cellspacing="0" border="0" align="%s" style="margin:20px 0;"><tr><td align="center" style="border-radius:6px;background-color:#e5e7eb;padding:12px 24px;font-size:15px;font-weight:600;color:#4b5563;"><span>%s</span></td></tr></table><div style="clear:both;"></div>`,
			align, escLabel,
		)
		return htmlOut, cleanLabel, "", false
	}

	if ctx != nil {
		ctx.buttons = append(ctx.buttons, ButtonLink{Label: cleanLabel, URL: safeURL})
	}
	escURL := html.EscapeString(safeURL)
	htmlOut := fmt.Sprintf(
		`<table role="presentation" class="mail-button" width="100%%" cellpadding="0" cellspacing="0" border="0" style="margin:24px 0;"><tr><td align="%s"><table role="presentation" cellpadding="0" cellspacing="0" border="0"><tr><td align="center" bgcolor="%s" style="border-radius:6px;background-color:%s;"><a href="%s" target="_blank" rel="noopener noreferrer" style="display:inline-block;padding:12px 24px;font-size:15px;font-weight:600;color:#ffffff;text-decoration:none;border-radius:6px;">%s</a></td></tr></table></td></tr></table>`,
		align, bgColor, bgColor, escURL, escLabel,
	)
	textOut := cleanLabel
	if cleanLabel != safeURL {
		textOut = fmt.Sprintf("%s (%s)", cleanLabel, safeURL)
	}
	return htmlOut, textOut, safeURL, true
}

// RenderButton creates a safe CTA button component. The URL is validated via SanitizeMailURL;
// disallowed schemes (e.g., javascript:, data:, vbscript:) never produce an href or plain-text URL.
// When rendered inside a MailLayout, valid CTA buttons automatically populate the subcopy fallback URL section.
func RenderButton(label, url string, variant ...string) MailComponent {
	v := ""
	if len(variant) > 0 {
		v = variant[0]
	}
	ctx := &mdRenderContext{dir: DirectionLTR, accentColor: "#2563eb"}
	htmlOut, textOut, safeURL, _ := renderButtonWithContext(label, url, v, ctx)
	return MailComponent{
		kind:    "button",
		html:    htmlOut,
		text:    textOut,
		label:   strings.TrimSpace(label),
		safeURL: safeURL,
		directive: encodeComponentDirective(componentPayload{
			Kind:    "button",
			Label:   label,
			URL:     url,
			Variant: v,
		}),
	}
}

func renderPanelWithContext(markdownContent string, ctx *mdRenderContext) (string, string) {
	innerCtx := &mdRenderContext{
		dir:         DirectionLTR,
		accentColor: "#2563eb",
	}
	if ctx != nil {
		innerCtx.dir = ctx.dir
		innerCtx.accentColor = ctx.accentColor
		innerCtx.depth = ctx.depth + 1
	}
	var innerHTML, innerText string
	if innerCtx.depth <= 4 {
		innerHTML, innerText = renderMarkdownBlocks(markdownContent, innerCtx)
		if ctx != nil && len(innerCtx.buttons) > 0 {
			ctx.buttons = append(ctx.buttons, innerCtx.buttons...)
		}
	} else {
		innerHTML = "<p style=\"margin:0;\">" + html.EscapeString(markdownContent) + "</p>"
		innerText = strings.TrimSpace(markdownContent)
	}

	borderSide := "border-left"
	textAlign := "left"
	if innerCtx.dir == DirectionRTL {
		borderSide = "border-right"
		textAlign = "right"
	}
	accent := sanitizeHexOrNamedColor(innerCtx.accentColor, "#2563eb")
	htmlOut := fmt.Sprintf(
		`<table role="presentation" class="mail-panel" width="100%%" cellpadding="0" cellspacing="0" border="0" style="margin:16px 0;background-color:#eff6ff;%s:4px solid %s;border-radius:6px;"><tr><td style="padding:16px;color:#1e293b;font-size:14px;line-height:1.6;text-align:%s;">%s</td></tr></table>`,
		borderSide, accent, textAlign, innerHTML,
	)

	lines := strings.Split(strings.TrimSpace(innerText), "\n")
	var txtBuf strings.Builder
	txtBuf.WriteString("+------------------------------------------------------------\n")
	for _, l := range lines {
		txtBuf.WriteString("| ")
		txtBuf.WriteString(l)
		txtBuf.WriteByte('\n')
	}
	txtBuf.WriteString("+------------------------------------------------------------")
	return htmlOut, txtBuf.String()
}

// RenderPanel creates a highlighted callout panel rendered as an inline-styled HTML table
// and a bordered plain-text callout block.
func RenderPanel(markdownContent string) MailComponent {
	ctx := &mdRenderContext{dir: DirectionLTR, accentColor: "#2563eb"}
	htmlOut, textOut := renderPanelWithContext(markdownContent, ctx)
	return MailComponent{
		kind: "panel",
		html: htmlOut,
		text: textOut,
		directive: encodeComponentDirective(componentPayload{
			Kind:    "panel",
			Content: markdownContent,
		}),
	}
}

func normalizeColumnAlignment(align string, dir Direction) string {
	switch strings.ToLower(strings.TrimSpace(align)) {
	case "center", "middle":
		return "center"
	case "right", "end":
		return "right"
	case "left", "start":
		return "left"
	default:
		if dir == DirectionRTL {
			return "right"
		}
		return "left"
	}
}

func padPlainCell(s string, width int, align string) string {
	runeLen := utf8.RuneCountInString(s)
	if runeLen >= width {
		return s
	}
	pad := width - runeLen
	switch align {
	case "right":
		return strings.Repeat(" ", pad) + s
	case "center":
		left := pad / 2
		right := pad - left
		return strings.Repeat(" ", left) + s + strings.Repeat(" ", right)
	default:
		return s + strings.Repeat(" ", pad)
	}
}

func renderTableInternal(headers []string, rows [][]string, alignments []string, parseCellsMarkdown bool, ctx *mdRenderContext) (string, string) {
	dir := DirectionLTR
	if ctx != nil && ctx.dir == DirectionRTL {
		dir = DirectionRTL
	}
	colCount := len(headers)
	for _, r := range rows {
		if len(r) > colCount {
			colCount = len(r)
		}
	}
	if colCount == 0 {
		return "", ""
	}

	colAligns := make([]string, colCount)
	for c := 0; c < colCount; c++ {
		rawAlign := ""
		if c < len(alignments) {
			rawAlign = alignments[c]
		}
		colAligns[c] = normalizeColumnAlignment(rawAlign, dir)
	}

	htmlHeaders := make([]string, colCount)
	txtHeaders := make([]string, colCount)
	colWidths := make([]int, colCount)

	for c := 0; c < colCount; c++ {
		raw := ""
		if c < len(headers) {
			raw = strings.TrimSpace(headers[c])
		}
		if parseCellsMarkdown {
			hh, tt := renderInlineMarkdown(raw, ctx, true)
			htmlHeaders[c] = hh
			txtHeaders[c] = tt
		} else {
			htmlHeaders[c] = html.EscapeString(raw)
			txtHeaders[c] = raw
		}
		if w := utf8.RuneCountInString(txtHeaders[c]); w > colWidths[c] {
			colWidths[c] = w
		}
		if colWidths[c] < 3 {
			colWidths[c] = 3
		}
	}

	htmlRows := make([][]string, len(rows))
	txtRows := make([][]string, len(rows))
	for rIdx, r := range rows {
		htmlRows[rIdx] = make([]string, colCount)
		txtRows[rIdx] = make([]string, colCount)
		for c := 0; c < colCount; c++ {
			raw := ""
			if c < len(r) {
				raw = strings.TrimSpace(r[c])
			}
			if parseCellsMarkdown {
				hh, tt := renderInlineMarkdown(raw, ctx, true)
				htmlRows[rIdx][c] = hh
				txtRows[rIdx][c] = tt
			} else {
				htmlRows[rIdx][c] = html.EscapeString(raw)
				txtRows[rIdx][c] = raw
			}
			if w := utf8.RuneCountInString(txtRows[rIdx][c]); w > colWidths[c] {
				colWidths[c] = w
			}
		}
	}

	var hBuf strings.Builder
	hBuf.WriteString(`<table class="mail-table" width="100%" cellpadding="0" cellspacing="0" border="0" style="width:100%;border-collapse:collapse;margin:16px 0;font-size:14px;">`)
	if len(headers) > 0 {
		hBuf.WriteString("<thead><tr>")
		for c := 0; c < colCount; c++ {
			al := colAligns[c]
			fmt.Fprintf(&hBuf, `<th align=%q style="text-align:%s;padding:10px 12px;border-bottom:2px solid #d1d5db;background-color:#f9fafb;color:#111827;font-weight:600;">%s</th>`, al, al, htmlHeaders[c])
		}
		hBuf.WriteString("</tr></thead>")
	}
	hBuf.WriteString("<tbody>")
	for _, r := range htmlRows {
		hBuf.WriteString("<tr>")
		for c := 0; c < colCount; c++ {
			al := colAligns[c]
			fmt.Fprintf(&hBuf, `<td align=%q style="text-align:%s;padding:10px 12px;border-bottom:1px solid #e5e7eb;color:#374151;">%s</td>`, al, al, r[c])
		}
		hBuf.WriteString("</tr>")
	}
	hBuf.WriteString("</tbody></table>")

	var tBuf strings.Builder
	if len(headers) > 0 {
		tBuf.WriteString("|")
		for c := 0; c < colCount; c++ {
			tBuf.WriteByte(' ')
			tBuf.WriteString(padPlainCell(txtHeaders[c], colWidths[c], colAligns[c]))
			tBuf.WriteString(" |")
		}
		tBuf.WriteByte('\n')
		tBuf.WriteString("|")
		for c := 0; c < colCount; c++ {
			tBuf.WriteByte(' ')
			switch colAligns[c] {
			case "center":
				tBuf.WriteByte(':')
				tBuf.WriteString(strings.Repeat("-", maxInt(1, colWidths[c]-2)))
				tBuf.WriteByte(':')
			case "right":
				tBuf.WriteString(strings.Repeat("-", maxInt(1, colWidths[c]-1)))
				tBuf.WriteByte(':')
			default:
				tBuf.WriteString(strings.Repeat("-", colWidths[c]))
			}
			tBuf.WriteString(" |")
		}
		if len(txtRows) > 0 {
			tBuf.WriteByte('\n')
		}
	}
	for rIdx, r := range txtRows {
		tBuf.WriteString("|")
		for c := 0; c < colCount; c++ {
			tBuf.WriteByte(' ')
			tBuf.WriteString(padPlainCell(r[c], colWidths[c], colAligns[c]))
			tBuf.WriteString(" |")
		}
		if rIdx+1 < len(txtRows) {
			tBuf.WriteByte('\n')
		}
	}

	return hBuf.String(), tBuf.String()
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// RenderTable creates a safe, HTML-escaped data table with inline styles and an aligned
// ASCII plain-text representation.
func RenderTable(headers []string, rows [][]string, alignments ...string) MailComponent {
	ctx := &mdRenderContext{dir: DirectionLTR, accentColor: "#2563eb"}
	htmlOut, textOut := renderTableInternal(headers, rows, alignments, false, ctx)
	return MailComponent{
		kind: "table",
		html: htmlOut,
		text: textOut,
		directive: encodeComponentDirective(componentPayload{
			Kind:       "table",
			Headers:    headers,
			Rows:       rows,
			Alignments: alignments,
		}),
	}
}

func renderCodeBoxWithContext(code string, ctx *mdRenderContext) (string, string) {
	trimmed := strings.TrimRight(code, "\r\n")
	escCode := html.EscapeString(trimmed)
	textAlign := "left"
	if ctx != nil && ctx.dir == DirectionRTL {
		// Code blocks remain LTR visually for code/tokens while respecting container flow
		textAlign = "left"
	}
	htmlOut := fmt.Sprintf(
		`<table role="presentation" class="mail-codebox" width="100%%" cellpadding="0" cellspacing="0" border="0" style="margin:16px 0;background-color:#111827;border-radius:6px;"><tr><td dir="ltr" style="padding:16px;text-align:%s;font-family:ui-monospace,SFMono-Regular,Menlo,Monaco,Consolas,monospace;font-size:15px;line-height:1.5;color:#f9fafb;"><code style="font-family:inherit;color:inherit;white-space:pre-wrap;">%s</code></td></tr></table>`,
		textAlign, escCode,
	)
	textOut := "```\n" + trimmed + "\n```"
	return htmlOut, textOut
}

// RenderCodeBox creates a monospace styled block (ideal for OTPs, verification pins, recovery
// codes, or CLI snippets) with strict HTML escaping and a fenced plain-text block.
func RenderCodeBox(code string) MailComponent {
	ctx := &mdRenderContext{dir: DirectionLTR, accentColor: "#2563eb"}
	htmlOut, textOut := renderCodeBoxWithContext(code, ctx)
	return MailComponent{
		kind: "codebox",
		html: htmlOut,
		text: textOut,
		directive: encodeComponentDirective(componentPayload{
			Kind: "codebox",
			Code: code,
		}),
	}
}

// ============================================================================
// Self-Contained Safe Markdown-to-HTML + Markdown-to-PlainText Engine
// ============================================================================

type mdRenderContext struct {
	dir         Direction
	accentColor string
	buttons     []ButtonLink
	depth       int
}

// RenderedMarkdown holds the dual HTML + PlainText outputs and metadata produced by RenderMarkdownLayout.
type RenderedMarkdown struct {
	HTMLBody    string
	TextBody    string
	Locale      string
	Direction   Direction
	ButtonLinks []ButtonLink
}

// RenderMarkdownFragment converts Markdown into an XSS-safe HTML fragment and a clean PlainText
// representation without wrapping in an outer `<html>` layout document.
func RenderMarkdownFragment(markdown string) (string, string) {
	ctx := &mdRenderContext{dir: DirectionLTR, accentColor: "#2563eb"}
	return renderMarkdownBlocks(markdown, ctx)
}

// RenderMarkdownLayout renders markdown inside layout, producing a complete branded HTML document
// (`<!DOCTYPE html><html lang="..." dir="ltr|rtl">...`) and a companion PlainText body with
// automatic subcopy URL fallbacks for any rendered CTA buttons.
func RenderMarkdownLayout(markdown string, layout MailLayout) RenderedMarkdown {
	cleanLocale, err := sanitizeLocaleTag(layout.Locale)
	if err != nil || cleanLocale == "" {
		cleanLocale = "en"
	}
	dir := layout.Direction
	if dir != DirectionLTR && dir != DirectionRTL {
		dir = InferDirection(cleanLocale)
	}
	accent := sanitizeHexOrNamedColor(layout.AccentColor, "#2563eb")
	appName := strings.TrimSpace(layout.AppName)
	if appName == "" {
		appName = "RawGo"
	}

	ctx := &mdRenderContext{
		dir:         dir,
		accentColor: accent,
	}
	bodyHTML, bodyText := renderMarkdownBlocks(markdown, ctx)

	textAlign := "left"
	if dir == DirectionRTL {
		textAlign = "right"
	}

	var h strings.Builder
	h.WriteString("<!DOCTYPE html>")
	fmt.Fprintf(&h, `<html lang=%q dir=%q>`, cleanLocale, string(dir))
	h.WriteString(`<head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1.0"></head>`)
	fmt.Fprintf(&h, `<body dir=%q style="margin:0;padding:0;background-color:#f4f5f7;color:#1f2937;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,Helvetica,Arial,sans-serif;text-align:%s;direction:%s;">`, string(dir), textAlign, string(dir))
	fmt.Fprintf(&h, `<table role="presentation" width="100%%" cellpadding="0" cellspacing="0" border="0" dir=%q style="background-color:#f4f5f7;width:100%%;padding:24px 0;"><tr><td align="center">`, string(dir))
	h.WriteString(`<table role="presentation" width="600" cellpadding="0" cellspacing="0" border="0" style="max-width:600px;width:100%;margin:0 auto;">`)

	// Branded Header
	h.WriteString(`<tr><td align="center" style="padding:20px 24px;">`)
	logoSafe, hasLogo := SanitizeMailURL(layout.LogoURL)
	if hasLogo && strings.HasPrefix(strings.ToLower(logoSafe), "mailto:") {
		hasLogo = false
	}
	brandSafe, hasBrandURL := SanitizeMailURL(layout.BrandURL)
	logoAlt := strings.TrimSpace(layout.LogoAlt)
	if logoAlt == "" {
		logoAlt = appName
	}
	var headerInner strings.Builder
	if hasLogo {
		fmt.Fprintf(&headerInner, `<img src=%q alt=%q style="max-height:42px;border:0;display:block;margin:0 auto 6px auto;">`, html.EscapeString(logoSafe), html.EscapeString(logoAlt))
	}
	fmt.Fprintf(&headerInner, `<span style="font-size:20px;font-weight:700;color:#111827;text-decoration:none;">%s</span>`, html.EscapeString(appName))
	if hasBrandURL {
		fmt.Fprintf(&h, `<a href=%q target="_blank" rel="noopener noreferrer" style="text-decoration:none;color:#111827;">%s</a>`, html.EscapeString(brandSafe), headerInner.String())
	} else {
		h.WriteString(headerInner.String())
	}
	h.WriteString(`</td></tr>`)

	// Main Body Card + Optional Subcopy Fallback URL Section
	fmt.Fprintf(&h, `<tr><td style="background-color:#ffffff;border:1px solid #e5e7eb;border-radius:8px;padding:32px;text-align:%s;direction:%s;">`, textAlign, string(dir))
	h.WriteString(bodyHTML)

	var subcopyTextLines []string
	if len(ctx.buttons) > 0 {
		h.WriteString(`<table role="presentation" class="mail-subcopy" width="100%" cellpadding="0" cellspacing="0" border="0" style="margin-top:28px;padding-top:20px;border-top:1px solid #e5e7eb;">`)
		for _, btn := range ctx.buttons {
			escLabel := html.EscapeString(btn.Label)
			escURL := html.EscapeString(btn.URL)
			var subHTML, subTxt string
			if strings.TrimSpace(layout.SubcopyTemplate) != "" {
				subTxt = strings.ReplaceAll(layout.SubcopyTemplate, "{label}", btn.Label)
				subTxt = strings.ReplaceAll(subTxt, "{url}", btn.URL)
				subHTML = html.EscapeString(strings.ReplaceAll(layout.SubcopyTemplate, "{label}", btn.Label))
				subHTML = strings.ReplaceAll(subHTML, html.EscapeString("{url}"), fmt.Sprintf(`<a href=%q style="color:%s;word-break:break-all;">%s</a>`, escURL, accent, escURL))
			} else {
				subTxt = fmt.Sprintf("If you're having trouble clicking the %q button, copy and paste the URL below into your web browser: %s", btn.Label, btn.URL)
				subHTML = fmt.Sprintf(`If you're having trouble clicking the "%s" button, copy and paste the URL below into your web browser: <a href=%q style="color:%s;word-break:break-all;">%s</a>`, escLabel, escURL, accent, escURL)
			}
			subcopyTextLines = append(subcopyTextLines, subTxt)
			fmt.Fprintf(&h, `<tr><td style="padding-top:8px;font-size:12px;line-height:1.5;color:#6b7280;text-align:%s;">%s</td></tr>`, textAlign, subHTML)
		}
		h.WriteString(`</table>`)
	}
	h.WriteString(`</td></tr>`)

	// Footer
	footerNotice := strings.TrimSpace(layout.FooterText)
	if footerNotice == "" {
		footerNotice = "© " + appName + ". All rights reserved."
	}
	unsubSafe, hasUnsub := SanitizeMailURL(layout.UnsubscribeURL)
	unsubLabel := strings.TrimSpace(layout.UnsubscribeText)
	if unsubLabel == "" {
		unsubLabel = "Unsubscribe"
	}

	h.WriteString(`<tr><td align="center" style="padding:24px;font-size:12px;line-height:1.6;color:#6b7280;text-align:center;">`)
	fmt.Fprintf(&h, `<p style="margin:0 0 6px 0;">%s</p>`, html.EscapeString(footerNotice))
	if addr := strings.TrimSpace(layout.CompanyAddress); addr != "" {
		fmt.Fprintf(&h, `<p style="margin:0 0 6px 0;">%s</p>`, html.EscapeString(addr))
	}
	if hasUnsub {
		fmt.Fprintf(&h, `<p style="margin:0;"><a href=%q style="color:#6b7280;text-decoration:underline;">%s</a></p>`, html.EscapeString(unsubSafe), html.EscapeString(unsubLabel))
	}
	h.WriteString(`</td></tr>`)

	h.WriteString(`</table></td></tr></table></body></html>`)

	// Compose PlainText Document
	var t strings.Builder
	t.WriteString(appName)
	t.WriteString("\n")
	t.WriteString(strings.Repeat("=", minInt(len(appName), 60)))
	t.WriteString("\n\n")
	if strings.TrimSpace(bodyText) != "" {
		t.WriteString(strings.TrimSpace(bodyText))
		t.WriteString("\n")
	}
	if len(subcopyTextLines) > 0 {
		t.WriteString("\n---\n")
		for _, line := range subcopyTextLines {
			t.WriteString(line)
			t.WriteString("\n")
		}
	}
	t.WriteString("\n---\n")
	t.WriteString(footerNotice)
	if addr := strings.TrimSpace(layout.CompanyAddress); addr != "" {
		t.WriteString("\n")
		t.WriteString(addr)
	}
	if hasUnsub {
		t.WriteString("\n")
		fmt.Fprintf(&t, "%s (%s)", unsubLabel, unsubSafe)
	}

	return RenderedMarkdown{
		HTMLBody:    h.String(),
		TextBody:    strings.TrimSpace(t.String()),
		Locale:      cleanLocale,
		Direction:   dir,
		ButtonLinks: append([]ButtonLink(nil), ctx.buttons...),
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// ComposeMarkdownMessage renders markdown within layout (or DefaultMailLayout if nil) and
// populates base with both HTMLBody and TextBody (emitting multipart/alternative on MIME build)
// plus Locale, Direction, and Content-Language header.
func ComposeMarkdownMessage(base Message, markdown string, layout *MailLayout) (Message, error) {
	lay := DefaultMailLayout()
	if layout != nil {
		lay = *layout
	}
	if base.Locale != "" && lay.Locale == "" {
		lay.Locale = base.Locale
	}
	cleanLocale, err := sanitizeLocaleTag(lay.Locale)
	if err != nil {
		return Message{}, err
	}
	lay.Locale = cleanLocale
	res := RenderMarkdownLayout(markdown, lay)
	out := base
	out.HTMLBody = res.HTMLBody
	out.TextBody = res.TextBody
	out.Locale = res.Locale
	out.Direction = res.Direction
	if out.Headers == nil {
		out.Headers = make(map[string]string)
	} else {
		hdrCopy := make(map[string]string, len(out.Headers)+1)
		for k, v := range out.Headers {
			hdrCopy[k] = v
		}
		out.Headers = hdrCopy
	}
	out.Headers["Content-Language"] = res.Locale
	if out.UnsubscribeURL == "" && lay.UnsubscribeURL != "" {
		if safeUnsub, ok := SanitizeMailURL(lay.UnsubscribeURL); ok {
			out.UnsubscribeURL = safeUnsub
		}
	}
	return out, nil
}

// ============================================================================
// Block & Inline Markdown Parser
// ============================================================================

func renderMarkdownBlocks(markdown string, ctx *mdRenderContext) (string, string) {
	normalized := strings.ReplaceAll(strings.ReplaceAll(markdown, "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(normalized, "\n")

	var htmlBlocks []string
	var textBlocks []string

	textAlign := "left"
	if ctx != nil && ctx.dir == DirectionRTL {
		textAlign = "right"
	}

	i := 0
	for i < len(lines) {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			i++
			continue
		}

		// 1. Fenced code block or embedded MailComponent block
		if fenceChar, fenceLen, info, ok := parseFenceStart(line); ok {
			i++
			var codeLines []string
			for i < len(lines) {
				if isFenceClose(lines[i], fenceChar, fenceLen) {
					i++
					break
				}
				codeLines = append(codeLines, lines[i])
				i++
			}
			rawInner := strings.Join(codeLines, "\n")
			if info == componentFenceInfo {
				if hComp, tComp, compOK := decodeAndRenderComponent(strings.TrimSpace(rawInner), ctx); compOK {
					htmlBlocks = append(htmlBlocks, hComp)
					textBlocks = append(textBlocks, tComp)
					continue
				}
			}
			escCode := html.EscapeString(rawInner)
			hBlock := fmt.Sprintf(
				`<pre dir="ltr" style="margin:16px 0;padding:14px 16px;background-color:#111827;color:#f9fafb;border-radius:6px;overflow-x:auto;text-align:left;font-family:ui-monospace,SFMono-Regular,Menlo,Monaco,Consolas,monospace;font-size:13px;line-height:1.5;"><code style="font-family:inherit;color:inherit;">%s</code></pre>`,
				escCode,
			)
			tBlock := "```\n" + rawInner + "\n```"
			htmlBlocks = append(htmlBlocks, hBlock)
			textBlocks = append(textBlocks, tBlock)
			continue
		}

		// 2. Horizontal rule (---, ***, ___)
		if isHorizontalRule(trimmed) {
			htmlBlocks = append(htmlBlocks, `<hr style="border:none;border-top:1px solid #e5e7eb;margin:24px 0;">`)
			textBlocks = append(textBlocks, "----------------------------------------")
			i++
			continue
		}

		// 3. ATX Heading (# .. ######)
		if level, headingContent, ok := parseATXHeading(line); ok {
			inHTML, inText := renderInlineMarkdown(headingContent, ctx, true)
			fontSize := headingFontSize(level)
			hBlock := fmt.Sprintf(
				`<h%d style="margin:0 0 14px 0;font-size:%s;line-height:1.3;font-weight:700;color:#111827;text-align:%s;">%s</h%d>`,
				level, fontSize, textAlign, inHTML, level,
			)
			htmlBlocks = append(htmlBlocks, hBlock)
			textBlocks = append(textBlocks, inText)
			i++
			continue
		}

		// 4. Blockquote (>)
		if quoteLine, ok := stripBlockquotePrefix(line); ok {
			var qLines []string
			qLines = append(qLines, quoteLine)
			i++
			for i < len(lines) {
				if ql, qok := stripBlockquotePrefix(lines[i]); qok {
					qLines = append(qLines, ql)
					i++
				} else {
					break
				}
			}
			qJoined := strings.Join(qLines, "\n")
			var qHTML, qText string
			if ctx != nil && ctx.depth < 4 {
				subCtx := &mdRenderContext{
					dir:         ctx.dir,
					accentColor: ctx.accentColor,
					depth:       ctx.depth + 1,
				}
				qHTML, qText = renderMarkdownBlocks(qJoined, subCtx)
				ctx.buttons = append(ctx.buttons, subCtx.buttons...)
			} else {
				qHTML, qText = renderInlineMarkdown(qJoined, ctx, true)
			}
			borderProp := "border-left"
			if ctx != nil && ctx.dir == DirectionRTL {
				borderProp = "border-right"
			}
			hBlock := fmt.Sprintf(
				`<blockquote style="margin:16px 0;padding:10px 16px;%s:4px solid #d1d5db;background-color:#f9fafb;color:#4b5563;text-align:%s;">%s</blockquote>`,
				borderProp, textAlign, qHTML,
			)
			var qTxtPrefixed []string
			for _, l := range strings.Split(strings.TrimSpace(qText), "\n") {
				if l == "" {
					qTxtPrefixed = append(qTxtPrefixed, ">")
				} else {
					qTxtPrefixed = append(qTxtPrefixed, "> "+l)
				}
			}
			htmlBlocks = append(htmlBlocks, hBlock)
			textBlocks = append(textBlocks, strings.Join(qTxtPrefixed, "\n"))
			continue
		}

		// 5. Pipe Table
		if i+1 < len(lines) && strings.Contains(line, "|") {
			if aligns, isTbl := parseTableDelimiterRow(lines[i+1]); isTbl {
				headers := splitPipeRow(line)
				if len(headers) > 0 {
					i += 2
					var rows [][]string
					for i < len(lines) {
						rowTrim := strings.TrimSpace(lines[i])
						if rowTrim == "" || !strings.Contains(rowTrim, "|") {
							break
						}
						if _, _, _, isFence := parseFenceStart(lines[i]); isFence {
							break
						}
						rows = append(rows, splitPipeRow(lines[i]))
						i++
					}
					hTbl, tTbl := renderTableInternal(headers, rows, aligns, true, ctx)
					htmlBlocks = append(htmlBlocks, hTbl)
					textBlocks = append(textBlocks, tTbl)
					continue
				}
			}
		}

		// 6. Unordered or Ordered List
		if ordered, _, ok := parseListItem(line); ok {
			var itemsHTML []string
			var itemsText []string
			idx := 1
			for i < len(lines) {
				isOrd, content, itemOK := parseListItem(lines[i])
				if !itemOK || isOrd != ordered {
					break
				}
				i++
				// Collect indented continuation lines belonging to this list item
				var cont []string
				cont = append(cont, content)
				for i < len(lines) {
					nextLine := lines[i]
					if strings.TrimSpace(nextLine) == "" {
						break
					}
					if _, _, nextIsList := parseListItem(nextLine); nextIsList {
						break
					}
					if strings.HasPrefix(nextLine, "  ") || strings.HasPrefix(nextLine, "\t") {
						cont = append(cont, strings.TrimSpace(nextLine))
						i++
					} else {
						break
					}
				}
				ih, it := renderInlineMarkdown(strings.Join(cont, " "), ctx, true)
				itemsHTML = append(itemsHTML, fmt.Sprintf(`<li style="margin:6px 0;line-height:1.6;">%s</li>`, ih))
				if ordered {
					itemsText = append(itemsText, fmt.Sprintf("  %d. %s", idx, it))
				} else {
					itemsText = append(itemsText, fmt.Sprintf("  * %s", it))
				}
				idx++
			}
			padProp := "padding-left"
			if ctx != nil && ctx.dir == DirectionRTL {
				padProp = "padding-right"
			}
			tag := "ul"
			if ordered {
				tag = "ol"
			}
			hList := fmt.Sprintf(`<%s style="margin:16px 0;%s:24px;text-align:%s;">%s</%s>`, tag, padProp, textAlign, strings.Join(itemsHTML, ""), tag)
			htmlBlocks = append(htmlBlocks, hList)
			textBlocks = append(textBlocks, strings.Join(itemsText, "\n"))
			continue
		}

		// 7. Paragraph
		var paraLines []string
		for i < len(lines) {
			cur := lines[i]
			curTrim := strings.TrimSpace(cur)
			if curTrim == "" {
				break
			}
			if len(paraLines) > 0 {
				if _, _, _, isF := parseFenceStart(cur); isF {
					break
				}
				if isHorizontalRule(curTrim) {
					break
				}
				if _, _, isH := parseATXHeading(cur); isH {
					break
				}
				if _, isQ := stripBlockquotePrefix(cur); isQ {
					break
				}
				if _, _, isL := parseListItem(cur); isL {
					break
				}
				if i+1 < len(lines) && strings.Contains(cur, "|") {
					if _, isT := parseTableDelimiterRow(lines[i+1]); isT {
						break
					}
				}
			}
			paraLines = append(paraLines, strings.TrimSpace(cur))
			i++
		}
		inHTML, inText := renderInlineMarkdown(strings.Join(paraLines, " "), ctx, true)
		pHTML := fmt.Sprintf(`<p style="margin:0 0 16px 0;line-height:1.6;color:#1f2937;text-align:%s;">%s</p>`, textAlign, inHTML)
		htmlBlocks = append(htmlBlocks, pHTML)
		textBlocks = append(textBlocks, inText)
	}

	return strings.Join(htmlBlocks, "\n"), strings.Join(textBlocks, "\n\n")
}

func decodeAndRenderComponent(b64 string, ctx *mdRenderContext) (string, string, bool) {
	raw, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(strings.ReplaceAll(b64, "\n", ""), " ", ""))
	if err != nil {
		return "", "", false
	}
	var p componentPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return "", "", false
	}
	switch p.Kind {
	case "button":
		h, t, _, _ := renderButtonWithContext(p.Label, p.URL, p.Variant, ctx)
		return h, t, true
	case "panel":
		h, t := renderPanelWithContext(p.Content, ctx)
		return h, t, true
	case "table":
		h, t := renderTableInternal(p.Headers, p.Rows, p.Alignments, false, ctx)
		return h, t, true
	case "codebox":
		h, t := renderCodeBoxWithContext(p.Code, ctx)
		return h, t, true
	default:
		return "", "", false
	}
}

func parseFenceStart(line string) (byte, int, string, bool) {
	s := strings.TrimLeft(line, " \t")
	if len(s) < 3 {
		return 0, 0, "", false
	}
	ch := s[0]
	if ch != '`' && ch != '~' {
		return 0, 0, "", false
	}
	count := 0
	for count < len(s) && s[count] == ch {
		count++
	}
	if count < 3 {
		return 0, 0, "", false
	}
	info := strings.TrimSpace(s[count:])
	if ch == '`' && strings.ContainsRune(info, '`') {
		return 0, 0, "", false
	}
	return ch, count, info, true
}

func isFenceClose(line string, ch byte, minLen int) bool {
	s := strings.TrimSpace(line)
	if len(s) < minLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] != ch {
			return false
		}
	}
	return true
}

func isHorizontalRule(trimmed string) bool {
	if len(trimmed) < 3 {
		return false
	}
	var marker byte
	count := 0
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if c == ' ' || c == '\t' {
			continue
		}
		if c != '-' && c != '*' && c != '_' {
			return false
		}
		if marker == 0 {
			marker = c
		} else if c != marker {
			return false
		}
		count++
	}
	return count >= 3
}

func parseATXHeading(line string) (int, string, bool) {
	s := strings.TrimLeft(line, " ")
	if len(s) == 0 || s[0] != '#' {
		return 0, "", false
	}
	level := 0
	for level < len(s) && s[level] == '#' {
		level++
	}
	if level > 6 {
		return 0, "", false
	}
	if level < len(s) && s[level] != ' ' && s[level] != '\t' {
		return 0, "", false
	}
	content := strings.TrimSpace(s[level:])
	content = strings.TrimRight(content, "#")
	content = strings.TrimSpace(content)
	return level, content, true
}

func headingFontSize(level int) string {
	switch level {
	case 1:
		return "24px"
	case 2:
		return "20px"
	case 3:
		return "18px"
	case 4:
		return "16px"
	case 5:
		return "14px"
	default:
		return "13px"
	}
}

func stripBlockquotePrefix(line string) (string, bool) {
	s := strings.TrimLeft(line, " ")
	if len(line)-len(s) > 3 || len(s) == 0 || s[0] != '>' {
		return "", false
	}
	rest := s[1:]
	if strings.HasPrefix(rest, " ") {
		rest = rest[1:]
	}
	return rest, true
}

func parseTableDelimiterRow(line string) ([]string, bool) {
	trimmed := strings.TrimSpace(line)
	if !strings.Contains(trimmed, "|") || !strings.Contains(trimmed, "-") {
		return nil, false
	}
	cells := splitPipeRow(trimmed)
	if len(cells) == 0 {
		return nil, false
	}
	aligns := make([]string, len(cells))
	for i, c := range cells {
		c = strings.TrimSpace(c)
		if len(c) == 0 {
			return nil, false
		}
		leftColon := strings.HasPrefix(c, ":")
		rightColon := strings.HasSuffix(c, ":")
		core := strings.TrimSuffix(strings.TrimPrefix(c, ":"), ":")
		if len(core) < 2 {
			return nil, false
		}
		for j := 0; j < len(core); j++ {
			if core[j] != '-' {
				return nil, false
			}
		}
		switch {
		case leftColon && rightColon:
			aligns[i] = "center"
		case rightColon:
			aligns[i] = "right"
		case leftColon:
			aligns[i] = "left"
		default:
			aligns[i] = ""
		}
	}
	return aligns, true
}

func splitPipeRow(line string) []string {
	s := strings.TrimSpace(line)
	if strings.HasPrefix(s, "|") {
		s = s[1:]
	}
	if strings.HasSuffix(s, "|") && !strings.HasSuffix(s, `\|`) {
		s = s[:len(s)-1]
	}
	var cells []string
	var cur strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) && s[i+1] == '|' {
			cur.WriteByte('|')
			i++
			continue
		}
		if s[i] == '|' {
			cells = append(cells, strings.TrimSpace(cur.String()))
			cur.Reset()
			continue
		}
		cur.WriteByte(s[i])
	}
	cells = append(cells, strings.TrimSpace(cur.String()))
	return cells
}

func parseListItem(line string) (bool, string, bool) {
	trimmedLeft := strings.TrimLeft(line, " ")
	if len(line)-len(trimmedLeft) > 4 || len(trimmedLeft) < 2 {
		return false, "", false
	}
	if (trimmedLeft[0] == '-' || trimmedLeft[0] == '*' || trimmedLeft[0] == '+') && (trimmedLeft[1] == ' ' || trimmedLeft[1] == '\t') {
		return false, strings.TrimSpace(trimmedLeft[2:]), true
	}
	d := 0
	for d < len(trimmedLeft) && trimmedLeft[d] >= '0' && trimmedLeft[d] <= '9' {
		d++
	}
	if d > 0 && d+1 < len(trimmedLeft) && (trimmedLeft[d] == '.' || trimmedLeft[d] == ')') && (trimmedLeft[d+1] == ' ' || trimmedLeft[d+1] == '\t') {
		return true, strings.TrimSpace(trimmedLeft[d+2:]), true
	}
	return false, "", false
}

// renderInlineMarkdown parses inline spans (backslash escapes, inline code, links, images,
// bold, italic) and strictly HTML-escapes all literal text so raw `<script>` or event handlers
// in Markdown or interpolated variables can never produce executable HTML.
func renderInlineMarkdown(s string, ctx *mdRenderContext, allowLinks bool) (string, string) {
	var hOut strings.Builder
	var tOut strings.Builder
	accent := "#2563eb"
	if ctx != nil && ctx.accentColor != "" {
		accent = sanitizeHexOrNamedColor(ctx.accentColor, "#2563eb")
	}

	i := 0
	for i < len(s) {
		ch := s[i]

		// 1. Backslash escape
		if ch == '\\' && i+1 < len(s) && isEscapablePunct(s[i+1]) {
			escChar := string(s[i+1])
			hOut.WriteString(html.EscapeString(escChar))
			tOut.WriteString(escChar)
			i += 2
			continue
		}

		// 2. Inline code (`...` or ``...``)
		if ch == '`' {
			ticks := 0
			for i+ticks < len(s) && s[i+ticks] == '`' {
				ticks++
			}
			delim := s[i : i+ticks]
			closeRel := findClosingBackticks(s[i+ticks:], ticks)
			if closeRel >= 0 {
				inner := s[i+ticks : i+ticks+closeRel]
				if len(inner) >= 2 && inner[0] == ' ' && inner[len(inner)-1] == ' ' && strings.TrimSpace(inner) != "" {
					inner = inner[1 : len(inner)-1]
				}
				fmt.Fprintf(
					&hOut,
					`<code style="padding:2px 6px;background-color:#f3f4f6;border-radius:4px;font-family:ui-monospace,SFMono-Regular,Menlo,Monaco,Consolas,monospace;font-size:0.9em;color:#111827;">%s</code>`,
					html.EscapeString(inner),
				)
				tOut.WriteByte('`')
				tOut.WriteString(inner)
				tOut.WriteByte('`')
				i += ticks + closeRel + ticks
				continue
			}
			hOut.WriteString(html.EscapeString(delim))
			tOut.WriteString(delim)
			i += ticks
			continue
		}

		// 3. Inline image ![alt](url)
		if allowLinks && ch == '!' && i+1 < len(s) && s[i+1] == '[' {
			if alt, rawTarget, endIdx, ok := parseBracketParenLink(s, i+1); ok {
				urlCandidate := stripOptionalLinkTitle(rawTarget)
				safeURL, urlOK := SanitizeMailURL(urlCandidate)
				if urlOK && !strings.HasPrefix(strings.ToLower(safeURL), "mailto:") {
					fmt.Fprintf(&hOut, `<img src=%q alt=%q style="max-width:100%%;height:auto;border:0;">`, html.EscapeString(safeURL), html.EscapeString(alt))
					if strings.TrimSpace(alt) != "" {
						fmt.Fprintf(&tOut, "[%s]", alt)
					}
				} else {
					hOut.WriteString(html.EscapeString(alt))
					tOut.WriteString(alt)
				}
				i = endIdx
				continue
			}
		}

		// 4. Inline link [label](url)
		if allowLinks && ch == '[' {
			if label, rawTarget, endIdx, ok := parseBracketParenLink(s, i); ok {
				labelHTML, labelText := renderInlineMarkdown(label, ctx, false)
				urlCandidate := stripOptionalLinkTitle(rawTarget)
				safeURL, urlOK := SanitizeMailURL(urlCandidate)
				if urlOK {
					fmt.Fprintf(
						&hOut,
						`<a href=%q target="_blank" rel="noopener noreferrer" style="color:%s;text-decoration:underline;">%s</a>`,
						html.EscapeString(safeURL), accent, labelHTML,
					)
					trimLabel := strings.TrimSpace(labelText)
					if trimLabel == "" || trimLabel == safeURL {
						tOut.WriteString(safeURL)
					} else {
						fmt.Fprintf(&tOut, "%s (%s)", labelText, safeURL)
					}
				} else {
					// Disallowed or malformed scheme: emit escaped label ONLY without href or unsafe URL!
					hOut.WriteString(labelHTML)
					tOut.WriteString(labelText)
				}
				i = endIdx
				continue
			}
		}

		// 5. Bold (**...** or __...__)
		if (ch == '*' || ch == '_') && i+1 < len(s) && s[i+1] == ch {
			delim := s[i : i+2]
			if closeRel := strings.Index(s[i+2:], delim); closeRel > 0 {
				inner := s[i+2 : i+2+closeRel]
				inH, inT := renderInlineMarkdown(inner, ctx, allowLinks)
				hOut.WriteString("<strong>")
				hOut.WriteString(inH)
				hOut.WriteString("</strong>")
				tOut.WriteString(inT)
				i += 2 + closeRel + 2
				continue
			}
		}

		// 6. Italic (*...* or _..._)
		if ch == '*' || ch == '_' {
			canOpen := true
			if ch == '_' && i > 0 && isASCIIAlnum(s[i-1]) {
				canOpen = false
			}
			if canOpen && i+1 < len(s) && s[i+1] != ' ' && s[i+1] != ch {
				closeRel := findClosingSingleEmphasis(s[i+1:], ch)
				if closeRel > 0 {
					endPos := i + 1 + closeRel
					canClose := true
					if ch == '_' && endPos+1 < len(s) && isASCIIAlnum(s[endPos+1]) {
						canClose = false
					}
					if canClose {
						inner := s[i+1 : endPos]
						inH, inT := renderInlineMarkdown(inner, ctx, allowLinks)
						hOut.WriteString("<em>")
						hOut.WriteString(inH)
						hOut.WriteString("</em>")
						tOut.WriteString(inT)
						i = endPos + 1
						continue
					}
				}
			}
		}

		// 7. Literal rune — strictly HTML-escaped in HTML output
		r, width := utf8.DecodeRuneInString(s[i:])
		rStr := string(r)
		hOut.WriteString(html.EscapeString(rStr))
		tOut.WriteString(rStr)
		i += width
	}

	return hOut.String(), tOut.String()
}

func isEscapablePunct(b byte) bool {
	switch b {
	case '\\', '`', '*', '_', '{', '}', '[', ']', '(', ')', '#', '+', '-', '.', '!', '|', '<', '>':
		return true
	default:
		return false
	}
}

func isASCIIAlnum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func findClosingBackticks(s string, count int) int {
	i := 0
	for i < len(s) {
		if s[i] != '`' {
			i++
			continue
		}
		run := 0
		for i+run < len(s) && s[i+run] == '`' {
			run++
		}
		if run == count {
			return i
		}
		i += run
	}
	return -1
}

func findClosingSingleEmphasis(s string, marker byte) int {
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			continue
		}
		if s[i] == '`' {
			ticks := 0
			for i+ticks < len(s) && s[i+ticks] == '`' {
				ticks++
			}
			if closeRel := findClosingBackticks(s[i+ticks:], ticks); closeRel >= 0 {
				i += ticks + closeRel + ticks - 1
				continue
			}
		}
		if s[i] == marker {
			if i > 0 && s[i-1] != ' ' {
				return i
			}
		}
	}
	return -1
}

func parseBracketParenLink(s string, openBracketIdx int) (string, string, int, bool) {
	if openBracketIdx >= len(s) || s[openBracketIdx] != '[' {
		return "", "", 0, false
	}
	depth := 1
	closeBracket := -1
	for i := openBracketIdx + 1; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			continue
		}
		if s[i] == '[' {
			depth++
		} else if s[i] == ']' {
			depth--
			if depth == 0 {
				closeBracket = i
				break
			}
		}
	}
	if closeBracket < 0 || closeBracket+1 >= len(s) || s[closeBracket+1] != '(' {
		return "", "", 0, false
	}
	label := s[openBracketIdx+1 : closeBracket]
	parenDepth := 1
	closeParen := -1
	for i := closeBracket + 2; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			continue
		}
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
	rawTarget := s[closeBracket+2 : closeParen]
	return label, rawTarget, closeParen + 1, true
}

func stripOptionalLinkTitle(rawTarget string) string {
	trimmed := strings.TrimSpace(rawTarget)
	if len(trimmed) >= 2 && trimmed[0] == '<' && trimmed[len(trimmed)-1] == '>' {
		return trimmed[1 : len(trimmed)-1]
	}
	// Strip optional trailing "title" or 'title' when separated from the URL by whitespace
	if len(trimmed) > 3 && (trimmed[len(trimmed)-1] == '"' || trimmed[len(trimmed)-1] == '\'') {
		q := trimmed[len(trimmed)-1]
		for i := len(trimmed) - 2; i > 0; i-- {
			if trimmed[i] == q && (trimmed[i-1] == ' ' || trimmed[i-1] == '\t') {
				return strings.TrimSpace(trimmed[:i])
			}
		}
	}
	return trimmed
}

// ============================================================================
// Localization Catalog & TemplateRegistry Localized Markdown Support
// ============================================================================

// MailCatalog stores localized translation strings and templates keyed by locale and message key,
// with automatic fallback to a default locale (e.g., "en").
type MailCatalog struct {
	mu             sync.RWMutex
	fallbackLocale string
	entries        map[string]map[string]string
}

// TranslationCatalog is an alias for MailCatalog.
type TranslationCatalog = MailCatalog

// NewMailCatalog creates a thread-safe MailCatalog with fallbackLocale (defaults to "en" if empty).
func NewMailCatalog(fallbackLocale string) *MailCatalog {
	fb, err := sanitizeLocaleTag(fallbackLocale)
	if err != nil || fb == "" {
		fb = "en"
	}
	return &MailCatalog{
		fallbackLocale: strings.ToLower(fb),
		entries:        make(map[string]map[string]string),
	}
}

// NewMailCatalogFromMap creates a MailCatalog pre-populated from nested map[locale]map[key]value.
func NewMailCatalogFromMap(fallbackLocale string, translations map[string]map[string]string) *MailCatalog {
	cat := NewMailCatalog(fallbackLocale)
	for loc, kv := range translations {
		cat.SetLocale(loc, kv)
	}
	return cat
}

// FallbackLocale returns the configured fallback locale tag.
func (c *MailCatalog) FallbackLocale() string {
	if c == nil {
		return "en"
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.fallbackLocale == "" {
		return "en"
	}
	return c.fallbackLocale
}

// Set registers a single translation key for locale.
func (c *MailCatalog) Set(locale, key, value string) {
	if c == nil {
		return
	}
	normLoc := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(locale, "_", "-")))
	if normLoc == "" {
		normLoc = "en"
	}
	c.mu.Lock()
	if c.entries == nil {
		c.entries = make(map[string]map[string]string)
	}
	if c.entries[normLoc] == nil {
		c.entries[normLoc] = make(map[string]string)
	}
	c.entries[normLoc][key] = value
	c.mu.Unlock()
}

// SetLocale registers a map of key->translation entries for locale.
func (c *MailCatalog) SetLocale(locale string, entries map[string]string) {
	for k, v := range entries {
		c.Set(locale, k, v)
	}
}

// Lookup resolves key for locale, falling back to the primary language subtag (e.g., "ar-SA" -> "ar")
// and then FallbackLocale.
func (c *MailCatalog) Lookup(locale, key string) (string, bool) {
	if c == nil {
		return "", false
	}
	normLoc := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(locale, "_", "-")))
	c.mu.RLock()
	defer c.mu.RUnlock()

	if m := c.entries[normLoc]; m != nil {
		if val, ok := m[key]; ok {
			return val, true
		}
	}
	if dash := strings.IndexByte(normLoc, '-'); dash > 0 {
		baseLang := normLoc[:dash]
		if m := c.entries[baseLang]; m != nil {
			if val, ok := m[key]; ok {
				return val, true
			}
		}
	}
	fb := c.fallbackLocale
	if fb == "" {
		fb = "en"
	}
	if m := c.entries[fb]; m != nil {
		if val, ok := m[key]; ok {
			return val, true
		}
	}
	return "", false
}

// Translate resolves key for locale and optionally interpolates template data or fmt verbs.
func (c *MailCatalog) Translate(locale, key string, args ...any) string {
	val, ok := c.Lookup(locale, key)
	if !ok {
		return key
	}
	if len(args) == 1 && strings.Contains(val, "{{") {
		if tmpl, err := texttemplate.New("cat").Parse(val); err == nil {
			var buf bytes.Buffer
			if err := tmpl.Execute(&buf, args[0]); err == nil {
				return buf.String()
			}
		}
	}
	if len(args) > 0 && strings.Contains(val, "%") {
		return fmt.Sprintf(val, args...)
	}
	return val
}

// MarkdownTemplateSpec defines a reusable Markdown email template (optionally scoped to a specific Locale).
type MarkdownTemplateSpec struct {
	Name             string
	Locale           string
	Direction        Direction
	SubjectTemplate  string
	MarkdownTemplate string
	Layout           *MailLayout
}

type compiledMarkdownTemplate struct {
	spec MarkdownTemplateSpec
}

func markdownTemplateFuncMap(cat *MailCatalog, locale string, defaultData map[string]any) texttemplate.FuncMap {
	return texttemplate.FuncMap{
		"button":  RenderButton,
		"panel":   RenderPanel,
		"table":   RenderTable,
		"codebox": RenderCodeBox,
		"t": func(key string, args ...any) string {
			if cat == nil {
				return key
			}
			if len(args) == 0 && defaultData != nil {
				return cat.Translate(locale, key, defaultData)
			}
			return cat.Translate(locale, key, args...)
		},
	}
}

// SetCatalog attaches a MailCatalog to the TemplateRegistry for localized template rendering.
func (tr *TemplateRegistry) SetCatalog(catalog *MailCatalog) {
	tr.mu.Lock()
	tr.catalog = catalog
	tr.mu.Unlock()
}

// Catalog returns the MailCatalog currently attached to the TemplateRegistry.
func (tr *TemplateRegistry) Catalog() *MailCatalog {
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	return tr.catalog
}

// RegisterMarkdown validates and stores a MarkdownTemplateSpec in the registry.
// If spec.Locale is empty, it serves as the locale-independent / fallback Markdown template for spec.Name.
func (tr *TemplateRegistry) RegisterMarkdown(spec MarkdownTemplateSpec) error {
	name := strings.TrimSpace(spec.Name)
	if name == "" {
		return errors.New("mail: MarkdownTemplateSpec.Name is required")
	}
	if strings.TrimSpace(spec.SubjectTemplate) == "" {
		return errors.New("mail: MarkdownTemplateSpec.SubjectTemplate is required")
	}
	if strings.TrimSpace(spec.MarkdownTemplate) == "" {
		return errors.New("mail: MarkdownTemplateSpec.MarkdownTemplate is required")
	}
	normLoc := ""
	if strings.TrimSpace(spec.Locale) != "" {
		cleanLoc, err := sanitizeLocaleTag(spec.Locale)
		if err != nil {
			return err
		}
		normLoc = strings.ToLower(cleanLoc)
	}

	funcs := markdownTemplateFuncMap(nil, normLoc, nil)
	if _, err := texttemplate.New(name + "_md_subj").Funcs(funcs).Parse(spec.SubjectTemplate); err != nil {
		return fmt.Errorf("mail: parse markdown subject template %q: %w", name, err)
	}
	if _, err := texttemplate.New(name + "_md_body").Funcs(funcs).Parse(spec.MarkdownTemplate); err != nil {
		return fmt.Errorf("mail: parse markdown body template %q: %w", name, err)
	}

	specCopy := spec
	specCopy.Name = name
	if spec.Layout != nil {
		layCopy := *spec.Layout
		specCopy.Layout = &layCopy
	}

	tr.mu.Lock()
	if tr.markdownTemplates == nil {
		tr.markdownTemplates = make(map[string]map[string]*compiledMarkdownTemplate)
	}
	if tr.markdownTemplates[name] == nil {
		tr.markdownTemplates[name] = make(map[string]*compiledMarkdownTemplate)
	}
	tr.markdownTemplates[name][normLoc] = &compiledMarkdownTemplate{spec: specCopy}
	tr.mu.Unlock()
	return nil
}

// RegisterLocalizedMarkdown registers spec under a specific locale (e.g., "en", "ar").
func (tr *TemplateRegistry) RegisterLocalizedMarkdown(locale string, spec MarkdownTemplateSpec) error {
	spec.Locale = locale
	return tr.RegisterMarkdown(spec)
}

func (tr *TemplateRegistry) resolveMarkdownSpec(locale, name string) (MarkdownTemplateSpec, *MailCatalog, bool) {
	trimmedName := strings.TrimSpace(name)
	normLoc := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(locale, "_", "-")))

	tr.mu.RLock()
	defer tr.mu.RUnlock()

	cat := tr.catalog
	fb := "en"
	if cat != nil {
		fb = cat.FallbackLocale()
	}

	if byLoc := tr.markdownTemplates[trimmedName]; byLoc != nil {
		if ct := byLoc[normLoc]; ct != nil {
			return ct.spec, cat, true
		}
		if dash := strings.IndexByte(normLoc, '-'); dash > 0 {
			if ct := byLoc[normLoc[:dash]]; ct != nil {
				return ct.spec, cat, true
			}
		}
		if ct := byLoc[""]; ct != nil {
			return ct.spec, cat, true
		}
		if ct := byLoc[fb]; ct != nil {
			return ct.spec, cat, true
		}
	}

	// Fallback to MailCatalog entries `<name>.subject` + `<name>.body` if defined directly in catalog
	if cat != nil {
		subjTmpl, okSubj := cat.Lookup(normLoc, trimmedName+".subject")
		bodyTmpl, okBody := cat.Lookup(normLoc, trimmedName+".body")
		if okSubj && okBody {
			return MarkdownTemplateSpec{
				Name:             trimmedName,
				Locale:           normLoc,
				SubjectTemplate:  subjTmpl,
				MarkdownTemplate: bodyTmpl,
			}, cat, true
		}
	}

	return MarkdownTemplateSpec{}, cat, false
}

// RenderLocalizedMarkdown renders the named Markdown template for locale using data,
// producing a dual-part Message (HTMLBody + TextBody) with `<html lang="..." dir="ltr|rtl">`
// and `Content-Language: <locale>` header.
func (tr *TemplateRegistry) RenderLocalizedMarkdown(locale, name string, data map[string]any) (Message, error) {
	return tr.renderMarkdownInternal(locale, name, Message{}, data)
}

// RenderMarkdown renders the named Markdown template onto base using base.Locale (or "en" by default).
func (tr *TemplateRegistry) RenderMarkdown(name string, base Message, data map[string]any) (Message, error) {
	loc := base.Locale
	if strings.TrimSpace(loc) == "" {
		loc = "en"
	}
	return tr.renderMarkdownInternal(loc, name, base, data)
}

func (tr *TemplateRegistry) renderMarkdownInternal(locale, name string, base Message, data map[string]any) (Message, error) {
	cleanLocale, err := sanitizeLocaleTag(locale)
	if err != nil {
		return Message{}, err
	}
	spec, cat, ok := tr.resolveMarkdownSpec(cleanLocale, name)
	if !ok {
		return Message{}, fmt.Errorf("mail: unknown markdown template %q for locale %q", name, cleanLocale)
	}

	dataCopy := make(map[string]any, len(data)+2)
	for k, v := range data {
		dataCopy[k] = v
	}
	if _, exists := dataCopy["Locale"]; !exists {
		dataCopy["Locale"] = cleanLocale
	}
	dir := spec.Direction
	if dir != DirectionLTR && dir != DirectionRTL {
		if spec.Layout != nil && (spec.Layout.Direction == DirectionLTR || spec.Layout.Direction == DirectionRTL) {
			dir = spec.Layout.Direction
		} else {
			dir = InferDirection(cleanLocale)
		}
	}
	if _, exists := dataCopy["Direction"]; !exists {
		dataCopy["Direction"] = string(dir)
	}

	funcs := markdownTemplateFuncMap(cat, cleanLocale, dataCopy)
	subjTmpl, err := texttemplate.New(spec.Name + "_subj").Funcs(funcs).Parse(spec.SubjectTemplate)
	if err != nil {
		return Message{}, fmt.Errorf("mail: parse subject template %q: %w", name, err)
	}
	bodyTmpl, err := texttemplate.New(spec.Name + "_body").Funcs(funcs).Parse(spec.MarkdownTemplate)
	if err != nil {
		return Message{}, fmt.Errorf("mail: parse markdown template %q: %w", name, err)
	}

	var subjBuf bytes.Buffer
	if err := subjTmpl.Execute(&subjBuf, dataCopy); err != nil {
		return Message{}, fmt.Errorf("mail: execute subject template %q: %w", name, err)
	}
	subjStr := subjBuf.String()
	if err := rejectCRLF(subjStr); err != nil {
		return Message{}, err
	}

	var mdBuf bytes.Buffer
	if err := bodyTmpl.Execute(&mdBuf, dataCopy); err != nil {
		return Message{}, fmt.Errorf("mail: execute markdown template %q: %w", name, err)
	}

	lay := DefaultMailLayout()
	if spec.Layout != nil {
		lay = *spec.Layout
	}
	lay.Locale = cleanLocale
	lay.Direction = dir
	if cat != nil {
		if appTr, ok := cat.Lookup(cleanLocale, "layout.app_name"); ok && spec.Layout == nil {
			lay.AppName = appTr
		}
		if footTr, ok := cat.Lookup(cleanLocale, "layout.footer"); ok && (spec.Layout == nil || spec.Layout.FooterText == "") {
			lay.FooterText = footTr
		}
		if subTr, ok := cat.Lookup(cleanLocale, "layout.subcopy"); ok && lay.SubcopyTemplate == "" {
			lay.SubcopyTemplate = subTr
		}
	}

	out, err := ComposeMarkdownMessage(base, mdBuf.String(), &lay)
	if err != nil {
		return Message{}, err
	}
	out.Subject = strings.TrimSpace(subjStr)
	return out, nil
}
