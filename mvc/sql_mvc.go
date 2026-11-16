package mvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/console"
	"github.com/ericsonweah/rawgo/primitives/event"
	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
	_ "github.com/ericsonweah/rawgo/primitives/sql/mysql"
	rawpg "github.com/ericsonweah/rawgo/primitives/sql/postgres"
)

// ErrSQLNotConfigured is returned when a rawgo-sql helper is invoked on an MVC App
// that was constructed without Options.SQLConfig or a non-empty SQL_DSN configuration value.
var ErrSQLNotConfigured = errors.New("mvc: rawgo-sql is not configured on this App instance")

// MVC integration-specific defaults for rawgo-sql (recorded explicitly per architecture policy;
// standalone consumers of github.com/ericsonweah/rawgo/primitives/sql control their own Config directly).
const (
	DefaultMVCSQLMaxOpenConns           = 25
	DefaultMVCSQLMaxIdleConns           = 5
	DefaultMVCSQLConnMaxLifetime        = 30 * time.Minute
	DefaultMVCSQLConnMaxIdleTime        = 5 * time.Minute
	DefaultMVCSQLAcquireTimeout         = 5 * time.Second
	DefaultMVCSQLStatementCacheCapacity = 128
	DefaultMVCSQLSlowThreshold          = 250 * time.Millisecond
)

func resolveDialectByName(raw string, driverName string) (rawsql.Dialect, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "mysql":
		return rawsql.MySQL, nil
	case "mariadb":
		return rawsql.MariaDB, nil
	case "postgres", "postgresql", "pg":
		return rawsql.Postgres, nil
	case "sqlite", "sqlite3":
		return SQLiteDialect, nil
	case "":
		drv := strings.ToLower(strings.TrimSpace(driverName))
		switch {
		case strings.Contains(drv, "maria"):
			return rawsql.MariaDB, nil
		case strings.Contains(drv, "mysql"):
			return rawsql.MySQL, nil
		case strings.Contains(drv, "pg") || strings.Contains(drv, "postgres"):
			return rawsql.Postgres, nil
		case strings.Contains(drv, "sqlite"):
			return SQLiteDialect, nil
		default:
			return nil, fmt.Errorf("mvc: SQL_DIALECT is required when driver %q does not imply mysql, mariadb, postgres, or sqlite", driverName)
		}
	default:
		return nil, fmt.Errorf("mvc: unsupported SQL_DIALECT %q (expected mysql, mariadb, postgres, or sqlite)", raw)
	}
}

func (app *App) configureSQLIntegration(explicit *rawsql.Config) error {
	var cfg rawsql.Config
	if explicit != nil {
		cfg = *explicit
	} else {
		dsn := strings.TrimSpace(app.Config.String("SQL_DSN", ""))
		if dsn == "" {
			// Register console commands even when SQL is unconfigured so `help` documents them
			// and invoking them returns a clear ErrSQLNotConfigured message.
			return app.registerSQLConsoleCommands()
		}
		drv := strings.TrimSpace(app.Config.String("SQL_DRIVER", ""))
		if drv == "" {
			lowerDSN := strings.ToLower(dsn)
			switch {
			case strings.HasPrefix(lowerDSN, "postgres://"), strings.HasPrefix(lowerDSN, "postgresql://"):
				drv = "rawgo-pg"
			case lowerDSN == ":memory:", strings.HasSuffix(lowerDSN, ".sqlite"), strings.HasSuffix(lowerDSN, ".sqlite3"), strings.HasSuffix(lowerDSN, ".db"):
				drv = "rawgo-sqlite"
			default:
				drv = "rawgo-mysql"
			}
		}
		dialect, err := resolveDialectByName(app.Config.String("SQL_DIALECT", ""), drv)
		if err != nil {
			return err
		}
		cfg = rawsql.Config{
			DriverName: drv,
			DSN:        dsn,
			Dialect:    dialect,
		}
	}

	// Apply explicit MVC defaults when fields are left at zero (unless DisableDefaultPoolBounds is set).
	if !cfg.DisableDefaultPoolBounds {
		if cfg.MaxOpenConns == 0 {
			cfg.MaxOpenConns = DefaultMVCSQLMaxOpenConns
		}
		if cfg.MaxIdleConns == 0 {
			cfg.MaxIdleConns = DefaultMVCSQLMaxIdleConns
		}
		if cfg.ConnMaxLifetime == 0 {
			cfg.ConnMaxLifetime = DefaultMVCSQLConnMaxLifetime
		}
		if cfg.ConnMaxIdleTime == 0 {
			cfg.ConnMaxIdleTime = DefaultMVCSQLConnMaxIdleTime
		}
	}
	if cfg.AcquireTimeout == 0 {
		cfg.AcquireTimeout = DefaultMVCSQLAcquireTimeout
	}
	if cfg.StatementCacheCapacity == 0 {
		cfg.StatementCacheCapacity = DefaultMVCSQLStatementCacheCapacity
	}
	if cfg.SlowOperationThreshold == 0 {
		cfg.SlowOperationThreshold = DefaultMVCSQLSlowThreshold
	}

	userObs := cfg.Observer
	cfg.Observer = rawsql.ObserverFuncs{
		OperationFunc: func(ev rawsql.OperationEvent) {
			if userObs != nil {
				userObs.OnOperation(ev)
			}
			app.Metrics.Counter("rawgo_sql_operations_total").Inc()
			if ev.Slow {
				app.Metrics.Counter("rawgo_sql_slow_operations_total").Inc()
			}
			if ev.Err != nil {
				app.Metrics.Counter("rawgo_sql_operation_errors_total").Inc()
			}
			meta := map[string]any{
				"operation":       string(ev.Operation),
				"dialect":         ev.Dialect,
				"redacted_target": ev.RedactedTarget,
				"duration_ms":     float64(ev.Duration.Microseconds()) / 1000.0,
				"slow":            ev.Slow,
				"arg_count":       ev.ArgCount,
				"rows_affected":   ev.RowsAffected,
				"canceled":        ev.Canceled,
				"uncertain":       ev.Uncertain,
			}
			if ev.Err != nil {
				meta["error_kind"] = string(ev.ErrorKind)
				meta["error"] = rawsql.SanitizeText(ev.Err.Error())
			}
			_ = app.Events.Publish(context.Background(), event.Event{
				Name:     "sql.operation",
				Source:   "sql",
				Payload:  meta,
				Metadata: meta,
			})
		},
		MigrationFunc: func(ev rawsql.MigrationEvent) {
			if userObs != nil {
				userObs.OnMigration(ev)
			}
			app.Metrics.Counter("rawgo_sql_migrations_total").Inc()
			meta := map[string]any{
				"action":          ev.Action,
				"version":         ev.Version,
				"name":            ev.Name,
				"statement_index": ev.StatementIndex,
				"total_stmts":     ev.TotalStmts,
				"duration_ms":     float64(ev.Duration.Microseconds()) / 1000.0,
			}
			if ev.Err != nil {
				meta["error"] = rawsql.SanitizeText(ev.Err.Error())
			}
			_ = app.Events.Publish(context.Background(), event.Event{
				Name:     "sql.migration",
				Source:   "sql",
				Payload:  meta,
				Metadata: meta,
			})
		},
	}

	sqlHandle, err := rawsql.Open(cfg)
	if err != nil {
		return err
	}
	migrator, err := rawsql.NewMigrator(sqlHandle)
	if err != nil {
		_ = sqlHandle.Close()
		return err
	}

	app.SQL = sqlHandle
	app.SQLMigrator = migrator
	app.Health.Register("sql", func(ctx context.Context) error {
		return app.SQL.Ping(ctx)
	})
	return app.registerSQLConsoleCommands()
}

func (app *App) registerSQLConsoleCommands() error {
	if app.Console == nil {
		return nil
	}

	sqlCmd := console.NewCommand("sql", "Manage rawgo-sql persistence and schema evolution")
	migCmd := console.NewCommand("migrate", "Inspect and execute rawgo-sql database migrations")

	statusCmd := console.NewCommand("status", "Inspect applied, pending, checksum-drifted, and dirty rawgo-sql migrations")
	statusCmd.Handler = func(c *console.CommandContext) error {
		if app.SQLMigrator == nil {
			return ErrSQLNotConfigured
		}
		statuses, err := app.SQLMigrator.Status(c.Context())
		if err != nil {
			return err
		}
		return c.Render(statuses, func(w io.Writer) error {
			enc := json.NewEncoder(w)
			enc.SetIndent("", "  ")
			return enc.Encode(statuses)
		})
	}

	upCmd := console.NewCommand("up", "Apply pending rawgo-sql migrations under a session-pinned advisory lock")
	upCmd.AddFlag(console.FlagSpec{
		Name:        "steps",
		Type:        console.TypeInt,
		Default:     "0",
		Description: "Maximum number of pending migrations to apply (0 = all)",
	})
	upCmd.Handler = func(c *console.CommandContext) error {
		if app.SQLMigrator == nil {
			return ErrSQLNotConfigured
		}
		steps := c.Int("steps")
		applied, err := app.SQLMigrator.Up(c.Context(), steps)
		if err != nil {
			return err
		}
		return c.Render(applied, func(w io.Writer) error {
			_, wErr := fmt.Fprintf(w, "applied %d migration(s)\n", len(applied))
			return wErr
		})
	}

	downCmd := console.NewCommand("down", "Roll back the most recent reversible rawgo-sql migration(s)")
	downCmd.AddFlag(console.FlagSpec{
		Name:        "steps",
		Type:        console.TypeInt,
		Default:     "1",
		Description: "Number of applied migrations to revert",
	})
	downCmd.AddFlag(console.FlagSpec{
		Name:        "allow-irreversible",
		Type:        console.TypeBool,
		Description: "Allow rolling back migrations marked Irreversible when DownSQL is provided",
	})
	downCmd.Handler = func(c *console.CommandContext) error {
		if app.SQLMigrator == nil {
			return ErrSQLNotConfigured
		}
		reverted, err := app.SQLMigrator.Down(c.Context(), rawsql.DownOptions{
			Steps:             c.Int("steps"),
			AllowIrreversible: c.Bool("allow-irreversible"),
		})
		if err != nil {
			return err
		}
		return c.Render(reverted, func(w io.Writer) error {
			_, wErr := fmt.Fprintf(w, "reverted %d migration(s)\n", len(reverted))
			return wErr
		})
	}

	migCmd.AddCommand(statusCmd, upCmd, downCmd)
	sqlCmd.AddCommand(migCmd)
	return app.RegisterConsoleCommand(sqlCmd)
}

// RegisterSQLMigrations registers versioned SQL migrations on app.SQLMigrator.
// Consistent with rawgo-sql safety rules, registering migrations never executes them implicitly
// on import or startup; execute them explicitly via app.SQLMigrator.Up(ctx) or `sql:migrate:up`.
func (app *App) RegisterSQLMigrations(migrations ...rawsql.Migration) error {
	if app == nil || app.SQLMigrator == nil {
		return ErrSQLNotConfigured
	}
	return app.SQLMigrator.Register(migrations...)
}

// WithSQLTransaction executes fn inside a scoped rawgo-sql transaction on app.SQL.
func WithSQLTransaction[T any](
	ctx context.Context,
	app *App,
	opts rawsql.TxOptions,
	fn func(tx *rawsql.Tx) (T, error),
) (T, error) {
	var zero T
	if app == nil || app.SQL == nil {
		return zero, ErrSQLNotConfigured
	}
	return rawsql.WithTxValue(ctx, app.SQL, opts, fn)
}

// WithSQLTransactionEvents executes fn inside a scoped rawgo-sql transaction and publishes
// queued domain events to app.Events strictly after a confirmed transaction commit.
// If fn returns an error, panics, or Commit returns an error (including ErrUncertainCommit),
// queued events are discarded rather than emitted prematurely.
func WithSQLTransactionEvents[T any](
	ctx context.Context,
	app *App,
	opts rawsql.TxOptions,
	fn func(tx *rawsql.Tx, publishAfterCommit func(event.Event)) (T, error),
) (T, error) {
	var zero T
	if app == nil || app.SQL == nil {
		return zero, ErrSQLNotConfigured
	}
	var pending []event.Event
	res, err := rawsql.WithTxValue(ctx, app.SQL, opts, func(tx *rawsql.Tx) (T, error) {
		var attemptEvents []event.Event
		out, fnErr := fn(tx, func(ev event.Event) {
			attemptEvents = append(attemptEvents, ev)
		})
		if fnErr != nil {
			return zero, fnErr
		}
		pending = attemptEvents
		return out, nil
	})
	if err != nil {
		return zero, err
	}
	for _, ev := range pending {
		_ = app.Events.Publish(ctx, ev)
	}
	return res, nil
}

// WithSQLRetryTransactionEvents executes fn via rawsql.WithRetryTx on app.SQL, resetting
// queued publishAfterCommit events at the start of every deadlock/serialization retry attempt
// and publishing them strictly once after a confirmed transaction commit.
func WithSQLRetryTransactionEvents[T any](
	ctx context.Context,
	app *App,
	policy rawsql.RetryPolicy,
	opts rawsql.TxOptions,
	fn func(tx *rawsql.Tx, publishAfterCommit func(event.Event)) (T, error),
) (T, error) {
	var zero T
	if app == nil || app.SQL == nil {
		return zero, ErrSQLNotConfigured
	}
	var committedEvents []event.Event
	res, err := rawsql.WithRetryTx(ctx, app.SQL, policy, opts, func(tx *rawsql.Tx) (T, error) {
		var attemptEvents []event.Event
		out, fnErr := fn(tx, func(ev event.Event) {
			attemptEvents = append(attemptEvents, ev)
		})
		if fnErr != nil {
			return zero, fnErr
		}
		committedEvents = attemptEvents
		return out, nil
	})
	if err != nil {
		return zero, err
	}
	for _, ev := range committedEvents {
		_ = app.Events.Publish(ctx, ev)
	}
	return res, nil
}

// SQLModel starts a typed rawgo-sql ORM ModelQuery[T] bound to app.SQL through its public API.
func SQLModel[T any](app *App, opts ...rawsql.ModelOption) (*rawsql.ModelQuery[T], error) {
	if app == nil || app.SQL == nil {
		return nil, ErrSQLNotConfigured
	}
	return rawsql.Model[T](app.SQL, opts...), nil
}

// MustSQLModel starts a typed rawgo-sql ORM ModelQuery[T] bound to app.SQL.
// If app or app.SQL is nil, the returned ModelQuery reports a configuration error on execution.
func MustSQLModel[T any](app *App, opts ...rawsql.ModelOption) *rawsql.ModelQuery[T] {
	if app == nil || app.SQL == nil {
		return rawsql.Model[T](nil, opts...)
	}
	return rawsql.Model[T](app.SQL, opts...)
}

// SQLModelTx starts a typed rawgo-sql ORM ModelQuery[T] bound to an active *rawsql.Tx.
func SQLModelTx[T any](tx *rawsql.Tx, opts ...rawsql.ModelOption) *rawsql.ModelQuery[T] {
	return rawsql.Model[T](tx, opts...)
}

// SQLModelForTenant starts a tenant-scoped rawgo-sql ORM ModelQuery[T] bound to app.SQL.
func SQLModelForTenant[T any](app *App, tenantID any, opts ...rawsql.ModelOption) *rawsql.ModelQuery[T] {
	return MustSQLModel[T](app, opts...).ForTenant(tenantID)
}

// ObserveSQLModel registers a typed rawsql.ModelObserver[T] on app.SQL without mutating global package state.
func ObserveSQLModel[T any](app *App, obs rawsql.ModelObserver[T]) error {
	if app == nil || app.SQL == nil {
		return ErrSQLNotConfigured
	}
	rawsql.RegisterModelObserver[T](app.SQL, obs)
	return nil
}

// NewSQLReplicaRouter constructs a causal Read-Your-Writes *rawsql.ReplicaRouter wrapping Primary
// (defaulting to app.SQL when cfg.Primary is nil) and 1..N read-replica pools through rawgo-sql's public API.
func (app *App) NewSQLReplicaRouter(cfg rawsql.ReplicaRouterConfig) (*rawsql.ReplicaRouter, error) {
	if cfg.Primary == nil && app != nil {
		cfg.Primary = app.SQL
	}
	if cfg.Primary == nil {
		return nil, ErrSQLNotConfigured
	}
	return rawsql.NewReplicaRouter(cfg)
}

// DialPGPipeline opens a dedicated PostgreSQL 14+ Wire Protocol v3 Extended-Query Pipeline connection.
func (app *App) DialPGPipeline(ctx context.Context, dsn string) (*rawpg.Pipeline, error) {
	return rawpg.DialPipeline(ctx, dsn)
}

// ExecutePGPipeline queues and executes a PostgreSQL v3 Extended-Query Pipeline batch in a single Sync round-trip.
func (app *App) ExecutePGPipeline(ctx context.Context, dbOrConn any, build func(p *rawpg.Pipeline)) ([]rawpg.PipelineResult, error) {
	if dbOrConn == nil && app != nil {
		dbOrConn = app.SQL
	}
	return rawpg.ExecutePipeline(ctx, dbOrConn, build)
}

// NewPGOutputStreamDecoder constructs a stateful PostgreSQL logical replication pgoutput v1/v2 stream decoder.
func (app *App) NewPGOutputStreamDecoder(cfg rawpg.PGOutputDecoderConfig) *rawpg.PGOutputStreamDecoder {
	return rawpg.NewPGOutputStreamDecoder(cfg)
}


