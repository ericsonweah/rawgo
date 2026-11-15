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

func TestStandaloneTreasuryV170UnificationAllPillarsAndDeterminism(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	tmpDir := t.TempDir()
	dbA := filepath.Join(tmpDir, "v170_a.sqlite")
	dbB := filepath.Join(tmpDir, "v170_b.sqlite")

	repA, err := ExecuteV170TreasuryUnification(ctx, dbA, "standalone", V170UnificationRequest{})
	if err != nil {
		t.Fatalf("ExecuteV170TreasuryUnification(A): %v", err)
	}
	repB, err := ExecuteV170TreasuryUnification(ctx, dbB, "mvc", V170UnificationRequest{})
	if err != nil {
		t.Fatalf("ExecuteV170TreasuryUnification(B): %v", err)
	}

	// Verify 100% bit-exact determinism after normalizing Mode.
	normB := *repB
	normB.Mode = repA.Mode
	if !reflect.DeepEqual(repA, &normB) {
		rawA, _ := json.MarshalIndent(repA, "", "  ")
		rawB, _ := json.MarshalIndent(&normB, "", "  ")
		t.Fatalf("v1.7.0 report is not bit-exact deterministic across runs:\nA=%s\nB=%s", string(rawA), string(rawB))
	}
	if !repA.AllInvariantsVerified || repA.AuditDigestSHA256 == "" || repA.AuditDigestSHA256 != repB.AuditDigestSHA256 {
		t.Fatalf("expected AllInvariantsVerified=true and matching AuditDigestSHA256, got A=%+v", repA)
	}

	// Pillar A: Basel III SRP31 IRRBB, BCP40 LCR, NSF30 NSFR & ISO 20022 pacs.009.001.10 COVE.
	irrbb := repA.BaselAndSettlement.IRRBB
	if irrbb == nil || len(irrbb.Scenarios) != 6 || irrbb.OutlierThresholdBps != 1500 || irrbb.OutlierBreached || irrbb.MaxEVELossMinor <= 0 {
		t.Fatalf("unexpected IRRBB report: %+v", irrbb)
	}
	lcr := repA.BaselAndSettlement.LCR
	if lcr == nil || !lcr.Compliant || lcr.LCRBps < ledger.LCRMinimumComplianceBps || lcr.EligibleHQLAMinor <= lcr.NetCashOutflowsMinor {
		t.Fatalf("unexpected Basel LCR report: %+v", lcr)
	}
	nsfr := repA.BaselAndSettlement.NSFR
	if nsfr == nil || !nsfr.Compliant || nsfr.NSFRBps < ledger.NSFRMinimumComplianceBps || nsfr.AvailableStableFundingMinor <= nsfr.RequiredStableFundingMinor {
		t.Fatalf("unexpected Basel NSFR report: %+v", nsfr)
	}
	pacs := repA.BaselAndSettlement.Pacs009V10
	if !pacs.TrialBalanceOK || !pacs.BalanceSheetBalanced || !pacs.IdempotentReplayOK ||
		pacs.SettlementMethod != "COVE" || pacs.TotalSettledMinor != 25_000_000_00 ||
		!strings.Contains(pacs.CanonicalXML, ledger.ISO20022Pacs009V10Namespace) ||
		!strings.Contains(pacs.CanonicalXML, "<UndrlygCstmrCdtTrf>") {
		t.Fatalf("unexpected pacs.009.001.10 COVE settlement: %+v", pacs)
	}

	// Pillar B: L3 CLOB (Iceberg + STP + Microprice/OFI + VWAP) & FBA / Treasury / VCG Auctions.
	mp := repA.MicrostructureAndAuctions
	if !mp.IcebergReplenished || mp.IcebergRemainingDisplay != 800_000 || mp.IcebergRemainingHidden != 1_500_000 {
		t.Fatalf("unexpected L3 Iceberg state: display=%d hidden=%d replenished=%v",
			mp.IcebergRemainingDisplay, mp.IcebergRemainingHidden, mp.IcebergReplenished)
	}
	if mp.STPTriggeredCount != 1 || mp.STPMakerCanceledQty != 500_000 || !mp.ModifiedQueuePreservedOK {
		t.Fatalf("unexpected L3 STP / ModifyOrder state: %+v", mp)
	}
	if mp.Microstructure.SpreadTicks <= 0 || mp.Microstructure.MicropriceTicks <= float64(mp.Microstructure.BestBidTicks) ||
		mp.Microstructure.MicropriceTicks >= float64(mp.Microstructure.BestAskTicks) || len(mp.Microstructure.LevelOFI) != 5 {
		t.Fatalf("unexpected L3 microstructure analytics: %+v", mp.Microstructure)
	}
	if !mp.VWAPSweep.FullyFillable || mp.VWAPSweep.FilledQty != 2_500_000 || mp.VWAPSweep.HiddenInclusiveVWAPTicks > mp.VWAPSweep.VWAPTicks {
		t.Fatalf("unexpected L3 VWAP execution sweep: %+v", mp.VWAPSweep)
	}
	if !mp.FrequentBatchAuction.Cleared || !mp.FrequentBatchAuction.ExactConservationOK || mp.FrequentBatchAuction.ClearingPriceTicks != 10852 {
		t.Fatalf("unexpected FrequentBatchAuction outcome: %+v", mp.FrequentBatchAuction)
	}
	if mp.DealerCapTrimmedUnits <= 0 || mp.TreasurySinglePrice.MaxAwardPerBidder != 350_000_000 ||
		mp.TreasurySinglePrice.StopOutRateBps != mp.TreasuryMultiplePrice.StopOutRateBps {
		t.Fatalf("unexpected Multi-Unit Treasury Auction outcome: single=%+v multi=%+v trimmed=%d",
			mp.TreasurySinglePrice, mp.TreasuryMultiplePrice, mp.DealerCapTrimmedUnits)
	}
	if !mp.VCGVerification.IndividuallyRational || !mp.VCGVerification.IncentiveCompatible ||
		!mp.VCGVerification.NoPositiveTransfers || mp.VCGVerification.MaxUnilateralRegret != 0 {
		t.Fatalf("unexpected VCG truthfulness verification: %+v", mp.VCGVerification)
	}

	// Pillar C: SQLite v0.14.0 (DPccp + Vectorized Bloom Hash Join + ASOF JOIN), Parquet SBBF, Roaring64, Erasure LRC.
	lp := repA.LakehouseAndAnalytics
	if lp.DPccpConnectedSubgraphs != 11 || len(lp.DPccpLeafOrder) != 4 {
		t.Fatalf("unexpected DPccp plan: subgraphs=%d leaves=%v", lp.DPccpConnectedSubgraphs, lp.DPccpLeafOrder)
	}
	if lp.VectorizedBloomJoinStats.MatchedRows != 8 || lp.VectorizedBloomJoinStats.BloomFilteredRows <= 0 {
		t.Fatalf("unexpected VectorizedBloomHashJoin stats: %+v", lp.VectorizedBloomJoinStats)
	}
	if !lp.AsofVectorizedParityOK || len(lp.AsofAlignedRows) != 4 || !strings.Contains(lp.AsofExplainPlanStep, "ASOF JOIN") {
		t.Fatalf("unexpected SQL ASOF JOIN result: step=%q parity=%v rows=%+v",
			lp.AsofExplainPlanStep, lp.AsofVectorizedParityOK, lp.AsofAlignedRows)
	}
	// Trade 901 @ 250us matches quote 102 @ 250us; Trade 902 @ 475us matches quote 102 @ 250us (NOT future quote 103 @ 500us!).
	if lp.AsofAlignedRows[0].QuoteID != 102 || lp.AsofAlignedRows[1].QuoteID != 102 ||
		lp.AsofAlignedRows[2].QuoteID != 202 || lp.AsofAlignedRows[3].QuoteID != 301 {
		t.Fatalf("ASOF JOIN violated pre-trade temporal causality: %+v", lp.AsofAlignedRows)
	}
	if sqliteBin, lookErr := exec.LookPath("sqlite3"); lookErr == nil {
		out, cmdErr := exec.CommandContext(ctx, sqliteBin, dbA, "PRAGMA integrity_check;").CombinedOutput()
		if cmdErr != nil || strings.TrimSpace(string(out)) != "ok" {
			t.Fatalf("/usr/bin/sqlite3 PRAGMA integrity_check failed: err=%v out=%s", cmdErr, string(out))
		}
	}
	if lp.ParquetTotalRowGroups != 4 || lp.ParquetZoneMapPruned != 2 || lp.ParquetBloomPruned != 1 ||
		lp.ParquetRowGroupsScanned != 1 || lp.ParquetRowsReturned != 1 {
		t.Fatalf("unexpected Parquet SBBF/ZoneMap pruning stats: %+v", lp)
	}
	if lp.Roaring64IntersectionCount == 0 || lp.Roaring64JaccardIndex <= 0 || lp.Roaring64JaccardIndex >= 1 {
		t.Fatalf("unexpected Roaring64 set analytics: %+v", lp)
	}
	if len(lp.WALLocalRepairPeersRead) != 3 || !lp.WALSilentCorruptionAudit.LocatedViaSyndrome ||
		!lp.WALSilentCorruptionAudit.Repaired || !lp.WALPostRepairExactMatch {
		t.Fatalf("unexpected Erasure LRC local repair / silent corruption scrub: %+v", lp)
	}

	// Pillar D: PQC ML-DSA-65 + Composite Hybrid PQ JWT + PQ-DPoP + HPKE + Recursive Path-ORAM + Rényi DP.
	zp := repA.ZeroTrustPQAndPrivacy
	if !zp.MLDSAVerifiedOK || zp.MLDSASignatureBytes != 3309 || zp.MLDSAPublicKeyBytes != 1952 {
		t.Fatalf("unexpected FIPS 204 ML-DSA-65 telemetry: %+v", zp)
	}
	if !zp.CompositeJWTAndDPoPOK || !zp.ClassicalOnlyForgeryReject || !zp.PQOnlyForgeryReject ||
		zp.HPKEEncapsulatedKeyBytes != 1120 || zp.HPKECiphertextBytes <= 0 {
		t.Fatalf("unexpected Composite PQ JWT + DPoP + HPKE telemetry: %+v", zp)
	}
	if !zp.ORAMObliviousReadsOK || !zp.ORAMActiveTamperRejected || zp.ORAMPlaintextServerLeaks != 0 ||
		zp.ORAMRecursionDepth < 3 || zp.ORAMClientPosMapBytes != 16 {
		t.Fatalf("unexpected Recursive Path-ORAM telemetry: %+v", zp)
	}
	if zp.RDPCompositions != 21 || !zp.RDPBudgetCompliant || zp.RDPApproxEpsilon <= 0 {
		t.Fatalf("unexpected Rényi DP accountant telemetry: %+v", zp)
	}
}

func TestStandaloneTreasuryServerV170HTTPWSTCP(t *testing.T) {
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

	// 1. POST /api/treasury/v170-unification with empty JSON {}
	postResp, err := http.Post(baseURL+"/api/treasury/v170-unification", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("POST /api/treasury/v170-unification: %v", err)
	}
	bodyPost, _ := io.ReadAll(postResp.Body)
	postResp.Body.Close()
	if postResp.StatusCode != http.StatusOK {
		t.Fatalf("POST status=%d body=%s", postResp.StatusCode, string(bodyPost))
	}

	// 2. GET /api/treasury/v170-unification must match POST {} byte-for-byte
	getResp, err := http.Get(baseURL + "/api/treasury/v170-unification")
	if err != nil {
		t.Fatalf("GET /api/treasury/v170-unification: %v", err)
	}
	bodyGet, _ := io.ReadAll(getResp.Body)
	getResp.Body.Close()
	if string(bodyPost) != string(bodyGet) {
		t.Fatalf("POST {} vs GET mismatch:\nPOST=%s\nGET=%s", string(bodyPost), string(bodyGet))
	}

	// 3. POST /api/treasury/v170-unification with custom portfolio parameters
	customBody := `{"portfolio_id":"CUSTOM-V170-ALM","pacs009_cover_minor":3000000000,"target_sweep_qty":2000000}`
	custResp, err := http.Post(baseURL+"/api/treasury/v170-unification", "application/json", bytes.NewBufferString(customBody))
	if err != nil {
		t.Fatalf("POST custom v170-unification: %v", err)
	}
	var custRep V170TreasuryUnificationReport
	if err := json.NewDecoder(custResp.Body).Decode(&custRep); err != nil {
		custResp.Body.Close()
		t.Fatalf("decode custom report: %v", err)
	}
	custResp.Body.Close()
	if custResp.StatusCode != http.StatusOK || !custRep.AllInvariantsVerified ||
		custRep.BaselAndSettlement.Pacs009V10.TotalSettledMinor != 30_000_000_00 ||
		custRep.MicrostructureAndAuctions.VWAPSweep.FilledQty != 2_000_000 {
		t.Fatalf("unexpected custom POST report: %+v", custRep)
	}

	// 4. WebSocket treasury.v170_unification
	wsClient, err := unified.DialWS(ctx, "ws://"+srv.Addr()+"/ws", unified.DefaultWSClientConfig())
	if err != nil {
		t.Fatalf("DialWS: %v", err)
	}
	wsOut, err := wsClient.Call(ctx, "treasury.v170_unification", map[string]any{"probe": "v170"})
	_ = wsClient.Close(unified.CloseNormalClosure, "done")
	wsJSON, _ := json.Marshal(wsOut)
	if err != nil || !strings.Contains(string(wsJSON), `"all_invariants_verified":true`) {
		t.Fatalf("WS Call(treasury.v170_unification) failed: err=%v out=%s", err, string(wsJSON))
	}

	// 5. Custom TCP "FXTK V170"
	tcpConn, err := net.DialTimeout("tcp", srv.Addr(), 5*time.Second)
	if err != nil {
		t.Fatalf("net.DialTimeout: %v", err)
	}
	defer tcpConn.Close()
	if _, err := io.WriteString(tcpConn, "FXTK V170\n"); err != nil {
		t.Fatalf("write FXTK V170: %v", err)
	}
	line, err := bufio.NewReader(tcpConn).ReadBytes('\n')
	if err != nil {
		t.Fatalf("read FXTK V170: %v", err)
	}
	var tcpPayload map[string]any
	if err := json.Unmarshal(line, &tcpPayload); err != nil {
		t.Fatalf("unmarshal FXTK V170: %v", err)
	}
	if tcpPayload["all_invariants_verified"] != true || tcpPayload["version"] != "v1.7.0" {
		t.Fatalf("unexpected FXTK V170 payload: %+v", tcpPayload)
	}
}
