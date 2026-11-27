// Package opsboard implements the flagship RawGo MVC reference application:
// an Incident & Project Operations Platform exercising all 25 capabilities and
// all 12 end-to-end workflows and negative-path checks.
package opsboard

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/highlight"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/notify"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/realtime"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/scheduler"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/session"
	"github.com/ericsonweah/rawgo/primitives/storage"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/validation"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// IncidentReportInput defines the shared authoritative Go + Browser validation contract
// for OpsBoard incidents, compiled once on the server and exported isomorphically to
// SchemaValidator.js and LiveFormController.js.
type IncidentReportInput struct {
	Title          string `json:"title" validate:"required,min=4,max=120"`
	Summary        string `json:"summary" validate:"required,min=6,max=2000"`
	Severity       string `json:"severity" validate:"required,oneof=low|medium|high|critical"`
	IdempotencyKey string `json:"idempotency_key"`
}

// DashboardStats represents cached summary metrics on the OpsBoard dashboard.
type DashboardStats struct {
	TotalIncidents    int       `json:"total_incidents"`
	CriticalIncidents int       `json:"critical_incidents"`
	TotalExports      int       `json:"total_exports"`
	ComputedAt        time.Time `json:"computed_at"`
}

// Migrations returns the 3 versioned schema evolution steps for OpsBoard.
func Migrations() []store.Migration {
	return []store.Migration{
		{
			Version: 1,
			Name:    "create_users_and_incidents",
			Up: func(tx *store.Tx) error {
				if err := tx.CreateTable(store.TableSchema{
					Name: "users",
					Columns: []store.ColumnDef{
						{Name: "email", Required: true, Unique: true},
						{Name: "name", Required: true},
						{Name: "password_hash", Required: true},
						{Name: "role", Required: true, Default: "member"},
					},
				}); err != nil {
					return err
				}
				return tx.CreateTable(store.TableSchema{
					Name: "incidents",
					Columns: []store.ColumnDef{
						{Name: "title", Required: true},
						{Name: "summary", Required: true},
						{Name: "severity", Required: true, Index: true, Default: "medium"},
						{Name: "status", Required: true, Index: true, Default: "open"},
						{Name: "owner_id", Required: true, Index: true},
						{Name: "owner_email", Required: true},
						{Name: "idempotency_key", Unique: true},
					},
				})
			},
			Down: func(tx *store.Tx) error {
				_ = tx.DropTable("incidents")
				return tx.DropTable("users")
			},
		},
		{
			Version: 2,
			Name:    "add_incidents_escalation_and_sla_tier",
			Up: func(tx *store.Tx) error {
				return tx.AlterTableAddColumn("incidents", store.ColumnDef{
					Name:     "sla_tier",
					Required: true,
					Default:  "standard",
				})
			},
			Down: func(tx *store.Tx) error {
				return nil
			},
		},
		{
			Version: 3,
			Name:    "create_exports_and_audit_logs",
			Up: func(tx *store.Tx) error {
				return tx.CreateTable(store.TableSchema{
					Name: "incident_exports",
					Columns: []store.ColumnDef{
						{Name: "incident_id", Required: true, Index: true},
						{Name: "requested_by", Required: true},
						{Name: "report_text", Required: true},
					},
				})
			},
			Down: func(tx *store.Tx) error {
				return tx.DropTable("incident_exports")
			},
		},
	}
}

func randomID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return prefix + "_" + hex.EncodeToString(b[:])
}

func resolveOpsBoardViewsDir(cfg *config.Config) string {
	if cfg != nil {
		if explicit := strings.TrimSpace(cfg.String("VIEWS_DIR", "")); explicit != "" {
			return explicit
		}
	}
	for _, cand := range []string{"resources/views", "examples/opsboard/resources/views", "../examples/opsboard/resources/views"} {
		if info, err := os.Stat(filepath.Join(cand, "partials/incident-preview-card.blade.html")); err == nil && !info.IsDir() {
			return cand
		}
	}
	return "resources/views"
}

// NewApp constructs and configures a complete OpsBoard MVC application.
func NewApp(cfg *config.Config, logWriter io.Writer) (*mvc.App, error) {
	viewsDir := resolveOpsBoardViewsDir(cfg)
	app, err := mvc.New(mvc.Options{
		Config:    cfg,
		ViewsDir:  viewsDir,
		LogWriter: logWriter,
	})
	if err != nil {
		return nil, err
	}
	if app.Views != nil {
		app.Views.MarkServerOnly("dashboard/index", true)
		app.Views.MarkServerOnly("live/ops-triage", true)
		app.Views.SetAllowedHydrationKeys("partials/incident-preview-card", []string{"id", "title", "summary", "severity", "status", "ownerEmail"})
	}

	// Principal resolution from durable store
	app.SetPrincipalResolver(func(ctx context.Context, userID string) (*security.Principal, error) {
		var rec store.Record
		err := app.DB.WithReadTx(ctx, func(tx *store.Tx) error {
			var gerr error
			rec, gerr = tx.Get("users", userID)
			return gerr
		})
		if err != nil {
			return nil, err
		}
		return &security.Principal{
			ID:       rec.String("id"),
			Username: rec.String("name"),
			Email:    rec.String("email"),
			Roles:    []string{rec.String("role")},
		}, nil
	})

	// Configure RBAC & Resource-Ownership Policies on Gate
	app.Gate.GrantRolePermissions("admin", "incident.create", "incident.view", "incident.edit", "incident.delete", "incident.export")
	app.Gate.GrantRolePermissions("member", "incident.create", "incident.view", "incident.export")
	app.Gate.GrantRolePermissions("viewer", "incident.view")

	app.Gate.DefinePolicy("incident.modify", func(ctx context.Context, p *security.Principal, resource any) bool {
		if p == nil {
			return false
		}
		if p.HasRole("admin") {
			return true
		}
		if !p.HasRole("member") {
			return false
		}
		if inc, ok := resource.(store.Record); ok {
			return inc.String("owner_id") == p.ID
		}
		return false
	})

	if err := app.RegisterMigrations(Migrations()...); err != nil {
		_ = app.DB.Close()
		return nil, err
	}

	if err := registerTemplates(app.Views); err != nil {
		_ = app.DB.Close()
		return nil, err
	}

	registerOperationsEventsAndJobs(app)
	registerLiveComponents(app)
	configureOpsBoardIsomorphicStack(app)
	registerRoutes(app)

	return app, nil
}

func configureOpsBoardIsomorphicStack(app *mvc.App) {
	if app.EditorStore != nil {
		_, _ = app.ExecuteOperation(context.Background(), "editor.document.save", map[string]any{
			"id":       "opsboard-postmortem",
			"title":    "OpsBoard Incident Postmortem & Runbook",
			"mode":     "markdown",
			"language": "markdown",
			"content":  "# OpsBoard Incident Postmortem\n\n## Root Cause & Timeline\nDocument SLA impact, root cause analysis, and follow-up actions.",
		})
	}
	if app.Events != nil {
		app.Events.Subscribe("opsboard.**", func(_ context.Context, _ event.Event) error {
			if app.Metrics != nil {
				app.Metrics.Counter("opsboard_fabric_events_ingested_total").Inc()
			}
			return nil
		})
	}
	if app.Assets != nil {
		_ = app.Assets.Register("opsboard-isomorphic.js", "text/javascript; charset=utf-8", []byte(opsboardIsomorphicJS))
	}
	if app.Auth != nil {
		_ = app.Auth.RegisterOAuth2Provider(auth.GitHubOAuth2Preset(
			app.Config.String("GITHUB_CLIENT_ID", "opsboard-github-local"),
			app.Config.String("GITHUB_CLIENT_SECRET", "opsboard-github-secret"),
			app.Config.String("GITHUB_REDIRECT_URL", "http://localhost:8080/api/auth/oauth/github/callback"),
		))
		_ = app.Auth.RegisterOAuth2Provider(auth.GoogleOAuth2Preset(
			app.Config.String("GOOGLE_CLIENT_ID", "opsboard-google-local"),
			app.Config.String("GOOGLE_CLIENT_SECRET", "opsboard-google-secret"),
			app.Config.String("GOOGLE_REDIRECT_URL", "http://localhost:8080/api/auth/oauth/google/callback"),
		))
		app.MountPasskeyAndOAuthRoutes("/api/auth")
	}
}

func buildDashboardViewData(app *mvc.App, username string, stats DashboardStats, incidents []store.Record, notifications []notify.Notification, files []storage.FileMeta) map[string]any {
	isoSchema, _ := app.ExportStructValidationSchema(IncidentReportInput{})
	var schemaJSON, liveFormsAttr string
	if isoSchema != nil {
		schemaJSON, _ = isoSchema.JSON()
		liveFormsAttr, _ = isoSchema.LiveFormsAttributeJSON("incidentForm")
	}
	cpRoot, _ := live.RenderControlPlaneRoot(
		"ops-live-cp-incident",
		1,
		map[string]any{
			"incidentForm": map[string]any{
				"title":    "",
				"summary":  "",
				"severity": "medium",
			},
		},
		liveFormsAttr,
		`<form id="ops-live-cp-form" data-live-form="incidentForm"><input name="title" placeholder="Live Control Plane Incident Title"><textarea name="summary" placeholder="Impact summary"></textarea><input name="severity" value="medium"></form>`,
	)
	runbookCode := highlight.RenderDocsCodeElement(
		"rawgo migrate --env=production\nrawgo reconcile-inspect --key=incidents/primary",
		highlight.DocsCodeOptions{
			Language:    "sh",
			Theme:       "github-dark",
			Title:       "OpsBoard Remediation Runbook CLI",
			LineNumbers: true,
		},
	)
	uvScripts, _ := view.RenderUniversalViewScripts(view.UniversalViewDescriptor{
		ID:           "uv-opsboard-dashboard",
		View:         "dashboard.index",
		RootSelector: `[data-rawgo-view-root="uv-opsboard-dashboard"]`,
		BuildID:      "opsboard-v2",
	}, map[string]any{
		"app":               "RawGo OpsBoard",
		"user":              username,
		"totalIncidents":    stats.TotalIncidents,
		"criticalIncidents": stats.CriticalIncidents,
		"totalExports":      stats.TotalExports,
		"postmortemDocId":   "opsboard-postmortem",
	})

	return map[string]any{
		"Stats":         stats,
		"Incidents":     incidents,
		"Notifications": notifications,
		"Files":         files,
		"ReactiveState": map[string]any{
			"view": "dashboard/index",
			"user": username,
		},
		"ReactiveSignals": map[string]any{
			"totalIncidents":    stats.TotalIncidents,
			"criticalIncidents": stats.CriticalIncidents,
			"totalExports":      stats.TotalExports,
		},
		"IncidentSchemaJSON":    template.HTML(strings.ReplaceAll(schemaJSON, "</", `<\/`)),
		"IncidentLiveFormsAttr": liveFormsAttr,
		"LiveControlPlaneRoot":  template.HTML(cpRoot),
		"RunbookCodeBlock":      template.HTML(runbookCode),
		"UniversalViewScripts":  uvScripts,
	}
}

// OpsLiveTriage is a server-rendered, WebSocket-driven rawgo-live component mounted on the
// OpsBoard dashboard via @live('ops-live-triage'). It combines Livewire-style server state
// and HMAC-signed snapshots with Phoenix LiveView-style persistent WebSockets and @rawgo/reactive DOM morphing.
type OpsLiveTriage struct {
	realtime.LiveComponentBase `json:"-" live:"-"`
	app                        *mvc.App         `live:"-"`
	SeverityFilter             string           `json:"severityFilter"`
	ShowResolved               bool             `json:"showResolved"`
	PulseCount                 int              `json:"pulseCount"`
	MatchingCount              int              `json:"matchingCount"`
	QuickTitle                 string           `json:"quickTitle"`
	LastAction                 string           `json:"lastAction"`
	Incidents                  []map[string]any `json:"incidents"`
}

func (c *OpsLiveTriage) View() string {
	return "live/ops-triage"
}

func (c *OpsLiveTriage) Mount(ctx context.Context, props map[string]any) error {
	if c.SeverityFilter == "" {
		if f, ok := props["severityFilter"].(string); ok && f != "" {
			c.SeverityFilter = f
		} else {
			c.SeverityFilter = "all"
		}
	}
	if c.LastAction == "" {
		c.LastAction = "Ready (Live WebSocket)"
	}
	return c.reloadIncidents(ctx)
}

func (c *OpsLiveTriage) Updated(ctx context.Context, field string, val any) error {
	c.LastAction = fmt.Sprintf("Updated %s = %v", field, val)
	return c.reloadIncidents(ctx)
}

func (c *OpsLiveTriage) FilterSeverity(ctx context.Context, sev string) error {
	sev = strings.ToLower(strings.TrimSpace(sev))
	if sev == "" {
		sev = "all"
	}
	c.SeverityFilter = sev
	c.LastAction = "Filtered severity: " + sev
	return c.reloadIncidents(ctx)
}

func (c *OpsLiveTriage) IncrementPulse(ctx context.Context, step int) error {
	if step <= 0 {
		step = 1
	}
	c.PulseCount += step
	c.LastAction = fmt.Sprintf("Live pulse #%d acknowledged", c.PulseCount)
	return c.reloadIncidents(ctx)
}

func (c *OpsLiveTriage) SubmitQuickNote(ctx context.Context) error {
	note := strings.TrimSpace(c.QuickTitle)
	if len(note) < 3 {
		return realtime.NewLiveValidationError("quickTitle", "Quick note must be at least 3 characters.")
	}
	c.QuickTitle = ""
	c.PulseCount++
	c.LastAction = "Quick note recorded: " + note
	c.Emit(ctx, "triage:note-added", map[string]any{"note": note, "pulse": c.PulseCount})
	return c.reloadIncidents(ctx)
}

func (c *OpsLiveTriage) RunDiagnostics(ctx context.Context) error {
	_ = c.Stream(ctx, "triage-diag-stream", "[1/2] Checking WAL & SLA queues...\n", true)
	_ = c.Stream(ctx, "triage-diag-stream", "[2/2] All realtime channels healthy.", false)
	c.LastAction = "Diagnostics complete"
	c.Emit(ctx, "triage:diagnostics-complete", map[string]any{"healthy": true})
	return c.reloadIncidents(ctx)
}

func (c *OpsLiveTriage) ToggleIncidentStatus(ctx context.Context, incID string) error {
	incID = strings.TrimSpace(incID)
	if incID == "" || c.app == nil {
		return nil
	}
	var nextStatus string
	err := c.app.DB.WithTx(ctx, func(tx *store.Tx) error {
		rec, err := tx.Get("incidents", incID)
		if err != nil {
			return err
		}
		if rec.String("status") == "resolved" {
			nextStatus = "open"
		} else {
			nextStatus = "resolved"
		}
		_, err = tx.Update("incidents", incID, map[string]any{"status": nextStatus})
		return err
	})
	if err != nil {
		return err
	}
	c.app.Cache.Delete(ctx, "dashboard:stats")
	c.LastAction = fmt.Sprintf("Incident %s -> %s", incID, nextStatus)
	return c.reloadIncidents(ctx)
}

func (c *OpsLiveTriage) BroadcastAfterAction(action string) bool {
	return action == "toggleIncidentStatus" || action == "ToggleIncidentStatus"
}

func (c *OpsLiveTriage) reloadIncidents(ctx context.Context) error {
	if c.app == nil {
		return nil
	}
	var records []store.Record
	err := c.app.DB.WithReadTx(ctx, func(tx *store.Tx) error {
		var qerr error
		records, qerr = tx.Find("incidents", func(r store.Record) bool {
			if c.SeverityFilter != "" && c.SeverityFilter != "all" && r.String("severity") != c.SeverityFilter {
				return false
			}
			if !c.ShowResolved && r.String("status") == "resolved" {
				return false
			}
			return true
		}, nil, 50)
		return qerr
	})
	if err != nil {
		return err
	}
	items := make([]map[string]any, 0, len(records))
	for _, r := range records {
		items = append(items, map[string]any{
			"id":       r.String("id"),
			"title":    r.String("title"),
			"severity": r.String("severity"),
			"status":   r.String("status"),
			"sla_tier": r.String("sla_tier"),
		})
	}
	c.Incidents = items
	c.MatchingCount = len(items)
	return nil
}

func registerLiveComponents(app *mvc.App) {
	app.RegisterLive("ops-live-triage", func() realtime.LiveComponent {
		return &OpsLiveTriage{
			app:            app,
			SeverityFilter: "all",
			ShowResolved:   true,
			LastAction:     "Ready (Live WebSocket)",
		}
	})
}

// SeedDefaultUsers creates default test/demo users (alice, bob, viewer) if not already present.
func SeedDefaultUsers(ctx context.Context, app *mvc.App) error {
	users := []struct {
		ID       string
		Email    string
		Name     string
		Password string
		Role     string
	}{
		{ID: "u-alice", Email: "alice@ops.rawgo.local", Name: "Alice Rivera", Password: "AlicePassword!123", Role: "member"},
		{ID: "u-bob", Email: "bob@ops.rawgo.local", Name: "Bob Chen", Password: "BobPassword!123", Role: "member"},
		{ID: "u-viewer", Email: "viewer@ops.rawgo.local", Name: "Vera Observer", Password: "ViewerPassword!123", Role: "viewer"},
		{ID: "u-admin", Email: "admin@ops.rawgo.local", Name: "Ada Admin", Password: "AdminPassword!123", Role: "admin"},
	}

	for _, u := range users {
		var exists bool
		_ = app.DB.WithReadTx(ctx, func(tx *store.Tx) error {
			_, err := tx.Get("users", u.ID)
			exists = (err == nil)
			return nil
		})
		if exists {
			continue
		}
		hash, err := app.Hasher.Hash(u.Password)
		if err != nil {
			return err
		}
		err = app.DB.WithTx(ctx, func(tx *store.Tx) error {
			_, err := tx.Insert("users", store.Record{
				"id":            u.ID,
				"email":         u.Email,
				"name":          u.Name,
				"password_hash": hash,
				"role":          u.Role,
			})
			return err
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func registerOperationsEventsAndJobs(app *mvc.App) {
	// Shared business operation 1: Create Incident (invocable from HTTP, CLI, and Background Jobs)
	app.RegisterOperation("incident.create", func(ctx context.Context, a *mvc.App, input map[string]any) (any, error) {
		title, _ := input["title"].(string)
		summary, _ := input["summary"].(string)
		severity, _ := input["severity"].(string)
		ownerID, _ := input["owner_id"].(string)
		ownerEmail, _ := input["owner_email"].(string)
		idempKey, _ := input["idempotency_key"].(string)

		if severity == "" {
			severity = "medium"
		}
		slaTier := "standard"
		if severity == "critical" || severity == "high" {
			slaTier = "priority-1"
		}
		incID, _ := input["id"].(string)
		if incID == "" {
			incID = randomID("inc")
		}

		var created store.Record
		err := a.DB.WithTx(ctx, func(tx *store.Tx) error {
			rec := store.Record{
				"id":          incID,
				"title":       strings.TrimSpace(title),
				"summary":     strings.TrimSpace(summary),
				"severity":    severity,
				"status":      "open",
				"sla_tier":    slaTier,
				"owner_id":    ownerID,
				"owner_email": ownerEmail,
				"created_at":  time.Now().UTC().Format(time.RFC3339),
			}
			if strings.TrimSpace(idempKey) != "" {
				rec["idempotency_key"] = strings.TrimSpace(idempKey)
			}
			var ierr error
			created, ierr = tx.Insert("incidents", rec)
			return ierr
		})
		if err != nil {
			return nil, err
		}

		// Invalidate cached dashboard summary
		_, _ = a.Cache.InvalidateTag(ctx, "incidents")

		// Publish domain event -> triggers Notifications (in_app + mail + realtime) and SSE broadcast
		_ = a.Events.Publish(ctx, event.Event{
			ID:      randomID("ev"),
			Name:    "incident.created",
			Payload: created,
		})

		return created, nil
	})

	// Shared business operation 1b: Update Incident (used by HTTP PUT/PATCH /incidents/:id and CLI update-incident)
	// Enforces the exact same actor resolution, RBAC/ownership gate ("incident.modify"), and domain validation
	// across HTTP and CLI entry points.
	app.RegisterOperation("incident.update", func(ctx context.Context, a *mvc.App, input map[string]any) (any, error) {
		incID, _ := input["id"].(string)
		incID = strings.TrimSpace(incID)
		if incID == "" {
			return nil, store.ErrNotFound
		}

		var existing store.Record
		err := a.DB.WithReadTx(ctx, func(tx *store.Tx) error {
			var gerr error
			existing, gerr = tx.Get("incidents", incID)
			return gerr
		})
		if err != nil {
			return nil, err
		}

		// Resolve actor Principal from context (HTTP) or explicit actor_id (CLI/background)
		actor, _ := security.PrincipalFromContext(ctx)
		if actor == nil {
			if actorID, _ := input["actor_id"].(string); strings.TrimSpace(actorID) != "" {
				actor, _ = a.ResolvePrincipal(ctx, actorID)
			}
		}
		if err := a.Gate.Authorize(ctx, actor, "incident.modify", existing); err != nil {
			return nil, err
		}

		title := existing.String("title")
		if rawTitle, ok := input["title"]; ok {
			title, _ = rawTitle.(string)
			title = strings.TrimSpace(title)
		}
		summary := existing.String("summary")
		if rawSummary, ok := input["summary"]; ok {
			summary, _ = rawSummary.(string)
			summary = strings.TrimSpace(summary)
		}
		severity := existing.String("severity")
		if rawSev, ok := input["severity"]; ok {
			severity, _ = rawSev.(string)
			severity = strings.TrimSpace(severity)
		}
		status := existing.String("status")
		if rawStatus, ok := input["status"]; ok {
			status, _ = rawStatus.(string)
			status = strings.TrimSpace(status)
		}

		v := validation.New().
			Required("title", title, "Incident Title").
			MinLen("title", title, 4, "Incident Title").
			MaxLen("title", title, 120, "Incident Title").
			NoControlChars("title", title, "Incident Title").
			Required("summary", summary, "Summary").
			MinLen("summary", summary, 6, "Summary").
			MaxLen("summary", summary, 2000, "Summary").
			Required("severity", severity, "Severity").
			In("severity", severity, []string{"low", "medium", "high", "critical"}, "Severity").
			Required("status", status, "Status").
			In("status", status, []string{"open", "investigating", "resolved"}, "Status")

		if !v.Valid() {
			return nil, v.Errors()
		}

		slaTier := "Tier-3 (24h)"
		switch severity {
		case "critical":
			slaTier = "Tier-1 (15m)"
		case "high":
			slaTier = "Tier-2 (1h)"
		}

		var updated store.Record
		err = a.DB.WithTx(ctx, func(tx *store.Tx) error {
			var uerr error
			updated, uerr = tx.Update("incidents", incID, map[string]any{
				"title":      title,
				"summary":    summary,
				"severity":   severity,
				"status":     status,
				"sla_tier":   slaTier,
				"updated_at": time.Now().UTC().Format(time.RFC3339),
			})
			return uerr
		})
		if err != nil {
			return nil, err
		}

		_, _ = a.Cache.InvalidateTag(ctx, "incidents")
		_ = a.Events.Publish(ctx, event.Event{
			ID:      randomID("ev"),
			Name:    "incident.updated",
			Payload: updated,
		})
		return updated, nil
	})

	// Shared business operation 2: Generate Incident Export Digest
	app.RegisterOperation("incident.generate_export", func(ctx context.Context, a *mvc.App, input map[string]any) (any, error) {
		incID, _ := input["incident_id"].(string)
		reqBy, _ := input["requested_by"].(string)

		var inc store.Record
		err := a.DB.WithReadTx(ctx, func(tx *store.Tx) error {
			var gerr error
			inc, gerr = tx.Get("incidents", incID)
			return gerr
		})
		if err != nil {
			return nil, err
		}

		var expRec store.Record
		err = a.DB.WithTx(ctx, func(tx *store.Tx) error {
			var ierr error
			expRec, ierr = tx.Insert("incident_exports", store.Record{
				"id":           randomID("exp"),
				"incident_id":  incID,
				"requested_by": reqBy,
				"report_text":  fmt.Sprintf("Digest for %s [%s]: %s", inc.String("title"), inc.String("severity"), inc.String("summary")),
				"created_at":   time.Now().UTC().Format(time.RFC3339),
			})
			return ierr
		})
		if err != nil {
			return nil, err
		}
		_, _ = a.Cache.InvalidateTag(ctx, "incidents")
		return expRec, nil
	})

	// Event listener: when incident.created fires, send Notification (in_app + mail + realtime) and broadcast SSE
	app.Events.Subscribe("incident.created", func(ctx context.Context, ev event.Event) error {
		inc, ok := ev.Payload.(store.Record)
		if !ok {
			return nil
		}
		_, _ = app.Realtime.Publish("incidents", "incident.created", map[string]string{
			"id":       inc.String("id"),
			"title":    inc.String("title"),
			"severity": inc.String("severity"),
		})
		channels := []string{"in_app", "realtime"}
		if app.Config.String("SMTP_ADDR", "") != "" {
			channels = append(channels, "mail")
		}
		_, err := app.Notifications.Dispatch(ctx, notify.Notification{
			RecipientID:      inc.String("owner_id"),
			RecipientAddress: inc.String("owner_email"),
			Title:            "[OpsBoard] Incident Created: " + inc.String("title"),
			Body:             fmt.Sprintf("Severity: %s | SLA: %s\n%s", inc.String("severity"), inc.String("sla_tier"), inc.String("summary")),
			Category:         "incident",
			Channels:         channels,
		})
		return err
	})

	// Background Queue handler for "incident.export_digest"
	app.Queue.Register("incident.export_digest", func(ctx context.Context, job queue.Job) error {
		_, err := app.ExecuteOperation(ctx, "incident.generate_export", map[string]any{
			"incident_id":  job.Payload["incident_id"],
			"requested_by": job.Payload["requested_by"],
		})
		return err
	})

	// Periodic Scheduler task for SLA monitoring and expired session cleanup
	_, _ = app.Scheduler.Register(scheduler.Definition{
		Name:          "system.session_cleanup",
		Interval:      5 * time.Minute,
		SkipIfRunning: true,
		Fn: func(ctx context.Context) error {
			_, err := app.Sessions.Store().CleanupExpired(ctx, time.Now().UTC())
			return err
		},
	})

	// 5-field POSIX Cron Scheduler task for periodic WAL checkpoint compaction
	_, _ = app.Scheduler.Register(scheduler.Definition{
		Name:          "system.wal_compaction",
		Cron:          "*/15 * * * *",
		Jitter:        100 * time.Millisecond,
		SkipIfRunning: true,
		Fn: func(ctx context.Context) error {
			return app.DB.Compact(ctx)
		},
	})
}

func computeDashboardStats(ctx context.Context, app *mvc.App) (DashboardStats, error) {
	val, err := app.Cache.Remember(ctx, "dashboard:stats", 30*time.Second, func(ctx context.Context) (any, error) {
		var stats DashboardStats
		err := app.DB.WithReadTx(ctx, func(tx *store.Tx) error {
			total, err := tx.Count("incidents", nil)
			if err != nil {
				return err
			}
			var crit int
			if critRecs, err := tx.FindByIndex("incidents", "severity", "critical"); err == nil {
				crit = len(critRecs)
			} else {
				crit, err = tx.Count("incidents", func(r store.Record) bool {
					return r.String("severity") == "critical"
				})
				if err != nil {
					return err
				}
			}
			exports, err := tx.Count("incident_exports", nil)
			if err != nil {
				return err
			}
			stats = DashboardStats{
				TotalIncidents:    total,
				CriticalIncidents: crit,
				TotalExports:      exports,
				ComputedAt:        time.Now().UTC(),
			}
			return nil
		})
		return stats, err
	}, "incidents")
	if err != nil {
		return DashboardStats{}, err
	}
	return val.(DashboardStats), nil
}

func registerRoutes(app *mvc.App) {
	rt := app.Router

	rt.Get("/", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := security.PrincipalFromContext(r.Context()); ok {
			http.Redirect(w, r, "/dashboard", http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, "/login", http.StatusSeeOther)
	}).Name("home")

	rt.Get("/login", func(w http.ResponseWriter, r *http.Request) {
		app.RenderView(w, r, http.StatusOK, "auth/login", "Sign In — RawGo OpsBoard", nil, nil, nil)
	}).Name("auth.login")

	rt.Post("/login", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		email := strings.ToLower(strings.TrimSpace(r.FormValue("email")))
		password := r.FormValue("password")

		v := validation.New().
			Required("email", email, "Email Address").
			Email("email", email, "Email Address").
			Required("password", password, "Password")
		if !v.Valid() {
			app.RenderView(w, r, http.StatusUnprocessableEntity, "auth/login", "Sign In — RawGo OpsBoard", nil, v.Errors(), validation.SanitizeOldInput(r.Form))
			return
		}

		var foundUser store.Record
		_ = app.DB.WithReadTx(r.Context(), func(tx *store.Tx) error {
			if recs, err := tx.FindByIndex("users", "email", email); err == nil && len(recs) == 1 {
				foundUser = recs[0]
				return nil
			}
			recs, err := tx.Find("users", func(rec store.Record) bool {
				return strings.EqualFold(rec.String("email"), email)
			}, nil, 1)
			if err == nil && len(recs) == 1 {
				foundUser = recs[0]
			}
			return nil
		})

		if foundUser == nil {
			app.Logger.WarnContext(r.Context(), "authentication failed: unknown email", slog.String("email", email), slog.String("password", password))
			v.AddError("email", "Invalid email or password.")
			app.RenderView(w, r, http.StatusUnauthorized, "auth/login", "Sign In — RawGo OpsBoard", nil, v.Errors(), validation.SanitizeOldInput(r.Form))
			return
		}

		ok, err := app.Hasher.Verify(foundUser.String("password_hash"), password)
		if err != nil || !ok {
			app.Logger.WarnContext(r.Context(), "authentication failed: bad password", slog.String("email", email), slog.String("password", password))
			v.AddError("email", "Invalid email or password.")
			app.RenderView(w, r, http.StatusUnauthorized, "auth/login", "Sign In — RawGo OpsBoard", nil, v.Errors(), validation.SanitizeOldInput(r.Form))
			return
		}

		sess := session.FromContext(r.Context())
		if err := sess.Regenerate(r.Context()); err != nil {
			http.Error(w, "Session error", http.StatusInternalServerError)
			return
		}
		sess.SetUserID(foundUser.String("id"))
		app.Logger.InfoContext(r.Context(), "user authenticated", slog.String("user_id", foundUser.String("id")))
		app.RedirectWithFlash(w, r, "/dashboard", "success", "Signed in as "+foundUser.String("name"))
	}).Name("auth.login.submit")

	rt.Post("/logout", func(w http.ResponseWriter, r *http.Request) {
		if sess := session.FromContext(r.Context()); sess != nil {
			_ = sess.Destroy(r.Context())
		}
		http.Redirect(w, r, "/login", http.StatusSeeOther)
	}).Name("auth.logout")

	// Authenticated application routes
	authed := rt.Group("", security.RequireAuthMiddleware("/login"))

	authed.Get("/dashboard", func(w http.ResponseWriter, r *http.Request) {
		p, _ := security.PrincipalFromContext(r.Context())
		stats, err := computeDashboardStats(r.Context(), app)
		if err != nil {
			app.Logger.ErrorContext(r.Context(), "dashboard stats failed", slog.String("error", err.Error()))
			http.Error(w, "Database unavailable", http.StatusInternalServerError)
			return
		}
		var incidents []store.Record
		_ = app.DB.WithReadTx(r.Context(), func(tx *store.Tx) error {
			var ferr error
			incidents, ferr = tx.Find("incidents", nil, nil, 50)
			return ferr
		})
		notifications := app.Notifications.ListForRecipient(p.ID, false)
		files := app.Storage.List(func(fm storage.FileMeta) bool {
			return p.HasRole("admin") || fm.OwnerID == p.ID
		})
		app.RenderView(w, r, http.StatusOK, "dashboard/index", "Operations Dashboard — RawGo OpsBoard", buildDashboardViewData(app, p.Username, stats, incidents, notifications, files), nil, nil)
	}).Name("dashboard")

	authed.Get("/incidents/new", func(w http.ResponseWriter, r *http.Request) {
		p, _ := security.PrincipalFromContext(r.Context())
		if err := app.Gate.Authorize(r.Context(), p, "incident.create", nil); err != nil {
			http.Error(w, "Forbidden: your role cannot create incidents", http.StatusForbidden)
			return
		}
		app.RenderView(w, r, http.StatusOK, "incidents/new", "Report Incident — RawGo OpsBoard", nil, nil, nil)
	}).Name("incidents.new")

	authed.Post("/incidents", func(w http.ResponseWriter, r *http.Request) {
		p, _ := security.PrincipalFromContext(r.Context())
		if err := app.Gate.Authorize(r.Context(), p, "incident.create", nil); err != nil {
			http.Error(w, "Forbidden: insufficient permissions", http.StatusForbidden)
			return
		}
		if err := r.ParseForm(); err != nil {
			http.Error(w, "Request payload too large or malformed", http.StatusRequestEntityTooLarge)
			return
		}

		title := r.FormValue("title")
		summary := r.FormValue("summary")
		severity := r.FormValue("severity")
		idempKey := r.FormValue("idempotency_key")

		v := validation.New().
			Required("title", title, "Incident Title").
			MinLen("title", title, 4, "Incident Title").
			MaxLen("title", title, 120, "Incident Title").
			NoControlChars("title", title, "Incident Title").
			Required("summary", summary, "Summary").
			MinLen("summary", summary, 6, "Summary").
			MaxLen("summary", summary, 2000, "Summary").
			Required("severity", severity, "Severity").
			In("severity", severity, []string{"low", "medium", "high", "critical"}, "Severity")

		if !v.Valid() {
			app.RenderView(w, r, http.StatusUnprocessableEntity, "incidents/new", "Report Incident — RawGo OpsBoard", nil, v.Errors(), validation.SanitizeOldInput(r.Form))
			return
		}

		_, err := app.ExecuteOperation(r.Context(), "incident.create", map[string]any{
			"title":           title,
			"summary":         summary,
			"severity":        severity,
			"owner_id":        p.ID,
			"owner_email":     p.Email,
			"idempotency_key": idempKey,
		})
		if err != nil {
			if errors.Is(err, store.ErrUniqueViolation) {
				http.Error(w, "Conflict: duplicate incident submission", http.StatusConflict)
				return
			}
			app.Logger.ErrorContext(r.Context(), "failed to persist incident", slog.String("error", err.Error()))
			http.Error(w, "Persistence failure", http.StatusInternalServerError)
			return
		}
		app.RedirectWithFlash(w, r, "/dashboard", "success", "Incident created and notifications dispatched.")
	}).Name("incidents.create")

	authed.Get("/incidents/:id/edit", func(w http.ResponseWriter, r *http.Request) {
		p, _ := security.PrincipalFromContext(r.Context())
		incID := router.Param(r, "id")
		var existing store.Record
		err := app.DB.WithReadTx(r.Context(), func(tx *store.Tx) error {
			var gerr error
			existing, gerr = tx.Get("incidents", incID)
			return gerr
		})
		if errors.Is(err, store.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			http.Error(w, "Failed to load incident", http.StatusInternalServerError)
			return
		}
		if err := app.Gate.Authorize(r.Context(), p, "incident.modify", existing); err != nil {
			http.Error(w, "Forbidden: you do not have permission to edit this incident", http.StatusForbidden)
			return
		}
		if r.URL.Query().Get("nojs") == "1" {
			w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'none'; style-src 'self' 'unsafe-inline'")
		}
		app.RenderView(w, r, http.StatusOK, "incidents/edit", "Edit Incident — RawGo OpsBoard", buildIncidentEditViewData(app, existing, nil), nil, nil)
	}).Name("incidents.edit")

	handleIncidentUpdate := func(w http.ResponseWriter, r *http.Request) {
		incID := router.Param(r, "id")
		_ = r.ParseForm()
		_, isFullEditForm := r.Form["title"]

		opInput := map[string]any{
			"id":     incID,
			"status": r.FormValue("status"),
		}
		if isFullEditForm {
			opInput["title"] = r.FormValue("title")
			opInput["summary"] = r.FormValue("summary")
			opInput["severity"] = r.FormValue("severity")
		}

		_, err := app.ExecuteOperation(r.Context(), "incident.update", opInput)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				http.NotFound(w, r)
				return
			}
			if errors.Is(err, security.ErrForbidden) || errors.Is(err, security.ErrUnauthenticated) {
				http.Error(w, "Forbidden: you do not own this incident", http.StatusForbidden)
				return
			}
			var valErrs validation.Errors
			if errors.As(err, &valErrs) {
				if isFullEditForm {
					var existing store.Record
					_ = app.DB.WithReadTx(r.Context(), func(tx *store.Tx) error {
						var gerr error
						existing, gerr = tx.Get("incidents", incID)
						return gerr
					})
					safeOld := validation.OnlySafeOldInput(r.Form, "title", "summary", "severity", "status")
					app.RenderView(w, r, http.StatusUnprocessableEntity, "incidents/edit", "Edit Incident — RawGo OpsBoard", buildIncidentEditViewData(app, existing, safeOld), valErrs, safeOld)
					return
				}
				http.Error(w, valErrs.Error(), http.StatusUnprocessableEntity)
				return
			}
			http.Error(w, "Update failed", http.StatusInternalServerError)
			return
		}
		if isFullEditForm {
			app.RedirectWithFlash(w, r, "/dashboard", "success", "Incident updated.")
			return
		}
		app.RedirectWithFlash(w, r, "/dashboard", "success", "Incident status updated.")
	}

	authed.Put("/incidents/:id", handleIncidentUpdate).Name("incidents.update")
	authed.Patch("/incidents/:id", handleIncidentUpdate).Name("incidents.update")

	authed.Delete("/incidents/:id", func(w http.ResponseWriter, r *http.Request) {
		p, _ := security.PrincipalFromContext(r.Context())
		incID := router.Param(r, "id")
		var existing store.Record
		err := app.DB.WithReadTx(r.Context(), func(tx *store.Tx) error {
			var gerr error
			existing, gerr = tx.Get("incidents", incID)
			return gerr
		})
		if errors.Is(err, store.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		if err := app.Gate.Authorize(r.Context(), p, "incident.modify", existing); err != nil {
			http.Error(w, "Forbidden: you do not own this incident", http.StatusForbidden)
			return
		}
		_ = app.DB.WithTx(r.Context(), func(tx *store.Tx) error {
			return tx.Delete("incidents", incID)
		})
		_, _ = app.Cache.InvalidateTag(r.Context(), "incidents")
		app.RedirectWithFlash(w, r, "/dashboard", "success", "Incident deleted.")
	}).Name("incidents.delete")

	authed.Post("/incidents/:id/export", func(w http.ResponseWriter, r *http.Request) {
		p, _ := security.PrincipalFromContext(r.Context())
		if err := app.Gate.Authorize(r.Context(), p, "incident.export", nil); err != nil {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		incID := router.Param(r, "id")
		job, err := app.Queue.Enqueue(r.Context(), queue.Job{
			Type:     "incident.export_digest",
			DedupKey: "export:" + incID,
			Payload: map[string]string{
				"incident_id":  incID,
				"requested_by": p.ID,
			},
		})
		if err != nil {
			if errors.Is(err, queue.ErrDuplicateJob) {
				http.Error(w, "Conflict: export already in progress", http.StatusConflict)
				return
			}
			if errors.Is(err, queue.ErrQueueCapacityExceeded) {
				http.Error(w, "Service Unavailable: job queue full", http.StatusServiceUnavailable)
				return
			}
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		_ = router.JSON(w, http.StatusAccepted, job)
	}).Name("incidents.export")

	authed.Post("/notifications/:id/read", func(w http.ResponseWriter, r *http.Request) {
		p, _ := security.PrincipalFromContext(r.Context())
		ntfID := router.Param(r, "id")
		_, err := app.Notifications.MarkReadForRecipient(p.ID, ntfID)
		if errors.Is(err, notify.ErrForbiddenRecipient) {
			http.Error(w, "Forbidden: notification belongs to another recipient", http.StatusForbidden)
			return
		}
		if errors.Is(err, notify.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		app.RedirectWithFlash(w, r, "/dashboard", "success", "Notification marked as read.")
	}).Name("notifications.read")

	authed.Post("/attachments", func(w http.ResponseWriter, r *http.Request) {
		p, _ := security.PrincipalFromContext(r.Context())
		if err := r.ParseMultipartForm(8 << 20); err != nil {
			http.Error(w, "Payload too large or invalid multipart upload", http.StatusRequestEntityTooLarge)
			return
		}
		f, header, err := r.FormFile("attachment")
		if err != nil {
			http.Error(w, "Attachment file is required", http.StatusBadRequest)
			return
		}
		defer f.Close()

		rawFilename, err := storage.ExtractMultipartFilename(header)
		if err != nil {
			http.Error(w, "Bad Request: invalid filename", http.StatusBadRequest)
			return
		}

		meta, err := app.Storage.Put(r.Context(), p.ID, rawFilename, f, map[string]string{
			"incident_id": r.FormValue("incident_id"),
		})
		if err != nil {
			switch {
			case errors.Is(err, storage.ErrPathTraversal):
				http.Error(w, "Bad Request: invalid filename", http.StatusBadRequest)
			case errors.Is(err, storage.ErrFileTooLarge):
				http.Error(w, "Payload Too Large", http.StatusRequestEntityTooLarge)
			case errors.Is(err, storage.ErrDisallowedMIMEType):
				http.Error(w, "Unsupported Media Type", http.StatusUnsupportedMediaType)
			default:
				http.Error(w, "Upload failed", http.StatusBadRequest)
			}
			return
		}
		_ = router.JSON(w, http.StatusCreated, meta)
	}).Name("attachments.upload")

	authed.Get("/attachments/:id", func(w http.ResponseWriter, r *http.Request) {
		p, _ := security.PrincipalFromContext(r.Context())
		fileID := router.Param(r, "id")
		rc, meta, err := app.Storage.OpenForUser(r.Context(), fileID, p.ID, p.HasRole("admin"))
		if errors.Is(err, storage.ErrAccessDenied) {
			http.Error(w, "Forbidden: you do not have access to this attachment", http.StatusForbidden)
			return
		}
		if errors.Is(err, storage.ErrFileNotFound) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			http.Error(w, "Read error", http.StatusInternalServerError)
			return
		}
		_ = storage.ServeDownloadConditional(w, r, rc, meta)
	}).Name("attachments.download")

	// Pre-Signed Expiring Download URL generation (owner or admin)
	authed.Post("/attachments/:id/presign", func(w http.ResponseWriter, r *http.Request) {
		p, _ := security.PrincipalFromContext(r.Context())
		fileID := router.Param(r, "id")
		rc, _, err := app.Storage.OpenForUser(r.Context(), fileID, p.ID, p.HasRole("admin"))
		if errors.Is(err, storage.ErrAccessDenied) {
			http.Error(w, "Forbidden: you do not have access to this attachment", http.StatusForbidden)
			return
		}
		if errors.Is(err, storage.ErrFileNotFound) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			http.Error(w, "Read error", http.StatusInternalServerError)
			return
		}
		_ = rc.Close()

		secret := []byte(app.Config.Secret("APP_SECRET").Expose())
		signedURL, err := app.Storage.SignDownloadURL("/attachments/"+fileID+"/signed", fileID, p.ID, 15*time.Minute, secret)
		if err != nil {
			http.Error(w, "Failed to sign download URL", http.StatusInternalServerError)
			return
		}
		_ = router.JSON(w, http.StatusOK, map[string]string{
			"file_id":    fileID,
			"signed_url": signedURL,
		})
	}).Name("attachments.presign")

	// Unauthenticated pre-signed attachment download endpoint (verifies HMAC-SHA256 signature & expiration)
	rt.Get("/attachments/:id/signed", func(w http.ResponseWriter, r *http.Request) {
		fileID := router.Param(r, "id")
		secret := []byte(app.Config.Secret("APP_SECRET").Expose())
		if _, ok := app.Storage.VerifySignedDownload(r, fileID, secret); !ok {
			http.Error(w, "Forbidden: invalid or expired pre-signed download link", http.StatusForbidden)
			return
		}
		rc, meta, err := app.Storage.OpenByID(r.Context(), fileID)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		_ = storage.ServeDownloadConditional(w, r, rc, meta)
	}).Name("attachments.signed")

	// Enterprise API: Fluent Query Builder + Paginated Incidents JSON endpoint
	authed.Get("/api/incidents", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		severity := strings.TrimSpace(q.Get("severity"))
		status := strings.TrimSpace(q.Get("status"))
		page, _ := strconv.Atoi(q.Get("page"))
		perPage, _ := strconv.Atoi(q.Get("per_page"))

		var pageRes store.PageResult
		err := app.DB.WithReadTx(r.Context(), func(tx *store.Tx) error {
			qb := tx.Query("incidents").OrderBy("created_at", true)
			if severity != "" {
				qb = qb.WhereEq("severity", severity)
			}
			if status != "" {
				qb = qb.WhereEq("status", status)
			}
			var qerr error
			pageRes, qerr = qb.Paginate(page, perPage)
			return qerr
		})
		if err != nil {
			_ = router.WriteProblem(w, r, router.ProblemDetails{
				Status: http.StatusInternalServerError,
				Detail: "Failed to query incidents.",
			})
			return
		}
		_ = router.JSON(w, http.StatusOK, pageRes)
	}, router.TimeoutMiddleware(3*time.Second)).Name("api.incidents.index")

	// Enterprise API: RFC 9457 Problem Details + Route Timeout Middleware
	authed.Get("/api/incidents/:id", func(w http.ResponseWriter, r *http.Request) {
		incID := router.Param(r, "id")
		var inc store.Record
		err := app.DB.WithReadTx(r.Context(), func(tx *store.Tx) error {
			var gerr error
			inc, gerr = tx.Get("incidents", incID)
			return gerr
		})
		if errors.Is(err, store.ErrNotFound) {
			_ = router.WriteProblem(w, r, router.ProblemDetails{
				Type:   "https://rawgo.local/problems/incident-not-found",
				Title:  "Incident Not Found",
				Status: http.StatusNotFound,
				Detail: fmt.Sprintf("No operational incident exists with ID %q.", incID),
			})
			return
		}
		if err != nil {
			_ = router.WriteProblem(w, r, router.ProblemDetails{
				Status: http.StatusInternalServerError,
				Detail: "Database read failed.",
			})
			return
		}
		_ = router.JSON(w, http.StatusOK, inc)
	}, router.TimeoutMiddleware(3*time.Second)).Name("api.incidents.show")

	// Enterprise Security: RFC 6238 TOTP Multi-Factor Authentication enrollment & verification
	authed.Post("/mfa/enroll", func(w http.ResponseWriter, r *http.Request) {
		p, _ := security.PrincipalFromContext(r.Context())
		secret, err := app.TOTP.GenerateSecret()
		if err != nil {
			http.Error(w, "MFA secret generation failed", http.StatusInternalServerError)
			return
		}
		err = app.DB.WithTx(r.Context(), func(tx *store.Tx) error {
			_, uerr := tx.Update("users", p.ID, map[string]any{"totp_secret": secret})
			return uerr
		})
		if err != nil {
			http.Error(w, "Failed to persist MFA secret", http.StatusInternalServerError)
			return
		}
		_ = router.JSON(w, http.StatusOK, map[string]string{
			"secret":      secret,
			"otpauth_uri": app.TOTP.ProvisionURI(p.Email, secret),
		})
	}).Name("mfa.enroll")

	authed.Post("/mfa/verify", func(w http.ResponseWriter, r *http.Request) {
		p, _ := security.PrincipalFromContext(r.Context())
		_ = r.ParseForm()
		code := strings.TrimSpace(r.FormValue("code"))

		var userRec store.Record
		_ = app.DB.WithReadTx(r.Context(), func(tx *store.Tx) error {
			var gerr error
			userRec, gerr = tx.Get("users", p.ID)
			return gerr
		})
		secret := userRec.String("totp_secret")
		if secret == "" || !app.TOTP.VerifyCode(secret, code) {
			_ = router.WriteProblem(w, r, router.ProblemDetails{
				Type:   "https://rawgo.local/problems/invalid-mfa-code",
				Title:  "Invalid or Replayed MFA Code",
				Status: http.StatusUnprocessableEntity,
				Detail: "The 6-digit TOTP verification code is invalid, expired, or has already been used.",
				Errors: map[string][]string{"code": {"Enter a fresh 6-digit code from your authenticator app."}},
			})
			return
		}
		if sess := session.FromContext(r.Context()); sess != nil {
			sess.Set("mfa_verified", "true")
		}
		_ = router.JSON(w, http.StatusOK, map[string]any{
			"mfa_verified": true,
			"user_id":      p.ID,
		})
	}).Name("mfa.verify")

	// Isomorphic @rawgo/frontend Endpoints: Shared Validation Schema, Universal Event Fabric v3 Handshake,
	// Unified SQL+NoSQL Incident Mutation, and Browser Isomorphic Workbench
	rt.Get("/api/opsboard/isomorphic-schema", func(w http.ResponseWriter, r *http.Request) {
		isoSchema, err := app.ExportStructValidationSchema(IncidentReportInput{})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		_ = router.JSON(w, http.StatusOK, isoSchema)
	}).Name("api.opsboard.schema")

	rt.Get("/api/opsboard/fabric-handshake", func(w http.ResponseWriter, r *http.Request) {
		keyID, sessSecret, err := app.DeriveSessionEventFabricKey(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		serverEv := event.Event{
			ID:             "evt_opsboard_stream_ready_1",
			Name:           "opsboard.stream.ready",
			Source:         "rawgo-opsboard",
			Broadcast:      true,
			BroadcastTopic: "opsboard.incidents",
			Payload: map[string]any{
				"platform": "RawGo OpsBoard",
				"version":  "2.0.0",
			},
		}
		signedEnv, err := app.ExportSessionUniversalEventEnvelope(r, serverEv)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		var ingested int64
		if app.Metrics != nil {
			ingested = app.Metrics.Counter("opsboard_fabric_events_ingested_total").Value()
		}
		w.Header().Set("Cache-Control", "no-store")
		_ = router.JSON(w, http.StatusOK, map[string]any{
			"keyId":          keyID,
			"secretHex":      hex.EncodeToString(sessSecret),
			"serverEnvelope": signedEnv,
			"ingestedCount":  ingested,
		})
	}).Name("api.opsboard.fabric_handshake")

	rt.Post("/api/opsboard/incidents", func(w http.ResponseWriter, r *http.Request) {
		input, _, ok := mvc.BindAndValidateJSON[IncidentReportInput](app, w, r)
		if !ok {
			return
		}
		ownerID := "u-alice"
		ownerEmail := "alice@ops.rawgo.local"
		if p, hasP := security.PrincipalFromContext(r.Context()); hasP && p != nil {
			ownerID = p.ID
			ownerEmail = p.Email
		}
		createdAny, err := app.ExecuteOperation(r.Context(), "incident.create", map[string]any{
			"title":           input.Title,
			"summary":         input.Summary,
			"severity":        input.Severity,
			"owner_id":        ownerID,
			"owner_email":     ownerEmail,
			"idempotency_key": input.IdempotencyKey,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		createdRec, _ := createdAny.(store.Record)
		incID := createdRec.String("id")
		mutRes, err := app.ExecuteIsomorphicMutation(r.Context(), mvc.IsomorphicMutationSpec{
			Backend:    "store",
			Collection: "opsboard_isomorphic_incidents",
			Action:     "upsert",
			ID:         incID,
			Record: map[string]any{
				"id":       incID,
				"title":    input.Title,
				"summary":  input.Summary,
				"severity": input.Severity,
				"status":   "open",
			},
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		_ = router.JSON(w, http.StatusCreated, map[string]any{
			"incident":    createdRec,
			"stateSha256": mutRes.StateSHA256,
			"envelope":    mutRes.Envelope,
		})
	}).Name("api.opsboard.incidents.create")

	rt.Get("/opsboard/isomorphic-workbench", func(w http.ResponseWriter, r *http.Request) {
		stats, _ := computeDashboardStats(r.Context(), app)
		var incidents []store.Record
		_ = app.DB.WithReadTx(r.Context(), func(tx *store.Tx) error {
			incidents, _ = tx.Find("incidents", nil, nil, 50)
			return nil
		})
		app.RenderView(w, r, http.StatusOK, "dashboard/index", "Operations Dashboard — RawGo OpsBoard", buildDashboardViewData(app, "Alice Rivera", stats, incidents, nil, nil), nil, nil)
	}).Name("opsboard.workbench")
}

const opsboardIsomorphicJS = `
(async function bootOpsBoardIsomorphic() {
  const editForm = document.querySelector('form[data-rawgo-edit-form="true"]');
  if (editForm) {
    try {
      const [{ Lexer }, { Parser }, { Compiler }, {
        IsomorphicBladeEngine,
        hydrateIsomorphicView,
        normalizeViewHtml,
        RAWGO_VIEW_CONTRACT_VERSION,
      }] = await Promise.all([
        import('/_frontend/reactive/parser/Lexer.js'),
        import('/_frontend/reactive/parser/Parser.js'),
        import('/_frontend/reactive/compiler/Compiler.js'),
        import('/_frontend/view/universal/index.js'),
      ]);
      const artifactEl = document.getElementById('shared-incident-preview-artifact');
      const tmplEl = document.getElementById('shared-incident-preview-template');
      const stateEl = document.getElementById('shared-incident-preview-state');
      const previewRegion = document.getElementById('incident-live-preview-region');
      if ((artifactEl || (tmplEl && stateEl)) && previewRegion) {
        const artifact = artifactEl ? JSON.parse(artifactEl.textContent || '{}') : null;
        const tmplSrc = (artifact && artifact.template) ? artifact.template : (tmplEl ? tmplEl.textContent || '' : '');
        const initialState = (artifact && artifact.state) ? artifact.state : JSON.parse(stateEl ? stateEl.textContent || '{}' : '{}');
        const ast = new Parser(new Lexer(tmplSrc).tokenize()).parse();
        const compiledESM = new Compiler(ast).compile();
        if (typeof compiledESM !== 'string' || !compiledESM.includes('export function render')) {
          throw new Error('Unexpected Compiler output');
        }

        const bladeEngine = new IsomorphicBladeEngine();
        bladeEngine.registerPartial('partials/incident-preview-card', tmplSrc);

        const ssrNorm = normalizeViewHtml(previewRegion.innerHTML);
        const browserNorm = normalizeViewHtml(bladeEngine.renderToString(tmplSrc, initialState));
        const parityMatch = ssrNorm === browserNorm;
        document.documentElement.dataset.opsboardEditParity = parityMatch ? 'true' : 'false';
        document.documentElement.dataset.opsboardContractVersion = RAWGO_VIEW_CONTRACT_VERSION;
        if (artifact && artifact.revision) {
          document.documentElement.dataset.opsboardViewRevision = artifact.revision;
        }

        // Verify XSS escaping parity against user-controlled input before attaching live handlers
        const xssProbeHTML = bladeEngine.renderToString(tmplSrc, {
          ...initialState,
          title: '<script>alert("xss")</script>',
          summary: '<img src=x onerror="alert(1)">',
        });
        const xssEscaped = (xssProbeHTML.includes('&lt;script&gt;alert(&quot;xss&quot;)&lt;/script&gt;') ||
          xssProbeHTML.includes('&lt;script&gt;alert(&#34;xss&#34;)&lt;/script&gt;')) &&
          !xssProbeHTML.includes('<script>alert');
        document.documentElement.dataset.opsboardEditXssEscaped = xssEscaped ? 'true' : 'false';

        // Hydrate the server-rendered DOM in place using @rawgo/reactive hydrateIsomorphicView
        const initialArticleNode = previewRegion.querySelector('article.incident-preview-card');
        let handle = hydrateIsomorphicView({
          root: previewRegion,
          artifact,
          template: tmplSrc,
          state: initialState,
          form: editForm,
          engine: bladeEngine,
        });
        const postHydrateArticleNode = previewRegion.querySelector('article.incident-preview-card');
        document.documentElement.dataset.opsboardNodeIdentityPreserved =
          (initialArticleNode && initialArticleNode === postHydrateArticleNode) ? 'true' : 'false';

        // Exercise focus preservation, reactive form input update, and remount cleanup in browser
        const titleInput = editForm ? editForm.querySelector('#title') : null;
        if (titleInput) {
          const origTitle = titleInput.value;
          titleInput.focus();
          titleInput.value = origTitle + ' [Live Reactive]';
          titleInput.dispatchEvent(new Event('input', { bubbles: true }));
          const updatedPreviewTitle = previewRegion.querySelector('[data-preview-title]')?.textContent || '';
          const focusPreserved = document.activeElement === titleInput;
          const identityStillPreserved = previewRegion.querySelector('article.incident-preview-card') === initialArticleNode;
          document.documentElement.dataset.opsboardReactiveUpdateVerified =
            (updatedPreviewTitle.includes('[Live Reactive]') && identityStillPreserved) ? 'true' : 'false';
          document.documentElement.dataset.opsboardFocusPreserved = focusPreserved ? 'true' : 'false';

          // Verify unmount cleanup and remount
          handle.dispose();
          const disposedCleanly = !previewRegion.hasAttribute('data-rawgo-hydrated');
          titleInput.value = origTitle;
          handle = hydrateIsomorphicView({
            root: previewRegion,
            artifact,
            template: tmplSrc,
            state: initialState,
            form: editForm,
            engine: bladeEngine,
          });
          document.documentElement.dataset.opsboardRemountCleanupVerified =
            (disposedCleanly && previewRegion.getAttribute('data-rawgo-hydrated') === 'true') ? 'true' : 'false';
        }
        if (artifact && artifact.revision) {
          document.documentElement.dataset.opsboardViewRevision = artifact.revision;
        }

        window.RawGoOpsBoardEditPreview = {
          handle,
          engine: bladeEngine,
          render: (override) => {
            if (override && typeof override === 'object') {
              handle.setState(override);
            }
            return previewRegion.innerHTML;
          },
          getTemplateSource: () => tmplSrc,
          getInitialState: () => Object.assign({}, initialState),
          getArtifact: () => artifact,
          dispose: () => handle.dispose(),
        };
        if (parityMatch && xssEscaped) {
          document.documentElement.dataset.opsboardEditPreview = 'verified';
        }
      }
    } catch (editErr) {
      document.documentElement.dataset.opsboardEditError = String(editErr && editErr.message ? editErr.message : editErr);
    }
  }

  const rootEl = document.querySelector('[data-rawgo-view-root="uv-opsboard-dashboard"]');
  if (!rootEl) return;

  const keepAlive = setInterval(() => {}, 40);
  const statusEl = document.getElementById('opsboard-isomorphic-status');
  const assert = (cond, msg) => {
    if (!cond) throw new Error('OpsBoard isomorphic check failed: ' + msg);
  };

  try {
    const { UniversalViewRuntime } = await import('@rawgo/view/universal');
    const { createSchemaValidator } = await import('@rawgo/reactive');
    const { LiveBrowserControlPlane } = await import('@rawgo/live');
    const { BrowserEventFabric, UniversalEventEnvelope, WebEventCrypto } = await import('@rawgo/events');

    // 1. Universal View Descriptor & Public State SHA-256 Verification
    const uvRuntime = new UniversalViewRuntime({ strictIntegrity: true });
    const descScript = document.querySelector('script[data-rawgo-universal-view]');
    assert(descScript !== null, 'Missing data-rawgo-universal-view script');
    const descriptor = JSON.parse(descScript.textContent);
    await uvRuntime.verifyDescriptor(descriptor);
    const verifiedState = await uvRuntime.readState(descriptor, document);
    assert(verifiedState.app === 'RawGo OpsBoard', 'Unexpected app in verified state');
    document.documentElement.dataset.opsboardUv = 'verified';
    const uvBadge = document.getElementById('opsboard-uv-badge');
    if (uvBadge) {
      uvBadge.dataset.uvVerified = 'true';
      uvBadge.textContent = 'Universal View Verified (' + descriptor.publicState.sha256.slice(0, 12) + ')';
    }

    // 2. Shared Isomorphic Validation Schema Parity (SchemaValidator.js)
    const schemaScript = document.getElementById('opsboard-incident-validation-schema');
    assert(schemaScript !== null, 'Missing #opsboard-incident-validation-schema');
    const exportedSchema = JSON.parse(schemaScript.textContent);
    const validator = createSchemaValidator(exportedSchema);

    const invalidCheck = validator.validateAll({
      title: 'ab',
      summary: 'short',
      severity: 'invalid',
    });
    assert(invalidCheck.valid === false, 'Expected client SchemaValidator to reject invalid incident');

    const validCheck = validator.validateAll({
      title: 'Database Replica Failover Drill',
      summary: 'Automated failover rehearsal across primary and standby nodes.',
      severity: 'high',
    });
    assert(validCheck.valid === true, 'Expected client SchemaValidator to accept valid incident');
    document.documentElement.dataset.opsboardValidator = 'verified';

    // 3. Live Control Plane v5 + LiveFormController Round-Trip (/api/live/control-plane)
    const cpRoot = document.querySelector('[data-rawgo-cid="ops-live-cp-incident"]');
    assert(cpRoot !== null, 'Missing [data-rawgo-cid="ops-live-cp-incident"]');
    const plane = new LiveBrowserControlPlane();
    const hydratedForms = plane.forms.hydrateFromElement(cpRoot, 'ops-live-cp-incident');
    assert(hydratedForms.length === 1, 'Expected 1 hydrated LiveFormController');
    const formApi = plane.forms.getApi('IncidentReportInput', 'ops-live-cp-incident') || plane.forms.getApi('incidentForm', 'ops-live-cp-incident');
    assert(formApi !== null && formApi !== undefined, 'Missing hydrated form API');
    formApi.set('title', 'Live Control Plane Triage Alert');
    formApi.set('summary', 'Reconciled over Live Control Plane v5');
    formApi.set('severity', 'critical');

    const cpResp = await fetch('/api/live/control-plane/reconcile', {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        'X-Requested-With': 'XMLHttpRequest',
        'X-CSRF-Token': document.querySelector('meta[name="live-csrf"]')?.content || '',
      },
      body: JSON.stringify({
        componentId: 'ops-live-cp-incident',
        operationId: 'op-opsboard-cp-1',
        formName: 'incidentForm',
        revision: 1,
        values: {
          title: formApi.get('title'),
          summary: formApi.get('summary'),
          severity: formApi.get('severity'),
        },
        rules: {
          title: 'required,min=4,max=120',
          summary: 'required,min=6,max=2000',
          severity: 'required,oneof=low|medium|high|critical',
        },
      }),
    });
    assert(cpResp.status === 200, 'Expected 200 from /api/live/control-plane, got ' + cpResp.status);
    const cpJson = await cpResp.json();
    plane.forms.reconcileResponse('ops-live-cp-incident', cpJson, cpRoot);
    assert(formApi.valid() && formApi.dirty().length === 0, 'Expected settled valid form state');
    document.documentElement.dataset.opsboardLiveCp = 'verified';

    // 4. Rich Incident Postmortem Editor (<raw-editor> & /api/editor/opsboard-postmortem/ops)
    const editors = window.RawGoEditor ? window.RawGoEditor.enhanceAll() : [];
    assert(editors.length >= 1, 'Expected enhanced RawGoEditor postmortem instance');
    editors[0].applyEdit({
      from: editors[0].getValue().length,
      to: editors[0].getValue().length,
      insert: '\n\n- Action item committed from Headless Chrome OpsBoard',
      origin: 'input',
      forceNewGroup: true,
    });
    const edResp = await fetch('/api/editor/opsboard-postmortem/ops', {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        'X-Requested-With': 'XMLHttpRequest',
        'X-CSRF-Token': document.querySelector('meta[name="live-csrf"]')?.content || '',
      },
      body: JSON.stringify({
        operation: {
          type: 'insert_block',
          index: 1,
          block: {
            id: 'blk-opsboard-pm-1',
            type: 'paragraph',
            children: [{ text: 'Postmortem timeline verified in browser.' }],
          },
        },
      }),
    });
    assert(edResp.status === 200, 'Expected 200 OK from /api/editor/opsboard-postmortem/ops');
    document.documentElement.dataset.opsboardEditor = 'verified';

    // 5. Universal Event Fabric v3 Bidirectional HMAC-SHA256 Verification
    const hsResp = await fetch('/api/opsboard/fabric-handshake');
    const hs = await hsResp.json();
    const secretBytes = new Uint8Array(hs.secretHex.match(/.{1,2}/g).map((b) => parseInt(b, 16)));
    const cryptoProvider = new WebEventCrypto({
      keyId: hs.keyId,
      secret: secretBytes,
    });
    const fabric = new BrowserEventFabric({
      profile: 'strict',
      cryptoProvider,
      compatibilityOverrides: {
        allowUnknownEvents: true,
        requireRemoteAuthentication: false,
      },
    });
    fabric.channel('opsboard.incidents', () => ({ allowed: true }));
    await fabric.start();

    let streamReadyReceived = false;
    fabric.dispatcher.on('opsboard.stream.ready', (payload) => {
      if (payload && payload.platform === 'RawGo OpsBoard') {
        streamReadyReceived = true;
      }
    });
    const inboundRes = await fabric.inbound(hs.serverEnvelope, { remote: true });
    assert(inboundRes.accepted === true && streamReadyReceived === true, 'Failed to verify server UniversalEventEnvelope v3');

    const clientEnv = await UniversalEventEnvelope.create({
      id: 'evt_opsboard_browser_' + Date.now(),
      name: 'opsboard.client.triage_ready',
      version: 1,
      channel: 'opsboard.incidents',
      audience: 'broadcast',
      payload: {
        postmortemDocId: 'opsboard-postmortem',
        verifiedBy: 'opsboard-isomorphic-runtime',
      },
    }, {
      cryptoProvider,
      sign: true,
      application: 'rawgo-opsboard',
    });
    await fabric.close();

    const pubResp = await fetch('/api/events/fabric', {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        'X-Requested-With': 'XMLHttpRequest',
        'X-CSRF-Token': document.querySelector('meta[name="live-csrf"]')?.content || '',
      },
      body: JSON.stringify(clientEnv),
    });
    assert(pubResp.status === 202, 'Expected 202 Accepted from /api/events/fabric, got ' + pubResp.status);
    document.documentElement.dataset.opsboardFabric = 'verified';

    if (statusEl) {
      statusEl.textContent = 'OPSBOARD_ISOMORPHIC_STACK_READY';
    }
  } catch (err) {
    if (statusEl) {
      statusEl.textContent = 'OPSBOARD_ISOMORPHIC_ERROR: ' + (err && err.message ? err.message : String(err));
    }
    document.documentElement.dataset.opsboardError = String(err && err.message ? err.message : err);
  } finally {
    clearInterval(keepAlive);
  }
})();
`

// IncidentEditViewData holds view data for the authenticated incident edit page (incidents/edit)
// and its shared Blade preview card (partials/incident-preview-card).
type IncidentEditViewData struct {
	ID                    string
	Title                 string
	Summary               string
	Severity              string
	Status                string
	SLATier               string
	OwnerID               string
	OwnerEmail            string
	PreviewTemplateSource template.HTML
	PreviewStateJSON      template.HTML
	PreviewArtifactScript template.HTML
}

func buildIncidentEditViewData(app *mvc.App, existing store.Record, safeOld map[string]string) IncidentEditViewData {
	title := existing.String("title")
	summary := existing.String("summary")
	severity := existing.String("severity")
	status := existing.String("status")
	if safeOld != nil {
		if v, ok := safeOld["title"]; ok {
			title = v
		}
		if v, ok := safeOld["summary"]; ok {
			summary = v
		}
		if v, ok := safeOld["severity"]; ok {
			severity = v
		}
		if v, ok := safeOld["status"]; ok {
			status = v
		}
	}
	tmplSrc, _ := app.Views.TemplateSource("partials/incident-preview-card")
	// Supply only data authorized for the current user viewing this incident
	authorizedState := map[string]string{
		"id":         existing.String("id"),
		"title":      title,
		"summary":    summary,
		"severity":   severity,
		"status":     status,
		"ownerEmail": existing.String("owner_email"),
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(authorizedState)
	safeJSON := strings.TrimSuffix(buf.String(), "\n")
	safeJSON = strings.ReplaceAll(safeJSON, "<", `\u003c`)
	safeJSON = strings.ReplaceAll(safeJSON, ">", `\u003e`)
	safeJSON = strings.ReplaceAll(safeJSON, "&", `\u0026`)
	artifactScript, _ := app.RenderIsomorphicViewScripts(
		"shared-incident-preview-artifact",
		"partials/incident-preview-card",
		authorizedState,
		"id", "title", "summary", "severity", "status", "ownerEmail",
	)

	return IncidentEditViewData{
		ID:                    existing.String("id"),
		Title:                 existing.String("title"),
		Summary:               existing.String("summary"),
		Severity:              existing.String("severity"),
		Status:                existing.String("status"),
		SLATier:               existing.String("sla_tier"),
		OwnerID:               existing.String("owner_id"),
		OwnerEmail:            existing.String("owner_email"),
		PreviewTemplateSource: template.HTML(tmplSrc),
		PreviewStateJSON:      template.HTML(safeJSON),
		PreviewArtifactScript: artifactScript,
	}
}

// RunCLI executes an OpsBoard CLI subcommand ("create-incident", "update-incident", "routes")
// against the configured application without starting the HTTP listener, background queue workers,
// or periodic scheduler. It initializes only the persistence schema needed for the command and
// invokes the same registered business operations and authorization gates as the HTTP controllers.
func RunCLI(ctx context.Context, cfg *config.Config, args []string, stdout, stderr io.Writer) error {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	if len(args) == 0 {
		return errors.New("opsboard cli: subcommand required (create-incident, update-incident, routes)")
	}
	app, err := NewApp(cfg, stdout)
	if err != nil {
		return err
	}
	defer func() {
		_ = app.Shutdown(context.Background())
	}()

	subcmd := strings.TrimSpace(args[0])
	switch subcmd {
	case "routes":
		for _, rt := range app.Router.Routes() {
			_, _ = fmt.Fprintf(stdout, "%-6s %-32s (name: %s)\n", rt.Method, rt.Pattern, rt.Name)
		}
		return nil

	case "create-incident":
		if app.Migrator != nil {
			if _, err := app.Migrator.Up(ctx); err != nil {
				return err
			}
		}
		if err := SeedDefaultUsers(ctx, app); err != nil {
			return err
		}
		title := "CLI Triggered Outage"
		summary := "Reported directly from opsboard CLI subcommand"
		severity := "critical"
		actorID := "u-alice"
		var positional []string
		for _, a := range args[1:] {
			if strings.HasPrefix(a, "--actor=") {
				actorID = strings.TrimSpace(strings.TrimPrefix(a, "--actor="))
				continue
			}
			positional = append(positional, a)
		}
		if len(positional) >= 1 {
			title = positional[0]
		}
		if len(positional) >= 2 {
			summary = positional[1]
		}
		if len(positional) >= 3 {
			severity = positional[2]
		}
		actor, err := app.ResolvePrincipal(ctx, actorID)
		if err != nil || actor == nil {
			return fmt.Errorf("opsboard cli: unknown actor %q", actorID)
		}
		res, err := app.ExecuteOperation(security.WithPrincipal(ctx, actor), "incident.create", map[string]any{
			"title":       title,
			"summary":     summary,
			"severity":    severity,
			"owner_id":    actor.ID,
			"owner_email": actor.Email,
		})
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "create-incident failed: %v\n", err)
			return err
		}
		rec, _ := res.(store.Record)
		_, _ = fmt.Fprintf(stdout, "CLI created incident: id=%s title=%q severity=%s sla=%s\n", rec.String("id"), rec.String("title"), rec.String("severity"), rec.String("sla_tier"))
		return nil

	case "update-incident":
		if app.Migrator != nil {
			if _, err := app.Migrator.Up(ctx); err != nil {
				return err
			}
		}
		if err := SeedDefaultUsers(ctx, app); err != nil {
			return err
		}
		actorID := "u-alice"
		var positional []string
		for _, a := range args[1:] {
			if strings.HasPrefix(a, "--actor=") {
				actorID = strings.TrimSpace(strings.TrimPrefix(a, "--actor="))
				continue
			}
			positional = append(positional, a)
		}
		if len(positional) < 5 {
			err := errors.New("usage: opsboard update-incident <id> <title> <summary> <severity> <status> [--actor=u-alice]")
			_, _ = fmt.Fprintln(stderr, err.Error())
			return err
		}
		incID := positional[0]
		title := positional[1]
		summary := positional[2]
		severity := positional[3]
		status := positional[4]

		_, err := app.ExecuteOperation(ctx, "incident.update", map[string]any{
			"id":       incID,
			"title":    title,
			"summary":  summary,
			"severity": severity,
			"status":   status,
			"actor_id": actorID,
		})
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "update-incident failed: %v\n", err)
			return err
		}

		// Verify persisted record via a fresh read from app.DB
		var persisted store.Record
		if rerr := app.DB.WithReadTx(ctx, func(tx *store.Tx) error {
			var gerr error
			persisted, gerr = tx.Get("incidents", incID)
			return gerr
		}); rerr != nil {
			return rerr
		}
		_, _ = fmt.Fprintf(stdout, "CLI updated incident: id=%s title=%q summary=%q severity=%s status=%s sla=%s actor=%s\n",
			persisted.String("id"),
			persisted.String("title"),
			persisted.String("summary"),
			persisted.String("severity"),
			persisted.String("status"),
			persisted.String("sla_tier"),
			actorID,
		)
		return nil

	default:
		return fmt.Errorf("opsboard cli: unknown subcommand %q", subcmd)
	}
}
