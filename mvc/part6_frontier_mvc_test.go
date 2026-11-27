package mvc_test

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	aipack "github.com/ericsonweah/rawgo/mvc/packs/ai"
	commercepack "github.com/ericsonweah/rawgo/mvc/packs/commerce"
	opspack "github.com/ericsonweah/rawgo/mvc/packs/ops"
	scicomppack "github.com/ericsonweah/rawgo/mvc/packs/scicomp"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/kripke"
	"github.com/ericsonweah/rawgo/primitives/mehrotra"
	"github.com/ericsonweah/rawgo/primitives/smt"
	"github.com/ericsonweah/rawgo/primitives/workflow"
)

func TestPart6FrontierMVCEndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGoPart6MVCTest")
	cfg.Set("APP_SECRET", "rawgo-part6-frontier-mvc-secret-32b!")

	app, err := mvc.New(mvc.Options{
		Config:  cfg,
		DataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	ctx := context.Background()
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	// 1. Verify all 3 new Part VI status self-test routes on mvc.App
	for _, tc := range []struct {
		path string
		keys []string
	}{
		{"/_rawgo/epistemic-ai/status", []string{"farkas_lra_self_test_ok", "chisholm_ctd_self_test_ok", "muddy_s5_pal_self_test_ok"}},
		{"/_rawgo/quant-risk/status", []string{"heston_cos_self_test_ok", "markowitz_qp_self_test_ok", "student_t_tail_self_test_ok"}},
		{"/_rawgo/scicomp/status", []string{"hyperdual_hessian_self_ok", "variational_symplectic_ok"}},
	} {
		rec := httptest.NewRecorder()
		requesttest.ServeBearer(t, app.TokenSigner, app, rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s failed: %d (%s)", tc.path, rec.Code, rec.Body.String())
		}
		var m map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
			t.Fatalf("unmarshal %s: %v", tc.path, err)
		}
		for _, k := range tc.keys {
			if m[k] != true {
				t.Fatalf("%s expected %s=true, got %+v", tc.path, k, m)
			}
		}
	}

	// 2. Pillar 1: CEGAR ProofGuard via app.EpistemicAI
	policy := aipack.ProofGuardPolicy{
		Name:           "mvc_cap_guard",
		StaticNumerics: map[string]string{"existing": "40000"},
		SMTConstraints: []smt.LinearConstraint{
			{ID: "cap", Terms: []smt.LinearTerm{{Var: "amount", Coeff: "1"}, {Var: "existing", Coeff: "1"}}, Op: "<=", RHS: "100000"},
		},
		IntegerVars: []string{"amount", "existing"},
		DeonticRules: []kripke.DeonticNormRule{
			{ID: "dual", Kind: "oblige_prereq", ConditionAtoms: []string{"action:desk.exec"}, TargetAtom: "role:dual_officer"},
		},
	}
	vBad, err := app.EpistemicAI.EvaluateProofGuard("desk.exec", policy, map[string]any{"amount": 75000, "role": "trader"})
	if err != nil || vBad.Allowed || vBad.FarkasCertificate == nil || vBad.DeonticConflict == nil {
		t.Fatalf("expected CEGAR rejection, got %+v (err=%v)", vBad, err)
	}
	vGood, err := app.EpistemicAI.EvaluateProofGuard("desk.exec", policy, map[string]any{"amount": 55000, "role": "dual_officer"})
	if err != nil || !vGood.Allowed {
		t.Fatalf("expected CEGAR acceptance, got %+v (err=%v)", vGood, err)
	}

	// 3. Pillar 2: QuantRisk exact ceiling hold + 0-ulp Almgren-Chriss minor-unit slices
	if _, err := app.Ledger.Engine.Mint("mint-p6-cash", "acct_p6_cash", 5_000_000); err != nil {
		t.Fatalf("Mint cash: %v", err)
	}
	if _, err := app.Ledger.Engine.Mint("mint-p6-inv", "acct_p6_inv", 1_000_003); err != nil {
		t.Fatalf("Mint inv: %v", err)
	}
	holdRes, err := app.QuantRisk.EvaluateMarginAndPostHold(commercepack.QuantMarginHoldRequest{
		TxID:                   "p6-hold-tx-1",
		IdempotencyKey:         "p6-hold-tx-1",
		Currency:               "USD",
		SourceAccountID:        "acct_p6_cash",
		PortfolioNotionalMinor: 2_000_000,
		ScenarioReturns: [][]float64{
			{-0.08, -0.04, 0.010}, {-0.05, -0.09, 0.018}, {-0.02, 0.01, 0.011}, {0.03, 0.04, 0.009},
			{0.04, 0.02, 0.014}, {0.05, 0.06, 0.006}, {-0.11, -0.07, 0.016}, {0.02, 0.03, 0.008},
		},
		ConfidenceAlpha: 0.90,
		WassersteinEps:  0.01,
		ReturnTradeoff:  0.03,
	})
	if err != nil || holdRes.RequiredMarginMinor <= 0 {
		t.Fatalf("EvaluateMarginAndPostHold failed: err=%v res=%+v", err, holdRes)
	}
	acRes, err := app.QuantRisk.ExecuteAlmgrenChrissSchedule(commercepack.AlmgrenChrissLedgerScheduleRequest{
		ExecutionIDPrefix:   "p6-ac",
		Currency:            "USD",
		SourceInventoryAcct: "acct_p6_inv",
		ClearingEscrowAcct:  "acct_p6_escrow",
		ParentNotionalMinor: 1_000_003,
		AlmgrenParams: mehrotra.AlmgrenChrissRequest{
			ParentShares: 1_000_003, Horizon: 1.0, NumIntervals: 5,
			Volatility: 0.20, TemporaryImpact: 2e-6, PermanentImpact: 4e-7, RiskAversion: 1e-5,
		},
		CommitLegsToLedger: true,
	})
	if err != nil || !acRes.ExactConservationOK || acRes.SumMinorSlices != 1_000_003 {
		t.Fatalf("ExecuteAlmgrenChrissSchedule conservation failed: err=%v res=%+v", err, acRes)
	}

	// 4. Pillar 3: Durable StoreWorkflowStore Girard Linear Token StatusQuarantined reconciliation
	app.Workflows.Engine.RegisterWorkflow("mvc_girard_quarantine", func(wc *workflow.WorkflowContext, _ map[string]any) (map[string]any, error) {
		if _, mErr := wc.MintLinearToken("mvc_tok_1", "EscrowHold", nil); mErr != nil {
			return nil, mErr
		}
		dec, qErr := wc.AwaitQuarantineResolution("mvc_tok_1", "wire_send", "socket reset after write")
		if qErr != nil {
			return nil, qErr
		}
		return map[string]any{"res": string(dec.Resolution)}, nil
	})
	qRun, qErr := app.Workflows.Start(ctx, workflow.StartOptions{RunID: "mvc_qrun_1", WorkflowName: "mvc_girard_quarantine"})
	if !errors.Is(qErr, workflow.ErrWorkflowQuarantined) || qRun.Status != workflow.StatusQuarantined {
		t.Fatalf("expected StatusQuarantined, got status=%s err=%v", qRun.Status, qErr)
	}
	cRun, cErr := app.Workflows.Engine.ResolveQuarantinedToken(ctx, "mvc_qrun_1", "mvc_tok_1", workflow.ResolutionConfirmedExecuted, nil)
	if cErr != nil || cRun.Status != workflow.StatusCompleted {
		t.Fatalf("expected StatusCompleted after reconciliation, got status=%s err=%v", cRun.Status, cErr)
	}

	// 5. Pillar 4: SciCompManager Pontryagin ODE Adjoint under App.CPUBudget
	adj, err := app.SciComp.RunLotkaVolterraAdjoint(ctx, scicomppack.LotkaVolterraAdjointRequest{
		Horizon: 1.5, Steps: 64, InitialState: []float64{1.4, 0.9}, Theta: []float64{1.1, 0.4, 0.3, 0.8}, TargetFinal: []float64{1.0, 1.0},
	})
	if err != nil || adj.CheckpointsStored != 8 {
		t.Fatalf("RunLotkaVolterraAdjoint failed: err=%v adj=%+v", err, adj)
	}
}

func TestPart6FrontierV100MVCEndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGoV100FrontierMVCTest")
	cfg.Set("APP_SECRET", "rawgo-v100-frontier-mvc-secret32!")

	app, err := mvc.New(mvc.Options{
		Config:  cfg,
		DataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	ctx := context.Background()
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	// 1. Verify v1.0.0 self-test diagnostics across all 3 MVC frontier status routes
	for _, tc := range []struct {
		path string
		keys []string
	}{
		{"/_rawgo/epistemic-ai/status", []string{"mltt_heyting_self_test_ok"}},
		{"/_rawgo/quant-risk/status", []string{"wasserstein_barycenter_self_test_ok"}},
		{"/_rawgo/scicomp/status", []string{"infogeo_pythagorean_self_ok"}},
	} {
		rec := httptest.NewRecorder()
		requesttest.ServeBearer(t, app.TokenSigner, app, rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s failed: %d (%s)", tc.path, rec.Code, rec.Body.String())
		}
		var m map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
			t.Fatalf("unmarshal %s: %v", tc.path, err)
		}
		for _, k := range tc.keys {
			if m[k] != true {
				t.Fatalf("%s expected %s=true, got %+v", tc.path, k, m)
			}
		}
	}

	// 2. Track A: Constructive MLTT + Heyting/Galois policy witness via EpistemicAIManager
	okWitness, err := app.EpistemicAI.VerifyConstructivePolicyWitness(20, 14)
	if err != nil || !okWitness.Allowed || okWitness.ConstructiveSlackWitness != 6 || !okWitness.HeytingIntuitionisticNonLEM || !okWitness.GaloisAbstractInterpSound {
		t.Fatalf("expected valid MLTT witness slack=6, got %+v (err=%v)", okWitness, err)
	}
	badWitness, err := app.EpistemicAI.VerifyConstructivePolicyWitness(10, 15)
	if err != nil || badWitness.Allowed || badWitness.RejectionReason == "" {
		t.Fatalf("expected rejected out-of-budget MLTT witness, got %+v (err=%v)", badWitness, err)
	}

	// 3. Track B (OT + Sinkhorn): Multi-desk Wasserstein Regime Barycenter reserve hold on Ledger
	if _, err := app.Ledger.Engine.Mint("mint-v100-cash", "acct_v100_cash", 6_000_000); err != nil {
		t.Fatalf("Mint cash: %v", err)
	}
	baryHold, err := app.QuantRisk.EvaluateRegimeBarycenterHold(commercepack.RegimeBarycenterMarginRequest{
		TxID:                   "v100-bary-hold-1",
		IdempotencyKey:         "v100-bary-hold-1",
		Currency:               "USD",
		SourceAccountID:        "acct_v100_cash",
		PortfolioNotionalMinor: 2_500_000,
		LossGridFractions:      []float64{0.01, 0.05, 0.09, 0.13, 0.17},
		DeskRegimeHistograms: [][]float64{
			{0.72, 0.18, 0.05, 0.03, 0.02},
			{0.02, 0.03, 0.05, 0.18, 0.72},
		},
		RegimeWeights:   []float64{0.5, 0.5},
		ConfidenceAlpha: 0.90,
		SinkhornEpsilon: 0.002,
	})
	if err != nil || !baryHold.ExactSimplexZeroDualityGapOK || !baryHold.DebiasedSelfDivergenceZeroOK || baryHold.PostHoldSourceBalance+baryHold.PostHoldMarginBalance != 6_000_000 {
		t.Fatalf("EvaluateRegimeBarycenterHold failed: err=%v hold=%+v", err, baryHold)
	}

	// 4. Track B (InfoGeo): Riemannian SPD geodesic midpoint + Amari Generalized Pythagorean + Natural Gradient
	igRes, err := app.SciComp.RunInformationGeometryDiagnostics(ctx, scicomppack.InfoGeoDiagnosticsRequest{NaturalFitSteps: 30})
	if err != nil || !igRes.SPDMidpointVerified || !igRes.AmariPythagorean.PythagoreanTheoremHolds || !igRes.NaturalVsEuclideanGaussian.CoordinateInvarianceVerified {
		t.Fatalf("RunInformationGeometryDiagnostics failed: err=%v res=%+v", err, igRes)
	}

	// 5. Track C (PDR + BFT): Distributed consensus invariants & HotStuff state-space model checking
	consRep, err := opspack.VerifyDistributedConsensusInvariants(opspack.ConsensusSafetyRequest{})
	if err != nil || !consRep.AllInvariantsCertified {
		t.Fatalf("VerifyDistributedConsensusInvariants failed: err=%v rep=%+v", err, consRep)
	}
}

func TestPart6FrontierV110MVCEndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGoPart6FrontierV110Test")
	cfg.Set("APP_SECRET", "rawgo-part6-frontier-v110-secret-32b!")

	app, err := mvc.New(mvc.Options{
		Config:  cfg,
		DataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	ctx := context.Background()
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	// 1. Verify v1.1.0 status self-tests on all three root MVC frontier endpoints
	for _, tc := range []struct {
		path string
		key  string
	}{
		{"/_rawgo/epistemic-ai/status", "cubical_categorical_self_test_ok"},
		{"/_rawgo/quant-risk/status", "topological_h2_bottleneck_self_test_ok"},
		{"/_rawgo/scicomp/status", "hjb_isaacs_saddle_self_ok"},
	} {
		rec := httptest.NewRecorder()
		requesttest.ServeBearer(t, app.TokenSigner, app, rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s failed: %d (%s)", tc.path, rec.Code, rec.Body.String())
		}
		var m map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
			t.Fatalf("unmarshal %s: %v", tc.path, err)
		}
		if m[tc.key] != true {
			t.Fatalf("%s expected %s=true, got %+v", tc.path, tc.key, m)
		}
	}

	// 2. Track A + B: CCHM Cubical Homotopy + Categorical SMC/Compact-Closed/Frobenius pipeline
	ccRep, err := app.EpistemicAI.VerifyCubicalAndCategoricalPipeline(aipack.CubicalCategoricalRequest{WireLabel: "WireQ"})
	if err != nil || !ccRep.AllVerified {
		t.Fatalf("VerifyCubicalAndCategoricalPipeline failed: err=%v rep=%+v", err, ccRep)
	}

	// 3. Track C: Topological Data Analysis (H2 void + Bottleneck + Hungarian W2 + Landscapes) -> exact int64 Ledger Hold
	if _, err := app.Ledger.Engine.Mint("mint-v110-cash", "acct_v110_cash", 8_000_000); err != nil {
		t.Fatalf("Mint cash: %v", err)
	}
	topoHold, err := app.QuantRisk.EvaluateTopologicalRegimeHold(commercepack.TopologicalRegimeMarginRequest{
		TxID:                   "v110-topo-hold-1",
		IdempotencyKey:         "v110-topo-hold-1",
		Currency:               "USD",
		SourceAccountID:        "acct_v110_cash",
		PortfolioNotionalMinor: 3_000_000,
	})
	if err != nil || !topoHold.EulerPoincareVerified || !topoHold.StabilityTheoremVerified || topoHold.OctahedronH2VoidBetti2 != 1 ||
		topoHold.RequiredMarginMinor <= 0 || topoHold.PostHoldSourceBalance+topoHold.PostHoldMarginBalance != 8_000_000 {
		t.Fatalf("EvaluateTopologicalRegimeHold failed: err=%v hold=%+v", err, topoHold)
	}

	// 4. Track D1: Viscosity HJB optimal control & 2-player zero-sum Isaacs reach-avoid PDEs
	hjbRes, err := app.SciComp.RunViscosityHJBAndIsaacsDiagnostics(ctx, scicomppack.HJBIsaacsDiagnosticsRequest{
		GridSize:      19,
		ControlAngles: 24,
	})
	if err != nil || !hjbRes.AllCertified {
		t.Fatalf("RunViscosityHJBAndIsaacsDiagnostics failed: err=%v res=%+v", err, hjbRes)
	}

	// 5. Track D2: Continuous-time H_infinity / Zero-Sum Differential Game GARE & Bounded Real gamma* bisection
	hinfRep, err := opspack.VerifyHInfinityDifferentialGameController(opspack.HInfinityGameControlRequest{})
	if err != nil || !hinfRep.AllCertified {
		t.Fatalf("VerifyHInfinityDifferentialGameController failed: err=%v rep=%+v", err, hinfRep)
	}
}

func TestPart6FrontierV130MVCEndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGoPart6FrontierV130Test")
	cfg.Set("APP_SECRET", "rawgo-part6-frontier-v130-secret-32b!")

	app, err := mvc.New(mvc.Options{
		Config:  cfg,
		DataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	ctx := context.Background()
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	// 1. Verify v1.3.0 status self-tests on all three root MVC frontier endpoints
	for _, tc := range []struct {
		path string
		key  string
	}{
		{"/_rawgo/epistemic-ai/status", "univalence_justification_self_test_ok"},
		{"/_rawgo/quant-risk/status", "hodge_sos_arbitrage_self_test_ok"},
		{"/_rawgo/scicomp/status", "dec_hodge_mfg_self_ok"},
	} {
		rec := httptest.NewRecorder()
		requesttest.ServeBearer(t, app.TokenSigner, app, rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s failed: %d (%s)", tc.path, rec.Code, rec.Body.String())
		}
		var m map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
			t.Fatalf("unmarshal %s: %v", tc.path, err)
		}
		if m[tc.key] != true {
			t.Fatalf("%s expected %s=true, got %+v", tc.path, tc.key, m)
		}
	}

	// 2. Track A1 + A2: Computational Univalence (Glue/ua/S^1) + Artemov LP Justification Logic & Gettier separation
	ujRep, err := app.EpistemicAI.VerifyUnivalenceAndJustificationPipeline(aipack.UnivalenceJustificationRequest{ModusPonensSteps: 5})
	if err != nil || !ujRep.AllVerified {
		t.Fatalf("VerifyUnivalenceAndJustificationPipeline failed: err=%v rep=%+v", err, ujRep)
	}

	// 3. Track B + D: DEC Hodge FX Cohomology + SOS Positivstellensatz + Lyons-Chen Signature -> Exact int64 Ledger Hold
	if _, err := app.Ledger.Engine.Mint("mint-v130-cash", "acct_v130_cash", 9_000_000); err != nil {
		t.Fatalf("Mint cash: %v", err)
	}
	hodgeHold, err := app.QuantRisk.EvaluateHodgeSOSMarginHold(commercepack.HodgeSOSMarginRequest{
		TxID:                   "v130-hodge-sos-hold-1",
		IdempotencyKey:         "v130-hodge-sos-hold-1",
		Currency:               "USD",
		SourceAccountID:        "acct_v130_cash",
		PortfolioNotionalMinor: 3_500_000,
	})
	if err != nil || hodgeHold.FXBetti1 != 1 || !hodgeHold.HasGlobalTopologicalArbitrage || !hodgeHold.SOSCertificateVerified ||
		!hodgeHold.ChenIdentityVerified || hodgeHold.RequiredMarginMinor <= 0 ||
		hodgeHold.PostHoldSourceBalance+hodgeHold.PostHoldMarginBalance != 9_000_000 {
		t.Fatalf("EvaluateHodgeSOSMarginHold failed: err=%v hold=%+v", err, hodgeHold)
	}

	// 4. Track B + C: DEC Annulus Hodge + 1D Lasry-Lions Mean-Field Game + Lyons-Chen Rough-Path Signatures
	decRes, err := app.SciComp.RunDECHodgeAndMeanFieldDiagnostics(ctx, scicomppack.DECHodgeAndMFGRequest{
		AnnulusRadial:  3,
		AnnulusAngular: 10,
		MFGGridNx:      24,
		MFGStepsNt:     20,
	})
	if err != nil || !decRes.AllCertified {
		t.Fatalf("RunDECHodgeAndMeanFieldDiagnostics failed: err=%v res=%+v", err, decRes)
	}

	// 5. Track D: Nonlinear SOS Positivstellensatz Lyapunov synthesis + Motzkin refutation + Max-Cut SDP
	sosRep, err := opspack.VerifyNonlinearSOSLyapunovGuard(opspack.SOSLyapunovGuardRequest{})
	if err != nil || !sosRep.AllCertified {
		t.Fatalf("VerifyNonlinearSOSLyapunovGuard failed: err=%v rep=%+v", err, sosRep)
	}
}

func TestPart6FrontierV140MVCEndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGoPart6FrontierV140Test")
	cfg.Set("APP_SECRET", "rawgo-part6-frontier-v140-secret-32b!")

	app, err := mvc.New(mvc.Options{
		Config:  cfg,
		DataDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	ctx := context.Background()
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer func() { _ = app.Shutdown(ctx) }()

	// 1. Verify v1.4.0 status self-tests on all three root MVC frontier endpoints
	for _, tc := range []struct {
		path string
		key  string
	}{
		{"/_rawgo/epistemic-ai/status", "cohesive_del_self_test_ok"},
		{"/_rawgo/quant-risk/status", "sheaf_lasserre_jko_self_test_ok"},
		{"/_rawgo/scicomp/status", "sheaf_jko_koopman_self_ok"},
	} {
		rec := httptest.NewRecorder()
		requesttest.ServeBearer(t, app.TokenSigner, app, rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s failed: %d (%s)", tc.path, rec.Code, rec.Body.String())
		}
		var m map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
			t.Fatalf("unmarshal %s: %v", tc.path, err)
		}
		if m[tc.key] != true {
			t.Fatalf("%s expected %s=true, got %+v", tc.path, tc.key, m)
		}
	}

	// 2. Track A1 + A2: Cohesive Modal HoTT + Dynamic Epistemic Logic (PAL / BMS / Bisimulation / LP-PAL)
	cdRep, err := app.EpistemicAI.VerifyCohesiveModalAndDELPipeline(aipack.CohesiveDELRequest{
		MuddyAgents: 4,
		MuddyCount:  3,
	})
	if err != nil || !cdRep.AllVerified {
		t.Fatalf("VerifyCohesiveModalAndDELPipeline failed: err=%v rep=%+v", err, cdRep)
	}

	// 3. Track B + C1 + D: Cellular Sheaf Obstruction + Lasserre Moment-SOS Rank-2 Extraction + JKO Flow -> Exact int64 Ledger Hold
	if _, err := app.Ledger.Engine.Mint("mint-v140-cash", "acct_v140_cash", 10_000_000); err != nil {
		t.Fatalf("Mint cash: %v", err)
	}
	sljHold, err := app.QuantRisk.EvaluateSheafLasserreJKOMarginHold(commercepack.SheafLasserreJKOMarginRequest{
		TxID:                   "v140-sheaf-lasserre-jko-hold-1",
		IdempotencyKey:         "v140-sheaf-lasserre-jko-hold-1",
		Currency:               "USD",
		SourceAccountID:        "acct_v140_cash",
		PortfolioNotionalMinor: 3_500_000,
	})
	if err != nil || sljHold.OracleGloballyConsistent || sljHold.TwistedMobiusDimH1 != 1 ||
		!sljHold.LasserreFlatExtensionCertified || len(sljHold.LasserreExtractedMinimizers) != 2 ||
		!sljHold.JKOFreeEnergyMonotone || sljHold.RequiredMarginMinor <= 0 ||
		sljHold.PostHoldSourceBalance+sljHold.PostHoldMarginBalance != 10_000_000 {
		t.Fatalf("EvaluateSheafLasserreJKOMarginHold failed: err=%v hold=%+v", err, sljHold)
	}

	// 4. Track B + C1 + C2: Cellular Sheaf Diffusion + JKO Wasserstein Flow + Koopman EDMD Slow Manifold
	sjkRes, err := app.SciComp.RunSheafJKOKoopmanDiagnostics(ctx, scicomppack.SheafJKOKoopmanRequest{
		SheafCycleNodes:     6,
		JKOSupportGrid:      15,
		JKOSteps:            12,
		KoopmanHorizonSteps: 25,
	})
	if err != nil || !sjkRes.AllCertified || sjkRes.KoopmanMaxPredictionErr > 1e-10 {
		t.Fatalf("RunSheafJKOKoopmanDiagnostics failed: err=%v res=%+v", err, sjkRes)
	}

	// 5. Track C2 + D: Data-Driven Koopman-LQR Nonlinear Stabilization + Constrained Lasserre Moment-SOS Guard
	klRep, err := opspack.VerifyKoopmanLQRAndLasserreGuard(opspack.KoopmanLasserreGuardRequest{})
	if err != nil || !klRep.AllCertified {
		t.Fatalf("VerifyKoopmanLQRAndLasserreGuard failed: err=%v rep=%+v", err, klRep)
	}
}
