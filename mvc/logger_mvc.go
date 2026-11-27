package mvc

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strings"

	rawlogger "github.com/ericsonweah/rawgo/primitives/logger"
	"github.com/ericsonweah/rawgo/primitives/monitor"
	"github.com/ericsonweah/rawgo/primitives/observe"
)

// configureLoggerIntegration wires github.com/ericsonweah/rawgo/primitives/logger into the MVC App
// using its public API, connecting MVC configuration, secret provenance, metrics,
// health checks, and reusable operations (HTTP/CLI/background jobs).
//
// MVC-specific defaults:
//   - Format: rawlogger.FormatJSON
//   - Level: rawlogger.NewDynamicLevel(rawlogger.LevelInfo) (or LOG_LEVEL from Config)
//   - Redaction: rawlogger.DefaultRedactPolicy() with StructureErrors=true, plus
//     sensitive keys declared in app.Config / app.DotEnv.
//   - Context Extraction: extracts both rawlogger correlation attributes and
//     observe.CorrelationIDFromContext / observe.TraceContextFromContext.
//   - File Rotation: when app.DataDir != "" (and no custom File is provided),
//     manages <DataDir>/logs/app.log with 0600 permissions, 10 MiB MaxBytes,
//     MaxBackups=5, and gzip compression.
func (app *App) configureLoggerIntegration(customCfg *rawlogger.Config) error {
	var cfg rawlogger.Config
	if customCfg != nil {
		cfg = *customCfg
	} else {
		cfg = rawlogger.Config{
			Format:               rawlogger.FormatJSON,
			ExtractContext:       true,
			DedupeAttributes:     true,
			PreventKeyCollisions: true,
			RingCapacity:         512,
		}
	}

	initialLevel := rawlogger.LevelInfo
	if lvlStr := strings.TrimSpace(app.Config.String("LOG_LEVEL", "")); lvlStr != "" {
		if parsed, err := rawlogger.ParseLevel(lvlStr); err == nil {
			initialLevel = parsed
		}
	}
	dynLevel := rawlogger.NewDynamicLevel(initialLevel)
	if cfg.Level == nil {
		cfg.Level = dynLevel
	} else if dl, ok := cfg.Level.(*rawlogger.DynamicLevel); ok {
		dynLevel = dl
	}

	if cfg.Redact == nil && !cfg.DisableRedaction {
		pol := rawlogger.DefaultRedactPolicy()
		pol.StructureErrors = true
		cfg.Redact = &pol
	}

	// Propagate correlation_id and W3C traceparent from observe context keys as well.
	cfg.ContextExtractors = append(cfg.ContextExtractors, func(ctx context.Context) []slog.Attr {
		var attrs []slog.Attr
		if corrID := observe.CorrelationIDFromContext(ctx); corrID != "" {
			attrs = append(attrs, slog.String("correlation_id", corrID))
		}
		if tc, ok := observe.TraceContextFromContext(ctx); ok {
			attrs = append(attrs, slog.String("trace_id", tc.TraceID))
			if tc.SpanID != "" {
				attrs = append(attrs, slog.String("span_id", tc.SpanID))
			}
		}
		return attrs
	})

	if len(cfg.StaticAttrs) == 0 {
		cfg.StaticAttrs = []slog.Attr{
			slog.String("app", app.Config.String("APP_NAME", "RawGo Application")),
			slog.String("env", app.Config.String("APP_ENV", "development")),
		}
	}

	if cfg.Writer == nil {
		if app.logWriter != nil {
			cfg.Writer = app.logWriter
		} else if cfg.File == nil && app.DataDir == "" {
			cfg.Writer = io.Discard
		}
	}

	var rotPath string
	if cfg.File == nil && app.DataDir != "" {
		rotPath = filepath.Join(app.DataDir, "logs", "app.log")
		cfg.File = &rawlogger.RotationConfig{
			Path:       rotPath,
			FileMode:   0o600,
			DirMode:    0o700,
			MaxBytes:   10 * 1024 * 1024,
			MaxBackups: 5,
			Compress:   true,
		}
	} else if cfg.File != nil {
		rotPath = cfg.File.Path
	}

	origOnErr := cfg.OnError
	cfg.OnError = func(op string, err error) {
		if app.Metrics != nil {
			app.Metrics.Counter("rawgo_logger_errors_total").Inc()
		}
		if origOnErr != nil {
			origOnErr(op, err)
		}
	}

	origOnDrop := cfg.OnDrop
	cfg.OnDrop = func(evt rawlogger.DropEvent) {
		if app.Metrics != nil {
			app.Metrics.Counter("rawgo_logger_drops_total").Inc()
		}
		if origOnDrop != nil {
			origOnDrop(evt)
		}
	}

	sl, err := rawlogger.New(cfg)
	if err != nil {
		return err
	}

	app.StructuredLogger = sl
	app.LogLevel = dynLevel
	app.RotatingLogPath = rotPath

	if app.Health != nil {
		app.Health.Register("logger", func(_ context.Context) error {
			if app.StructuredLogger.Health() == rawlogger.HealthUnhealthy {
				return errors.New("structured logger sink is unhealthy")
			}
			return nil
		})
	}
	if app.Monitor != nil {
		app.Monitor.Health.RegisterProbe(monitor.ProbeConfig{
			Name:        "logger",
			Kind:        monitor.ProbeKindReadiness,
			Criticality: monitor.CriticalityDegraded,
			Check: func(_ context.Context) error {
				if app.StructuredLogger.Health() == rawlogger.HealthUnhealthy {
					return errors.New("structured logger sink is unhealthy")
				}
				return nil
			},
		})
	}

	// Register reusable MVC business/operational endpoints for HTTP, CLI, and background jobs.
	app.RegisterOperation("logger.status", func(_ context.Context, a *App, _ map[string]any) (any, error) {
		st := a.StructuredLogger.Stats()
		return map[string]any{
			"level":             rawlogger.FormatLevel(a.LogLevel.Level()),
			"health":            string(st.Health),
			"rotating_log_path": a.RotatingLogPath,
			"stats":             st,
		}, nil
	})

	app.RegisterOperation("logger.recent", func(_ context.Context, a *App, input map[string]any) (any, error) {
		limit := 20
		if v, ok := input["limit"].(int); ok && v > 0 {
			limit = v
		}
		return a.StructuredLogger.RecentEntries(limit), nil
	})

	app.RegisterOperation("logger.set_level", func(_ context.Context, a *App, input map[string]any) (any, error) {
		rawLvl, _ := input["level"].(string)
		lvl, err := rawlogger.ParseLevel(rawLvl)
		if err != nil {
			return nil, err
		}
		a.LogLevel.Set(lvl)
		return map[string]any{
			"level": rawlogger.FormatLevel(a.LogLevel.Level()),
		}, nil
	})

	app.RegisterOperation("logger.flush", func(ctx context.Context, a *App, _ map[string]any) (any, error) {
		if err := a.StructuredLogger.Flush(ctx); err != nil {
			return nil, err
		}
		return map[string]any{"flushed": true}, nil
	})

	app.RegisterOperation("logger.rotate", func(_ context.Context, a *App, _ map[string]any) (any, error) {
		if err := a.StructuredLogger.Rotate(); err != nil {
			return nil, err
		}
		return map[string]any{
			"rotated":   true,
			"rotations": a.StructuredLogger.Stats().Rotations,
		}, nil
	})

	app.RegisterOperation("logger.reopen", func(ctx context.Context, a *App, _ map[string]any) (any, error) {
		if err := a.StructuredLogger.Reopen(ctx); err != nil {
			return nil, err
		}
		return map[string]any{"reopened": true}, nil
	})

	return nil
}

// NewTailSamplingHandler wraps downstream with trace-aware adaptive tail-based sampling (logger v0.2.0).
func (app *App) NewTailSamplingHandler(downstream slog.Handler, cfg rawlogger.TailSamplerConfig) *rawlogger.TailSamplingHandler {
	return rawlogger.NewTailSamplingHandler(downstream, cfg)
}

// NewStructuralPIIRedactor constructs a zero-regex linear-time PII/secret redactor (logger v0.2.0).
func (app *App) NewStructuralPIIRedactor(cfg rawlogger.PIIRedactorConfig) *rawlogger.StructuralPIIRedactor {
	return rawlogger.NewStructuralPIIRedactor(cfg)
}

// NewTamperEvidentAuditLog wraps dst in an HMAC-SHA256 hash-chained tamper-evident writer (logger v0.2.0).
func (app *App) NewTamperEvidentAuditLog(dst io.Writer, secretKey []byte) (*rawlogger.TamperEvidentAuditLog, error) {
	return rawlogger.NewTamperEvidentAuditLog(dst, secretKey)
}
