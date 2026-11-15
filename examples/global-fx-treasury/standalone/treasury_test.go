package standalone

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/unified"
	"github.com/ericsonweah/rawgo/primitives/zkp"
)

func TestStandaloneTreasuryV150IsolationFRTBPacs004SQLiteStrictAndZKPSolvency(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	tmpDir := t.TempDir()
	dbA := filepath.Join(tmpDir, "book_a.sqlite")

	bookA, err := BuildDeterministicTreasuryBook(ctx, dbA)
	if err != nil {
		t.Fatalf("BuildDeterministicTreasuryBook(A): %v", err)
	}

	srv, err := NewTreasuryServer(ctx, "127.0.0.1:0", filepath.Join(tmpDir, "srv"), filepath.Join("..", "resources", "views"))
	if err != nil {
		t.Fatalf("NewTreasuryServer: %v", err)
	}
	if err := srv.Start(ctx); err != nil {
		t.Fatalf("srv.Start: %v", err)
	}
	defer func() { _ = srv.Shutdown(context.Background()) }()
	bookB := srv.Book

	// Deterministic JSON parity across independent builds (Pedersen blindings excluded via json:"-").
	frtbJSONA, err := json.Marshal(FRTBAndReturnsPayload(bookA))
	if err != nil {
		t.Fatalf("json.Marshal(FRTBAndReturnsPayload A): %v", err)
	}
	frtbJSONB, err := json.Marshal(FRTBAndReturnsPayload(bookB))
	if err != nil {
		t.Fatalf("json.Marshal(FRTBAndReturnsPayload B): %v", err)
	}
	if string(frtbJSONA) != string(frtbJSONB) {
		t.Fatalf("FRTBAndReturnsPayload not deterministic:\nA=%s\nB=%s", string(frtbJSONA), string(frtbJSONB))
	}

	if !bookA.Snapshot.AllTrialBalancesOK || !bookA.PaymentReturnPacs004.TrialBalanceOK {
		t.Fatalf("expected all trial balances OK after pacs.004.001.09 return")
	}
	if bookA.FRTBEvaluation == nil || bookA.FRTBEvaluation.Capital.PrecisionDigits != 30 || bookA.FRTBEvaluation.Capital.TotalCapitalMinor <= 0 {
		t.Fatalf("unexpected FRTB evaluation: %+v", bookA.FRTBEvaluation)
	}
	if parsed, pErr := ledger.ParseISO20022Pacs004([]byte(bookA.Pacs004XML)); pErr != nil || len(parsed.Transactions) != 1 || parsed.Transactions[0].ReturnID != "RET-PACS004-GBP-2026-01" {
		t.Fatalf("ParseISO20022Pacs004 failed: parsed=%+v err=%v", parsed, pErr)
	}
	if !strings.Contains(bookA.StrictExprIndexStep, "idx_strict_spread_corridor_expr") ||
		math.Abs(bookA.SpreadP95Bps-3.94) > 1e-9 ||
		math.Abs(bookA.SpreadMedianBps-2.0) > 1e-9 ||
		bookA.SpreadModeCorridor != "EUR/USD" {
		t.Fatalf("unexpected SQLite v0.12.0 STRICT/ExprIdx/Percentiles metrics: step=%q p95=%v med=%v mode=%q",
			bookA.StrictExprIndexStep, bookA.SpreadP95Bps, bookA.SpreadMedianBps, bookA.SpreadModeCorridor)
	}
	if err := zkp.VerifyConfidentialSolvency(bookA.SolvencyProof); err != nil {
		t.Fatalf("VerifyConfidentialSolvency: %v", err)
	}
	for i, op := range bookA.SolvencyOpenings {
		if err := zkp.VerifyCustomerLiabilityInclusion(bookA.SolvencyProof.LiabilityMerkleRoot, op); err != nil {
			t.Fatalf("VerifyCustomerLiabilityInclusion[%d]: %v", i, err)
		}
	}

	if _, statErr := os.Stat("/usr/bin/sqlite3"); statErr == nil {
		out, cmdErr := exec.Command("/usr/bin/sqlite3", dbA, "PRAGMA integrity_check;").CombinedOutput()
		if cmdErr != nil || strings.TrimSpace(string(out)) != "ok" {
			t.Fatalf("/usr/bin/sqlite3 PRAGMA integrity_check failed: err=%v out=%q", cmdErr, string(out))
		}
	}

	resp, err := http.Get("http://" + srv.Addr() + "/treasury/frtb-and-returns")
	if err != nil {
		t.Fatalf("GET /treasury/frtb-and-returns: %v", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"solvency_proof_verified":true`) {
		t.Fatalf("unexpected /treasury/frtb-and-returns: %d %s", resp.StatusCode, string(raw))
	}

	wsCli, err := unified.DialWS(ctx, "ws://"+srv.Addr()+"/ws", unified.DefaultWSClientConfig())
	if err != nil {
		t.Fatalf("DialWS: %v", err)
	}
	wsOut, err := wsCli.Call(ctx, "treasury.frtb_returns", map[string]any{"probe": "standalone"})
	_ = wsCli.Close(unified.CloseNormalClosure, "done")
	wsJSON, _ := json.Marshal(wsOut)
	if err != nil || !strings.Contains(string(wsJSON), `"solvency_proof_verified":true`) {
		t.Fatalf("WS treasury.frtb_returns failed: err=%v out=%s", err, string(wsJSON))
	}

	conn, err := net.DialTimeout("tcp", srv.Addr(), 3*time.Second)
	if err != nil {
		t.Fatalf("Dial TCP: %v", err)
	}
	_, _ = conn.Write([]byte("FXTK FRTB\n"))
	line, err := bufio.NewReader(conn).ReadString('\n')
	_ = conn.Close()
	if err != nil || !strings.Contains(line, `"wire_magic":"FXTK"`) || !strings.Contains(line, `"frtb_binding_scenario"`) || !strings.Contains(line, `"pacs004_trial_balance_ok":true`) {
		t.Fatalf("FXTK FRTB failed: err=%v line=%q", err, line)
	}
}
