package standalone

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/unified"
)

func TestStandaloneTreasuryWave10SecuritizationFloorCWTMLSAllPillarsAndDeterminism(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	tmpDir := t.TempDir()
	dbA := filepath.Join(tmpDir, "wave10_a.sqlite")
	dbB := filepath.Join(tmpDir, "wave10_b.sqlite")

	repA, err := ExecuteWave10SecuritizationFloorCWTMLS(ctx, dbA, "standalone", Wave10SecuritizationFloorCWTMLSRequest{})
	if err != nil {
		t.Fatalf("ExecuteWave10SecuritizationFloorCWTMLS(A): %v", err)
	}
	svcB := &TreasuryService{SQLitePath: dbB, Mode: "mvc"}
	repB, err := svcB.ExecuteWave10SecuritizationFloorCWTMLS(ctx, Wave10SecuritizationFloorCWTMLSRequest{})
	if err != nil {
		t.Fatalf("TreasuryService.ExecuteWave10SecuritizationFloorCWTMLS(B): %v", err)
	}

	// Verify idempotent re-execution against an already populated SQLite v0.17.0 WAL database.
	repAReplay, err := ExecuteWave10SecuritizationFloorCWTMLS(ctx, dbA, "standalone", Wave10SecuritizationFloorCWTMLSRequest{})
	if err != nil {
		t.Fatalf("ExecuteWave10SecuritizationFloorCWTMLS(A replay): %v", err)
	}
	if !reflect.DeepEqual(repA, repAReplay) {
		raw1, _ := json.MarshalIndent(repA, "", "  ")
		raw2, _ := json.MarshalIndent(repAReplay, "", "  ")
		t.Fatalf("v1.15.0 report is not idempotent across repeated runs on the same SQLite file:\nfirst=%s\nreplay=%s",
			string(raw1), string(raw2))
	}

	// Verify 100% bit-exact determinism across standalone and mvc modes after normalizing Mode.
	normB := *repB
	normB.Mode = repA.Mode
	if !reflect.DeepEqual(repA, &normB) {
		rawA, _ := json.MarshalIndent(repA, "", "  ")
		rawB, _ := json.MarshalIndent(&normB, "", "  ")
		t.Fatalf("v1.15.0 report diverged between standalone and mvc:\nA=%s\nB=%s", string(rawA), string(rawB))
	}
	if !repA.AllInvariantsVerified || repA.Version != "v1.15.0" ||
		repA.AuditDigestSHA256 == "" || repA.AuditDigestSHA256 != repB.AuditDigestSHA256 {
		t.Fatalf("expected AllInvariantsVerified=true and matching AuditDigestSHA256, got %+v", repA)
	}

	// Pillar 1: Basel III CRE40–CRE44 Securitization & RBC25 72.5% Output Floor.
	p1 := repA.BaselSecuritizationAndOutputFloor
	if !p1.SeniorSTCFloor10PctVerified || p1.SeniorSTCRiskWeightBps != 1_000 || p1.NonSTCSeniorControlRiskWeightBps != 1_500 {
		t.Fatalf("expected 10%% (1000 bps) STC Senior floor vs 15%% (1500 bps) non-STC floor, got %+v", p1)
	}
	if !p1.MonotoneSubordinationIRBAOK || !p1.MonotoneSubordinationSAOK || p1.EquityIRBARiskWeightBps != 125_000 ||
		!(p1.SeniorSTCRiskWeightBps < p1.MezzanineIRBARiskWeightBps && p1.MezzanineIRBARiskWeightBps < p1.EquityIRBARiskWeightBps) {
		t.Fatalf("expected strict monotone subordination Senior < Mezzanine < Equity (1250%%), got %+v", p1)
	}
	if !p1.SecSAExceedsSecIRBARWA || !p1.OutputFloor725BindingOK || !p1.MDAHeadroomPositiveOK || !p1.StressedMDARestrictionVerifiedOK {
		t.Fatalf("unexpected Basel RBC25 72.5%% Output Floor or MDA buffer stack: %+v", p1)
	}

	// Pillar 2: Cunningham Primal Network Simplex + ISO 20022 colr.016/semt.002 + rANS/SLPIndex/Ukkonen/DoubleArrayAC.
	p2 := repA.SimplexTripartyCustodyAndCompression
	if !p2.SimplexComplementarySlacknessOK || p2.SimplexDualityGap != 0 || !p2.SimplexLowerBoundHonoredOK || p2.SimplexResult.OptimalCost <= 0 {
		t.Fatalf("unexpected Cunningham Network Simplex result: %+v", p2.SimplexResult)
	}
	if !p2.Colr016RoundTripVerifiedOK || !p2.Semt002RoundTripVerifiedOK ||
		!p2.CustodyReconciliation.IsFullyReconciled || p2.CustodyReconciliation.MatchedISINCount != 3 ||
		!p2.TimingDiffReconciliation.IsEconomicallyReconciled || p2.TimingDiffReconciliation.TimingDiffISINCount != 1 {
		t.Fatalf("unexpected ISO 20022 colr.016 / semt.002 custody reconciliation: %+v", p2)
	}
	if !p2.InterleavedRANSRoundTripExactOK || p2.InterleavedRANSCompressionRatio >= 1.0 ||
		!p2.RePairSLPDAGVerifiedOK || !p2.RePairRandomAccessISINExactOK || len(p2.RePairExtractedISINs) != 3 ||
		!p2.UkkonenOnlineContainsAllISINsOK || p2.UkkonenGeneralizedSharedMotifLen < 16 ||
		p2.DoubleArrayACG10CorrespondentHit <= 0 || p2.DoubleArrayACSanctionsBlotterHit != 0 || !p2.DoubleArrayACSanctionsProbeBlock {
		t.Fatalf("unexpected rANS / Re-Pair SLP / Ukkonen / DoubleArrayAC metrics: %+v", p2)
	}

	// Pillar 3: SQLite v0.17.0 QUALIFY + LEFT JOIN LATERAL + CompressedZoneMapColumn.
	p3 := repA.SQLiteQualifyLateralAndZoneMap
	if len(p3.QualifyTop2Rows) != 8 || !p3.QualifyReferenceParityOK ||
		len(p3.LateralCounterpartyRows) != 4 || !p3.LateralNullPreservedOK || !p3.LateralScheduleParityOK ||
		!p3.ZoneMapOver90PctSkippedOK || p3.ZoneMapColdSkipRatioPct <= 90.0 || !p3.ZoneMapShadowReloadExactOK ||
		!p3.IntegrityCheckOK || p3.IntegrityCheckResult != "ok" {
		t.Fatalf("unexpected SQLite v0.17.0 QUALIFY / LATERAL / ZoneMap metrics: %+v", p3)
	}
	if sqliteBin, lookErr := exec.LookPath("sqlite3"); lookErr == nil {
		out, cmdErr := exec.CommandContext(ctx, sqliteBin, dbA, "PRAGMA integrity_check;").CombinedOutput()
		if cmdErr != nil || strings.TrimSpace(string(out)) != "ok" {
			t.Fatalf("/usr/bin/sqlite3 PRAGMA integrity_check failed: err=%v out=%s", cmdErr, string(out))
		}
	}

	// Pillar 4: Zero-Trust CWT-PoP + JARM + Hardware-Bound Passkey + 4-Dealer MLS TreeKEM + SchemaReg + CQRS.
	p4 := repA.ZeroTrustCWTPoPJARMPasskeyAndMLS
	if !p4.CWTPoPVerifiedOK || !p4.CWTPoPReplayBlockedOK || !p4.CWTPoPRogueHolderBlockedOK ||
		!p4.JWTCWTCrossValidatedOK || !p4.COSEEncrypt0RoundTripOK ||
		!p4.JARMVerifiedOK || !p4.JARMReplayBlockedOK || !p4.JARMStateMismatchBlockedOK ||
		!p4.SyncedPasskeyRejectedForHighValueOK || !p4.HardwarePasskeyAcceptedOK || !p4.ClonedSignCountRejectedOK ||
		p4.MLSMemberCount != 4 || p4.MLSEpochAfterUpdatePath != 5 || p4.MLSUpdatePathCiphertextCount != 2 ||
		!p4.MLSTreeHashAgreementOK || !p4.MLSEpochAuthenticatorMatchOK || !p4.MLSAllDealersDecryptedExact || !p4.MLSReplayRejectedOK ||
		!p4.SchemaBidirectionalLensOK || !p4.EventSourceSnapshotGenesisParityOK || !p4.CQRSIdempotentDedupOK {
		t.Fatalf("unexpected Zero-Trust CWT-PoP / JARM / Passkey / MLS / CQRS metrics: %+v", p4)
	}
}

func TestStandaloneTreasuryServerWave10MultiprotocolEndpoints(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	tmpDir := t.TempDir()
	viewsDir, err := filepath.Abs(filepath.Join("..", "resources", "views"))
	if err != nil {
		t.Fatalf("filepath.Abs(views): %v", err)
	}

	srv, err := NewTreasuryServer(ctx, "127.0.0.1:0", tmpDir, viewsDir)
	if err != nil {
		t.Fatalf("NewTreasuryServer: %v", err)
	}
	if err := srv.Start(ctx); err != nil {
		t.Fatalf("srv.Start: %v", err)
	}
	defer func() {
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutCancel()
		_ = srv.Shutdown(shutCtx)
	}()

	// 1. HTTP GET & POST /api/treasury/securitization-floor-cwt-mls
	getResp, err := http.Get("http://" + srv.Addr() + "/api/treasury/securitization-floor-cwt-mls")
	if err != nil {
		t.Fatalf("GET /api/treasury/securitization-floor-cwt-mls: %v", err)
	}
	getRaw, _ := io.ReadAll(getResp.Body)
	_ = getResp.Body.Close()
	var getRep Wave10SecuritizationFloorCWTMLSReport
	if getResp.StatusCode != http.StatusOK || json.Unmarshal(getRaw, &getRep) != nil || !getRep.AllInvariantsVerified {
		t.Fatalf("unexpected GET Wave-10 response: status=%d body=%s", getResp.StatusCode, string(getRaw))
	}

	customBody := `{"portfolio_id":"CUSTOM-CLO-V1150","securitization_pool_ead_minor":60000000000,"cet1_capital_usd_minor":800000000000}`
	postResp, err := http.Post("http://"+srv.Addr()+"/api/treasury/securitization-floor-cwt-mls", "application/json", bytes.NewBufferString(customBody))
	if err != nil {
		t.Fatalf("POST custom /api/treasury/securitization-floor-cwt-mls: %v", err)
	}
	postRaw, _ := io.ReadAll(postResp.Body)
	_ = postResp.Body.Close()
	var postRep Wave10SecuritizationFloorCWTMLSReport
	if postResp.StatusCode != http.StatusOK || json.Unmarshal(postRaw, &postRep) != nil ||
		!postRep.AllInvariantsVerified || postRep.Request.PortfolioID != "CUSTOM-CLO-V1150" ||
		postRep.AuditDigestSHA256 == getRep.AuditDigestSHA256 {
		t.Fatalf("unexpected custom POST Wave-10 response: status=%d body=%s", postResp.StatusCode, string(postRaw))
	}

	// 2. SSR Blotter Wave-10 Summary Section
	blotterResp, err := http.Get("http://" + srv.Addr() + "/treasury/blotter")
	if err != nil {
		t.Fatalf("GET /treasury/blotter: %v", err)
	}
	blotterBytes, _ := io.ReadAll(blotterResp.Body)
	_ = blotterResp.Body.Close()
	blotterHTML := string(blotterBytes)
	if blotterResp.StatusCode != http.StatusOK ||
		!strings.Contains(blotterHTML, `data-testid="wave10-summary"`) ||
		!strings.Contains(blotterHTML, "Wave 10 Grand Unification VI Verified") ||
		!strings.Contains(blotterHTML, getRep.AuditDigestSHA256) {
		t.Fatalf("expected Wave-10 SSR summary in /treasury/blotter, got:\n%s", blotterHTML)
	}

	// 3. WebSocket treasury.securitization_floor_cwt_mls & treasury.v1150_unification
	wsCli, err := unified.DialWS(ctx, "ws://"+srv.Addr()+"/ws/treasury", unified.DefaultWSClientConfig())
	if err != nil {
		t.Fatalf("DialWS: %v", err)
	}
	wsEnv, err := wsCli.Call(ctx, "treasury.securitization_floor_cwt_mls", map[string]any{"probe": "wave10"})
	_ = wsCli.Close(unified.CloseNormalClosure, "done")
	if err != nil {
		t.Fatalf("WS Call(treasury.securitization_floor_cwt_mls): %v", err)
	}
	var wsRep Wave10SecuritizationFloorCWTMLSReport
	if json.Unmarshal(wsEnv.Payload, &wsRep) != nil || !reflect.DeepEqual(wsRep, getRep) {
		t.Fatalf("WS Wave-10 report mismatch against GET report")
	}

	// 4. FXTK V1150 & FXTK WAVE10 TCP Wire Commands
	tcpConn, err := net.DialTimeout("tcp", srv.Addr(), 3*time.Second)
	if err != nil {
		t.Fatalf("Dial TCP: %v", err)
	}
	_, _ = tcpConn.Write([]byte("FXTK V1150\nFXTK WAVE10\n"))
	rd := bufio.NewReader(tcpConn)
	line1, err1 := rd.ReadString('\n')
	line2, err2 := rd.ReadString('\n')
	_ = tcpConn.Close()
	if err1 != nil || err2 != nil || line1 != line2 ||
		!strings.Contains(line1, `"version":"v1.15.0"`) ||
		!strings.Contains(line1, `"all_invariants_verified":true`) {
		t.Fatalf("FXTK V1150/WAVE10 TCP wire check failed: err1=%v err2=%v line1=%q line2=%q", err1, err2, line1, line2)
	}
}
