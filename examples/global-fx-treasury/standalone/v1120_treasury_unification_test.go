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

func TestStandaloneTreasuryV1120UnificationAllPillarsAndDeterminism(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	tmpDir := t.TempDir()
	dbA := filepath.Join(tmpDir, "v1120_a.sqlite")
	dbB := filepath.Join(tmpDir, "v1120_b.sqlite")

	repA, err := ExecuteV1120TreasuryUnification(ctx, dbA, "standalone", V1120TreasuryUnificationRequest{})
	if err != nil {
		t.Fatalf("ExecuteV1120TreasuryUnification(A): %v", err)
	}
	svcB := &TreasuryService{SQLitePath: dbB, Mode: "mvc"}
	repB, err := svcB.ExecuteV1120TreasuryUnification(ctx, V1120TreasuryUnificationRequest{})
	if err != nil {
		t.Fatalf("TreasuryService.ExecuteV1120TreasuryUnification(B): %v", err)
	}

	// Verify idempotent re-execution against an already populated SQLite v0.16.0 WAL database.
	repAReplay, err := ExecuteV1120TreasuryUnification(ctx, dbA, "standalone", V1120TreasuryUnificationRequest{})
	if err != nil {
		t.Fatalf("ExecuteV1120TreasuryUnification(A replay): %v", err)
	}
	if !reflect.DeepEqual(repA, repAReplay) {
		raw1, _ := json.MarshalIndent(repA, "", "  ")
		raw2, _ := json.MarshalIndent(repAReplay, "", "  ")
		t.Fatalf("v1.12.0 report is not idempotent across repeated runs on the same SQLite file:\nfirst=%s\nreplay=%s",
			string(raw1), string(raw2))
	}

	// Verify 100% bit-exact determinism after normalizing Mode.
	normB := *repB
	normB.Mode = repA.Mode
	if !reflect.DeepEqual(repA, &normB) {
		rawA, _ := json.MarshalIndent(repA, "", "  ")
		rawB, _ := json.MarshalIndent(&normB, "", "  ")
		t.Fatalf("v1.12.0 report is not bit-exact deterministic across standalone and mvc modes:\nA=%s\nB=%s",
			string(rawA), string(rawB))
	}
	if !repA.AllInvariantsVerified || repA.Version != "v1.12.0" ||
		repA.AuditDigestSHA256 == "" || repA.AuditDigestSHA256 != repB.AuditDigestSHA256 {
		t.Fatalf("expected AllInvariantsVerified=true and matching AuditDigestSHA256, got A=%+v", repA)
	}

	// Pillar 1: SQLite v0.16.0 (AQE Broadcast + Skew-Split, Z-Bag Algebraic IVM, SQL PIVOT/UNPIVOT, IntegrityCheck).
	p1 := repA.SQLiteAQEIVMAndPivot
	if !p1.AQEBroadcastJoin.ConvertedToBroadcast || !p1.AQEBroadcastJoin.SQLParityVerified ||
		p1.AQEBroadcastJoin.OutputRows <= 0 {
		t.Fatalf("unexpected SQLite v0.16.0 AQE broadcast join summary: %+v", p1.AQEBroadcastJoin)
	}
	if !p1.AQESkewSplitJoin.SkewDetected || !p1.AQESkewSplitJoin.SQLParityVerified ||
		p1.AQESkewSplitJoin.MaxPartitionProbeRowsActual >= p1.AQESkewSplitJoin.MaxPartitionProbeRowsUnmitigated ||
		len(p1.AQESkewSplitJoin.HeavyHitterKeys) == 0 {
		t.Fatalf("unexpected SQLite v0.16.0 AQE skew-split join summary: %+v", p1.AQESkewSplitJoin)
	}
	if !p1.IVMSQLParityVerified || p1.IVMDeltasApplied < 2 || p1.IVMExtremumFallbacks < 1 ||
		len(p1.IVMMaterializedRows) == 0 {
		t.Fatalf("unexpected SQLite v0.16.0 Z-bag IVM summary: %+v", p1)
	}
	if len(p1.PivotRows) != 5 || p1.UnpivotRowCount != 20 || !p1.PivotUnpivotRoundTripExact ||
		!p1.IntegrityCheckOK || len(p1.IntegrityCheckResult) != 1 || p1.IntegrityCheckResult[0] != "ok" {
		t.Fatalf("unexpected SQLite v0.16.0 PIVOT/UNPIVOT or IntegrityCheck summary: %+v", p1)
	}
	if sqliteBin, lookErr := exec.LookPath("sqlite3"); lookErr == nil {
		out, cmdErr := exec.CommandContext(ctx, sqliteBin, dbA, "PRAGMA integrity_check;").CombinedOutput()
		if cmdErr != nil || strings.TrimSpace(string(out)) != "ok" {
			t.Fatalf("/usr/bin/sqlite3 PRAGMA integrity_check failed: err=%v out=%s", cmdErr, string(out))
		}
	}

	// Pillar 2: FST v0.2.0 + SA-IS v0.2.0 ESA + CSA v0.2.0 Self-Index.
	p2 := repA.LexiconESAAndSelfIndexCSA
	if !p2.FSTExactLookupOK || p2.FSTCompiledBytes <= 0 || len(p2.FSTFuzzyLevenshteinHits) < 1 ||
		len(p2.FSTFuzzyDamerauHits) < 1 {
		t.Fatalf("unexpected FST v0.2.0 compiled fuzzy lexicon summary: %+v", p2)
	}
	if !p2.ESALCEExactVerified || !p2.ESABWTRoundTripExact || p2.ESASupermaximalMotifCount <= 0 ||
		p2.ESALCEISINMatchLen < 12 {
		t.Fatalf("unexpected SA-IS v0.2.0 Enhanced Suffix Array summary: %+v", p2)
	}
	if p2.CSADvPUETRCount < 2 || !p2.CSAExtractExactVerified || p2.CSACompressedSpaceBytes <= 0 {
		t.Fatalf("unexpected CSA v0.2.0 compressed self-index summary: %+v", p2)
	}

	// Pillar 3: Magnanti–Wong Benders Collateral + Basel III CRE30–36 IRB + LEV30/LEX10–40 + sese.023/025 DvP + pacs.010.
	p3 := repA.BendersBaselIRBDvP
	if !p3.CollateralPlan.BendersResult.MagnantiWongEnabled ||
		!p3.CollateralPlan.BendersResult.ExtensiveFormVerified ||
		!p3.CollateralPlan.BendersResult.AllCutsValidAtOptimumVerified ||
		p3.CollateralPlan.TotalExpectedCost <= 0 ||
		p3.CollateralPlan.BendersResult.RelativeOptimalityGap >= 1e-8 ||
		p3.CollateralPlan.PrimalDualOptimalityGap >= 1e-3 {
		t.Fatalf("unexpected Benders v0.2.0 Magnanti–Wong collateral allocation: %+v", p3.CollateralPlan)
	}
	if p3.IRBCreditShortfallReport == nil || p3.IRBCreditShortfallReport.TotalCreditRWAMinor <= 0 ||
		!p3.IRBBothShortfallAndExcessOK || p3.IRBTier2ExcessAddBackMinor <= 0 {
		t.Fatalf("unexpected Basel III CRE30–36 IRB credit RWA summary: %+v", p3)
	}
	if p3.LeverageAndLargeExposures == nil ||
		!p3.LeverageAndLargeExposures.MinimumLeverageCompliant ||
		!p3.LeverageAndLargeExposures.LeverageBufferCompliant ||
		!p3.LeverageAndLargeExposures.AllLargeExposuresCompliant ||
		p3.LeverageAndLargeExposures.TotalCRMSubstitutedMinor <= 0 ||
		!p3.LEXStressedGSIBBreachDetected || p3.LEXStressedGSIBBreachMinor <= 0 {
		t.Fatalf("unexpected Basel III LEV30 + LEX10–40 report: %+v", p3.LeverageAndLargeExposures)
	}
	if !p3.SecuritiesDvPAndPacs010.ISINCheckDigitValid ||
		!p3.SecuritiesDvPAndPacs010.CashTrialBalanceOK ||
		!p3.SecuritiesDvPAndPacs010.AtomicDvPPrincipalSafeOK ||
		!p3.SecuritiesDvPAndPacs010.ShortfallDvPRolledBackZeroLeak ||
		!p3.SecuritiesDvPAndPacs010.Pacs010RoundTripVerified {
		t.Fatalf("unexpected ISO 20022 sese.023/sese.025 DvP & pacs.010 summary: %+v", p3.SecuritiesDvPAndPacs010)
	}

	// Pillar 4: Zero-Trust Auth v0.15.0 + ACME v0.2.0 + WAF v0.2.0 + Provenance v0.2.0 + Compliance v0.2.0 + Sharding/2PC/NetCalc.
	p4 := repA.ZeroTrustGovernanceAnd2PC
	if !p4.PrivacyPassRedeemOK || !p4.PrivacyPassDoubleSpendBlocked || p4.PrivacyPassDoubleSpendStrikes != 1 ||
		!p4.DBSCStaleCookieRejectedOK || !p4.DBSCRefreshedCookieVerifiedOK ||
		!p4.PQHTTPSigVerifiedOK || !p4.PQHTTPSigTamperedBodyRejected || !p4.PQHTTPSigNonceReplayRejected {
		t.Fatalf("unexpected Auth v0.15.0 VOPRF/DBSC/PQ-RFC9421 summary: %+v", p4)
	}
	if !p4.ACMETLSALPN01VerifiedOK || !p4.ACMENonCriticalExtRejectedOK ||
		!p4.ACMERFC8738IPCertValidOK || !p4.ACMEARICertIDParsedOK || !p4.ACMEARIRenewNowActive {
		t.Fatalf("unexpected ACME v0.2.0 tls-alpn-01 / RFC 8738 / ARI summary: %+v", p4)
	}
	if p4.WAFBlockedSQLiStatus != http.StatusForbidden || p4.WAFBlockedXSSStatus != http.StatusForbidden ||
		p4.WAFAllowedCleanTreasuryStatus != http.StatusOK {
		t.Fatalf("unexpected WAF v0.2.0 lexical SQLi/XSS gate summary: %+v", p4)
	}
	if !p4.SLSADSSEVerifiedOK || !p4.SLSATamperedPAERejectedOK ||
		!p4.SLSAHermeticChainAllowed || p4.SLSAAchievedLevel != 3 || p4.SLSACompromiseBlastRadius < 2 {
		t.Fatalf("unexpected Provenance v0.2.0 hybrid ML-DSA-65 SLSA v1.1 DSSE summary: %+v", p4)
	}
	if p4.OSCALFrameworksEvaluated != 4 || !p4.OSCALFullyCompliant || !p4.OSCALBaselineDriftClean ||
		!p4.OSCALMutatedDriftDetectedOK || !p4.OSCALBundleVerifiedOK || !p4.OSCALTamperedBundleRejectedOK {
		t.Fatalf("unexpected Compliance v0.2.0 4-framework OSCAL summary: %+v", p4)
	}
	if !p4.ShardSplitCutover.ParityVerified ||
		p4.TwoPCCommittedMultiShard.ForcedWALWrites != 1 ||
		p4.TwoPCOnePhaseFastPath.ForcedWALWrites != 0 ||
		p4.TwoPCPresumedAbortTx.ForcedWALWrites != 0 ||
		!p4.NetCalcStrictlyTighter || !p4.NetCalcWithinWireSLABound {
		t.Fatalf("unexpected Sharding v0.2.0 / TwoPC v0.2.0 / NetCalc v0.2.0 summary: %+v", p4)
	}
}

func TestStandaloneTreasuryServerV1120HTTPWSTCP(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	tmpDir := t.TempDir()
	srv, err := NewTreasuryServer(ctx, "127.0.0.1:0", filepath.Join(tmpDir, "srv"), filepath.Join("..", "resources", "views"))
	if err != nil {
		t.Fatalf("NewTreasuryServer: %v", err)
	}
	if err := srv.Start(ctx); err != nil {
		t.Fatalf("srv.Start: %v", err)
	}
	defer func() { _ = srv.Shutdown(context.Background()) }()

	baseURL := "http://" + srv.Addr()

	// 1. POST /api/treasury/v1120-unification with empty JSON {}
	postResp, err := http.Post(baseURL+"/api/treasury/v1120-unification", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("POST /api/treasury/v1120-unification: %v", err)
	}
	bodyPost, _ := io.ReadAll(postResp.Body)
	postResp.Body.Close()
	if postResp.StatusCode != http.StatusOK {
		t.Fatalf("POST status=%d body=%s", postResp.StatusCode, string(bodyPost))
	}

	// 2. GET /api/treasury/v1120-unification and GET /treasury/v1120-unification must match POST {} byte-for-byte
	for _, getPath := range []string{"/api/treasury/v1120-unification", "/treasury/v1120-unification"} {
		getResp, err := http.Get(baseURL + getPath)
		if err != nil {
			t.Fatalf("GET %s: %v", getPath, err)
		}
		bodyGet, _ := io.ReadAll(getResp.Body)
		getResp.Body.Close()
		if string(bodyPost) != string(bodyGet) {
			t.Fatalf("POST {} vs GET %s mismatch:\nPOST=%s\nGET=%s", getPath, string(bodyPost), string(bodyGet))
		}
	}

	// 3. POST /api/treasury/v1120-unification with custom portfolio parameters
	customBody := `{"portfolio_id":"CUSTOM-V1120-DESK","entity_id":"CUSTOM-SOV-BANK","total_collateral_budget_minor":13500000000,"dvp_bond_quantity":30000000}`
	custResp, err := http.Post(baseURL+"/api/treasury/v1120-unification", "application/json", bytes.NewBufferString(customBody))
	if err != nil {
		t.Fatalf("POST custom v1120-unification: %v", err)
	}
	var custRep V1120TreasuryUnificationReport
	if err := json.NewDecoder(custResp.Body).Decode(&custRep); err != nil {
		custResp.Body.Close()
		t.Fatalf("decode custom v1.12.0 report: %v", err)
	}
	custResp.Body.Close()
	if custResp.StatusCode != http.StatusOK || !custRep.AllInvariantsVerified ||
		custRep.Request.PortfolioID != "CUSTOM-V1120-DESK" ||
		custRep.Request.EntityID != "CUSTOM-SOV-BANK" ||
		custRep.Request.TotalCollateralBudgetMinor != 135_000_000_00 ||
		custRep.Request.DvPBondQuantity != 30_000_000 {
		t.Fatalf("unexpected custom POST v1.12.0 report: %+v", custRep)
	}

	// 4. WebSocket treasury.v1120_unification on /ws/treasury and /ws
	for _, wsPath := range []string{"/ws/treasury", "/ws"} {
		wsClient, err := unified.DialWS(ctx, "ws://"+srv.Addr()+wsPath, unified.DefaultWSClientConfig())
		if err != nil {
			t.Fatalf("DialWS(%s): %v", wsPath, err)
		}
		wsOut, err := wsClient.Call(ctx, "treasury.v1120_unification", map[string]any{"probe": "v1120"})
		_ = wsClient.Close(unified.CloseNormalClosure, "done")
		wsJSON, _ := json.Marshal(wsOut)
		if err != nil || !strings.Contains(string(wsJSON), `"all_invariants_verified":true`) ||
			!strings.Contains(string(wsJSON), `"version":"v1.12.0"`) {
			t.Fatalf("WS Call(%s, treasury.v1120_unification) failed: err=%v out=%s", wsPath, err, string(wsJSON))
		}
	}

	// 5. Custom TCP "FXTK V1120"
	tcpConn, err := net.DialTimeout("tcp", srv.Addr(), 5*time.Second)
	if err != nil {
		t.Fatalf("net.DialTimeout: %v", err)
	}
	defer tcpConn.Close()
	if _, err := io.WriteString(tcpConn, "FXTK V1120\n"); err != nil {
		t.Fatalf("write FXTK V1120: %v", err)
	}
	line, err := bufio.NewReader(tcpConn).ReadBytes('\n')
	if err != nil {
		t.Fatalf("read FXTK V1120: %v", err)
	}
	var tcpPayload map[string]any
	if err := json.Unmarshal(line, &tcpPayload); err != nil {
		t.Fatalf("unmarshal FXTK V1120: %v", err)
	}
	if tcpPayload["all_invariants_verified"] != true || tcpPayload["version"] != "v1.12.0" ||
		tcpPayload["v1120_audit_digest_sha256"] != srv.Book.V1120Unification.AuditDigestSHA256 {
		t.Fatalf("unexpected FXTK V1120 payload: %+v", tcpPayload)
	}
}
