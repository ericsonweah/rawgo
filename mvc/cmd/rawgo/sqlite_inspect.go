package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"rawgo.local/primitives/sqlite"
)

func cmdSQLiteInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("sqlite-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	file := fs.String("file", "", "Path to SQLite3 database file to inspect")
	query := fs.String("query", "", "Optional read-only SQL query to run against --file")
	selfTest := fs.Bool("self-test", false, "Run pure-Go SQLite3 B-Tree, database/sql & /usr/bin/sqlite3 interop self-test")
	asJSON := fs.Bool("json", false, "Emit report as JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	if *selfTest {
		return runSQLiteInspectSelfTest(stdout, stderr, *asJSON)
	}

	if strings.TrimSpace(*file) == "" {
		fmt.Fprintln(stderr, "sqlite-inspect: specify --file <path> or --self-test")
		return 2
	}

	rep, err := sqlite.InspectFile(*file)
	if err != nil {
		fmt.Fprintf(stderr, "sqlite-inspect FAILED: %v\n", err)
		return 1
	}

	var qRes *sqlite.QueryResult
	if strings.TrimSpace(*query) != "" {
		eng, oerr := sqlite.OpenEngine(*file)
		if oerr != nil {
			fmt.Fprintf(stderr, "sqlite-inspect open FAILED: %v\n", oerr)
			return 1
		}
		defer eng.Close()
		qr, qerr := eng.Query(context.Background(), *query)
		if qerr != nil {
			fmt.Fprintf(stderr, "sqlite-inspect query FAILED: %v\n", qerr)
			return 1
		}
		qRes = qr
	}

	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		out := map[string]any{
			"report": rep,
		}
		if qRes != nil {
			out["query_result"] = qRes
		}
		_ = enc.Encode(out)
		return 0
	}

	fmt.Fprintf(stdout, "sqlite-inspect OK: file=%s size=%d pages=%d page_size=%d tables=%d indexes=%d integrity_ok=%v\n",
		rep.Path, rep.FileSizeBytes, rep.PageCount, rep.Header.PageSize, len(rep.Tables), len(rep.Indexes), rep.IntegrityOK)
	return 0
}

func runSQLiteInspectSelfTest(stdout, stderr io.Writer, asJSON bool) int {
	tmpDir, err := os.MkdirTemp("", "rawgo-sqlite-inspect-*")
	if err != nil {
		fmt.Fprintf(stderr, "sqlite-inspect self-test FAILED mkdir: %v\n", err)
		return 1
	}
	defer os.RemoveAll(tmpDir)

	dbPath := filepath.Join(tmpDir, "ledger_check.sqlite")
	sqlDB, err := sqlite.Open(dbPath)
	if err != nil {
		fmt.Fprintf(stderr, "sqlite-inspect self-test Open FAILED: %v\n", err)
		return 1
	}

	ctx := context.Background()
	if _, err := sqlDB.ExecContext(ctx, `
		CREATE TABLE invoices (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			code TEXT NOT NULL UNIQUE,
			amount_cents INTEGER NOT NULL
		);
		CREATE INDEX idx_invoices_amount ON invoices (amount_cents);
	`); err != nil {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test DDL FAILED: %v\n", err)
		return 1
	}

	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test BeginTx FAILED: %v\n", err)
		return 1
	}
	for i := 1; i <= 250; i++ {
		if _, err := tx.ExecContext(ctx, `INSERT INTO invoices (code, amount_cents) VALUES (?, ?)`,
			fmt.Sprintf("INV-%04d", i), i*100); err != nil {
			_ = tx.Rollback()
			_ = sqlDB.Close()
			fmt.Fprintf(stderr, "sqlite-inspect self-test INSERT FAILED: %v\n", err)
			return 1
		}
	}
	if err := tx.Commit(); err != nil {
		_ = sqlDB.Close()
		fmt.Fprintf(stderr, "sqlite-inspect self-test Commit FAILED: %v\n", err)
		return 1
	}
	_ = sqlDB.Close()

	rep, err := sqlite.InspectFile(dbPath)
	if err != nil || !rep.IntegrityOK || len(rep.Tables) == 0 {
		fmt.Fprintf(stderr, "sqlite-inspect self-test InspectFile FAILED: %+v err=%v\n", rep, err)
		return 1
	}

	cliIntegrity := "skipped"
	if bin, berr := exec.LookPath("sqlite3"); berr == nil {
		out, cerr := exec.Command(bin, dbPath, "PRAGMA integrity_check;").CombinedOutput()
		if cerr != nil || strings.TrimSpace(string(out)) != "ok" {
			fmt.Fprintf(stderr, "sqlite-inspect self-test /usr/bin/sqlite3 integrity_check FAILED: %v (%s)\n", cerr, string(out))
			return 1
		}
		cliIntegrity = "ok"
	}

	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"status":           "ok",
			"driver":           sqlite.DriverName,
			"page_count":       rep.PageCount,
			"page_size":        rep.Header.PageSize,
			"tables":           len(rep.Tables),
			"indexes":          len(rep.Indexes),
			"integrity_ok":     rep.IntegrityOK,
			"system_sqlite3":   cliIntegrity,
		})
		return 0
	}
	fmt.Fprintf(stdout, "sqlite-inspect self-test OK: driver=%s pages=%d tables=%d indexes=%d integrity=%v system_sqlite3=%s\n",
		sqlite.DriverName, rep.PageCount, len(rep.Tables), len(rep.Indexes), rep.IntegrityOK, cliIntegrity)
	return 0
}
