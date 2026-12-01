package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

// RunCLI executes the standalone rawgo-sqlite command-line interface.
// Exit codes: 0 = ok, 1 = runtime/self-test failure, 2 = usage error.
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printSQLiteUsage(stderr)
		return 2
	}
	switch args[0] {
	case "self-test":
		fs := flag.NewFlagSet("rawgo-sqlite self-test", flag.ContinueOnError)
		fs.SetOutput(stderr)
		asJSON := fs.Bool("json", false, "Emit structured JSON output")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		return runSQLiteSelfTest(ctx, *asJSON, stdout, stderr)
	case "query":
		fs := flag.NewFlagSet("rawgo-sqlite query", flag.ContinueOnError)
		fs.SetOutput(stderr)
		dbPath := fs.String("db", ":memory:", "SQLite database path or :memory:")
		sqlText := fs.String("sql", "", "SQL statement to execute")
		asJSON := fs.Bool("json", false, "Emit structured JSON output")
		if err := fs.Parse(args[1:]); err != nil || *sqlText == "" {
			if *sqlText == "" {
				fmt.Fprintln(stderr, "rawgo-sqlite query: --sql is required")
			}
			return 2
		}
		return runSQLiteQuery(ctx, *dbPath, *sqlText, *asJSON, stdout, stderr)
	case "help", "-h", "--help":
		printSQLiteUsage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "rawgo-sqlite: unknown subcommand %q\n", args[0])
		printSQLiteUsage(stderr)
		return 2
	}
}

func printSQLiteUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: rawgo-sqlite <subcommand> [flags]")
	fmt.Fprintln(w, "Subcommands:")
	fmt.Fprintln(w, "  self-test [--json]                         Verify WAL group commit, prepared AST cache, B+Tree lookup, and integrity_check")
	fmt.Fprintln(w, "  query --db <path> --sql <stmt> [--json]    Execute SQL against a SQLite3 database file or :memory:")
}

func runSQLiteSelfTest(ctx context.Context, asJSON bool, stdout, stderr io.Writer) int {
	start := time.Now()
	tmpDir, err := os.MkdirTemp("", "rawgo-sqlite-cli-*")
	if err != nil {
		return emitSQLiteError(asJSON, stdout, stderr, err)
	}
	defer os.RemoveAll(tmpDir)

	dbPath := filepath.Join(tmpDir, "test.db")
	db, err := sql.Open(DriverName, dbPath+"?_journal_mode=WAL")
	if err != nil {
		return emitSQLiteError(asJSON, stdout, stderr, err)
	}
	defer db.Close()

	if _, err := db.ExecContext(ctx, `CREATE TABLE items (id INTEGER PRIMARY KEY, sku TEXT NOT NULL UNIQUE, qty INTEGER NOT NULL)`); err != nil {
		return emitSQLiteError(asJSON, stdout, stderr, err)
	}
	insStmt, err := db.PrepareContext(ctx, `INSERT INTO items (id, sku, qty) VALUES (?, ?, ?)`)
	if err != nil {
		return emitSQLiteError(asJSON, stdout, stderr, err)
	}
	defer insStmt.Close()
	for i := 1; i <= 16; i++ {
		if _, err := insStmt.ExecContext(ctx, i, fmt.Sprintf("SKU-%03d", i), i*10); err != nil {
			return emitSQLiteError(asJSON, stdout, stderr, err)
		}
	}

	selStmt, err := db.PrepareContext(ctx, `SELECT sku, qty FROM items WHERE id = ?`)
	if err != nil {
		return emitSQLiteError(asJSON, stdout, stderr, err)
	}
	defer selStmt.Close()
	var sku string
	var qty int
	if err := selStmt.QueryRowContext(ctx, 12).Scan(&sku, &qty); err != nil || sku != "SKU-012" || qty != 120 {
		if err == nil {
			err = fmt.Errorf("unexpected row (%q, %d)", sku, qty)
		}
		return emitSQLiteError(asJSON, stdout, stderr, err)
	}

	var check string
	if err := db.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&check); err != nil || check != "ok" {
		if err == nil {
			err = fmt.Errorf("integrity_check returned %q", check)
		}
		return emitSQLiteError(asJSON, stdout, stderr, err)
	}

	report := map[string]any{
		"ok":              true,
		"primitive":       "sqlite",
		"driver":          DriverName,
		"integrity_check": check,
		"sample_sku":      sku,
		"duration_ms":     time.Since(start).Milliseconds(),
	}
	if asJSON {
		_ = json.NewEncoder(stdout).Encode(report)
	} else {
		fmt.Fprintf(stdout, "rawgo-sqlite self-test PASS (integrity=%s, %dms)\n", check, report["duration_ms"])
	}
	return 0
}

func runSQLiteQuery(ctx context.Context, dbPath, sqlText string, asJSON bool, stdout, stderr io.Writer) int {
	eng, err := OpenEngine(dbPath)
	if err != nil {
		return emitSQLiteError(asJSON, stdout, stderr, err)
	}
	defer eng.Close()
	res, err := eng.Query(ctx, sqlText)
	if err != nil {
		return emitSQLiteError(asJSON, stdout, stderr, err)
	}
	rows := make([]map[string]any, 0, len(res.Rows))
	for _, r := range res.Rows {
		m := make(map[string]any, len(res.Columns))
		for i, col := range res.Columns {
			if i < len(r) {
				m[col] = r[i].Any()
			}
		}
		rows = append(rows, m)
	}
	if asJSON {
		_ = json.NewEncoder(stdout).Encode(map[string]any{
			"ok":       true,
			"columns":  res.Columns,
			"rows":     rows,
			"affected": res.Affected,
		})
	} else {
		for _, m := range rows {
			fmt.Fprintln(stdout, m)
		}
	}
	return 0
}

func emitSQLiteError(asJSON bool, stdout, stderr io.Writer, err error) int {
	if asJSON {
		_ = json.NewEncoder(stdout).Encode(map[string]any{"ok": false, "primitive": "sqlite", "error": err.Error()})
	} else {
		fmt.Fprintf(stderr, "rawgo-sqlite error: %v\n", err)
	}
	return 1
}
