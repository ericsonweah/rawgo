// Package showcase demonstrates rawgo-sdspa integrated directly into an ordinary
// Go net/http + html/template application with zero MVC or sibling primitive dependencies.
package showcase

import (
	"fmt"
	"html"
	"html/template"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/sdspa"
)

// ServiceItem represents a catalog entry in the showcase application.
type ServiceItem struct {
	Slug        string
	Name        string
	Tier        string
	Owner       string
	Description string
}

// IncidentRecord represents a submitted incident report.
type IncidentRecord struct {
	ID             int
	Title          string
	Severity       string
	AttachmentName string
	AttachmentSize int
}

// App is a standalone ordinary Go net/http application powered by sdspa.Engine.
type App struct {
	Engine *sdspa.Engine

	mu        sync.RWMutex
	services  []ServiceItem
	incidents []IncidentRecord
}

// NewApp constructs a standalone SDSPA showcase application with explicit resource ownership.
func NewApp(version string) (*App, error) {
	if strings.TrimSpace(version) == "" {
		version = "showcase-v1"
	}
	eng, err := sdspa.NewEngine(sdspa.Config{
		Endpoint:      "/_sdspa",
		Version:       version,
		DefaultLayout: "portal",
		EnableSSE:     true,
		IsAuthenticated: func(r *http.Request) bool {
			c, err := r.Cookie("demo_user")
			return err == nil && strings.TrimSpace(c.Value) != ""
		},
		SessionEpochProvider: func(r *http.Request) string {
			c, err := r.Cookie("demo_user")
			if err != nil || strings.TrimSpace(c.Value) == "" {
				return "guest"
			}
			return "user:" + strings.TrimSpace(c.Value)
		},
	})
	if err != nil {
		return nil, err
	}

	app := &App{
		Engine: eng,
		services: []ServiceItem{
			{Slug: "edge-gateway", Name: "Edge Gateway", Tier: "Tier-0", Owner: "NetInfra", Description: "Zero-trust TLS termination and HTTP/2 ingress routing."},
			{Slug: "billing-ledger", Name: "Billing Ledger", Tier: "Tier-1", Owner: "FinOps", Description: "Double-entry transactional invoicing and usage metering."},
			{Slug: "audit-vault", Name: "Audit Vault", Tier: "Tier-0", Owner: "SecEng", Description: "Tamper-evident cryptographic compliance event archive."},
			{Slug: "search-indexer", Name: "Search Indexer", Tier: "Tier-2", Owner: "CoreData", Description: "Near-real-time inverted index builder and query planner."},
		},
		incidents: []IncidentRecord{
			{ID: 1, Title: "Elevated TLS handshake latency in us-west", Severity: "sev2"},
		},
	}
	return app, nil
}

// Handler returns the standard net/http handler wrapped by sdspa.Engine.
func (a *App) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/", a.handleOverview)
	mux.HandleFunc("/catalog", a.handleCatalog)
	mux.HandleFunc("/catalog/", a.handleCatalogDetail)
	mux.HandleFunc("/incidents/new", a.handleIncidentForm)
	mux.HandleFunc("/incidents", a.handleIncidentsIndex)
	mux.HandleFunc("/analytics", a.handleAnalytics)
	mux.HandleFunc("/broken-asset", a.handleBrokenAssetPage)
	mux.HandleFunc("/account", a.handleAccount)
	mux.HandleFunc("/login-demo", a.handleDemoLogin)
	mux.HandleFunc("/logout", a.handleLogout)
	mux.HandleFunc("/static/portal.css", a.handlePortalCSS)
	mux.HandleFunc("/static/analytics.css", a.handleAnalyticsCSS)
	mux.HandleFunc("/static/analytics.js", a.handleAnalyticsJS)

	// Security headers compatible with strict CSP (no inline script execution needed!)
	withCSP := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'self'; frame-ancestors 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		mux.ServeHTTP(w, r)
	})

	return a.Engine.Wrap(withCSP)
}

func (a *App) incidentCount() int {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return len(a.incidents)
}

func (a *App) renderPortalPage(w http.ResponseWriter, r *http.Request, p sdspa.Page) {
	if p.Layout == "" {
		p.Layout = "portal"
	}
	if p.Outlets == nil {
		p.Outlets = make(map[string]string)
	}
	if _, hasSidebar := p.Outlets["sidebar"]; !hasSidebar {
		p.Outlets["sidebar"] = fmt.Sprintf(
			`<div class="sidebar-card"><h2>Live Summary</h2><p>Services: <strong>%d</strong></p><p>Open Incidents: <strong id="sidebar-inc-count">%d</strong></p></div>`,
			len(a.services), a.incidentCount(),
		)
	}
	incTotal := a.incidentCount()
	p.ShellFunc = func(outlets map[string]template.HTML, headExtra template.HTML) (string, error) {
		var sb strings.Builder
		sb.WriteString(`<!DOCTYPE html><html lang="en" data-sdspa="true" data-sdspa-layout="` + html.EscapeString(p.Layout) + `" data-sdspa-sse="/_sdspa/events?topic=global">`)
		sb.WriteString(`<head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">`)
		sb.WriteString(`<title>` + html.EscapeString(p.Title) + `</title>`)
		sb.WriteString(`<link rel="stylesheet" href="/static/portal.css">`)
		sb.WriteString(a.Engine.HeadHTML(""))
		sb.WriteString(string(headExtra))
		sb.WriteString(`</head><body>`)
		sb.WriteString(`<a href="#main-heading" class="sdspa-sr-only">Skip to main content</a>`)
		sb.WriteString(`<header id="global-shell-header" data-sdspa-permanent="global-shell-header" class="portal-header">`)
		sb.WriteString(`<div class="brand">RawGo SDSPA Portal</div>`)
		sb.WriteString(`<nav aria-label="Primary" class="portal-nav">`)
		sb.WriteString(`<a href="/">Overview</a>`)
		sb.WriteString(`<a href="/catalog" data-sdspa-prefetch="viewport">Catalog</a>`)
		sb.WriteString(`<a href="/incidents">Incidents (<span id="incident-badge">` + strconv.Itoa(incTotal) + `</span>)</a>`)
		sb.WriteString(`<a href="/incidents/new">Report Incident</a>`)
		sb.WriteString(`<a href="/analytics">Analytics</a>`)
		sb.WriteString(`<a href="/account" data-sdspa-prefetch="off">Account</a>`)
		sb.WriteString(`</nav>`)
		sb.WriteString(`</header>`)
		sb.WriteString(`<div class="portal-grid">`)
		sb.WriteString(`<aside data-sdspa-outlet="sidebar" class="portal-sidebar">` + string(outlets["sidebar"]) + `</aside>`)
		sb.WriteString(`<main data-sdspa-outlet="main" class="portal-main">` + string(outlets["main"]) + `</main>`)
		sb.WriteString(`</div>`)
		sb.WriteString(`<div id="realtime-banner" role="status"></div>`)
		sb.WriteString(`</body></html>`)
		return sb.String(), nil
	}
	_ = a.Engine.RenderPage(w, r, p)
}

func (a *App) handleOverview(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	mainHTML := `<h1 id="main-heading">Operations Overview</h1>` +
		`<p>Server-driven single-page navigation with zero client framework dependencies and full non-JS progressive enhancement.</p>` +
		`<p><a id="goto-catalog-link" href="/catalog">Explore Service Catalog</a> · <a id="goto-analytics-link" href="/analytics">Open Analytics Module</a></p>`
	a.renderPortalPage(w, r, sdspa.Page{
		Title:        "Operations Overview — RawGo SDSPA",
		CanonicalURL: "http://localhost/",
		Meta:         map[string]string{"description": "RawGo SDSPA Operations Overview"},
		Outlets:      map[string]string{"main": mainHTML},
	})
}

func (a *App) handleCatalog(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	tier := strings.TrimSpace(r.URL.Query().Get("tier"))

	var rows strings.Builder
	matched := 0
	for _, svc := range a.services {
		if q != "" && !strings.Contains(strings.ToLower(svc.Name+" "+svc.Description), strings.ToLower(q)) {
			continue
		}
		if tier != "" && !strings.EqualFold(svc.Tier, tier) {
			continue
		}
		matched++
		fmt.Fprintf(&rows, `<li id="svc-card-%s"><strong><a href="/catalog/%s" data-sdspa-transition-name="hero-%s">%s</a></strong> <span>(%s · %s)</span><p>%s</p></li>`,
			html.EscapeString(svc.Slug),
			html.EscapeString(svc.Slug),
			html.EscapeString(svc.Slug),
			html.EscapeString(svc.Name),
			html.EscapeString(svc.Tier),
			html.EscapeString(svc.Owner),
			html.EscapeString(svc.Description),
		)
	}
	if matched == 0 {
		rows.WriteString(`<li class="empty-state">No services matched your filter.</li>`)
	}

	mainHTML := fmt.Sprintf(
		`<h1 id="main-heading">Service Catalog</h1>
		<form method="GET" action="/catalog" class="filter-form">
			<label for="catalog-q">Filter services</label>
			<input id="catalog-q" type="search" name="q" value="%s" autocomplete="off">
			<label for="catalog-tier">Tier</label>
			<select id="catalog-tier" name="tier">
				<option value="">All Tiers</option>
				<option value="Tier-0"%s>Tier-0</option>
				<option value="Tier-1"%s>Tier-1</option>
				<option value="Tier-2"%s>Tier-2</option>
			</select>
			<button type="submit">Apply Filter</button>
		</form>
		<ul id="catalog-list">%s</ul>`,
		html.EscapeString(q),
		selectedAttr(tier == "Tier-0"),
		selectedAttr(tier == "Tier-1"),
		selectedAttr(tier == "Tier-2"),
		rows.String(),
	)

	a.renderPortalPage(w, r, sdspa.Page{
		Title:        "Service Catalog — RawGo SDSPA",
		CanonicalURL: "http://localhost/catalog",
		Meta:         map[string]string{"description": "Browse platform services"},
		Outlets:      map[string]string{"main": mainHTML},
	})
}

func (a *App) handleCatalogDetail(w http.ResponseWriter, r *http.Request) {
	slug := strings.TrimPrefix(r.URL.Path, "/catalog/")
	var found *ServiceItem
	for i := range a.services {
		if a.services[i].Slug == slug {
			found = &a.services[i]
			break
		}
	}
	if found == nil {
		a.renderPortalPage(w, r, sdspa.Page{
			Title:   "Service Not Found — RawGo SDSPA",
			Status:  http.StatusNotFound,
			Outlets: map[string]string{"main": `<h1 id="main-heading">Service Not Found</h1><p><a href="/catalog">Back to Catalog</a></p>`},
		})
		return
	}

	mainHTML := fmt.Sprintf(
		`<article><h1 id="main-heading">%s</h1><p class="meta">Tier: %s · Owner: %s</p><p>%s</p><p><a href="/catalog" data-sdspa-transition="backward">Back to Service Catalog</a></p></article>`,
		html.EscapeString(found.Name),
		html.EscapeString(found.Tier),
		html.EscapeString(found.Owner),
		html.EscapeString(found.Description),
	)
	a.renderPortalPage(w, r, sdspa.Page{
		Title:        found.Name + " — RawGo SDSPA",
		CanonicalURL: "http://localhost/catalog/" + html.EscapeString(found.Slug),
		Meta:         map[string]string{"description": found.Description},
		Outlets:      map[string]string{"main": mainHTML},
	})
}

func (a *App) handleIncidentsIndex(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		a.handleIncidentSubmit(w, r)
		return
	}
	a.mu.RLock()
	list := make([]IncidentRecord, len(a.incidents))
	copy(list, a.incidents)
	a.mu.RUnlock()

	var items strings.Builder
	for i := len(list) - 1; i >= 0; i-- {
		inc := list[i]
		att := ""
		if inc.AttachmentName != "" {
			att = fmt.Sprintf(` <em>(attachment: %s, %d B)</em>`, html.EscapeString(inc.AttachmentName), inc.AttachmentSize)
		}
		fmt.Fprintf(&items, `<li id="inc-%d"><strong>#%d [%s]</strong> %s%s</li>`,
			inc.ID, inc.ID, html.EscapeString(inc.Severity), html.EscapeString(inc.Title), att)
	}

	mainHTML := fmt.Sprintf(
		`<h1 id="main-heading">Incident Log</h1><p><a href="/incidents/new">Report New Incident</a></p><ul id="incident-list">%s</ul>`,
		items.String(),
	)
	a.renderPortalPage(w, r, sdspa.Page{
		Title:       "Incident Log — RawGo SDSPA",
		CachePolicy: sdspa.CacheNoStore,
		Outlets:     map[string]string{"main": mainHTML},
		OOB: []sdspa.OOBSwap{
			{Target: "#incident-badge", Mode: sdspa.SwapInner, HTML: strconv.Itoa(len(list))},
		},
	})
}

func (a *App) handleIncidentForm(w http.ResponseWriter, r *http.Request) {
	a.renderIncidentFormWithErrors(w, r, http.StatusOK, "", "sev2", nil)
}

func (a *App) renderIncidentFormWithErrors(w http.ResponseWriter, r *http.Request, status int, titleVal, sevVal string, errs map[string]string) {
	var errSummary string
	if len(errs) > 0 {
		var lis strings.Builder
		for _, msg := range errs {
			lis.WriteString(`<li>` + html.EscapeString(msg) + `</li>`)
		}
		errSummary = `<div id="inc-error-summary" data-sdspa-error-summary class="error-box" role="alert"><h2>Please fix the following errors:</h2><ul>` + lis.String() + `</ul></div>`
	}

	titleInvalid := ""
	titleErrSpan := ""
	if msg, bad := errs["title"]; bad {
		titleInvalid = ` aria-invalid="true" aria-describedby="title-err"`
		titleErrSpan = `<span id="title-err" class="field-error">` + html.EscapeString(msg) + `</span>`
	}

	formHTML := fmt.Sprintf(
		`<h1 id="main-heading">Report Incident</h1>
		%s
		<form id="incident-form" method="POST" action="/incidents" enctype="multipart/form-data" novalidate>
			<div class="field">
				<label for="inc-title">Incident Summary</label>
				<input id="inc-title" type="text" name="title" value="%s" required minlength="6"%s>
				%s
			</div>
			<div class="field">
				<label for="inc-severity">Severity</label>
				<select id="inc-severity" name="severity">
					<option value="sev1"%s>SEV-1 Critical</option>
					<option value="sev2"%s>SEV-2 Major</option>
					<option value="sev3"%s>SEV-3 Minor</option>
				</select>
			</div>
			<div class="field">
				<label for="inc-log">Diagnostic Log (optional)</label>
				<input id="inc-log" type="file" name="logfile">
			</div>
			<button type="submit">Create Incident</button>
		</form>`,
		errSummary,
		html.EscapeString(titleVal),
		titleInvalid,
		titleErrSpan,
		selectedAttr(sevVal == "sev1"),
		selectedAttr(sevVal == "sev2"),
		selectedAttr(sevVal == "sev3"),
	)

	a.renderPortalPage(w, r, sdspa.Page{
		Title:       "Report Incident — RawGo SDSPA",
		Status:      status,
		CachePolicy: sdspa.CacheNoStore,
		Outlets:     map[string]string{"main": formHTML},
	})
}

func (a *App) handleIncidentSubmit(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 2<<20) // 2 MiB bounded form/upload limit
	ct := r.Header.Get("Content-Type")
	if strings.Contains(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			http.Error(w, "invalid multipart submission", http.StatusBadRequest)
			return
		}
	} else if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form submission", http.StatusBadRequest)
		return
	}

	title := strings.TrimSpace(r.FormValue("title"))
	sev := strings.TrimSpace(r.FormValue("severity"))
	if sev != "sev1" && sev != "sev2" && sev != "sev3" {
		sev = "sev2"
	}

	errs := make(map[string]string)
	if len(title) < 6 {
		errs["title"] = "Incident summary must be at least 6 characters."
	}
	if len(errs) > 0 {
		a.renderIncidentFormWithErrors(w, r, http.StatusUnprocessableEntity, title, sev, errs)
		return
	}

	var attName string
	var attSize int
	if r.MultipartForm != nil {
		if fhs := r.MultipartForm.File["logfile"]; len(fhs) > 0 {
			attName = fhs[0].Filename
			if f, err := fhs[0].Open(); err == nil {
				data, _ := io.ReadAll(io.LimitReader(f, 512<<10))
				attSize = len(data)
				_ = f.Close()
			}
		}
	}

	a.mu.Lock()
	newRec := IncidentRecord{
		ID:             len(a.incidents) + 1,
		Title:          title,
		Severity:       sev,
		AttachmentName: attName,
		AttachmentSize: attSize,
	}
	a.incidents = append(a.incidents, newRec)
	total := len(a.incidents)
	a.mu.Unlock()

	_, _ = a.Engine.PushOOB(sdspa.OOBSwap{
		Target: "#incident-badge",
		Mode:   sdspa.SwapInner,
		HTML:   strconv.Itoa(total),
	}, "global")
	_, _ = a.Engine.Invalidate("/incidents", false, "global")

	_ = sdspa.Redirect(w, r, "/incidents", http.StatusSeeOther)
}

func (a *App) handleAnalytics(w http.ResponseWriter, r *http.Request) {
	mainHTML := `<h1 id="main-heading">Analytics Telemetry</h1>` +
		`<div id="analytics-widget" class="analytics-panel" data-ready="pending">Loading page-specific analytics module…</div>` +
		`<p><a id="back-overview-link" href="/">Return to Overview</a></p>`
	a.renderPortalPage(w, r, sdspa.Page{
		Title: "Analytics Telemetry — RawGo SDSPA",
		Stylesheets: []sdspa.AssetRef{
			{Href: "/static/analytics.css", Required: true},
		},
		Scripts: []sdspa.AssetRef{
			{Src: "/static/analytics.js", Defer: true, Required: true},
		},
		Outlets: map[string]string{"main": mainHTML},
	})
}

// handleBrokenAssetPage intentionally declares a missing required page script (/static/missing-404.js)
// on SDSPA partial navigations to prove deterministic fallback to standard browser navigation!
func (a *App) handleBrokenAssetPage(w http.ResponseWriter, r *http.Request) {
	var scripts []sdspa.AssetRef
	modeLabel := "full-navigation-fallback"
	if sdspa.IsSPARequest(r) {
		scripts = []sdspa.AssetRef{
			{Src: "/static/missing-404.js", Required: true},
		}
		modeLabel = "spa-partial-attempt"
	}
	mainHTML := fmt.Sprintf(`<h1 id="main-heading">Resilient Asset Fallback</h1><p id="asset-render-mode" data-mode="%s">Rendered via %s.</p>`, modeLabel, modeLabel)
	a.renderPortalPage(w, r, sdspa.Page{
		Title:       "Resilient Asset Fallback — RawGo SDSPA",
		CachePolicy: sdspa.CacheNoStore,
		Scripts:     scripts,
		Outlets:     map[string]string{"main": mainHTML},
	})
}

func (a *App) handleAccount(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store, private")
	c, err := r.Cookie("demo_user")
	if err != nil || strings.TrimSpace(c.Value) == "" {
		a.renderPortalPage(w, r, sdspa.Page{
			Title:       "Sign In Required — RawGo SDSPA",
			Status:      http.StatusUnauthorized,
			CachePolicy: sdspa.CacheNoStore,
			Outlets: map[string]string{
				"main": `<h1 id="main-heading">Sign In Required</h1><form method="POST" action="/login-demo"><input type="hidden" name="user" value="operator"><button type="submit">Sign In as Operator</button></form>`,
			},
		})
		return
	}
	a.renderPortalPage(w, r, sdspa.Page{
		Title:       "Operator Account — RawGo SDSPA",
		CachePolicy: sdspa.CacheNoStore,
		Outlets: map[string]string{
			"main": fmt.Sprintf(`<h1 id="main-heading">Account: %s</h1><form method="POST" action="/logout"><button type="submit">Sign Out</button></form>`, html.EscapeString(c.Value)),
		},
	})
}

func (a *App) handleDemoLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	_ = r.ParseForm()
	user := strings.TrimSpace(r.FormValue("user"))
	if user == "" {
		user = "operator"
	}
	http.SetCookie(w, &http.Cookie{
		Name:     "demo_user",
		Value:    user,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	_ = sdspa.Redirect(w, r, "/account", http.StatusSeeOther)
}

func (a *App) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     "demo_user",
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	_ = sdspa.ForceReload(w, r, "/", false)
}

func (a *App) handlePortalCSS(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	_, _ = w.Write([]byte(`
body { font-family: system-ui, -apple-system, sans-serif; margin: 0; color: #0f172a; background: #f8fafc; }
.portal-header { display: flex; justify-content: space-between; align-items: center; padding: 0.85rem 1.5rem; background: #0f172a; color: #fff; }
.portal-nav a { color: #cbd5e1; margin-inline-start: 1rem; text-decoration: none; padding: 0.4rem 0.5rem; display: inline-block; min-block-size: 24px; }
.portal-nav a[aria-current="page"] { color: #fff; font-weight: 700; border-block-end: 2px solid #38bdf8; }
.portal-grid { display: grid; grid-template-columns: 240px 1fr; gap: 1.5rem; padding: 1.5rem; max-inline-size: 1200px; margin-inline: auto; }
.sidebar-card, .portal-main { background: #fff; border: 1px solid #e2e8f0; border-radius: 8px; padding: 1.25rem; }
.field { margin-block-end: 1rem; }
.field label { display: block; font-weight: 600; margin-block-end: 0.25rem; }
.field input, .field select, button { font-size: 1rem; padding: 0.55rem 0.75rem; min-block-size: 40px; }
.error-box { border: 2px solid #dc2626; background: #fef2f2; color: #991b1b; padding: 0.75rem 1rem; border-radius: 6px; margin-block-end: 1rem; }
.field-error { display: block; color: #b91c1c; font-size: 0.9rem; margin-block-start: 0.25rem; }
`))
}

func (a *App) handleAnalyticsCSS(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	_, _ = w.Write([]byte(`.analytics-panel { border-inline-start: 4px solid #0284c7; padding: 1rem; background: #f0f9ff; }`))
}

func (a *App) handleAnalyticsJS(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	_, _ = w.Write([]byte(`(() => {
  window.__ANALYTICS_SCRIPT_LOADS__ = (window.__ANALYTICS_SCRIPT_LOADS__ || 0) + 1;
  const activate = () => {
    const el = document.getElementById('analytics-widget');
    if (!el) return;
    el.setAttribute('data-ready', 'initialized');
    el.textContent = 'Analytics telemetry active (script loads: ' + window.__ANALYTICS_SCRIPT_LOADS__ + ')';
    window.RawGoSDSPA?.onCleanup(() => {
      window.__ANALYTICS_CLEANUPS__ = (window.__ANALYTICS_CLEANUPS__ || 0) + 1;
    });
  };
  activate();
  window.RawGoSDSPA?.on('afterNavigate', () => activate());
})();
`))
}

func selectedAttr(cond bool) string {
	if cond {
		return " selected"
	}
	return ""
}
