// Command rawgo-sql provides standalone database connectivity diagnostics and
// safe schema evolution tooling (status, up, down, baseline, resolve-dirty,
// repair-checksum) using github.com/ericsonweah/rawgo/primitives/sql's public API directly,
// with zero dependency on rawgo-console or MVC.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
	_ "github.com/ericsonweah/rawgo/primitives/sql/mysql"
	_ "github.com/ericsonweah/rawgo/primitives/sql/postgres"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(Run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

// Run executes the standalone rawgo-sql CLI and returns a POSIX exit code.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stderr)
		return 2
	}
	switch args[0] {
	case "help", "-h", "--help":
		printUsage(stdout)
		return 0
	case "self-test":
		return rawsql.RunTestSelfCheck(ctx, args[1:], stdout, stderr)
	case "ping":
		return runPing(ctx, args[1:], stdout, stderr)
	case "status", "up", "down", "baseline", "resolve-dirty", "repair-checksum":
		return runMigrate(ctx, args[0], args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "rawgo-sql: unknown subcommand %q\n\n", args[0])
		printUsage(stderr)
		return 2
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, `rawgo-sql — Standalone RawGo SQL Diagnostics & Migration Tool (zero third-party deps)

Usage:
  rawgo-sql <subcommand> [flags]

Subcommands:
  ping              Verify database connectivity, authentication, and TLS
  status            Inspect applied, pending, checksum-drifted, and dirty migrations
  up                Acquire session advisory lock and apply pending migrations
  down              Revert most recent reversible migration(s) (--steps N)
  baseline          Record existing schema through --version without executing DDL (--confirm)
  resolve-dirty     Resolve an inspected interrupted migration (--version V --mark applied|rolled-back --confirm)
  repair-checksum   Update stored SHA-256 checksum for an audited migration (--version V --confirm)`)
}

func openConfiguredDB(dialectName, driverName, dsn string, timeout time.Duration) (*rawsql.DB, error) {
	dialect, err := rawsql.ParseDialect(dialectName)
	if err != nil {
		return nil, err
	}
	if driverName == "" {
		switch dialect.Name() {
		case "mysql":
			driverName = "rawgo-mysql"
		case "mariadb":
			driverName = "rawgo-mariadb"
		case "postgres":
			driverName = "rawgo-pg"
		}
	}
	return rawsql.Open(rawsql.Config{
		Dialect:        dialect,
		DriverName:     driverName,
		DSN:            dsn,
		AcquireTimeout: timeout,
	})
}

func runPing(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ping", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dialectFlag := fs.String("dialect", "mysql", "SQL dialect (mysql, mariadb, postgres)")
	driverFlag := fs.String("driver", "", "Optional database/sql driver override")
	dsnFlag := fs.String("dsn", os.Getenv("RAWGO_SQL_DSN"), "Database connection string (or RAWGO_SQL_DSN)")
	timeoutFlag := fs.Duration("timeout", 10*time.Second, "Operation timeout")
	jsonFlag := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*dsnFlag) == "" {
		fmt.Fprintln(stderr, "rawgo-sql ping: --dsn (or RAWGO_SQL_DSN) is required")
		return 2
	}

	runCtx, cancel := context.WithTimeout(ctx, *timeoutFlag)
	defer cancel()

	db, err := openConfiguredDB(*dialectFlag, *driverFlag, *dsnFlag, *timeoutFlag)
	if err != nil {
		fmt.Fprintf(stderr, "rawgo-sql ping FAILED: %v\n", err)
		return 1
	}
	defer func() { _ = db.Close() }()

	start := time.Now()
	if err := db.Ping(runCtx); err != nil {
		fmt.Fprintf(stderr, "rawgo-sql ping FAILED: %v\n", err)
		return 1
	}
	elapsed := time.Since(start)

	if *jsonFlag {
		_ = json.NewEncoder(stdout).Encode(map[string]any{
			"status":          "ok",
			"dialect":         db.Dialect().Name(),
			"redacted_target": db.RedactedTarget(),
			"latency_ms":      elapsed.Milliseconds(),
		})
		return 0
	}
	fmt.Fprintf(stdout, "OK dialect=%s target=%s latency=%s\n", db.Dialect().Name(), db.RedactedTarget(), elapsed.Round(100*time.Microsecond))
	return 0
}

func runMigrate(ctx context.Context, action string, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet(action, flag.ContinueOnError)
	fs.SetOutput(stderr)
	dialectFlag := fs.String("dialect", "mysql", "SQL dialect (mysql, mariadb, postgres)")
	driverFlag := fs.String("driver", "", "Optional database/sql driver override")
	dsnFlag := fs.String("dsn", os.Getenv("RAWGO_SQL_DSN"), "Database connection string (or RAWGO_SQL_DSN)")
	dirFlag := fs.String("dir", "./migrations", "Directory containing <version>_<name>.up.sql files")
	tableFlag := fs.String("table", "_rawgo_sql_migrations", "Migration history table name")
	lockTimeout := fs.Duration("lock-timeout", 15*time.Second, "Advisory lock wait timeout")
	stepsFlag := fs.Int("steps", 0, "Max migration steps (for up/down)")
	versionFlag := fs.String("version", "", "Target migration version (for baseline/resolve-dirty/repair-checksum)")
	markFlag := fs.String("mark", "", "Resolution state for resolve-dirty: applied or rolled-back")
	noteFlag := fs.String("note", "", "Operator audit note for resolve-dirty")
	allowIrrev := fs.Bool("allow-irreversible", false, "Allow rolling back migrations marked irreversible")
	confirmFlag := fs.Bool("confirm", false, "Explicit confirmation required for baseline, resolve-dirty, and repair-checksum")
	jsonFlag := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*dsnFlag) == "" {
		fmt.Fprintf(stderr, "rawgo-sql %s: --dsn (or RAWGO_SQL_DSN) is required\n", action)
		return 2
	}

	db, err := openConfiguredDB(*dialectFlag, *driverFlag, *dsnFlag, *lockTimeout)
	if err != nil {
		fmt.Fprintf(stderr, "rawgo-sql %s FAILED: %v\n", action, err)
		return 1
	}
	defer func() { _ = db.Close() }()

	migs, err := rawsql.LoadMigrationsFS(os.DirFS(*dirFlag), ".")
	if err != nil {
		fmt.Fprintf(stderr, "rawgo-sql %s FAILED loading migrations from %q: %v\n", action, *dirFlag, err)
		return 1
	}

	migrator, err := rawsql.NewMigrator(db, rawsql.MigratorOptions{
		TableName:   *tableFlag,
		LockTimeout: *lockTimeout,
	})
	if err != nil {
		fmt.Fprintf(stderr, "rawgo-sql %s FAILED: %v\n", action, err)
		return 1
	}
	if err := migrator.Register(migs...); err != nil {
		fmt.Fprintf(stderr, "rawgo-sql %s FAILED registering migrations: %v\n", action, err)
		return 1
	}

	switch action {
	case "status":
		items, err := migrator.Status(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "rawgo-sql status FAILED: %v\n", err)
			return 1
		}
		return renderStatusOutput(stdout, items, *jsonFlag)

	case "up":
		applied, err := migrator.Up(ctx, *stepsFlag)
		if err != nil {
			fmt.Fprintf(stderr, "rawgo-sql up FAILED: %v\n", err)
			return 1
		}
		return renderStatusOutput(stdout, applied, *jsonFlag)

	case "down":
		steps := *stepsFlag
		if steps <= 0 {
			steps = 1
		}
		reverted, err := migrator.Down(ctx, rawsql.DownOptions{
			Steps:             steps,
			AllowIrreversible: *allowIrrev,
		})
		if err != nil {
			fmt.Fprintf(stderr, "rawgo-sql down FAILED: %v\n", err)
			return 1
		}
		return renderStatusOutput(stdout, reverted, *jsonFlag)

	case "baseline":
		n, err := migrator.Baseline(ctx, *versionFlag, *confirmFlag)
		if err != nil {
			fmt.Fprintf(stderr, "rawgo-sql baseline FAILED: %v\n", err)
			return 1
		}
		if *jsonFlag {
			_ = json.NewEncoder(stdout).Encode(map[string]any{"baselined_count": n, "through_version": *versionFlag})
			return 0
		}
		fmt.Fprintf(stdout, "Baselined %d migration(s) through version %s\n", n, *versionFlag)
		return 0

	case "resolve-dirty":
		mark := strings.ToLower(strings.TrimSpace(*markFlag))
		err := migrator.ResolveDirty(ctx, rawsql.DirtyResolution{
			Version:          *versionFlag,
			MarkAsApplied:    mark == "applied",
			MarkAsRolledBack: mark == "rolled-back" || mark == "rolled_back",
			OperatorNote:     *noteFlag,
			Confirm:          *confirmFlag,
		})
		if err != nil {
			fmt.Fprintf(stderr, "rawgo-sql resolve-dirty FAILED: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "Resolved dirty migration %s as %s\n", *versionFlag, mark)
		return 0

	case "repair-checksum":
		if err := migrator.RepairChecksum(ctx, *versionFlag, *confirmFlag); err != nil {
			fmt.Fprintf(stderr, "rawgo-sql repair-checksum FAILED: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "Repaired recorded checksum for migration %s\n", *versionFlag)
		return 0
	}
	return 2
}

func renderStatusOutput(w io.Writer, items []rawsql.MigrationStatus, asJSON bool) int {
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(items)
		return 0
	}
	if len(items) == 0 {
		fmt.Fprintln(w, "No migrations matched.")
		return 0
	}
	for _, st := range items {
		drift := ""
		if st.ChecksumDrift {
			drift = " [CHECKSUM_DRIFT]"
		}
		if st.MissingSource {
			drift += " [MISSING_SOURCE]"
		}
		fmt.Fprintf(w, "%-16s %-16s %s (%d/%d stmts)%s\n",
			st.Version, st.State, st.Name, st.StatementIndex, st.TotalStatements, drift)
	}
	return 0
}
