// Command css-showcase demonstrates standalone usage of github.com/ericsonweah/rawgo/primitives/css
// in an ordinary Go net/http application without importing RawGo MVC or any other primitive.
package main

import (
	"encoding/json"
	"fmt"
	"html"
	"log"
	"net/http"
	"os"
	"strings"

	"github.com/ericsonweah/rawgo/primitives/css"
)

func buildMux() (http.Handler, error) {
	brandTheme, err := css.BuildThemeCSS(css.ThemeConfig{
		Selector: "[data-brand=\"teal\"]",
		SharedTokens: map[string]string{
			"--raw-radius-md": "0.625rem",
		},
		LightTokens: map[string]string{
			"--raw-primary":       "#0f766e",
			"--raw-primary-hover": "#115e59",
		},
		DarkTokens: map[string]string{
			"--raw-primary":       "#2dd4bf",
			"--raw-primary-hover": "#5eead4",
		},
	})
	if err != nil {
		return nil, err
	}

	bundle, err := css.BuildBundle(css.BundleOptions{
		Profile:         css.ProfileFull,
		AppendCustomCSS: brandTheme,
	})
	if err != nil {
		return nil, err
	}

	cssHandler, err := css.NewHandler(css.HandlerOptions{
		Prefix: "/assets",
		Bundle: bundle,
	})
	if err != nil {
		return nil, err
	}

	mux := http.NewServeMux()
	mux.Handle("/assets/", cssHandler)

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		renderDashboard(w, cssHandler.PrimaryURL(), "", "")
	})

	mux.HandleFunc("/validate", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		serviceName := strings.TrimSpace(r.FormValue("service_name"))
		if len(serviceName) < 3 {
			w.WriteHeader(http.StatusUnprocessableEntity)
			renderDashboard(w, cssHandler.PrimaryURL(), serviceName, "Service name must be at least 3 characters.")
			return
		}
		renderDashboard(w, cssHandler.PrimaryURL(), serviceName, "")
	})

	mux.HandleFunc("/coexistence", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <meta name="text-scale" content="scale">
  <title>rawgo-css Coexistence Showcase</title>
  <style>
    .legacy-host-box {
      font-family: Georgia, serif;
      background: #fef9c3;
      color: #713f12;
      padding: 16px;
      border: 2px dotted #a16207;
    }
  </style>
  <link rel="stylesheet" href="/assets/rawgo-scoped.css">
</head>
<body data-raw-coexist="scoped">
  <div class="legacy-host-box">
    <h1>Legacy Host Application Header (Unscoped)</h1>
    <p>This section is outside <code>.raw-scope</code> and preserves its legacy stylesheet untouched.</p>
  </div>

  <main class="raw-scope raw-container" data-brand="teal">
    <article class="raw-card">
      <h2>Scoped RawGo Island (<code>.raw-scope</code>)</h2>
      <p>Inside <code>.raw-scope</code>, rawgo-css tokens, reset, and components apply cleanly.</p>
      <div class="raw-cluster">
        <button class="raw-btn" type="button">Brand Action</button>
        <span class="raw-badge raw-badge-success"><span class="raw-status-dot"></span>Isolated</span>
      </div>
    </article>
  </main>
</body>
</html>`)
	})

	mux.HandleFunc("/api/stats", func(w http.ResponseWriter, r *http.Request) {
		stats, err := css.Analyze(bundle.CSS)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		contrast, err := css.VerifyDefaultTokenContrast()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"version":        css.Version,
			"etag":           bundle.ETag,
			"fingerprint":    bundle.FingerprintFilename,
			"gzip_size":      bundle.GzipSize,
			"stats":          stats,
			"contrast_count": len(contrast),
		})
	})

	return mux, nil
}

func renderDashboard(w http.ResponseWriter, stylesheetURL, oldService, errMsg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	ariaInvalid := ""
	errorVisibleClass := ""
	if errMsg != "" {
		ariaInvalid = `aria-invalid="true"`
		errorVisibleClass = "is-visible"
	}
	_, _ = fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <meta name="text-scale" content="scale">
  <title>RawGo Native CSS Showcase</title>
  <link rel="stylesheet" href="%s">
</head>
<body>
  <a class="raw-skip-link" href="#main-content">Skip to main content</a>
  <header>
    <nav class="raw-nav" aria-label="Primary Navigation">
      <a class="raw-nav-brand" href="/">RawGo CSS</a>
      <ul class="raw-nav-links">
        <li><a class="raw-nav-link" href="/" aria-current="page">Dashboard</a></li>
        <li><a class="raw-nav-link" href="/coexistence">Coexistence</a></li>
        <li><a class="raw-nav-link" href="/api/stats">Stats JSON</a></li>
      </ul>
    </nav>
  </header>

  <main id="main-content" class="raw-container raw-stack">
    <div class="raw-alert raw-alert-info" role="status">
      <strong>Zero-Dependency Native CSS:</strong> Cascade layers (<code>@layer</code>), <code>light-dark()</code> tokens, and <code>@container</code> responsive tables.
    </div>

    <div class="raw-grid-2">
      <section class="raw-card raw-theme-light" aria-labelledby="form-heading">
        <div class="raw-card-header">
          <h2 id="form-heading" class="raw-m-0">Provision Service (Light Scope)</h2>
          <span class="raw-badge raw-badge-info">Light</span>
        </div>
        <form method="POST" action="/validate" novalidate>
          <div class="raw-field">
            <label class="raw-label" for="service_name">Service Identifier</label>
            <p id="service-hint" class="raw-hint">Enter at least 3 lowercase alphanumeric characters.</p>
            <input id="service_name" name="service_name" class="raw-input" type="text" required minlength="3"
                   value="%s" aria-describedby="service-hint service-error" %s>
            <span id="service-error" class="raw-error %s" role="alert">%s</span>
          </div>
          <div class="raw-cluster">
            <button class="raw-btn" type="submit">Validate &amp; Save</button>
            <button class="raw-btn raw-btn-secondary" type="button" disabled>Disabled Action</button>
          </div>
        </form>
      </section>

      <section class="raw-card raw-theme-dark" data-brand="teal" aria-labelledby="dark-heading">
        <div class="raw-card-header">
          <h2 id="dark-heading" class="raw-m-0">Brand Dark Scope Island</h2>
          <span class="raw-badge raw-badge-success"><span class="raw-status-dot"></span>Active</span>
        </div>
        <p>Simultaneous dark theme scope with custom <code>[data-brand="teal"]</code> token overrides.</p>
        <div class="raw-alert raw-alert-warning" dir="rtl">
          تنبيه: خصائص منطقية كاملة لدعم اللغة العربية (RTL).
        </div>
      </section>
    </div>

    <section class="raw-card" aria-labelledby="table-heading">
      <h2 id="table-heading">Responsive Cluster Telemetry</h2>
      <div class="raw-table-wrapper" tabindex="0" role="region" aria-labelledby="table-heading">
        <table class="raw-table" style="--label-1: 'Node'; --label-2: 'Region'; --label-3: 'Status'; --label-4: 'Latency';">
          <thead>
            <tr>
              <th scope="col">Node</th>
              <th scope="col">Region</th>
              <th scope="col">Status</th>
              <th scope="col" data-numeric="true">Latency</th>
            </tr>
          </thead>
          <tbody>
            <tr>
              <th scope="row">edge-us-east-1</th>
              <td>us-east</td>
              <td><span class="raw-badge raw-badge-success">Healthy</span></td>
              <td data-numeric="true">4.2 ms</td>
            </tr>
            <tr aria-selected="true">
              <th scope="row">edge-eu-west-1</th>
              <td>eu-west</td>
              <td><span class="raw-badge raw-badge-warning">Degraded</span></td>
              <td data-numeric="true">48.9 ms</td>
            </tr>
          </tbody>
        </table>
      </div>
    </section>
  </main>
</body>
</html>`, html.EscapeString(stylesheetURL), html.EscapeString(oldService), ariaInvalid, errorVisibleClass, html.EscapeString(errMsg))
}

func main() {
	mux, err := buildMux()
	if err != nil {
		log.Fatal(err)
	}
	addr := "127.0.0.1:8094"
	if envAddr := strings.TrimSpace(os.Getenv("ADDR")); envAddr != "" {
		addr = envAddr
	}
	log.Printf("rawgo-css showcase listening on http://%s", addr)
	log.Fatal(http.ListenAndServe(addr, mux))
}
