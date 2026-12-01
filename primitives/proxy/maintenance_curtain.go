package proxy

import (
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
)

func (cp *compiledShieldPolicy) matchesMaintenanceBypass(addr netip.Addr) bool {
	if !addr.IsValid() || len(cp.maintBypassCIDRs) == 0 {
		return false
	}
	for _, pfx := range cp.maintBypassCIDRs {
		if pfx.Contains(addr) {
			return true
		}
	}
	return false
}

func prefersMaintenanceJSON(r *http.Request) bool {
	accept := strings.ToLower(r.Header.Get("Accept"))
	if strings.Contains(accept, "application/json") && !strings.Contains(accept, "text/html") {
		return true
	}
	if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasSuffix(r.URL.Path, ".json") {
		return true
	}
	return false
}

func serveMaintenanceCurtain(w http.ResponseWriter, r *http.Request, pol EdgeShieldPolicy) {
	retrySec := pol.MaintenanceRetryAfterSec
	if retrySec <= 0 {
		retrySec = 60
	}
	title := strings.TrimSpace(pol.MaintenanceTitle)
	if title == "" {
		title = "Scheduled Maintenance in Progress"
	}
	msg := strings.TrimSpace(pol.MaintenanceMessage)
	if msg == "" {
		msg = "We are performing a planned upgrade and will be back online shortly."
	}

	w.Header().Set("Retry-After", strconv.Itoa(retrySec))
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	w.Header().Set("X-RawGo-Maintenance", "active")

	if prefersMaintenanceJSON(r) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":          503,
			"maintenance":     true,
			"title":           title,
			"message":         msg,
			"retry_after_sec": retrySec,
			"status_url":      pol.MaintenanceStatusURL,
		})
		return
	}

	statusLinkHTML := ""
	if su := strings.TrimSpace(pol.MaintenanceStatusURL); su != "" {
		statusLinkHTML = fmt.Sprintf(`<p class="status-link"><a href="%s">View live platform status and incident timeline</a></p>`, html.EscapeString(su))
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = fmt.Fprintf(w, `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>%s</title>
<style>
:root { color-scheme: light dark; }
body { margin: 0; min-block-size: 100dvh; display: grid; place-items: center; padding: 1.5rem; font-family: system-ui, -apple-system, sans-serif; background: Canvas; color: CanvasText; }
main { max-inline-size: 36rem; inline-size: 100%%; border: 1px solid color-mix(in oklab, CanvasText 22%%, Canvas); border-radius: 0.875rem; padding: 2rem; box-sizing: border-box; }
.badge { display: inline-flex; align-items: center; gap: 0.4rem; font-size: 0.8125rem; font-weight: 600; padding: 0.25rem 0.65rem; border-radius: 999px; border: 1px solid currentColor; margin-block-end: 1rem; }
h1 { margin: 0 0 0.75rem; font-size: 1.5rem; line-height: 1.25; }
p { margin: 0 0 1rem; line-height: 1.6; }
.meta { font-size: 0.875rem; opacity: 0.82; margin-block-end: 0; }
a { color: LinkText; font-weight: 600; }
@media (forced-colors: active) { main { border: 2px solid CanvasText; } }
</style>
</head>
<body>
<main role="main" aria-labelledby="maint-heading">
<div class="badge"><span aria-hidden="true">&#9888;</span><span>HTTP 503 Maintenance Window</span></div>
<h1 id="maint-heading">%s</h1>
<p>%s</p>
%s
<p class="meta">Recommended retry interval: <code>%d seconds</code></p>
</main>
</body>
</html>`,
		html.EscapeString(title),
		html.EscapeString(title),
		html.EscapeString(msg),
		statusLinkHTML,
		retrySec,
	)
}
