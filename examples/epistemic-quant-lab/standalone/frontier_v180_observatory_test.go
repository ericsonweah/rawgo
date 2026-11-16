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

func TestRunFrontierV180EvaluationBitExactDeterminismAndObservatory9Panels(t *testing.T) {
	ledStand := ledger.NewEngine()
	ledMVC := ledger.NewEngine()

	req := FrontierV180Request{
		RunID:                  "unit-v180-88",
		Currency:               "USD",
		PortfolioNotionalMinor: 5_000_000,
		ConductivityContrast:   1e4,
		SodNumCells:            160,
		SodCFL:                 0.45,
	}

	repStand, err := RunFrontierV180Evaluation("standalone", ledStand, req)
	if err != nil {
		t.Fatalf("RunFrontierV180Evaluation standalone: %v", err)
	}
	repMVC, err := ExecuteFrontierV180Suite("mvc", ledMVC, req)
	if err != nil {
		t.Fatalf("ExecuteFrontierV180Suite mvc: %v", err)
	}

	if !repStand.AllTracksCertifiedOK || !repMVC.AllTracksCertifiedOK {
		t.Fatalf("expected AllTracksCertifiedOK=true:\nstandalone=%+v\nmvc=%+v", repStand, repMVC)
	}

	// Track 1: Synthetic Hopf Fibration, James Splitting & Serre Spectral Sequence (gentzen v0.9.0)
	if repStand.HopfInvariant != 1 ||
		repStand.HopfDegree2Invariant != 4 ||
		!repStand.HopfMeridianTransportOK ||
		!reflect.DeepEqual(repStand.HopfJoinS1S1Betti, []int{1, 0, 0, 1}) ||
		!repStand.JamesStage3SplittingOK ||
		repStand.HopfSerreD2Rank != 1 ||
		repStand.HopfSerreStabilizedPage != 3 ||
		!reflect.DeepEqual(repStand.HopfSerreTotalBetti, []int{1, 0, 0, 1}) ||
		repStand.TrivialSerreD2Rank != 0 ||
		!reflect.DeepEqual(repStand.TrivialSerreTotalBetti, []int{1, 1, 1, 1}) ||
		!repStand.HopfJamesSpectralSuiteOK {
		t.Fatalf("Track 1 Hopf / James / Serre Spectral Sequence failed: %+v", repStand)
	}

	// Track 2: Karp-Miller omega-Coverability, Farkas P-Invariants & Commoner Siphon-Trap Settlement Proof (petri v0.2.0)
	if !repStand.PvPSettlementLive ||
		repStand.PvPKBound != 1 ||
		repStand.PvPKarpMillerNodes < 4 ||
		repStand.PvPMinimalPInvariants < 4 ||
		repStand.PvPMinimalTInvariants < 1 ||
		repStand.PvPMinimalSiphons < 4 ||
		!repStand.PvPCommonerSiphonTrapOK ||
		!repStand.SplitLockDeadlockCaughtOK ||
		len(repStand.SplitLockViolatingSiphon) == 0 ||
		len(repStand.SplitLockDeadlockTrace) == 0 ||
		!repStand.VASSOmegaAcceleratedOK {
		t.Fatalf("Track 2 Karp-Miller / Farkas / Commoner Siphon-Trap failed: %+v", repStand)
	}

	// Track 3: Ruge-Stuben Algebraic Multigrid & Full Multigrid (multigrid v0.2.0)
	if repStand.AMGGridN != 32 ||
		repStand.AMGConductivityContrast != 1e4 ||
		repStand.AMGLevels < 2 ||
		repStand.AMGIterations <= 0 ||
		repStand.AMGIterations > 8 ||
		!(repStand.AMGRelativeResidual < 1e-10) ||
		len(repStand.AMGResidualHistory) < 2 ||
		!(repStand.UnpreconditionedCGIterations > repStand.AMGIterations) ||
		repStand.FMGFinestGridSize != 65 ||
		!(repStand.FMGDiscretizationL2Err < 1e-3) ||
		!repStand.MultigridCertifiedOK {
		t.Fatalf("Track 3 Ruge-Stuben AMGCG / FMG2D failed: %+v", repStand)
	}

	// Track 4: 5th-Order WENO-Z + Toro HLLC Compressible Euler Sod Shock Tube (weno v0.2.0)
	if repStand.SodNumCells != 160 ||
		repStand.SodSteps <= 0 ||
		!(repStand.SodL1Rho < 0.01) ||
		!(repStand.SodMaxConservationDefect < 1e-11) ||
		!repStand.SodPositivityPreservedOK ||
		len(repStand.GridX) != 160 ||
		len(repStand.DensityWENOZ) != 160 ||
		len(repStand.DensityExact) != 160 ||
		len(repStand.PressureWENOZ) != 160 ||
		len(repStand.PressureExact) != 160 ||
		len(repStand.VelocityWENOZ) != 160 {
		t.Fatalf("Track 4 WENO5-Z + HLLC Sod Shock Tube failed: %+v", repStand)
	}

	// Track 5: Faugere F4 Grobner Basis over Exact *big.Rat (grobner v0.2.0)
	if repStand.GrobnerReducedBasisSize < 3 ||
		repStand.GrobnerQuotientDim != 2 ||
		repStand.GrobnerState1TraceRat != "11/12" ||
		!repStand.GrobnerCommutingOK ||
		!repStand.GrobnerRadicalMemberOK ||
		repStand.GrobnerCollarRadicalExp != 2 ||
		!repStand.GrobnerNoArbitrageOK {
		t.Fatalf("Track 5 Faugere F4 Grobner Basis failed: %+v", repStand)
	}

	// Track 6: Symbolic Cedar ROBDD Diff, ZDD Minimal Cut-Sets & 2WL CDCL+DRAT Proof (policy/bdd/cdcl v0.2.0)
	if !repStand.CedarRefactorEquivalentOK ||
		!repStand.CedarEscalationDetectedOK ||
		repStand.CedarNewlyPermittedCount == 0 ||
		repStand.CedarROBDDNodeCount <= 0 ||
		repStand.ZDDMinimalCutSetCount == 0 ||
		len(repStand.ZDDMinimalCutSets) == 0 ||
		repStand.CDCLConflicts <= 0 ||
		repStand.DRATProofSteps <= 0 ||
		!repStand.DRATVerified {
		t.Fatalf("Track 6 Cedar ROBDD / ZDD / 2WL CDCL+DRAT failed: %+v", repStand)
	}

	// Track 7: Basel III MAR50 SA-CVA + OPE25 SMA Capital & camt.053.001.10 Exact Minor-Unit Ledger Hold (ledger v0.12.0)
	if repStand.SACVARiskClassCount != 6 ||
		repStand.SACVATotalCapitalMinor <= 0 ||
		repStand.SACVARWAMinor <= 0 ||
		len(repStand.SACVAAuditHashHex) != 64 ||
		repStand.SMABucket < 1 ||
		repStand.SMAOpRiskCapitalMinor <= 0 ||
		repStand.SMAOpRiskRWAMinor <= 0 ||
		len(repStand.SMAAuditHashHex) != 64 ||
		repStand.Camt053MatchedCount != 2 ||
		len(repStand.Camt053XMLSHA256Hex) != 64 ||
		!repStand.Camt053Reconciled ||
		repStand.TotalV180CapitalHoldMinor <= 0 ||
		repStand.TotalV180CapitalHoldMinor != repStand.SACVATotalCapitalMinor+repStand.SMAOpRiskCapitalMinor ||
		repStand.RequiredMarginMinor != repStand.TotalV180CapitalHoldMinor ||
		repStand.SeedCashMinor-repStand.TotalV180CapitalHoldMinor != repStand.PostHoldCashMinor ||
		!repStand.LedgerConservationVerifiedOK {
		t.Fatalf("Track 7 Basel III SA-CVA / SMA / camt.053.001.10 / Ledger Hold failed: %+v", repStand)
	}

	if gotCash := ledStand.Balance("lab:standalone:v180:unit-v180-88:cash"); gotCash != repStand.PostHoldCashMinor {
		t.Fatalf("expected deterministic account lab:standalone:v180:unit-v180-88:cash balance=%d, got %d",
			repStand.PostHoldCashMinor, gotCash)
	}
	if gotHold := ledStand.Balance("lab:standalone:v180:unit-v180-88:hold"); gotHold != repStand.TotalV180CapitalHoldMinor {
		t.Fatalf("expected deterministic account lab:standalone:v180:unit-v180-88:hold balance=%d, got %d",
			repStand.TotalV180CapitalHoldMinor, gotHold)
	}
	if gotCashMVC := ledMVC.Balance("lab:mvc:v180:unit-v180-88:cash"); gotCashMVC != repMVC.PostHoldCashMinor {
		t.Fatalf("expected deterministic account lab:mvc:v180:unit-v180-88:cash balance=%d, got %d",
			repMVC.PostHoldCashMinor, gotCashMVC)
	}

	// Verify idempotency when re-running the exact same RunID against the same ledger
	repStandIdem, err := RunFrontierV180Evaluation("standalone", ledStand, req)
	if err != nil {
		t.Fatalf("idempotent RunFrontierV180Evaluation: %v", err)
	}
	if !reflect.DeepEqual(repStand, repStandIdem) {
		t.Fatalf("idempotent RunFrontierV180Evaluation drifted:\nfirst=%+v\nsecond=%+v", repStand, repStandIdem)
	}

	normStand := repStand
	normMVC := repMVC
	normStand.Mode = ""
	normMVC.Mode = ""
	if !reflect.DeepEqual(normStand, normMVC) {
		t.Fatalf("standalone <-> mvc FrontierV180Report not bit-exact:\nstand=%+v\nmvc=%+v", normStand, normMVC)
	}

	// Verify standalone HTTP GET & POST /api/lab/frontier-v180 + 9-Panel Observatory HTML + 8th Workbench Tab + WCAG 2.2 AA 100/100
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

	getResp, err := http.Get(baseURL + "/api/lab/frontier-v180")
	if err != nil {
		t.Fatalf("GET /api/lab/frontier-v180: %v", err)
	}
	getBytes, _ := io.ReadAll(getResp.Body)
	getResp.Body.Close()
	if getResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/lab/frontier-v180 status=%d: %s", getResp.StatusCode, string(getBytes))
	}
	var getRep FrontierV180Report
	if err := json.Unmarshal(getBytes, &getRep); err != nil {
		t.Fatalf("unmarshal GET FrontierV180Report: %v", err)
	}
	if !getRep.AllTracksCertifiedOK || getRep.HopfInvariant != 1 || !getRep.DRATVerified {
		t.Fatalf("unexpected GET FrontierV180Report: %+v", getRep)
	}

	rawBody, _ := json.Marshal(FrontierV180Request{
		RunID:                  "http-v180-1",
		Currency:               "USD",
		PortfolioNotionalMinor: 5_000_000,
		ConductivityContrast:   1e4,
		SodNumCells:            160,
		SodCFL:                 0.45,
	})
	httpResp, err := http.Post(baseURL+"/api/lab/frontier-v180", "application/json", bytes.NewReader(rawBody))
	if err != nil {
		t.Fatalf("POST /api/lab/frontier-v180: %v", err)
	}
	respBytes, _ := io.ReadAll(httpResp.Body)
	httpResp.Body.Close()
	if httpResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/lab/frontier-v180 status=%d: %s", httpResp.StatusCode, string(respBytes))
	}
	var httpRep FrontierV180Report
	if err := json.Unmarshal(respBytes, &httpRep); err != nil {
		t.Fatalf("unmarshal POST FrontierV180Report: %v", err)
	}
	if !httpRep.AllTracksCertifiedOK ||
		httpRep.SeedCashMinor-httpRep.TotalV180CapitalHoldMinor != httpRep.PostHoldCashMinor ||
		httpRep.AMGIterations > 8 ||
		!(httpRep.SodL1Rho < 0.01) ||
		!httpRep.Camt053Reconciled {
		t.Fatalf("unexpected POST FrontierV180Report: %+v", httpRep)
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
		"RawGo v1.12.0 — Philosophical, Topological &amp; Quantitative Visual Observatory",
		"wave8-hopf-petri-amg-wenoz-sacva",
		`id="panel-wave8-heading"`,
		`id="svg-hopf-spectral-petri"`,
		`id="canvas-amg-wenoz-sod"`,
		`id="select-wave8-contrast"`,
		`id="select-wave8-cfl"`,
		`id="select-wave8-notional"`,
		`id="select-wave8-mode"`,
		`value="wenoz-sod-amg"`,
		`value="wenoz-velocity-capital"`,
		`id="btn-v180-resolve"`,
		`id="v180-live-status"`,
		`id="obs-v180-bigint-conservation"`,
		"BigInt(data.total_v180_capital_hold_minor_str)",
		"/api/lab/frontier-v180",
	} {
		if !strings.Contains(obsHTML, want) {
			t.Fatalf("/lab/observatory missing expected Panel IX marker %q", want)
		}
	}

	snap, err := BuildObservatorySnapshot("standalone", ledger.NewEngine())
	if err != nil {
		t.Fatalf("BuildObservatorySnapshot: %v", err)
	}
	if !snap.FrontierV180.AllTracksCertifiedOK {
		t.Fatalf("expected Snapshot.FrontierV180.AllTracksCertifiedOK=true, got %+v", snap.FrontierV180)
	}
	comp := &ObservatoryLiveComponent{Mode: "standalone", Snapshot: snap}
	if err := comp.Mount(ctx, nil); err != nil {
		t.Fatalf("comp.Mount: %v", err)
	}
	if err := comp.SelectTab(ctx, live.Params{"tab": "wave8-hopf-petri-amg-wenoz-sacva"}); err != nil {
		t.Fatalf("comp.SelectTab wave8: %v", err)
	}
	frag, err := comp.Render(ctx)
	if err != nil {
		t.Fatalf("comp.Render: %v", err)
	}
	a11y := live.AuditComponentHTML("obs-v180-standalone", comp.Name(), string(frag))
	if !a11y.Passed || a11y.Score != 100 {
		t.Fatalf("expected 100/100 WCAG 2.2 AA score on 8-tab ObservatoryLiveComponent, got %+v", a11y)
	}
}
