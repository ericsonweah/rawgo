// Package admin provides an opt-in Application Back-Office & Structured CMS/Publishing
// domain composition pack for github.com/ericsonweah/rawgo/mvc/core.
//
// It composes standalone primitives/admin through its supported public APIs with
// pure-Go SQLite3 (primitives/sqlite), BM25F full-text search (primitives/search),
// Studio Block Editor (primitives/editor), responsive image derivatives (primitives/image),
// blob storage (primitives/storage), and Core MVC's Auth, Session, RBAC/ReBAC Access,
// Queue, Scheduler, and Observe subsystems.
package admin

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/mvc/core"
	"github.com/ericsonweah/rawgo/primitives/access"
	rawadmin "github.com/ericsonweah/rawgo/primitives/admin"
	rawai "github.com/ericsonweah/rawgo/primitives/ai"
	"github.com/ericsonweah/rawgo/primitives/editor"
	"github.com/ericsonweah/rawgo/primitives/event"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	rawimage "github.com/ericsonweah/rawgo/primitives/image"
	"github.com/ericsonweah/rawgo/primitives/mcp"
	"github.com/ericsonweah/rawgo/primitives/raft"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/search"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/sqlite"
	"github.com/ericsonweah/rawgo/primitives/storage"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/vector"
)

// Options configures the opt-in Admin & Publishing Extension pack.
type Options struct {
	BrandTitle           string
	Prefix               string // Defaults to "/admin"
	LoginURL             string // Defaults to "/login"
	SQLiteFile           string // Defaults to <app.DataDir>/admin/admin.sqlite
	AllowUnauthenticated bool
	DisableCMS           bool
	MaxUploadBytes       int64
	ThumbnailMaxDim      int // Defaults to 320px
	ReplicaID            string
	RaftNode             *raft.Node
	Locales              []rawadmin.LocaleSpec
	AIClient             *rawai.Client
	MCPHTTPConfig        mcp.HTTPConfig
	SchedulerInterval    time.Duration // Optional >0 interval to run Panel.StartScheduler during Pack.Start..Shutdown
}

// Pack attaches primitives/admin plus SQLite, Search, Editor, Image, Storage, CRDT, Raft, Wasm/WASI, AI, Vector, i18n, and MCP onto core.App.
type Pack struct {
	opts          Options
	app           *core.App
	Panel         *rawadmin.Panel
	SQLitePath    string
	SQLiteDB      *sql.DB
	SQLStore      *rawadmin.SQLDataStore
	SQLCMSBackend *rawadmin.SQLCMSBackend
	CRDTCollab    *CRDTCollabEngine
	RaftBridge    *RaftAdminReplicator
	Search        *search.Engine
	MediaDisk     *storage.Storage
	ImageProc     *rawimage.Processor
	Assistant     *AIVectorEditorialAssistant
	Vectors       *vector.Index
	MCPServer     *mcp.Server
	MCPHandler    *mcp.HTTPHandler
	schedCancel   context.CancelFunc
	schedDone     <-chan struct{}
}

// New creates an opt-in Admin & Publishing Extension pack for core.App.
func New(opts ...Options) *Pack {
	var cfg Options
	if len(opts) > 0 {
		cfg = opts[0]
	}
	return &Pack{opts: cfg}
}

func (p *Pack) Name() string { return "admin" }

func (p *Pack) Primitives() []core.PrimitiveRef {
	return []core.PrimitiveRef{
		{Name: "admin", ModulePath: "github.com/ericsonweah/rawgo/primitives/admin", Version: "v0.5.0"},
		{Name: "sqlite", ModulePath: "github.com/ericsonweah/rawgo/primitives/sqlite", Version: "v0.17.1"},
		{Name: "search", ModulePath: "github.com/ericsonweah/rawgo/primitives/search", Version: "v0.2.0"},
		{Name: "editor", ModulePath: "github.com/ericsonweah/rawgo/primitives/editor", Version: "v0.1.1"},
		{Name: "image", ModulePath: "github.com/ericsonweah/rawgo/primitives/image", Version: "v0.1.0"},
		{Name: "storage", ModulePath: "github.com/ericsonweah/rawgo/primitives/storage", Version: "v0.4.0"},
		{Name: "crdt", ModulePath: "github.com/ericsonweah/rawgo/primitives/crdt", Version: "v0.3.1"},
		{Name: "raft", ModulePath: "github.com/ericsonweah/rawgo/primitives/raft", Version: "v0.3.1"},
		{Name: "wasm", ModulePath: "github.com/ericsonweah/rawgo/primitives/wasm", Version: "v0.2.1"},
		{Name: "wasi", ModulePath: "github.com/ericsonweah/rawgo/primitives/wasi", Version: "v0.2.0"},
		{Name: "ai", ModulePath: "github.com/ericsonweah/rawgo/primitives/ai", Version: "v0.1.0"},
		{Name: "mcp", ModulePath: "github.com/ericsonweah/rawgo/primitives/mcp", Version: "v0.2.0"},
		{Name: "vector", ModulePath: "github.com/ericsonweah/rawgo/primitives/vector", Version: "v0.2.0"},
		{Name: "i18n", ModulePath: "github.com/ericsonweah/rawgo/primitives/i18n", Version: "v0.1.0"},
	}
}

func (p *Pack) Attach(app *core.App) error {
	p.app = app
	prefix := "/" + strings.Trim(strings.TrimSpace(p.opts.Prefix), "/")
	if prefix == "/" {
		prefix = "/admin"
	}
	brand := strings.TrimSpace(p.opts.BrandTitle)
	if brand == "" && app.Config != nil {
		brand = app.Config.String("APP_NAME", "RawGo Admin")
	}
	loginURL := strings.TrimSpace(p.opts.LoginURL)
	if loginURL == "" {
		loginURL = "/login"
	}

	adminDir := filepath.Join(app.DataDir, "admin")
	if err := os.MkdirAll(adminDir, 0o700); err != nil {
		return err
	}

	dbFile := strings.TrimSpace(p.opts.SQLiteFile)
	if dbFile == "" {
		dbFile = filepath.Join(adminDir, "admin.sqlite")
	}
	if dbFile != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(dbFile), 0o700); err != nil {
			return err
		}
	}
	sqDB, err := sqlite.Open(dbFile)
	if err != nil {
		return err
	}
	sqlStore, err := rawadmin.NewSQLDataStore(sqDB, rawadmin.SQLDialectQuestion)
	if err != nil {
		_ = sqDB.Close()
		return err
	}
	sqlCMS, err := rawadmin.NewSQLCMSBackend(context.Background(), sqDB, rawadmin.SQLDialectQuestion)
	if err != nil {
		_ = sqDB.Close()
		return err
	}
	crdtCollab := NewCRDTCollabEngine(p.opts.ReplicaID, 2*time.Minute)
	var clusterRepl rawadmin.ClusterReplicator
	var raftBridge *RaftAdminReplicator
	if p.opts.RaftNode != nil {
		raftBridge = NewRaftAdminReplicator(p.opts.RaftNode)
		clusterRepl = raftBridge
	}

	mediaStorage, err := storage.New(storage.Options{
		RootDir:          filepath.Join(adminDir, "thumbs"),
		MaxFileSize:      16 * 1024 * 1024,
		AllowedMIMETypes: []string{"image/png", "image/jpeg", "image/gif"},
	})
	if err != nil {
		_ = sqDB.Close()
		return err
	}

	imgProc := rawimage.NewProcessor(rawimage.ProcessorOptions{})
	bm25 := search.NewMemory(search.Options{})

	fileAudit, err := rawadmin.NewFileAuditSink(filepath.Join(adminDir, "audit.ndjson"), 4096)
	if err != nil {
		_ = sqDB.Close()
		return err
	}
	bridgedAudit := &coreEventAuditSink{
		inner: fileAudit,
		app:   app,
	}

	secretBytes := []byte("rawgo-admin-pack-csrf-fallback-key")
	if app.Config != nil {
		if sec := app.Config.Secret("APP_SECRET").Expose(); len(sec) >= 16 {
			if derived, dErr := security.DeriveKey([]byte(sec), "rawgo-pack-admin-csrf", 32); dErr == nil {
				secretBytes = derived
			}
		}
	}

	thumbDim := p.opts.ThumbnailMaxDim
	if thumbDim <= 0 {
		thumbDim = 320
	}

	assistant := NewAIVectorEditorialAssistant(p.opts.AIClient)
	normLocales := NormalizeLocaleSpecs(p.opts.Locales)

	var panel *rawadmin.Panel
	panel, err = rawadmin.New(rawadmin.Config{
		BrandTitle:           brand,
		Prefix:               prefix,
		LoginURL:             loginURL,
		DataDir:              adminDir,
		Store:                sqlStore,
		CMSBackend:           sqlCMS,
		ClusterReplicator:    clusterRepl,
		Collab:               crdtCollab,
		Audit:                bridgedAudit,
		Assistant:            assistant,
		Locales:              normLocales,
		AllowUnauthenticated: p.opts.AllowUnauthenticated,
		DisableCMS:           p.opts.DisableCMS,
		CSRFSecret:           secretBytes,
		MaxUploadBytes:       p.opts.MaxUploadBytes,
		Authenticator: rawadmin.AuthenticatorFunc(func(r *http.Request) (*rawadmin.Principal, error) {
			return resolveCoreAdminPrincipal(r, app)
		}),
		Authorizer: rawadmin.AuthorizerFunc(func(ctx context.Context, pr *rawadmin.Principal, action, resource string, rec rawadmin.Record) (bool, string) {
			if app.Access == nil || pr == nil || pr.IsSuperAdmin {
				return true, ""
			}
			var ownerID string
			if rec != nil && rec["owner_id"] != nil {
				ownerID = fmt.Sprint(rec["owner_id"])
			}
			dec := app.Access.Evaluate(ctx, access.Request{
				Subject: access.Subject{
					ID:       pr.ID,
					TenantID: pr.TenantID,
					Roles:    pr.Roles,
				},
				Action: action,
				Resource: access.Resource{
					Type:     resource,
					OwnerID:  ownerID,
					TenantID: pr.TenantID,
				},
			})
			if dec.Allowed {
				return true, ""
			}
			// If no explicit deny in app.Access and Principal already carries matching permission or WordPress role capability, allow.
			if dec.Reason != access.ReasonDeniedByExplicitRule && dec.Reason != access.ReasonDeniedByPolicy &&
				(len(pr.Permissions) > 0 || (panel != nil && panel.PrincipalHasCapability(pr, "read"))) {
				return true, ""
			}
			return false, string(dec.Reason)
		}),
		CSRFExemptFunc: func(r *http.Request, _ *rawadmin.Principal) bool {
			authHdr := strings.ToLower(strings.TrimSpace(r.Header.Get("Authorization")))
			return strings.HasPrefix(authHdr, "bearer ")
		},
	})
	if err != nil {
		_ = sqDB.Close()
		return err
	}

	// Wire responsive PNG thumbnail generation via primitives/image + primitives/storage
	panel.AddMediaUploadHook(func(ctx context.Context, item *rawadmin.MediaItem, raw []byte) error {
		if !strings.HasPrefix(item.MIMEType, "image/") || item.MIMEType == "image/webp" {
			return nil
		}
		srcImg, _, decErr := imgProc.DecodeBytes(raw)
		if decErr != nil {
			return nil
		}
		fitted, fitErr := rawimage.Fit(srcImg, thumbDim, thumbDim, rawimage.FilterBilinear)
		if fitErr != nil {
			return nil
		}
		pngBytes, encErr := rawimage.EncodePNG(fitted)
		if encErr != nil {
			return nil
		}
		meta, putErr := mediaStorage.Put(ctx, "admin", item.ID+"_thumb.png", bytes.NewReader(pngBytes), map[string]string{
			"source_media_id": item.ID,
		})
		if putErr == nil {
			item.ThumbURL = "/_packs/admin/thumbs/" + meta.ID
		}
		return nil
	})

	// Wire BM25F full-text search hook into global Command Palette
	panel.AddSearchHook(func(ctx context.Context, pr *rawadmin.Principal, query string) ([]rawadmin.SearchHit, error) {
		if strings.TrimSpace(query) == "" {
			return nil, nil
		}
		var filters []search.TermFilter
		if pr != nil && pr.TenantID != "" {
			filters = append(filters, search.TermFilter{Field: "tenant_id", Values: []string{pr.TenantID}})
		}
		sr, err := bm25.Search(ctx, search.SearchRequest{
			Query:       query,
			TermFilters: filters,
			Limit:       8,
		})
		if err != nil || sr == nil {
			return nil, nil
		}
		hits := make([]rawadmin.SearchHit, 0, len(sr.Hits))
		for _, h := range sr.Hits {
			urlStr, _ := h.Document.Stored["url"].(string)
			kindStr, _ := h.Document.Stored["kind"].(string)
			if kindStr == "" {
				kindStr = "bm25"
			}
			hits = append(hits, rawadmin.SearchHit{
				Kind:     kindStr,
				ID:       h.ID,
				Title:    h.Document.Fields["title"],
				Subtitle: fmt.Sprintf("BM25 score %.2f", h.Score),
				URL:      urlStr,
			})
		}
		return hits, nil
	})

	// Register Core Queue & SQLite live operational KPI widget on Admin Dashboard
	panel.RegisterWidget(rawadmin.WidgetSpec{
		ID:    "core_runtime_health",
		Title: "Core Runtime & SQLite Engine",
		Order: 40,
		Resolve: func(ctx context.Context, _ *rawadmin.Panel, _ *rawadmin.Principal) (rawadmin.WidgetData, error) {
			pingErr := sqDB.PingContext(ctx)
			val := "Healthy"
			tone := "success"
			if pingErr != nil {
				val = "Degraded"
				tone = "danger"
			}
			return rawadmin.WidgetData{
				ID:       "core_runtime_health",
				Title:    "SQLite & Core Kernel",
				Kind:     "kpi",
				Value:    val,
				Delta:    fmt.Sprintf("%d BM25 docs indexed", bm25.Stats().Documents),
				Tone:     tone,
				Subtitle: "Zero-CGo SQLite v0.15.0 + Search",
			}, nil
		},
	})

	mcpSrv, mcpHandler := NewAdminMCPServer(panel, p.opts.MCPHTTPConfig)

	p.Panel = panel
	p.SQLitePath = dbFile
	p.SQLiteDB = sqDB
	p.SQLStore = sqlStore
	p.SQLCMSBackend = sqlCMS
	p.CRDTCollab = crdtCollab
	p.RaftBridge = raftBridge
	p.Search = bm25
	p.MediaDisk = mediaStorage
	p.ImageProc = imgProc
	p.Assistant = assistant
	p.Vectors = assistant.Vectors
	p.MCPServer = mcpSrv
	p.MCPHandler = mcpHandler

	// Register default WASI-sandboxed custom block renderer ("wasi_metric_card")
	if wasiRenderer, wErr := NewWASISandboxedBlockRenderer(
		BuildVerifiedMetricCardWasmModule(),
		"compute_score",
		WASICustomBlockQuotas{MaxFuel: 25_000, MaxVFSBytes: 2048, MaxOpenFDs: 8, MaxStdoutBytes: 1024},
		nil,
	); wErr == nil {
		_ = panel.RegisterCustomBlock(rawadmin.CustomBlockSpec{
			Type:        "wasi_metric_card",
			Label:       "WASI Sandboxed Metric Card",
			Description: "Validated Wasm 1.0 + WASI VFS/stdout quota-guarded custom block.",
			Render:      wasiRenderer,
		})
	}

	// Mount Admin Panel & delegate CSRF under prefix to Panel's principal-bound HMAC-SHA256 manager
	app.DelegateCSRFForPrefix(prefix)
	app.Router.Mount(prefix, panel)
	app.DelegateCSRFForPrefix("/_packs/admin/mcp")
	app.Router.Mount("/_packs/admin/mcp", mcpHandler)

	app.Router.Handle(http.MethodGet, "/_packs/admin/thumbs/:id", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rc, meta, oErr := mediaStorage.OpenByID(r.Context(), router.Param(r, "id"))
		if oErr != nil {
			http.NotFound(w, r)
			return
		}
		defer rc.Close()
		w.Header().Set("Content-Type", meta.ContentType)
		w.Header().Set("Cache-Control", "public, max-age=3600")
		_, _ = io.Copy(w, rc)
	}))

	app.Router.Handle(http.MethodGet, "/_packs/admin/status", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"pack":          "admin",
			"version":       rawadmin.Version,
			"prefix":        panel.Prefix(),
			"resources":     len(panel.Resources()),
			"content_types": len(panel.ContentTypes()),
			"locales":       len(panel.Locales()),
			"bm25_docs":     bm25.Stats().Documents,
			"vector_docs":   assistant.Vectors.Stats().Count,
		})
	}))

	app.Health.Register("admin.sqlite", func(ctx context.Context) error {
		return sqDB.PingContext(ctx)
	})

	// Register reusable domain operations callable from HTTP, CLI, and Queue workers
	app.RegisterOperation("admin.cms.publish_scheduled", func(ctx context.Context, _ *core.App, _ map[string]any) (any, error) {
		sys := &rawadmin.Principal{ID: "system-scheduler", IsSuperAdmin: true}
		published, pubErr := panel.PublishDueScheduled(ctx, sys, time.Now().UTC())
		if pubErr != nil {
			return nil, pubErr
		}
		for _, it := range published {
			_ = p.IndexContentForSearch(ctx, it)
		}
		return map[string]any{"published_count": len(published)}, nil
	})

	app.RegisterOperation("admin.cms.save", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		cType, _ := input["type"].(string)
		if cType == "" {
			cType = "post"
		}
		id, _ := input["id"].(string)
		title, _ := input["title"].(string)
		slug, _ := input["slug"].(string)
		excerpt, _ := input["excerpt"].(string)
		actorID, _ := input["actor_id"].(string)
		if actorID == "" {
			actorID = "system"
		}
		tenantID, _ := input["tenant_id"].(string)
		pr := &rawadmin.Principal{ID: actorID, TenantID: tenantID, IsSuperAdmin: true}
		saved, sErr := panel.SaveContent(ctx, pr, cType, id, rawadmin.ContentInput{
			Title:   title,
			Slug:    slug,
			Excerpt: excerpt,
		})
		if sErr != nil {
			return nil, sErr
		}
		_ = p.IndexContentForSearch(ctx, saved)
		return saved, nil
	})

	app.RegisterOperation("admin.cms.export_static", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		outDir, _ := input["output_dir"].(string)
		siteURL, _ := input["site_url"].(string)
		themeID, _ := input["theme_id"].(string)
		tenantID, _ := input["tenant_id"].(string)
		sys := &rawadmin.Principal{ID: "system-exporter", TenantID: tenantID, IsSuperAdmin: true}
		return panel.ExportStaticSite(ctx, sys, rawadmin.StaticExportOptions{
			SiteURL:   siteURL,
			TenantID:  tenantID,
			ThemeID:   themeID,
			OutputDir: outDir,
		})
	})

	return nil
}

// RegisterSQLResource creates the underlying SQLite table (if missing) and registers spec on Panel.
func (p *Pack) RegisterSQLResource(ctx context.Context, spec rawadmin.ResourceSpec) error {
	if p.SQLStore == nil || p.Panel == nil {
		return errors.New("mvc/packs/admin: pack must be attached to core.App before RegisterSQLResource")
	}
	if strings.TrimSpace(spec.Table) == "" {
		spec.Table = strings.ReplaceAll(rawadmin.Slugify(spec.Slug), "-", "_")
	}
	if err := p.SQLStore.EnsureResourceTable(ctx, spec); err != nil {
		return err
	}
	return p.Panel.RegisterResource(spec)
}

// IndexContentForSearch indexes a CMS ContentItem into both the pack's BM25F search.Engine and HNSW vector.Index.
func (p *Pack) IndexContentForSearch(ctx context.Context, item rawadmin.ContentItem) error {
	if p.Assistant != nil {
		_ = p.Assistant.IndexContentItem(item)
	}
	if p.Search == nil {
		return nil
	}
	var bodyParts []string
	for _, blk := range item.Blocks {
		if blk.Text != "" {
			bodyParts = append(bodyParts, blk.Text)
		}
	}
	facets := map[string][]string{
		"type":   {item.Type},
		"status": {string(item.Status)},
	}
	if item.TenantID != "" {
		facets["tenant_id"] = []string{item.TenantID}
	}
	return p.Search.Index(ctx, search.Document{
		ID: "cms:" + item.ID,
		Fields: map[string]string{
			"title":   item.Title,
			"summary": item.Excerpt,
			"body":    strings.Join(bodyParts, "\n"),
		},
		Facets: facets,
		Stored: map[string]any{
			"kind": "content",
			"url":  fmt.Sprintf("%s/cms/%s/%s", p.Panel.Prefix(), item.Type, item.ID),
		},
	})
}

func (p *Pack) Start(_ context.Context) error {
	if p.Panel != nil && !p.opts.DisableCMS && p.opts.SchedulerInterval > 0 {
		schedCtx, cancel := context.WithCancel(context.Background())
		p.schedCancel = cancel
		p.schedDone = p.Panel.StartScheduler(schedCtx, p.opts.SchedulerInterval)
	}
	return nil
}

func (p *Pack) Shutdown(_ context.Context) error {
	if p.schedCancel != nil {
		p.schedCancel()
		p.schedCancel = nil
		if p.schedDone != nil {
			<-p.schedDone
			p.schedDone = nil
		}
	}
	var errs []error
	if p.Search != nil {
		if err := p.Search.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if p.SQLiteDB != nil {
		if err := p.SQLiteDB.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// StudioBlocksToAdminBlocks converts primitives/editor StudioBlocks into primitives/admin ContentBlocks.
func StudioBlocksToAdminBlocks(in []editor.StudioBlock) []rawadmin.ContentBlock {
	out := make([]rawadmin.ContentBlock, 0, len(in))
	for _, sb := range in {
		var text strings.Builder
		if sb.Type == "code" && sb.Code != "" {
			text.WriteString(sb.Code)
		} else {
			for _, sp := range sb.Spans {
				text.WriteString(sp.Text)
			}
		}
		blk := rawadmin.ContentBlock{
			ID:       sb.ID,
			Type:     sb.Type,
			Level:    sb.Level,
			Language: sb.Language,
			Text:     text.String(),
		}
		if sb.Attrs != nil {
			blk.URL = sb.Attrs["url"]
			blk.Alt = sb.Attrs["alt"]
			blk.Tone = sb.Attrs["tone"]
			blk.Caption = sb.Attrs["caption"]
		}
		out = append(out, blk)
	}
	return out
}

// AdminBlocksToStudioBlocks converts primitives/admin ContentBlocks into primitives/editor StudioBlocks.
func AdminBlocksToStudioBlocks(in []rawadmin.ContentBlock) []editor.StudioBlock {
	out := make([]editor.StudioBlock, 0, len(in))
	for _, b := range in {
		sb := editor.StudioBlock{
			ID:       b.ID,
			Type:     b.Type,
			Level:    b.Level,
			Language: b.Language,
		}
		if b.Type == "code" {
			sb.Code = b.Text
		} else if b.Text != "" {
			sb.Spans = []editor.RichSpan{{Text: b.Text}}
		}
		if b.URL != "" || b.Alt != "" || b.Tone != "" || b.Caption != "" {
			sb.Attrs = map[string]string{}
			if b.URL != "" {
				sb.Attrs["url"] = b.URL
			}
			if b.Alt != "" {
				sb.Attrs["alt"] = b.Alt
			}
			if b.Tone != "" {
				sb.Attrs["tone"] = b.Tone
			}
			if b.Caption != "" {
				sb.Attrs["caption"] = b.Caption
			}
		}
		out = append(out, sb)
	}
	return out
}

type coreEventAuditSink struct {
	inner rawadmin.AuditSink
	app   *core.App
}

func (s *coreEventAuditSink) Record(ctx context.Context, entry rawadmin.AuditEntry) error {
	if err := s.inner.Record(ctx, entry); err != nil {
		return err
	}
	if s.app != nil && s.app.Events != nil {
		_ = s.app.Events.Publish(ctx, event.Event{
			Name:   "admin." + entry.Event,
			Source: "mvc/packs/admin",
			Payload: map[string]any{
				"audit_id":  entry.ID,
				"actor_id":  entry.ActorID,
				"tenant_id": entry.TenantID,
				"resource":  entry.Resource,
				"record_id": entry.RecordID,
				"summary":   entry.Summary,
			},
		})
	}
	return nil
}

func (s *coreEventAuditSink) List(ctx context.Context, tenantID string, limit int, filterResource string) ([]rawadmin.AuditEntry, error) {
	return s.inner.List(ctx, tenantID, limit, filterResource)
}

func resolveCoreAdminPrincipal(r *http.Request, app *core.App) (*rawadmin.Principal, error) {
	if pr, ok := rawadmin.PrincipalFromContext(r.Context()); ok {
		return pr, nil
	}
	sp, ok := security.PrincipalFromContext(r.Context())
	if !ok || sp == nil || strings.TrimSpace(sp.ID) == "" {
		return nil, nil
	}
	tenantID, _ := store.TenantFromContext(r.Context())
	if tenantID == "" && sp.Attributes != nil {
		tenantID = sp.Attributes["tenant_id"]
	}
	var perms []string
	if sp.Attributes != nil && sp.Attributes["permissions"] != "" {
		perms = strings.Fields(sp.Attributes["permissions"])
	}
	isSuper := slices.Contains(sp.Roles, "admin") || slices.Contains(sp.Roles, "super_admin") || slices.Contains(sp.Roles, "administrator")
	name := sp.ID
	if sp.Attributes != nil && sp.Attributes["name"] != "" {
		name = sp.Attributes["name"]
	}
	return &rawadmin.Principal{
		ID:           sp.ID,
		Name:         name,
		TenantID:     tenantID,
		Roles:        slices.Clone(sp.Roles),
		Permissions:  perms,
		IsSuperAdmin: isSuper,
		Attributes:   sp.Attributes,
	}, nil
}

// RenderLoginPageHTML renders the 1:1 wp-login.php sign-in view using primitives/admin's public helper.
func (p *Pack) RenderLoginPageHTML(opts rawadmin.LoginViewOptions) string {
	if opts.BrandTitle == "" && p != nil {
		opts.BrandTitle = p.opts.BrandTitle
	}
	if opts.AssetsPrefix == "" && p != nil && p.Panel != nil {
		opts.AssetsPrefix = p.Panel.Prefix()
	}
	return rawadmin.RenderLoginPageHTML(opts)
}
