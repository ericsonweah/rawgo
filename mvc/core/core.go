// Package core provides RawGo's lean, fast-compiling Core Web & Application MVC Kernel.
//
// Unlike root package mvc (which pre-wires all 292 RawGo standalone primitives into a
// kitchen-sink full-stack runtime), core composes only the 20 essential web/application
// primitives directly via their supported public APIs and provides an explicit Extension
// contract so domain packs (such as mvc/packs/ai, mvc/packs/data, and mvc/packs/protocol)
// attach strictly on demand.
package core

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing/fstest"
	"time"

	"github.com/ericsonweah/rawgo/primitives/access"
	rawassets "github.com/ericsonweah/rawgo/primitives/assets"
	"github.com/ericsonweah/rawgo/primitives/auth"
	"github.com/ericsonweah/rawgo/primitives/cache"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/console"
	"github.com/ericsonweah/rawgo/primitives/css"
	"github.com/ericsonweah/rawgo/primitives/dotenv"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/hash"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/jwt"
	"github.com/ericsonweah/rawgo/primitives/observe"
	"github.com/ericsonweah/rawgo/primitives/queue"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/scheduler"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/session"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/validation"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// PrimitiveRef describes a standalone primitive composed by core or an Extension pack.
type PrimitiveRef struct {
	Name       string `json:"name"`
	ModulePath string `json:"module_path"`
	Version    string `json:"version"`
}

// CorePrimitives returns the 21 foundational standalone primitives composed by core.App.
func CorePrimitives() []PrimitiveRef {
	specs := []struct {
		name string
		ver  string
	}{
		{"dotenv", "v0.1.0"},
		{"config", "v0.2.0"},
		{"observe", "v0.2.1"},
		{"hash", "v0.1.0"},
		{"jwt", "v0.3.1"},
		{"security", "v0.2.1"},
		{"auth", "v0.16.1"},
		{"access", "v0.3.0"},
		{"session", "v0.2.0"},
		{"validation", "v0.2.1"},
		{"router", "v0.3.0"},
		{"http", "v0.2.1"},
		{"store", "v0.2.0"},
		{"cache", "v0.3.0"},
		{"css", "v0.1.1"},
		{"view", "v0.2.0"},
		{"assets", "v0.1.1"},
		{"event", "v0.2.1"},
		{"queue", "v0.3.0"},
		{"scheduler", "v0.2.1"},
		{"console", "v0.1.1"},
	}
	out := make([]PrimitiveRef, len(specs))
	for i, s := range specs {
		out[i] = PrimitiveRef{
			Name:       s.name,
			ModulePath: "github.com/ericsonweah/rawgo/primitives/" + s.name,
			Version:    s.ver,
		}
	}
	return out
}

// Extension is an opt-in domain capability pack with explicit lifecycle ownership.
// Lifecycle callbacks are serialized and must not call App.Use, Start or Shutdown.
// Shutdown must also release resources from Attach or a partially failed Start.
type Extension interface {
	Name() string
	Primitives() []PrimitiveRef
	Attach(app *App) error
	Start(ctx context.Context) error
	Shutdown(ctx context.Context) error
}

// PrincipalResolver resolves a security.Principal for a verified userID.
type PrincipalResolver func(ctx context.Context, userID string) (*security.Principal, error)

// OperationFunc is a reusable domain operation callable from HTTP handlers, CLI commands, and queue jobs.
type OperationFunc func(ctx context.Context, app *App, input map[string]any) (any, error)

// Options configures a lean core.App instance.
type Options struct {
	Config                    *config.Config
	DotEnvDir                 string
	DotEnvOverrideProcess     bool
	DataDir                   string
	ViewsDir                  string
	ViewsFS                   fs.FS
	ThemesDir                 string
	ThemesFS                  fs.FS
	ActiveThemeID             string
	FrontendDir               string
	LogWriter                 io.Writer
	PrincipalResolver         PrincipalResolver
	TemplateFuncs             template.FuncMap
	SessionStore              session.Store
	QueueBroker               queue.DistributedBroker
	SchedulerLeaseCoordinator scheduler.LeaseCoordinator
	EnableRateLimit           bool
	RateLimitPerMin           int
	Extensions                []Extension
}

// DefaultSchema returns the lean core configuration schema.
func DefaultSchema() []config.Rule {
	return []config.Rule{
		{Key: "APP_NAME", Default: "RawGo Core Application", Type: config.TypeString},
		{Key: "APP_ENV", Default: "development", AllowedValues: []string{"development", "test", "testing", "production"}},
		{Key: "HTTP_ADDR", Default: "127.0.0.1:8080", Type: config.TypeString},
		{Key: "APP_SECRET", Required: true, Sensitive: true, Validator: func(val string) error {
			if len(strings.TrimSpace(val)) < 16 {
				return errors.New("must be at least 16 characters")
			}
			return nil
		}},
		{Key: "APP_PREVIOUS_SECRET", Default: "", Sensitive: true, Type: config.TypeString},
		{Key: "DATA_DIR", Required: true, Type: config.TypeString},
		{Key: "QUEUE_WORKERS", Default: "2", Type: config.TypeInt},
		{Key: "MAX_UPLOAD_BYTES", Default: "5242880", Type: config.TypeInt},
	}
}

// App is RawGo's lean Core MVC application kernel with zero global state and explicit lifecycle ownership.
type App struct {
	DotEnv        *dotenv.Environment
	Config        *config.Config
	DataDir       string
	ViewsDir      string
	Logger        *observe.Logger
	Metrics       *observe.MetricsRegistry
	Health        *observe.HealthChecker
	Hasher        *security.PasswordHasher
	Passwords     *hash.PasswordManager
	TokenSigner   *security.TokenSigner
	JWT           *security.JWTManager
	JWTService    *jwt.Manager
	CSRF          *security.CSRFProtector
	RateLimiter   *security.RateLimiter
	Gate          *security.Gate
	Auth          *auth.Authenticator
	AuthGate      *auth.Gate
	Access        *access.Engine
	AccessGuard   *access.OperationGuard
	Sessions      *session.Manager
	Validator     *validation.Engine
	Router        *router.Router
	HTTPServer    *rawhttp.Server
	DB            *store.DB
	Migrator      *store.Migrator
	Cache         *cache.Cache
	Views         *view.Engine
	Assets        *view.AssetManager
	AssetServer   *rawassets.Server
	VirtualAssets *rawassets.DynamicSource
	Themes        *ThemeCoordinator
	Events        *event.Bus
	Queue         *queue.Queue
	Scheduler     *scheduler.Scheduler
	Console       *console.App
	enableLimiter bool

	principalResolver PrincipalResolver

	operationsMu    sync.RWMutex
	operations      map[string]OperationFunc
	typedOperations map[string]any
	operationsSnap  atomic.Pointer[map[string]OperationFunc]
	typedOpsSnap    atomic.Pointer[map[string]any]

	extMu                 sync.RWMutex
	extensions            []Extension
	extByName             map[string]Extension
	csrfDelegatedPrefixes []string
	csrfDelegatedSnap     atomic.Pointer[[]string]

	lifecycleGate chan struct{}
	started       bool
	stopped       bool
	bgCancel      context.CancelFunc
	shutdownErr   error
}

// New constructs a lean core.App without opening network sockets or starting background workers.
func New(opts Options) (*App, error) {
	cfg := opts.Config
	if cfg == nil {
		cfg = config.New()
	}

	var loadedEnv *dotenv.Environment
	if opts.DotEnvDir != "" {
		explicitEnv, _ := cfg.Get("APP_ENV")
		var err error
		loadedEnv, err = dotenv.LoadLayered(dotenv.LayerOptions{
			Dir:                  opts.DotEnvDir,
			Environment:          explicitEnv,
			DetectEnvironmentKey: "APP_ENV",
			EnableLocalOverrides: true,
			OverrideProcessEnv:   opts.DotEnvOverrideProcess,
		})
		if err != nil {
			return nil, err
		}
		for _, entry := range loadedEnv.Entries() {
			if _, exists := cfg.Get(entry.Key); !exists {
				cfg.Set(entry.Key, entry.Value)
			}
			if entry.Sensitive {
				cfg.MarkSensitive(entry.Key)
			}
		}
	}

	if opts.DataDir != "" {
		cfg.Set("DATA_DIR", opts.DataDir)
	}
	if err := cfg.Validate(DefaultSchema()...); err != nil {
		return nil, err
	}

	dataDir := cfg.String("DATA_DIR", "")
	secretBytes := []byte(cfg.Secret("APP_SECRET").Expose())
	var prevSecrets [][]byte
	if prev := strings.TrimSpace(cfg.Secret("APP_PREVIOUS_SECRET").Expose()); len(prev) >= 16 {
		prevSecrets = append(prevSecrets, []byte(prev))
	}

	logger := observe.NewLogger(observe.LoggerOptions{
		Writer:       opts.LogWriter,
		Level:        slog.LevelInfo,
		JSONFormat:   true,
		RingCapacity: 256,
	})
	metrics := observe.NewBoundedMetricsRegistry(observe.MetricsOptions{MaxSeries: 4096})
	health := observe.NewHealthChecker(2 * time.Second)
	health.RegisterLiveness("core.runtime", func(_ context.Context) error { return nil })

	isProd := strings.EqualFold(cfg.String("APP_ENV", ""), "production")
	iters := 15000
	if isProd {
		iters = security.DefaultPBKDF2Iterations
	}
	hasher := security.NewPasswordHasher(iters)

	pwCfg := hash.PasswordConfig{
		Algorithm: hash.PasswordArgon2id,
		Argon2: hash.Argon2Params{
			MemoryKiB: 1024,
			TimeCost:  2,
			Threads:   2,
			KeyLength: 32,
		},
		PBKDF2Iterations: iters,
		SaltLength:       16,
		KeyLength:        32,
	}
	if isProd {
		pwCfg = hash.DefaultPasswordConfig()
	}
	passwords, err := hash.NewPasswordManager(pwCfg)
	if err != nil {
		return nil, err
	}

	signer, err := security.NewTokenSignerRing(secretBytes, prevSecrets...)
	if err != nil {
		return nil, err
	}

	jwtSecret, err := security.DeriveKey(secretBytes, "rawgo-core-jwt-hs256", 32)
	if err != nil {
		return nil, err
	}
	secJWTKey, err := security.NewHMACKey("core-primary", security.AlgHS256, jwtSecret)
	if err != nil {
		return nil, err
	}
	jwtMgr, err := security.NewJWTManager(security.JWTManagerOptions{
		KeyRing:    security.NewKeyRing(secJWTKey),
		Issuer:     cfg.String("APP_NAME", "rawgo.local"),
		AccessTTL:  15 * time.Minute,
		RefreshTTL: 7 * 24 * time.Hour,
	})
	if err != nil {
		return nil, err
	}

	rawJWTKey, err := jwt.NewHMACKey("core-primary", jwt.HS256, jwtSecret)
	if err != nil {
		return nil, err
	}
	rawJWTRing, err := jwt.NewKeyRing(rawJWTKey)
	if err != nil {
		return nil, err
	}
	rawJWTSvc, err := jwt.NewManager(jwt.ManagerConfig{
		KeyRing:           rawJWTRing,
		Issuer:            cfg.String("APP_NAME", "rawgo.local"),
		AccessTTL:         15 * time.Minute,
		RefreshTTL:        7 * 24 * time.Hour,
		ClockSkew:         30 * time.Second,
		AllowedAlgorithms: []jwt.Algorithm{jwt.HS256, jwt.EdDSA, jwt.ES256, jwt.RS256},
	})
	if err != nil {
		return nil, err
	}

	csrf, err := security.NewCSRFProtector(security.CSRFOptions{
		Secret:       secretBytes,
		SecureCookie: isProd,
	})
	if err != nil {
		return nil, err
	}
	ratePerMin := opts.RateLimitPerMin
	if ratePerMin <= 0 {
		ratePerMin = 300
	}
	limiter := security.NewRateLimiter(ratePerMin, time.Minute, 2048)
	gate := security.NewGate("admin")

	events := event.NewBus(false)

	var sessStore session.Store
	if opts.SessionStore != nil {
		sessStore = opts.SessionStore
	} else {
		fsStore, err := session.NewFileStore(filepath.Join(dataDir, "sessions"))
		if err != nil {
			return nil, err
		}
		sessStore = fsStore
	}
	sessKey, err := security.DeriveKey(secretBytes, "rawgo-core-session-cookie", 32)
	if err != nil {
		return nil, err
	}
	sessMgr, err := session.NewManager(session.Options{
		Store:            sessStore,
		Secret:           sessKey,
		IdleTimeout:      2 * time.Hour,
		AbsoluteLifetime: 24 * time.Hour,
		SecureCookie:     isProd,
	})
	if err != nil {
		return nil, err
	}

	db, err := store.Open(filepath.Join(dataDir, "db"))
	if err != nil {
		return nil, err
	}
	constructed := false
	cleanup := []func(){func() { _ = db.Close() }}
	defer func() {
		if !constructed {
			for i := len(cleanup) - 1; i >= 0; i-- {
				cleanup[i]()
			}
		}
	}()
	if storeAES, derr := security.DeriveKey(secretBytes, "rawgo-core-store-aes256", 32); derr == nil {
		db.SetEncryptionKey(storeAES)
	}
	health.Register("store", db.Ping)

	appCache, err := cache.NewChecked(cache.Options{MaxCapacity: 2048})
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	cleanup = append(cleanup, func() { _ = appCache.Close() })
	health.Register("cache", appCache.HealthCheck)

	var authHasher *auth.PasswordHasher
	if isProd {
		authHasher = auth.DefaultPasswordHasher()
	} else {
		authHasher = auth.TestPasswordHasher()
	}
	authKey, err := security.DeriveKey(secretBytes, "rawgo-core-auth-mfa", 32)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	authSvc, err := auth.NewAuthenticator(auth.Config{
		Store:         auth.NewMemoryStore(),
		Hasher:        authHasher,
		EncryptionKey: authKey,
	})
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	authGate := auth.NewGate()
	authGate.GrantRolePermissions("admin", "*")

	accessStore, err := access.OpenFileStore(filepath.Join(dataDir, "access", "policies.json"))
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	accessEngine := access.NewEngine(access.Config{
		Store:          accessStore,
		SuperAdminRole: "admin",
		EnableCache:    true,
		CacheTTL:       5 * time.Minute,
	})
	accessGuard := access.NewOperationGuard(accessEngine)

	valEngine := validation.NewEngine(validation.EngineOptions{
		TagName:          "validate",
		LabelTag:         "label",
		UseJSONFieldPath: true,
		MaxDepth:         32,
		Locale:           "en",
	})

	maxUpload, _ := cfg.Int("MAX_UPLOAD_BYTES", 5<<20)
	coreReqsCounter := metrics.Counter("rawgo_core_requests_total")
	coreErrsCounter := metrics.Counter("rawgo_core_errors_total")
	rt := router.New(router.Options{
		MaxBodyBytes:           int64(maxUpload) + (1 << 20),
		EnableMethodSpoofing:   true,
		RecordMatchedRouteInfo: true,
		Observer: func(ev router.RouteEvent) {
			coreReqsCounter.Inc()
			if ev.Status >= 500 || ev.Outcome == router.OutcomePanicked {
				coreErrsCounter.Inc()
			}
		},
	})

	assetsMgr := view.NewAssetManager("/assets")
	extraFuncs := make(template.FuncMap)
	extraFuncs["route"] = func(name string, kv ...string) string {
		u, uerr := rt.URL(name, kv...)
		if uerr != nil {
			return "#"
		}
		return u
	}
	extraFuncs["rawgoFrontendImportMap"] = func(prefix ...string) template.HTML {
		p := "/_frontend"
		if len(prefix) > 0 && strings.TrimSpace(prefix[0]) != "" {
			p = prefix[0]
		}
		return view.FrontendImportMap(p)
	}
	for k, v := range opts.TemplateFuncs {
		extraFuncs[k] = v
	}
	views := view.NewEngine(assetsMgr, extraFuncs)
	viewsDir := strings.TrimSpace(opts.ViewsDir)
	if viewsDir == "" {
		viewsDir = strings.TrimSpace(cfg.String("VIEWS_DIR", "resources/views"))
	}
	views.SetRoot(viewsDir)
	views.SetDevReload(!isProd)

	cssBundle := css.DefaultBundle()
	scopedCSSBytes := css.ScopedStylesheetBytes()
	assetsMgr.Register("rawgo.css", "text/css; charset=utf-8", cssBundle.Bytes)
	assetsMgr.Register("rawgo-scoped.css", "text/css; charset=utf-8", scopedCSSBytes)

	builtinFS := fstest.MapFS{
		"rawgo.css":        &fstest.MapFile{Data: cssBundle.Bytes},
		"rawgo-scoped.css": &fstest.MapFile{Data: scopedCSSBytes},
		"rawgo.js":         &fstest.MapFile{Data: []byte(view.BuiltinJS)},
	}
	builtinSrc, err := rawassets.NewFSSource(builtinFS, rawassets.FSSourceOptions{Name: "core-builtin"})
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	virtualAssets, err := rawassets.NewMemorySource("core-virtual", nil)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	assetMode := rawassets.ModeProduction
	if !isProd {
		assetMode = rawassets.ModeDevelopment
	}
	assetSrv, err := rawassets.NewServer(rawassets.ServerConfig{
		Sources:                 []*rawassets.Source{virtualAssets.Source(), builtinSrc},
		PinnedSources:           []*rawassets.Source{virtualAssets.Source()},
		AllowedUnlistedPrefixes: []string{"theme.css", "admin-theme.css", "_themes/", "themes/"},
		URLPrefix:               "/assets",
		Mode:                    assetMode,
		AllowLogicalURLs:        true,
		AllowUnlistedAssets:     true,
	})
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	cleanup = append(cleanup, func() { _ = assetSrv.Close() })

	activeThemeID := strings.TrimSpace(opts.ActiveThemeID)
	if activeThemeID == "" {
		activeThemeID = strings.TrimSpace(cfg.String("APP_THEME", ""))
	}
	themeCoord, err := NewThemeCoordinator(ThemeCoordinatorConfig{
		AppName:       cfg.String("APP_NAME", "RawGo Core Application"),
		ViewsDir:      viewsDir,
		ViewsFS:       opts.ViewsFS,
		ThemesDir:     opts.ThemesDir,
		ThemesFS:      opts.ThemesFS,
		ActiveThemeID: activeThemeID,
		DevReload:     !isProd,
		Views:         views,
		VirtualAssets: virtualAssets,
		LegacyAssets:  assetsMgr,
	})
	if err != nil {
		_ = db.Close()
		return nil, err
	}

	qOpts := queue.Options{
		StoragePath:       filepath.Join(dataDir, "queue", "jobs.json"),
		MaxPending:        500,
		DefaultMaxRetries: 3,
		RetryBackoff:      25 * time.Millisecond,
		PollInterval:      20 * time.Millisecond,
	}
	if opts.QueueBroker != nil {
		qOpts.Broker = opts.QueueBroker
		qOpts.StoragePath = ""
	}
	jobQueue, err := queue.New(qOpts)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	cleanup = append(cleanup, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = jobQueue.Shutdown(ctx)
	})

	qDispatcher := scheduler.DispatcherFunc(func(ctx context.Context, env scheduler.DispatchEnvelope) error {
		payload := make(map[string]string, len(env.Args)+3)
		for k, v := range env.Args {
			payload[k] = v
		}
		payload["_schedule_id"] = env.ScheduleID
		payload["_occurrence_id"] = env.OccurrenceID
		payload["_sequence"] = strconv.FormatUint(env.Sequence, 10)
		_, qerr := jobQueue.Enqueue(ctx, queue.Job{
			Type:           env.TaskName,
			Queue:          "default",
			DedupKey:       env.IdempotencyKey,
			IdempotencyKey: env.IdempotencyKey,
			Timeout:        env.Timeout,
			Payload:        payload,
		})
		if errors.Is(qerr, queue.ErrDuplicateJob) {
			return nil
		}
		return qerr
	})
	appSched, err := scheduler.New(scheduler.Options{
		DefaultTimeZone:  "UTC",
		Dispatcher:       qDispatcher,
		LeaseCoordinator: opts.SchedulerLeaseCoordinator,
	})
	if err != nil {
		_ = db.Close()
		return nil, err
	}

	rootCmd := console.NewCommand("app", cfg.String("APP_NAME", "RawGo Core Application"))
	consoleApp := console.NewApp(rootCmd)

	app := &App{
		DotEnv:            loadedEnv,
		Config:            cfg,
		DataDir:           dataDir,
		ViewsDir:          viewsDir,
		Logger:            logger,
		Metrics:           metrics,
		Health:            health,
		Hasher:            hasher,
		Passwords:         passwords,
		TokenSigner:       signer,
		JWT:               jwtMgr,
		JWTService:        rawJWTSvc,
		CSRF:              csrf,
		RateLimiter:       limiter,
		Gate:              gate,
		Auth:              authSvc,
		AuthGate:          authGate,
		Access:            accessEngine,
		AccessGuard:       accessGuard,
		Sessions:          sessMgr,
		Validator:         valEngine,
		Router:            rt,
		DB:                db,
		Cache:             appCache,
		Views:             views,
		Assets:            assetsMgr,
		AssetServer:       assetSrv,
		VirtualAssets:     virtualAssets,
		Themes:            themeCoord,
		Events:            events,
		Queue:             jobQueue,
		Scheduler:         appSched,
		Console:           consoleApp,
		enableLimiter:     opts.EnableRateLimit,
		principalResolver: opts.PrincipalResolver,
		operations:        make(map[string]OperationFunc),
		extByName:         make(map[string]Extension),
		lifecycleGate:     make(chan struct{}, 1),
	}

	// Standard middleware assembly on core.Router
	rt.Use(
		observe.HTTPMiddleware(logger, metrics),
		security.SecurityHeadersMiddleware(security.SecurityHeadersOptions{}),
	)
	if opts.EnableRateLimit {
		rt.Use(limiter.Middleware)
	}
	rt.Use(
		sessMgr.Middleware,
		app.authAndTenantMiddleware,
		func(next http.Handler) http.Handler {
			csrfHandler := csrf.Middleware(next)
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/_mcp" || strings.HasPrefix(r.URL.Path, "/_mcp/") || r.URL.Path == "/_rpc" || strings.HasPrefix(r.URL.Path, "/_rpc/") || app.isCSRFDelegatedPath(r.URL.Path) || (r.Method == http.MethodConnect && r.ProtoMajor == 3) {
					next.ServeHTTP(w, r)
					return
				}
				if strings.HasPrefix(r.URL.Path, "/api/") && r.Context().Value(verifiedBearerKey{}) == true {
					next.ServeHTTP(w, r)
					return
				}
				csrfHandler.ServeHTTP(w, r)
			})
		},
		themeCoord.Middleware,
	)

	// Wire primitive operational observers onto core.Events via supported public APIs
	publishCoreTelemetry := func(source, counterName string) func(ctx context.Context, name string, meta map[string]any) {
		counter := metrics.Counter(counterName)
		return func(ctx context.Context, name string, meta map[string]any) {
			if ctx == nil {
				ctx = context.Background()
			}
			counter.Inc()
			if !events.HasPublishObserver(name, 0) {
				_ = events.RecordUnmatchedFast(ctx)
				return
			}
			var traceID, spanID string
			if tc, ok := observe.TraceContextFromContext(ctx); ok {
				traceID = tc.TraceID
				spanID = tc.SpanID
			}
			ev := event.ApplyEnvelopeMeta(event.Event{
				Name:     name,
				Source:   source,
				TraceID:  traceID,
				SpanID:   spanID,
				Payload:  event.RedactPayload(meta),
				Metadata: meta,
			}, event.EventEnvelopeMeta{
				Kind:              event.KindOperational,
				DeliveryGuarantee: event.GuaranteeBestEffort,
			})
			_ = events.Publish(ctx, ev)
		}
	}
	db.SetObserver(publishCoreTelemetry("store", "rawgo_core_store_events_total"))
	appCache.SetObserver(publishCoreTelemetry("cache", "rawgo_core_cache_events_total"))
	jobQueue.SetObserver(publishCoreTelemetry("queue", "rawgo_core_queue_events_total"))
	views.SetObserver(publishCoreTelemetry("view", "rawgo_core_view_renders_total"))

	// Built-in core system routes
	rt.Handle(http.MethodGet, "/assets/theme.css", http.HandlerFunc(themeCoord.ServeStylesheetHTTP)).Name("theme.stylesheet")
	rt.Handle(http.MethodHead, "/assets/theme.css", http.HandlerFunc(themeCoord.ServeStylesheetHTTP))
	rt.Mount("/assets", assetSrv)
	if feDir := resolveFrontendDir(opts.FrontendDir); feDir != "" {
		rt.Mount("/_frontend", view.NewModuleDirHandler(feDir, "/_frontend"))
	}
	rt.Handle(http.MethodGet, "/_view/manifest", views.ViewManifestHandler()).Name("view.manifest")
	rt.Mount("/_view/artifacts", views.BrowserArtifactHandler("/_view/artifacts"))
	health.RegisterReadiness("core.db", func(ctx context.Context) error {
		if db == nil {
			return errors.New("core: store.DB unavailable")
		}
		return db.Ping(ctx)
	})
	rt.Handle(http.MethodGet, "/healthz", health.Handler()).Name("system.health")
	rt.Handle(http.MethodGet, "/livez", health.LivenessHandler()).Name("system.livez")
	rt.Handle(http.MethodGet, "/readyz", health.ReadinessHandler()).Name("system.readyz")
	rt.Handle(http.MethodGet, "/.well-known/jwks.json", jwtMgr.JWKSHandler()).Name("system.jwks")
	rt.Handle(http.MethodGet, "/metrics", metrics.Handler(), security.RequireAuthMiddleware("/login")).Name("system.metrics")
	rt.Handle(http.MethodGet, "/_core/manifest", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"kernel":            "github.com/ericsonweah/rawgo/mvc/core",
			"core_primitives":   len(CorePrimitives()),
			"active_primitives": len(app.ActivePrimitives()),
			"extensions":        app.ExtensionNames(),
		})
	})).Name("core.manifest")

	httpCfg := rawhttp.DefaultServerConfig()
	httpCfg.Addr = cfg.String("HTTP_ADDR", "127.0.0.1:8080")
	httpCfg.MaxBodyBytes = int64(maxUpload)
	httpSrv, err := rawhttp.NewServer(httpCfg, rt)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	app.HTTPServer = httpSrv

	// Wire job queue runner for registered operations
	jobQueue.Register("core.operation", func(ctx context.Context, job queue.Job) error {
		opName := job.Payload["operation"]
		in := make(map[string]any, len(job.Payload))
		for k, v := range job.Payload {
			in[k] = v
		}
		_, opErr := app.ExecuteOperation(ctx, opName, in)
		return opErr
	})

	app.registerZeroTrustIdentityAndAccess()

	for _, ext := range opts.Extensions {
		if err := app.Use(ext); err != nil {
			_ = app.Shutdown(context.Background())
			return nil, err
		}
	}

	constructed = true
	return app, nil
}

type verifiedBearerKey struct{}

var coreBoxedTrueBearer any = true

func resolveFrontendDir(explicit string) string {
	candidates := []string{explicit, "frontend", "../frontend", "../../frontend", "../../../frontend"}
	for _, c := range candidates {
		if strings.TrimSpace(c) == "" {
			continue
		}
		if info, err := os.Stat(filepath.Join(c, "index.js")); err == nil && !info.IsDir() {
			if abs, err := filepath.Abs(c); err == nil {
				return abs
			}
			return c
		}
	}
	return ""
}

func firstCoreReqHeader(h http.Header, canonicalKey string) string {
	if vals := h[canonicalKey]; len(vals) > 0 {
		return vals[0]
	}
	return ""
}

func (app *App) authAndTenantMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origCtx := r.Context()
		ctx := origCtx

		var userID string
		if sess := session.FromContext(ctx); sess != nil {
			userID = sess.UserID()
		}
		if userID == "" {
			authHeader := strings.TrimSpace(firstCoreReqHeader(r.Header, "Authorization"))
			if strings.HasPrefix(authHeader, "Bearer ") {
				tok := strings.TrimSpace(strings.TrimPrefix(authHeader, "Bearer "))
				if strings.Count(tok, ".") == 2 && app.JWTService != nil {
					if vt, err := app.JWTService.VerifyAccessToken(ctx, tok); err == nil {
						ctx = jwt.WithVerifiedClaims(ctx, vt)
						userID = vt.Registered.Subject
						if userID != "" {
							ctx = context.WithValue(ctx, verifiedBearerKey{}, coreBoxedTrueBearer)
						}
					}
				} else if app.TokenSigner != nil {
					if claims, err := app.TokenSigner.Verify(tok); err == nil {
						userID = claims.Subject
						if userID != "" {
							ctx = context.WithValue(ctx, verifiedBearerKey{}, coreBoxedTrueBearer)
						}
					}
				}
			}
		}
		var resolvedPrincipal *security.Principal
		if userID != "" && app.principalResolver != nil {
			if p, err := app.principalResolver(ctx, userID); err == nil && p != nil {
				resolvedPrincipal = p
				ctx = security.WithPrincipal(ctx, p)
			}
		}
		// Tenant selection is authority, not untrusted request metadata. An outer
		// application middleware may supply an already-authorized tenant context.
		tenantID := store.CurrentTenantID(ctx)
		if tenantID == "" {
			if resolvedPrincipal != nil {
				tenantID = strings.TrimSpace(resolvedPrincipal.Attributes["tenant_id"])
			} else if p, ok := security.PrincipalFromContext(ctx); ok {
				tenantID = strings.TrimSpace(p.Attributes["tenant_id"])
			}
		}
		if requested := strings.TrimSpace(firstCoreReqHeader(r.Header, "X-Tenant-Id")); requested != "" && requested != tenantID {
			http.Error(w, "403 unauthorized tenant selection", http.StatusForbidden)
			return
		}
		if requested := strings.TrimSpace(firstCoreReqHeader(r.Header, "X-Rawgo-Tenant")); requested != "" && requested != tenantID {
			http.Error(w, "403 unauthorized tenant selection", http.StatusForbidden)
			return
		}
		if tenantID != "" {
			ctx = store.WithTenant(ctx, tenantID)
			w.Header().Set("X-Tenant-ID", tenantID)
		}
		if ctx != origCtx {
			r = r.WithContext(ctx)
		}
		next.ServeHTTP(w, r)
	})
}

// Use attaches an opt-in domain Extension pack before startup. Attachment failure
// closes the App because partially registered routes and operations cannot be
// safely rolled back. Cleanup includes the failed extension itself.
func (app *App) Use(ext Extension) error {
	if err := app.lockLifecycle(context.Background()); err != nil {
		return err
	}
	defer app.unlockLifecycle()
	if app.started || app.stopped {
		return errors.New("core: extensions must be attached before startup")
	}
	if ext == nil {
		return errors.New("core: nil extension")
	}
	name := strings.TrimSpace(ext.Name())
	if name == "" {
		return errors.New("core: extension name must not be empty")
	}
	app.extMu.Lock()
	if _, exists := app.extByName[name]; exists {
		app.extMu.Unlock()
		return fmt.Errorf("core: extension %q already attached", name)
	}
	app.extMu.Unlock()

	if err := ext.Attach(app); err != nil {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		failedExtensionErr := ext.Shutdown(cleanupCtx)
		app.shutdownErr = errors.Join(failedExtensionErr, app.shutdownLocked(cleanupCtx))
		return errors.Join(fmt.Errorf("core: attach extension %q: %w", name, err), app.shutdownErr)
	}

	app.extMu.Lock()
	app.extensions = append(app.extensions, ext)
	app.extByName[name] = ext
	app.extMu.Unlock()
	return nil
}

// Extension returns an attached Extension pack by name.
func (app *App) Extension(name string) (Extension, bool) {
	app.extMu.RLock()
	defer app.extMu.RUnlock()
	ext, ok := app.extByName[strings.TrimSpace(name)]
	return ext, ok
}

// ExtensionNames returns the ordered names of attached domain Extension packs.
func (app *App) ExtensionNames() []string {
	app.extMu.RLock()
	defer app.extMu.RUnlock()
	out := make([]string, len(app.extensions))
	for i, e := range app.extensions {
		out[i] = e.Name()
	}
	return out
}

// DelegateCSRFForPrefix delegates CSRF verification under prefix to an attached subsystem
// that enforces its own sender-constrained or HMAC-bound CSRF tokens (such as mvc/packs/admin).
func (app *App) DelegateCSRFForPrefix(prefix string) {
	clean := "/" + strings.Trim(strings.TrimSpace(prefix), "/")
	if clean == "/" {
		return
	}
	app.extMu.Lock()
	app.csrfDelegatedPrefixes = append(app.csrfDelegatedPrefixes, clean)
	snap := append([]string(nil), app.csrfDelegatedPrefixes...)
	app.csrfDelegatedSnap.Store(&snap)
	app.extMu.Unlock()
}

func (app *App) isCSRFDelegatedPath(urlPath string) bool {
	snap := app.csrfDelegatedSnap.Load()
	if snap == nil {
		return false
	}
	for _, pfx := range *snap {
		if urlPath == pfx || (len(urlPath) > len(pfx) && urlPath[len(pfx)] == '/' && strings.HasPrefix(urlPath, pfx)) {
			return true
		}
	}
	return false
}

// ActivePrimitives returns the deduplicated list of CorePrimitives plus any attached Extension pack primitives.
func (app *App) ActivePrimitives() []PrimitiveRef {
	base := CorePrimitives()
	seen := make(map[string]struct{}, len(base)+16)
	out := make([]PrimitiveRef, 0, len(base)+16)
	for _, p := range base {
		seen[p.Name] = struct{}{}
		out = append(out, p)
	}
	app.extMu.RLock()
	defer app.extMu.RUnlock()
	for _, ext := range app.extensions {
		for _, p := range ext.Primitives() {
			if _, ok := seen[p.Name]; !ok {
				seen[p.Name] = struct{}{}
				out = append(out, p)
			}
		}
	}
	return out
}

// RegisterMigrations registers versioned store migrations on the Core App.
func (app *App) RegisterMigrations(migrations ...store.Migration) error {
	m, err := store.NewMigrator(app.DB, migrations...)
	if err != nil {
		return err
	}
	app.Migrator = m
	return nil
}

func trimOpNameCore(s string) string {
	n := len(s)
	if n == 0 {
		return ""
	}
	if s[0] > ' ' && s[0] < 0x80 && s[n-1] > ' ' && s[n-1] < 0x80 {
		return s
	}
	return strings.TrimSpace(s)
}

// TypedOperationFunc is a strongly-typed, zero-boxing transport-agnostic domain operation.
type TypedOperationFunc[In, Out any] func(ctx context.Context, app *App, input In) (Out, error)

// RegisterOperation registers a reusable business operation by name.
func (app *App) RegisterOperation(name string, fn OperationFunc) {
	clean := strings.TrimSpace(name)
	app.operationsMu.Lock()
	defer app.operationsMu.Unlock()
	if app.operations == nil {
		app.operations = make(map[string]OperationFunc)
	}
	app.operations[clean] = fn
	snap := make(map[string]OperationFunc, len(app.operations))
	for k, v := range app.operations {
		snap[k] = v
	}
	app.operationsSnap.Store(&snap)
}

// RegisterTypedOperation registers a strongly-typed business operation on app so HTTP controllers,
// CLI commands, and background workers can invoke it via ExecuteTypedOperation without map[string]any
// heap boxing, while also exposing a fallback OperationFunc entry for OperationNames and untyped callers.
func RegisterTypedOperation[In, Out any](app *App, name string, fn TypedOperationFunc[In, Out]) {
	if app == nil || fn == nil {
		return
	}
	clean := strings.TrimSpace(name)
	app.operationsMu.Lock()
	defer app.operationsMu.Unlock()
	if app.typedOperations == nil {
		app.typedOperations = make(map[string]any)
	}
	app.typedOperations[clean] = fn
	tsnap := make(map[string]any, len(app.typedOperations))
	for k, v := range app.typedOperations {
		tsnap[k] = v
	}
	app.typedOpsSnap.Store(&tsnap)

	if app.operations == nil {
		app.operations = make(map[string]OperationFunc)
	}
	app.operations[clean] = func(ctx context.Context, a *App, raw map[string]any) (any, error) {
		var zeroIn In
		if raw != nil {
			if boxed, ok := raw["input"].(In); ok {
				return fn(ctx, a, boxed)
			}
			if asIn, ok := any(raw).(In); ok {
				return fn(ctx, a, asIn)
			}
		}
		return fn(ctx, a, zeroIn)
	}
	osnap := make(map[string]OperationFunc, len(app.operations))
	for k, v := range app.operations {
		osnap[k] = v
	}
	app.operationsSnap.Store(&osnap)
}

// OperationNames returns all registered operation names.
func (app *App) OperationNames() []string {
	app.operationsMu.RLock()
	defer app.operationsMu.RUnlock()
	out := make([]string, 0, len(app.operations))
	for k := range app.operations {
		out = append(out, k)
	}
	return out
}

// ExecuteOperation runs a registered business operation and publishes a completion/failure event.
func (app *App) ExecuteOperation(ctx context.Context, name string, input map[string]any) (any, error) {
	opName := trimOpNameCore(name)
	var fn OperationFunc
	var ok bool
	if snap := app.operationsSnap.Load(); snap != nil {
		fn, ok = (*snap)[opName]
	} else {
		app.operationsMu.RLock()
		fn, ok = app.operations[opName]
		app.operationsMu.RUnlock()
	}
	if !ok {
		return nil, fmt.Errorf("core: unknown operation %q", name)
	}
	hasObs := app.Events.HasPublishObserver("operation.completed", 0)
	var start time.Time
	if hasObs {
		start = time.Now()
	}
	res, err := fn(ctx, app, input)
	if err == nil && !hasObs {
		_ = app.Events.RecordUnmatchedFast(ctx)
		return res, nil
	}
	evtName := "operation.completed"
	if err != nil {
		evtName = "operation.failed"
	}
	var durMS float64
	if !start.IsZero() {
		durMS = float64(time.Since(start).Microseconds()) / 1000.0
	}
	meta := map[string]any{
		"operation":   opName,
		"duration_ms": durMS,
	}
	if err != nil {
		meta["error"] = err.Error()
	}
	_ = app.Events.Publish(ctx, event.Event{
		Name:     evtName,
		Source:   "core",
		Payload:  res,
		Metadata: meta,
	})
	return res, err
}

// ExecuteTypedOperation runs a strongly-typed operation registered via RegisterTypedOperation
// with zero map[string]any or interface boxing allocations on the fast path.
func ExecuteTypedOperation[In, Out any](ctx context.Context, app *App, name string, input In) (Out, error) {
	var zero Out
	if app == nil {
		return zero, errors.New("core: nil App")
	}
	opName := trimOpNameCore(name)
	var rawFn any
	var ok bool
	if tsnap := app.typedOpsSnap.Load(); tsnap != nil {
		rawFn, ok = (*tsnap)[opName]
	} else {
		app.operationsMu.RLock()
		rawFn, ok = app.typedOperations[opName]
		app.operationsMu.RUnlock()
	}
	if !ok {
		return zero, fmt.Errorf("core: unknown typed operation %q", name)
	}
	fn, typeOK := rawFn.(TypedOperationFunc[In, Out])
	if !typeOK {
		return zero, fmt.Errorf("core: typed operation %q signature mismatch", name)
	}
	hasObs := app.Events.HasPublishObserver("operation.completed", 0)
	var start time.Time
	if hasObs {
		start = time.Now()
	}
	res, err := fn(ctx, app, input)
	if err == nil && !hasObs {
		_ = app.Events.RecordUnmatchedFast(ctx)
		return res, nil
	}
	evtName := "operation.completed"
	if err != nil {
		evtName = "operation.failed"
	}
	var durMS float64
	if !start.IsZero() {
		durMS = float64(time.Since(start).Microseconds()) / 1000.0
	}
	meta := map[string]any{
		"operation":   opName,
		"duration_ms": durMS,
	}
	if err != nil {
		meta["error"] = err.Error()
	}
	_ = app.Events.Publish(ctx, event.Event{
		Name:     evtName,
		Source:   "core",
		Payload:  res,
		Metadata: meta,
	})
	return res, err
}

// OpenSQL returns a standard library *sql.DB handle backed by app.DB.
func (app *App) OpenSQL() *sql.DB {
	return app.DB.OpenSQL()
}

// Handler returns the standard net/http.Handler for the Core App.
func (app *App) Handler() http.Handler {
	return app.Router
}

// PageData builds a request-aware view.PageData populated with the active BREACH-masked
// CSRF token, request path, and authenticated security.Principal (when present).
func (app *App) PageData(r *http.Request, title string, data any) view.PageData {
	pd := view.PageData{
		Title: title,
		Data:  data,
	}
	if r != nil {
		pd.CSRFToken = security.MaskedCSRFTokenFromContext(r.Context())
		if r.URL != nil {
			pd.CurrentPath = r.URL.Path
		}
		if pr, ok := security.PrincipalFromContext(r.Context()); ok && pr != nil {
			pd.User = pr
		}
	}
	return pd
}

// RenderView renders a named template in app.Views using request-aware view.PageData.
func (app *App) RenderView(w http.ResponseWriter, r *http.Request, status int, page, title string, data any) error {
	if app == nil || app.Views == nil {
		return errors.New("core: Views engine is not initialized")
	}
	return app.Views.Render(w, r, status, page, app.PageData(r, title, data))
}

// RenderTypedView renders a compile-time generic view.TypedView[T] wrapped in request-aware view.PageData.
func RenderTypedView[T any](app *App, w http.ResponseWriter, r *http.Request, status int, tv view.TypedView[T], title string, props T) error {
	if app == nil || app.Views == nil {
		return errors.New("core: Views engine is not initialized")
	}
	return app.Views.Render(w, r, status, tv.Name, app.PageData(r, title, props))
}

// ServeHTTP implements standard net/http.Handler directly on *core.App.
func (app *App) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	app.Router.ServeHTTP(w, r)
}

// Start runs migrations, extensions, queue workers and the scheduler exactly once.
// Failure closes the App, including partially initialized extensions. Rollback
// gets a fresh five-second context; its errors are joined with the startup error.
func (app *App) Start(ctx context.Context) error {
	if err := app.lockLifecycle(ctx); err != nil {
		return err
	}
	defer app.unlockLifecycle()
	if app.stopped {
		return errors.New("core: cannot restart a stopped App")
	}
	if app.started {
		return nil
	}
	rollback := func(cause error) error {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		return errors.Join(cause, app.shutdownLocked(cleanupCtx))
	}
	if err := ctx.Err(); err != nil {
		return rollback(err)
	}

	if app.Migrator != nil {
		if _, err := app.Migrator.Up(ctx); err != nil {
			return rollback(err)
		}
	}

	bgCtx, cancel := context.WithCancel(context.Background())
	app.bgCancel = cancel

	app.extMu.RLock()
	exts := append([]Extension(nil), app.extensions...)
	app.extMu.RUnlock()

	for _, ext := range exts {
		if err := ext.Start(ctx); err != nil {
			return rollback(fmt.Errorf("core: start extension %q: %w", ext.Name(), err))
		}
		if err := ctx.Err(); err != nil {
			return rollback(err)
		}
	}

	// Start resource providers before consumers can execute persisted work.
	workers, _ := app.Config.Int("QUEUE_WORKERS", 2)
	if workers <= 0 {
		workers = 1
	}
	app.Queue.StartWorkers(bgCtx, workers)
	if err := app.Scheduler.Start(bgCtx); err != nil {
		return rollback(err)
	}

	app.started = true
	return nil
}

func (app *App) lockLifecycle(ctx context.Context) error {
	select {
	case app.lifecycleGate <- struct{}{}:
		return nil
	default:
	}
	select {
	case app.lifecycleGate <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (app *App) unlockLifecycle() { <-app.lifecycleGate }

// Shutdown drains HTTP and background workers, stops extensions in reverse order,
// and closes durable stores.
func (app *App) Shutdown(ctx context.Context) error {
	if err := app.lockLifecycle(ctx); err != nil {
		return err
	}
	defer app.unlockLifecycle()
	return app.shutdownLocked(ctx)
}

func (app *App) shutdownLocked(ctx context.Context) error {
	if app.stopped {
		return app.shutdownErr
	}
	app.stopped = true
	cancel := app.bgCancel

	if app.Health != nil {
		app.Health.SetDraining(true)
	}
	if cancel != nil {
		cancel()
	}

	var errs []error
	if app.HTTPServer != nil {
		if err := app.HTTPServer.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}

	if app.Scheduler != nil {
		if err := app.Scheduler.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if app.Queue != nil {
		if err := app.Queue.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	// Jobs and scheduled operations may use extension-owned resources. Drain
	// those consumers before releasing the services they call.
	app.extMu.RLock()
	exts := append([]Extension(nil), app.extensions...)
	app.extMu.RUnlock()
	for i := len(exts) - 1; i >= 0; i-- {
		if err := exts[i].Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}

	if app.Cache != nil {
		if err := app.Cache.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if app.DB != nil {
		if err := app.DB.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if app.AssetServer != nil {
		if err := app.AssetServer.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if app.Events != nil {
		if err := app.Events.Close(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	app.shutdownErr = errors.Join(errs...)
	return app.shutdownErr
}
