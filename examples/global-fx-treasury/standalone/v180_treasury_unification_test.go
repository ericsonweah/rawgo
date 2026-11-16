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

	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/unified"
)

func TestStandaloneTreasuryV180UnificationAllPillarsAndDeterminism(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	tmpDir := t.TempDir()
	dbA := filepath.Join(tmpDir, "v180_a.sqlite")
	dbB := filepath.Join(tmpDir, "v180_b.sqlite")

	repA, err := ExecuteV180TreasuryUnification(ctx, dbA, "standalone", V180TreasuryUnificationRequest{})
	if err != nil {
		t.Fatalf("ExecuteV180TreasuryUnification(A): %v", err)
	}
	svcB := &TreasuryService{SQLitePath: dbB, Mode: "mvc"}
	repB, err := svcB.ExecuteV180TreasuryUnification(ctx, V180TreasuryUnificationRequest{})
	if err != nil {
		t.Fatalf("TreasuryService.ExecuteV180TreasuryUnification(B): %v", err)
	}

	// Verify idempotent re-execution against an already populated SQLite WAL database.
	repAReplay, err := ExecuteV180TreasuryUnification(ctx, dbA, "standalone", V180TreasuryUnificationRequest{})
	if err != nil {
		t.Fatalf("ExecuteV180TreasuryUnification(A replay): %v", err)
	}
	if !reflect.DeepEqual(repA, repAReplay) {
		t.Fatalf("v1.8.0 report is not idempotent across repeated runs on the same SQLite file")
	}

	// Verify 100% bit-exact determinism after normalizing Mode.
	normB := *repB
	normB.Mode = repA.Mode
	if !reflect.DeepEqual(repA, &normB) {
		rawA, _ := json.MarshalIndent(repA, "", "  ")
		rawB, _ := json.MarshalIndent(&normB, "", "  ")
		t.Fatalf("v1.8.0 report is not bit-exact deterministic across standalone and mvc modes:\nA=%s\nB=%s", string(rawA), string(rawB))
	}
	if !repA.AllInvariantsVerified || repA.AuditDigestSHA256 == "" || repA.AuditDigestSHA256 != repB.AuditDigestSHA256 {
		t.Fatalf("expected AllInvariantsVerified=true and matching AuditDigestSHA256, got A=%+v", repA)
	}

	// Pillar 1: Basel III MAR50 SA-CVA + OPE25 SMA + Multilateral Netting + ISO 20022 camt.053.001.10.
	p1 := repA.BaselNettingAndCamt053
	if p1.SACVA == nil ||
		p1.SACVA.DeltaSACVACapitalMinor <= 0 || p1.SACVA.VegaSACVACapitalMinor <= 0 ||
		p1.SACVA.TotalSACVACapitalMinor <= 0 || p1.SACVAHedgeSavedMinor <= 0 ||
		p1.UnhedgedSACVACapitalMinor <= p1.SACVA.TotalSACVACapitalMinor {
		t.Fatalf("unexpected Basel MAR50 SA-CVA report: %+v (unhedged=%d saved=%d)",
			p1.SACVA, p1.UnhedgedSACVACapitalMinor, p1.SACVAHedgeSavedMinor)
	}
	if p1.SMAOpRisk == nil || p1.SMAOpRisk.BIMinor <= 0 || p1.SMAOpRisk.BICMinor <= 0 ||
		p1.SMAOpRisk.LossComponentMinor <= 0 || p1.SMAOpRisk.ORCMinor <= 0 {
		t.Fatalf("unexpected Basel OPE25 SMA operational risk report: %+v", p1.SMAOpRisk)
	}
	if !p1.MultilateralNettingPlan.CirculationReport.ComplementarySlacknessVerified ||
		!p1.MultilateralNettingPlan.CirculationReport.FlowConservationVerified ||
		!p1.MultilateralNettingPlan.CirculationReport.StrongDualityZeroGapVerified ||
		p1.MultilateralNettingPlan.CompressionBps <= 5000 ||
		p1.MultilateralNettingPlan.FundingCostSavedMinor <= 0 ||
		!p1.DirectCirculation.ComplementarySlacknessVerified ||
		!p1.DirectCirculation.StrongDualityZeroGapVerified {
		t.Fatalf("unexpected mincostflow multilateral netting plan: %+v", p1.MultilateralNettingPlan)
	}
	if !p1.Camt053V10.Balanced || !p1.Camt053V10.ThreeWayReconciled ||
		!p1.Camt053V10.JournalVerified || p1.Camt053V10.UnmatchedCount != 0 ||
		!p1.Camt053V10.TamperedCLBDRejected ||
		!strings.Contains(p1.Camt053V10.CanonicalXML, ledger.ISO20022Camt053V10Namespace) {
		t.Fatalf("unexpected ISO 20022 camt.053.001.10 reconciliation: %+v", p1.Camt053V10)
	}

	// Pillar 2: SQLite v0.15.0 (MERGE INTO + Morsel Parallel Agg + PGQ MATCH) + OLAP + FM-Index + Succinct.
	p2 := repA.LakehouseGraphAndSuccinct
	if !strings.Contains(p2.MergeExplainStep, "MERGE INTO") || p2.MergeAffectedRows != 4 || len(p2.MergedPositions) != 3 {
		t.Fatalf("unexpected SQLite v0.15.0 MERGE INTO telemetry: step=%q affected=%d rows=%+v",
			p2.MergeExplainStep, p2.MergeAffectedRows, p2.MergedPositions)
	}
	if !p2.MorselParityVerified || p2.MorselRowsScanned != 64 || p2.MorselGroupCount != 4 || len(p2.MorselGroups) != 4 {
		t.Fatalf("unexpected SQLite v0.15.0 morsel parallel scan/agg: %+v", p2)
	}
	if p2.PGQMatchCount < 3 || p2.PGQMinFeePath == nil || p2.PGQMinFeePath.TotalFeeBps != 6 ||
		p2.PGQMaxCapacityPath == nil || p2.PGQMaxCapacityPath.BottleneckCapacityMinor < 10_500_000_00 {
		t.Fatalf("unexpected SQLite v0.15.0 SQL/PGQ graph path match: count=%d minFee=%+v maxCap=%+v",
			p2.PGQMatchCount, p2.PGQMinFeePath, p2.PGQMaxCapacityPath)
	}
	if sqliteBin, lookErr := exec.LookPath("sqlite3"); lookErr == nil {
		out, cmdErr := exec.CommandContext(ctx, sqliteBin, dbA, "PRAGMA integrity_check;").CombinedOutput()
		if cmdErr != nil || strings.TrimSpace(string(out)) != "ok" {
			t.Fatalf("/usr/bin/sqlite3 PRAGMA integrity_check failed: err=%v out=%s", cmdErr, string(out))
		}
	}
	if p2.CubeRollupCuboids != 4 || p2.CubeFullCuboids != 8 || p2.CubeGrandTotalUSD <= 0 ||
		p2.HLLExactDistinct != 320 || p2.HLLEstimatedDistinct < 300 ||
		p2.DDSketchP99SpreadBps < p2.DDSketchP50SpreadBps ||
		p2.LateMatSelectedRows <= 0 || p2.LateMatPayloadCellsMaterialize >= p2.LateMatInputRows*3 {
		t.Fatalf("unexpected OLAP v0.2.0 cube/sketches/late-materialization telemetry: %+v", p2)
	}
	if len(p2.WaveletFMLocatedUETROffsets) != len(p1.Camt053V10.BookedUETRs) || !p2.WaveletFMExtractVerified ||
		p2.BidiFMExtendUETRMatches != len(p1.Camt053V10.BookedUETRs)+p1.Camt053V10.IgnoredPendingCount ||
		p2.BidiFMOneMismatchHits < 1 ||
		!p2.SuccinctRankSelectExactOK || p2.SuccinctRMQMinBufferMinor <= 0 || !p2.LOUDSTopologyVerified {
		t.Fatalf("unexpected FM-Index v0.2.0 / Succinct v0.2.0 telemetry: %+v", p2)
	}

	// Pillar 3: HSM Transit Vault + Symbolic Cedar ABAC Diff + RFC 9162 Transparency Log + Auth v0.14.0.
	p3 := repA.ZeroTrustAndSupplyChain
	if !p3.TransitConvergentEqualityOK || !p3.TransitContextIsolationOK ||
		p3.TransitRotatedVersion != 2 || !p3.TransitRewrapUpgradedToV2OK ||
		!p3.TransitMinVersionTrimRejectedOK || !p3.TransitDualPQVerifiedOK || !p3.TransitDualPQForgeryRejected ||
		!p3.LeaseChildTTLClampedToParentOK || p3.LeaseCascadeRevokedCount != 3 {
		t.Fatalf("unexpected Vault v0.2.0 transit/lease telemetry: %+v", p3)
	}
	if !p3.CedarAuthorizedWireAllowed || !p3.CedarOverLimitWireDenied ||
		!p3.CedarSanctionsForbidOverrodeOK || !p3.CedarRefactorEquivalent ||
		p3.CedarRefactorNewlyPermitted != 0 || p3.CedarEscalationDetectedCount == 0 ||
		!p3.CedarSymbolicCrossVerified {
		t.Fatalf("unexpected Policy v0.2.0 Cedar ABAC / symbolic diff telemetry: %+v", p3)
	}
	if p3.TLogTreeSize != 4 || !p3.TLogInclusionVerified || !p3.TLogConsistencyVerified ||
		!p3.TLogCheckpointDualPQVerified || !p3.VEXAdmitted || !p3.VEXUnattestedBlockedOK {
		t.Fatalf("unexpected SBOM v0.2.0 RFC 9162 transparency / VEX gate telemetry: %+v", p3)
	}
	if !p3.PRFWrapRotateUnwrapExactOK || !p3.PRFTamperRejectedOK ||
		!p3.RARTransactionVerifiedOK || !p3.RARAmountTamperRejectedOK || !p3.RARUETRReplayRejectedOK ||
		p3.RFC9470ChallengeStatusCode != http.StatusUnauthorized ||
		!p3.CAEPIngestedVerifiedOK || !p3.CAEPRevocationEnforcedOK ||
		len(p3.SelectiveMerkleDisclosedClaims) != 2 || p3.SelectiveMerkleUndisclosedLeaks != 0 ||
		!p3.SelectiveMerkleVerifiedOK || !p3.SelectiveMerkleTamperRejectedOK {
		t.Fatalf("unexpected Auth v0.14.0 PRF/RAR-DPoP/StepUp/CAEP/Merkle telemetry: %+v", p3)
	}

	// Pillar 4: Mechanical-Sympathy DiamondPipeline + TL2 STM + Systematic Raptor Fountain Replication.
	p4 := repA.MechanicalSympathyAndRaptor
	if p4.DiamondEventsPublished <= 0 || p4.DiamondBusinessCursor != int64(p4.DiamondEventsPublished-1) ||
		p4.DiamondBarrierOrderViolations != 0 || p4.DiamondCommittedVolumeMinor <= 0 {
		t.Fatalf("unexpected Disruptor v0.2.0 DiamondPipeline telemetry: %+v", p4)
	}
	if p4.STMNostroCurrencies != 4 || !p4.STMOverdraftRollbackVerified || !p4.STMAlwaysInvariantEnforced {
		t.Fatalf("unexpected STM v0.2.0 Nostro TMap / AlwaysInvariant telemetry: %+v", p4)
	}
	if !p4.RaptorPreCodeVerified || p4.RaptorErasureLossPercent != 50 ||
		p4.RaptorSystematicErasedCount <= 0 || !p4.RaptorExactBlockRecovered {
		t.Fatalf("unexpected Fountain v0.2.0 Systematic Raptor 50%% erasure recovery telemetry: %+v", p4)
	}
}

func TestStandaloneTreasuryServerV180HTTPWSTCP(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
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

	// 1. POST /api/treasury/v180-unification with empty JSON {}
	postResp, err := http.Post(baseURL+"/api/treasury/v180-unification", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("POST /api/treasury/v180-unification: %v", err)
	}
	bodyPost, _ := io.ReadAll(postResp.Body)
	postResp.Body.Close()
	if postResp.StatusCode != http.StatusOK {
		t.Fatalf("POST status=%d body=%s", postResp.StatusCode, string(bodyPost))
	}

	// 2. GET /api/treasury/v180-unification must match POST {} byte-for-byte
	getResp, err := http.Get(baseURL + "/api/treasury/v180-unification")
	if err != nil {
		t.Fatalf("GET /api/treasury/v180-unification: %v", err)
	}
	bodyGet, _ := io.ReadAll(getResp.Body)
	getResp.Body.Close()
	if string(bodyPost) != string(bodyGet) {
		t.Fatalf("POST {} vs GET mismatch:\nPOST=%s\nGET=%s", string(bodyPost), string(bodyGet))
	}

	// 3. POST /api/treasury/v180-unification with custom portfolio parameters
	customBody := `{"portfolio_id":"CUSTOM-V180-DESK","nostro_funding_cost_bps":22,"raptor_erasure_loss_percent":50}`
	custResp, err := http.Post(baseURL+"/api/treasury/v180-unification", "application/json", bytes.NewBufferString(customBody))
	if err != nil {
		t.Fatalf("POST custom v180-unification: %v", err)
	}
	var custRep V180TreasuryUnificationReport
	if err := json.NewDecoder(custResp.Body).Decode(&custRep); err != nil {
		custResp.Body.Close()
		t.Fatalf("decode custom v1.8.0 report: %v", err)
	}
	custResp.Body.Close()
	if custResp.StatusCode != http.StatusOK || !custRep.AllInvariantsVerified ||
		custRep.Request.PortfolioID != "CUSTOM-V180-DESK" ||
		custRep.Request.NostroFundingCostBps != 22 {
		t.Fatalf("unexpected custom POST v1.8.0 report: %+v", custRep)
	}

	// 4. WebSocket treasury.v180_unification on /ws/treasury (and /ws)
	for _, wsPath := range []string{"/ws/treasury", "/ws"} {
		wsClient, err := unified.DialWS(ctx, "ws://"+srv.Addr()+wsPath, unified.DefaultWSClientConfig())
		if err != nil {
			t.Fatalf("DialWS(%s): %v", wsPath, err)
		}
		wsOut, err := wsClient.Call(ctx, "treasury.v180_unification", map[string]any{"probe": "v180"})
		_ = wsClient.Close(unified.CloseNormalClosure, "done")
		wsJSON, _ := json.Marshal(wsOut)
		if err != nil || !strings.Contains(string(wsJSON), `"all_invariants_verified":true`) ||
			!strings.Contains(string(wsJSON), `"version":"v1.8.0"`) {
			t.Fatalf("WS Call(%s, treasury.v180_unification) failed: err=%v out=%s", wsPath, err, string(wsJSON))
		}
	}

	// 5. Custom TCP "FXTK V180"
	tcpConn, err := net.DialTimeout("tcp", srv.Addr(), 5*time.Second)
	if err != nil {
		t.Fatalf("net.DialTimeout: %v", err)
	}
	defer tcpConn.Close()
	if _, err := io.WriteString(tcpConn, "FXTK V180\n"); err != nil {
		t.Fatalf("write FXTK V180: %v", err)
	}
	line, err := bufio.NewReader(tcpConn).ReadBytes('\n')
	if err != nil {
		t.Fatalf("read FXTK V180: %v", err)
	}
	var tcpPayload map[string]any
	if err := json.Unmarshal(line, &tcpPayload); err != nil {
		t.Fatalf("unmarshal FXTK V180: %v", err)
	}
	if tcpPayload["all_invariants_verified"] != true || tcpPayload["version"] != "v1.8.0" {
		t.Fatalf("unexpected FXTK V180 payload: %+v", tcpPayload)
	}
}
