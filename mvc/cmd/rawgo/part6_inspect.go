package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"math/big"

	aipack "github.com/ericsonweah/rawgo/mvc/packs/ai"
	commercepack "github.com/ericsonweah/rawgo/mvc/packs/commerce"
	opspack "github.com/ericsonweah/rawgo/mvc/packs/ops"
	scicomppack "github.com/ericsonweah/rawgo/mvc/packs/scicomp"
	"github.com/ericsonweah/rawgo/primitives/belief"
	"github.com/ericsonweah/rawgo/primitives/bft"
	"github.com/ericsonweah/rawgo/primitives/causal"
	"github.com/ericsonweah/rawgo/primitives/copula"
	"github.com/ericsonweah/rawgo/primitives/evt"
	"github.com/ericsonweah/rawgo/primitives/fem"
	"github.com/ericsonweah/rawgo/primitives/gentzen"
	"github.com/ericsonweah/rawgo/primitives/infogeo"
	"github.com/ericsonweah/rawgo/primitives/kripke"
	"github.com/ericsonweah/rawgo/primitives/lattice"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/mehrotra"
	"github.com/ericsonweah/rawgo/primitives/mtl"
	"github.com/ericsonweah/rawgo/primitives/ot"
	"github.com/ericsonweah/rawgo/primitives/sde"
	"github.com/ericsonweah/rawgo/primitives/sessiontype"
	"github.com/ericsonweah/rawgo/primitives/sim"
	"github.com/ericsonweah/rawgo/primitives/sinkhorn"
	"github.com/ericsonweah/rawgo/primitives/smt"
	"github.com/ericsonweah/rawgo/primitives/symplectic"
	"github.com/ericsonweah/rawgo/primitives/tensor"
	"github.com/ericsonweah/rawgo/primitives/wasi"
	"github.com/ericsonweah/rawgo/primitives/wasm"
	"github.com/ericsonweah/rawgo/primitives/workflow"
	"github.com/ericsonweah/rawgo/primitives/zkp"
)

func cmdLogicInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("logic-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run SMT Farkas + Deontic/Epistemic Kripke + AGM Belief + Rung-3 Causal + CEGAR self-test")
	jsonOut := fs.Bool("json", false, "Emit structured JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "logic-inspect: pass --self-test [--json]")
		return 2
	}

	// 1. Exact big.Rat QF_LRA Farkas dual infeasibility certificate + QF_LIA Diophantine/Gomory solve
	unsatLRA := smt.BuildFarkasPortfolioGuardUnsatBenchmark()
	lraRes, err := smt.SolveLRA(unsatLRA)
	if err != nil || lraRes.Satisfiable || lraRes.Farkas == nil || !lraRes.Farkas.Verified || !smt.VerifyFarkasCertificate(unsatLRA, *lraRes.Farkas) {
		fmt.Fprintf(stderr, "logic-inspect failed LRA Farkas check: err=%v res=%+v\n", err, lraRes)
		return 1
	}

	liaRes, err := smt.SolveLIA([]smt.LinearConstraint{
		{ID: "cap", Terms: []smt.LinearTerm{{Var: "x", Coeff: "2"}, {Var: "y", Coeff: "2"}}, Op: "<=", RHS: "9"},
		{ID: "x_lb", Terms: []smt.LinearTerm{{Var: "x", Coeff: "1"}}, Op: ">=", RHS: "2"},
		{ID: "y_lb", Terms: []smt.LinearTerm{{Var: "y", Coeff: "1"}}, Op: ">=", RHS: "2"},
	}, []string{"x", "y"})
	if err != nil || !liaRes.Satisfiable || !liaRes.CertificateVerified {
		fmt.Fprintf(stderr, "logic-inspect failed LIA check: err=%v res=%+v\n", err, liaRes)
		return 1
	}

	// 2. Standard Deontic Logic (KD) Chisholm CTD check + S5 Muddy Children PAL
	deonticRep, err := kripke.CheckDeonticKD(kripke.BuildChisholmCTDBenchmark())
	if err != nil || !deonticRep.AxiomDSerialVerified || !deonticRep.AllPropertiesHold {
		fmt.Fprintf(stderr, "logic-inspect failed KD deontic check: err=%v rep=%+v\n", err, deonticRep)
		return 1
	}
	s5Rep, err := kripke.CheckEpistemicS5(kripke.BuildMuddyChildrenPALBenchmark(4, 3))
	if err != nil || !s5Rep.S5EquivalenceVerified || !s5Rep.AllPropertiesHold {
		fmt.Fprintf(stderr, "logic-inspect failed S5 Muddy Children PAL: err=%v rep=%+v\n", err, s5Rep)
		return 1
	}

	// 3. AGM 8-postulate RAG synthesis + Pearl Rung-3 Twin-Network Counterfactual
	scm, err := causal.NewStructuralCausalModel(
		[]causal.StructuralEquation{
			{Variable: "haircut_bps", Func: func(_, u map[string]float64) float64 { return u["u_regime"] }},
			{Variable: "liquidation_loss", Parents: []string{"haircut_bps"}, Func: func(pa, u map[string]float64) float64 {
				d := u["u_shock"] - pa["haircut_bps"]
				if d < 0 {
					return 0
				}
				return d
			}},
		},
		[]causal.ExogenousWorld{
			{ID: "mild", Prob: 0.7, U: map[string]float64{"u_regime": 500, "u_shock": 800}},
			{ID: "severe", Prob: 0.3, U: map[string]float64{"u_regime": 500, "u_shock": 1800}},
		},
	)
	if err != nil {
		fmt.Fprintf(stderr, "logic-inspect failed SCM construction: %v\n", err)
		return 1
	}
	liveObs := belief.PAtom("stress_regime")
	agmSyn, err := aipack.SynthesizeConflictAwareAGMRAG(
		[]aipack.EpistemicRAGDocument{
			{
				ID: "policy_2026", Source: "policy/2026.md", Entrenchment: 0.95,
				Assertion: belief.PAnd(belief.PAtom("haircut_15"), belief.PNot(belief.PAtom("haircut_5"))),
			},
			{
				ID: "legacy_2021", Source: "archive/2021.md", Entrenchment: 0.30,
				Assertion: belief.PAnd(belief.PAtom("haircut_5"), belief.PNot(belief.PAtom("haircut_15"))),
			},
		},
		&liveObs,
		map[string]belief.PropFormula{"enforce_15": belief.PAtom("haircut_15")},
		scm,
		&causal.CounterfactualRequest{
			Evidence:     map[string]float64{"haircut_bps": 500, "liquidation_loss": 1300},
			Intervention: map[string]float64{"haircut_bps": 1500},
			Target:       "liquidation_loss",
		},
	)
	if err != nil || !agmSyn.AGMReport.Postulates.AllVerified || agmSyn.Counterfactual == nil || agmSyn.Counterfactual.ExpectedCounterfactual != 300 {
		fmt.Fprintf(stderr, "logic-inspect failed AGM+Rung3 synthesis: err=%v syn=%+v\n", err, agmSyn)
		return 1
	}

	// 4. CEGAR ProofGuard policy evaluation (reject violating -> accept repaired)
	policy := aipack.ProofGuardPolicy{
		Name:           "treasury_cap_guard",
		StaticNumerics: map[string]string{"exposure_minor": "30000"},
		SMTConstraints: []smt.LinearConstraint{
			{
				ID:    "exposure_cap",
				Terms: []smt.LinearTerm{{Var: "amount_minor", Coeff: "1"}, {Var: "exposure_minor", Coeff: "1"}},
				Op:    "<=",
				RHS:   "100000",
			},
		},
		IntegerVars: []string{"amount_minor", "exposure_minor"},
		DeonticRules: []kripke.DeonticNormRule{
			{ID: "dual_signoff", Kind: "oblige_prereq", ConditionAtoms: []string{"action:treasury.allocate"}, TargetAtom: "approval:dual_officer"},
		},
	}
	badVerdict, err := aipack.EvaluateProofGuard("treasury.allocate", policy, map[string]any{"amount_minor": 85000, "approval": "none"})
	if err != nil || badVerdict.Allowed || badVerdict.FarkasCertificate == nil || badVerdict.DeonticConflict == nil {
		fmt.Fprintf(stderr, "logic-inspect expected CEGAR rejection on violating args\n")
		return 1
	}
	goodVerdict, err := aipack.EvaluateProofGuard("treasury.allocate", policy, map[string]any{"amount_minor": 65000, "approval": "dual_officer"})
	if err != nil || !goodVerdict.Allowed {
		fmt.Fprintf(stderr, "logic-inspect expected CEGAR acceptance on repaired args: err=%v verdict=%+v\n", err, goodVerdict)
		return 1
	}

	report := map[string]any{
		"status":                      "ok",
		"farkas_certificate_verified": lraRes.Farkas.Verified,
		"lia_gomory_satisfiable":      liaRes.Satisfiable,
		"deontic_chisholm_verified":   deonticRep.AllPropertiesHold,
		"s5_muddy_children_verified":  s5Rep.AllPropertiesHold,
		"agm_8_postulates_verified":   agmSyn.AGMReport.Postulates.AllVerified,
		"rung3_counterfactual_loss":   agmSyn.Counterfactual.ExpectedCounterfactual,
		"cegar_guard_verified":        !badVerdict.Allowed && goodVerdict.Allowed,
	}
	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
	} else {
		fmt.Fprintf(stdout, "logic-inspect self-test: PASS (Farkas=verified, KD/S5=verified, AGM-8=verified, Rung-3=%.0f, CEGAR=verified)\n",
			agmSyn.Counterfactual.ExpectedCounterfactual)
	}
	return 0
}

func cmdQuantInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("quant-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run Heston COS + LSM + Wasserstein DRO CVaR + EVT/Basel + Copula + Exact int64 Ledger Bridge self-test")
	jsonOut := fs.Bool("json", false, "Emit structured JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "quant-inspect: pass --self-test [--json]")
		return 2
	}

	hRes, err := sde.PriceHestonCOS(sde.HestonParams{
		Spot: 100, Strike: 100, Rate: 0.03, Maturity: 1.0,
		V0: 0.04, Kappa: 2.0, Theta: 0.04, Xi: 0.30, Rho: -0.70,
	}, 256)
	if err != nil || hRes.PutCallParityError > 1e-10 {
		fmt.Fprintf(stderr, "quant-inspect failed Heston COS: err=%v parity=%g\n", err, hRes.PutCallParityError)
		return 1
	}

	amRes, err := sde.PriceAmericanOptionLSM(100, 105, 0.05, 0.25, 1.0, true, 40, 2500, 42)
	if err != nil || amRes.EarlyExercisePremium <= 0 {
		fmt.Fprintf(stderr, "quant-inspect failed American LSM: err=%v prem=%g\n", err, amRes.EarlyExercisePremium)
		return 1
	}

	scenarios := [][]float64{
		{-0.04, -0.02}, {-0.03, -0.05}, {-0.01, 0.01}, {0.02, 0.03},
		{0.03, 0.02}, {0.04, 0.05}, {-0.06, -0.04}, {0.01, 0.02},
	}
	droRes, err := mehrotra.OptimizeWassersteinDROCVaR(mehrotra.WassersteinDROCVaRRequest{
		ScenarioReturns: scenarios,
		Alpha:           0.90,
		WassersteinEps:  0.005,
		ReturnTradeoff:  0.02,
		GroundNorm:      "l1",
	})
	if err != nil || droRes.WorstCaseDROCVaR <= 0 {
		fmt.Fprintf(stderr, "quant-inspect failed Wasserstein DRO CVaR: err=%v\n", err)
		return 1
	}

	acRes, err := mehrotra.SolveAlmgrenChrissExecution(mehrotra.AlmgrenChrissRequest{
		ParentShares:    100000,
		Horizon:         1.0,
		NumIntervals:    5,
		Volatility:      0.02,
		TemporaryImpact: 2.5e-6,
		PermanentImpact: 4.0e-7,
		RiskAversion:    1e-5,
	})
	if err != nil {
		fmt.Fprintf(stderr, "quant-inspect failed Almgren-Chriss: %v\n", err)
		return 1
	}

	holdMinor, _, err := commercepack.ComputeConservativeMarginHoldMinor(1234.56001, "USD")
	if err != nil || holdMinor != 123457 {
		fmt.Fprintf(stderr, "quant-inspect failed conservative ceiling hold: got=%d err=%v\n", holdMinor, err)
		return 1
	}

	slices, err := commercepack.AllocateAlmgrenChrissMinorSlices(1000003, acRes.TradeSchedule)
	if err != nil {
		fmt.Fprintf(stderr, "quant-inspect failed slice allocation: %v\n", err)
		return 1
	}
	var sumSlices int64
	for _, s := range slices {
		sumSlices += s
	}
	if sumSlices != 1000003 {
		fmt.Fprintf(stderr, "quant-inspect slice conservation violated: sum=%d\n", sumSlices)
		return 1
	}

	losses := make([]float64, 250)
	varBench := make([]float64, 250)
	for i := 0; i < 250; i++ {
		varBench[i] = 0.02
		if i == 40 || i == 190 {
			losses[i] = 0.03 // 2 non-clustered exceedances out of 250 at 99% VaR -> Basel green!
		} else {
			losses[i] = -0.004
		}
	}
	btRes, err := evt.BacktestVaRExceedances(losses, varBench, 0.99, 0.05)
	if err != nil || btRes.BaselTrafficLightZone != "green" {
		zone := ""
		if btRes != nil {
			zone = btRes.BaselTrafficLightZone
		}
		fmt.Fprintf(stderr, "quant-inspect failed EVT/Basel backtest: err=%v zone=%s\n", err, zone)
		return 1
	}

	tailDep, err := copula.EvalStudentTTailDependence(0.65, 4.0)
	if err != nil || tailDep <= 0.30 {
		fmt.Fprintf(stderr, "quant-inspect failed Student-t tail dependence: err=%v lam=%g\n", err, tailDep)
		return 1
	}

	report := map[string]any{
		"status":                      "ok",
		"heston_cos_call_price":       hRes.CallPrice,
		"heston_put_call_parity_err":  hRes.PutCallParityError,
		"american_lsm_early_premium":  amRes.EarlyExercisePremium,
		"wasserstein_dro_cvar":        droRes.WorstCaseDROCVaR,
		"conservative_hold_usd_minor": holdMinor,
		"almgren_chriss_slice_sum":    sumSlices,
		"basel_traffic_light_zone":    btRes.BaselTrafficLightZone,
		"student_t_tail_dependence":   tailDep,
	}
	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
	} else {
		fmt.Fprintf(stdout, "quant-inspect self-test: PASS (HestonCall=%.4f, DRO-CVaR=%.4f, HoldMinor=%d, SliceSum=%d, Basel=%s)\n",
			hRes.CallPrice, droRes.WorstCaseDROCVaR, holdMinor, sumSlices, btRes.BaselTrafficLightZone)
	}
	return 0
}

func cmdSciCompInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("scicomp-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run HyperDual Hessian + Implicit LinearSolve/CholeskyLogDet + Pontryagin Adjoint + NUTS + Lyapunov self-test")
	jsonOut := fs.Bool("json", false, "Emit structured JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "scicomp-inspect: pass --self-test [--json]")
		return 2
	}

	_, _, hess, err := tensor.HyperDualHessian(func(v []tensor.HyperDual) tensor.HyperDual {
		return v[0].Mul(v[1].Sin()).Exp().Add(v[0].Softplus().Pow(2.0))
	}, []float64{0.5, 0.8})
	if err != nil || math.Abs(hess[0][1]-hess[1][0]) > 1e-15 {
		fmt.Fprintf(stderr, "scicomp-inspect failed HyperDualHessian: %v\n", err)
		return 1
	}

	S, _ := tensor.New([]int{2, 2}, []float64{2.5, 0.6, 0.6, 1.8}, true)
	y, _ := tensor.New([]int{2}, []float64{0.9, -0.4}, true)
	sol, err := tensor.LinearSolve(S, y)
	if err != nil {
		fmt.Fprintf(stderr, "scicomp-inspect failed LinearSolve: %v\n", err)
		return 1
	}
	ld, err := tensor.CholeskyLogDet(S)
	if err != nil {
		fmt.Fprintf(stderr, "scicomp-inspect failed CholeskyLogDet: %v\n", err)
		return 1
	}
	prod, _ := tensor.Mul(y, sol)
	loss, _ := tensor.Add(ld, tensor.Sum(prod))
	loss.Backward()

	adjRes, err := sim.SolveODEAdjointSensitivity(context.Background(), sim.ODEAdjointConfig{
		T0: 0, T1: 2.0, Steps: 100,
		InitialState: []float64{1.6, 1.0},
		Theta:        []float64{1.1, 0.4, 0.3, 0.8},
		RHS: func(_ float64, x, th []float64) ([]float64, error) {
			return []float64{th[0]*x[0] - th[1]*x[0]*x[1], th[2]*x[0]*x[1] - th[3]*x[1]}, nil
		},
		TerminalLoss: func(xf []float64) (float64, []float64, error) {
			return 0.5 * (xf[0]*xf[0] + xf[1]*xf[1]), []float64{xf[0], xf[1]}, nil
		},
	})
	if err != nil || adjRes.CheckpointsStored != 10 {
		fmt.Fprintf(stderr, "scicomp-inspect failed Pontryagin adjoint: err=%v cp=%d\n", err, adjRes.CheckpointsStored)
		return 1
	}

	nutsRes, err := sim.SampleNUTS(context.Background(), sim.NUTSConfig{
		InitialTheta:    []float64{0.0, 0.0},
		NumWarmup:       150,
		NumSamples:      200,
		NumChains:       3,
		AdaptMassMatrix: true,
		Seed:            99,
		LogProbGrad: func(th []float64) (float64, []float64, error) {
			d0 := th[0] - 1.5
			d1 := th[1] + 0.8
			return -0.5 * (4.0*d0*d0 + 0.5*d1*d1), []float64{-4.0 * d0, -0.5 * d1}, nil
		},
	})
	if err != nil || !nutsRes.ConvergedSplitRHat {
		fmt.Fprintf(stderr, "scicomp-inspect failed SampleNUTS: err=%v rhat=%v\n", err, nutsRes.SplitRHat)
		return 1
	}

	hq0, hp0 := symplectic.BuildChaoticHenonHeilesBenchmark()
	lyapRes, err := symplectic.ComputeLyapunovSpectrum(symplectic.LyapunovRequest{
		System: "henon_heiles", Method: "yoshida4", Q0: hq0, P0: hp0,
		StepSize: 0.025, Steps: 16000, WarmupSteps: 1500, ReorthEvery: 10,
	})
	if err != nil || !lyapRes.IsChaotic || !lyapRes.LiouvilleZeroSumVerified {
		fmt.Fprintf(stderr, "scicomp-inspect failed Lyapunov spectrum: err=%v out=%+v\n", err, lyapRes)
		return 1
	}

	report := map[string]any{
		"status":                      "ok",
		"hyperdual_hessian_01":        hess[0][1],
		"implicit_logdet_grad_norm":   math.Hypot(S.Grad[0], S.Grad[3]),
		"pontryagin_checkpoints":      adjRes.CheckpointsStored,
		"nuts_split_rhat":             nutsRes.SplitRHat,
		"nuts_posterior_mean":         nutsRes.PosteriorMean,
		"henon_heiles_max_lyapunov":   lyapRes.MaxLyapunov,
		"liouville_zero_sum_verified": lyapRes.LiouvilleZeroSumVerified,
	}
	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
	} else {
		fmt.Fprintf(stdout, "scicomp-inspect self-test: PASS (Checkpoints=%d, NUTS Split-Rhat=%.3f, MaxLyapunov=%.4f)\n",
			adjRes.CheckpointsStored, nutsRes.SplitRHat[0], lyapRes.MaxLyapunov)
	}
	return 0
}

func cmdSagaInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("saga-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run Girard ILL Sequent + Multiparty Session Projection + Quarantine Saga + MTL SLA self-test")
	jsonOut := fs.Bool("json", false, "Emit structured JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "saga-inspect: pass --self-test [--json]")
		return 2
	}

	tok := sessiontype.LinearAtom("EscrowHold")
	settled := sessiontype.LinearAtom("Settled")
	validProof := sessiontype.ProveLinearSequent(sessiontype.LinearSequentRequest{
		Linear: []sessiontype.LinearProp{tok, sessiontype.LinearLolli(tok, settled)},
		Goal:   settled,
	})
	leakProof := sessiontype.ProveLinearSequent(sessiontype.LinearSequentRequest{
		Linear: []sessiontype.LinearProp{tok, sessiontype.LinearAtom("UnusedHold"), sessiontype.LinearLolli(tok, settled)},
		Goal:   settled,
	})
	doubleSpend := sessiontype.ProveLinearSequent(sessiontype.LinearSequentRequest{
		Linear: []sessiontype.LinearProp{tok, sessiontype.LinearLolli(tok, settled)},
		Goal:   sessiontype.LinearTensor(settled, settled),
	})
	if !validProof.Provable || leakProof.Provable || leakProof.ViolationKind != "weakening_resource_leak" || doubleSpend.Provable {
		fmt.Fprintf(stderr, "saga-inspect failed Girard ILL sequent checks: valid=%+v leak=%+v double=%+v\n", validProof, leakProof, doubleSpend)
		return 1
	}

	mpRep, err := sessiontype.VerifyMultipartyChoreography(sessiontype.BuildThreePartyEscrowSagaChoreography())
	if err != nil || !mpRep.DeadlockFree {
		fmt.Fprintf(stderr, "saga-inspect failed multiparty choreography: err=%v rep=%+v\n", err, mpRep)
		return 1
	}

	eng := workflow.NewEngine(nil)
	eng.RegisterWorkflow("linear_escrow", func(wc *workflow.WorkflowContext, _ map[string]any) (map[string]any, error) {
		if _, mErr := wc.MintLinearToken("hold_1", "EscrowHold", nil); mErr != nil {
			return nil, mErr
		}
		dec, qErr := wc.AwaitQuarantineResolution("hold_1", "swift_pacs008", "socket EOF after write")
		if qErr != nil {
			return nil, qErr
		}
		return map[string]any{"resolution": string(dec.Resolution)}, nil
	})
	ctx := context.Background()
	run1, qErr := eng.Start(ctx, workflow.StartOptions{RunID: "saga_self_1", WorkflowName: "linear_escrow"})
	if !errors.Is(qErr, workflow.ErrWorkflowQuarantined) || run1.Status != workflow.StatusQuarantined {
		fmt.Fprintf(stderr, "saga-inspect expected StatusQuarantined, got status=%s err=%v\n", run1.Status, qErr)
		return 1
	}
	run2, cErr := eng.ResolveQuarantinedToken(ctx, "saga_self_1", "hold_1", workflow.ResolutionConfirmedExecuted, nil)
	if cErr != nil || run2.Status != workflow.StatusCompleted {
		fmt.Fprintf(stderr, "saga-inspect failed ResolveQuarantinedToken: status=%s err=%v\n", run2.Status, cErr)
		return 1
	}

	slaBatch := opspack.EvaluateSagaFleetSLA([]mtl.NamedSignalTrace{
		{
			TraceID: "trace-healthy",
			Samples: []mtl.SignalSample{
				{Time: 0.0, Values: map[string]float64{"latency_ms": 35.0, "unconsumed_tokens": 1.0}},
				{Time: 4.0, Values: map[string]float64{"latency_ms": 110.0, "unconsumed_tokens": 0.0}},
			},
		},
	}, 10.0, 200.0, 8.0)
	if slaBatch.BreachCount != 0 || slaBatch.MinRobustness < 0 {
		fmt.Fprintf(stderr, "saga-inspect failed MTL SLA check: batch=%+v\n", slaBatch)
		return 1
	}

	report := map[string]any{
		"status":                    "ok",
		"girard_ill_provable":       validProof.Provable,
		"weakening_rejected_as":     leakProof.ViolationKind,
		"multiparty_deadlock_free":  mpRep.DeadlockFree,
		"multiparty_states_checked": mpRep.ReachableStates,
		"quarantine_reconciled":     run2.Status,
		"mtl_min_robustness":        slaBatch.MinRobustness,
	}
	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
	} else {
		fmt.Fprintf(stdout, "saga-inspect self-test: PASS (ILL=strict, MPST=%d states deadlock-free, Quarantine->%s, MTL rho=%.2f)\n",
			mpRep.ReachableStates, run2.Status, slaBatch.MinRobustness)
	}
	return 0
}

func cmdProofInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("proof-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run v1.0.0 MLTT + Heyting/Galois + Exact/Unbalanced OT + InfoGeo + BFT/PDR self-test")
	jsonOut := fs.Bool("json", false, "Emit structured JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "proof-inspect: pass --self-test [--json]")
		return 2
	}

	// Track A: Constructive MLTT Dependent Type Theory + Intuitionistic Heyting Algebras + Galois Abstract Interpretation
	mlttRep, err := gentzen.VerifyMLTTConstructiveBenchmark()
	if err != nil || !mlttRep.GirardUniverseSelfTypeBlocked || !mlttRep.NPlusZeroInductiveProofVerified || !mlttRep.ConstructiveAxiomOfChoiceVerified {
		fmt.Fprintf(stderr, "proof-inspect failed MLTT constructive benchmark: err=%v rep=%+v\n", err, mlttRep)
		return 1
	}
	cha, err := lattice.NewKripkeOpenSetHeytingAlgebra(2, [][2]int{{0, 1}})
	if err != nil || !cha.AdjunctionVerified || cha.ExcludedMiddleHoldsEverywhere || !cha.GlivenkoDoubleNegLEMVerified || !cha.BrouwerTripleNegationVerified {
		fmt.Fprintf(stderr, "proof-inspect failed Kripke Complete Heyting Algebra check: err=%v cha=%+v\n", err, cha)
		return 1
	}
	galois, err := lattice.BuildSignGaloisAbstractInterpretationBenchmark()
	if err != nil || !galois.AdjunctionEquivalenceVerified || !galois.TransferSoundnessVerified || !galois.FixedPointOverApproxVerified {
		fmt.Fprintf(stderr, "proof-inspect failed Cousot-Cousot Galois verification: err=%v rep=%+v\n", err, galois)
		return 1
	}

	// Track B: Exact Kantorovich Network Simplex OT + Unbalanced/Debiased/Log-Domain Sinkhorn + Riemannian InfoGeo
	cost3 := [][]float64{{0, 1, 4}, {1, 0, 1}, {4, 1, 0}}
	kant, err := ot.SolveExactKantorovichOT([]float64{0.6, 0.3, 0.1}, []float64{0.1, 0.3, 0.6}, cost3)
	if err != nil || !kant.ZeroDualityGapVerified || !kant.DualFeasibleVerified {
		fmt.Fprintf(stderr, "proof-inspect failed Exact Kantorovich Network Simplex: err=%v res=%+v\n", err, kant)
		return 1
	}
	swd, err := ot.SlicedWassersteinDistance(
		[][]float64{{0, 0}, {1, 0}, {0, 1}},
		[][]float64{{2, 2}, {3, 2}, {2, 3}},
		nil, nil, 2.0, 32,
	)
	if err != nil || swd <= 0 {
		fmt.Fprintf(stderr, "proof-inspect failed SlicedWassersteinDistance: err=%v swd=%g\n", err, swd)
		return 1
	}
	unbal, err := sinkhorn.ComputeUnbalancedSinkhornOT(sinkhorn.UnbalancedTransportRequest{
		SourceMeasure: []float64{1.2, 0.4, 0.2},
		TargetMeasure: []float64{0.2, 0.3, 0.8},
		CostMatrix:    cost3,
		Epsilon:       0.05,
		TauSource:     1.0,
		TauTarget:     1.0,
	})
	if err != nil || !unbal.FenchelDualityGapVerified {
		fmt.Fprintf(stderr, "proof-inspect failed Unbalanced Sinkhorn OT: err=%v res=%+v\n", err, unbal)
		return 1
	}
	selfDiv, err := sinkhorn.ComputeSinkhornDivergence([]float64{0.5, 0.3, 0.2}, []float64{0.5, 0.3, 0.2}, cost3, 0.05, 500, 1e-11)
	if err != nil || math.Abs(selfDiv.SinkhornDivergence) > 1e-9 {
		fmt.Fprintf(stderr, "proof-inspect failed Debiased Sinkhorn zero self-bias: err=%v div=%g\n", err, selfDiv.SinkhornDivergence)
		return 1
	}
	logBary, err := sinkhorn.ComputeLogStabilizedBarycenter(
		[][]float64{{0.8, 0.15, 0.05}, {0.05, 0.15, 0.8}},
		[]float64{0.5, 0.5},
		cost3, 0.001, 400, 1e-9,
	)
	if err != nil || !logBary.UnderflowFreeVerified {
		fmt.Fprintf(stderr, "proof-inspect failed LogStabilizedBarycenter: err=%v res=%+v\n", err, logBary)
		return 1
	}
	pyth, err := infogeo.VerifyAmariLegendrePythagoreanSimplex([]float64{0.55, 0.30, 0.15}, []float64{0.20, 0.35, 0.45}, []float64{1, 2, 4})
	if err != nil || !pyth.PythagoreanTheoremHolds {
		fmt.Fprintf(stderr, "proof-inspect failed Amari Pythagorean check: err=%v rep=%+v\n", err, pyth)
		return 1
	}
	natFit, err := infogeo.CompareNaturalVsEuclideanGaussianFit(
		infogeo.GaussianManifoldPoint{Mu: 2.5, Sigma: 0.25},
		infogeo.GaussianManifoldPoint{Mu: 0.0, Sigma: 1.8},
		35,
	)
	if err != nil || !natFit.CoordinateInvarianceVerified || !natFit.NaturalStrictlyFasterVerified {
		fmt.Fprintf(stderr, "proof-inspect failed InfoGeo Natural Gradient check: err=%v rep=%+v\n", err, natFit)
		return 1
	}

	// Track C: Distributed Consensus Invariants (PDR + k-Induction + HotStuff Model Check + Accountable Fork Forensics)
	consRep, err := opspack.VerifyDistributedConsensusInvariants(opspack.ConsensusSafetyRequest{
		NumValidators:   4,
		ActualFaults:    1,
		MaxViews:        3,
		KInductionDepth: 8,
	})
	if err != nil || !consRep.AllInvariantsCertified {
		fmt.Fprintf(stderr, "proof-inspect failed distributed consensus invariants: err=%v rep=%+v\n", err, consRep)
		return 1
	}
	vals := []string{"val-0", "val-1", "val-2", "val-3"}
	engA, _ := bft.NewEngine(vals, "proof-inspect-bft-secret")
	engB, _ := bft.NewEngine(vals, "proof-inspect-bft-secret")
	var qcA, qcB *bft.QuorumCertificate
	for _, vID := range []string{"val-0", "val-2", "val-3"} {
		if qc, _, _ := engA.CastVote(vID, bft.PhasePrepare, 0, 1, "blk-alpha"); qc != nil {
			qcA = qc
		}
	}
	for _, vID := range []string{"val-1", "val-2", "val-3"} {
		if qc, _, _ := engB.CastVote(vID, bft.PhasePrepare, 0, 1, "blk-beta"); qc != nil {
			qcB = qc
		}
	}
	forkEv, err := engA.ExtractAccountableForkEvidence(qcA, qcB)
	if err != nil || !forkEv.CryptographicallyValid || !forkEv.ExceedsByzantineBudgetF || len(forkEv.CulpritValidators) != 2 {
		fmt.Fprintf(stderr, "proof-inspect failed Accountable BFT fork forensics: err=%v ev=%+v\n", err, forkEv)
		return 1
	}

	report := map[string]any{
		"status":                             "ok",
		"mltt_girard_paradox_blocked":        mlttRep.GirardUniverseSelfTypeBlocked,
		"mltt_constructive_ac_verified":      mlttRep.ConstructiveAxiomOfChoiceVerified,
		"heyting_non_lem_glivenko_verified":  !cha.ExcludedMiddleHoldsEverywhere && cha.GlivenkoDoubleNegLEMVerified,
		"galois_abstract_interp_verified":    galois.FixedPointOverApproxVerified,
		"kantorovich_simplex_zero_gap":       kant.ZeroDualityGapVerified,
		"sliced_wasserstein_distance":        swd,
		"unbalanced_sinkhorn_fenchel_ok":     unbal.FenchelDualityGapVerified,
		"log_barycenter_underflow_free":      logBary.UnderflowFreeVerified,
		"amari_pythagorean_residual":         pyth.PythagoreanResidual,
		"natural_gradient_invariance_ok":     natFit.CoordinateInvarianceVerified,
		"hotstuff_pdr_kinduction_certified":  consRep.AllInvariantsCertified,
		"accountable_bft_culprits_extracted": forkEv.CulpritValidators,
	}
	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
	} else {
		fmt.Fprintf(stdout, "proof-inspect self-test: PASS (MLTT/Heyting/Galois=verified, ExactOT/UnbalancedSinkhorn=zero-gap, AmariPythagorean=%.2e, HotStuff+PDR=%d states, AccountableCulprits=%v)\n",
			pyth.PythagoreanResidual, consRep.HotStuffModelCheck.ReachableStatesExplored, forkEv.CulpritValidators)
	}
	return 0
}

func cmdHomotopyInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("homotopy-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run v1.1.0 CCHM Cubical Homotopy + Categorical String Diagrams + TDA H2/Bottleneck/Landscapes + Viscosity HJB/Isaacs + H_infinity Differential Game self-test")
	jsonOut := fs.Bool("json", false, "Emit structured JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "homotopy-inspect: pass --self-test [--json]")
		return 2
	}

	// Track A + B: CCHM Cubical Homotopy + Categorical SMC / Compact-Closed / Frobenius String Diagrams
	ccRep, err := aipack.VerifyCubicalAndCategoricalPipeline(aipack.CubicalCategoricalRequest{WireLabel: "HomotopyWire"})
	if err != nil || !ccRep.AllVerified {
		fmt.Fprintf(stderr, "homotopy-inspect failed cubical/categorical pipeline: err=%v rep=%+v\n", err, ccRep)
		return 1
	}

	// Track C: Higher-Dimensional TDA H2 + Exact Bottleneck/Hungarian W2 + Persistence Landscapes -> Exact Ledger Hold
	led := ledger.NewEngine()
	if _, err := led.Mint("mint-homotopy", "acct_homotopy_cash", 10_000_000); err != nil {
		fmt.Fprintf(stderr, "homotopy-inspect failed ledger mint: %v\n", err)
		return 1
	}
	topoRep, err := commercepack.EvaluateTopologicalCrashRegimeMarginHold(led, commercepack.TopologicalRegimeMarginRequest{
		TxID:                   "homotopy-topo-hold",
		IdempotencyKey:         "homotopy-topo-hold",
		Currency:               "USD",
		SourceAccountID:        "acct_homotopy_cash",
		PortfolioNotionalMinor: 2_500_000,
	})
	if err != nil || !topoRep.EulerPoincareVerified || !topoRep.StabilityTheoremVerified || topoRep.OctahedronH2VoidBetti2 != 1 {
		fmt.Fprintf(stderr, "homotopy-inspect failed TDA H2/Bottleneck check: err=%v rep=%+v\n", err, topoRep)
		return 1
	}

	// Track D1: Viscosity HJB Optimal Control & 2-Player Zero-Sum Isaacs Reach-Avoid PDEs
	sp := scicomppack.New()
	hjbRep, err := sp.RunViscosityHJBAndIsaacsDiagnostics(context.Background(), scicomppack.HJBIsaacsDiagnosticsRequest{
		GridSize:      19,
		ControlAngles: 24,
	})
	if err != nil || !hjbRep.AllCertified {
		fmt.Fprintf(stderr, "homotopy-inspect failed Viscosity HJB / Isaacs PDE check: err=%v rep=%+v\n", err, hjbRep)
		return 1
	}

	// Track D2: Continuous-Time H_infinity / Zero-Sum Differential Game GARE & Bounded Real gamma* Bisection
	hinfRep, err := opspack.VerifyHInfinityDifferentialGameController(opspack.HInfinityGameControlRequest{})
	if err != nil || !hinfRep.AllCertified {
		fmt.Fprintf(stderr, "homotopy-inspect failed H_infinity differential game check: err=%v rep=%+v\n", err, hinfRep)
		return 1
	}

	report := map[string]any{
		"status":                              "ok",
		"cubical_de_morgan_non_boolean_ok":    ccRep.CubicalHomotopy.DeMorganNonBooleanVerified,
		"cubical_funext_sym_kan_verified":     ccRep.AllVerified,
		"categorical_diagram_proof_steps":     len(ccRep.ProofCertificate.Steps),
		"categorical_boundary_preserved":      ccRep.ProofCertificate.SignaturePreserved && ccRep.ProofCertificate.Verified,
		"tda_octahedron_h2_betti2":            topoRep.OctahedronH2VoidBetti2,
		"tda_bottleneck_distance_h1":          topoRep.BottleneckDistanceH1,
		"tda_wasserstein2_distance_h1":        topoRep.Wasserstein2DistanceH1,
		"tda_euler_poincare_and_stability_ok": topoRep.EulerPoincareVerified && topoRep.StabilityTheoremVerified,
		"tda_regime_margin_hold_minor":        topoRep.RequiredMarginMinor,
		"viscosity_hjb_upwind_residual":       hjbRep.ViscosityHJB.MaxUpwindResidual,
		"isaacs_saddle_condition_verified":    hjbRep.IsaacsGame.IsaacsConditionVerified,
		"hinf_differential_game_saddle_ok":    hinfRep.NominalGammaGame.SaddlePointInequalityVerified,
		"hinf_bounded_real_gamma_star":        hinfRep.OptimalGammaBisect.GammaStar,
	}
	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
	} else {
		fmt.Fprintf(stdout, "homotopy-inspect self-test: PASS (CCHM-Cubical=verified, SMC-Frobenius=%d steps, TDA-H2=1 dB=%.4f Hold=%d, IsaacsSaddle=%.2e, H_inf gamma*=%.4f)\n",
			len(ccRep.ProofCertificate.Steps),
			topoRep.BottleneckDistanceH1,
			topoRep.RequiredMarginMinor,
			hjbRep.IsaacsGame.MaxIsaacsSaddleGap,
			hinfRep.OptimalGammaBisect.GammaStar,
		)
	}
	return 0
}

func cmdUnivalenceInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("univalence-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run v1.3.0 Computational Univalence/S1 + Artemov LP/Gettier + DEC Hodge + Mean-Field/Signatures + SDP/SOS self-test")
	jsonOut := fs.Bool("json", false, "Emit structured JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "univalence-inspect: pass --self-test [--json]")
		return 2
	}

	// Track A1 + A2: Computational Univalence (Glue/ua/S^1) + Artemov LP Justification Logic & Russell/Gettier Separation
	ujRep, err := aipack.VerifyUnivalenceAndJustificationPipeline(aipack.UnivalenceJustificationRequest{ModusPonensSteps: 5})
	if err != nil || !ujRep.AllVerified {
		fmt.Fprintf(stderr, "univalence-inspect failed Univalence/LP pipeline: err=%v rep=%+v\n", err, ujRep)
		return 1
	}

	// Track B + D (Quant Bridge): DEC Hodge FX Arbitrage Cohomology + SOS Quartic Lower Bound + Lyons-Chen Signature -> Exact int64 Ledger Hold
	led := ledger.NewEngine()
	if _, err := led.Mint("mint-univ", "acct_univ_cash", 10_000_000); err != nil {
		fmt.Fprintf(stderr, "univalence-inspect failed ledger mint: %v\n", err)
		return 1
	}
	hodgeHold, err := commercepack.EvaluateHodgeArbitrageAndSOSMarginHold(led, commercepack.HodgeSOSMarginRequest{
		TxID:                   "univ-hodge-sos-hold",
		IdempotencyKey:         "univ-hodge-sos-hold",
		Currency:               "USD",
		SourceAccountID:        "acct_univ_cash",
		PortfolioNotionalMinor: 3_000_000,
	})
	if err != nil || hodgeHold.FXBetti1 != 1 || !hodgeHold.HasGlobalTopologicalArbitrage || !hodgeHold.SOSCertificateVerified || !hodgeHold.ChenIdentityVerified {
		fmt.Fprintf(stderr, "univalence-inspect failed DEC Hodge / SOS margin hold: err=%v hold=%+v\n", err, hodgeHold)
		return 1
	}

	// Track B + C: DEC Annulus Hodge + 1D Lasry-Lions Mean-Field Game + Lyons-Chen Rough-Path Signatures
	sp := scicomppack.New()
	decRep, err := sp.RunDECHodgeAndMeanFieldDiagnostics(context.Background(), scicomppack.DECHodgeAndMFGRequest{
		AnnulusRadial:  3,
		AnnulusAngular: 10,
		MFGGridNx:      24,
		MFGStepsNt:     20,
	})
	if err != nil || !decRep.AllCertified {
		fmt.Fprintf(stderr, "univalence-inspect failed DEC Hodge / Mean-Field Game check: err=%v rep=%+v\n", err, decRep)
		return 1
	}

	// Track D: Primal-Dual SDP + SOS Nonlinear Lyapunov Stability Synthesis + Motzkin Refutation + Max-Cut
	sosRep, err := opspack.VerifyNonlinearSOSLyapunovGuard(opspack.SOSLyapunovGuardRequest{})
	if err != nil || !sosRep.AllCertified {
		fmt.Fprintf(stderr, "univalence-inspect failed SOS Lyapunov / SDP guard: err=%v rep=%+v\n", err, sosRep)
		return 1
	}

	report := map[string]any{
		"status":                                 "ok",
		"univalence_glue_ua_sip_verified":        ujRep.UnivalenceSuite.AllChecksPassed,
		"s1_winding_loop3":                       ujRep.UnivalenceSuite.WindingLoop3,
		"artemov_lp_and_gettier_verified":        ujRep.JustificationSuite.AllChecksPassed,
		"lp_synthesized_polynomial":              ujRep.JustificationSuite.SynthesizedChainPolynomial,
		"dec_fx_betti1":                          hodgeHold.FXBetti1,
		"dec_fx_global_harmonic_arbitrage_l2":    hodgeHold.GlobalHarmonicArbitrageL2,
		"dec_hodge_orthogonal_verified":          decRep.HodgeDecomposition.CertifiedOrthogonal,
		"mfg_equilibrium_converged":              decRep.MFGEquilibrium.Converged,
		"mfg_nash_deviation_suboptimal_ok":       decRep.MFGEquilibrium.NashSingleAgentDeviationSuboptimalOK,
		"rough_path_chen_and_shuffle_verified":   decRep.ChenIdentityOK && decRep.ShuffleProductOK && decRep.ReversalCancelOK,
		"sos_quartic_global_lower_bound":         hodgeHold.SOSGlobalLowerBound,
		"sos_lyapunov_nonlinear_certified":       sosRep.SynthesizedQuadraticPlant.GloballyAsymptoticallyStable && sosRep.CubicDampingPlant.GloballyAsymptoticallyStable,
		"motzkin_non_sos_refuted":                sosRep.MotzkinNonSOSRefuted,
		"maxcut_c4_and_k3_sdp_bounds":            []float64{sosRep.MaxCutCycleC4.SDPBound, sosRep.MaxCutTriangleK3.SDPBound},
		"hodge_sos_regime_margin_hold_usd_minor": hodgeHold.RequiredMarginMinor,
	}
	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
	} else {
		fmt.Fprintf(stdout, "univalence-inspect self-test: PASS (Glue/ua/S1=winding %d, ArtemovLP/Gettier=verified, DEC-Hodge beta1=%d, MFG+Chen=verified, SOS gamma*=%.4f, Hold=%d)\n",
			ujRep.UnivalenceSuite.WindingLoop3,
			hodgeHold.FXBetti1,
			hodgeHold.SOSGlobalLowerBound,
			hodgeHold.RequiredMarginMinor,
		)
	}
	return 0
}

func cmdCohesiveInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("cohesive-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run v1.4.0 Cohesive Modal HoTT + DEL/BMS + Cellular Sheaf Cohomology + JKO Wasserstein + Koopman EDMD/LQR + Lasserre Moment-SOS self-test")
	jsonOut := fs.Bool("json", false, "Emit structured JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "cohesive-inspect: pass --self-test [--json]")
		return 2
	}

	// Track A1 + A2: Cohesive Modal HoTT (Box/Dia/Non-Collapse/Modal Univalence) + DEL (PAL/Muddy/BMS/Bisimulation/LP-PAL)
	cdRep, err := aipack.VerifyCohesiveModalAndDELPipeline(aipack.CohesiveDELRequest{
		MuddyAgents: 4,
		MuddyCount:  3,
	})
	if err != nil || !cdRep.AllVerified {
		fmt.Fprintf(stderr, "cohesive-inspect failed Cohesive Modal / DEL pipeline: err=%v rep=%+v\n", err, cdRep)
		return 1
	}

	// Track B + C1 + D (Quant Bridge): Multi-Venue Cellular Sheaf + Lasserre Rank-2 Moment-SOS + JKO Flow -> Exact int64 Ledger Hold
	led := ledger.NewEngine()
	if _, err := led.Mint("mint-cohesive", "acct_cohesive_cash", 10_000_000); err != nil {
		fmt.Fprintf(stderr, "cohesive-inspect failed ledger mint: %v\n", err)
		return 1
	}
	sljHold, err := commercepack.EvaluateSheafLasserreJKOMarginHold(led, commercepack.SheafLasserreJKOMarginRequest{
		TxID:                   "cohesive-sheaf-lasserre-jko-hold",
		IdempotencyKey:         "cohesive-sheaf-lasserre-jko-hold",
		Currency:               "USD",
		SourceAccountID:        "acct_cohesive_cash",
		PortfolioNotionalMinor: 3_000_000,
	})
	if err != nil || sljHold.OracleGloballyConsistent || sljHold.TwistedMobiusDimH1 != 1 ||
		!sljHold.LasserreFlatExtensionCertified || len(sljHold.LasserreExtractedMinimizers) != 2 || !sljHold.JKOFreeEnergyMonotone {
		fmt.Fprintf(stderr, "cohesive-inspect failed Sheaf/Lasserre/JKO hold: err=%v hold=%+v\n", err, sljHold)
		return 1
	}

	// Track B + C1 + C2: Cellular Sheaf Cohomology & Diffusion + JKO Wasserstein Flow + Koopman EDMD Slow Manifold
	sp := scicomppack.New()
	sjkRep, err := sp.RunSheafJKOKoopmanDiagnostics(context.Background(), scicomppack.SheafJKOKoopmanRequest{
		SheafCycleNodes:     6,
		JKOSupportGrid:      15,
		JKOSteps:            12,
		KoopmanHorizonSteps: 25,
	})
	if err != nil || !sjkRep.AllCertified {
		fmt.Fprintf(stderr, "cohesive-inspect failed Sheaf/JKO/Koopman scicomp diagnostics: err=%v rep=%+v\n", err, sjkRep)
		return 1
	}

	// Track C2 + D: Koopman-LQR Nonlinear Stabilization + Constrained Lasserre Moment-SOS Safety Guard
	klRep, err := opspack.VerifyKoopmanLQRAndLasserreGuard(opspack.KoopmanLasserreGuardRequest{})
	if err != nil || !klRep.AllCertified {
		fmt.Fprintf(stderr, "cohesive-inspect failed Koopman-LQR / Lasserre guard: err=%v rep=%+v\n", err, klRep)
		return 1
	}

	report := map[string]any{
		"status":                                  "ok",
		"cohesive_modal_hott_verified":            cdRep.CohesiveModalSuite.AllChecksPassed,
		"cohesive_non_collapse_refuted":           cdRep.CohesiveModalSuite.NonCollapseRefuted,
		"cohesive_modal_univalence_verified":      cdRep.CohesiveModalSuite.ModalUnivalenceVerified && cdRep.CohesiveModalSuite.BoxPathEquivVerified,
		"del_pal_bms_bisimulation_verified":       cdRep.DELSuite.AllChecksPassed,
		"del_muddy_4_3_surviving_worlds":          cdRep.CustomMuddyChildren.SurvivingWorldsPerRound,
		"sheaf_twisted_mobius_dim_h1":             sljHold.TwistedMobiusDimH1,
		"sheaf_oracle_disagreement_energy":        sljHold.OracleDisagreementEnergy,
		"sheaf_diffusion_monotone_verified":       sjkRep.SheafDiffusion.MonotoneNonIncreasing,
		"jko_wasserstein_free_energy_monotone":    sjkRep.JKOFlow.FreeEnergyMonotone,
		"jko_stationary_gibbs_l1_error":           sjkRep.JKOFlow.StationaryGibbsL1Error,
		"koopman_edmd_25step_max_err":             sjkRep.KoopmanMaxPredictionErr,
		"koopman_lqr_closed_loop_terminal_norm":   klRep.ClosedLoopTerminalNorm,
		"lasserre_rank2_extracted_minimizers":     sljHold.LasserreExtractedMinimizers,
		"lasserre_constrained_disk_bound":         klRep.ConstrainedLasserre.MomentLowerBound,
		"sheaf_lasserre_jko_margin_hold_usd_minor": sljHold.RequiredMarginMinor,
	}
	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
	} else {
		fmt.Fprintf(stdout, "cohesive-inspect self-test: PASS (CohesiveHoTT+DEL=verified, SheafH1=%d, JKO-GibbsL1=%.4f, KoopmanErr=%.2e, LasserreRank=%d, Hold=%d)\n",
			sljHold.TwistedMobiusDimH1,
			sjkRep.JKOFlow.StationaryGibbsL1Error,
			sjkRep.KoopmanMaxPredictionErr,
			sljHold.LasserreMomentRank,
			sljHold.RequiredMarginMinor,
		)
	}
	return 0
}

func cmdZKPInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("zkp-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run v1.5.0 GKR layered circuit over F_{2^127-1} + NIST P-256 Confidential Solvency & Liability Inclusion self-test")
	jsonOut := fs.Bool("json", false, "Emit structured JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "zkp-inspect: pass --self-test [--json]")
		return 2
	}

	circ, err := zkp.NewLayeredCircuit(2)
	if err != nil {
		fmt.Fprintf(stderr, "zkp-inspect failed NewLayeredCircuit: %v\n", err)
		return 1
	}
	if err := circ.AddLayer([]zkp.GKRGate{
		{Op: zkp.GKRMul, Left: 0, Right: 1},
		{Op: zkp.GKRAdd, Left: 2, Right: 3},
	}); err != nil {
		fmt.Fprintf(stderr, "zkp-inspect failed AddLayer(0): %v\n", err)
		return 1
	}
	if err := circ.AddLayer([]zkp.GKRGate{
		{Op: zkp.GKRMul, Left: 0, Right: 1},
	}); err != nil {
		fmt.Fprintf(stderr, "zkp-inspect failed AddLayer(1): %v\n", err)
		return 1
	}

	inputs := []*big.Int{
		zkp.F127FromInt64(3),
		zkp.F127FromInt64(5),
		zkp.F127FromInt64(7),
		zkp.F127FromInt64(11),
	}
	_, outs, err := circ.Evaluate(inputs)
	if err != nil || len(outs) != 1 || outs[0].Int64() != 270 {
		fmt.Fprintf(stderr, "zkp-inspect failed circuit Evaluate: outs=%v err=%v\n", outs, err)
		return 1
	}
	gkrProof, err := zkp.ProveGKR(circ, inputs)
	if err != nil {
		fmt.Fprintf(stderr, "zkp-inspect failed ProveGKR: %v\n", err)
		return 1
	}
	if err := zkp.VerifyGKR(circ, inputs, outs, gkrProof); err != nil {
		fmt.Fprintf(stderr, "zkp-inspect failed VerifyGKR: %v\n", err)
		return 1
	}
	tamperedRejected := zkp.VerifyGKR(circ, inputs, []*big.Int{zkp.F127FromInt64(271)}, gkrProof) != nil
	if !tamperedRejected {
		fmt.Fprintln(stderr, "zkp-inspect failed to reject tampered GKR claimed output")
		return 1
	}

	assets := []int64{12_500_000, 7_500_000}
	liabilities := []int64{5_000_000, 6_000_000, 4_000_000}
	minBuffer := int64(2_000_000)
	solvProof, openings, err := zkp.ProveConfidentialSolvency(assets, liabilities, minBuffer, 32)
	if err != nil {
		fmt.Fprintf(stderr, "zkp-inspect failed ProveConfidentialSolvency: %v\n", err)
		return 1
	}
	if err := zkp.VerifyConfidentialSolvency(solvProof); err != nil {
		fmt.Fprintf(stderr, "zkp-inspect failed VerifyConfidentialSolvency: %v\n", err)
		return 1
	}
	for i, op := range openings {
		if err := zkp.VerifyCustomerLiabilityInclusion(solvProof.LiabilityMerkleRoot, op); err != nil {
			fmt.Fprintf(stderr, "zkp-inspect failed VerifyCustomerLiabilityInclusion[%d]: %v\n", i, err)
			return 1
		}
	}

	report := map[string]any{
		"status":                          "ok",
		"field":                           "F_{2^127-1}",
		"gkr_layers":                      len(circ.Layers),
		"gkr_output":                      outs[0].Int64(),
		"gkr_verified":                    true,
		"gkr_tampered_output_rejected":    tamperedRejected,
		"solvency_verified":               true,
		"liability_inclusions_verified":   len(openings),
		"liability_merkle_root_sha256":    hex.EncodeToString(solvProof.LiabilityMerkleRoot[:]),
	}
	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
	} else {
		fmt.Fprintf(stdout, "zkp-inspect self-test: PASS (GKR out=%d verified, Solvency+Merkle=%d leaves verified)\n",
			outs[0].Int64(), len(openings))
	}
	return 0
}

func cmdWasmInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("wasm-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run v1.5.0 WebAssembly 1.0 static validator + call_indirect + snapshot/restore + WASI quotas & Merkle StateDigest self-test")
	jsonOut := fs.Bool("json", false, "Emit structured JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "wasm-inspect: pass --self-test [--json]")
		return 2
	}

	mb := wasm.NewModuleBuilder().WithMemory(1, 2).WithTable(2, 4)
	mutCounter := mb.AddGlobal(wasm.ValI32, true, 10)
	targetFn := mb.AddFunction("scale_plus_counter", []wasm.ValType{wasm.ValI32}, []wasm.ValType{wasm.ValI32}, nil, []byte{
		wasm.OpLocalGet, 0,
		wasm.OpI32Const, 3,
		wasm.OpI32Mul,
		wasm.OpGlobalGet, byte(mutCounter),
		wasm.OpI32Add,
		wasm.OpEnd,
	})
	mb.AddElementSegment(0, []uint32{targetFn})
	unaryType := mb.AddType([]wasm.ValType{wasm.ValI32}, []wasm.ValType{wasm.ValI32})

	var invokeCode []byte
	invokeCode = append(invokeCode,
		wasm.OpGlobalGet, byte(mutCounter),
		wasm.OpI32Const, 4,
		wasm.OpI32Add,
		wasm.OpGlobalSet, byte(mutCounter),
	)
	invokeCode = append(invokeCode, wasm.I32Const(32)...)
	invokeCode = append(invokeCode, wasm.I32Const(0x42)...)
	invokeCode = append(invokeCode, wasm.I32Const(16)...)
	invokeCode = append(invokeCode, wasm.MemoryFill()...)
	invokeCode = append(invokeCode, wasm.OpLocalGet, 0, wasm.OpI32Const, 0)
	invokeCode = append(invokeCode, wasm.CallIndirect(unaryType)...)
	invokeCode = append(invokeCode, wasm.OpEnd)
	mb.AddFunction("dispatch", []wasm.ValType{wasm.ValI32}, []wasm.ValType{wasm.ValI32}, nil, invokeCode)

	validMod, err := wasm.ParseAndValidateModule(mb.Build())
	if err != nil {
		fmt.Fprintf(stderr, "wasm-inspect failed ParseAndValidateModule: %v\n", err)
		return 1
	}

	badMB := wasm.NewModuleBuilder()
	badMB.AddFunction("stack_underflow", nil, []wasm.ValType{wasm.ValI32}, nil, []byte{wasm.OpI32Add, wasm.OpEnd})
	_, badErr := wasm.ParseAndValidateModule(badMB.Build())
	if !errors.Is(badErr, wasm.ErrValidation) {
		fmt.Fprintf(stderr, "wasm-inspect expected ErrValidation on invalid stack bytecode, got %v\n", badErr)
		return 1
	}

	inst, err := wasm.Instantiate(validMod)
	if err != nil {
		fmt.Fprintf(stderr, "wasm-inspect failed Instantiate: %v\n", err)
		return 1
	}
	baseSnap, err := inst.CaptureSnapshot()
	if err != nil || baseSnap.VerifyDigest() != nil {
		fmt.Fprintf(stderr, "wasm-inspect failed CaptureSnapshot: %v\n", err)
		return 1
	}
	exec1, err := inst.Call(context.Background(), "dispatch", 9)
	if err != nil || len(exec1.Results) != 1 || exec1.Results[0] != 41 {
		fmt.Fprintf(stderr, "wasm-inspect failed Call(dispatch) #1: res=%+v err=%v\n", exec1, err)
		return 1
	}
	if err := inst.RestoreSnapshot(baseSnap); err != nil {
		fmt.Fprintf(stderr, "wasm-inspect failed RestoreSnapshot: %v\n", err)
		return 1
	}
	restoredSnap, err := inst.CaptureSnapshot()
	if err != nil || restoredSnap.Digest != baseSnap.Digest {
		fmt.Fprintf(stderr, "wasm-inspect snapshot digest mismatch after restore: err=%v\n", err)
		return 1
	}
	exec2, err := inst.Call(context.Background(), "dispatch", 9)
	if err != nil || len(exec2.Results) != 1 || exec2.Results[0] != 41 {
		fmt.Fprintf(stderr, "wasm-inspect failed Call(dispatch) #2 post-restore: res=%+v err=%v\n", exec2, err)
		return 1
	}

	runWASI := func() ([32]byte, bool, error) {
		sb := wasi.NewSandbox(wasi.Config{
			MaxVFSBytes:    96,
			MaxOpenFDs:     8,
			MaxStdoutBytes: 48,
			Mounts: []wasi.PreopenMount{
				{GuestPath: "/work", Rights: wasi.RightAll},
			},
		})
		if errno := sb.PathCreateDirectory(3, "audit"); errno != wasi.ErrnoSuccess {
			return [32]byte{}, false, fmt.Errorf("PathCreateDirectory errno=%d", errno)
		}
		fd, errno := sb.PathOpen(3, "audit/checkpoint.bin", wasi.RightFDRead|wasi.RightFDWrite, true)
		if errno != wasi.ErrnoSuccess {
			return [32]byte{}, false, fmt.Errorf("PathOpen errno=%d", errno)
		}
		msg := []byte("wasi-v020-state")
		if _, errno := sb.FDPwrite(fd, msg, 0); errno != wasi.ErrnoSuccess {
			return [32]byte{}, false, fmt.Errorf("FDPwrite errno=%d", errno)
		}
		got, errno := sb.FDPread(fd, len(msg), 0)
		if errno != wasi.ErrnoSuccess || !bytes.Equal(got, msg) {
			return [32]byte{}, false, fmt.Errorf("FDPread mismatch got=%q errno=%d", string(got), errno)
		}
		_, vfsQ := sb.FDPwrite(fd, make([]byte, 128), 32)
		_, outQ := sb.FDWrite(1, make([]byte, 64))
		quotaOK := vfsQ == wasi.ErrnoNospec && outQ == wasi.ErrnoNospec
		return sb.StateDigest(), quotaOK, nil
	}
	d1, qOK1, err := runWASI()
	if err != nil {
		fmt.Fprintf(stderr, "wasm-inspect WASI run #1 failed: %v\n", err)
		return 1
	}
	d2, qOK2, err := runWASI()
	if err != nil || d1 != d2 || !qOK1 || !qOK2 {
		fmt.Fprintf(stderr, "wasm-inspect WASI deterministic digest/quota failed: d1=%x d2=%x q=%v/%v err=%v\n", d1, d2, qOK1, qOK2, err)
		return 1
	}

	report := map[string]any{
		"status":                        "ok",
		"wasm_validated":                true,
		"invalid_bytecode_rejected":     true,
		"call_indirect_result":          exec2.Results[0],
		"snapshot_digest_sha256":        hex.EncodeToString(baseSnap.Digest[:]),
		"snapshot_restored_exact":       true,
		"wasi_quotas_enforced":          true,
		"wasi_state_digest_sha256":      hex.EncodeToString(d1[:]),
	}
	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
	} else {
		fmt.Fprintf(stdout, "wasm-inspect self-test: PASS (call_indirect=%d, snap=%s..., wasi_digest=%s...)\n",
			exec2.Results[0], hex.EncodeToString(baseSnap.Digest[:8]), hex.EncodeToString(d1[:8]))
	}
	return 0
}

func cmdRealCohesiveInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("real-cohesive-inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	selfTest := fs.Bool("self-test", false, "Run v1.5.0 Shulman Real-Cohesive HoTT + Probabilistic DEL + 3D DEC Arbitrage Cube + Lyons RDE/rBergomi self-test")
	jsonOut := fs.Bool("json", false, "Emit structured JSON report")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*selfTest {
		fmt.Fprintln(stderr, "real-cohesive-inspect: pass --self-test [--json]")
		return 2
	}

	rcRep, err := gentzen.VerifyRealCohesiveSuite()
	if err != nil || !rcRep.AllChecksPassed {
		fmt.Fprintf(stderr, "real-cohesive-inspect failed VerifyRealCohesiveSuite: rep=%+v err=%v\n", rcRep, err)
		return 1
	}
	pdelRep, err := kripke.VerifyProbabilisticDELSuite()
	if err != nil || !pdelRep.AllChecksPassed {
		fmt.Fprintf(stderr, "real-cohesive-inspect failed VerifyProbabilisticDELSuite: rep=%+v err=%v\n", pdelRep, err)
		return 1
	}

	ccys := []string{"USD", "EUR", "JPY", "GBP"}
	tenors := []float64{1.0, 5.0}
	credits := []string{"IG", "HY"}
	lattice3D, err := fem.BuildCrossTenorToroidalLattice3D(ccys, tenors, credits)
	if err != nil {
		fmt.Fprintf(stderr, "real-cohesive-inspect failed BuildCrossTenorToroidalLattice3D: %v\n", err)
		return 1
	}
	azForm, err := fem.Azimuthal1Form3D(lattice3D)
	if err != nil {
		fmt.Fprintf(stderr, "real-cohesive-inspect failed Azimuthal1Form3D: %v\n", err)
		return 1
	}
	edge1 := make([]float64, len(azForm))
	for i, v := range azForm {
		edge1[i] = 0.02 * v
	}
	if len(edge1) > 0 {
		edge1[0] += 0.01
	}
	cubeRep, err := fem.Analyze3DCrossTenorArbitrageCube(fem.CrossTenorCubeConfig{
		Currencies:  ccys,
		Tenors:      tenors,
		CreditTiers: credits,
		Complex:     lattice3D,
		Edge1Form:   edge1,
	})
	if err != nil || !cubeRep.Decomposition.CertifiedOrthogonal || !cubeRep.HasStructuralHarmonicArbitrage {
		fmt.Fprintf(stderr, "real-cohesive-inspect failed Analyze3DCrossTenorArbitrageCube: rep=%+v err=%v\n", cubeRep, err)
		return 1
	}

	rdeRep, err := sde.VerifyPureLevyAreaRDEConvergence()
	if err != nil || !rdeRep.Certified {
		fmt.Fprintf(stderr, "real-cohesive-inspect failed VerifyPureLevyAreaRDEConvergence: rep=%+v err=%v\n", rdeRep, err)
		return 1
	}
	rbRes, err := sde.PriceRoughBergomiCall(sde.RoughBergomiParams{
		Spot:     100.0,
		Strike:   100.0,
		Rate:     0.02,
		Maturity: 0.25,
		V0:       0.04,
		Eta:      1.8,
		Rho:      -0.7,
		Hurst:    0.14,
	}, 24, 256, 20261115)
	if err != nil || rbRes.CallPrice <= 0 {
		fmt.Fprintf(stderr, "real-cohesive-inspect failed PriceRoughBergomiCall: res=%+v err=%v\n", rbRes, err)
		return 1
	}

	report := map[string]any{
		"status":                           "ok",
		"real_cohesive_hott_verified":      rcRep.AllChecksPassed,
		"probabilistic_del_verified":       pdelRep.AllChecksPassed,
		"arbitrage_3d_betti1":              cubeRep.Betti1,
		"arbitrage_3d_hodge_orthogonal":    cubeRep.Decomposition.CertifiedOrthogonal,
		"arbitrage_3d_structural_harmonic": cubeRep.HasStructuralHarmonicArbitrage,
		"rde_pure_levy_area_certified":     rdeRep.Certified,
		"rough_bergomi_call_price":         rbRes.CallPrice,
		"rough_bergomi_atm_skew":           rbRes.ATMSkew,
	}
	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
	} else {
		fmt.Fprintf(stdout, "real-cohesive-inspect self-test: PASS (RealCohesive+PDEL=verified, 3DCubeBetti1=%d, RDE=certified, rBergomi=%.4f)\n",
			cubeRep.Betti1, rbRes.CallPrice)
	}
	return 0
}
