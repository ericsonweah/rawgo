package sdspa

import (
	"bytes"
	"fmt"
	"html"
	"html/template"
	"net/http"
	"strings"
)

// OOBSwap defines a server-directed out-of-band region update rendered alongside a page or fragment response.
type OOBSwap struct {
	// Target is a CSS selector or outlet name (e.g., "#cart-badge", "[data-sdspa-outlet=\"sidebar\"]").
	Target string
	// Mode specifies how HTML is applied to Target (default: SwapMorph).
	Mode SwapMode
	// HTML is the server-rendered trusted markup for the target region.
	HTML string
}

// Page defines a structured server-rendered SDSPA document or fragment response.
// Ordinary Go applications can use RenderPage to serve full SEO-ready HTML on initial/direct loads
// and minimal multi-outlet fragments on same-layout SDSPA navigations from the exact same handler.
type Page struct {
	Title        string
	Lang         string
	Layout       string
	Status       int
	CanonicalURL string
	Meta         map[string]string
	Stylesheets  []AssetRef
	Scripts      []AssetRef
	// ShellFunc renders the full outer HTML layout given the outlets map when a full document is needed.
	// If nil, RenderPage constructs a standard semantic HTML5 document shell automatically.
	ShellFunc func(outlets map[string]template.HTML, headExtra template.HTML) (string, error)
	// Outlets maps outlet names (e.g. "main", "sidebar") to server-rendered HTML strings.
	Outlets      map[string]string
	OOB          []OOBSwap
	CachePolicy  CachePolicy
	History      HistoryMode
	Scroll       ScrollMode
	Announce     string
	Retarget     string
	Reswap       SwapMode
}

// HeadTags returns the <link rel="stylesheet"> and <script defer> tags needed to activate
// rawgo-sdspa in any server-rendered HTML <head>. When nonce is non-empty, it is attached
// explicitly to trusted tags to satisfy strict nonce-based Content Security Policies.
func HeadTags(endpoint, version, nonce string) template.HTML {
	ep := strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if ep == "" {
		ep = "/_sdspa"
	}
	verQuery := ""
	if v := strings.TrimSpace(version); v != "" {
		verQuery = "?v=" + html.EscapeString(v)
	}
	nonceAttr := ""
	if n := strings.TrimSpace(nonce); n != "" {
		nonceAttr = ` nonce="` + html.EscapeString(n) + `"`
	}
	verAttr := ""
	if v := strings.TrimSpace(version); v != "" {
		verAttr = ` data-sdspa-version="` + html.EscapeString(v) + `"`
	}
	return template.HTML(fmt.Sprintf(
		`<link rel="stylesheet" href="%s/client.css%s"%s><script src="%s/client.js%s" defer%s%s></script>`,
		html.EscapeString(ep), verQuery, nonceAttr,
		html.EscapeString(ep), verQuery, nonceAttr, verAttr,
	))
}

// FormatOOBTemplate wraps an OOBSwap into a <template data-sdspa-oob="..."> element that can be
// appended to any HTML response or SSE event without affecting document layout.
func FormatOOBTemplate(swap OOBSwap) string {
	target := strings.TrimSpace(swap.Target)
	if target == "" {
		return ""
	}
	mode := swap.Mode
	if mode == "" {
		mode = SwapMorph
	}
	return `<template data-sdspa-oob="` + html.EscapeString(target) +
		`" data-sdspa-swap="` + html.EscapeString(string(mode)) + `">` +
		swap.HTML + `</template>`
}

// Redirect performs a safe HTTP redirect that works identically for standard browsers (303 See Other by default)
// and SDSPA-enhanced navigations. Unsafe schemes (javascript:, data:, vbscript:, //evil.com) are rejected.
func Redirect(w http.ResponseWriter, r *http.Request, targetURL string, status int) error {
	safeURL, err := ValidateSafeNavigationURL(targetURL, r, false)
	if err != nil {
		return err
	}
	if status < 300 || status > 399 {
		status = http.StatusSeeOther
	}
	AppendVary(w.Header(), HeaderSPA, HeaderOutlets, HeaderLayout, HeaderFragment)
	w.Header().Set(HeaderCache, string(CacheNoStore))
	http.Redirect(w, r, safeURL, status)
	return nil
}

// ForceReload instructs an SDSPA client to perform a clean full-document browser navigation
// to targetURL (e.g. after authentication boundary changes, logout, or deployment upgrades),
// while falling back to a standard 303 redirect when JavaScript is disabled.
func ForceReload(w http.ResponseWriter, r *http.Request, targetURL string, allowExternalHTTPS bool) error {
	safeURL, err := ValidateSafeNavigationURL(targetURL, r, allowExternalHTTPS)
	if err != nil {
		return err
	}
	AppendVary(w.Header(), HeaderSPA, HeaderOutlets, HeaderLayout, HeaderFragment)
	w.Header().Set(HeaderCache, string(CacheNoStore))
	w.Header().Set("Cache-Control", "no-store")
	if IsSPARequest(r) {
		w.Header().Set(HeaderLocation, SanitizeHeaderValue(safeURL))
		w.Header().Set(HeaderReload, "1")
		w.WriteHeader(http.StatusOK)
		return nil
	}
	http.Redirect(w, r, safeURL, http.StatusSeeOther)
	return nil
}

// WriteValidationFragment writes a 422 Unprocessable Entity HTML validation response
// targeted at targetSelector (e.g. `[data-sdspa-outlet="main"]` or `#form-errors`) with no-store caching.
func WriteValidationFragment(w http.ResponseWriter, r *http.Request, targetSelector string, mode SwapMode, htmlFragment string) {
	AppendVary(w.Header(), HeaderSPA, HeaderOutlets, HeaderLayout, HeaderFragment)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set(HeaderCache, string(CacheNoStore))
	if t := strings.TrimSpace(targetSelector); t != "" {
		w.Header().Set(HeaderRetarget, SanitizeHeaderValue(t))
	}
	if mode != "" {
		w.Header().Set(HeaderReswap, SanitizeHeaderValue(string(mode)))
	}
	if r != nil && r.URL != nil {
		w.Header().Set(HeaderURL, SanitizeHeaderValue(r.URL.RequestURI()))
	}
	w.WriteHeader(http.StatusUnprocessableEntity)
	_, _ = w.Write([]byte(htmlFragment))
}

func renderHeadExtras(p Page) string {
	var b strings.Builder
	if p.CanonicalURL != "" {
		b.WriteString(`<link rel="canonical" href="` + html.EscapeString(p.CanonicalURL) + `">`)
	}
	for k, v := range p.Meta {
		if strings.HasPrefix(k, "og:") {
			b.WriteString(`<meta property="` + html.EscapeString(k) + `" content="` + html.EscapeString(v) + `">`)
		} else {
			b.WriteString(`<meta name="` + html.EscapeString(k) + `" content="` + html.EscapeString(v) + `">`)
		}
	}
	for _, ss := range p.Stylesheets {
		if ss.Href == "" {
			continue
		}
		b.WriteString(`<link rel="stylesheet" href="` + html.EscapeString(ss.Href) + `"`)
		if ss.Integrity != "" {
			b.WriteString(` integrity="` + html.EscapeString(ss.Integrity) + `"`)
		}
		if ss.CrossOrigin != "" {
			b.WriteString(` crossorigin="` + html.EscapeString(ss.CrossOrigin) + `"`)
		}
		if ss.Nonce != "" {
			b.WriteString(` nonce="` + html.EscapeString(ss.Nonce) + `"`)
		}
		if ss.Required {
			b.WriteString(` data-sdspa-required="true"`)
		}
		b.WriteByte('>')
	}
	for _, sc := range p.Scripts {
		if sc.Src == "" {
			continue
		}
		b.WriteString(`<script src="` + html.EscapeString(sc.Src) + `"`)
		if sc.Type != "" {
			b.WriteString(` type="` + html.EscapeString(sc.Type) + `"`)
		}
		if sc.Defer {
			b.WriteString(` defer`)
		}
		if sc.Async {
			b.WriteString(` async`)
		}
		if sc.Integrity != "" {
			b.WriteString(` integrity="` + html.EscapeString(sc.Integrity) + `"`)
		}
		if sc.CrossOrigin != "" {
			b.WriteString(` crossorigin="` + html.EscapeString(sc.CrossOrigin) + `"`)
		}
		if sc.Nonce != "" {
			b.WriteString(` nonce="` + html.EscapeString(sc.Nonce) + `"`)
		}
		if sc.Required {
			b.WriteString(` data-sdspa-required="true"`)
		}
		if sc.EvalMode != "" {
			b.WriteString(` data-sdspa-eval="` + html.EscapeString(sc.EvalMode) + `"`)
		}
		b.WriteString(`></script>`)
	}
	return b.String()
}

// RenderPage renders p as either a minimal SDSPA multi-outlet partial HTML payload
// (when ShouldRenderShell returns false) or a complete HTML5 document (for initial loads,
// search crawlers, JS-disabled browsers, or layout/version transitions).
func (e *Engine) RenderPage(w http.ResponseWriter, r *http.Request, p Page) error {
	status := p.Status
	if status == 0 {
		status = http.StatusOK
	}
	lang := strings.TrimSpace(p.Lang)
	if lang == "" {
		lang = "en"
	}
	layout := strings.TrimSpace(p.Layout)
	if layout == "" {
		layout = e.cfg.DefaultLayout
	}

	e.applyBaseHeaders(w, r, p.Title, p.CachePolicy)
	if p.History == HistoryReplace && r != nil && r.URL != nil {
		w.Header().Set(HeaderReplaceHistory, SanitizeHeaderValue(r.URL.RequestURI()))
	}
	if p.Scroll != "" {
		w.Header().Set(HeaderScroll, SanitizeHeaderValue(string(p.Scroll)))
	}
	if p.Announce != "" {
		w.Header().Set(HeaderAnnounce, SanitizeHeaderValue(p.Announce))
	}
	if p.Retarget != "" {
		w.Header().Set(HeaderRetarget, SanitizeHeaderValue(p.Retarget))
	}
	if p.Reswap != "" {
		w.Header().Set(HeaderReswap, SanitizeHeaderValue(string(p.Reswap)))
	}

	headExtras := renderHeadExtras(p)
	if ep, ok := e.sessionEpoch(r); ok && !strings.Contains(headExtras, `name="sdspa-epoch"`) {
		headExtras = `<meta name="sdspa-epoch" content="` + html.EscapeString(ep) + `">` + headExtras
	}
	needShell := ShouldRenderShell(r, layout, e.Version())

	// Fast path: same-layout SDSPA navigation -> skip rendering outer layout shell completely!
	if !needShell && len(p.Outlets) > 0 {
		reqOutlets := RequestedOutlets(r)
		var chosen []string
		if len(reqOutlets) == 0 {
			for k := range p.Outlets {
				chosen = append(chosen, k)
			}
		} else {
			allFound := true
			for _, k := range reqOutlets {
				if _, ok := p.Outlets[k]; !ok {
					allFound = false
					break
				}
				chosen = append(chosen, k)
			}
			if !allFound {
				chosen = nil
				for k := range p.Outlets {
					chosen = append(chosen, k)
				}
			}
		}

		var buf bytes.Buffer
		buf.Grow(512)
		buf.WriteString(`<!DOCTYPE html><html data-sdspa-partial="1" lang="` + html.EscapeString(lang) + `"`)
		if layout != "" {
			buf.WriteString(` data-sdspa-layout="` + html.EscapeString(layout) + `"`)
		}
		buf.WriteString(`><head><meta charset="utf-8">`)
		if p.Title != "" {
			buf.WriteString(`<title>` + html.EscapeString(p.Title) + `</title>`)
		}
		buf.WriteString(headExtras)
		buf.WriteString(`</head><body>`)
		for _, name := range chosen {
			buf.WriteString(`<div data-sdspa-outlet="` + html.EscapeString(name) + `">`)
			buf.WriteString(p.Outlets[name])
			buf.WriteString(`</div>`)
		}
		for _, oob := range p.OOB {
			buf.WriteString(FormatOOBTemplate(oob))
		}
		buf.WriteString(`</body></html>`)

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set(HeaderExtracted, "1")
		w.WriteHeader(status)
		_, err := w.Write(buf.Bytes())
		e.stats.fragmentExtractions.Add(1)
		return err
	}

	// Full document path (direct URL load, refresh, crawler, no-JS, or layout transition)
	if p.ShellFunc != nil {
		safeMap := make(map[string]template.HTML, len(p.Outlets))
		for k, v := range p.Outlets {
			safeMap[k] = template.HTML(v)
		}
		var extraBuf strings.Builder
		extraBuf.WriteString(headExtras)
		fullHTML, err := p.ShellFunc(safeMap, template.HTML(extraBuf.String()))
		if err != nil {
			return err
		}
		if ep, ok := e.sessionEpoch(r); ok && !strings.Contains(fullHTML, `name="sdspa-epoch"`) {
			metaTag := `<meta name="sdspa-epoch" content="` + html.EscapeString(ep) + `">`
			if hIdx := strings.Index(strings.ToLower(fullHTML), "</head>"); hIdx >= 0 {
				fullHTML = fullHTML[:hIdx] + metaTag + fullHTML[hIdx:]
			}
		}
		if len(p.OOB) > 0 {
			var oobStr strings.Builder
			for _, oob := range p.OOB {
				oobStr.WriteString(FormatOOBTemplate(oob))
			}
			if idx := strings.LastIndex(strings.ToLower(fullHTML), "</body>"); idx >= 0 {
				fullHTML = fullHTML[:idx] + oobStr.String() + fullHTML[idx:]
			} else {
				fullHTML += oobStr.String()
			}
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
		_, err = w.Write([]byte(fullHTML))
		return err
	}

	var buf bytes.Buffer
	buf.Grow(1024)
	buf.WriteString(`<!DOCTYPE html><html lang="` + html.EscapeString(lang) + `" data-sdspa="true" data-raw-spa="true"`)
	if layout != "" {
		buf.WriteString(` data-sdspa-layout="` + html.EscapeString(layout) + `"`)
	}
	buf.WriteString(`><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">`)
	if p.Title != "" {
		buf.WriteString(`<title>` + html.EscapeString(p.Title) + `</title>`)
	}
	buf.WriteString(string(HeadTags(e.cfg.Endpoint, e.Version(), "")))
	buf.WriteString(headExtras)
	buf.WriteString(`</head><body>`)
	for name, content := range p.Outlets {
		tag := "div"
		if name == "main" {
			tag = "main"
		}
		buf.WriteString(`<` + tag + ` data-sdspa-outlet="` + html.EscapeString(name) + `" data-raw-spa-outlet="` + html.EscapeString(name) + `">`)
		buf.WriteString(content)
		buf.WriteString(`</` + tag + `>`)
	}
	for _, oob := range p.OOB {
		buf.WriteString(FormatOOBTemplate(oob))
	}
	buf.WriteString(`</body></html>`)

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, err := w.Write(buf.Bytes())
	return err
}
