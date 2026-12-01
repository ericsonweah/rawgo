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
	"html/template"
	"io"
	"io/fs"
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
	"github.com/ericsonweah/rawgo/primitives/css"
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
	Themes               []rawadmin.ThemeSpec
	ThemeDirs            map[string]string
	ThemeFS              map[string]fs.FS
	ActiveThemeID          string
	AppThemeOverrides      rawadmin.ThemeAppOverrides
	WhiteLabel             rawadmin.AdminWhiteLabelConfig
	RequireWCAGAAOnPublish bool
	CustomizerPreviewURL   string
	MountPublicSite        bool
	PublicSitePrefix     string
	PublicSiteLogoutURL  string
	Plugins              []rawadmin.PluginSpec
	AIClient             *rawai.Client
	MCPHTTPConfig        mcp.HTTPConfig
	SchedulerInterval    time.Duration // Optional >0 interval to run Panel.StartScheduler during Pack.Start..Shutdown
}

// Pack attaches primitives/admin plus SQLite, Search, Editor, Image, Storage, CRDT, Raft, Wasm/WASI, AI, Vector, i18n, and MCP onto core.App.
type Pack struct {
	opts             Options
	app              *core.App
	Panel            *rawadmin.Panel
	SQLitePath       string
	SQLiteDB         *sql.DB
	SQLStore         *rawadmin.SQLDataStore
	SQLCMSBackend    *rawadmin.SQLCMSBackend
	CRDTCollab       *CRDTCollabEngine
	RaftBridge       *RaftAdminReplicator
	Search           *search.Engine
	MediaDisk        *storage.Storage
	ImageProc        *rawimage.Processor
	Assistant        *AIVectorEditorialAssistant
	Vectors          *vector.Index
	MCPServer        *mcp.Server
	MCPHandler       *mcp.HTTPHandler
	GraphQLBridge    *AdminGraphQLBridge
	StorageBridge    *PackStorageBridge
	ContinuityBridge *PackContinuityEdgeBridge
	ThemeBridge      *UnifiedThemeBridge
	WebDAV           *storage.WebDAVServer
	schedCancel      context.CancelFunc
	schedDone        <-chan struct{}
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
		{Name: "cache", ModulePath: "github.com/ericsonweah/rawgo/primitives/cache", Version: "v0.3.0"},
		{Name: "assets", ModulePath: "github.com/ericsonweah/rawgo/primitives/assets", Version: "v0.1.1"},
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

	storageBridge, err := NewPackStorageBridge(PackStorageBridgeOptions{
		Storage: mediaStorage,
		Mounts:  mediaStorage.Mounts(),
		RootDir: filepath.Join(adminDir, "storage"),
	})
	if err != nil {
		_ = sqDB.Close()
		return err
	}

	fileAudit, err := rawadmin.NewFileAuditSink(filepath.Join(adminDir, "audit.ndjson"), 4096)
	if err != nil {
		_ = sqDB.Close()
		return err
	}
	var panel *rawadmin.Panel
	bridgedAudit := &coreEventAuditSink{
		inner: fileAudit,
		app:   app,
		panelLookup: func() *rawadmin.Panel {
			return panel
		},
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

	continuityBridge, err := NewPackContinuityEdgeBridge(PackContinuityEdgeBridgeOptions{
		EdgeCacheDir:    filepath.Join(adminDir, "edge_cache"),
		SQLiteBackupDir: filepath.Join(adminDir, "sqlite_backups"),
		SQLiteDB:        sqDB,
		AppCache:        app.Cache,
		SigningSecret:   secretBytes,
		Origin:          "rawgo.mvc.packs.admin/v1",
		PanelLookup: func() *rawadmin.Panel {
			return panel
		},
	})
	if err != nil {
		_ = sqDB.Close()
		return err
	}

	previewURL := strings.TrimSpace(p.opts.CustomizerPreviewURL)
	if previewURL == "" && p.opts.MountPublicSite {
		pubPfx := strings.TrimSpace(p.opts.PublicSitePrefix)
		if pubPfx == "" {
			pubPfx = "/"
		}
		previewURL = pubPfx
	}

	panel, err = rawadmin.New(rawadmin.Config{
		BrandTitle:             brand,
		Prefix:                 prefix,
		LoginURL:               loginURL,
		DataDir:                adminDir,
		Store:                  sqlStore,
		CMSBackend:             sqlCMS,
		ClusterReplicator:      clusterRepl,
		Collab:                 crdtCollab,
		Audit:                  bridgedAudit,
		Assistant:              assistant,
		Locales:                normLocales,
		AllowUnauthenticated:   p.opts.AllowUnauthenticated,
		DisableCMS:             p.opts.DisableCMS,
		CSRFSecret:             secretBytes,
		MaxUploadBytes:         p.opts.MaxUploadBytes,
		WhiteLabel:             p.opts.WhiteLabel,
		AppThemeOverrides:      p.opts.AppThemeOverrides,
		RequireWCAGAAOnPublish: p.opts.RequireWCAGAAOnPublish,
		CustomizerPreviewURL:   previewURL,
		BaseStylesheetProvider: func() string {
			return css.DefaultBundle().CSS
		},
		StorageBridge:          storageBridge,
		ContinuityEdgeBridge:   continuityBridge,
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
		_ = continuityBridge.Close()
		_ = sqDB.Close()
		return err
	}

	for _, th := range p.opts.Themes {
		panel.RegisterTheme(th)
	}
	if len(p.opts.ThemeFS) > 0 {
		ids := make([]string, 0, len(p.opts.ThemeFS))
		for id := range p.opts.ThemeFS {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		for _, id := range ids {
			if _, mErr := panel.MountThemeFS(id, p.opts.ThemeFS[id]); mErr != nil {
				_ = continuityBridge.Close()
				_ = sqDB.Close()
				return mErr
			}
		}
	}
	if len(p.opts.ThemeDirs) > 0 {
		ids := make([]string, 0, len(p.opts.ThemeDirs))
		for id := range p.opts.ThemeDirs {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		for _, id := range ids {
			if _, mErr := panel.MountThemeFS(id, os.DirFS(p.opts.ThemeDirs[id])); mErr != nil {
				_ = continuityBridge.Close()
				_ = sqDB.Close()
				return mErr
			}
		}
	}
	if actID := rawadmin.ThemeSlugify(p.opts.ActiveThemeID); actID != "" {
		sysPr := &rawadmin.Principal{ID: "system-bootstrap", IsSuperAdmin: true}
		_, _ = panel.ActivateThemeForTenant(context.Background(), sysPr, actID)
	}
	for _, plg := range p.opts.Plugins {
		if rErr := panel.RegisterPlugin(plg); rErr != nil {
			_ = continuityBridge.Close()
			_ = sqDB.Close()
			return rErr
		}
	}

	storageBridge.SetProfileLookup(func(tenantID, profileID string) (rawadmin.StorageProfile, bool) {
		prof, gErr := panel.GetStorageProfile(tenantID, profileID)
		return prof, gErr == nil
	})

	// Wire V9 wavelet perceptual hash, multi-size responsive PNG derivatives (thumb 320px, medium 768px),
	// and BM25 document/media search indexing via primitives/image + primitives/storage + primitives/search.
	panel.AddMediaUploadHook(func(ctx context.Context, item *rawadmin.MediaItem, raw []byte) error {
		if strings.HasPrefix(item.MIMEType, "image/") && item.MIMEType != "image/webp" && item.MIMEType != "image/svg+xml" {
			if srcImg, _, decErr := imgProc.DecodeBytes(raw); decErr == nil {
				if phash, _, phErr := ComputeImageWaveletPHash(srcImg); phErr == nil {
					item.PerceptualHash = phash
				}
				if item.Variants == nil {
					item.Variants = make(map[string]string, 2)
				}
				if fittedThumb, fitErr := rawimage.Fit(srcImg, thumbDim, thumbDim, rawimage.FilterBilinear); fitErr == nil {
					if pngBytes, encErr := rawimage.EncodePNG(fittedThumb); encErr == nil {
						if meta, putErr := mediaStorage.Put(ctx, "admin", item.ID+"_thumb.png", bytes.NewReader(pngBytes), map[string]string{
							"source_media_id": item.ID,
							"variant":         "thumb",
						}); putErr == nil {
							item.ThumbURL = "/_packs/admin/thumbs/" + meta.ID
							item.Variants["thumb"] = item.ThumbURL
						}
					}
				}
				if fittedMed, fitErr := rawimage.Fit(srcImg, 768, 768, rawimage.FilterBilinear); fitErr == nil {
					if medBytes, encErr := rawimage.EncodePNG(fittedMed); encErr == nil {
						if medMeta, putErr := mediaStorage.Put(ctx, "admin", item.ID+"_medium.png", bytes.NewReader(medBytes), map[string]string{
							"source_media_id": item.ID,
							"variant":         "medium",
						}); putErr == nil {
							item.Variants["medium"] = "/_packs/admin/thumbs/" + medMeta.ID
						}
					}
				}
			}
		}
		_ = p.IndexMediaForSearch(ctx, *item)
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
	packCSRFVerifier := rawadmin.NewCSRFManager(secretBytes, 0)
	gqlBridge := NewAdminGraphQLBridge(AdminGraphQLBridgeOptions{
		Panel: panel,
		Authenticator: func(r *http.Request) (*rawadmin.Principal, error) {
			if p.opts.AllowUnauthenticated {
				if pr, _ := resolveCoreAdminPrincipal(r, app); pr != nil {
					return pr, nil
				}
				return &rawadmin.Principal{ID: "anonymous-admin", IsSuperAdmin: true}, nil
			}
			return resolveCoreAdminPrincipal(r, app)
		},
		CSRFVerifier: func(r *http.Request, pr *rawadmin.Principal) bool {
			if p.opts.AllowUnauthenticated {
				return true
			}
			authHdr := strings.ToLower(strings.TrimSpace(r.Header.Get("Authorization")))
			if strings.HasPrefix(authHdr, "bearer ") {
				return true
			}
			tok := strings.TrimSpace(r.Header.Get("X-CSRF-Token"))
			if tok == "" {
				return false
			}
			if packCSRFVerifier.Verify(pr, tok) {
				return true
			}
			expected := security.CSRFTokenFromContext(r.Context())
			return expected != "" && tok == expected
		},
	})

	maxWebDAVBytes := p.opts.MaxUploadBytes
	if maxWebDAVBytes <= 0 {
		maxWebDAVBytes = 64 << 20
	}
	webdavHandler, webdavSrv, err := NewAuthenticatedWebDAVHandler(
		storageBridge.WebDAVDisk(),
		"/_packs/admin/webdav",
		maxWebDAVBytes,
		func(r *http.Request) (*rawadmin.Principal, error) {
			if p.opts.AllowUnauthenticated {
				if pr, _ := resolveCoreAdminPrincipal(r, app); pr != nil {
					return pr, nil
				}
				return &rawadmin.Principal{ID: "anonymous-admin", IsSuperAdmin: true}, nil
			}
			return resolveCoreAdminPrincipal(r, app)
		},
		panel,
		func(r *http.Request, pr *rawadmin.Principal) bool {
			if p.opts.AllowUnauthenticated {
				return true
			}
			authHdr := strings.ToLower(strings.TrimSpace(r.Header.Get("Authorization")))
			if strings.HasPrefix(authHdr, "bearer ") {
				return true
			}
			tok := strings.TrimSpace(r.Header.Get("X-CSRF-Token"))
			if tok == "" {
				return false
			}
			if packCSRFVerifier.Verify(pr, tok) {
				return true
			}
			expected := security.CSRFTokenFromContext(r.Context())
			return expected != "" && tok == expected
		},
	)
	if err != nil {
		_ = continuityBridge.Close()
		_ = sqDB.Close()
		return err
	}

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
	p.GraphQLBridge = gqlBridge
	p.StorageBridge = storageBridge
	p.ContinuityBridge = continuityBridge
	p.WebDAV = webdavSrv
	isDevReload := app.Config == nil || !strings.EqualFold(app.Config.String("APP_ENV", ""), "production")
	p.ThemeBridge = NewUnifiedThemeBridge(UnifiedThemeBridge{
		Panel:               panel,
		Views:               app.Views,
		Coordinator:         app.Themes,
		VirtualAssets:       app.VirtualAssets,
		LegacyAssets:        app.Assets,
		AppViewsDir:         app.ViewsDir,
		DevReload:           isDevReload,
		StylesheetHref:      "/assets/theme.css",
		AdminStylesheetHref: "/assets/admin-theme.css",
		DefaultLogoutURL:    p.opts.PublicSiteLogoutURL,
		ResolvePrincipalFunc: func(r *http.Request) (*rawadmin.Principal, error) {
			return resolveCoreAdminPrincipal(r, app)
		},
		CSRFTokenFunc: func(r *http.Request) (string, string) {
			if r == nil {
				return "_csrf", ""
			}
			return "_csrf", security.MaskedCSRFTokenFromContext(r.Context())
		},
	})
	// Re-apply ActiveThemeID after SyncDiscoveredThemes so ActiveThemeID: "MyFirstTheme" activates auto-discovered Blade themes!
	if actID := rawadmin.ThemeSlugify(p.opts.ActiveThemeID); actID != "" {
		sysPr := &rawadmin.Principal{ID: "system-bootstrap", IsSuperAdmin: true}
		_, _ = panel.ActivateThemeForTenant(context.Background(), sysPr, actID)
	}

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

	// Bridge V8 Admin real-time events (OOB badges, SDSPA cache invalidations, content edit locks, epoch revocations) onto core.App.Events
	panel.OnRealtimeEvent(func(ev rawadmin.AdminRealtimeEvent) {
		if app != nil && app.Events != nil {
			_ = app.Events.Publish(context.Background(), event.Event{
				Name:   "admin.realtime." + ev.Type,
				Source: "mvc/packs/admin",
				Payload: map[string]any{
					"id":             ev.ID,
					"tenant_id":      ev.TenantID,
					"topic":          ev.Topic,
					"type":           ev.Type,
					"target":         ev.Target,
					"swap":           ev.Swap,
					"url":            ev.URL,
					"revalidate":     ev.Revalidate,
					"content_type":   ev.ContentType,
					"content_id":     ev.ContentID,
					"actor_id":       ev.ActorID,
					"target_user_id": ev.TargetUserID,
					"session_epoch":  ev.SessionEpoch,
					"message":        ev.Message,
				},
			})
		}
	})

	// Mount Admin Panel & delegate CSRF under prefix to Panel's principal-bound HMAC-SHA256 manager
	// (/assets/theme.css is served by core.App.Themes -> p.ThemeBridge.ServeStylesheetHTTP)
	app.DelegateCSRFForPrefix(prefix)
	app.Router.Mount(prefix, panel)
	if p.opts.MountPublicSite {
		p.MountPublicSite(p.opts.PublicSitePrefix)
	}
	app.DelegateCSRFForPrefix("/_packs/admin/mcp")
	app.Router.Mount("/_packs/admin/mcp", mcpHandler)
	app.DelegateCSRFForPrefix("/_packs/admin/graphql")
	app.Router.Mount("/_packs/admin/graphql", gqlBridge)
	app.DelegateCSRFForPrefix("/_packs/admin/webdav")
	app.Router.Mount("/_packs/admin/webdav", webdavHandler)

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
			"taxonomies":    len(panel.Taxonomies()),
			"field_groups":  len(panel.FieldGroups("")),
			"options_pages": len(panel.OptionsPages("")),
			"locales":       len(panel.Locales()),
			"bm25_docs":     bm25.Stats().Documents,
			"vector_docs":   assistant.Vectors.Stats().Count,
			"sdspa_stats":   panel.SDSPAStats(),
			"active_locks":  len(panel.ActiveContentLocks("", "")),
			"backups":       len(panel.ListBackupSnapshots("")),
			"staging_envs":  len(panel.ListStagingEnvironments("")),
			"edge_stats":    panel.GetEdgeCacheStats(""),
		})
	}))

	app.Health.Register("admin.sqlite", func(ctx context.Context) error {
		return sqDB.PingContext(ctx)
	})

	app.RegisterOperation("admin.acf.export_schema", func(_ context.Context, _ *core.App, input map[string]any) (any, error) {
		tenantID, _ := input["tenant_id"].(string)
		raw, sErr := panel.ExportACFSchemaBundle(tenantID)
		if sErr != nil {
			return nil, sErr
		}
		return map[string]any{"schema_json": string(raw)}, nil
	})

	app.RegisterOperation("admin.acf.generate_go_types", func(_ context.Context, _ *core.App, input map[string]any) (any, error) {
		pkgName, _ := input["package"].(string)
		tenantID, _ := input["tenant_id"].(string)
		groupSlug, _ := input["group"].(string)
		return map[string]any{"code": panel.GenerateACFGoStructs(pkgName, tenantID, groupSlug)}, nil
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

	app.RegisterOperation("admin.cms.export_theme_json", func(_ context.Context, _ *core.App, input map[string]any) (any, error) {
		themeID, _ := input["theme_id"].(string)
		tenantID, _ := input["tenant_id"].(string)
		raw, tErr := panel.ExportThemeJSON(tenantID, themeID)
		if tErr != nil {
			return nil, tErr
		}
		return map[string]any{"theme_id": themeID, "theme_json": string(raw)}, nil
	})

	app.RegisterOperation("admin.theme.export_zip", func(_ context.Context, _ *core.App, input map[string]any) (any, error) {
		themeID, _ := input["theme_id"].(string)
		tenantID, _ := input["tenant_id"].(string)
		outDir, _ := input["output_dir"].(string)
		mode, _ := input["mode"].(string)
		if strings.TrimSpace(outDir) != "" {
			if wErr := panel.ExportThemeToDirWithMode(tenantID, themeID, outDir, mode); wErr != nil {
				return nil, wErr
			}
			return map[string]any{"theme_id": themeID, "output_dir": outDir, "mode": mode, "exported": true}, nil
		}
		zipBytes, zErr := panel.ExportThemeBundleZip(tenantID, themeID)
		if zErr != nil {
			return nil, zErr
		}
		thSlug := rawadmin.ThemeSlugify(themeID)
		if thSlug == "" {
			thSlug = panel.ActiveThemeForTenant(tenantID).ID
		}
		return map[string]any{"filename": thSlug + ".zip", "size_bytes": len(zipBytes), "zip_bytes": zipBytes}, nil
	})

	app.RegisterOperation("admin.theme.rollback", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		themeID, _ := input["theme_id"].(string)
		revisionID, _ := input["revision_id"].(string)
		tenantID, _ := input["tenant_id"].(string)
		sys := &rawadmin.Principal{ID: "system-theme-rollback", TenantID: tenantID, IsSuperAdmin: true}
		return panel.RollbackThemeRevision(ctx, sys, themeID, revisionID)
	})

	app.RegisterOperation("admin.theme.reset", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		themeID, _ := input["theme_id"].(string)
		tenantID, _ := input["tenant_id"].(string)
		sys := &rawadmin.Principal{ID: "system-theme-reset", TenantID: tenantID, IsSuperAdmin: true}
		if rErr := panel.ResetThemeCustomizations(ctx, sys, themeID); rErr != nil {
			return nil, rErr
		}
		return map[string]any{"theme_id": themeID, "reset": true}, nil
	})

	app.RegisterOperation("admin.theme.contrast", func(_ context.Context, _ *core.App, input map[string]any) (any, error) {
		themeID, _ := input["theme_id"].(string)
		tenantID, _ := input["tenant_id"].(string)
		includeDraft, _ := input["include_draft"].(bool)
		checks, passes := panel.AuditTenantThemeContrast(tenantID, themeID, includeDraft)
		return map[string]any{"passes": passes, "checks": checks}, nil
	})

	app.RegisterOperation("admin.whitelabel.get", func(_ context.Context, _ *core.App, input map[string]any) (any, error) {
		tenantID, _ := input["tenant_id"].(string)
		return panel.GetWhiteLabelConfig(tenantID), nil
	})

	app.RegisterOperation("admin.storage.probe_profile", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		profileID, _ := input["profile_id"].(string)
		tenantID, _ := input["tenant_id"].(string)
		sys := &rawadmin.Principal{ID: "system-storage-probe", TenantID: tenantID, IsSuperAdmin: true}
		return panel.VerifyStorageProfile(ctx, sys, profileID)
	})

	app.RegisterOperation("admin.storage.run_maintenance", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		action, _ := input["action"].(string)
		srcID, _ := input["source_profile_id"].(string)
		dstID, _ := input["target_profile_id"].(string)
		tenantID, _ := input["tenant_id"].(string)
		var mediaIDs []string
		switch v := input["media_ids"].(type) {
		case []string:
			mediaIDs = v
		case []any:
			for _, elem := range v {
				if s, ok := elem.(string); ok && strings.TrimSpace(s) != "" {
					mediaIDs = append(mediaIDs, s)
				}
			}
		}
		concurrency, _ := input["concurrency"].(int)
		sys := &rawadmin.Principal{ID: "system-storage-maint", TenantID: tenantID, IsSuperAdmin: true}
		return panel.RunStorageMaintenance(ctx, sys, rawadmin.StorageMaintenanceRequest{
			Action:          action,
			SourceProfileID: srcID,
			TargetProfileID: dstID,
			MediaIDs:        mediaIDs,
			Concurrency:     concurrency,
		})
	})

	app.RegisterOperation("admin.storage.create_signed_link", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		mediaID, _ := input["media_id"].(string)
		libraryID, _ := input["library_id"].(string)
		tenantID, _ := input["tenant_id"].(string)
		maxDownloads, _ := input["max_downloads"].(int)
		ttl := 15 * time.Minute
		if d, ok := input["ttl"].(time.Duration); ok && d > 0 {
			ttl = d
		} else if mins, ok := input["ttl_minutes"].(int); ok && mins > 0 {
			ttl = time.Duration(mins) * time.Minute
		} else if secs, ok := input["ttl_seconds"].(int); ok && secs > 0 {
			ttl = time.Duration(secs) * time.Second
		}
		sys := &rawadmin.Principal{ID: "system-signed-link", TenantID: tenantID, IsSuperAdmin: true}
		return panel.CreateSignedDownloadLink(ctx, sys, mediaID, libraryID, ttl, maxDownloads)
	})

	// V10 Continuity, CoW Staging & Surrogate-Key Edge Performance reusable domain operations
	app.RegisterOperation("admin.continuity.create_snapshot", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		tenantID, _ := input["tenant_id"].(string)
		label, _ := input["label"].(string)
		note, _ := input["note"].(string)
		kindStr, _ := input["kind"].(string)
		profileID, _ := input["storage_profile_id"].(string)
		parentID, _ := input["parent_snapshot_id"].(string)
		includeMedia, _ := input["include_media_blobs"].(bool)
		includeResources, _ := input["include_resources"].(bool)
		sys := &rawadmin.Principal{ID: "system-continuity", TenantID: tenantID, IsSuperAdmin: true}
		return panel.CreateBackupSnapshot(ctx, sys, rawadmin.BackupCreateRequest{
			Label:             label,
			Note:              note,
			Kind:              rawadmin.BackupSnapshotKind(kindStr),
			StorageProfileID:  profileID,
			ParentSnapshotID:  parentID,
			IncludeMediaBlobs: includeMedia,
			IncludeResources:  includeResources,
		})
	})

	app.RegisterOperation("admin.continuity.verify_snapshot", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		tenantID, _ := input["tenant_id"].(string)
		snapshotID, _ := input["snapshot_id"].(string)
		sys := &rawadmin.Principal{ID: "system-continuity", TenantID: tenantID, IsSuperAdmin: true}
		return panel.VerifyBackupSnapshot(ctx, sys, snapshotID)
	})

	app.RegisterOperation("admin.continuity.restore_snapshot", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		tenantID, _ := input["tenant_id"].(string)
		snapshotID, _ := input["snapshot_id"].(string)
		dryRun, _ := input["dry_run"].(bool)
		skipSafety, _ := input["skip_safety_checkpoint"].(bool)
		restoreContent, _ := input["restore_content"].(bool)
		restoreSchemas, _ := input["restore_schemas_and_themes"].(bool)
		restoreSettings, _ := input["restore_settings_and_menus"].(bool)
		restoreMedia, _ := input["restore_media"].(bool)
		restoreResources, _ := input["restore_resources"].(bool)
		sys := &rawadmin.Principal{ID: "system-continuity", TenantID: tenantID, IsSuperAdmin: true}
		return panel.RestoreBackupSnapshot(ctx, sys, rawadmin.BackupRestoreOptions{
			SnapshotID:              snapshotID,
			DryRun:                  dryRun,
			SkipSafetyCheckpoint:    skipSafety,
			RestoreContent:          restoreContent,
			RestoreSchemasAndThemes: restoreSchemas,
			RestoreSettingsAndMenus: restoreSettings,
			RestoreMedia:            restoreMedia,
			RestoreResources:        restoreResources,
		})
	})

	app.RegisterOperation("admin.staging.promote", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		tenantID, _ := input["tenant_id"].(string)
		envID, _ := input["env_id"].(string)
		allowConflicts, _ := input["allow_overwrite_conflicts"].(bool)
		preserveLive := true
		if explicit, ok := input["preserve_live_operational_data"].(bool); ok {
			preserveLive = explicit
		}
		sys := &rawadmin.Principal{ID: "system-staging", TenantID: tenantID, IsSuperAdmin: true}
		return panel.PromoteStagingEnvironment(ctx, sys, rawadmin.StagingPromoteRequest{
			EnvID:                       envID,
			EntityKeys:                  ParseStringSliceArg(input["entity_keys"]),
			AllowOverwriteConflicts:     allowConflicts,
			PreserveLiveOperationalData: preserveLive,
		})
	})

	app.RegisterOperation("admin.edge.purge_tags", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		tenantID, _ := input["tenant_id"].(string)
		tags := ParseStringSliceArg(input["tags"])
		sys := &rawadmin.Principal{ID: "system-edge", TenantID: tenantID, IsSuperAdmin: true}
		purged, pErr := panel.InvalidateEdgeCacheByTags(ctx, sys, tags...)
		if pErr != nil {
			return nil, pErr
		}
		return map[string]any{"purged": purged, "tags": tags}, nil
	})

	app.RegisterOperation("admin.edge.warm", func(ctx context.Context, _ *core.App, input map[string]any) (any, error) {
		tenantID, _ := input["tenant_id"].(string)
		extraPaths := ParseStringSliceArg(input["paths"])
		var h http.Handler
		if customH, ok := input["handler"].(http.Handler); ok {
			h = customH
		}
		sys := &rawadmin.Principal{ID: "system-edge", TenantID: tenantID, IsSuperAdmin: true}
		return panel.WarmEdgeCache(ctx, sys, h, extraPaths...)
	})

	return nil
}

// IndexMediaForSearch indexes an uploaded MediaItem (filename, title, description, caption, alt text, MIME, tags)
// into the pack's BM25F search.Engine so global Command Palette search finds media and documents immediately.
func (p *Pack) IndexMediaForSearch(ctx context.Context, item rawadmin.MediaItem) error {
	if p == nil || p.Search == nil || strings.TrimSpace(item.ID) == "" {
		return nil
	}
	title := strings.TrimSpace(item.Title)
	if title == "" {
		title = item.Filename
	} else if item.Filename != "" && !strings.Contains(strings.ToLower(title), strings.ToLower(item.Filename)) {
		title = title + " (" + item.Filename + ")"
	}
	facets := map[string][]string{
		"kind":      {"media"},
		"mime_type": {item.MIMEType},
	}
	if item.TenantID != "" {
		facets["tenant_id"] = []string{item.TenantID}
	}
	urlPath := "/admin/media"
	if p.Panel != nil {
		urlPath = p.Panel.Prefix() + "/media-folders?item=" + item.ID
	}
	return p.Search.Index(ctx, search.Document{
		ID: "media:" + item.ID,
		Fields: map[string]string{
			"title":   title,
			"summary": strings.TrimSpace(item.MIMEType + " " + strings.Join(item.Tags, " ")),
			"body":    strings.Join([]string{item.Filename, item.Title, item.Description, item.Caption, item.AltText, strings.Join(item.Tags, " ")}, "\n"),
		},
		Facets: facets,
		Stored: map[string]any{
			"kind": "media",
			"url":  urlPath,
		},
	})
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

// IndexContentForSearch indexes a CMS ContentItem (including weighted Searchable custom fields)
// into both the pack's BM25F search.Engine and HNSW vector.Index.
func (p *Pack) IndexContentForSearch(ctx context.Context, item rawadmin.ContentItem) error {
	doc, corpus := BuildWeightedContentSearchDocument(p.Panel, item)
	if p.Vectors != nil && strings.TrimSpace(item.ID) != "" {
		_ = p.Vectors.Upsert(vector.Record{
			ID:     item.Type + ":" + item.ID,
			Vector: DeterministicTextEmbed32(corpus),
			Metadata: map[string]string{
				"id":        item.ID,
				"type":      item.Type,
				"slug":      item.Slug,
				"title":     item.Title,
				"tenant_id": item.TenantID,
			},
		})
	} else if p.Assistant != nil {
		_ = p.Assistant.IndexContentItem(item)
	}
	if p.Search == nil {
		return nil
	}
	return p.Search.Index(ctx, doc)
}

// GraphQLHandler returns the dynamic schema-driven GraphQL http.Handler backed by p.GraphQLBridge.
func (p *Pack) GraphQLHandler() http.Handler {
	if p == nil || p.GraphQLBridge == nil {
		return http.NotFoundHandler()
	}
	return p.GraphQLBridge
}

func (p *Pack) Start(_ context.Context) error {
	if p.Panel != nil && !p.opts.DisableCMS && p.opts.SchedulerInterval > 0 {
		schedCtx, cancel := context.WithCancel(context.Background())
		p.schedCancel = cancel
		p.schedDone = p.Panel.StartScheduler(schedCtx, p.opts.SchedulerInterval)
	}
	return nil
}

func (p *Pack) Shutdown(ctx context.Context) error {
	if p.schedCancel != nil {
		p.schedCancel()
		p.schedCancel = nil
		if p.schedDone != nil {
			<-p.schedDone
			p.schedDone = nil
		}
	}
	var errs []error
	if p.Panel != nil {
		if err := p.Panel.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if p.Search != nil {
		if err := p.Search.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if p.ContinuityBridge != nil {
		if err := p.ContinuityBridge.Close(); err != nil {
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
	inner       rawadmin.AuditSink
	app         *core.App
	panelLookup func() *rawadmin.Panel
}

func (s *coreEventAuditSink) Record(ctx context.Context, entry rawadmin.AuditEntry) error {
	if err := s.inner.Record(ctx, entry); err != nil {
		return err
	}
	if s.panelLookup != nil && strings.HasPrefix(entry.Event, "resource.") && strings.TrimSpace(entry.Resource) != "" {
		if pnl := s.panelLookup(); pnl != nil && pnl.GetEdgeCacheStats("").Entries > 0 {
			sys := &rawadmin.Principal{ID: "pack-resource-purge", TenantID: entry.TenantID, IsSuperAdmin: true}
			_, _ = pnl.InvalidateEdgeCacheByTags(ctx, sys, "resource:"+strings.TrimSpace(entry.Resource))
		}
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

// PublicSiteHandler returns the turnkey Block-Theme public site handler backed by p.Panel,
// pre-configured with unified /assets/theme.css and MVC's CSRF token provider.
func (p *Pack) PublicSiteHandler(opts rawadmin.PublicSiteOptions) http.Handler {
	if p == nil || p.Panel == nil {
		return http.NotFoundHandler()
	}
	if p.ThemeBridge != nil {
		return p.ThemeBridge.PublicSiteHandler(opts)
	}
	return p.Panel.PublicSiteHandler(opts)
}

// RenderFrontendAdminBarHTML renders the 32px/46px WordPress Front-End Admin Bar for an authenticated Principal.
func (p *Pack) RenderFrontendAdminBarHTML(opts rawadmin.FrontendAdminBarOptions) string {
	var panel *rawadmin.Panel
	if p != nil {
		panel = p.Panel
	}
	return rawadmin.RenderFrontendAdminBarHTML(panel, opts)
}

// RegisterCPT registers a declarative or dynamic Custom Post Type on Pack.Panel.
func (p *Pack) RegisterCPT(spec rawadmin.ContentTypeSpec) error {
	if p == nil || p.Panel == nil {
		return errors.New("admin: Panel is not attached")
	}
	return p.Panel.RegisterContentType(spec)
}

// RegisterTaxonomy registers a hierarchical or flat Custom Taxonomy on Pack.Panel.
func (p *Pack) RegisterTaxonomy(spec rawadmin.TaxonomySpec) error {
	if p == nil || p.Panel == nil {
		return errors.New("admin: Panel is not attached")
	}
	return p.Panel.RegisterTaxonomy(spec)
}

// RegisterFieldGroup registers a structured ACF-class FieldGroupSpec on Pack.Panel.
func (p *Pack) RegisterFieldGroup(spec rawadmin.FieldGroupSpec) error {
	if p == nil || p.Panel == nil {
		return errors.New("admin: Panel is not attached")
	}
	return p.Panel.RegisterFieldGroup(spec)
}

// RegisterMetaBox registers a custom or declarative MetaBoxSpec on Pack.Panel.
func (p *Pack) RegisterMetaBox(spec rawadmin.MetaBoxSpec) error {
	if p == nil || p.Panel == nil {
		return errors.New("admin: Panel is not attached")
	}
	return p.Panel.RegisterMetaBox(spec)
}

// QueryContent executes an indexed ContentQuery (MetaQuery, TaxQuery, RelQuery, Facets, Preload) on Pack.Panel.
func (p *Pack) QueryContent(ctx context.Context, pr *rawadmin.Principal, q rawadmin.ContentQuery) (rawadmin.ContentQueryResult, error) {
	if p == nil || p.Panel == nil {
		return rawadmin.ContentQueryResult{}, errors.New("admin: Panel is not attached")
	}
	return p.Panel.ExecuteContentQuery(ctx, pr, q)
}

// GetOptions retrieves typed Options Page values from Pack.Panel.
func (p *Pack) GetOptions(tenantID, pageSlug string) rawadmin.Record {
	if p == nil || p.Panel == nil {
		return rawadmin.Record{}
	}
	return p.Panel.GetOptionsValues(tenantID, pageSlug)
}

// TemplateFuncs returns safe primitives/view / html/template dynamic binding helpers uniting
// MVC templates with the active Admin theme, tokens, menus, widgets, #wpadminbar, custom fields, and options.
func (p *Pack) TemplateFuncs() template.FuncMap {
	if p != nil && p.ThemeBridge != nil {
		return p.ThemeBridge.TemplateFuncs()
	}
	return (&UnifiedThemeBridge{}).TemplateFuncs()
}
