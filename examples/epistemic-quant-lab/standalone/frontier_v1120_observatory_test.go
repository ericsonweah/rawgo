package standalone

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/live"
)

func TestRunFrontierV1120EvaluationBitExactDeterminismAndObservatory10Panels(t *testing.T) {
	ledStand := ledger.NewEngine()
	ledMVC := ledger.NewEngine()

	req := FrontierV1120Request{
		RunID:                  "unit-v1120-99",
		Currency:               "USD",
		PortfolioNotionalMinor: 5_000_000,
		FVMGridN:               32,
		SDPDirection:           "NT",
	}

	repStand, err := RunFrontierV1120Evaluation("standalone", ledStand, req)
	if err != nil {
		t.Fatalf("RunFrontierV1120Evaluation standalone: %v", err)
	}
	repMVC, err := ExecuteFrontierV1120Suite("mvc", ledMVC, req)
	if err != nil {
		t.Fatalf("ExecuteFrontierV1120Suite mvc: %v", err)
	}

	if !repStand.AllTracksCertifiedOK || !repMVC.AllTracksCertifiedOK {
		t.Fatalf("expected AllTracksCertifiedOK=true:\nstandalone=%+v\nmvc=%+v", repStand, repMVC)
	}

	// Track 1: Freudenthal Suspension, K(G,n) Representability & Cup-Product Ring (gentzen v0.10.0)
	if repStand.FreudenthalMaxSphereDim != 5 ||
		!repStand.PinSnIsomorphicZOK ||
		repStand.Pi4S3ZMod2Label != "Z/2Z" ||
		repStand.Pi4S3ElementOrder != 2 ||
		repStand.FreudenthalDegreeSample != 3 ||
		!repStand.FreudenthalDegreePreservedOK ||
		!repStand.EMDeloopingAndBijectionOK ||
		repStand.EMRP2H2ZCardinality != 2 ||
		!reflect.DeepEqual(repStand.CP2Betti, []int{1, 0, 1, 0, 1}) ||
		!reflect.DeepEqual(repStand.WedgeS2S4Betti, []int{1, 0, 1, 0, 1}) ||
		repStand.CP2CupSquareCoeff != 1 ||
		repStand.WedgeS2S4CupSquareCoeff != 0 ||
		!repStand.CP2VsWedgeS2S4SeparatedOK ||
		!repStand.TorusExteriorAlgebraOK ||
		!repStand.FreudenthalCupRingSuiteOK {
		t.Fatalf("Track 1 Freudenthal / K(G,n) / Cup-Product Ring failed: %+v", repStand)
	}

	// Track 2: Knuth-Bendix Non-Abelian Group & Unfailing Abelian Completion (knuthbendix v0.2.0)
	if repStand.KBGroupRuleCount != 10 ||
		!repStand.KBGroupConvergentOK ||
		!repStand.KBInvProductAntiHomOK ||
		repStand.KBInvProductNormalForm != "mul(i(y), i(x))" ||
		!repStand.KBRightInverseDerivedOK ||
		!repStand.KBGroupNonAbelianPreservedOK ||
		repStand.KBAbelianUnfailingMode != "unfailing_ordered_trs" ||
		repStand.KBAbelianOrderedEqCount <= 0 ||
		!repStand.KBAbelianWordDecidedOK ||
		!repStand.KnuthBendixCertifiedOK {
		t.Fatalf("Track 2 Knuth-Bendix Group & Unfailing Abelian Completion failed: %+v", repStand)
	}

	// Track 3: Inductive Miner, Sound Petri Workflow Net & A* Alignment Conformance (processmine v0.2.0)
	if !strings.Contains(repStand.ProcessTreeExpr, "Submit") ||
		repStand.WorkflowNetPlaceCount < 6 ||
		repStand.WorkflowNetTransitionCount < 8 ||
		!repStand.WorkflowNetSoundOK ||
		repStand.ConformanceCaseCount != 9 ||
		repStand.ConformanceConformantCases != 5 ||
		repStand.ConformanceDeviantCases != 4 ||
		!(repStand.ConformanceFitness > 0.90 && repStand.ConformanceFitness < 1.0) ||
		!(repStand.ConformancePrecision > 0.70) ||
		repStand.PrimarySLABottleneck != "LiquidityLock" ||
		!repStand.ProcessMiningCertifiedOK {
		t.Fatalf("Track 3 Inductive Miner / A* Alignment Conformance failed: %+v", repStand)
	}

	// Track 4: Primal-Dual SDP, Nearest PSD Correlation Repair & SOS Gram Certificate (sdp v0.2.0)
	if repStand.SDPDirection != "NT" ||
		repStand.SDPPrimalDualIterations <= 0 ||
		!(repStand.SDPPrimalDualRelGap < 1e-8) ||
		!repStand.SDPPrimalDualKKTOK ||
		!(repStand.CorrInputMinEigenvalue < -0.20) ||
		!(repStand.CorrOutputMinEigenvalue >= 0.02-1e-7) ||
		!(repStand.CorrMaxUnitDiagDefect < 1e-7) ||
		len(repStand.CorrRepairedMatrix) != 4 ||
		!repStand.CorrValidOK ||
		repStand.SOSGramBasisSize < 4 ||
		repStand.SOSSquareFactorCount < 3 ||
		!(repStand.SOSMaxCoeffDefect < 1e-7) ||
		!repStand.SOSCertifiedOK ||
		!repStand.SDPCertifiedOK {
		t.Fatalf("Track 4 Primal-Dual SDP / Correlation Repair / SOS Gram failed: %+v", repStand)
	}

	// Track 5: Knight-Ruiz-Ucar l2 + Normalized-Gap Restarted PDHG (pdhg v0.2.0)
	if repStand.RPDHGLPRestarts <= 0 ||
		!(repStand.RPDHGLPKKTResidual < 1e-8) ||
		!(repStand.RPDHGLPKKTSpeedup > 1000.0) ||
		len(repStand.RPDHGLPKKTHistory) < 2 ||
		len(repStand.BaselineLPKKTHistory) < 2 ||
		!(repStand.RPDHGBoxQPKKTResidual < 1e-8) ||
		len(repStand.RPDHGMarkowitzWeights) != 4 ||
		!repStand.RPDHGCertifiedOK {
		t.Fatalf("Track 5 Restarted PDHG >1000x KKT speedup & BoxQP failed: %+v", repStand)
	}

	// Track 6: 2D MUSCL-HLLC Cylindrical Blast & Audusse Shallow-Water (fvm v0.2.0)
	if repStand.FVMGridN != 32 ||
		repStand.Euler2DSteps <= 0 ||
		!(repStand.Euler2DMassDefect < 1e-12) ||
		!(repStand.Euler2DEnergyDefect < 1e-12) ||
		!(repStand.Euler2DD4SymmetryDefect < 1e-12) ||
		!repStand.Euler2DPositivityOK ||
		len(repStand.Euler2DDensityField) != 32*32 ||
		!(repStand.SWELakeAtRestResidual < 1e-14) ||
		!repStand.SWELakeAtRestCPropertyOK ||
		repStand.SWEDamBreakSteps <= 0 ||
		!(repStand.SWEDamBreakVolumeDefect < 1e-12) ||
		len(repStand.SWE2DSurfaceEtaField) != 32*32 ||
		!repStand.FVM2DCertifiedOK {
		t.Fatalf("Track 6 2D MUSCL-HLLC Euler & Audusse SWE failed: %+v", repStand)
	}

	// Track 7: Stochastic Benders (benders v0.2.0) & Basel III IRB/LEV30/LEX + sese.023 DvP Hold (ledger v0.13.0)
	if repStand.BendersFeasibilityCuts <= 0 ||
		repStand.BendersOptimalityCuts <= 0 ||
		!(repStand.BendersOptimalityGap < 1e-8) ||
		!repStand.BendersExtensiveVerifiedOK ||
		repStand.IRBCreditRWAMinor <= 0 ||
		repStand.IRBPillar1CapitalMinor <= 0 ||
		len(repStand.IRBAuditHashHex) != 64 ||
		repStand.LEV30RatioBps < 375 ||
		!repStand.LEV30AndLEXCompliantOK ||
		repStand.DvPSettledISIN != "US0378331005" ||
		repStand.DvPSettledUnits != 4_000 ||
		len(repStand.DvPSese025XMLSHA256Hex) != 64 ||
		!repStand.DvPAtomicPrincipalSafeOK ||
		repStand.TotalV1120CapitalHoldMinor <= 0 ||
		repStand.TotalV1120CapitalHoldMinor != repStand.IRBPillar1CapitalMinor+repStand.IRBCET1ShortfallMinor ||
		repStand.SeedCashMinor-repStand.TotalV1120CapitalHoldMinor != repStand.PostHoldCashMinor ||
		!repStand.LedgerConservationVerifiedOK {
		t.Fatalf("Track 7 Stochastic Benders / Basel III IRB / DvP Hold failed: %+v", repStand)
	}

	if gotCash := ledStand.Balance("lab:standalone:v1120:unit-v1120-99:cash"); gotCash != repStand.PostHoldCashMinor {
		t.Fatalf("expected deterministic account lab:standalone:v1120:unit-v1120-99:cash balance=%d, got %d",
			repStand.PostHoldCashMinor, gotCash)
	}
	if gotHold := ledStand.Balance("lab:standalone:v1120:unit-v1120-99:hold"); gotHold != repStand.TotalV1120CapitalHoldMinor {
		t.Fatalf("expected deterministic account lab:standalone:v1120:unit-v1120-99:hold balance=%d, got %d",
			repStand.TotalV1120CapitalHoldMinor, gotHold)
	}
	if gotCashMVC := ledMVC.Balance("lab:mvc:v1120:unit-v1120-99:cash"); gotCashMVC != repMVC.PostHoldCashMinor {
		t.Fatalf("expected deterministic account lab:mvc:v1120:unit-v1120-99:cash balance=%d, got %d",
			repMVC.PostHoldCashMinor, gotCashMVC)
	}

	// Verify idempotency when re-running the exact same RunID against the same ledger
	repStandIdem, err := RunFrontierV1120Evaluation("standalone", ledStand, req)
	if err != nil {
		t.Fatalf("idempotent RunFrontierV1120Evaluation: %v", err)
	}
	if !reflect.DeepEqual(repStand, repStandIdem) {
		t.Fatalf("idempotent RunFrontierV1120Evaluation drifted:\nfirst=%+v\nsecond=%+v", repStand, repStandIdem)
	}

	normStand := repStand
	normMVC := repMVC
	normStand.Mode = ""
	normMVC.Mode = ""
	if !reflect.DeepEqual(normStand, normMVC) {
		t.Fatalf("standalone <-> mvc FrontierV1120Report not bit-exact:\nstand=%+v\nmvc=%+v", normStand, normMVC)
	}

	// Verify standalone HTTP GET & POST /api/lab/frontier-v1120 + 10-Panel Observatory HTML + 9th Workbench Tab + WCAG 2.2 AA 100/100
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

	getResp, err := http.Get(baseURL + "/api/lab/frontier-v1120")
	if err != nil {
		t.Fatalf("GET /api/lab/frontier-v1120: %v", err)
	}
	getBytes, _ := io.ReadAll(getResp.Body)
	getResp.Body.Close()
	if getResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/lab/frontier-v1120 status=%d: %s", getResp.StatusCode, string(getBytes))
	}
	var getRep FrontierV1120Report
	if err := json.Unmarshal(getBytes, &getRep); err != nil {
		t.Fatalf("unmarshal GET FrontierV1120Report: %v", err)
	}
	if !getRep.AllTracksCertifiedOK || !getRep.CP2VsWedgeS2S4SeparatedOK || !(getRep.RPDHGLPKKTSpeedup > 1000.0) {
		t.Fatalf("unexpected GET FrontierV1120Report: %+v", getRep)
	}

	rawBody, _ := json.Marshal(FrontierV1120Request{
		RunID:                  "http-v1120-hkm",
		Currency:               "USD",
		PortfolioNotionalMinor: 10_000_000,
		FVMGridN:               24,
		SDPDirection:           "HKM",
	})
	httpResp, err := http.Post(baseURL+"/api/lab/frontier-v1120", "application/json", bytes.NewReader(rawBody))
	if err != nil {
		t.Fatalf("POST /api/lab/frontier-v1120: %v", err)
	}
	respBytes, _ := io.ReadAll(httpResp.Body)
	httpResp.Body.Close()
	if httpResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/lab/frontier-v1120 status=%d: %s", httpResp.StatusCode, string(respBytes))
	}
	var httpRep FrontierV1120Report
	if err := json.Unmarshal(respBytes, &httpRep); err != nil {
		t.Fatalf("unmarshal POST FrontierV1120Report: %v", err)
	}
	if !httpRep.AllTracksCertifiedOK ||
		httpRep.SDPDirection != "HKM" ||
		httpRep.FVMGridN != 24 ||
		httpRep.SeedCashMinor-httpRep.TotalV1120CapitalHoldMinor != httpRep.PostHoldCashMinor {
		t.Fatalf("unexpected POST FrontierV1120Report: %+v", httpRep)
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
	for _, want := range []string{
		"RawGo v1.15.0 — Philosophical, Topological &amp; Quantitative Visual Observatory",
		"wave9-freudenthal-cupring-sdp-rpdhg-fvm2d",
		`id="panel-wave9-freudenthal-cupring-sdp-fvm2d"`,
		`id="panel-wave9-heading"`,
		`id="svg-freudenthal-cupring-kb"`,
		`id="canvas-sdp-rpdhg-fvm2d"`,
		`id="select-wave9-grid"`,
		`id="select-wave9-sdp-dir"`,
		`id="select-wave9-notional"`,
		`id="select-wave9-mode"`,
		`value="euler2d-rpdhg"`,
		`value="swe2d-sdp-capital"`,
		`id="btn-v1120-resolve"`,
		`id="v1120-live-status"`,
		`id="obs-v1120-bigint-conservation"`,
		"BigInt(data.total_v1120_capital_hold_minor_str)",
		"/api/lab/frontier-v1120",
	} {
		if !strings.Contains(obsHTML, want) {
			t.Fatalf("/lab/observatory missing expected Panel X marker %q", want)
		}
	}

	// Verify full SSR page WCAG 2.2 AA 100/100 score!
	pageA11y := live.AuditComponentHTML("obs-page-v1120", "observatory-11-panel-page", obsHTML)
	if !pageA11y.Passed || pageA11y.Score != 100 {
		t.Fatalf("expected 100/100 WCAG 2.2 AA score on full 11-panel /lab/observatory page, got %+v", pageA11y)
	}

	snap, err := BuildObservatorySnapshot("standalone", ledger.NewEngine())
	if err != nil {
		t.Fatalf("BuildObservatorySnapshot: %v", err)
	}
	if !snap.FrontierV1120.AllTracksCertifiedOK {
		t.Fatalf("expected Snapshot.FrontierV1120.AllTracksCertifiedOK=true, got %+v", snap.FrontierV1120)
	}
	comp := &ObservatoryLiveComponent{Mode: "standalone", Snapshot: snap}
	if err := comp.Mount(ctx, nil); err != nil {
		t.Fatalf("comp.Mount: %v", err)
	}
	if err := comp.SelectTab(ctx, live.Params{"tab": "wave9-freudenthal-cupring-sdp-rpdhg-fvm2d"}); err != nil {
		t.Fatalf("comp.SelectTab wave9: %v", err)
	}
	frag, err := comp.Render(ctx)
	if err != nil {
		t.Fatalf("comp.Render: %v", err)
	}
	a11y := live.AuditComponentHTML("obs-v1120-standalone", comp.Name(), string(frag))
	if !a11y.Passed || a11y.Score != 100 {
		t.Fatalf("expected 100/100 WCAG 2.2 AA score on 10-tab ObservatoryLiveComponent, got %+v", a11y)
	}
}
