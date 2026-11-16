package standalone

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/live"
)

func TestRunFrontierV1150EvaluationBitExactDeterminismAndObservatory11Panels(t *testing.T) {
	ledStand := ledger.NewEngine()
	ledMVC := ledger.NewEngine()

	req := FrontierV1150Request{
		RunID:                  "unit-v1150-101",
		Currency:               "USD",
		PortfolioNotionalMinor: 5_000_000,
		CavityLatticeSize:      33,
		OutputFloorRate:        0.725,
	}

	t0 := time.Now()
	repStand, err := RunFrontierV1150Evaluation("standalone", ledStand, req)
	elapsed := time.Since(t0)
	if err != nil {
		t.Fatalf("RunFrontierV1150Evaluation standalone: %v", err)
	}
	t.Logf("Panel XI RunFrontierV1150Evaluation elapsed: %v (AA-ADMM=%d vs Plain=%d [%.2fx], HS71=%d, Rosen=%d, CavitySteps=%d)",
		elapsed, repStand.AAADMMIterations, repStand.PlainADMMIterations, repStand.AAADMMSpeedup,
		repStand.SQPHS71Iterations, repStand.SQPRosenbrockIterations, repStand.LBMCavitySteps)

	repMVC, err := ExecuteFrontierV1150Suite("mvc", ledMVC, req)
	if err != nil {
		t.Fatalf("ExecuteFrontierV1150Suite mvc: %v", err)
	}

	if !repStand.AllCertified || !repStand.AllTracksCertifiedOK || !repMVC.AllCertified || !repMVC.AllTracksCertifiedOK {
		t.Fatalf("expected AllCertified && AllTracksCertifiedOK=true:\nstandalone=%+v\nmvc=%+v", repStand, repMVC)
	}

	// Track 1: Poincare Duality, Postnikov Towers & Whitehead Equivalence (gentzen v0.11.0)
	if !repStand.SphereS2PoincareOK ||
		!reflect.DeepEqual(repStand.TorusT2BettiZ, []int{1, 2, 1}) ||
		repStand.TorusT2IntersectionDetAbs != 1 ||
		!repStand.TorusT2IntegralPoincareOK ||
		!reflect.DeepEqual(repStand.Genus2Sigma2BettiZ, []int{1, 4, 1}) ||
		repStand.Genus2Sigma2EulerChar != -2 ||
		!repStand.Genus2Sigma2PoincareOK ||
		repStand.KleinOrientableZ ||
		repStand.KleinIntegralPoincareHolds ||
		!repStand.KleinMod2PoincareHolds ||
		!reflect.DeepEqual(repStand.KleinIntegralBetti, []int{1, 1, 0}) ||
		!reflect.DeepEqual(repStand.KleinMod2Betti, []int{1, 2, 1}) ||
		!reflect.DeepEqual(repStand.KleinH1Torsion, []int{2}) ||
		!reflect.DeepEqual(repStand.KleinH2CohomologyTorsion, []int{2}) ||
		repStand.PostnikovS2K3SteenrodExpr != "Sq^2(iota_2)" ||
		!reflect.DeepEqual(repStand.PostnikovS2Stage3BettiQ, []int{1, 0, 1, 0, 0}) ||
		!reflect.DeepEqual(repStand.PostnikovSplitKZ23BettiQ, []int{1, 0, 1, 1, 1}) ||
		repStand.PostnikovTwistedSq2Order != 2 ||
		!repStand.PostnikovNonSplitSeparatedOK ||
		!repStand.WhiteheadDeg1EquivOK ||
		!repStand.WhiteheadDeg2RationalOnlyOK ||
		!strings.Contains(repStand.WhiteheadDeg2ConeH2Label, "2") ||
		!repStand.GentzenV110CertifiedOK {
		t.Fatalf("Track 1 Poincare Duality / Postnikov / Whitehead failed: %+v", repStand)
	}

	// Track 2: Discrimination-Tree Automata Learning (angluin v0.2.0) & Infinite-State VASS Coverability (vass v0.2.0)
	if repStand.DFADiscTreeStates != 6 ||
		repStand.DFADiscTreeBinSearchMQs <= 0 ||
		!(repStand.DFAMQSpeedup > 2.5) ||
		repStand.MealyProtocolStates != 4 ||
		!repStand.AngluinCertifiedOK ||
		!repStand.VASSBatchTargetCoverableOK ||
		repStand.VASSBatchWitnessLen <= 0 ||
		!repStand.VASSMutexBreachUncoverableOK ||
		repStand.VASSAntichainBasisSize <= 0 ||
		!reflect.DeepEqual(repStand.VASSCounterBounds, []int{-1, -1, 1}) ||
		!repStand.VASSOmegaPumpVerifiedOK ||
		repStand.VASSFarkasPrunedReason != "nonnegative_farkas_violation" ||
		repStand.VASSModularGCDDivisor != 2 ||
		!repStand.VASSCertifiedOK {
		t.Fatalf("Track 2 Discrimination-Tree L* / Mealy / VASS Coverability failed: %+v", repStand)
	}

	// Track 3: Safeguarded AA-ADMM (admm v0.2.0), Filter-SQP + SOC (sqp v0.2.0) & D2Q9 MRT LBM CFD (lbm v0.2.0)
	if repStand.AAADMMIterations <= 0 ||
		!(repStand.AAADMMIterations*2 < repStand.PlainADMMIterations) ||
		!(repStand.AAADMMSpeedup > 2.0) ||
		!(repStand.AAADMMPrimalResidual < 1e-9) ||
		!(repStand.AAADMMDualResidual < 1e-9) ||
		repStand.AAADMMAcceptedSteps <= 0 ||
		len(repStand.AAADMMResidualCurve) != 6 ||
		len(repStand.PlainADMMResidualCurve) != 6 ||
		!repStand.AAADMMCertifiedOK ||
		!(repStand.SQPHS71KKTResidual < 1e-9) ||
		math.Abs(repStand.SQPHS71Objective-17.01401728915626) > 1e-6 ||
		len(repStand.SQPHS71KKTHistory) < 2 ||
		!(repStand.SQPRosenbrockKKTResidual < 1e-9) ||
		!(repStand.SQPRosenbrockObjective < 1e-12) ||
		!repStand.SQPCertifiedOK ||
		repStand.LBMCavitySize != 33 ||
		!(repStand.LBMCavityMassError < 1e-12) ||
		!(repStand.LBMCavityVortexX > 0.50 && repStand.LBMCavityVortexX < 0.72) ||
		!(repStand.LBMCavityVortexY > 0.62 && repStand.LBMCavityVortexY < 0.84) ||
		len(repStand.LBMCenterlineUxNorm) != 33 ||
		len(repStand.LBMCenterlineUyNorm) != 33 ||
		!(repStand.LBMPoiseuilleRelL2Err < 1e-3) ||
		!repStand.LBMCertifiedOK {
		t.Fatalf("Track 3 AA-ADMM / Filter-SQP / D2Q9 MRT LBM failed: %+v", repStand)
	}

	// Track 4: Basel III CRE40 SEC-IRBA + RBC25 72.5% Output Floor (ledger v0.14.0) & Cunningham NetworkSimplex (networksimplex v0.2.0)
	if repStand.NetworkSimplexNodes != 8 ||
		repStand.NetworkSimplexArcs != 14 ||
		repStand.NetworkSimplexOptimalCost != repStand.NetworkSimplexDualObjective ||
		!repStand.NetworkSimplexSlacknessOK ||
		repStand.SecEquityRWBps != 125_000 ||
		repStand.SecSeniorNonSTCRWBps != 1_500 ||
		repStand.SecSeniorSTCRWBps != 1_000 ||
		!repStand.SecSubordinationMonotoneOK ||
		len(repStand.SecAuditHashHex) != 64 ||
		repStand.OutputFloorRateBps != 7250 ||
		!repStand.OutputFloorBinding ||
		repStand.OutputFloorAddOnMinor <= 0 ||
		repStand.MDATriggerHeadroomBps <= 0 ||
		len(repStand.OutputFloorAuditHashHex) != 64 ||
		repStand.Colr016SurplusMinor <= 0 ||
		len(repStand.Colr016XMLSHA256Hex) != 64 ||
		!repStand.OutputFloorStackCertifiedOK ||
		repStand.TotalV1150CapitalHoldMinor <= 0 ||
		repStand.SeedCashMinor-repStand.TotalV1150CapitalHoldMinor != repStand.PostHoldCashMinor ||
		!repStand.LedgerConservationVerifiedOK {
		t.Fatalf("Track 4 NetworkSimplex / CRE40 SEC-IRBA / RBC25 Output Floor / Ledger Hold failed: %+v", repStand)
	}

	if gotCash := ledStand.Balance("lab:standalone:v1150:unit-v1150-101:cash"); gotCash != repStand.PostHoldCashMinor {
		t.Fatalf("expected deterministic account lab:standalone:v1150:unit-v1150-101:cash balance=%d, got %d",
			repStand.PostHoldCashMinor, gotCash)
	}
	if gotHold := ledStand.Balance("lab:standalone:v1150:unit-v1150-101:hold"); gotHold != repStand.TotalV1150CapitalHoldMinor {
		t.Fatalf("expected deterministic account lab:standalone:v1150:unit-v1150-101:hold balance=%d, got %d",
			repStand.TotalV1150CapitalHoldMinor, gotHold)
	}
	if gotCashMVC := ledMVC.Balance("lab:mvc:v1150:unit-v1150-101:cash"); gotCashMVC != repMVC.PostHoldCashMinor {
		t.Fatalf("expected deterministic account lab:mvc:v1150:unit-v1150-101:cash balance=%d, got %d",
			repMVC.PostHoldCashMinor, gotCashMVC)
	}

	// Verify idempotency when re-running the exact same RunID against the same ledger
	repStandIdem, err := RunFrontierV1150Evaluation("standalone", ledStand, req)
	if err != nil {
		t.Fatalf("idempotent RunFrontierV1150Evaluation: %v", err)
	}
	if !reflect.DeepEqual(repStand, repStandIdem) {
		t.Fatalf("idempotent RunFrontierV1150Evaluation drifted:\nfirst=%+v\nsecond=%+v", repStand, repStandIdem)
	}

	normStand := repStand
	normMVC := repMVC
	normStand.Mode = ""
	normMVC.Mode = ""
	if !reflect.DeepEqual(normStand, normMVC) {
		t.Fatalf("standalone <-> mvc FrontierV1150Report not bit-exact:\nstand=%+v\nmvc=%+v", normStand, normMVC)
	}

	// Verify standalone HTTP GET & POST /api/lab/frontier-wave10 + 11-Panel Observatory HTML + 10th Workbench Tab + WCAG 2.2 AA 100/100
	ctx := context.Background()
	srv, err := NewLabServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("NewLabServer: %v", err)
	}
	if err := srv.Start(ctx); err != nil {
		t.Fatalf("srv.Start: %v", err)
	}
	defer func() { _ = srv.Shutdown(ctx) }()

	baseURL := "http://" + srv.Addr()

	getResp, err := http.Get(baseURL + "/api/lab/frontier-wave10")
	if err != nil {
		t.Fatalf("GET /api/lab/frontier-wave10: %v", err)
	}
	getBytes, _ := io.ReadAll(getResp.Body)
	getResp.Body.Close()
	if getResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/lab/frontier-wave10 status=%d: %s", getResp.StatusCode, string(getBytes))
	}
	if !strings.Contains(string(getBytes), `"all_certified":true`) {
		t.Fatalf("GET /api/lab/frontier-wave10 missing all_certified:true: %s", string(getBytes))
	}
	var getRep FrontierV1150Report
	if err := json.Unmarshal(getBytes, &getRep); err != nil {
		t.Fatalf("unmarshal GET FrontierV1150Report: %v", err)
	}
	if !getRep.AllCertified || !getRep.AllTracksCertifiedOK || !getRep.OutputFloorBinding {
		t.Fatalf("unexpected GET FrontierV1150Report: %+v", getRep)
	}

	// POST transitional 50% floor & 41x41 D2Q9 lattice
	rawBody, _ := json.Marshal(FrontierV1150Request{
		RunID:                  "http-wave10-transitional",
		Currency:               "USD",
		PortfolioNotionalMinor: 10_000_000,
		CavityLatticeSize:      41,
		OutputFloorRate:        0.50,
	})
	httpResp, err := http.Post(baseURL+"/api/lab/frontier-wave10", "application/json", bytes.NewReader(rawBody))
	if err != nil {
		t.Fatalf("POST /api/lab/frontier-wave10: %v", err)
	}
	respBytes, _ := io.ReadAll(httpResp.Body)
	httpResp.Body.Close()
	if httpResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/lab/frontier-wave10 status=%d: %s", httpResp.StatusCode, string(respBytes))
	}
	var httpRep FrontierV1150Report
	if err := json.Unmarshal(respBytes, &httpRep); err != nil {
		t.Fatalf("unmarshal POST FrontierV1150Report: %v", err)
	}
	if !httpRep.AllCertified ||
		httpRep.LBMCavitySize != 41 ||
		httpRep.OutputFloorRateBps != 5000 ||
		httpRep.OutputFloorBinding ||
		httpRep.SeedCashMinor-httpRep.TotalV1150CapitalHoldMinor != httpRep.PostHoldCashMinor {
		t.Fatalf("unexpected POST FrontierV1150Report: %+v", httpRep)
	}

	obsResp, err := http.Get(baseURL + "/lab/observatory")
	if err != nil {
		t.Fatalf("GET /lab/observatory: %v", err)
	}
	obsBytes, _ := io.ReadAll(obsResp.Body)
	obsResp.Body.Close()
	obsHTML := string(obsBytes)
	if strings.Contains(obsHTML, "%!") {
		t.Fatalf("RenderObservatoryPageHTML contains fmt.Sprintf formatting defect: %%!")
	}
	// Count exact 11 observatory panel <section ... class="card" blocks (I through XI)
	if cardCount := strings.Count(obsHTML, `class="card"`); cardCount != 11 {
		t.Fatalf("expected exactly 11 observatory panel cards on /lab/observatory, got %d", cardCount)
	}
	for _, want := range []string{
		"RawGo v1.15.0 — Philosophical, Topological &amp; Quantitative Visual Observatory",
		"wave10-poincare-postnikov-vass-aaadmm-sqp-lbm",
		`id="panel-wave10-poincare-vass-aaadmm-sqp-lbm"`,
		`id="panel-wave10-heading"`,
		`id="svg-poincare-postnikov-vass"`,
		`id="svg-aaadmm-sqp-convergence"`,
		`id="svg-lbm-d2q9-cavity"`,
		`id="select-wave10-cavity"`,
		`id="select-wave10-floor"`,
		`id="select-wave10-notional"`,
		`id="btn-wave10-resolve"`,
		`id="v1150-live-status"`,
		`id="obs-v1150-bigint-conservation"`,
		"BigInt(data.total_v1150_capital_hold_minor_str)",
		"/api/lab/frontier-wave10",
	} {
		if !strings.Contains(obsHTML, want) {
			t.Fatalf("/lab/observatory missing expected Panel XI marker %q", want)
		}
	}

	// Verify full SSR 11-panel page WCAG 2.2 AA 100/100 score!
	pageA11y := live.AuditComponentHTML("obs-page-v1150", "observatory-11-panel-page", obsHTML)
	if !pageA11y.Passed || pageA11y.Score != 100 {
		t.Fatalf("expected 100/100 WCAG 2.2 AA score on full 11-panel /lab/observatory page, got %+v", pageA11y)
	}

	snap, err := BuildObservatorySnapshot("standalone", ledger.NewEngine())
	if err != nil {
		t.Fatalf("BuildObservatorySnapshot: %v", err)
	}
	if !snap.FrontierV1150.AllCertified {
		t.Fatalf("expected Snapshot.FrontierV1150.AllCertified=true, got %+v", snap.FrontierV1150)
	}
	comp := &ObservatoryLiveComponent{Mode: "standalone", Snapshot: snap}
	if err := comp.Mount(ctx, nil); err != nil {
		t.Fatalf("comp.Mount: %v", err)
	}
	if err := comp.SelectTab(ctx, live.Params{"tab": "wave10-poincare-postnikov-vass-aaadmm-sqp-lbm"}); err != nil {
		t.Fatalf("comp.SelectTab wave10: %v", err)
	}
	frag, err := comp.Render(ctx)
	if err != nil {
		t.Fatalf("comp.Render: %v", err)
	}
	a11y := live.AuditComponentHTML("obs-v1150-standalone", comp.Name(), string(frag))
	if !a11y.Passed || a11y.Score != 100 {
		t.Fatalf("expected 100/100 WCAG 2.2 AA score on 10-tab ObservatoryLiveComponent, got %+v", a11y)
	}
}
