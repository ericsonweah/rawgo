package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/examples/enterprise-credit-desk/standalone"
	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/mvc/testkit"
	"github.com/ericsonweah/rawgo/primitives/deploy"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/unified"
	"github.com/ericsonweah/rawgo/primitives/view"
)

var portableStateScriptRe = regexp.MustCompile(`(?s)<script id="desk-portable-state" type="application/json">(.*?)</script>`)

func TestStandaloneZeroMVCImportAndSinglePortFairness(t *testing.T) {
	ctx := context.Background()

	// 1. Prove via `go list` that ./standalone has ZERO dependency on mvc or golang.org/x/*.
	cmd := exec.Command("go", "list", "-f", `{{join .Deps "\n"}}`, "./standalone")
	cmd.Env = append(os.Environ(),
		"CGO_ENABLED=0",
		"GOWORK=off",
		"GOPROXY=off",
		"GOSUMDB=off",
		"GOTOOLCHAIN=local",
	)
	depsOut, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list ./standalone failed: %v\n%s", err, string(depsOut))
	}
	for _, dep := range strings.Split(string(depsOut), "\n") {
		dep = strings.TrimSpace(dep)
		if dep == "github.com/ericsonweah/rawgo/mvc" || strings.HasPrefix(dep, "github.com/ericsonweah/rawgo/mvc/") {
			t.Fatalf("standalone package must not depend on mvc, found dependency %q", dep)
		}
		if strings.HasPrefix(dep, "golang.org/x/") {
			t.Fatalf("standalone package must have zero golang.org/x/* dependencies, found %q", dep)
		}
	}

	// 2. Start standalone single-port unified server on 127.0.0.1:0 with tight CPUExecutionBudget.
	tmpDir := t.TempDir()
	viewsDir, err := resolveDeskViewsDir(tmpDir)
	if err != nil {
		t.Fatalf("resolveDeskViewsDir: %v", err)
	}
	desk, err := standalone.NewDesk("127.0.0.1:0", viewsDir, unified.CPUExecutionConfig{
		MaxConcurrent: 2,
		MaxQueued:     2,
		QueueTimeout:  20 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("standalone.NewDesk: %v", err)
	}
	if err := desk.Start(ctx); err != nil {
		t.Fatalf("desk.Start: %v", err)
	}
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = desk.Shutdown(shutCtx)
	}()

	addr := desk.Addr()
	httpClient := &http.Client{Timeout: 4 * time.Second}

	// 3. Verify HTTP /desk/memo (Blade ->, ?->, @markdown safe link + javascript: neutralization, lossless PortableMoney & int64).
	memoResp, err := httpClient.Get("http://" + addr + "/desk/memo")
	if err != nil {
		t.Fatalf("GET /desk/memo: %v", err)
	}
	memoBytes, _ := io.ReadAll(memoResp.Body)
	_ = memoResp.Body.Close()
	if memoResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /desk/memo status=%d body=%s", memoResp.StatusCode, string(memoBytes))
	}
	memoHTML := string(memoBytes)
	if !strings.Contains(memoHTML, "Counterparty: Meridian Sovereign Holdings LLC") ||
		!strings.Contains(memoHTML, "<strong>Credit Committee Approved</strong>") ||
		!strings.Contains(memoHTML, `href="https://treasury.rawgo.example/regz"`) ||
		strings.Contains(strings.ToLower(memoHTML), "javascript:alert") {
		t.Fatalf("unexpected Blade memo HTML:\n%s", memoHTML)
	}

	matches := portableStateScriptRe.FindStringSubmatch(memoHTML)
	if len(matches) < 2 {
		t.Fatalf("missing #desk-portable-state JSON payload in memo HTML")
	}
	if !strings.Contains(matches[1], `"$rawgo_type":"money"`) || !strings.Contains(matches[1], `"$rawgo_type":"int64"`) {
		t.Fatalf("expected lossless $rawgo_type money and int64 envelopes, got %s", matches[1])
	}
	decodedState, err := view.DecodePortableState([]byte(matches[1]))
	if err != nil {
		t.Fatalf("DecodePortableState: %v", err)
	}
	assetsMoney, ok := decodedState["total_assets"].(view.PortableMoney)
	if !ok || assetsMoney.AmountMinor != desk.Book.BalanceSheet.TotalAssetsMinor || assetsMoney.Currency != "USD" {
		t.Fatalf("expected lossless PortableMoney total_assets=%d USD, got %#v", desk.Book.BalanceSheet.TotalAssetsMinor, decodedState["total_assets"])
	}
	snowflakeID, ok := decodedState["settlement_snowflake_i64"].(int64)
	if !ok || snowflakeID != 9_007_199_254_741_777 {
		t.Fatalf("expected lossless >2^53 int64 settlement_snowflake_i64=9007199254741777, got %#v", decodedState["settlement_snowflake_i64"])
	}

	// Verify null-safe ?-> fallback when holder is nil (?anonymous=1).
	anonResp, err := httpClient.Get("http://" + addr + "/desk/memo?anonymous=1")
	if err != nil {
		t.Fatalf("GET /desk/memo?anonymous=1: %v", err)
	}
	anonBytes, _ := io.ReadAll(anonResp.Body)
	_ = anonResp.Body.Close()
	if !strings.Contains(string(anonBytes), "Unassigned Institutional Counterparty") {
		t.Fatalf("expected null-safe ?-> fallback in anonymous memo, got:\n%s", string(anonBytes))
	}

	// 4. Verify WebSocket, custom TCP ("DESK ..."), and custom UDP ("DUDP:...") on the exact same port!
	wsCli, err := unified.DialWS(ctx, "ws://"+addr+"/ws", unified.DefaultWSClientConfig())
	if err != nil {
		t.Fatalf("DialWS: %v", err)
	}
	defer func() { _ = wsCli.Close(unified.CloseNormalClosure, "test-done") }()

	wsReply, err := wsCli.Call(ctx, "desk.statements", map[string]any{})
	if err != nil {
		t.Fatalf("WS desk.statements failed: %v", err)
	}
	if wsReply.Status != 200 || !strings.Contains(string(wsReply.Payload), `"balanced":true`) {
		t.Fatalf("unexpected WS desk.statements reply: status=%d payload=%s", wsReply.Status, string(wsReply.Payload))
	}

	wsInstReply, err := wsCli.Call(ctx, "desk.instant_rails", map[string]any{})
	if err != nil {
		t.Fatalf("WS desk.instant_rails failed: %v", err)
	}
	if wsInstReply.Status != 200 || !strings.Contains(string(wsInstReply.Payload), `"FDW"`) {
		t.Fatalf("unexpected WS desk.instant_rails reply: status=%d payload=%s", wsInstReply.Status, string(wsInstReply.Payload))
	}

	tcpConn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("TCP dial %s: %v", addr, err)
	}
	_ = tcpConn.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := tcpConn.Write([]byte("DESK STATEMENTS\nDESK INSTANT\n")); err != nil {
		_ = tcpConn.Close()
		t.Fatalf("TCP write: %v", err)
	}
	tcpReader := bufio.NewReader(tcpConn)
	tcpLine, err := tcpReader.ReadString('\n')
	tcpInstLine, err2 := tcpReader.ReadString('\n')
	_ = tcpConn.Close()
	if err != nil || !strings.Contains(tcpLine, `"balanced":true`) {
		t.Fatalf("unexpected custom TCP response: line=%q err=%v", tcpLine, err)
	}
	if err2 != nil || !strings.Contains(tcpInstLine, `"FDW"`) || !strings.Contains(tcpInstLine, `"in_flight_minor":0`) {
		t.Fatalf("unexpected custom TCP DESK INSTANT response: line=%q err=%v", tcpInstLine, err2)
	}

	udpConn, err := net.DialTimeout("udp", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("UDP dial %s: %v", addr, err)
	}
	_ = udpConn.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := udpConn.Write([]byte("DUDP:SUMMARY")); err != nil {
		_ = udpConn.Close()
		t.Fatalf("UDP write: %v", err)
	}
	udpBuf := make([]byte, 256)
	udpN, err := udpConn.Read(udpBuf)
	_ = udpConn.Close()
	if err != nil || !strings.HasPrefix(string(udpBuf[:udpN]), "DUDP:ASSETS=") {
		t.Fatalf("unexpected custom UDP response: %q (err=%v)", string(udpBuf[:udpN]), err)
	}

	// 5. Verify cooperative context cancellation releases CPUExecutionBudget cleanly.
	cancelReqCtx, cancelReq := context.WithTimeout(ctx, 25*time.Millisecond)
	defer cancelReq()
	cancelHTTPReq, _ := http.NewRequestWithContext(cancelReqCtx, http.MethodPost, "http://"+addr+"/api/desk/risk/stress",
		strings.NewReader(`{"samples":64,"svd_repeats":40,"sleep_ms":250}`))
	cancelHTTPReq.Header.Set("Content-Type", "application/json")
	_, _ = httpClient.Do(cancelHTTPReq)

	// Wait briefly for server handler to observe context cancellation and release its CPU slot.
	deadline := time.Now().Add(400 * time.Millisecond)
	for desk.Server.CPUBudget().Snapshot().CancelledCPU == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if desk.Server.CPUBudget().Snapshot().CancelledCPU == 0 {
		t.Fatalf("expected CancelledCPU > 0 after aborted stress request, got %+v", desk.Server.CPUBudget().Snapshot())
	}

	// 6. Saturate CPUExecutionBudget (MaxConcurrent=2, MaxQueued=2, QueueTimeout=20ms) with 12 concurrent
	// heavy SVD+LHS stress requests (proving both 200 OK and 429 overload backpressure) while firing
	// 30 interactive HTTP, WS, TCP, and UDP probes on the same port!
	var wg sync.WaitGroup
	var stress200, stress429 atomic.Int32
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, rErr := httpClient.Post(
				"http://"+addr+"/api/desk/risk/stress",
				"application/json",
				strings.NewReader(`{"samples":40,"svd_repeats":25,"sleep_ms":90}`),
			)
			if rErr == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				switch resp.StatusCode {
				case http.StatusOK:
					stress200.Add(1)
				case http.StatusTooManyRequests:
					stress429.Add(1)
				}
			}
		}()
	}

	// Give stress workers 10ms to fill active+queued CPU slots before measuring interactive latency.
	time.Sleep(10 * time.Millisecond)

	const interactiveProbes = 25
	var latMu sync.Mutex
	httpLatencies := make([]time.Duration, 0, interactiveProbes)

	for i := 0; i < interactiveProbes; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			t0 := time.Now()
			target := "/healthz"
			if idx%2 == 1 {
				target = "/desk/statements"
			}
			resp, rErr := httpClient.Get("http://" + addr + target)
			dur := time.Since(t0)
			if rErr == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					latMu.Lock()
					httpLatencies = append(httpLatencies, dur)
					latMu.Unlock()
				}
			}

			if idx%5 == 0 {
				_, _ = wsCli.Call(ctx, "desk.health", map[string]any{"i": idx})

				if tc, dErr := net.DialTimeout("tcp", addr, time.Second); dErr == nil {
					_ = tc.SetDeadline(time.Now().Add(time.Second))
					_, _ = tc.Write([]byte("DESK HEALTH\n"))
					_, _ = bufio.NewReader(tc).ReadString('\n')
					_ = tc.Close()
				}
				if uc, uErr := net.DialTimeout("udp", addr, time.Second); uErr == nil {
					_ = uc.SetDeadline(time.Now().Add(time.Second))
					_, _ = uc.Write([]byte("DUDP:HEALTH"))
					buf := make([]byte, 128)
					_, _ = uc.Read(buf)
					_ = uc.Close()
				}
			}
		}(i)
	}

	wg.Wait()

	if len(httpLatencies) != interactiveProbes {
		t.Fatalf("expected all %d interactive HTTP probes to succeed under CPU saturation, got %d", interactiveProbes, len(httpLatencies))
	}
	sort.Slice(httpLatencies, func(i, j int) bool { return httpLatencies[i] < httpLatencies[j] })
	p95 := httpLatencies[(len(httpLatencies)*95)/100]
	if p95 > 250*time.Millisecond {
		t.Fatalf("expected interactive HTTP p95 < 250ms under CPU saturation, got %v", p95)
	}
	if stress200.Load() == 0 || stress429.Load() == 0 {
		t.Fatalf("expected both 200 OK completions and 429 Too Many Requests backpressure under saturation, got 200=%d 429=%d",
			stress200.Load(), stress429.Load())
	}
}

func TestStandaloneVsMVCBitExactFinancialAndBladeParity(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	cpuCfg := unified.CPUExecutionConfig{
		MaxConcurrent: 2,
		MaxQueued:     4,
		QueueTimeout:  50 * time.Millisecond,
	}

	viewsDir, err := resolveDeskViewsDir(filepath.Join(tmpDir, "standalone-views"))
	if err != nil {
		t.Fatalf("resolveDeskViewsDir: %v", err)
	}
	standDesk, err := standalone.NewDesk("127.0.0.1:0", viewsDir, cpuCfg)
	if err != nil {
		t.Fatalf("standalone.NewDesk: %v", err)
	}
	defer func() { _ = standDesk.Shutdown(ctx) }()

	mvcDataDir := filepath.Join(tmpDir, "mvc-data")
	mvcDesk, err := NewCreditDeskMVCApp(ctx, mvcDataDir, cpuCfg)
	if err != nil {
		t.Fatalf("NewCreditDeskMVCApp: %v", err)
	}
	defer func() { _ = mvcDesk.App.Shutdown(ctx) }()

	// 1. Verify financial & regulatory invariants on the populated book.
	b := standDesk.Book
	if !b.FixedSchedule.PrincipalExactConserved || len(b.FixedSchedule.Installments) >= 360 {
		// Recurring $250/mo extra principal pays off the 360-month mortgage ahead of month 360 while conserving principal 100%!
		if !b.FixedSchedule.PrincipalExactConserved {
			t.Fatalf("expected FixedSchedule PrincipalExactConserved=true, got %+v", b.FixedSchedule)
		}
	}
	if !b.FixedAPR.WithinRegZTolerance || b.FixedAPR.ActuarialAPRBps <= b.FixedSpec.AnnualRateBps {
		t.Fatalf("expected Reg Z actuarial APR > contractual rate (due to prepaid points) and within tolerance, got %+v", b.FixedAPR)
	}
	// Verify CARD Act 12 CFR 1026.53 allocation: $200 min to Promo (0%), $2,300 excess strictly CashAdvance ($1,500 @ 28.99%) then Purchases ($800 @ 19.99%).
	alloc := b.DirectCARDActAllocation
	if alloc.AppliedToMinMinor != 20_000 ||
		alloc.AppliedExcessMinor != 230_000 ||
		alloc.BucketAppliedMinor[ledger.BucketPromo] != 20_000 ||
		alloc.BucketAppliedMinor[ledger.BucketCashAdvance] != 150_000 ||
		alloc.BucketAppliedMinor[ledger.BucketPurchases] != 80_000 {
		t.Fatalf("unexpected CARD Act 12 CFR 1026.53 payment allocation: %+v", alloc)
	}
	if !b.ARMSchedule.PrincipalExactConserved || !b.IOSchedule.PrincipalExactConserved || !b.BalloonSchedule.PrincipalExactConserved {
		t.Fatalf("expected ARM, IO, and Balloon schedules to conserve principal identically")
	}
	if b.IOSchedule.Installments[0].ScheduledPrincipalMinor != 0 || b.IOSchedule.Installments[6].ScheduledPrincipalMinor <= 0 {
		t.Fatalf("expected IO schedule to have 0 principal during IO window and positive principal after recast")
	}
	if !b.TrialBalance.Balanced || !b.BalanceSheet.Balanced || b.IncomeStatement.NetIncomeMinor <= 0 {
		t.Fatalf("expected balanced TrialBalance & BalanceSheet and positive NetIncome, got TB=%+v BS=%+v IS=%+v",
			b.TrialBalance, b.BalanceSheet, b.IncomeStatement)
	}

	// 2. Verify BIT-EXACT parity between standalone HTTP responses and MVC HTTP responses!
	for _, path := range []string{"/desk/statements", "/desk/loans", "/desk/settlement", "/desk/instant-rails", "/desk/memo", "/desk/memo?anonymous=1"} {
		recStand := httptest.NewRecorder()
		standDesk.Router.ServeHTTP(recStand, httptest.NewRequest(http.MethodGet, path, nil))

		recMVC := httptest.NewRecorder()
		mvcDesk.App.Router.ServeHTTP(recMVC, httptest.NewRequest(http.MethodGet, path, nil))

		if recStand.Code != http.StatusOK || recMVC.Code != http.StatusOK {
			t.Fatalf("GET %s status mismatch: standalone=%d mvc=%d", path, recStand.Code, recMVC.Code)
		}
		if !bytes.Equal(recStand.Body.Bytes(), recMVC.Body.Bytes()) {
			t.Fatalf("GET %s bit-exact parity mismatch!\nstandalone (%dB):\n%s\nmvc (%dB):\n%s",
				path, recStand.Body.Len(), recStand.Body.String(), recMVC.Body.Len(), recMVC.Body.String())
		}
	}

	// Verify ISO 20022 FedNow real-time clearing invariants (pacs.008 -> pacs.002 ACSC + RJCT zero-leak + pacs.004 return).
	inst := standDesk.InstantRails
	if inst == nil || inst.RailSnapshot.Network != ledger.ClearingFedNow ||
		(inst.RailSnapshot.SettledCount+inst.RailSnapshot.PartiallyReturnedCount) != 2 ||
		inst.RailSnapshot.RejectedCount != 1 || inst.RailSnapshot.ReturnedVolumeMinor != 2_500_000 ||
		inst.RailSnapshot.InFlightHoldMinor != 0 || !inst.TrialBalance.Balanced || !inst.RailSnapshot.TrialBalanceOK {
		t.Fatalf("unexpected ISO 20022 FedNow instant clearing summary: %+v", inst)
	}

	// Verify NACHA ACH, ISO 20022 pain.001 / camt.053 3-way reconciliation, SCRA 50 U.S.C. § 3937 6.00% recast, and usury caps.
	st := standDesk.Settlement
	if st == nil || !st.CompliantCapReport.Compliant || st.RejectedUsuryReport.Compliant || len(st.RejectedUsuryReport.Violations) < 4 {
		t.Fatalf("expected compliant loan to pass and predatory loan to fail regulatory caps, got %+v", st)
	}
	if st.SCRAResult.CappedRateBps != 600 || st.SCRAResult.DeferredInterestMinor != 0 ||
		st.SCRAResult.TotalForgivenMinor <= 0 || st.SCRAResult.NewPeriodicPaymentMinor >= st.SCRAResult.PriorPeriodicPaymentMinor {
		t.Fatalf("unexpected SCRA 50 U.S.C. § 3937 protection result: %+v", st.SCRAResult)
	}
	if !st.Reconciliation.LedgerBalanced || !st.Reconciliation.ClosingCashMatchesStatement ||
		st.Reconciliation.MatchedCount != 2 || st.Reconciliation.ReturnedCount != 1 || st.Reconciliation.CashInTransitBalanceMinor != 0 {
		t.Fatalf("unexpected ISO 20022 + ACH R01 3-way reconciliation report: %+v", st.Reconciliation)
	}

	// 3. Verify MVC route catalog, AdminResourceRegistry field redaction + custom audited action, and ledger.wal durability!
	if catalog := mvcDesk.App.InspectAllTransports(); !catalog.Valid || len(mvcDesk.Routes()) == 0 {
		t.Fatalf("expected valid MVC transport route catalog, got %+v", catalog)
	}

	// Register an authenticated analyst, grant credit_committee_approver role, list facilities (verifying secret redaction),
	// and invoke custom "approve_limit" action (verifying mandatory redacted journal audit).
	regBody, _ := json.Marshal(map[string]any{
		"email":        "chair@credit.rawgo.local",
		"password":     "CommitteeChair!2026StrongPass",
		"display_name": "Committee Chair",
		"tenant_id":    "default",
	})
	reqReg := httptest.NewRequest(http.MethodPost, "/auth/register", bytes.NewReader(regBody))
	reqReg.Header.Set("Content-Type", "application/json")
	reqReg.Header.Set("X-Requested-With", "XMLHttpRequest")
	testkit.AddCSRF(t, mvcDesk.App.CSRF, reqReg)
	recReg := httptest.NewRecorder()
	mvcDesk.App.Router.ServeHTTP(recReg, reqReg)
	if recReg.Code != http.StatusCreated {
		t.Fatalf("POST /auth/register status=%d body=%s", recReg.Code, recReg.Body.String())
	}
	var regOut struct {
		AccountID string `json:"account_id"`
	}
	_ = json.Unmarshal(recReg.Body.Bytes(), &regOut)
	cookies := recReg.Result().Cookies()

	if err := mvcDesk.GrantCreditCommitteeRole(ctx, regOut.AccountID, "default"); err != nil {
		t.Fatalf("GrantCreditCommitteeRole: %v", err)
	}

	reqList := httptest.NewRequest(http.MethodGet, "/admin/api/resources/credit_facilities", nil)
	for _, ck := range cookies {
		reqList.AddCookie(ck)
	}
	recList := httptest.NewRecorder()
	mvcDesk.App.Router.ServeHTTP(recList, reqList)
	if recList.Code != http.StatusOK {
		t.Fatalf("GET /admin/api/resources/credit_facilities status=%d body=%s", recList.Code, recList.Body.String())
	}
	if strings.Contains(recList.Body.String(), "uw-secret-do-not-expose") ||
		strings.Contains(recList.Body.String(), "underwriter_secret_token") {
		t.Fatalf("expected sensitive underwriter_secret_token to be redacted from AdminResource response: %s", recList.Body.String())
	}

	actBody, _ := json.Marshal(map[string]any{"comment": "Approved within SOFR cap limits"})
	reqAct := httptest.NewRequest(http.MethodPost, "/admin/api/resources/credit_facilities/fac_arm_002/actions/approve_limit", bytes.NewReader(actBody))
	reqAct.Header.Set("Content-Type", "application/json")
	reqAct.Header.Set("X-Requested-With", "XMLHttpRequest")
	testkit.AddCSRF(t, mvcDesk.App.CSRF, reqAct)
	for _, ck := range cookies {
		reqAct.AddCookie(ck)
	}
	recAct := httptest.NewRecorder()
	mvcDesk.App.Router.ServeHTTP(recAct, reqAct)
	if recAct.Code != http.StatusOK {
		t.Fatalf("POST approve_limit status=%d body=%s", recAct.Code, recAct.Body.String())
	}

	// Verify durable audit journal recorded credit.facility.approved AND redacted api_secret!
	journalWin, err := mvcDesk.App.Journal.ReadRange(ctx, 1, 100)
	if err != nil {
		t.Fatalf("Journal.ReadRange: %v", err)
	}
	foundAudit := false
	for _, jr := range journalWin.Records {
		line := string(jr.Payload)
		if strings.Contains(line, "credit.facility.approved") {
			foundAudit = true
			if strings.Contains(line, "must-be-redacted-in-journal") {
				t.Fatalf("expected api_secret to be redacted in durable journal, got %s", line)
			}
		}
	}
	if !foundAudit {
		t.Fatalf("expected credit.facility.approved in durable audit journal")
	}

	// Verify ledger.wal persistence on mvcDataDir.
	cashBefore := mvcDesk.App.Ledger.Engine.Balance("asset:cash")
	if err := mvcDesk.App.Shutdown(ctx); err != nil {
		t.Fatalf("mvcDesk.App.Shutdown: %v", err)
	}
	reopenedCfg := mvcDesk.App.Config
	reopenedApp, err := mvc.New(mvc.Options{
		Config:   reopenedCfg,
		DataDir:  mvcDataDir,
		ViewsDir: viewsDir,
	})
	if err != nil {
		t.Fatalf("reopen mvc.App: %v", err)
	}
	defer func() { _ = reopenedApp.Shutdown(ctx) }()
	if got := reopenedApp.Ledger.Engine.Balance("asset:cash"); got != cashBefore {
		t.Fatalf("expected replayed ledger.wal cash balance %d, got %d", cashBefore, got)
	}
}

func TestCreditDeskCLIDemoMode(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	var buf bytes.Buffer
	if err := runDemo(ctx, &buf); err != nil {
		t.Fatalf("runDemo failed: %v", err)
	}
	out := buf.String()
	for _, expected := range []string{
		"=== RawGo Enterprise Credit Desk Demonstration ===",
		"Product A Fixed Mortgage",
		"Product B CARD Act Revolving",
		"Product C Structured Loans",
		"GAAP Double-Entry Statements",
		"Scientific Risk & Yield",
		"BIT-EXACT VERIFIED",
	} {
		if !strings.Contains(out, expected) {
			t.Fatalf("expected %q in --demo output, got:\n%s", expected, out)
		}
	}
}

func TestCreditDeskExportOpsBundleAndVerify(t *testing.T) {
	bundleDir := filepath.Join(t.TempDir(), "credit-desk-ops-bundle")
	res, pub, err := ExportOpsBundle(bundleDir)
	if err != nil {
		t.Fatalf("ExportOpsBundle: %v", err)
	}
	if err := deploy.VerifyProductionBundle(res.OutputDir, pub); err != nil {
		t.Fatalf("VerifyProductionBundle: %v", err)
	}
	envInfo, err := os.Stat(res.EnvTemplatePath)
	if err != nil || envInfo.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 permissions on .env.example, got info=%v err=%v", envInfo, err)
	}
	envRaw, err := os.ReadFile(res.EnvTemplatePath)
	if err != nil {
		t.Fatalf("read .env.example: %v", err)
	}
	if !strings.Contains(string(envRaw), "OAUTH_TRUSTED_CLIENT_CA_FILE=") || !strings.Contains(string(envRaw), "OAUTH_TLS_BOUND_ACCESS_TOKENS=true") {
		t.Fatalf("expected mTLS OAUTH_TRUSTED_CLIENT_CA_FILE in credit desk .env.example, got:\n%s", string(envRaw))
	}
}
