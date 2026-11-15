package standalone

import (
	"bufio"
	"context"
	"encoding/json"
	"go/parser"
	"go/token"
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

func TestStandaloneZeroMVCImportsAST(t *testing.T) {
	fset := token.NewFileSet()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
			continue
		}
		f, err := parser.ParseFile(fset, entry.Name(), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("ParseFile(%s): %v", entry.Name(), err)
		}
		for _, imp := range f.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			if p == "github.com/ericsonweah/rawgo/mvc" || strings.HasPrefix(p, "github.com/ericsonweah/rawgo/mvc/") {
				t.Fatalf("forbidden mvc import %q in standalone/%s", p, entry.Name())
			}
		}
	}
}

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

func TestStandaloneTreasuryV160Pillar1IntradaySQLiteVecFROSTAndMPC(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	tmpDir := t.TempDir()
	bookA, err := BuildDeterministicTreasuryBook(ctx, filepath.Join(tmpDir, "book_a.sqlite"))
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

	// Bit-exact deterministic JSON parity across two independent builds (even with crypto/rand FROST + SPDZ + PSI!).
	pilJSONA, err := json.Marshal(Pillar1AndIntradayPayload(bookA))
	if err != nil {
		t.Fatalf("json.Marshal(Pillar1AndIntradayPayload A): %v", err)
	}
	pilJSONB, err := json.Marshal(Pillar1AndIntradayPayload(bookB))
	if err != nil {
		t.Fatalf("json.Marshal(Pillar1AndIntradayPayload B): %v", err)
	}
	if string(pilJSONA) != string(pilJSONB) {
		t.Fatalf("Pillar1AndIntradayPayload not deterministic:\nA=%s\nB=%s", string(pilJSONA), string(pilJSONB))
	}

	if bookA.Pillar1Capital == nil ||
		bookA.DRCCapitalChargeMinor <= 0 ||
		bookA.RRAOCapitalChargeMinor != 115_000_00 ||
		bookA.TotalPillar1CapitalMinor != bookA.Pillar1Capital.SBMCapitalMinor+bookA.DRCCapitalChargeMinor+bookA.RRAOCapitalChargeMinor {
		t.Fatalf("unexpected Pillar-1 capital report: %+v", bookA.Pillar1Capital)
	}
	if bookA.IntradayLiquidityLadder == nil ||
		bookA.ClosingAvailableMinor != 21_800_000_00 ||
		bookA.PeakIntradayUsageMinor != 10_700_000_00 ||
		bookA.MaxNetNegativeCumulativeMinor != -10_700_000_00 {
		t.Fatalf("unexpected BCBS 248 intraday ladder: close=%d peak=%d minCum=%d",
			bookA.ClosingAvailableMinor, bookA.PeakIntradayUsageMinor, bookA.MaxNetNegativeCumulativeMinor)
	}
	if !bookA.VectorizedSQLParityOK ||
		bookA.VectorizedGroupByRowCount != 3 ||
		bookA.VectorizedHashJoinRowCount != 63 ||
		bookA.WindowExcludePeerSumBps != 86 ||
		!strings.Contains(bookA.RowValueSeekExplainStep, "idx_fx_deals_status_corridor") ||
		bookA.RowValueSeekDealCount != 3 {
		t.Fatalf("unexpected SQLite v0.13.0 metrics: parity=%t grp=%d join=%d win=%d step=%q count=%d",
			bookA.VectorizedSQLParityOK, bookA.VectorizedGroupByRowCount, bookA.VectorizedHashJoinRowCount,
			bookA.WindowExcludePeerSumBps, bookA.RowValueSeekExplainStep, bookA.RowValueSeekDealCount)
	}
	if !bookA.FROSTCustodianQuorumOK || !bookA.FROSTShareRefreshOK ||
		!bookA.SPDZMACVerifiedOK || bookA.SPDZGrossExposureMinor != 2_500_000_00 || bookA.SPDZHHIBps != 3728 ||
		bookA.PSIMatchedUETRCount != 3 || len(bookA.PSIMatchedUETRs) != 3 {
		t.Fatalf("unexpected FROST / SPDZ / ECDH-PSI state: frost=%t/%t spdz=%t/%d/%d psi=%d",
			bookA.FROSTCustodianQuorumOK, bookA.FROSTShareRefreshOK,
			bookA.SPDZMACVerifiedOK, bookA.SPDZGrossExposureMinor, bookA.SPDZHHIBps, bookA.PSIMatchedUETRCount)
	}

	resp, err := http.Get("http://" + srv.Addr() + "/treasury/pillar1-and-intraday")
	if err != nil {
		t.Fatalf("GET /treasury/pillar1-and-intraday: %v", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"frost_custodian_quorum_ok":true`) || !strings.Contains(string(raw), `"spdz_mac_verified_ok":true`) {
		t.Fatalf("unexpected /treasury/pillar1-and-intraday: %d %s", resp.StatusCode, string(raw))
	}

	wsCli, err := unified.DialWS(ctx, "ws://"+srv.Addr()+"/ws", unified.DefaultWSClientConfig())
	if err != nil {
		t.Fatalf("DialWS: %v", err)
	}
	wsOut, err := wsCli.Call(ctx, "treasury.pillar1_intraday", map[string]any{"probe": "v160"})
	_ = wsCli.Close(unified.CloseNormalClosure, "done")
	wsJSON, _ := json.Marshal(wsOut)
	if err != nil || !strings.Contains(string(wsJSON), `"psi_matched_uetr_count":3`) {
		t.Fatalf("WS treasury.pillar1_intraday failed: err=%v out=%s", err, string(wsJSON))
	}

	conn, err := net.DialTimeout("tcp", srv.Addr(), 3*time.Second)
	if err != nil {
		t.Fatalf("Dial TCP: %v", err)
	}
	_, _ = conn.Write([]byte("FXTK PIL1\n"))
	line, err := bufio.NewReader(conn).ReadString('\n')
	_ = conn.Close()
	if err != nil || !strings.Contains(line, `"wire_magic":"FXTK"`) || !strings.Contains(line, `"frost_custodian_quorum_ok":true`) || !strings.Contains(line, `"psi_matched_uetr_count":3`) {
		t.Fatalf("FXTK PIL1 failed: err=%v line=%q", err, line)
	}
}
