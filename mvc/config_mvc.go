package mvc

import (
	"context"
	"errors"
	"flag"
	"path/filepath"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/dotenv"
	"github.com/ericsonweah/rawgo/primitives/security"
)

// FrameworkConfig provides strongly typed hierarchical and flat-key-compatible
// configuration for all RawGo MVC subsystems, decoded directly via rawgo-config's
// public Unmarshal / Decode APIs without forking or duplicating primitive logic.
type FrameworkConfig struct {
	App struct {
		Name           string             `config:"name,env=APP_NAME,default=RawGo Application"`
		Environment    string             `config:"env,env=APP_ENV,default=development"`
		Secret         config.SecretValue `config:"secret,env=APP_SECRET,required,sensitive"`
		PreviousSecret config.SecretValue `config:"previous_secret,env=APP_PREVIOUS_SECRET,sensitive"`
		DataDir        string             `config:"data_dir,env=DATA_DIR,required"`
	} `config:"app"`
	HTTP struct {
		Addr            string        `config:"addr,env=HTTP_ADDR,default=127.0.0.1:8080"`
		PublicURL       string        `config:"public_url,env=HTTP_PUBLIC_URL"`
		ReadTimeout     time.Duration `config:"read_timeout,env=HTTP_READ_TIMEOUT,default=15s"`
		WriteTimeout    time.Duration `config:"write_timeout,env=HTTP_WRITE_TIMEOUT,default=30s"`
		ShutdownTimeout time.Duration `config:"shutdown_timeout,env=HTTP_SHUTDOWN_TIMEOUT,default=5s"`
		RateLimitPerMin int           `config:"rate_limit_per_min,env=HTTP_RATE_LIMIT_PER_MIN,default=300"`
	} `config:"http"`
	Database struct {
		MaxOpenConns int                `config:"max_open_conns,env=DATABASE_MAX_OPEN_CONNS,default=25"`
		MaxIdleConns int                `config:"max_idle_conns,env=DATABASE_MAX_IDLE_CONNS,default=5"`
		DSN          config.SecretValue `config:"dsn,env=DATABASE_DSN,sensitive"`
	} `config:"database"`
	Mongo struct {
		URI      config.SecretValue `config:"uri,env=MONGO_URI,sensitive"`
		Database string             `config:"database,env=MONGO_DB,default=rawgo_app"`
	} `config:"mongo"`
	AuthSession struct {
		AccessTokenTTL   time.Duration `config:"access_token_ttl,env=AUTH_ACCESS_TOKEN_TTL,default=15m"`
		RefreshTokenTTL  time.Duration `config:"refresh_token_ttl,env=AUTH_REFRESH_TOKEN_TTL,default=168h"`
		SessionIdleTTL   time.Duration `config:"session_idle_ttl,env=SESSION_IDLE_TTL,default=2h"`
		SessionMaxTTL    time.Duration `config:"session_max_ttl,env=SESSION_MAX_TTL,default=24h"`
		SecureCookie     bool          `config:"secure_cookie,env=SESSION_SECURE_COOKIE"`
		PBKDF2Iterations int           `config:"pbkdf2_iterations,env=AUTH_PBKDF2_ITERATIONS,default=15000"`
	} `config:"auth"`
	Mail struct {
		Addr     string             `config:"addr,env=SMTP_ADDR,default=127.0.0.1:2525"`
		From     string             `config:"from,env=SMTP_FROM,default=noreply@rawgo.local"`
		Username string             `config:"username,env=SMTP_USER"`
		Password config.SecretValue `config:"password,env=SMTP_PASS,sensitive"`
	} `config:"mail"`
	Storage struct {
		MaxUploadBytes int64 `config:"max_upload_bytes,env=MAX_UPLOAD_BYTES,default=5242880"`
	} `config:"storage"`
	Cache struct {
		MaxCapacity int                `config:"max_capacity,env=CACHE_MAX_CAPACITY,default=5000"`
		DefaultTTL  time.Duration      `config:"default_ttl,env=CACHE_DEFAULT_TTL,default=5m"`
		RedisURL    config.SecretValue `config:"redis_url,env=REDIS_URL,sensitive"`
	} `config:"cache"`
	Queue struct {
		Workers      int           `config:"workers,env=QUEUE_WORKERS,default=2"`
		MaxPending   int           `config:"max_pending,env=QUEUE_MAX_PENDING,default=500"`
		MaxRetries   int           `config:"max_retries,env=QUEUE_MAX_RETRIES,default=3"`
		PollInterval time.Duration `config:"poll_interval,env=QUEUE_POLL_INTERVAL,default=20ms"`
	} `config:"queue"`
	Observe struct {
		LogLevel           string        `config:"log_level,env=LOG_LEVEL,default=info"`
		JSONLogs           bool          `config:"json_logs,env=LOG_JSON,default=true"`
		RingCapacity       int           `config:"ring_capacity,env=LOG_RING_CAPACITY,default=512"`
		HealthCheckTimeout time.Duration `config:"health_timeout,env=HEALTH_CHECK_TIMEOUT,default=2s"`
	} `config:"observe"`
}

// EnvironmentDefaults returns environment-aware defaults for development/test vs production
// using rawgo-config's Defaults Source API.
func EnvironmentDefaults(env string) config.Source {
	norm := strings.ToLower(strings.TrimSpace(env))
	if norm == "" {
		norm = "development"
	}
	isProd := norm == "production"

	pbkdf2Iters := 15000
	logLevel := "debug"
	maxOpenConns := 16
	cacheCap := 5000
	workers := 2
	if isProd {
		pbkdf2Iters = security.DefaultPBKDF2Iterations
		logLevel = "info"
		maxOpenConns = 64
		cacheCap = 25000
		workers = 8
	}

	return config.Defaults(map[string]any{
		"APP_ENV":                 norm,
		"HTTP_ADDR":               "127.0.0.1:8080",
		"HTTP_READ_TIMEOUT":       "15s",
		"HTTP_WRITE_TIMEOUT":      "30s",
		"HTTP_SHUTDOWN_TIMEOUT":   "5s",
		"HTTP_RATE_LIMIT_PER_MIN": 300,
		"DATABASE_MAX_OPEN_CONNS": maxOpenConns,
		"DATABASE_MAX_IDLE_CONNS": 4,
		"AUTH_PBKDF2_ITERATIONS":  pbkdf2Iters,
		"SESSION_SECURE_COOKIE":   isProd,
		"CACHE_MAX_CAPACITY":      cacheCap,
		"QUEUE_WORKERS":           workers,
		"MAX_UPLOAD_BYTES":        5 << 20,
		"LOG_LEVEL":               logLevel,
		"LOG_JSON":                true,
		"LOG_RING_CAPACITY":       512,
		"HEALTH_CHECK_TIMEOUT":    "2s",
	})
}

// EnterpriseSchema returns the comprehensive MVC validation Schema combining DefaultSchema()
// with subsystem constraints, production-environment checks, and cross-field validators.
func EnterpriseSchema() config.Schema {
	minWorkers := 1
	minConns := 1

	var rules []config.Rule
	for _, r := range DefaultSchema() {
		if r.Key == "DATA_DIR" {
			r.Required = false
			r.RequiredIf = func(snap *config.Snapshot) bool {
				return strings.TrimSpace(snap.String("APP_DATA_DIR", "")) == ""
			}
		}
		rules = append(rules, r)
	}
	rules = append(rules,
		config.Rule{Key: "HTTP_ADDR", Type: config.TypeHostPort, Default: "127.0.0.1:8080"},
		config.Rule{Key: "HTTP_PUBLIC_URL", Type: config.TypeURL, Environments: []string{"production"}},
		config.Rule{Key: "DATABASE_MAX_OPEN_CONNS", Type: config.TypeInt, MinInt: &minConns, Default: "25"},
		config.Rule{Key: "DATABASE_MAX_IDLE_CONNS", Type: config.TypeInt, MinInt: &minConns, Default: "5"},
		config.Rule{Key: "QUEUE_WORKERS", Type: config.TypeInt, MinInt: &minWorkers, Default: "2"},
		config.Rule{Key: "LOG_LEVEL", AllowedValues: []string{"debug", "info", "warn", "error"}, Default: "info"},
	)

	return config.Schema{
		EnvironmentKey: "APP_ENV",
		Rules:          rules,
		CrossValidators: []config.CrossValidator{
			func(snap *config.Snapshot) error {
				openC, _ := snap.Int("DATABASE_MAX_OPEN_CONNS", 25)
				idleC, _ := snap.Int("DATABASE_MAX_IDLE_CONNS", 5)
				if idleC > openC {
					return errors.New("DATABASE_MAX_IDLE_CONNS cannot exceed DATABASE_MAX_OPEN_CONNS")
				}
				if strings.EqualFold(snap.String("APP_ENV", ""), "production") {
					secureCookie, _ := snap.Bool("SESSION_SECURE_COOKIE", true)
					if !secureCookie {
						return errors.New("SESSION_SECURE_COOKIE must be true when APP_ENV=production")
					}
				}
				return nil
			},
		},
	}
}

// WithDotEnvSource adapts a resolved *dotenv.Environment into a structured config.Source,
// preserving sensitivity metadata across the primitive boundary without coupling the two primitives.
func WithDotEnvSource(env *dotenv.Environment) config.Source {
	return config.CustomSource("dotenv", func(ctx context.Context, dst *config.LayerBuilder) error {
		if env == nil {
			return nil
		}
		for _, entry := range env.Entries() {
			if entry.Sensitive {
				if err := dst.SetSensitive(entry.Key, entry.Value); err != nil {
					return err
				}
			} else {
				if err := dst.Set(entry.Key, entry.Value); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// ConfigBootstrapOptions configures MVC multi-source configuration loading across
// environment defaults, dotenv files, JSON files, OS environment variables, and CLI flags.
type ConfigBootstrapOptions struct {
	Environment string
	DotEnvDir   string
	ConfigDir   string
	JSONFile    string
	EnvPrefix   string
	Environ     []string
	FlagSet     *flag.FlagSet
	Overrides   map[string]any
}

// LoadFrameworkConfig resolves, interpolates, validates, and decodes a complete
// FrameworkConfig and live *config.Config for RawGo MVC applications and CLI commands.
func LoadFrameworkConfig(ctx context.Context, opts ConfigBootstrapOptions) (*config.Config, FrameworkConfig, error) {
	envName := strings.TrimSpace(opts.Environment)
	if envName == "" {
		envName = "development"
	}

	var sources []config.Source
	sources = append(sources, config.StructDefaults(FrameworkConfig{}))
	sources = append(sources, EnvironmentDefaults(envName))

	if opts.DotEnvDir != "" {
		dotEnv, err := dotenv.LoadLayered(dotenv.LayerOptions{
			Dir:                  opts.DotEnvDir,
			Environment:          envName,
			DetectEnvironmentKey: "APP_ENV",
			EnableLocalOverrides: true,
		})
		if err != nil {
			return nil, FrameworkConfig{}, err
		}
		sources = append(sources, WithDotEnvSource(dotEnv))
	}

	if opts.ConfigDir != "" {
		sources = append(sources,
			config.JSONFile(filepath.Join(opts.ConfigDir, "config.json"), config.WithOptional()),
			config.JSONFile(filepath.Join(opts.ConfigDir, "config."+strings.ToLower(envName)+".json"), config.WithOptional()),
		)
	}
	if opts.JSONFile != "" {
		sources = append(sources, config.JSONFile(opts.JSONFile))
	}

	envOpts := []config.EnvOption{config.WithStripPrefix(true)}
	if opts.Environ != nil {
		envOpts = append(envOpts, config.WithEnviron(opts.Environ))
	}
	prefix := opts.EnvPrefix
	if prefix == "" {
		prefix = "RAWGO_"
	}
	sources = append(sources, config.Env(prefix, envOpts...))

	if opts.FlagSet != nil {
		sources = append(sources, config.FlagSet(opts.FlagSet))
	}
	if len(opts.Overrides) > 0 {
		sources = append(sources, config.MapSource(opts.Overrides))
	}

	schema := EnterpriseSchema()
	cfg, err := config.LoadSources(ctx, config.LoadOptions{
		Schema: &schema,
		Interpolation: config.InterpolationOptions{
			Enabled:          true,
			StrictUnresolved: true,
		},
	}, sources...)
	if err != nil {
		return nil, FrameworkConfig{}, err
	}

	decoded, err := config.Decode[FrameworkConfig](cfg, "")
	if err != nil {
		_ = cfg.Close()
		return nil, FrameworkConfig{}, err
	}
	// Synchronize canonical MVC flat keys when populated via nested JSON namespaces (e.g. app.data_dir -> DATA_DIR)
	// so mvc.New and DefaultSchema() observe identical values regardless of flat vs nested input style.
	if decoded.App.DataDir != "" && !cfg.Has("DATA_DIR") {
		cfg.Set("DATA_DIR", decoded.App.DataDir)
	}
	return cfg, decoded, nil
}

// Settings decodes a consistent point-in-time FrameworkConfig from app.Config.Snapshot().
func (app *App) Settings() (FrameworkConfig, error) {
	if app == nil || app.Config == nil {
		return FrameworkConfig{}, errors.New("mvc: nil App or Config")
	}
	return config.DecodeSnapshot[FrameworkConfig](app.Config.Snapshot(), "")
}

// ReloadConfig triggers an atomic validated reload on app.Config and returns the newly
// active FrameworkConfig (preserving the prior configuration if reload fails).
func (app *App) ReloadConfig(ctx context.Context) (FrameworkConfig, error) {
	if app == nil || app.Config == nil {
		return FrameworkConfig{}, errors.New("mvc: nil App or Config")
	}
	if err := app.Config.Reload(ctx); err != nil {
		return FrameworkConfig{}, err
	}
	return app.Settings()
}

// DiffConfigSnapshots returns a deterministic secret-redacted structural delta between two config Snapshots (config v0.2.0).
func (app *App) DiffConfigSnapshots(oldSnap, newSnap *config.Snapshot) config.SnapshotDiff {
	return config.DiffSnapshots(oldSnap, newSnap)
}

// NewGuardedConfigReloader constructs a pre-activation admission-guarded config reloader with atomic Rollback (config v0.2.0).
func (app *App) NewGuardedConfigReloader(maxHistory int) *config.GuardedReloader {
	if app == nil {
		return nil
	}
	return config.NewGuardedReloader(app.Config, maxHistory)
}
