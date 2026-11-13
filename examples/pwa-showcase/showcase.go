package pwashowcase

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/primitives/pwa"
)

// InspectionRecord represents a field equipment inspection item that supports
// optimistic concurrency (`Version`) and idempotent offline outbox synchronization.
type InspectionRecord struct {
	ID          string    `json:"id"`
	Station     string    `json:"station"`
	Status      string    `json:"status"` // "nominal", "maintenance-required", "critical"
	Notes       string    `json:"notes"`
	Version     int       `json:"version"`
	UpdatedBy   string    `json:"updated_by"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// App is a standalone ordinary-Go (`net/http`) application consuming `github.com/ericsonweah/rawgo/primitives/pwa`
// directly without the RawGo MVC framework.
type App struct {
	PWA     *pwa.Engine
	handler http.Handler

	mu          sync.RWMutex
	records     map[string]*InspectionRecord
	order       []string
	writeCount  int
}

// NewApp constructs a standalone Field Inspection PWA application.
func NewApp(vapidKeys pwa.VAPIDKeys, allowLoopbackPush bool) (*App, error) {
	if vapidKeys.PrivateKey == "" {
		var err error
		vapidKeys, err = pwa.GenerateVAPIDKeys()
		if err != nil {
			return nil, err
		}
	}

	app := &App{
		records: make(map[string]*InspectionRecord),
	}
	app.seedRecords()

	eng, err := pwa.NewEngine(pwa.Config{
		Namespace:        "rawgo-field-inspector",
		AppVersion:       "v1.0.0",
		Endpoint:         "/_pwa",
		IconPrimaryColor: "#0f172a",
		IconAccentColor:  "#2563eb",
		IconMonogram:     "FI",
		Manifest: pwa.Manifest{
			Name:            "RawGo Field Inspector",
			ShortName:       "Inspector",
			Description:     "Standalone offline-capable field equipment inspection application",
			Scope:           "/",
			StartURL:        "/",
			Display:         pwa.DisplayStandalone,
			ThemeColor:      "#0f172a",
			BackgroundColor: "#0f172a",
			Categories:      []string{"productivity", "utilities"},
			Shortcuts: []pwa.ShortcutItem{
				{
					Name:        "Inspection Log",
					ShortName:   "Inspections",
					Description: "View and queue equipment inspections",
					URL:         "/",
				},
			},
		},
		ServiceWorker: pwa.ServiceWorkerConfig{
			Enabled:          true,
			ActivationPolicy: pwa.ActivationPrompt,
			Precache: []pwa.PrecacheEntry{
				{URL: "/", Revision: "v1.0.0", ExpectedType: "text/html"},
				{URL: "/_pwa/offline.html", Revision: "v1.0.0", ExpectedType: "text/html"},
				{URL: "/_pwa/client.css", Revision: "v1.0.0", ExpectedType: "text/css"},
				{URL: "/_pwa/client.js", Revision: "v1.0.0", ExpectedType: "application/javascript"},
			},
			Rules: []pwa.CacheRule{
				{
					Name:             "public-inspections-catalog",
					PathPrefix:       "/api/inspections",
					ResourceClass:    pwa.ResourceAPI,
					Strategy:         pwa.StrategyNetworkFirst,
					NetworkTimeoutMS: 2000,
					MaxEntries:       20,
					MaxAgeSeconds:    600,
				},
				{
					Name:             "shell-documents",
					PathPrefix:       "/",
					ResourceClass:    pwa.ResourceDocument,
					Strategy:         pwa.StrategyNetworkFirst,
					NetworkTimeoutMS: 2500,
					MaxEntries:       15,
					MaxAgeSeconds:    1800,
				},
			},
		},
		Outbox: pwa.OutboxConfig{
			Enabled:       true,
			ClearOnLogout: true,
			Operations: []pwa.OutboxOperationSpec{
				{
					Name:           "inspection.update",
					Method:         http.MethodPost,
					PathPrefix:     "/api/inspections/update",
					RequireAuth:    true,
					ConflictPolicy: pwa.ConflictManual,
				},
			},
		},
		Push: pwa.PushConfig{
			Enabled:               true,
			VAPIDSubject:          "mailto:fieldops@rawgo.local",
			VAPIDKeys:             vapidKeys,
			AllowLoopbackPushTest: allowLoopbackPush,
		},
		ExtractPrincipal: func(r *http.Request) string {
			if u := strings.TrimSpace(r.Header.Get("X-Inspector-ID")); u != "" {
				return u
			}
			if c, err := r.Cookie("inspector_id"); err == nil && strings.TrimSpace(c.Value) != "" {
				return strings.TrimSpace(c.Value)
			}
			return "inspector-default"
		},
		ExtractCSRFToken: func(r *http.Request) string {
			return "csrf-fieldops-token"
		},
	})
	if err != nil {
		return nil, err
	}
	app.PWA = eng

	mux := http.NewServeMux()
	mux.HandleFunc("/", app.handleIndex)
	mux.HandleFunc("/api/inspections", app.handleListInspections)
	mux.HandleFunc("/api/inspections/update", app.handleUpdateInspection)
	mux.HandleFunc("/api/push/notify", app.handleSendPushAlert)
	mux.HandleFunc("/api/admin/kill-switch", app.handleToggleKillSwitch)

	app.handler = eng.Wrap(mux)
	return app, nil
}

func (a *App) seedRecords() {
	now := time.Date(2026, 11, 6, 9, 0, 0, 0, time.UTC)
	initial := []*InspectionRecord{
		{
			ID:        "sub-101",
			Station:   "North Ridge Substation #101",
			Status:    "nominal",
			Notes:     "Primary coolant loop and telemetry verified.",
			Version:   1,
			UpdatedBy: "inspector-default",
			UpdatedAt: now,
		},
		{
			ID:        "sub-204",
			Station:   "Harbor Switching Yard #204",
			Status:    "maintenance-required",
			Notes:     "Breaker B2 contact wear scheduled for replacement.",
			Version:   2,
			UpdatedBy: "inspector-default",
			UpdatedAt: now,
		},
	}
	for _, rec := range initial {
		a.records[rec.ID] = rec
		a.order = append(a.order, rec.ID)
	}
}

// ServeHTTP implements http.Handler.
func (a *App) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.handler.ServeHTTP(w, r)
}

// Shutdown cleanly closes resources owned by the showcase application.
func (a *App) Shutdown(ctx context.Context) error {
	return a.PWA.Shutdown(ctx)
}

func (a *App) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	a.mu.RLock()
	var rows strings.Builder
	for _, id := range a.order {
		rec := a.records[id]
		rows.WriteString(fmt.Sprintf(
			`<tr><td><code>%s</code></td><td>%s</td><td><strong>%s</strong></td><td>v%d</td><td>%s</td></tr>`,
			html.EscapeString(rec.ID),
			html.EscapeString(rec.Station),
			html.EscapeString(rec.Status),
			rec.Version,
			html.EscapeString(rec.Notes),
		))
	}
	a.mu.RUnlock()

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	doc := fmt.Sprintf(`<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>RawGo Field Inspector — Standalone PWA Showcase</title>
  %s
  <style>
    body { font-family: system-ui, -apple-system, sans-serif; margin: 0; padding: 1.5rem; background: #0f172a; color: #f8fafc; }
    header { display: flex; justify-content: space-between; align-items: center; flex-wrap: wrap; gap: 1rem; margin-bottom: 1.5rem; }
    .card { background: #1e293b; border: 1px solid #334155; border-radius: 0.75rem; padding: 1.25rem; margin-bottom: 1.25rem; }
    table { width: 100%%; border-collapse: collapse; margin-top: 0.75rem; }
    th, td { text-align: left; padding: 0.65rem; border-bottom: 1px solid #334155; }
    label { display: block; margin-top: 0.75rem; font-weight: 600; font-size: 0.875rem; }
    input, select, textarea { width: 100%%; max-width: 28rem; padding: 0.5rem; margin-top: 0.25rem; border-radius: 0.375rem; border: 1px solid #475569; background: #0f172a; color: #f8fafc; }
  </style>
</head>
<body>
  <header>
    <div>
      <h1 style="margin:0;font-size:1.5rem;">RawGo Field Inspector</h1>
      <p style="margin:0.25rem 0 0 0;color:#94a3b8;font-size:0.875rem;">Standalone net/http + rawgo-pwa Showcase</p>
    </div>
    %s
  </header>
  <main>
    <section class="card" aria-labelledby="stations-heading">
      <h2 id="stations-heading" style="margin-top:0;">Substation Inspection Ledger</h2>
      <table>
        <thead>
          <tr><th>ID</th><th>Station</th><th>Status</th><th>Version</th><th>Notes</th></tr>
        </thead>
        <tbody>%s</tbody>
      </table>
    </section>

    <section class="card" aria-labelledby="form-heading">
      <h2 id="form-heading" style="margin-top:0;">Record Field Inspection (Offline Outbox Enabled)</h2>
      <form method="POST" action="/api/inspections/update" data-pwa-outbox="inspection.update" data-pwa-description="Update Substation Inspection">
        <label for="station-id">Station ID</label>
        <input id="station-id" name="id" value="sub-101" required>

        <label for="station-status">Operational Status</label>
        <select id="station-status" name="status">
          <option value="nominal">Nominal</option>
          <option value="maintenance-required">Maintenance Required</option>
          <option value="critical">Critical Alert</option>
        </select>

        <label for="station-notes">Inspector Notes</label>
        <textarea id="station-notes" name="notes" rows="3" required>Routine thermal scan completed.</textarea>

        <div style="margin-top:1rem;">
          <button type="submit" class="rawgo-pwa-btn rawgo-pwa-btn-primary">Save Inspection Report</button>
        </div>
      </form>
    </section>
  </main>
</body>
</html>`, a.PWA.HeadHTML(""), a.PWA.StatusWidgetHTML(), rows.String())
	_, _ = w.Write([]byte(doc))
}

func (a *App) handleListInspections(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	a.mu.RLock()
	list := make([]InspectionRecord, 0, len(a.order))
	for _, id := range a.order {
		list = append(list, *a.records[id])
	}
	writes := a.writeCount
	a.mu.RUnlock()

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"inspections": list,
		"write_count": writes,
	})
}

func (a *App) handleUpdateInspection(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}

	var input struct {
		ID          string `json:"id"`
		Station     string `json:"station"`
		Status      string `json:"status"`
		Notes       string `json:"notes"`
		BaseVersion int    `json:"base_version"`
	}

	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.Contains(ct, "application/x-www-form-urlencoded") {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "Bad Form", http.StatusBadRequest)
			return
		}
		input.ID = strings.TrimSpace(r.FormValue("id"))
		input.Station = strings.TrimSpace(r.FormValue("station"))
		input.Status = strings.TrimSpace(r.FormValue("status"))
		input.Notes = strings.TrimSpace(r.FormValue("notes"))
		if bv := strings.TrimSpace(r.FormValue("base_version")); bv != "" {
			input.BaseVersion, _ = strconv.Atoi(bv)
		}
	} else {
		if err := json.NewDecoder(io.LimitReader(r.Body, 32768)).Decode(&input); err != nil {
			http.Error(w, "Invalid JSON", http.StatusBadRequest)
			return
		}
	}

	if hdrBV := strings.TrimSpace(r.Header.Get(pwa.HeaderBaseVersion)); hdrBV != "" {
		cleanBV := strings.TrimPrefix(hdrBV, "v")
		if parsed, err := strconv.Atoi(cleanBV); err == nil {
			input.BaseVersion = parsed
		}
	}

	if input.ID == "" {
		http.Error(w, "Missing station id", http.StatusBadRequest)
		return
	}
	if input.Status == "" {
		input.Status = "nominal"
	}

	forceOverwrite := r.Header.Get(pwa.HeaderOutboxForce) == "true"

	a.mu.Lock()
	existing, exists := a.records[input.ID]
	if exists && input.BaseVersion > 0 && input.BaseVersion != existing.Version && !forceOverwrite {
		serverSnapshot := *existing
		a.mu.Unlock()
		pwa.WriteConflict(w, pwa.ConflictDetail{
			OperationID:       pwa.ExtractOperationID(r),
			EntityID:          input.ID,
			ClientBaseVersion: fmt.Sprintf("v%d", input.BaseVersion),
			ServerVersion:     fmt.Sprintf("v%d", serverSnapshot.Version),
			ConflictFields:    []string{"status", "notes"},
			ServerRecord: map[string]any{
				"id":      serverSnapshot.ID,
				"station": serverSnapshot.Station,
				"status":  serverSnapshot.Status,
				"notes":   serverSnapshot.Notes,
				"version": serverSnapshot.Version,
			},
			Message: fmt.Sprintf("Station %s is already at v%d on server (queued edit was based on v%d)", input.ID, serverSnapshot.Version, input.BaseVersion),
		})
		return
	}

	var updated *InspectionRecord
	if exists {
		existing.Status = input.Status
		existing.Notes = input.Notes
		if input.Station != "" {
			existing.Station = input.Station
		}
		existing.Version++
		existing.UpdatedAt = time.Now().UTC()
		updated = existing
	} else {
		stationName := input.Station
		if stationName == "" {
			stationName = "Field Station " + input.ID
		}
		updated = &InspectionRecord{
			ID:        input.ID,
			Station:   stationName,
			Status:    input.Status,
			Notes:     input.Notes,
			Version:   1,
			UpdatedBy: "inspector-default",
			UpdatedAt: time.Now().UTC(),
		}
		a.records[input.ID] = updated
		a.order = append(a.order, input.ID)
	}
	a.writeCount++
	snapshot := *updated
	a.mu.Unlock()

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("ETag", fmt.Sprintf(`"v%d"`, snapshot.Version))
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status":     "saved",
		"inspection": snapshot,
	})
}

func (a *App) handleSendPushAlert(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		PrincipalID string `json:"principal_id"`
		Title       string `json:"title"`
		Body        string `json:"body"`
		URL         string `json:"url"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil {
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return
	}
	if req.PrincipalID == "" {
		req.PrincipalID = "inspector-default"
	}
	if req.Title == "" {
		req.Title = "Field Dispatch Alert"
	}
	if req.URL == "" {
		req.URL = "/"
	}

	results, err := a.PWA.Push.SendToPrincipal(r.Context(), req.PrincipalID, pwa.PushMessage{
		Title:      req.Title,
		Body:       req.Body,
		URL:        req.URL,
		TTLSeconds: 1800,
		Urgency:    pwa.UrgencyHigh,
	})
	if err != nil {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusBadGateway)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error":   err.Error(),
			"results": results,
		})
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status":  "accepted_by_push_service",
		"results": results,
	})
}

func (a *App) handleToggleKillSwitch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	active := r.URL.Query().Get("active") == "1" || r.URL.Query().Get("active") == "true"
	a.PWA.SetKillSwitch(active)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"kill_switch_active": a.PWA.IsKillSwitchActive(),
	})
}
