// Package main demonstrates an ordinary Go HTTP service using github.com/ericsonweah/rawgo/primitives/config
// directly—without RawGo MVC, rawgo-dotenv, or any sibling RawGo primitive—covering layered
// sources, CLI flags, typed struct decoding, pre-startup validation, point-in-time snapshots,
// atomic hot-reload with rollback safety, and deterministic resource cleanup.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/ericsonweah/rawgo/primitives/config"
)

// ServiceSettings represents the strongly typed hierarchical configuration decoded
// from defaults, JSON files, environment variables, CLI flags, and custom providers.
type ServiceSettings struct {
	App struct {
		Name        string `config:"name,default=billing-gateway"`
		Environment string `config:"env,default=development"`
	} `config:"app"`
	HTTP struct {
		Host         string        `config:"host,default=127.0.0.1"`
		Port         int           `config:"port,default=8085"`
		ReadTimeout  time.Duration `config:"read_timeout,default=5s"`
		WriteTimeout time.Duration `config:"write_timeout,default=10s"`
		AllowedHosts []string      `config:"allowed_hosts"`
	} `config:"http"`
	Database struct {
		Host     string             `config:"host,default=127.0.0.1"`
		Port     int                `config:"port,default=5432"`
		MinConns int                `config:"min_conns,default=2"`
		MaxConns int                `config:"max_conns,default=16"`
		Password config.SecretValue `config:"password,required,sensitive"`
		DSN      config.SecretValue `config:"dsn,sensitive"`
	} `config:"database"`
	SigningKey config.SecretValue `config:"signing_key,required,sensitive"`
}

// ServiceSchema returns the pre-activation validation contract for the standalone service.
func ServiceSchema() config.Schema {
	minConns := 1
	maxConns := 256
	minTimeout := 100 * time.Millisecond

	return config.Schema{
		EnvironmentKey: "app.env",
		Rules: []config.Rule{
			{Key: "app.name", Type: config.TypeString, Required: true},
			{Key: "app.env", AllowedValues: []string{"development", "staging", "production"}, Default: "development"},
			{Key: "http.port", Type: config.TypePort, Required: true},
			{Key: "http.read_timeout", Type: config.TypeDuration, MinDuration: &minTimeout},
			{Key: "http.write_timeout", Type: config.TypeDuration, MinDuration: &minTimeout},
			{Key: "database.port", Type: config.TypePort, Required: true},
			{Key: "database.min_conns", Type: config.TypeInt, MinInt: &minConns, MaxInt: &maxConns},
			{Key: "database.max_conns", Type: config.TypeInt, MinInt: &minConns, MaxInt: &maxConns},
			{Key: "database.password", Type: config.TypeString, Required: true, Sensitive: true},
			{Key: "signing_key", Type: config.TypeString, Required: true, Sensitive: true},
			{
				Key:          "http.public_url",
				Type:         config.TypeURL,
				Environments: []string{"production"},
				Required:     true,
			},
		},
		CrossValidators: []config.CrossValidator{
			func(snap *config.Snapshot) error {
				minC, _ := snap.Int("database.min_conns", 1)
				maxC, _ := snap.Int("database.max_conns", 16)
				if minC > maxC {
					return errors.New("database.min_conns cannot exceed database.max_conns")
				}
				return nil
			},
		},
	}
}

// StandaloneService owns the active *config.Config, optional Watcher, and HTTP handler.
type StandaloneService struct {
	Config      *config.Config
	Handler     http.Handler
	ReloadCount atomic.Uint64
	logger      *slog.Logger
	watcher     *config.Watcher
}

// NewStandaloneService initializes configuration from layered sources, validates before
// resource creation, optionally starts bounded file watching, and wires HTTP endpoints.
func NewStandaloneService(
	ctx context.Context,
	jsonConfigPath string,
	cliArgs []string,
	envVars []string,
	watchInterval time.Duration,
	logOut io.Writer,
) (*StandaloneService, error) {
	if logOut == nil {
		logOut = io.Discard
	}
	logger := slog.New(slog.NewJSONHandler(logOut, nil))

	fs := flag.NewFlagSet("billing-gateway", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Int("http.port", 8085, "HTTP port")
	fs.String("http.host", "127.0.0.1", "HTTP host")
	fs.String("app.env", "development", "Deployment environment")
	if err := fs.Parse(cliArgs); err != nil {
		return nil, err
	}

	schema := ServiceSchema()
	envOpts := []config.EnvOption{config.WithStripPrefix(true)}
	if envVars != nil {
		envOpts = append(envOpts, config.WithEnviron(envVars))
	}

	sources := []config.Source{
		config.StructDefaults(ServiceSettings{}),
		config.Defaults(map[string]any{
			"database": map[string]any{
				"dsn": "postgres://billing:${database.password}@${database.host}:${database.port}/billing",
			},
		}),
	}
	if jsonConfigPath != "" {
		sources = append(sources, config.JSONFile(jsonConfigPath, config.WithOptional()))
	}
	sources = append(sources,
		config.Env("BILLING_", envOpts...),
		config.FlagSet(fs),
		config.CustomSource("secret-seed-adapter", func(ctx context.Context, dst *config.LayerBuilder) error {
			// Fallback local dev secret adapter; explicit BILLING_* env or JSON overrides if placed later,
			// or we provide defaults only when unset.
			return nil
		}),
	)

	cfg, err := config.LoadSources(ctx, config.LoadOptions{
		Schema: &schema,
		Interpolation: config.InterpolationOptions{
			Enabled:          true,
			StrictUnresolved: true,
		},
	}, sources...)
	if err != nil {
		return nil, err
	}

	// Verify typed struct decoding before opening any resources.
	if _, err := config.Decode[ServiceSettings](cfg, ""); err != nil {
		_ = cfg.Close()
		return nil, err
	}

	svc := &StandaloneService{
		Config: cfg,
		logger: logger,
	}

	cfg.OnChange(func(ev config.ChangeEvent) {
		svc.ReloadCount.Add(1)
		logger.Info("configuration reloaded",
			slog.Uint64("version", ev.New.Version()),
			slog.Any("changed_keys", ev.ChangedKeys),
		)
	})

	if watchInterval > 0 && jsonConfigPath != "" {
		w, wErr := cfg.Watch(ctx, watchInterval, func(err error) {
			logger.Warn("configuration file reload rejected; keeping previous snapshot", slog.String("error", err.Error()))
		})
		if wErr != nil {
			_ = cfg.Close()
			return nil, wErr
		}
		svc.watcher = w
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		// Point-in-time snapshot guarantees consistent multi-key reads during concurrent reloads.
		snap := cfg.Snapshot()
		settings, err := config.DecodeSnapshot[ServiceSettings](snap, "")
		if err != nil {
			http.Error(w, "decode error", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":        "ok",
			"service":       settings.App.Name,
			"environment":   settings.App.Environment,
			"version":       snap.Version(),
			"http_port":     settings.HTTP.Port,
			"allowed_hosts": settings.HTTP.AllowedHosts,
			"db_max_conns":  settings.Database.MaxConns,
			"reloads":       svc.ReloadCount.Load(),
		})
	})

	mux.HandleFunc("GET /config/redacted", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(cfg.RedactedSnapshot())
	})

	mux.HandleFunc("POST /config/reload", func(w http.ResponseWriter, r *http.Request) {
		if err := cfg.Reload(r.Context()); err != nil {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"reloaded":       false,
				"active_version": cfg.Snapshot().Version(),
				"error":          err.Error(),
			})
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"reloaded":       true,
			"active_version": cfg.Snapshot().Version(),
		})
	})

	svc.Handler = mux
	return svc, nil
}

// Close deterministically stops any active file Watcher and releases Config listeners.
func (s *StandaloneService) Close() error {
	if s == nil || s.Config == nil {
		return nil
	}
	return s.Config.Close()
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	tmpCfg := filepath.Join(os.TempDir(), "rawgo-config-showcase.json")
	if _, err := os.Stat(tmpCfg); errors.Is(err, os.ErrNotExist) {
		_ = os.WriteFile(tmpCfg, []byte(`{
			"app": {"name": "billing-gateway", "env": "development"},
			"http": {"port": 8085, "allowed_hosts": ["localhost", "127.0.0.1"]},
			"database": {"password": "local-dev-db-password", "max_conns": 24},
			"signing_key": "local-dev-signing-secret-key-2026"
		}`), 0o600)
	}

	svc, err := NewStandaloneService(ctx, tmpCfg, os.Args[1:], nil, 500*time.Millisecond, os.Stdout)
	if err != nil {
		fmt.Fprintf(os.Stderr, "startup configuration error: %v\n", err)
		os.Exit(1)
	}
	defer svc.Close()

	addr := fmt.Sprintf("%s:%d", svc.Config.String("http.host", "127.0.0.1"), mustInt(svc.Config, "http.port", 8085))
	srv := &http.Server{
		Addr:         addr,
		Handler:      svc.Handler,
		ReadTimeout:  mustDuration(svc.Config, "http.read_timeout", 5*time.Second),
		WriteTimeout: mustDuration(svc.Config, "http.write_timeout", 10*time.Second),
	}

	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	fmt.Fprintf(os.Stdout, "Standalone config showcase listening on http://%s\n", addr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintf(os.Stderr, "http server error: %v\n", err)
		os.Exit(1)
	}
}

func mustInt(cfg *config.Config, key string, fallback int) int {
	v, err := cfg.Int(key, fallback)
	if err != nil {
		return fallback
	}
	return v
}

func mustDuration(cfg *config.Config, key string, fallback time.Duration) time.Duration {
	d, err := cfg.Duration(key, fallback)
	if err != nil {
		return fallback
	}
	return d
}
