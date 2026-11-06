package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	rawsql "rawgo.local/primitives/sql"
)

func TestSQLShowcaseOfflineContracts(t *testing.T) {
	redacted := rawsql.RedactDSN("mysql://app:Showcase%23Pass1@127.0.0.1:3306/showcase")
	if strings.Contains(redacted, "Showcase") {
		t.Fatalf("expected secret redacted, got %q", redacted)
	}
	q, args, err := rawsql.Select("id", "balance").
		From("ledger_accounts").
		WhereEq("id", int64(1)).
		Build(rawsql.MySQL)
	if err != nil || len(args) != 1 || !strings.Contains(q, "`ledger_accounts`") {
		t.Fatalf("unexpected built SQL: %q args=%v err=%v", q, args, err)
	}
}

func TestSQLShowcaseEndToEndScenarios(t *testing.T) {
	srv, err := startEphemeralServer()
	if err != nil {
		t.Skipf("UNVERIFIED: local MySQL/MariaDB server binary unavailable for live showcase test: %v", err)
	}
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	var logs bytes.Buffer
	summary, err := ExecuteAllScenarios(ctx, srv.DSN, srv.Dialect, &logs)
	if err != nil {
		t.Fatalf("ExecuteAllScenarios failed: %v\nlogs:\n%s", err, logs.String())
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
}
