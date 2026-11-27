// Command isomorphic-studio is RawGo's flagship full-stack isomorphic reference
// application demonstrating Coherent Workflows 1 & 2 of the RawGo Upgrade Program:
//   - Unified Blade Grammar in resources/views/ ({{ $user->name }}, {{ $user?->profile?->bio ?? 'No bio' }},
//     @if, @foreach, <x-badge>, @markdown ... @endmarkdown) + /_view/manifest + lossless $rawgo_type (int64 & money)
//   - Expressive fluent routing (/studio/...), named routes (studio.workspace, studio.proposals.store),
//     model/param constraints, rawgo-sdspa epoch-scoped navigation, and rawgo-live server-authoritative components
//   - Starter Auth + Sanctum Personal Access Tokens + OAuth2/OIDC Discovery & PKCE + permission-scoped
//     AdminResourceRegistry (studio_proposals with sensitive field redaction and audited custom approve action)
//   - Markdown mail notification + durable NotificationInbox + authorized PublishRealtimeUpdate
//   - Persistent Hybrid SQL + Document workflow: pure-Go SQLite + rawmongo Minimongo, typed store.Changeset +
//     EXPLAIN QUERY PLAN, transactional HybridOutbox (EnqueueInSQLTx -> RelayPending -> drift -> ReconcileReadModel),
//     and durable queue job execution + WAL recovery
//   - Full backward compatibility with Universal Views, SchemaValidator.js, RawGoEditor, NexosJS, and Zenith WCAG 2.2 AA.
package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/access"
	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/deploy"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/live"
	"github.com/ericsonweah/rawgo/primitives/mail"
	"github.com/ericsonweah/rawgo/primitives/notify"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/rawmongo"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/security"
	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/validation"
	"github.com/ericsonweah/rawgo/primitives/view"
)

//go:embed resources/views
var embeddedStudioViews embed.FS

// ArticleProposalInput defines a single authoritative Go validation contract that is
// compiled once on the server and exported isomorphically to SchemaValidator.js and HTML5 attributes.
type ArticleProposalInput struct {
	Title       string `json:"title" validate:"required,min=4,max=80"`
	Slug        string `json:"slug" validate:"required,slug,min=3,max=48"`
	AuthorEmail string `json:"authorEmail" validate:"required,email"`
	Category    string `json:"category" validate:"required,oneof=architecture|primitives|frontend|persistence"`
	Priority    int    `json:"priority" validate:"required,between=1..5"`
	Backend     string `json:"backend"`
}

// StudioHybridProposal models an authoritative proposal persisted in pure-Go SQLite and store.DB,
// validated through typed store.Changeset[StudioHybridProposal], and projected into rawmongo via HybridOutbox.
type StudioHybridProposal struct {
	ID             string `json:"id" db:"id,primary" fillable:"false"`
	TenantID       string `json:"tenant_id" db:"tenant_id,index" fillable:"true"`
	Title          string `json:"title" db:"title" fillable:"true"`
	Slug           string `json:"slug" db:"slug,index" fillable:"true"`
	AuthorEmail    string `json:"author_email" db:"author_email" fillable:"true"`
	Category       string `json:"category" db:"category" fillable:"true"`
	Priority       int    `json:"priority" db:"priority" fillable:"true"`
	BudgetCents    int64  `json:"budget_cents" db:"budget_cents" fillable:"true"`
	Status         string `json:"status" db:"status,index" fillable:"true"`
	InternalSecret string `json:"internal_secret,omitempty" db:"internal_secret" guarded:"true"`
}

func (StudioHybridProposal) TableName() string {
	return "studio_hybrid_proposals"
}

// StudioHybridCommitResult reports the outcome of an atomic hybrid SQL + Outbox + Queue + Mail/Notify workflow.
type StudioHybridCommitResult struct {
	Proposal        StudioHybridProposal `json:"proposal"`
	OutboxID        string               `json:"outbox_id"`
	QueueJobID      string               `json:"queue_job_id"`
	MailJobID       string               `json:"mail_job_id"`
	NotificationID  string               `json:"notification_id"`
	MarkdownPreview string               `json:"markdown_preview"`
}

// StudioProposalCounterComponent is a server-authoritative rawgo-live component demonstrating
// deterministic component state evolution and action execution alongside unified Blade views.
type StudioProposalCounterComponent struct {
	WorkspaceID string `json:"workspace_id"`
	Endorsed    int    `json:"endorsed"`
	LastActor   string `json:"last_actor"`
}

func (c *StudioProposalCounterComponent) Name() string {
	return "studio-proposal-counter"
}

func (c *StudioProposalCounterComponent) Mount(_ context.Context, params live.Params) error {
	if ws, ok := params["workspace_id"].(string); ok && strings.TrimSpace(ws) != "" {
		c.WorkspaceID = strings.TrimSpace(ws)
	} else {
		c.WorkspaceID = "default-studio"
	}
	if c.Endorsed == 0 {
		c.Endorsed = 1
	}
	if c.LastActor == "" {
		c.LastActor = "architect-studio"
	}
	return nil
}

func (c *StudioProposalCounterComponent) Endorse(ctx context.Context) error {
	c.Endorsed++
	if p, ok := live.PrincipalFromContext(ctx); ok && p.UserID != "" {
		c.LastActor = p.UserID
	}
	return nil
}

func (c *StudioProposalCounterComponent) Render(_ context.Context) (live.HTML, error) {
	markup := fmt.Sprintf(
		`<div class="studio-live-endorser" data-workspace=%q data-endorsed-count="%d"><span data-testid="endorsed-count">Endorsements: %d</span> <small data-testid="endorsed-actor">by %s</small> <button type="button" live:click="Endorse">Endorse Workspace</button></div>`,
		html.EscapeString(c.WorkspaceID),
		c.Endorsed,
		c.Endorsed,
		html.EscapeString(c.LastActor),
	)
	return live.HTML(markup), nil
}

// StudioApp wraps an mvc.App configured for the Isomorphic Studio showcase.
type StudioApp struct {
	App            *mvc.App
	ProposalSchema *validation.IsomorphicSchema
	ViewsDir       string
	SQLiteDSN      string
	SQLDB          *rawsql.DB

	AfterCommitCount atomic.Int64

	mu             sync.RWMutex
	receivedEvents []event.Event
	completedJobs  []string
}

func resolveStudioViewsDir(dataDir string) (string, error) {
	if envDir := strings.TrimSpace(os.Getenv("STUDIO_VIEWS_DIR")); envDir != "" {
		return filepath.Abs(envDir)
	}
	cand := filepath.Join("resources", "views")
	if st, err := os.Stat(filepath.Join(cand, "studio", "workspace.blade.html")); err == nil && !st.IsDir() {
		return filepath.Abs(cand)
	}
	targetRoot := dataDir
	if strings.TrimSpace(targetRoot) == "" {
		var err error
		targetRoot, err = os.MkdirTemp("", "rawgo-studio-views-*")
		if err != nil {
			return "", err
		}
	}
	destDir := filepath.Join(targetRoot, "resources", "views")
	err := fs.WalkDir(embeddedStudioViews, "resources/views", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel("resources/views", p)
		if err != nil {
			return err
		}
		outPath := filepath.Join(destDir, rel)
		if d.IsDir() {
			return os.MkdirAll(outPath, 0o755)
		}
		raw, err := embeddedStudioViews.ReadFile(p)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
			return err
		}
		return os.WriteFile(outPath, raw, 0o644)
	})
	if err != nil {
		return "", err
	}
	return destDir, nil
}

// NewStudioApp constructs and seeds a complete Isomorphic Studio application instance.
func NewStudioApp(ctx context.Context, dataDir string, mongoURI string) (*StudioApp, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	viewsDir, err := resolveStudioViewsDir(dataDir)
	if err != nil {
		return nil, fmt.Errorf("resolve studio views dir: %w", err)
	}

	sqliteDSN := strings.TrimSpace(os.Getenv("SQL_DSN"))
	if sqliteDSN == "" {
		if strings.TrimSpace(dataDir) == "" {
			sqliteDSN = ":memory:"
		} else {
			sqliteDSN = filepath.Join(dataDir, "studio_hybrid.sqlite")
		}
	}

	cfg := config.New()
	cfg.Set("APP_NAME", "rawgo-isomorphic-studio")
	cfg.Set("APP_ENV", "development")
	cfg.Set("APP_SECRET", "rawgo-isomorphic-studio-secret-key-32-bytes")
	cfg.Set("VIEWS_DIR", viewsDir)
	cfg.Set("SQLITE_FILE", sqliteDSN)
	cfg.Set("OAUTH_ISSUER", "https://auth.studio.rawgo.local")
	cfg.Set("AUTH_REQUIRE_EMAIL_VERIFICATION", "true")
	if strings.TrimSpace(mongoURI) != "" {
		cfg.Set("MONGO_URI", strings.TrimSpace(mongoURI))
	}

	app, err := mvc.New(mvc.Options{
		Config:        cfg,
		DataDir:       dataDir,
		ViewsDir:      viewsDir,
		MongoDatabase: "studio_db",
		PrincipalResolver: func(_ context.Context, userID string) (*security.Principal, error) {
			if userID == "" || userID == "architect-studio" {
				return &security.Principal{
					ID:    "architect-studio",
					Roles: []string{"editor", "admin"},
					Attributes: map[string]string{
						"tenant_id":      "default",
						"email_verified": "true",
					},
				}, nil
			}
			// Return nil for starter-auth / Sanctum / OAuth2 principals so mvc resolves exact
			// tenant, scope, email_verified, and SecurityEpoch state from app.Auth.
			return nil, nil
		},
	})
	if err != nil {
		return nil, err
	}

	// Open pure-Go SQLite handle managed by app.SQLite (closed automatically on app.Shutdown).
	sqlStdDB, err := app.SQLite.Open(sqliteDSN)
	if err != nil {
		_ = app.Shutdown(ctx)
		return nil, fmt.Errorf("open studio sqlite (%s): %w", sqliteDSN, err)
	}
	sqlStdDB.SetMaxOpenConns(1)
	sqlDB, err := rawsql.OpenDB(sqlStdDB, rawsql.SQLite)
	if err != nil {
		_ = app.Shutdown(ctx)
		return nil, fmt.Errorf("open rawsql over sqlite: %w", err)
	}
	if err := app.HybridOutbox.EnsureOutboxSchema(ctx, sqlDB); err != nil {
		_ = app.Shutdown(ctx)
		return nil, fmt.Errorf("ensure hybrid outbox schema: %w", err)
	}
	if _, err := sqlDB.Exec(ctx, `CREATE TABLE IF NOT EXISTS studio_hybrid_proposals (
		id TEXT PRIMARY KEY,
		tenant_id TEXT NOT NULL,
		title TEXT NOT NULL,
		slug TEXT NOT NULL,
		author_email TEXT NOT NULL,
		category TEXT NOT NULL,
		priority INTEGER NOT NULL,
		budget_cents INTEGER NOT NULL,
		status TEXT NOT NULL
	)`); err != nil {
		_ = app.Shutdown(ctx)
		return nil, fmt.Errorf("create studio_hybrid_proposals table: %w", err)
	}
	if _, err := sqlDB.Exec(ctx, `CREATE INDEX IF NOT EXISTS idx_studio_hybrid_tenant_status ON studio_hybrid_proposals (tenant_id, status)`); err != nil {
		_ = app.Shutdown(ctx)
		return nil, fmt.Errorf("create idx_studio_hybrid_tenant_status: %w", err)
	}

	// Ensure corresponding store.DB table + secondary indexes exist for typed store.StoreQueryPlan inspection.
	if err := app.DB.WithTx(ctx, func(tx *store.Tx) error {
		return tx.CreateTableIfNotExists(store.TableSchema{
			Name: "studio_hybrid_proposals",
			Columns: []store.ColumnDef{
				{Name: "tenant_id", Index: true},
				{Name: "status", Index: true},
				{Name: "slug", Index: true},
			},
		})
	}); err != nil {
		_ = app.Shutdown(ctx)
		return nil, fmt.Errorf("create store table studio_hybrid_proposals: %w", err)
	}

	// Seed initial server-authoritative Live WorkspaceDocument in app.LiveStore
	if err := app.LiveStore.SeedDocument(ctx, live.WorkspaceDocument{
		ID:       "studio-doc-1",
		TenantID: "default",
		OwnerID:  "architect-studio",
		Title:    "Live Sovereign Runbook",
		Summary:  "Initial server-authoritative summary rendered by rawgo-view Blade.",
		Status:   "draft",
		Severity: "medium",
		Notes:    "Initial scratch note",
	}); err != nil {
		_ = app.Shutdown(ctx)
		return nil, fmt.Errorf("seed live workspace document: %w", err)
	}

	isoSchema, err := app.ExportStructValidationSchema(ArticleProposalInput{})
	if err != nil {
		_ = app.Shutdown(ctx)
		return nil, fmt.Errorf("export validation schema: %w", err)
	}

	studio := &StudioApp{
		App:            app,
		ProposalSchema: isoSchema,
		ViewsDir:       viewsDir,
		SQLiteDSN:      sqliteDSN,
		SQLDB:          sqlDB,
	}

	// Register durable background queue handler for proposal indexing.
	app.Queue.Register("studio.proposal.index", func(_ context.Context, job queue.Job) error {
		slug := strings.TrimSpace(job.Payload["slug"])
		if slug == "" {
			slug = job.ID
		}
		studio.mu.Lock()
		studio.completedJobs = append(studio.completedJobs, slug)
		studio.mu.Unlock()
		return nil
	})

	// Register RFC 9700 PKCE OAuth2 / OIDC public SPA client on app.OAuth2Server.
	if err := app.OAuth2Server.RegisterClient(auth.OAuthClientConfig{
		ClientID:          "studio-spa-client",
		ClientName:        "RawGo Isomorphic Studio SPA",
		Public:            true,
		RedirectURIs:      []string{"http://127.0.0.1:8095/studio/oauth/callback"},
		AllowedGrantTypes: []string{auth.GrantTypeAuthorizationCode, auth.GrantTypeRefreshToken},
		AllowedScopes:     []string{"openid", "profile", "email", "studio:read", "studio:write"},
	}); err != nil {
		_ = app.Shutdown(ctx)
		return nil, fmt.Errorf("register oauth2 client: %w", err)
	}

	// Register permission-scoped Nova-like Admin Resource "studio_proposals" with sensitive field
	// redaction, tenant isolation, destructive delete confirmation, and audited custom "approve" action.
	if err := app.AdminResources.Register(mvc.AdminResourceSpec{
		Slug:               "studio_proposals",
		Title:              "Studio Proposals",
		Collection:         "studio_proposals",
		AllowedFields:      []string{"title", "slug", "author_email", "category", "priority", "status", "budget_cents"},
		ReadOnlyFields:     []string{"approved_by", "approved_at"},
		SearchableFields:   []string{"title", "slug", "category"},
		SortableFields:     []string{"priority", "title"},
		RequiredPermission: "admin.studio_proposals",
		TenantScoped:       true,
		ConfirmDelete:      true,
		Actions: map[string]mvc.AdminResourceAction{
			"approve": {
				Name:               "approve",
				RequiredPermission: "admin.studio_proposals.approve",
				Handler: func(actCtx context.Context, mvcApp *mvc.App, record store.Record, params map[string]any) (any, error) {
					id, _ := record["id"].(string)
					reviewer := "system"
					if sp, ok := security.PrincipalFromContext(actCtx); ok && sp != nil && sp.ID != "" {
						reviewer = sp.ID
					}
					note, _ := params["note"].(string)
					var updated store.Record
					if uErr := mvcApp.DB.WithTx(actCtx, func(tx *store.Tx) error {
						var err error
						updated, err = tx.Update("studio_proposals", id, map[string]any{
							"status":      "approved",
							"approved_by": reviewer,
							"approved_at": time.Now().UTC().Format(time.RFC3339),
						})
						return err
					}); uErr != nil {
						return nil, uErr
					}
					if aErr := mvcApp.PublishMandatoryAudit(actCtx, "studio.proposal.approved", map[string]any{
						"proposal_id": id,
						"approved_by": reviewer,
						"note":        note,
						"api_secret":  "must-be-redacted",
					}, map[string]any{"resource": "studio_proposals"}); aErr != nil {
						return nil, aErr
					}
					return map[string]any{
						"proposal_id": id,
						"status":      updated["status"],
						"approved_by": reviewer,
					}, nil
				},
			},
		},
	}); err != nil {
		_ = app.Shutdown(ctx)
		return nil, fmt.Errorf("register studio_proposals admin resource: %w", err)
	}

	// Subscribe to browser-originated UniversalEventEnvelope v3 events and Live commits on Go app.Events
	app.Events.Subscribe("studio.**", func(_ context.Context, ev event.Event) error {
		studio.mu.Lock()
		studio.receivedEvents = append(studio.receivedEvents, ev)
		studio.mu.Unlock()
		return nil
	})
	app.Events.Subscribe("live.document.committed", func(_ context.Context, ev event.Event) error {
		studio.mu.Lock()
		studio.receivedEvents = append(studio.receivedEvents, ev)
		studio.mu.Unlock()
		return nil
	})

	// Seed initial unified records across "store", "sql", and (when configured) "mongo"
	backends := []string{"store", "sql"}
	if app.MongoDB != nil {
		backends = append(backends, "mongo")
	}
	for _, backend := range backends {
		_, err := app.ExecuteIsomorphicMutation(ctx, mvc.IsomorphicMutationSpec{
			Backend:    backend,
			Collection: "studio_articles_" + backend,
			Action:     "insert",
			ID:         "art-" + backend + "-1",
			Record: map[string]any{
				"id":          "art-" + backend + "-1",
				"title":       "Sovereign Full-Stack " + strings.ToUpper(backend),
				"slug":        "sovereign-fullstack-" + backend,
				"authorEmail": "architect@rawgo.dev",
				"category":    "architecture",
				"priority":    1,
				"status":      "published",
			},
		})
		if err != nil {
			_ = app.Shutdown(ctx)
			return nil, fmt.Errorf("seed %s failed: %w", backend, err)
		}
	}

	// Seed one initial hybrid SQLite + Outbox proposal (and relay to rawmongo if connected)
	if err := studio.seedInitialHybridProposal(ctx); err != nil {
		_ = app.Shutdown(ctx)
		return nil, fmt.Errorf("seed hybrid proposal: %w", err)
	}

	// Register the zero-eval, CSP-compliant browser studio client script under /assets/studio-client.js
	app.Assets.Register("studio-client.js", "application/javascript; charset=utf-8", []byte(studioClientJS))

	studio.registerRoutes()
	studio.registerUpgradeWorkflowRoutes()
	return studio, nil
}

func (s *StudioApp) seedInitialHybridProposal(ctx context.Context) error {
	err := rawsql.WithTx(ctx, s.SQLDB, rawsql.TxOptions{}, func(tx *rawsql.Tx) error {
		if _, e := tx.Exec(ctx, `INSERT OR IGNORE INTO studio_hybrid_proposals (id, tenant_id, title, slug, author_email, category, priority, budget_cents, status) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			"prop_seed_1", "default", "Unified Blade & SDSPA Blueprint", "unified-blade-sdspa", "architect@rawgo.dev", "architecture", 1, int64(245000), "published"); e != nil {
			return e
		}
		if s.App.MongoDB != nil {
			_, e := s.App.HybridOutbox.EnqueueInSQLTx(ctx, tx, mvc.HybridOutboxEntry{
				IdempotencyKey:   "idem_prop_seed_1",
				TenantID:         "default",
				AggregateType:    "studio_proposal",
				AggregateID:      "prop_seed_1",
				EventName:        "studio.hybrid.seeded",
				TargetCollection: "studio_hybrid_projections",
				Operation:        "upsert",
				Payload: map[string]any{
					"id":           "prop_seed_1",
					"tenant_id":    "default",
					"title":        "Unified Blade & SDSPA Blueprint",
					"slug":         "unified-blade-sdspa",
					"author_email": "architect@rawgo.dev",
					"category":     "architecture",
					"priority":     int64(1),
					"budget_cents": int64(245000),
					"status":       "published",
				},
			}, nil)
			if e != nil {
				return e
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	_ = s.App.DB.WithTx(ctx, func(tx *store.Tx) error {
		_, e := tx.Upsert("studio_hybrid_proposals", store.Record{
			"id":           "prop_seed_1",
			"tenant_id":    "default",
			"title":        "Unified Blade & SDSPA Blueprint",
			"slug":         "unified-blade-sdspa",
			"author_email": "architect@rawgo.dev",
			"category":     "architecture",
			"priority":     1,
			"budget_cents": int64(245000),
			"status":       "published",
		})
		return e
	})
	if s.App.MongoDB != nil {
		_, _ = s.App.HybridOutbox.RelayPending(ctx, s.SQLDB, s.App.MongoDB, 25)
	}
	return nil
}

// Routes returns the compiled route catalog on StudioApp's router.
func (s *StudioApp) Routes() []router.RouteInfo {
	return s.App.Router.Routes()
}

// ReceivedStudioEvents returns a snapshot of browser/studio events ingested into app.Events.
func (s *StudioApp) ReceivedStudioEvents() []event.Event {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]event.Event, len(s.receivedEvents))
	copy(out, s.receivedEvents)
	return out
}

// CompletedQueueJobs returns a snapshot of slugs processed by the durable "studio.proposal.index" queue worker.
func (s *StudioApp) CompletedQueueJobs() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]string, len(s.completedJobs))
	copy(out, s.completedJobs)
	return out
}

// RecordAudit emits a mandatory durable audit event with recursive secret redaction into app.Journal.
func (s *StudioApp) RecordAudit(ctx context.Context, name string, payload any, metadata map[string]any) error {
	return s.App.PublishMandatoryAudit(ctx, name, payload, metadata)
}

// GrantStudioAdminRole grants the permission-scoped studio_proposals admin & custom-approve role to subjectID in tenantID.
func (s *StudioApp) GrantStudioAdminRole(ctx context.Context, subjectID, tenantID string) error {
	if strings.TrimSpace(tenantID) == "" {
		tenantID = "default"
	}
	if err := s.App.Access.DefineRole(ctx, access.RoleDefinition{
		Name:        "studio_proposal_reviewer",
		TenantID:    tenantID,
		Permissions: []string{"admin.studio_proposals", "admin.studio_proposals.*", "admin.studio_proposals.approve"},
	}); err != nil {
		return err
	}
	return s.App.Access.AssignRole(ctx, access.RoleAssignment{
		ID:        "ra_studio_reviewer_" + subjectID,
		TenantID:  tenantID,
		SubjectID: subjectID,
		Role:      "studio_proposal_reviewer",
	})
}

// PublishRealtimeUpdate enforces AuthorizeRealtimeTopic before publishing to app.Realtime and app.Events.
func (s *StudioApp) PublishRealtimeUpdate(ctx context.Context, topic, eventName string, payload map[string]any) error {
	if err := s.App.AuthorizeRealtimeTopic(ctx, topic, false); err != nil {
		return err
	}
	raw, err := json.Marshal(map[string]any{
		"topic":   topic,
		"event":   eventName,
		"payload": payload,
	})
	if err != nil {
		return err
	}
	if s.App.Realtime != nil {
		s.App.Realtime.Publish(topic, eventName, string(raw))
	}
	return s.App.Events.Publish(ctx, event.Event{
		Name:           eventName,
		Source:         "studio.realtime",
		Broadcast:      true,
		BroadcastTopic: topic,
		Payload:        payload,
	})
}

// ExplainHybridProposalPlan inspects both SQLite's EXPLAIN QUERY PLAN and store.ModelQuery.InspectPlan.
func (s *StudioApp) ExplainHybridProposalPlan(ctx context.Context, tenantID, status string) ([]string, store.StoreQueryPlan, error) {
	rows, err := s.SQLDB.Query(ctx,
		`EXPLAIN QUERY PLAN SELECT id, tenant_id, title, slug, status, budget_cents FROM studio_hybrid_proposals WHERE tenant_id = ? AND status = ?`,
		tenantID, status,
	)
	if err != nil {
		return nil, store.StoreQueryPlan{}, err
	}
	defer rows.Close()
	var sqliteSteps []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if sErr := rows.Scan(&id, &parent, &notused, &detail); sErr != nil {
			return nil, store.StoreQueryPlan{}, sErr
		}
		sqliteSteps = append(sqliteSteps, detail)
	}
	storePlan := store.Model[StudioHybridProposal](s.App.DB).
		Where("tenant_id", "=", tenantID).
		Where("status", "=", status).
		InspectPlan(ctx)
	return sqliteSteps, storePlan, nil
}

// CommitHybridProposal validates untrusted input through store.Changeset[StudioHybridProposal],
// executes an atomic SQLite + HybridOutbox transaction (supporting rollback verification when simulateAbort is true),
// dispatches a durable background Queue job, and delivers Markdown mail + in-app NotificationInbox alerts.
func (s *StudioApp) CommitHybridProposal(
	ctx context.Context,
	tenantID string,
	recipientID string,
	rawInput map[string]any,
	simulateAbort bool,
) (*StudioHybridCommitResult, error) {
	if strings.TrimSpace(tenantID) == "" {
		tenantID = "default"
	}
	cs := store.NewChangeset[StudioHybridProposal]().
		Fillable("title", "slug", "author_email", "category", "priority", "budget_cents", "status").
		Guarded("internal_secret").
		FromMap(rawInput)
	patch, err := cs.ToMap()
	if err != nil {
		return nil, err
	}

	slug := strings.TrimSpace(fmt.Sprint(patch["slug"]))
	title := strings.TrimSpace(fmt.Sprint(patch["title"]))
	authorEmail := strings.TrimSpace(fmt.Sprint(patch["author_email"]))
	category := strings.TrimSpace(fmt.Sprint(patch["category"]))
	status := strings.TrimSpace(fmt.Sprint(patch["status"]))
	if status == "" || status == "<nil>" {
		status = "proposed"
	}
	if slug == "" || slug == "<nil>" || title == "" || title == "<nil>" || authorEmail == "" || authorEmail == "<nil>" {
		return nil, errors.New("title, slug, and author_email are required")
	}
	if category == "" || category == "<nil>" {
		category = "architecture"
	}
	priority := 3
	if pRaw, ok := patch["priority"]; ok {
		switch v := pRaw.(type) {
		case int:
			priority = v
		case int64:
			priority = int(v)
		case float64:
			priority = int(v)
		}
	}
	var budgetCents int64 = 150000
	if bRaw, ok := patch["budget_cents"]; ok {
		switch v := bRaw.(type) {
		case int:
			budgetCents = int64(v)
		case int64:
			budgetCents = v
		case float64:
			budgetCents = int64(v)
		}
	}

	prop := StudioHybridProposal{
		ID:          "prop_" + slug,
		TenantID:    tenantID,
		Title:       title,
		Slug:        slug,
		AuthorEmail: authorEmail,
		Category:    category,
		Priority:    priority,
		BudgetCents: budgetCents,
		Status:      status,
	}

	var outboxID string
	txErr := rawsql.WithTx(ctx, s.SQLDB, rawsql.TxOptions{}, func(tx *rawsql.Tx) error {
		if _, e := tx.Exec(ctx,
			`INSERT INTO studio_hybrid_proposals (id, tenant_id, title, slug, author_email, category, priority, budget_cents, status)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT(id) DO UPDATE SET title = excluded.title, status = excluded.status, budget_cents = excluded.budget_cents`,
			prop.ID, prop.TenantID, prop.Title, prop.Slug, prop.AuthorEmail, prop.Category, prop.Priority, prop.BudgetCents, prop.Status,
		); e != nil {
			return e
		}
		queued, e := s.App.HybridOutbox.EnqueueInSQLTx(ctx, tx, mvc.HybridOutboxEntry{
			IdempotencyKey:   "idem_" + prop.ID + "_" + prop.Status,
			TenantID:         prop.TenantID,
			AggregateType:    "studio_proposal",
			AggregateID:      prop.ID,
			EventName:        "studio.hybrid.committed",
			TargetCollection: "studio_hybrid_projections",
			Operation:        "upsert",
			Payload: map[string]any{
				"id":           prop.ID,
				"tenant_id":    prop.TenantID,
				"title":        prop.Title,
				"slug":         prop.Slug,
				"author_email": prop.AuthorEmail,
				"category":     prop.Category,
				"priority":     int64(prop.Priority),
				"budget_cents": prop.BudgetCents,
				"status":       prop.Status,
			},
		}, func(_ context.Context, _ mvc.HybridOutboxEntry) error {
			s.AfterCommitCount.Add(1)
			return nil
		})
		if e != nil {
			return e
		}
		outboxID = queued.ID
		if simulateAbort {
			return errors.New("simulated downstream policy abort")
		}
		return nil
	})
	if txErr != nil {
		return nil, txErr
	}

	// Mirror into store.DB so typed store.StoreQueryPlan & model helpers stay synchronized.
	_ = s.App.DB.WithTx(ctx, func(tx *store.Tx) error {
		_, e := tx.Upsert("studio_hybrid_proposals", store.Record{
			"id":           prop.ID,
			"tenant_id":    prop.TenantID,
			"title":        prop.Title,
			"slug":         prop.Slug,
			"author_email": prop.AuthorEmail,
			"category":     prop.Category,
			"priority":     prop.Priority,
			"budget_cents": prop.BudgetCents,
			"status":       prop.Status,
		})
		return e
	})

	// Enqueue durable background indexing job.
	enqJob, err := s.App.Queue.Enqueue(ctx, queue.Job{
		Type:           "studio.proposal.index",
		IdempotencyKey: "q_idem_" + prop.ID,
		TenantID:       prop.TenantID,
		Payload: map[string]string{
			"proposal_id": prop.ID,
			"slug":        prop.Slug,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("enqueue studio.proposal.index job: %w", err)
	}

	// Render Markdown mail template and enqueue via app.EnqueueMarkdownMail.
	mdBody := fmt.Sprintf("# Proposal Committed: %s\n\nSlug `%s` (%s) has been staged with budget **$%.2f**.",
		prop.Title, prop.Slug, prop.Category, float64(prop.BudgetCents)/100.0)
	lay := mail.DefaultMailLayout()
	lay.AppName = "RawGo Isomorphic Studio"
	renderedMD := mail.RenderMarkdownLayout(mdBody, lay)
	mailJobID, err := s.App.EnqueueMarkdownMail(ctx, mdBody, &lay, mail.Message{
		To:      []string{prop.AuthorEmail},
		Subject: "Studio Proposal Staged: " + prop.Title,
	})
	if err != nil {
		return nil, fmt.Errorf("enqueue markdown mail: %w", err)
	}

	// Persist durable in-app + mail notification in app.NotificationInbox.
	if strings.TrimSpace(recipientID) == "" {
		recipientID = "architect-studio"
	}
	notifID := "notif_" + prop.ID
	_, err = s.App.Notifications.Send(ctx, notify.Request{
		ID:               notifID,
		TenantID:         prop.TenantID,
		RecipientID:      recipientID,
		RecipientAddress: prop.AuthorEmail,
		Title:            "Proposal Staged: " + prop.Title,
		Body:             "Proposal " + prop.Slug + " committed to authoritative SQLite.",
		MarkdownBody:     mdBody,
		ActionURL:        "https://studio.rawgo.local/studio/proposals/" + prop.ID,
		Channels:         []string{"in_app", "mail"},
	})
	if err != nil {
		return nil, fmt.Errorf("send notification: %w", err)
	}

	return &StudioHybridCommitResult{
		Proposal:        prop,
		OutboxID:        outboxID,
		QueueJobID:      enqJob.ID,
		MailJobID:       mailJobID,
		NotificationID:  notifID,
		MarkdownPreview: renderedMD.HTMLBody,
	}, nil
}

// FlushHybridOutboxOnce relays pending SQLite outbox rows into rawmongo idempotently.
func (s *StudioApp) FlushHybridOutboxOnce(ctx context.Context) (mvc.HybridRelayReport, error) {
	if s.App.MongoDB == nil {
		return mvc.HybridRelayReport{}, errors.New("rawmongo database not configured")
	}
	return s.App.HybridOutbox.RelayPending(ctx, s.SQLDB, s.App.MongoDB, 50)
}

// AuthoritativeHybridRows reads all authoritative rows from SQLite studio_hybrid_proposals.
func (s *StudioApp) AuthoritativeHybridRows(ctx context.Context) ([]map[string]any, error) {
	rows, err := s.SQLDB.Query(ctx, `SELECT id, tenant_id, title, slug, author_email, category, priority, budget_cents, status FROM studio_hybrid_proposals ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var id, tid, title, slug, email, cat, st string
		var prio, cents int64
		if err := rows.Scan(&id, &tid, &title, &slug, &email, &cat, &prio, &cents, &st); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{
			"id":           id,
			"tenant_id":    tid,
			"title":        title,
			"slug":         slug,
			"author_email": email,
			"category":     cat,
			"priority":     prio,
			"budget_cents": cents,
			"status":       st,
		})
	}
	return out, nil
}

// ReconcileHybridProjections compares authoritative SQLite rows against rawmongo studio_hybrid_projections
// and optionally repairs drifted or orphaned documents.
func (s *StudioApp) ReconcileHybridProjections(ctx context.Context, repair bool) (mvc.HybridReconcileReport, error) {
	if s.App.MongoDB == nil {
		return mvc.HybridReconcileReport{}, errors.New("rawmongo database not configured")
	}
	srcRows, err := s.AuthoritativeHybridRows(ctx)
	if err != nil {
		return mvc.HybridReconcileReport{}, err
	}
	compareFields := []string{"tenant_id", "title", "slug", "author_email", "category", "priority", "budget_cents", "status"}
	return s.App.HybridOutbox.ReconcileReadModel(
		ctx,
		srcRows,
		"id",
		s.App.MongoDB.Collection("studio_hybrid_projections"),
		compareFields,
		repair,
	)
}

func (s *StudioApp) loadHybridProposalByID(ctx context.Context, tenantID, rawID string) (*StudioHybridProposal, error) {
	rows, err := s.SQLDB.Query(ctx,
		`SELECT id, tenant_id, title, slug, author_email, category, priority, budget_cents, status FROM studio_hybrid_proposals WHERE id = ?`,
		rawID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, nil
	}
	var p StudioHybridProposal
	if err := rows.Scan(&p.ID, &p.TenantID, &p.Title, &p.Slug, &p.AuthorEmail, &p.Category, &p.Priority, &p.BudgetCents, &p.Status); err != nil {
		return nil, err
	}
	if tenantID != "" && tenantID != "default" && p.TenantID != tenantID {
		return nil, nil
	}
	return &p, nil
}

func (s *StudioApp) registerUpgradeWorkflowRoutes() {
	app := s.App

	// 1. Unified Blade + SDSPA epoch-scoped workspace route (studio.workspace) with lossless $rawgo_type state
	app.RegisterSDSPAPageRoute("/studio/workspace", "studio.workspace", "studio-shell", "main", func(r *http.Request) (string, string, error) {
		var profile any = map[string]any{"bio": "Principal Systems Architect — Zero-Dependency Full-Stack"}
		if r.URL.Query().Get("nobio") == "1" {
			profile = nil
		}
		rows, err := s.AuthoritativeHybridRows(r.Context())
		if err != nil {
			return "", "", err
		}
		budgetMoney := view.NewPortableMoney(245000, "USD", 2)
		const unsafeJSSequence int64 = 9007199254740999 // > Number.MAX_SAFE_INTEGER -> encoded as {"$rawgo_type":"int64","value":"9007199254740999"}

		portableRaw, err := view.EncodePortableState(map[string]any{
			"workspace":      "studio-main",
			"budget":         budgetMoney,
			"ledgerSequence": unsafeJSSequence,
			"proposalCount":  len(rows),
		})
		if err != nil {
			return "", "", err
		}
		safePortableJSON := strings.ReplaceAll(string(portableRaw), "</", `<\/`)

		rendered, err := app.Views.RenderBladeFragment("studio.workspace", map[string]any{
			"user": map[string]any{
				"name":    "Ada Lovelace",
				"profile": profile,
			},
			"workspaceTier":     "Sovereign Enterprise",
			"budget":            budgetMoney,
			"ledgerSequence":    unsafeJSSequence,
			"operatorNotes":     "Verified [Runbook](https://rawgo.dev/runbook) with neutralized [Attack](javascript:alert(1)).",
			"proposals":         rows,
			"portableStateJSON": safePortableJSON,
		})
		if err != nil {
			return "", "", err
		}
		return "Isomorphic Studio Workspace", rendered, nil
	})

	// 2. Server-authoritative rawgo-live component route (/studio/live-counter)
	app.RegisterLiveComponentRoute(
		"/studio/live-counter",
		"studio.live.counter",
		"studio-proposal-counter",
		func() live.Component { return &StudioProposalCounterComponent{} },
	)

	// 3. Expressive fluent /studio/... route group with named routes, TokenCan scopes, and model/param constraints
	studioGroup := app.Router.Group("/studio")

	studioGroup.Post("/proposals", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "invalid JSON body"})
			return
		}
		tenantID := "default"
		recipientID := "architect-studio"
		if sp, ok := security.PrincipalFromContext(r.Context()); ok && sp != nil {
			if sp.ID != "" {
				recipientID = sp.ID
			}
			if sp.Attributes != nil && sp.Attributes["tenant_id"] != "" {
				tenantID = sp.Attributes["tenant_id"]
			}
		}
		abort, _ := body["simulate_abort"].(bool)
		delete(body, "simulate_abort")

		res, err := s.CommitHybridProposal(r.Context(), tenantID, recipientID, body, abort)
		if err != nil {
			status := http.StatusUnprocessableEntity
			if errors.Is(err, store.ErrMassAssignmentBlocked) {
				status = http.StatusForbidden
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(res)
	}, app.TokenCan("studio:write")).Name("studio.proposals.store")

	studioGroup.Get("/proposals/:proposalID", func(w http.ResponseWriter, r *http.Request) {
		bound, ok := mvc.BoundModelFromContext[StudioHybridProposal](r.Context(), "proposalID")
		if !ok || bound == nil {
			http.NotFound(w, r)
			return
		}
		var projected map[string]any
		if app.MongoDB != nil {
			var doc rawmongo.M
			if err := app.MongoDB.Collection("studio_hybrid_projections").FindOne(r.Context(), rawmongo.M{"_id": bound.ID}).Decode(&doc); err == nil {
				projected = doc
			}
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"proposal":   bound,
			"projection": projected,
		})
	},
		app.TokenCan("studio:read"),
		mvc.BindAuthorizedModel[StudioHybridProposal](app, "proposalID", "studio_hybrid_proposals", "", s.loadHybridProposalByID),
	).Where("proposalID", "^[a-zA-Z0-9_-]+$").Name("studio.proposals.show")

	studioGroup.Post("/outbox/flush", func(w http.ResponseWriter, r *http.Request) {
		rep, err := s.FlushHybridOutboxOnce(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	}).Name("studio.outbox.flush")

	studioGroup.Post("/outbox/reconcile", func(w http.ResponseWriter, r *http.Request) {
		repair := r.URL.Query().Get("repair") == "true" || r.URL.Query().Get("repair") == "1"
		rep, err := s.ReconcileHybridProjections(r.Context(), repair)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	}).Name("studio.outbox.reconcile")

	studioGroup.Get("/query-plan", func(w http.ResponseWriter, r *http.Request) {
		tenantID := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
		if tenantID == "" {
			tenantID = "default"
		}
		status := strings.TrimSpace(r.URL.Query().Get("status"))
		if status == "" {
			status = "published"
		}
		sqlitePlan, storePlan, err := s.ExplainHybridProposalPlan(r.Context(), tenantID, status)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"sqlite_explain_query_plan": sqlitePlan,
			"store_query_plan":          storePlan,
		})
	}).Name("studio.query.plan")

	studioGroup.Post("/realtime/publish", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Topic   string         `json:"topic"`
			Event   string         `json:"event"`
			Payload map[string]any `json:"payload"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid JSON", http.StatusBadRequest)
			return
		}
		if err := s.PublishRealtimeUpdate(r.Context(), req.Topic, req.Event, req.Payload); err != nil {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{"published": true, "topic": req.Topic})
	}).Name("studio.realtime.publish")
}

func (s *StudioApp) registerRoutes() {
	app := s.App

	// 1. Unified SQL + NoSQL Isomorphic Query endpoint
	app.Router.Get("/api/studio/records", func(w http.ResponseWriter, r *http.Request) {
		backend := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("backend")))
		if backend == "" {
			backend = "store"
		}
		res, err := app.ExecuteIsomorphicQuery(r.Context(), mvc.IsomorphicQuerySpec{
			Backend:    backend,
			Collection: "studio_articles_" + backend,
			SortField:  "id",
			Page:       1,
			PerPage:    25,
		})
		if err != nil {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	})

	// 2. Shared Isomorphic Validation + Unified Persistence Mutation endpoint
	app.Router.Post("/api/studio/proposals", func(w http.ResponseWriter, r *http.Request) {
		input, _, ok := mvc.BindAndValidateJSON[ArticleProposalInput](app, w, r)
		if !ok {
			return
		}
		backend := strings.ToLower(strings.TrimSpace(input.Backend))
		if backend == "" {
			backend = "store"
		}
		mutRes, err := app.ExecuteIsomorphicMutation(r.Context(), mvc.IsomorphicMutationSpec{
			Backend:    backend,
			Collection: "studio_articles_" + backend,
			Action:     "upsert",
			ID:         "art-" + backend + "-" + input.Slug,
			Record: map[string]any{
				"id":          "art-" + backend + "-" + input.Slug,
				"title":       input.Title,
				"slug":        input.Slug,
				"authorEmail": input.AuthorEmail,
				"category":    input.Category,
				"priority":    input.Priority,
				"status":      "published",
			},
		})
		if err != nil {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}
		if sessEnv, sErr := app.ExportSessionUniversalEventEnvelope(r, event.Event{
			Name:           fmt.Sprintf("data.%s.upsert", "studio_articles_"+backend),
			Source:         "mvc.data." + backend,
			Broadcast:      true,
			BroadcastTopic: "data.studio_articles_" + backend,
			CoalesceKey:    "studio_articles_" + backend + ":" + mutRes.ID,
			Payload:        mutRes.Envelope.Content.Payload,
		}); sErr == nil {
			mutRes.Envelope = sessEnv
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(mutRes)
	})

	// 3. Universal Event Fabric handshake & latest server-signed envelope endpoint
	app.Router.Get("/api/studio/fabric-handshake", func(w http.ResponseWriter, r *http.Request) {
		sess := app.Session(r)
		if sess == nil || strings.TrimSpace(sess.UserID()) == "" {
			if p, ok := security.PrincipalFromContext(r.Context()); !ok || p == nil || strings.TrimSpace(p.ID) == "" {
				http.Error(w, "authentication required", http.StatusUnauthorized)
				return
			}
		}
		keyID, sessSecret, err := app.DeriveSessionEventFabricKey(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		serverEv := event.Event{
			ID:             "evt_server_welcome_1",
			Name:           "studio.workspace.ready",
			Source:         "rawgo-isomorphic-studio",
			Broadcast:      true,
			BroadcastTopic: "studio.workspace",
			Payload: map[string]any{
				"studio":  "RawGo Isomorphic Studio",
				"version": "1.0.0",
			},
		}
		signedEnv, err := app.ExportSessionUniversalEventEnvelope(r, serverEv)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keyId":          keyID,
			"secretHex":      hex.EncodeToString(sessSecret),
			"serverEnvelope": signedEnv,
			"ingestedCount":  len(s.ReceivedStudioEvents()),
		})
	})

	// 4. Server-Rendered Universal View HTML Baseline + Progressive Isomorphic Hydration (GET /)
	app.Router.Get("/", func(w http.ResponseWriter, r *http.Request) {
		if sess, sErr := app.LoginSession(r, "architect-studio", "IsomorphicStudioBrowser"); sErr == nil && sess != nil {
			sess.Set("tenant_id", "default")
		}
		ctx := security.WithPrincipal(r.Context(), &security.Principal{
			ID:    "architect-studio",
			Roles: []string{"editor", "admin"},
			Attributes: map[string]string{
				"tenant_id": "default",
			},
		})
		r = r.WithContext(ctx)
		storeQ, _ := app.ExecuteIsomorphicQuery(ctx, mvc.IsomorphicQuerySpec{
			Backend:    "store",
			Collection: "studio_articles_store",
			SortField:  "id",
		})
		sqlQ, _ := app.ExecuteIsomorphicQuery(ctx, mvc.IsomorphicQuerySpec{
			Backend:    "sql",
			Collection: "studio_articles_sql",
			SortField:  "id",
		})
		var mongoQ *mvc.IsomorphicQueryResult
		if app.MongoDB != nil {
			mongoQ, _ = app.ExecuteIsomorphicQuery(ctx, mvc.IsomorphicQuerySpec{
				Backend:    "mongo",
				Collection: "studio_articles_mongo",
				SortField:  "id",
			})
		}

		pubState := map[string]any{
			"studioTitle":      "RawGo Isomorphic Studio",
			"activeDocumentId": "welcome",
			"storeQuery":       storeQ,
			"sqlQuery":         sqlQ,
			"mongoQuery":       mongoQ,
			"validationSchema": s.ProposalSchema,
		}
		uvScriptsHTML, err := view.RenderUniversalViewScripts(view.UniversalViewDescriptor{
			ID:           "uv-isomorphic-studio",
			View:         "studio.index",
			RootSelector: `[data-rawgo-view-root="uv-isomorphic-studio"]`,
			BuildID:      "studio-v1",
		}, pubState)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		schemaJSON, _ := s.ProposalSchema.JSON()
		liveFormsAttr, _ := s.ProposalSchema.LiveFormsAttributeJSON("proposalForm")

		liveBootHead := app.LiveEngine.BootHeadHTML(w, r)
		liveMount, err := app.LiveEngine.Mount(ctx, w, r, "workspace-editor", "studio-live-doc-1", live.Params{
			"doc_id":    "studio-doc-1",
			"tenant_id": "default",
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>RawGo Isomorphic Studio</title>
  %s
  %s
  <link rel="stylesheet" href="%s">
  <link rel="stylesheet" href="/api/editor/assets/rawgo-editor.css">
</head>
<body data-studio-ready="ssr">
  <main id="studio-root" data-rawgo-view-root="uv-isomorphic-studio" data-rn-view-root="uv-isomorphic-studio">
    <header>
      <h1>%s</h1>
      <p id="hydration-badge" data-uv-verified="false">SSR Functional Baseline Active</p>
    </header>

    <section id="persistence-section" aria-label="Unified SQL and NoSQL Persistence">
      <h2>Unified SQL + NoSQL Isomorphic Persistence</h2>
      <ul>
        <li id="backend-store-summary" data-backend="store" data-state-sha256="%s">store: %d record(s)</li>
        <li id="backend-sql-summary" data-backend="sql" data-state-sha256="%s">sql: %d record(s)</li>
        <li id="backend-mongo-summary" data-backend="mongo" data-state-sha256="%s">mongo: %d record(s)</li>
      </ul>
    </section>

    <section id="validation-section" aria-label="Shared Isomorphic Form Validation">
      <h2>Shared Isomorphic Schema Validation</h2>
      <script id="proposal-validation-schema" type="application/json">%s</script>
      <form id="proposal-form" action="/api/studio/proposals" method="POST" data-live-forms="%s">
        <div>
          <label for="field-title">Title</label>
          <input id="field-title" %s>
        </div>
        <div>
          <label for="field-slug">Slug</label>
          <input id="field-slug" %s>
        </div>
        <div>
          <label for="field-email">Author Email</label>
          <input id="field-email" %s>
        </div>
        <div>
          <label for="field-category">Category</label>
          <input id="field-category" %s>
        </div>
        <div>
          <label for="field-priority">Priority (1-5)</label>
          <input id="field-priority" %s>
        </div>
        <button type="submit">Submit Proposal</button>
      </form>
    </section>

    <section id="editor-section" aria-label="Embeddable Browser and Server Editor Studio">
      <h2>RawGo Editor &amp; Studio Bridge</h2>
      <textarea id="studio-code-editor" data-rawgo-editor="true" data-mode="markdown" data-language="markdown" data-document-id="welcome"># Welcome to RawGo Isomorphic Studio</textarea>
    </section>

    <section id="live-workspace-section" aria-label="Server-Authoritative Live Workspace Editor">
      %s
    </section>

    <pre id="studio-verification-log">SSR_BASELINE_RENDERED</pre>
  </main>

  %s
  <script src="/api/editor/assets/rawgo-editor.js"></script>
  <script type="module" src="%s"></script>
</body>
</html>`,
			view.FrontendImportMap("/_frontend"),
			liveBootHead,
			app.Assets.Path("rawgo.css"),
			view.UniversalMarkerText(1, "RawGo Isomorphic Studio"),
			safeStateSHA(storeQ), safeTotal(storeQ),
			safeStateSHA(sqlQ), safeTotal(sqlQ),
			safeStateSHA(mongoQ), safeTotal(mongoQ),
			strings.ReplaceAll(schemaJSON, "</", `<\/`),
			template.HTMLEscapeString(liveFormsAttr),
			s.ProposalSchema.HTMLAttributesString("title"),
			s.ProposalSchema.HTMLAttributesString("slug"),
			s.ProposalSchema.HTMLAttributesString("authorEmail"),
			s.ProposalSchema.HTMLAttributesString("category"),
			s.ProposalSchema.HTMLAttributesString("priority"),
			liveMount.HTML,
			uvScriptsHTML,
			app.Assets.Path("studio-client.js"),
		)
	})
}

func safeStateSHA(q *mvc.IsomorphicQueryResult) string {
	if q == nil {
		return ""
	}
	return q.StateSHA256
}

func safeTotal(q *mvc.IsomorphicQueryResult) int {
	if q == nil {
		return 0
	}
	return q.Total
}

const studioClientJS = `
(async function bootIsomorphicStudio() {
  const keepAlive = setInterval(() => {}, 40);
  const logEl = document.getElementById('studio-verification-log');
  const assert = (cond, msg) => {
    if (!cond) throw new Error('Studio assertion failed: ' + msg);
  };

  try {
    const { UniversalViewRuntime } = await import('@rawgo/view/universal');
    const { createSchemaValidator } = await import('@rawgo/reactive');
    const { BrowserEventFabric, UniversalEventEnvelope, WebEventCrypto } = await import('@rawgo/events');

    // 1. Verify Universal View Descriptor & Public State SHA-256 Digest
    const uvRuntime = new UniversalViewRuntime({ strictIntegrity: true });
    const descScript = document.querySelector('script[data-rawgo-universal-view]');
    assert(descScript !== null, 'Missing data-rawgo-universal-view descriptor script');
    const descriptor = JSON.parse(descScript.textContent);
    await uvRuntime.verifyDescriptor(descriptor);
    const verifiedState = await uvRuntime.readState(descriptor, document);
    assert(verifiedState.studioTitle === 'RawGo Isomorphic Studio', 'Unexpected studioTitle in verified state');

    const badge = document.getElementById('hydration-badge');
    badge.dataset.uvVerified = 'true';
    badge.textContent = 'Universal View Verified (' + descriptor.publicState.sha256.slice(0, 12) + ')';

    // 2. Verify Shared Isomorphic Validation Schema Parity in Browser (SchemaValidator.js)
    const schemaScript = document.getElementById('proposal-validation-schema');
    const exportedSchema = JSON.parse(schemaScript.textContent);
    const validator = createSchemaValidator(exportedSchema);

    const invalidCheck = validator.validateAll({
      title: 'ab',
      slug: 'INVALID SLUG!',
      authorEmail: 'not-an-email',
      category: 'unknown',
      priority: 99,
    });
    assert(invalidCheck.valid === false, 'Expected client SchemaValidator to reject invalid proposal');
    assert(invalidCheck.errors.title && invalidCheck.errors.slug && invalidCheck.errors.authorEmail, 'Expected field errors on title, slug, authorEmail');

    const validProposal = {
      title: 'Universal Isomorphic Architecture',
      slug: 'universal-isomorphic-arch',
      authorEmail: 'ada@rawgo.dev',
      category: 'architecture',
      priority: 5,
      backend: 'store',
    };
    const validCheck = validator.validateAll(validProposal);
    assert(validCheck.valid === true, 'Expected client SchemaValidator to accept validProposal: ' + JSON.stringify(validCheck.errors));

    // Submit valid proposal to server and verify 201 Created + signed UniversalEventEnvelope v3
    const propResp = await fetch('/api/studio/proposals', {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        'X-Requested-With': 'XMLHttpRequest',
        'X-CSRF-Token': document.querySelector('meta[name="live-csrf"]')?.content || '',
      },
      body: JSON.stringify(validProposal),
    });
    assert(propResp.status === 201, 'Expected 201 Created from POST /api/studio/proposals, got ' + propResp.status);
    const propResult = await propResp.json();
    assert(propResult.stateSha256 && propResult.envelope && propResult.envelope.security?.signature, 'Expected signed mutation envelope');

    // 3. Enhance RawGoEditor and apply a Studio Block Operation to /api/editor/welcome/ops
    const editors = window.RawGoEditor ? window.RawGoEditor.enhanceAll() : [];
    assert(editors.length === 1, 'Expected 1 enhanced RawGoEditor instance');
    editors[0].applyEdit({
      from: editors[0].getValue().length,
      to: editors[0].getValue().length,
      insert: '\n\nEdited live in Headless Chrome!',
      origin: 'input',
      forceNewGroup: true,
    });

    const opResp = await fetch('/api/editor/welcome/ops', {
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
            id: 'blk-chrome-1',
            type: 'paragraph',
            children: [{ text: 'Block committed from Headless Chrome Studio' }],
          },
        },
      }),
    });
    assert(opResp.status === 200, 'Expected 200 OK from POST /api/editor/welcome/ops');

    // 4. Verify UniversalEventFabric bidirectional HMAC-SHA256 with WebCrypto (crypto.subtle)
    const hsResp = await fetch('/api/studio/fabric-handshake');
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
    fabric.channel('studio.workspace', () => ({ allowed: true }));
    fabric.channel('data.studio_articles_store', () => ({ allowed: true }));
    await fabric.start();

    let serverEventVerified = false;
    fabric.dispatcher.on('studio.workspace.ready', (payload) => {
      if (payload && payload.studio === 'RawGo Isomorphic Studio') {
        serverEventVerified = true;
      }
    });
    const inRes = await fabric.inbound(hs.serverEnvelope, { remote: true });
    assert(inRes.accepted === true && serverEventVerified === true, 'BrowserEventFabric failed to verify server envelope');

    // Also verify the mutation envelope emitted by POST /api/studio/proposals
    const mutInRes = await fabric.inbound(propResult.envelope, { remote: true });
    assert(mutInRes.accepted === true, 'BrowserEventFabric failed to verify proposal mutation envelope');

    // Emit and sign a client-originated UniversalEventEnvelope v3 and POST to /api/events/fabric
    const clientEnvelope = await UniversalEventEnvelope.create({
      id: 'evt_chrome_studio_publish_1',
      name: 'studio.article.published',
      version: 1,
      channel: 'studio.workspace',
      audience: 'broadcast',
      payload: {
        slug: validProposal.slug,
        verifiedBy: 'headless-chrome',
      },
    }, {
      cryptoProvider,
      sign: true,
      application: 'rawgo-isomorphic-studio',
    });
    await fabric.close();

    const ingestResp = await fetch('/api/events/fabric', {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        'X-Requested-With': 'XMLHttpRequest',
        'X-CSRF-Token': document.querySelector('meta[name="live-csrf"]')?.content || '',
      },
      body: JSON.stringify(clientEnvelope),
    });
    assert(ingestResp.status === 202, 'Expected 202 Accepted from POST /api/events/fabric, got ' + ingestResp.status);

    // 5. Verify NexosJS R1.49 Browser Runtime (@rawgo/nexos) & Studio Overview
    const { NEXOS_VERSION, safeData, sanitizeUntrustedHtml } = await import('@rawgo/nexos');
    assert(NEXOS_VERSION === '0.2.0-r1.49', 'Unexpected NEXOS_VERSION: ' + NEXOS_VERSION);
    const cleanedHtml = sanitizeUntrustedHtml('<p onclick="evil()">Safe<b>Text</b><script>alert(1)<\/script></p>');
    assert(cleanedHtml.includes('<b>Text</b>') && !cleanedHtml.includes('<script') && !cleanedHtml.includes('onclick'), 'Unexpected sanitizeUntrustedHtml output: ' + cleanedHtml);
    const nexosResp = await fetch('/_nexos/studio?area=overview');
    assert(nexosResp.status === 200, 'Expected 200 OK from GET /_nexos/studio?area=overview');
    const nexosSnap = await nexosResp.json();
    assert(nexosSnap && nexosSnap.value && nexosSnap.value.buildId, 'Expected NexosJS Studio overview buildId');

    // 6. Verify Server-Authoritative RawGo Live Protocol v2 (WebSocket + Reactive Local State + Dirty Input Reconciliation)
    let liveWait = 0;
    while (!window.RawGoLive && liveWait < 50) {
      await new Promise((r) => setTimeout(r, 20));
      liveWait += 1;
    }
    assert(window.RawGoLive && window.RawGoLive.version === 2, 'Expected window.RawGoLive Protocol v2');

    const liveRoot = document.querySelector('[data-live-id="studio-live-doc-1"]');
    assert(liveRoot !== null, 'Expected [data-live-id="studio-live-doc-1"] container');

    // Toggle browser-local reactive inspector and update r-model scratchpad
    const toggleBtn = liveRoot.querySelector('[data-testid="toggle-inspector"]');
    assert(toggleBtn !== null, 'Expected [data-testid="toggle-inspector"]');
    toggleBtn.click();
    const inspectorEl = liveRoot.querySelector('[data-testid="local-inspector"]');
    assert(inspectorEl && !inspectorEl.hidden, 'Expected local inspector to become visible after toggle');

    const scratchInput = liveRoot.querySelector('#local-scratchpad-input');
    scratchInput.value = 'Chrome tab-local note';
    scratchInput.dispatchEvent(new Event('input', { bubbles: true }));
    const notePreview = liveRoot.querySelector('[data-testid="local-note-preview"]');
    assert(notePreview && notePreview.textContent === 'Chrome tab-local note', 'Expected r-text local note preview to update');

    // Focus unrelated operator notes input, enter dirty pending text, and set cursor selection [8, 13]
    const dirtyNotes = liveRoot.querySelector('#field-notes-studio-doc-1');
    assert(dirtyNotes !== null, 'Expected #field-notes-studio-doc-1');
    dirtyNotes.focus();
    dirtyNotes.value = 'Unsaved dirty operator note';
    dirtyNotes.setSelectionRange(8, 13);
    dirtyNotes.dispatchEvent(new Event('input', { bubbles: true }));

    // Trigger QuickStatus('published') over Live and wait for server patch (revision >= 2)
    let lastLiveFinish = null;
    document.addEventListener('live:action:finish', (ev) => {
      lastLiveFinish = ev.detail;
    });
    const quickPubBtn = liveRoot.querySelector('[data-testid="quick-publish"]');
    assert(quickPubBtn !== null, 'Expected [data-testid="quick-publish"]');
    quickPubBtn.click();

    let patchWait = 0;
    while (Number(liveRoot.getAttribute('data-live-rev') || '1') < 2 && patchWait < 40) {
      await fetch('/healthz');
      await new Promise((r) => setTimeout(r, 15));
      patchWait += 1;
    }
    assert(Number(liveRoot.getAttribute('data-live-rev') || '1') >= 2, 'Expected Live revision >= 2 after QuickStatus, finish=' + JSON.stringify(lastLiveFinish));
    const statusBadge = liveRoot.querySelector('[data-status-badge]');
    assert(statusBadge && statusBadge.getAttribute('data-status-badge') === 'published', 'Expected status badge to update to published');

    // Verify dirty pending input value, focus, cursor selection, and local reactive scratchpad survived server DOM morph!
    const notesAfter = liveRoot.querySelector('#field-notes-studio-doc-1');
    assert(notesAfter.value === 'Unsaved dirty operator note', 'Expected dirty input value to survive server patch, got: ' + notesAfter.value);
    assert(document.activeElement === notesAfter, 'Expected focus on #field-notes-studio-doc-1 to survive server patch');
    assert(notesAfter.selectionStart === 8 && notesAfter.selectionEnd === 13, 'Expected selection range [8, 13] to survive server patch');
    const previewAfter = liveRoot.querySelector('[data-testid="local-note-preview"]');
    assert(previewAfter && previewAfter.textContent === 'Chrome tab-local note', 'Expected local reactive scratchpad to survive server patch');

    logEl.textContent = 'ISOMORPHIC_STUDIO_ALL_CHECKS_PASSED';
    document.body.dataset.studioReady = 'PASS';
  } catch (err) {
    logEl.textContent = 'FAIL: ' + (err && err.stack ? err.stack : String(err));
    document.body.dataset.studioReady = 'FAIL';
  } finally {
    clearInterval(keepAlive);
  }
})();
`

// ExportOpsBundle synthesizes and Ed25519-signs a hardened containerless systemd, SQLite backup timer,
// macOS launchd, and 0600 .env.example production operations bundle for RawGo Isomorphic Studio.
func ExportOpsBundle(outDir string) (*deploy.ProductionBundleResult, ed25519.PublicKey, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	res, err := deploy.SynthesizeProductionBundle(outDir, deploy.ProductionBundleSpec{
		ServiceName:        "rawgo-isomorphic-studio",
		Description:        "RawGo Isomorphic Studio — Shared Blade SSR/Hydration, Live & SDSPA Production Service",
		BinaryPath:         "/opt/rawgo/rawgo-isomorphic-studio/bin/isomorphic-studio",
		WorkingDir:         "/opt/rawgo/rawgo-isomorphic-studio",
		DataDir:            "/var/lib/rawgo-isomorphic-studio",
		BackupDir:          "/var/backups/rawgo-isomorphic-studio",
		ListenAddr:         "127.0.0.1:8095",
		ServiceUser:        "rawgo",
		ServiceGroup:       "rawgo",
		MemoryMaxMB:        512,
		CPUQuotaPercent:    200,
		MaxOpenFiles:       65536,
		EnableMTLS:         false,
		BackupCronSchedule: "*-*-* *:00/30:00",
		BackupKeepLast:     12,
		EnvDefaults: map[string]string{
			"APP_ENV":    "production",
			"APP_SECRET": "REPLACE_WITH_64_HEX_STUDIO_SECRET",
		},
		SigningPrivateKey: priv,
	})
	if err != nil {
		return nil, nil, err
	}
	if err := deploy.VerifyProductionBundle(res.OutputDir, pub); err != nil {
		return nil, nil, err
	}
	return res, pub, nil
}

func main() {
	exportOpsBundleDir := flag.String("export-ops-bundle", "", "Synthesize & Ed25519-verify a containerless production ops bundle into <dir> and exit 0")
	flag.Parse()

	if strings.TrimSpace(*exportOpsBundleDir) != "" {
		res, pub, err := ExportOpsBundle(*exportOpsBundleDir)
		if err != nil {
			log.Fatalf("export-ops-bundle failed: %v", err)
		}
		fmt.Printf("Exported & verified Isomorphic Studio ops bundle in %s (pubkey=%s, files=%d)\n",
			res.OutputDir, hex.EncodeToString(pub), len(res.FileDigests))
		return
	}

	ctx := context.Background()
	miniMongo, err := rawmongo.StartMiniMongo()
	if err != nil {
		log.Fatalf("StartMiniMongo: %v", err)
	}
	defer miniMongo.Close()

	dataDir, err := os.MkdirTemp("", "rawgo-isomorphic-studio-*")
	if err != nil {
		log.Fatalf("MkdirTemp: %v", err)
	}
	defer os.RemoveAll(dataDir)

	studio, err := NewStudioApp(ctx, dataDir, miniMongo.URI())
	if err != nil {
		log.Fatalf("NewStudioApp: %v", err)
	}
	if err := studio.App.Start(ctx); err != nil {
		log.Fatalf("Start: %v", err)
	}
	defer func() { _ = studio.App.Shutdown(ctx) }()

	addr := "127.0.0.1:8095"
	if envAddr := strings.TrimSpace(os.Getenv("PORT")); envAddr != "" {
		addr = "127.0.0.1:" + envAddr
	}
	log.Printf("RawGo Isomorphic Studio listening on http://%s", addr)
	if err := http.ListenAndServe(addr, studio.App.Router); err != nil {
		log.Fatal(err)
	}
}
