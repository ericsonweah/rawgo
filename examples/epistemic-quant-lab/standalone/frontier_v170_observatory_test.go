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

func TestExecuteFrontierV170SuiteBitExactDeterminismAndObservatory8Panels(t *testing.T) {
	ledStand := ledger.NewEngine()
	ledMVC := ledger.NewEngine()

	req := FrontierV170Request{
		RunID:                  "unit-v170-42",
		Currency:               "USD",
		PortfolioNotionalMinor: 5_000_000,
		YukawaKappa:            0.65,
	}

	repStand, err := ExecuteFrontierV170Suite("standalone", ledStand, req)
	if err != nil {
		t.Fatalf("ExecuteFrontierV170Suite standalone: %v", err)
	}
	repMVC, err := ExecuteFrontierV170Suite("mvc", ledMVC, req)
	if err != nil {
		t.Fatalf("ExecuteFrontierV170Suite mvc: %v", err)
	}

	if !repStand.AllTracksCertifiedOK || !repMVC.AllTracksCertifiedOK {
		t.Fatalf("expected AllTracksCertifiedOK=true:\nstandalone=%+v\nmvc=%+v", repStand, repMVC)
	}

	// Track A1 checks: Homotopy Pushouts, Torus T^2, Mayer-Vietoris & RP^2 torsion
	if !repStand.HomotopyPushoutTorusSuiteOK ||
		repStand.SuspensionMeridWinding != 1 ||
		repStand.TorusPQWinding != [2]int{1, 1} ||
		repStand.TorusCommutatorWinding != [2]int{0, 0} ||
		!reflect.DeepEqual(repStand.MayerVietorisS1Betti, []int{1, 1}) ||
		!reflect.DeepEqual(repStand.MayerVietorisS2Betti, []int{1, 0, 1}) ||
		!reflect.DeepEqual(repStand.MayerVietorisTorusBetti, []int{1, 2, 1}) ||
		!reflect.DeepEqual(repStand.MayerVietorisRP2H1Torsion, []int{2}) {
		t.Fatalf("Track A1 checks failed: %+v", repStand)
	}

	// Track A2 checks: Timed Automata ExtraLUPlus + 301ms witness, E-Graph DAG, Provenance Datalog
	if !(repStand.TimedExtraLUPlusZones < repStand.TimedNormalizeKZones) ||
		!repStand.TimedWitness301MsReplayOK ||
		!repStand.EGraphDAGBeatsTreeOK ||
		!(repStand.EGraphTotalDAGCost < repStand.EGraphEquivalentTreeCost) ||
		!repStand.DatalogMagicSetsExactParityOK ||
		!(repStand.DatalogMagicDerivedIDBFacts < repStand.DatalogFullDerivedIDBFacts) ||
		repStand.DatalogMinimalWitnessCount < 2 {
		t.Fatalf("Track A2 checks failed: %+v", repStand)
	}

	// Track B checks: 3D Yukawa FMM (<1e-6), Merton Jump PIDE (<1e-4), 6D 16^6 TT-ALS (>10,000x, <1e-8)
	if !(repStand.FMM3DPotentialRelL2Err < 1e-6) ||
		!(repStand.FMM3DFieldRelL2Err < 1e-6) ||
		!repStand.FMM3DNewtonThirdLawOK ||
		!(repStand.MertonMaxAbsErr < 1e-4) ||
		repStand.ETDRK43AcceptedSteps <= 0 ||
		repStand.ETDRK43PhiCacheHits <= 0 ||
		repStand.TT6DDenseNodes != 16_777_216 ||
		!(repStand.TT6DCompressionRatio > 10_000.0) ||
		!(repStand.TT6DRelativeResidual < 1e-8) ||
		len(repStand.TT6DSliceValues) != 16 {
		t.Fatalf("Track B checks failed: %+v", repStand)
	}

	// Track C checks: FIPS 204 ML-DSA-65 & FIPS 205 SLH-DSA-SHA2-128f
	if !repStand.MLDSA65VerifiedOK ||
		!repStand.MLDSA65NTTAndHintLemmaOK ||
		!repStand.SLHDSA128fVerifiedOK ||
		repStand.MLDSA65SignatureBytes != 3309 ||
		repStand.SLHDSA128fSignatureBytes != 17088 ||
		len(repStand.MLDSA65SignatureSHA256Hex) != 64 ||
		len(repStand.SLHDSA128fSignatureSHA256) != 64 {
		t.Fatalf("Track C PQC checks failed: %+v", repStand)
	}

	// Track D checks: Basel III IRRBB (6 shocks, 19 buckets) + LCR + NSFR + exact int64 ledger hold
	if repStand.IRRBBNumBuckets != 19 ||
		len(repStand.IRRBBScenarioDeltaEVEMinor) != 6 ||
		repStand.IRRBBMaxEVELossMinor <= 0 ||
		!repStand.IRRBBOutlierCompliantOK ||
		!repStand.LCRCompliantOK ||
		!repStand.NSFRCompliantOK ||
		repStand.SeedCashMinor-repStand.RequiredMarginMinor != repStand.PostHoldCashMinor ||
		!repStand.LedgerConservationVerifiedOK {
		t.Fatalf("Track D Basel III & ledger conservation failed: %+v", repStand)
	}

	if gotCash := ledStand.Balance("lab:standalone:v170:unit-v170-42:cash"); gotCash != repStand.PostHoldCashMinor {
		t.Fatalf("expected deterministic account lab:standalone:v170:unit-v170-42:cash balance=%d, got %d",
			repStand.PostHoldCashMinor, gotCash)
	}
	if gotHold := ledStand.Balance("lab:standalone:v170:unit-v170-42:hold"); gotHold != repStand.RequiredMarginMinor {
		t.Fatalf("expected deterministic account lab:standalone:v170:unit-v170-42:hold balance=%d, got %d",
			repStand.RequiredMarginMinor, gotHold)
	}
	if gotCashMVC := ledMVC.Balance("lab:mvc:v170:unit-v170-42:cash"); gotCashMVC != repMVC.PostHoldCashMinor {
		t.Fatalf("expected deterministic account lab:mvc:v170:unit-v170-42:cash balance=%d, got %d",
			repMVC.PostHoldCashMinor, gotCashMVC)
	}

	normStand := repStand
	normMVC := repMVC
	normStand.Mode = ""
	normMVC.Mode = ""
	if !reflect.DeepEqual(normStand, normMVC) {
		t.Fatalf("standalone <-> mvc FrontierV170Report not bit-exact:\nstand=%+v\nmvc=%+v", normStand, normMVC)
	}

	// Verify standalone HTTP POST /api/lab/frontier-v170 + 8-Panel Observatory HTML + 7th Workbench Tab + WCAG 2.2 AA 100/100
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
	rawBody, _ := json.Marshal(FrontierV170Request{
		RunID:                  "http-v170-1",
		Currency:               "USD",
		PortfolioNotionalMinor: 5_000_000,
		YukawaKappa:            0.65,
	})
	httpResp, err := http.Post(baseURL+"/api/lab/frontier-v170", "application/json", bytes.NewReader(rawBody))
	if err != nil {
		t.Fatalf("POST /api/lab/frontier-v170: %v", err)
	}
	respBytes, _ := io.ReadAll(httpResp.Body)
	httpResp.Body.Close()
	if httpResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/lab/frontier-v170 status=%d: %s", httpResp.StatusCode, string(respBytes))
	}
	var httpRep FrontierV170Report
	if err := json.Unmarshal(respBytes, &httpRep); err != nil {
		t.Fatalf("unmarshal FrontierV170Report: %v", err)
	}
	if !httpRep.AllTracksCertifiedOK || httpRep.SeedCashMinor-httpRep.RequiredMarginMinor != httpRep.PostHoldCashMinor {
		t.Fatalf("unexpected HTTP FrontierV170Report: %+v", httpRep)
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
		"wave7-torus-timed-tt-pqc-irrbb",
		`id="panel-wave7-heading"`,
		`id="svg-torus-timedauto"`,
		`id="canvas-tt6d-merton-irrbb"`,
		`id="select-wave7-mode"`,
		`value="tt6d-merton-irrbb"`,
		`value="tt6d-cross-irrbb-loss"`,
		`id="btn-v170-resolve"`,
		`id="v170-live-status"`,
		`id="obs-v170-bigint-conservation"`,
		"BigInt(rep.seed_cash_minor_str) - BigInt(rep.required_margin_minor_str) === BigInt(rep.post_hold_cash_minor_str)",
	} {
		if !strings.Contains(obsHTML, want) {
			t.Fatalf("/lab/observatory missing expected Panel VIII marker %q", want)
		}
	}

	snap, err := BuildObservatorySnapshot("standalone", ledger.NewEngine())
	if err != nil {
		t.Fatalf("BuildObservatorySnapshot: %v", err)
	}
	if !snap.FrontierV170.AllTracksCertifiedOK {
		t.Fatalf("expected Snapshot.FrontierV170.AllTracksCertifiedOK=true, got %+v", snap.FrontierV170)
	}
	comp := &ObservatoryLiveComponent{Mode: "standalone", Snapshot: snap}
	if err := comp.Mount(ctx, nil); err != nil {
		t.Fatalf("comp.Mount: %v", err)
	}
	if err := comp.SelectTab(ctx, live.Params{"tab": "wave7-torus-timed-tt-pqc-irrbb"}); err != nil {
		t.Fatalf("comp.SelectTab wave7: %v", err)
	}
	frag, err := comp.Render(ctx)
	if err != nil {
		t.Fatalf("comp.Render: %v", err)
	}
	a11y := live.AuditComponentHTML("obs-v170-standalone", comp.Name(), string(frag))
	if !a11y.Passed || a11y.Score != 100 {
		t.Fatalf("expected 100/100 WCAG 2.2 AA score on 7-tab ObservatoryLiveComponent, got %+v", a11y)
	}
}
