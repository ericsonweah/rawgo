package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
)

func TestSQLShowcaseOfflineContracts(t *testing.T) {
	redactedMySQL := rawsql.RedactDSN("mysql://app:Showcase%23Pass1@127.0.0.1:3306/showcase")
	if strings.Contains(redactedMySQL, "Showcase") {
		t.Fatalf("expected MySQL secret redacted, got %q", redactedMySQL)
	}
	redactedPG := rawsql.RedactDSN("postgres://app:Showcase%23PGv3!Pass1@127.0.0.1:5432/showcase?sslmode=verify-full&channel_binding=require")
	if strings.Contains(redactedPG, "Showcase") || strings.Contains(redactedPG, "Pass1") {
		t.Fatalf("expected PostgreSQL secret redacted, got %q", redactedPG)
	}

	qMySQL, argsMySQL, err := rawsql.Select("id", "balance").
		From("ledger_accounts").
		WhereEq("id", int64(1)).
		Build(rawsql.MySQL)
	if err != nil || len(argsMySQL) != 1 || !strings.Contains(qMySQL, "`ledger_accounts`") {
		t.Fatalf("unexpected MySQL SQL: %q args=%v err=%v", qMySQL, argsMySQL, err)
	}

	qPG, argsPG, err := rawsql.Select("id", "balance").
		From("ledger_accounts").
		WhereEq("id", int64(1)).
		Build(rawsql.Postgres)
	if err != nil || len(argsPG) != 1 || !strings.Contains(qPG, `"ledger_accounts"`) || !strings.Contains(qPG, "$1") {
		t.Fatalf("unexpected PostgreSQL SQL: %q args=%v err=%v", qPG, argsPG, err)
	}
}

func TestSQLShowcaseEndToEndScenarios(t *testing.T) {
	srv, err := startEphemeralServer()
	if err != nil {
		t.Skipf("UNVERIFIED: local database server binary unavailable for live showcase test: %v", err)
	}
	t.Cleanup(srv.Close)

	assertShowcaseSummary(t, srv)
}

func TestSQLShowcasePostgresEndToEndScenarios(t *testing.T) {
	srv, err := startEphemeralPostgres()
	if err != nil {
		t.Skipf("UNVERIFIED: local PostgreSQL server binary unavailable for live showcase test: %v", err)
	}
	t.Cleanup(srv.Close)

	summary := assertShowcaseSummary(t, srv)
	if !summary.PostgresListenNotifyVerified {
		t.Fatalf("expected PostgreSQL LISTEN/NOTIFY pub/sub verification")
	}
	if !summary.PostgresCopyVerified {
		t.Fatalf("expected PostgreSQL binary COPY OUT / DecodeBinaryCopyRows verification")
	}
}

func assertShowcaseSummary(t *testing.T, srv *ephemeralServer) ShowcaseSummary {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	var logs bytes.Buffer
	summary, err := ExecuteAllScenarios(ctx, srv.DSN, srv.Dialect, &logs)
	if err != nil {
		t.Fatalf("ExecuteAllScenarios (%s) failed: %v\nlogs:\n%s", srv.Dialect.Name(), err, logs.String())
	}

	if summary.DirectDriverComputedSum != 42 {
		t.Fatalf("expected direct driver 19+23=42, got %d", summary.DirectDriverComputedSum)
	}
	if !summary.BorrowedHandlePreservedDB {
		t.Fatalf("expected borrowed handle Close() to preserve caller-owned *sql.DB")
	}
	// Initial: Acct1 = 1000.0000, Acct2 = 250.5000
	// HTTP:   -100.2500 -> +100.2500  (899.7500, 350.7500)
	// CLI:     -49.7500 ->  +49.7500  (850.0000, 400.5000)
	// Worker:  +25.0000 <-  -25.0000  (875.0000, 375.5000)
	if summary.FinalAccount1Balance != "875.0000" || summary.FinalAccount2Balance != "375.5000" {
		t.Fatalf("unexpected final ledger balances: Acct1=%s Acct2=%s",
			summary.FinalAccount1Balance, summary.FinalAccount2Balance)
	}
	if summary.AppliedMigrations != 2 {
		t.Fatalf("expected 2 applied migrations, got %d", summary.AppliedMigrations)
	}
	if !summary.DirtyRecoveryVerified {
		t.Fatalf("expected dirty migration recovery verification")
	}
	if summary.StreamedAccountCount != 2 {
		t.Fatalf("expected 2 streamed accounts, got %d", summary.StreamedAccountCount)
	}
	if !summary.QueryCancellationVerified {
		t.Fatalf("expected out-of-band query cancellation verification")
	}
	return summary
}
