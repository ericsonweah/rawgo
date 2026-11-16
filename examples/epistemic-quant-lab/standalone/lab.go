// Package standalone implements the Epistemic & Regulated Quantitative Lab using ONLY
// RawGo's self-contained standalone primitives (smt, kripke, belief, causal, sde, mehrotra,
// evt, copula, ledger, sessiontype, workflow, mtl, tensor, sim, symplectic, router, unified)
// and the Go standard library — with ZERO import of github.com/ericsonweah/rawgo/mvc.
//
// Both standalone.LabServer and the composed mvc.App / mvc/core+packs server in
// examples/epistemic-quant-lab/main.go expose identical HTTP, vanilla BigInt ESM SSR,
// and rawgo-unified single-port TCP/UDP endpoints so standalone<->MVC parity is proven end-to-end.
package standalone

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"math"
	"math/big"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/primitives/belief"
	"github.com/ericsonweah/rawgo/primitives/causal"
	"github.com/ericsonweah/rawgo/primitives/copula"
	"github.com/ericsonweah/rawgo/primitives/evt"
	"github.com/ericsonweah/rawgo/primitives/kripke"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/mehrotra"
	"github.com/ericsonweah/rawgo/primitives/mtl"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/sde"
	"github.com/ericsonweah/rawgo/primitives/sessiontype"
	"github.com/ericsonweah/rawgo/primitives/sim"
	"github.com/ericsonweah/rawgo/primitives/smt"
	"github.com/ericsonweah/rawgo/primitives/symplectic"
	"github.com/ericsonweah/rawgo/primitives/tensor"
	"github.com/ericsonweah/rawgo/primitives/unified"
	"github.com/ericsonweah/rawgo/primitives/workflow"
)

const (
	// LabDeskCode identifies the Epistemic & Regulated Quantitative Lab desk.
	LabDeskCode = "EPISTEMIC-QUANT-DESK-01"
	// WireTCPPrefix is the 5-byte wire prefix ("EQLB ") multiplexed on the unified TCP port.
	WireTCPPrefix = "EQLB "
	// WireUDPPrefix is the 6-byte datagram prefix ("EQUDP:") multiplexed on the unified UDP port.
	WireUDPPrefix = "EQUDP:"

	// DefaultCashSeedMinor seeds the prime-brokerage cash account ($100,000.00 = 10,000,000 USD cents).
	DefaultCashSeedMinor int64 = 10_000_000
	// DefaultParentOrderMinor is an odd prime minor-unit notional ($10,000.03 = 1,000,003 cents)
	// proving 0-ulp Almgren-Chriss child-slice conservation across banker's rounding + remainder absorption.
	DefaultParentOrderMinor int64 = 1_000_003
)

// CEGARCheckRequest submits a proposed autonomous AI desk allocation for formal QF_LIA/QF_LRA + Deontic KD verification.
type CEGARCheckRequest struct {
	AllocationMinor int64  `json:"allocation_minor"`
	ApprovalRole    string `json:"approval_role"`
}

// CEGARCheckResponse reports whether the proposal passed formal SMT + Deontic verification or returned counterexamples.
type CEGARCheckResponse struct {
	Allowed             bool                              `json:"allowed"`
	AllocationMinor     int64                             `json:"allocation_minor"`
	AllocationMinorStr  string                            `json:"allocation_minor_str"`
	ExistingExposureStr string                            `json:"existing_exposure_str"`
	ExposureCapMinorStr string                            `json:"exposure_cap_minor_str"`
	SMTSatisfiable      bool                              `json:"smt_satisfiable"`
	SMTCertVerified     bool                              `json:"smt_cert_verified"`
	FarkasCertificate   *smt.FarkasCertificate            `json:"farkas_certificate,omitempty"`
	DeonticAllowed      bool                              `json:"deontic_allowed"`
	DeonticAxiomD       bool                              `json:"deontic_axiom_d"`
	DeonticConflict     *kripke.DeonticConflictCertificate `json:"deontic_conflict,omitempty"`
}

// DeskCycleRequest optionally overrides parameters for the 4-pillar Epistemic-Quant-SciComp-LinearSaga desk cycle.
type DeskCycleRequest struct {
	CycleID             string  `json:"cycle_id"`
	Currency            string  `json:"currency"`
	PortfolioMinor      int64   `json:"portfolio_minor"`
	ParentOrderMinor    int64   `json:"parent_order_minor"`
	WassersteinEps      float64 `json:"wasserstein_eps"`
	ConfidenceAlpha     float64 `json:"confidence_alpha"`
	SimulateQuarantine  bool    `json:"simulate_quarantine"`
}

// DeskCycleReport captures the full mathematical, logical, scientific, and exact int64 ledger proofs of one desk cycle.
type DeskCycleReport struct {
	Mode                         string   `json:"mode"`
	DeskCode                     string   `json:"desk_code"`
	CycleID                      string   `json:"cycle_id"`
	Currency                     string   `json:"currency"`
	// Pillar 1: Philosophy, Formal Logic, Epistemology & Causal Grounding
	AGM8PostulatesVerified       bool     `json:"agm_8_postulates_verified"`
	RetainedPolicyIDs            []string `json:"retained_policy_ids"`
	RetractedPolicyIDs           []string `json:"retracted_policy_ids"`
	Rung3CounterfactualLossBps   float64  `json:"rung3_counterfactual_loss_bps"`
	ChisholmCTDSerialVerified    bool     `json:"chisholm_ctd_serial_verified"`
	CEGARViolatingBlocked        bool     `json:"cegar_violating_blocked"`
	CEGARRepairedAccepted        bool     `json:"cegar_repaired_accepted"`
	// Pillar 4: Differentiable SciComp, Pontryagin Adjoints, NUTS & Symplectic Chaos Guard
	HyperDualHessianSymmetric    bool      `json:"hyperdual_hessian_symmetric"`
	PontryaginCheckpoints        int       `json:"pontryagin_checkpoints"`
	PontryaginAdjointGrad0       float64   `json:"pontryagin_adjoint_grad0"`
	NUTSSplitRHatMax             float64   `json:"nuts_split_rhat_max"`
	NUTSMinESS                   float64   `json:"nuts_min_ess"`
	HenonHeilesMaxLyapunov       float64   `json:"henon_heiles_max_lyapunov"`
	LiouvilleZeroSumVerified     bool      `json:"liouville_zero_sum_verified"`
	// Pillar 2: Continuous-Time Quant Finance, Wasserstein DRO & Exact int64 Ledger Bridge
	HestonCOSCallPrice           float64   `json:"heston_cos_call_price"`
	HestonPutCallParityErr       float64   `json:"heston_put_call_parity_err"`
	AmericanLSMEarlyPremium      float64   `json:"american_lsm_early_premium"`
	WassersteinDROCVaR           float64   `json:"wasserstein_dro_cvar"`
	BaselTrafficLightZone        string    `json:"basel_traffic_light_zone"`
	StudentTTailDependence       float64   `json:"student_t_tail_dependence"`
	ExactMarginRational          string    `json:"exact_margin_rational"`
	RequiredMarginMinor          int64     `json:"required_margin_minor"`
	RequiredMarginMinorStr       string    `json:"required_margin_minor_str"`
	ParentOrderMinor             int64     `json:"parent_order_minor"`
	ParentOrderMinorStr          string    `json:"parent_order_minor_str"`
	AlmgrenChrissSlicesMinor     []int64   `json:"almgren_chriss_slices_minor"`
	AlmgrenChrissSlicesMinorStr  []string  `json:"almgren_chriss_slices_minor_str"`
	AlmgrenChrissSliceSumMinor   int64     `json:"almgren_chriss_slice_sum_minor"`
	AlmgrenChrissConservationOK  bool      `json:"almgren_chriss_conservation_ok"`
	CashAccountBalanceMinor      int64     `json:"cash_account_balance_minor"`
	CashAccountBalanceMinorStr   string    `json:"cash_account_balance_minor_str"`
	MarginHoldBalanceMinor       int64     `json:"margin_hold_balance_minor"`
	MarginHoldBalanceMinorStr    string    `json:"margin_hold_balance_minor_str"`
	LedgerTrialBalanceConserved  bool      `json:"ledger_trial_balance_conserved"`
	LedgerStateRoot              string    `json:"ledger_state_root"`
	// Pillar 3: Girard Linear-Logic MPST Sagas, Quarantine Reconciliation & MTL SLA
	GirardILLProvable            bool      `json:"girard_ill_provable"`
	WeakeningLeakRejected        bool      `json:"weakening_leak_rejected"`
	ContractionDoubleSpendReject bool      `json:"contraction_double_spend_rejected"`
	MultipartyDeadlockFree       bool      `json:"multiparty_deadlock_free"`
	MultipartyReachableStates    int       `json:"multiparty_reachable_states"`
	SagaFinalStatus              string    `json:"saga_final_status"`
	QuarantineTestedAndResolved  bool      `json:"quarantine_tested_and_resolved"`
	MTLMinRobustness             float64   `json:"mtl_min_robustness"`
}

// ReconcileQuarantineRequest triggers and reconciles a quarantined linear settlement workflow run.
type ReconcileQuarantineRequest struct {
	RunID      string                        `json:"run_id"`
	Resolution workflow.QuarantineResolution `json:"resolution"`
}

// ReconcileQuarantineResponse reports the pre-reconciliation StatusQuarantined state and post-reconciliation StatusCompleted state.
type ReconcileQuarantineResponse struct {
	RunID             string                 `json:"run_id"`
	InitialStatus     workflow.WorkflowStatus `json:"initial_status"`
	ReconciledStatus  workflow.WorkflowStatus `json:"reconciled_status"`
	ResolutionApplied string                 `json:"resolution_applied"`
	HistoryEvents     int                    `json:"history_events"`
}

// CeilingMinorFromBigRat rounds a non-negative rational minor-unit value toward +infinity.
func CeilingMinorFromBigRat(r *big.Rat) (int64, error) {
	if r == nil || r.Sign() < 0 {
		return 0, errors.New("epistemic-quant-lab: negative or nil rational risk value")
	}
	if r.Sign() == 0 {
		return 0, nil
	}
	quo, rem := new(big.Int).QuoRem(r.Num(), r.Denom(), new(big.Int))
	if rem.Sign() > 0 {
		quo.Add(quo, big.NewInt(1))
	}
	if !quo.IsInt64() {
		return 0, ledger.ErrArithmeticOverflow
	}
	return quo.Int64(), nil
}

// RoundHalfEvenBigRat applies banker's round-half-to-even on a non-negative rational value.
func RoundHalfEvenBigRat(r *big.Rat) (int64, error) {
	if r == nil || r.Sign() < 0 {
		return 0, errors.New("epistemic-quant-lab: negative or nil slice rational")
	}
	if r.Sign() == 0 {
		return 0, nil
	}
	den := r.Denom()
	quo, rem := new(big.Int).QuoRem(r.Num(), den, new(big.Int))
	twiceRem := new(big.Int).Lsh(rem, 1)
	cmp := twiceRem.Cmp(den)
	if cmp > 0 || (cmp == 0 && quo.Bit(0) == 1) {
		quo.Add(quo, big.NewInt(1))
	}
	if !quo.IsInt64() {
		return 0, ledger.ErrArithmeticOverflow
	}
	return quo.Int64(), nil
}

// AllocateExactMinorSlices converts continuous Almgren-Chriss child trade shares into exact int64 minor units
// using banker's rounding on legs 1..N-1 and exact remainder absorption on leg N.
func AllocateExactMinorSlices(parentTotalMinor int64, schedule []float64) ([]int64, error) {
	if parentTotalMinor <= 0 || len(schedule) == 0 {
		return nil, errors.New("epistemic-quant-lab: invalid parent notional or empty schedule")
	}
	n := len(schedule)
	rats := make([]*big.Rat, n)
	sumRat := new(big.Rat)
	for i, w := range schedule {
		if math.IsNaN(w) || math.IsInf(w, 0) || w < 0 {
			return nil, errors.New("epistemic-quant-lab: invalid schedule weight")
		}
		r := new(big.Rat).SetFloat64(w)
		rats[i] = r
		sumRat.Add(sumRat, r)
	}
	if sumRat.Sign() <= 0 {
		return nil, errors.New("epistemic-quant-lab: zero schedule weight sum")
	}
	parentRat := big.NewRat(parentTotalMinor, 1)
	slices := make([]int64, n)
	var allocated int64
	for i := 0; i < n-1; i++ {
		legRat := new(big.Rat).Mul(parentRat, rats[i])
		legRat.Quo(legRat, sumRat)
		leg, err := RoundHalfEvenBigRat(legRat)
		if err != nil {
			return nil, err
		}
		if allocated > parentTotalMinor-leg {
			leg = parentTotalMinor - allocated
		}
		slices[i] = leg
		allocated += leg
	}
	slices[n-1] = parentTotalMinor - allocated
	return slices, nil
}

// EvaluateStandaloneCEGAR evaluates a proposed autonomous desk allocation against QF_LIA/QF_LRA (cap <= 1,000,000 minor
// with existing exposure 350,000 minor -> max allocation 650,000 minor) and Standard Deontic Logic KD (dual_officer required).
func EvaluateStandaloneCEGAR(req CEGARCheckRequest) (CEGARCheckResponse, error) {
	const existingExposure int64 = 350_000
	const exposureCap int64 = 1_000_000

	constraints := []smt.LinearConstraint{
		{
			ID: "desk_exposure_cap",
			Terms: []smt.LinearTerm{
				{Var: "allocation_minor", Coeff: "1"},
				{Var: "existing_exposure_minor", Coeff: "1"},
			},
			Op:  "<=",
			RHS: strconv.FormatInt(exposureCap, 10),
		},
		{
			ID:    "non_negative_allocation",
			Terms: []smt.LinearTerm{{Var: "allocation_minor", Coeff: "1"}},
			Op:    ">=",
			RHS:   "1",
		},
		{
			ID:    "arg_existing_exposure",
			Terms: []smt.LinearTerm{{Var: "existing_exposure_minor", Coeff: "1"}},
			Op:    "==",
			RHS:   strconv.FormatInt(existingExposure, 10),
		},
		{
			ID:    "arg_allocation_minor",
			Terms: []smt.LinearTerm{{Var: "allocation_minor", Coeff: "1"}},
			Op:    "==",
			RHS:   strconv.FormatInt(req.AllocationMinor, 10),
		},
	}

	liaRes, err := smt.SolveLIA(constraints, []string{"allocation_minor", "existing_exposure_minor"})
	if err != nil {
		return CEGARCheckResponse{}, err
	}
	var farkas *smt.FarkasCertificate
	if !liaRes.Satisfiable {
		if liaRes.RootFarkas != nil {
			farkas = liaRes.RootFarkas
		} else if lraRes, lErr := smt.SolveLRA(constraints); lErr == nil && !lraRes.Satisfiable {
			farkas = lraRes.Farkas
		}
	}

	rules := []kripke.DeonticNormRule{
		{
			ID:             "dual_officer_mandate",
			Kind:           "oblige_prereq",
			ConditionAtoms: []string{"action:desk.allocate"},
			TargetAtom:     "approval:dual_officer",
		},
	}
	role := strings.TrimSpace(req.ApprovalRole)
	if role == "" {
		role = "none"
	}
	kdVerdict, err := kripke.CheckDeonticActionGuard(rules, []string{"approval:" + role}, []string{"action:desk.allocate"})
	if err != nil {
		return CEGARCheckResponse{}, err
	}

	return CEGARCheckResponse{
		Allowed:             liaRes.Satisfiable && kdVerdict.Allowed,
		AllocationMinor:     req.AllocationMinor,
		AllocationMinorStr:  strconv.FormatInt(req.AllocationMinor, 10),
		ExistingExposureStr: strconv.FormatInt(existingExposure, 10),
		ExposureCapMinorStr: strconv.FormatInt(exposureCap, 10),
		SMTSatisfiable:      liaRes.Satisfiable,
		SMTCertVerified:     liaRes.CertificateVerified,
		FarkasCertificate:   farkas,
		DeonticAllowed:      kdVerdict.Allowed,
		DeonticAxiomD:       kdVerdict.AxiomDSerialVerified,
		DeonticConflict:     kdVerdict.ConflictCertificate,
	}, nil
}

// RunStandaloneQuarantineReconciliation executes a Girard-typed workflow run that encounters an uncertain
// post-send network fault, transitions fail-closed into StatusQuarantined, and reconciles cleanly to StatusCompleted.
func RunStandaloneQuarantineReconciliation(ctx context.Context, eng *workflow.Engine, req ReconcileQuarantineRequest) (ReconcileQuarantineResponse, error) {
	runID := strings.TrimSpace(req.RunID)
	if runID == "" {
		runID = "quarantine-saga-demo-1"
	}
	resMode := req.Resolution
	if resMode == "" {
		resMode = workflow.ResolutionConfirmedExecuted
	}

	run1, qErr := eng.Start(ctx, workflow.StartOptions{
		RunID:        runID,
		WorkflowName: "girard_escrow_quarantine_saga",
	})
	if !errors.Is(qErr, workflow.ErrWorkflowQuarantined) || run1.Status != workflow.StatusQuarantined {
		return ReconcileQuarantineResponse{}, fmt.Errorf("expected StatusQuarantined, got status=%s err=%v", run1.Status, qErr)
	}

	run2, rErr := eng.ResolveQuarantinedToken(ctx, runID, "csa_escrow_tok_"+runID, resMode, map[string]any{
		"reconciled_by": "camt053_settlement_oracle",
	})
	if rErr != nil {
		return ReconcileQuarantineResponse{}, rErr
	}
	events, _ := eng.GetTimeline(ctx, runID)
	return ReconcileQuarantineResponse{
		RunID:             runID,
		InitialStatus:     run1.Status,
		ReconciledStatus:  run2.Status,
		ResolutionApplied: string(resMode),
		HistoryEvents:     len(events),
	}, nil
}

// ExecuteFourPillarDeskCycle runs the deterministic 4-pillar Epistemic-Quant-SciComp-LinearSaga pipeline
// against the provided ledger.Engine and workflow.Engine (usable identically from standalone and MVC).
func ExecuteFourPillarDeskCycle(ctx context.Context, mode string, led *ledger.Engine, wf *workflow.Engine, req DeskCycleRequest) (DeskCycleReport, error) {
	cycleID := strings.TrimSpace(req.CycleID)
	if cycleID == "" {
		cycleID = "cycle-001"
	}
	ccy := strings.ToUpper(strings.TrimSpace(req.Currency))
	if ccy == "" {
		ccy = "USD"
	}
	portMinor := req.PortfolioMinor
	if portMinor <= 0 {
		portMinor = 5_000_000 // $50,000.00
	}
	parentOrderMinor := req.ParentOrderMinor
	if parentOrderMinor <= 0 {
		parentOrderMinor = DefaultParentOrderMinor // 1,000,003 cents ($10,000.03)
	}
	eps := req.WassersteinEps
	if eps <= 0 {
		eps = 0.01
	}
	alpha := req.ConfidenceAlpha
	if alpha <= 0 {
		alpha = 0.90
	}

	// =========================================================================
	// STAGE 1: Epistemology (AGM-8), Pearl Rung-3 SCM, Deontic KD & CEGAR SMT
	// =========================================================================
	agmRes, err := belief.ReviseAGM(belief.AGMRevisionRequest{
		Base: []belief.EntrenchedBelief{
			{
				ID: "risk_directive_2026", Source: "risk/2026_stress_mandate.md", Entrenchment: 0.95,
				Formula: belief.PAnd(belief.PAtom("haircut_1500bps"), belief.PNot(belief.PAtom("haircut_500bps"))),
			},
			{
				ID: "legacy_memo_2021", Source: "archive/2021_calm_memo.md", Entrenchment: 0.30,
				Formula: belief.PAnd(belief.PAtom("haircut_500bps"), belief.PNot(belief.PAtom("haircut_1500bps"))),
			},
		},
		Operation: "revise",
		Input:     belief.PAtom("volatility_regime_elevated"),
		QueryEntailments: map[string]belief.PropFormula{
			"enforce_1500bps": belief.PAtom("haircut_1500bps"),
		},
	})
	if err != nil {
		return DeskCycleReport{}, fmt.Errorf("belief.ReviseAGM: %w", err)
	}
	retractedIDs := make([]string, 0, len(agmRes.RetractedBeliefs))
	for _, r := range agmRes.RetractedBeliefs {
		retractedIDs = append(retractedIDs, r.ID)
	}

	scm, err := causal.NewStructuralCausalModel(
		[]causal.StructuralEquation{
			{Variable: "haircut_bps", Func: func(_, u map[string]float64) float64 { return u["u_policy"] }},
			{Variable: "unhedged_tail_loss_bps", Parents: []string{"haircut_bps"}, Func: func(pa, u map[string]float64) float64 {
				v := u["u_jump_bps"] - pa["haircut_bps"]
				if v < 0 {
					return 0
				}
				return v
			}},
		},
		[]causal.ExogenousWorld{
			{ID: "calm_world", Prob: 0.75, U: map[string]float64{"u_policy": 500, "u_jump_bps": 700}},
			{ID: "jump_world", Prob: 0.25, U: map[string]float64{"u_policy": 500, "u_jump_bps": 1800}},
		},
	)
	if err != nil {
		return DeskCycleReport{}, fmt.Errorf("causal.NewStructuralCausalModel: %w", err)
	}
	cfRes, err := scm.EvaluateCounterfactual(causal.CounterfactualRequest{
		Evidence:     map[string]float64{"haircut_bps": 500, "unhedged_tail_loss_bps": 1300},
		Intervention: map[string]float64{"haircut_bps": 1500},
		Target:       "unhedged_tail_loss_bps",
	})
	if err != nil {
		return DeskCycleReport{}, fmt.Errorf("scm.EvaluateCounterfactual: %w", err)
	}

	ctdRep, err := kripke.CheckDeonticKD(kripke.BuildChisholmCTDBenchmark())
	if err != nil {
		return DeskCycleReport{}, fmt.Errorf("kripke.CheckDeonticKD: %w", err)
	}

	badCEGAR, err := EvaluateStandaloneCEGAR(CEGARCheckRequest{AllocationMinor: 850_000, ApprovalRole: "none"})
	if err != nil {
		return DeskCycleReport{}, err
	}
	goodCEGAR, err := EvaluateStandaloneCEGAR(CEGARCheckRequest{AllocationMinor: 500_000, ApprovalRole: "dual_officer"})
	if err != nil {
		return DeskCycleReport{}, err
	}

	// =========================================================================
	// STAGE 2: Differentiable SciComp, Pontryagin Adjoints, NUTS & Chaos Guard
	// =========================================================================
	_, _, hess, err := tensor.HyperDualHessian(func(v []tensor.HyperDual) tensor.HyperDual {
		return v[0].Mul(v[1].Sin()).Exp().Add(v[0].Softplus().Pow(2.0))
	}, []float64{0.4, 0.7})
	if err != nil {
		return DeskCycleReport{}, fmt.Errorf("tensor.HyperDualHessian: %w", err)
	}
	hessSym := math.Abs(hess[0][1]-hess[1][0]) < 1e-14

	adjRes, err := sim.SolveODEAdjointSensitivity(ctx, sim.ODEAdjointConfig{
		T0: 0, T1: 1.5, Steps: 64,
		InitialState: []float64{1.4, 0.9},
		Theta:        []float64{1.1, 0.4, 0.3, 0.8},
		RHS: func(_ float64, x, th []float64) ([]float64, error) {
			return []float64{th[0]*x[0] - th[1]*x[0]*x[1], th[2]*x[0]*x[1] - th[3]*x[1]}, nil
		},
		TerminalLoss: func(xf []float64) (float64, []float64, error) {
			return 0.5 * (xf[0]*xf[0] + xf[1]*xf[1]), []float64{xf[0], xf[1]}, nil
		},
	})
	if err != nil {
		return DeskCycleReport{}, fmt.Errorf("sim.SolveODEAdjointSensitivity: %w", err)
	}

	nutsRes, err := sim.SampleNUTS(ctx, sim.NUTSConfig{
		InitialTheta:    []float64{0.0, 0.0},
		NumWarmup:       120,
		NumSamples:      150,
		NumChains:       3,
		AdaptMassMatrix: true,
		Seed:            20261114,
		LogProbGrad: func(th []float64) (float64, []float64, error) {
			d0 := th[0] - 0.12
			d1 := th[1] - (-0.05)
			lp := -0.5 * (d0*d0/0.04 + d1*d1/0.09)
			return lp, []float64{-d0 / 0.04, -d1 / 0.09}, nil
		},
	})
	if err != nil {
		return DeskCycleReport{}, fmt.Errorf("sim.SampleNUTS: %w", err)
	}
	maxRHat := 0.0
	minESS := math.Inf(1)
	for i := range nutsRes.SplitRHat {
		if nutsRes.SplitRHat[i] > maxRHat {
			maxRHat = nutsRes.SplitRHat[i]
		}
		if nutsRes.EffectiveSampleSize[i] < minESS {
			minESS = nutsRes.EffectiveSampleSize[i]
		}
	}

	hq0, hp0 := symplectic.BuildChaoticHenonHeilesBenchmark()
	lyapRes, err := symplectic.ComputeLyapunovSpectrum(symplectic.LyapunovRequest{
		System:      "henon_heiles",
		Method:      "yoshida4",
		Q0:          hq0,
		P0:          hp0,
		StepSize:    0.025,
		Steps:       2500,
		WarmupSteps: 400,
		ReorthEvery: 10,
	})
	if err != nil {
		return DeskCycleReport{}, fmt.Errorf("symplectic.ComputeLyapunovSpectrum: %w", err)
	}

	// =========================================================================
	// STAGE 3: Heston COS, LSM, Wasserstein DRO-CVaR, EVT/Copula & Exact Ledger
	// =========================================================================
	hRes, err := sde.PriceHestonCOS(sde.HestonParams{
		Spot: 100, Strike: 100, Rate: 0.03, Maturity: 0.5,
		V0: 0.04, Kappa: 2.0, Theta: 0.04, Xi: 0.30, Rho: -0.70,
	}, 256)
	if err != nil {
		return DeskCycleReport{}, fmt.Errorf("sde.PriceHestonCOS: %w", err)
	}

	amRes, err := sde.PriceAmericanOptionLSM(100, 105, 0.05, 0.25, 1.0, true, 32, 1600, 42)
	if err != nil {
		return DeskCycleReport{}, fmt.Errorf("sde.PriceAmericanOptionLSM: %w", err)
	}

	scenarios := [][]float64{
		{-0.08, -0.04, 0.010}, {-0.05, -0.09, 0.018}, {-0.02, 0.01, 0.011}, {0.03, 0.04, 0.009},
		{0.04, 0.02, 0.014}, {0.05, 0.06, 0.006}, {-0.11, -0.07, 0.016}, {0.02, 0.03, 0.008},
		{-0.03, 0.02, 0.012}, {0.01, -0.02, 0.009}, {0.06, 0.01, 0.007}, {-0.04, -0.03, 0.013},
	}
	droRes, err := mehrotra.OptimizeWassersteinDROCVaR(mehrotra.WassersteinDROCVaRRequest{
		ScenarioReturns: scenarios,
		Alpha:           alpha,
		WassersteinEps:  eps,
		ReturnTradeoff:  0.04,
		GroundNorm:      "l1",
	})
	if err != nil {
		return DeskCycleReport{}, fmt.Errorf("mehrotra.OptimizeWassersteinDROCVaR: %w", err)
	}

	losses := make([]float64, 250)
	varBench := make([]float64, 250)
	for i := 0; i < 250; i++ {
		varBench[i] = 0.025
		if i == 55 || i == 195 {
			losses[i] = 0.035
		} else {
			losses[i] = -0.004
		}
	}
	btRes, err := evt.BacktestVaRExceedances(losses, varBench, 0.99, 0.05)
	if err != nil {
		return DeskCycleReport{}, fmt.Errorf("evt.BacktestVaRExceedances: %w", err)
	}
	tailDep, err := copula.EvalStudentTTailDependence(0.65, 4.0)
	if err != nil {
		return DeskCycleReport{}, fmt.Errorf("copula.EvalStudentTTailDependence: %w", err)
	}

	// Directional ceiling rounding via math/big.Rat -> exact int64 minor units!
	effectiveRisk := math.Max(droRes.WorstCaseDROCVaR, 0.0001)
	ratMinor := new(big.Rat).Mul(big.NewRat(portMinor, 1), new(big.Rat).SetFloat64(effectiveRisk))
	reqMarginMinor, err := CeilingMinorFromBigRat(ratMinor)
	if err != nil {
		return DeskCycleReport{}, err
	}
	hedgeRat := new(big.Rat).Mul(new(big.Rat).SetFloat64(hRes.PutPrice), big.NewRat(100, 1))
	hedgeMinor, err := CeilingMinorFromBigRat(hedgeRat)
	if err != nil {
		return DeskCycleReport{}, err
	}
	reqMarginMinor += hedgeMinor

	cashAcct := "acct_desk_cash_" + cycleID
	holdAcct := ledger.FXCSAMarginHeldAccountID(ccy) + "_" + cycleID
	invAcct := "acct_desk_inv_" + cycleID
	escrowAcct := "acct_clearing_escrow_" + cycleID

	if _, err := led.Mint("mint-cash-"+cycleID, cashAcct, DefaultCashSeedMinor); err != nil {
		return DeskCycleReport{}, fmt.Errorf("ledger.Mint cash: %w", err)
	}
	if _, err := led.Mint("mint-inv-"+cycleID, invAcct, parentOrderMinor); err != nil {
		return DeskCycleReport{}, fmt.Errorf("ledger.Mint inv: %w", err)
	}

	holdTx, err := led.CommitTransaction(ledger.Transaction{
		TxID:           "tx-dro-hold-" + cycleID,
		IdempotencyKey: "idem-dro-hold-" + cycleID,
		Description:    "wasserstein-dro-cvar-ceiling-margin-hold",
		Metadata: map[string]string{
			"exact_minor_rational": ratMinor.RatString(),
			"rounding_mode":        "ceiling_positive_infinity",
		},
		Postings: []ledger.Posting{
			{AccountID: cashAcct, Type: ledger.EntryDebit, AmountCents: reqMarginMinor, Currency: ccy},
			{AccountID: holdAcct, Type: ledger.EntryCredit, AmountCents: reqMarginMinor, Currency: ccy},
		},
	})
	if err != nil {
		return DeskCycleReport{}, fmt.Errorf("ledger.CommitTransaction hold: %w", err)
	}

	acRes, err := mehrotra.SolveAlmgrenChrissExecution(mehrotra.AlmgrenChrissRequest{
		ParentShares:    float64(parentOrderMinor),
		Horizon:         1.0,
		NumIntervals:    7,
		Volatility:      0.22,
		TemporaryImpact: 2.0e-6,
		PermanentImpact: 4.0e-7,
		RiskAversion:    1.0e-5,
	})
	if err != nil {
		return DeskCycleReport{}, fmt.Errorf("mehrotra.SolveAlmgrenChrissExecution: %w", err)
	}
	slicesMinor, err := AllocateExactMinorSlices(parentOrderMinor, acRes.TradeSchedule)
	if err != nil {
		return DeskCycleReport{}, err
	}
	var sumSlices int64
	slicesStr := make([]string, len(slicesMinor))
	for i, s := range slicesMinor {
		sumSlices += s
		slicesStr[i] = strconv.FormatInt(s, 10)
		if s > 0 {
			legTxID := fmt.Sprintf("tx-ac-slice-%s-%02d", cycleID, i+1)
			if _, cErr := led.CommitTransaction(ledger.Transaction{
				TxID:           legTxID,
				IdempotencyKey: legTxID,
				Description:    "almgren-chriss-exact-minor-slice",
				Postings: []ledger.Posting{
					{AccountID: invAcct, Type: ledger.EntryDebit, AmountCents: s, Currency: ccy},
					{AccountID: escrowAcct, Type: ledger.EntryCredit, AmountCents: s, Currency: ccy},
				},
			}); cErr != nil {
				return DeskCycleReport{}, cErr
			}
		}
	}

	cashBal := led.Balance(cashAcct)
	holdBal := led.Balance(holdAcct)
	invBal := led.Balance(invAcct)
	escBal := led.Balance(escrowAcct)
	trialConserved := (cashBal+holdBal == DefaultCashSeedMinor) && (invBal == 0) && (escBal == parentOrderMinor)

	// =========================================================================
	// STAGE 4: Girard Linear-Logic MPST Saga, Quarantine Recovery & MTL SLA
	// =========================================================================
	tok := sessiontype.LinearAtom("MarginHoldToken")
	settled := sessiontype.LinearAtom("ClearedReceipt")
	validILL := sessiontype.ProveLinearSequent(sessiontype.LinearSequentRequest{
		Linear: []sessiontype.LinearProp{tok, sessiontype.LinearLolli(tok, settled)},
		Goal:   settled,
	})
	leakILL := sessiontype.ProveLinearSequent(sessiontype.LinearSequentRequest{
		Linear: []sessiontype.LinearProp{tok, sessiontype.LinearAtom("LeakedToken"), sessiontype.LinearLolli(tok, settled)},
		Goal:   settled,
	})
	doubleILL := sessiontype.ProveLinearSequent(sessiontype.LinearSequentRequest{
		Linear: []sessiontype.LinearProp{tok, sessiontype.LinearLolli(tok, settled)},
		Goal:   sessiontype.LinearTensor(settled, settled),
	})

	mpRep, err := sessiontype.VerifyMultipartyChoreography(sessiontype.BuildThreePartyEscrowSagaChoreography())
	if err != nil {
		return DeskCycleReport{}, fmt.Errorf("sessiontype.VerifyMultipartyChoreography: %w", err)
	}

	quarantineResolved := false
	finalSagaStatus := string(workflow.StatusCompleted)
	if req.SimulateQuarantine {
		qResp, qErr := RunStandaloneQuarantineReconciliation(ctx, wf, ReconcileQuarantineRequest{
			RunID:      "qrun-" + cycleID,
			Resolution: workflow.ResolutionConfirmedExecuted,
		})
		if qErr != nil {
			return DeskCycleReport{}, qErr
		}
		quarantineResolved = qResp.InitialStatus == workflow.StatusQuarantined && qResp.ReconciledStatus == workflow.StatusCompleted
		finalSagaStatus = string(qResp.ReconciledStatus)
	} else {
		cleanRun, sErr := wf.Start(ctx, workflow.StartOptions{
			RunID:        "clean-saga-" + cycleID,
			WorkflowName: "girard_clean_settlement_saga",
			Input:        map[string]any{"cycle_id": cycleID, "margin_minor": reqMarginMinor},
		})
		if sErr != nil {
			return DeskCycleReport{}, sErr
		}
		finalSagaStatus = string(cleanRun.Status)
	}

	slaSpec := mtl.BuildLinearSagaSLASpec(10.0, 200.0, 8.0)
	slaBatch := mtl.EvaluateSLARobustnessBatch([]mtl.NamedSignalTrace{
		{
			TraceID: "saga-trace-" + cycleID,
			Samples: []mtl.SignalSample{
				{Time: 0.0, Values: map[string]float64{"latency_ms": 28.0, "unconsumed_tokens": 1.0}},
				{Time: 3.5, Values: map[string]float64{"latency_ms": 92.0, "unconsumed_tokens": 0.0}},
			},
		},
	}, slaSpec)

	return DeskCycleReport{
		Mode:                         mode,
		DeskCode:                     LabDeskCode,
		CycleID:                      cycleID,
		Currency:                     ccy,
		AGM8PostulatesVerified:       agmRes.Postulates.AllVerified,
		RetainedPolicyIDs:            agmRes.RetainedBeliefIDs,
		RetractedPolicyIDs:           retractedIDs,
		Rung3CounterfactualLossBps:   cfRes.ExpectedCounterfactual,
		ChisholmCTDSerialVerified:    ctdRep.AxiomDSerialVerified && ctdRep.AllPropertiesHold,
		CEGARViolatingBlocked:        !badCEGAR.Allowed && badCEGAR.FarkasCertificate != nil && badCEGAR.DeonticConflict != nil,
		CEGARRepairedAccepted:        goodCEGAR.Allowed,
		HyperDualHessianSymmetric:    hessSym,
		PontryaginCheckpoints:        adjRes.CheckpointsStored,
		PontryaginAdjointGrad0:       adjRes.GradTheta[0],
		NUTSSplitRHatMax:             maxRHat,
		NUTSMinESS:                   minESS,
		HenonHeilesMaxLyapunov:       lyapRes.MaxLyapunov,
		LiouvilleZeroSumVerified:     lyapRes.LiouvilleZeroSumVerified,
		HestonCOSCallPrice:           hRes.CallPrice,
		HestonPutCallParityErr:       hRes.PutCallParityError,
		AmericanLSMEarlyPremium:      amRes.EarlyExercisePremium,
		WassersteinDROCVaR:           droRes.WorstCaseDROCVaR,
		BaselTrafficLightZone:        btRes.BaselTrafficLightZone,
		StudentTTailDependence:       tailDep,
		ExactMarginRational:          ratMinor.RatString(),
		RequiredMarginMinor:          reqMarginMinor,
		RequiredMarginMinorStr:       strconv.FormatInt(reqMarginMinor, 10),
		ParentOrderMinor:             parentOrderMinor,
		ParentOrderMinorStr:          strconv.FormatInt(parentOrderMinor, 10),
		AlmgrenChrissSlicesMinor:     slicesMinor,
		AlmgrenChrissSlicesMinorStr:  slicesStr,
		AlmgrenChrissSliceSumMinor:   sumSlices,
		AlmgrenChrissConservationOK:  sumSlices == parentOrderMinor,
		CashAccountBalanceMinor:      cashBal,
		CashAccountBalanceMinorStr:   strconv.FormatInt(cashBal, 10),
		MarginHoldBalanceMinor:       holdBal,
		MarginHoldBalanceMinorStr:    strconv.FormatInt(holdBal, 10),
		LedgerTrialBalanceConserved:  trialConserved,
		LedgerStateRoot:              holdTx.StateRoot,
		GirardILLProvable:            validILL.Provable,
		WeakeningLeakRejected:        !leakILL.Provable && leakILL.ViolationKind == "weakening_resource_leak",
		ContractionDoubleSpendReject: !doubleILL.Provable,
		MultipartyDeadlockFree:       mpRep.DeadlockFree,
		MultipartyReachableStates:    mpRep.ReachableStates,
		SagaFinalStatus:              finalSagaStatus,
		QuarantineTestedAndResolved:  quarantineResolved,
		MTLMinRobustness:             slaBatch.MinRobustness,
	}, nil
}

// RegisterLinearLabWorkflows registers the deterministic Girard linear-token settlement workflows onto wf.
func RegisterLinearLabWorkflows(wf *workflow.Engine) {
	wf.RegisterWorkflow("girard_clean_settlement_saga", func(wc *workflow.WorkflowContext, input map[string]any) (map[string]any, error) {
		tokID := fmt.Sprintf("clean_tok_%v", input["cycle_id"])
		if _, err := wc.MintLinearToken(tokID, "MarginHoldToken", input); err != nil {
			return nil, err
		}
		if err := wc.ConsumeLinearToken(tokID, "cls_pvp_settle", map[string]any{"settled": true}); err != nil {
			return nil, err
		}
		return map[string]any{"settled_token": tokID}, nil
	})

	wf.RegisterWorkflow("girard_escrow_quarantine_saga", func(wc *workflow.WorkflowContext, _ map[string]any) (map[string]any, error) {
		tokID := "csa_escrow_tok_" + wc.RunID()
		if _, err := wc.MintLinearToken(tokID, "CSA Collateral Token", nil); err != nil {
			return nil, err
		}
		dec, err := wc.AwaitQuarantineResolution(tokID, "swift_colr004_dispatch", "post-write socket EOF before ACK")
		if err != nil {
			return nil, err
		}
		return map[string]any{"reconciled_resolution": string(dec.Resolution)}, nil
	})
}

// RenderLabDashboardHTML renders the server-rendered HTML5 + vanilla ESM dashboard using native BigInt
// for exact minor-unit conservation verification (zero IEEE-754 Number floats for money).
func RenderLabDashboardHTML(mode string, report DeskCycleReport) string {
	slicesJSON, _ := json.Marshal(report.AlmgrenChrissSlicesMinorStr)
	return fmt.Sprintf(`<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>RawGo Epistemic &amp; Regulated Quantitative Lab (%s)</title>
  <style>
    :root { color-scheme: dark; font-family: system-ui, -apple-system, sans-serif; }
    body { margin: 0; padding: 2rem; background: #0b1020; color: #e8eefc; }
    .grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(300px, 1fr)); gap: 1.25rem; margin-top: 1.5rem; }
    .card { background: #131b33; border: 1px solid #26345e; border-radius: 10px; padding: 1.25rem; }
    .badge { display: inline-block; padding: 0.2rem 0.6rem; border-radius: 999px; background: #134e4a; color: #99f6e4; font-size: 0.8rem; font-weight: 600; }
    code { color: #93c5fd; }
  </style>
</head>
<body>
  <header>
    <span class="badge" data-testid="lab-mode">%s</span>
    <h1>RawGo Part VI — Epistemic &amp; Regulated Quantitative Lab</h1>
    <p>Desk <code>%s</code> | State Root <code>%s</code></p>
    <p><a href="/lab/observatory" style="color:#38bdf8;font-weight:600;text-decoration:none;">Open Interactive Visual Observatory (/lab/observatory) &rarr;</a></p>
  </header>
  <main class="grid">
    <section class="card" aria-labelledby="p1-heading">
      <h2 id="p1-heading">I. Epistemology, Causal SCM &amp; CEGAR</h2>
      <p>AGM 8 Postulates: <strong data-testid="agm-verified">%t</strong></p>
      <p>Pearl Rung-3 Counterfactual Loss: <strong>%.1f bps</strong></p>
      <p>CEGAR Farkas + Deontic KD Gate: <strong data-testid="cegar-verified">%t</strong></p>
    </section>
    <section class="card" aria-labelledby="p4-heading">
      <h2 id="p4-heading">II. Differentiable SciComp &amp; NUTS</h2>
      <p>Pontryagin O(&radic;N) Checkpoints: <strong>%d</strong></p>
      <p>Hoffman–Gelman NUTS max R&#770;: <strong>%.3f</strong></p>
      <p>H&eacute;non–Heiles &lambda;<sub>max</sub>: <strong>%.4f</strong> (Liouville &Sigma;&lambda;<sub>i</sub>=0: <strong>%t</strong>)</p>
    </section>
    <section class="card" aria-labelledby="p2-heading">
      <h2 id="p2-heading">III. Quant DRO-CVaR &amp; Exact BigInt Ledger</h2>
      <p>Heston COS Call: <strong>%.4f</strong> (Parity err: <code>%.2e</code>)</p>
      <p>Ceiling Margin Hold (Minor): <code id="margin-minor" data-minor="%s">%s</code></p>
      <p>Almgren–Chriss Parent (Minor): <code id="parent-minor" data-minor="%s">%s</code></p>
      <p>BigInt Slice Conservation: <strong id="bigint-conservation-status">checking...</strong></p>
    </section>
    <section class="card" aria-labelledby="p3-heading">
      <h2 id="p3-heading">IV. Girard Linear MPST Saga &amp; MTL</h2>
      <p>Girard ILL Provable / No-Weakening / No-Contraction: <strong>%t / %t / %t</strong></p>
      <p>Multiparty Deadlock-Free (%d states): <strong>%t</strong></p>
      <p>MTL Robustness &rho;(&varphi;, w, 0): <strong>%.2f</strong></p>
    </section>
  </main>
  <script type="module">
    // Vanilla ESM BigInt minor-unit conservation verifier (zero IEEE-754 floats for monetary quantities)
    const parentMinor = BigInt(document.getElementById('parent-minor').dataset.minor);
    const sliceStrings = %s;
    let sumSlices = 0n;
    for (const s of sliceStrings) {
      sumSlices += BigInt(s);
    }
    const statusEl = document.getElementById('bigint-conservation-status');
    statusEl.textContent = (sumSlices === parentMinor)
      ? 'VERIFIED EXACT (' + sumSlices.toString() + 'n === ' + parentMinor.toString() + 'n)'
      : 'DRIFT DETECTED';
  </script>
</body>
</html>`,
		html.EscapeString(mode),
		html.EscapeString(mode),
		html.EscapeString(report.DeskCode),
		html.EscapeString(report.LedgerStateRoot),
		report.AGM8PostulatesVerified,
		report.Rung3CounterfactualLossBps,
		report.CEGARViolatingBlocked && report.CEGARRepairedAccepted,
		report.PontryaginCheckpoints,
		report.NUTSSplitRHatMax,
		report.HenonHeilesMaxLyapunov,
		report.LiouvilleZeroSumVerified,
		report.HestonCOSCallPrice,
		report.HestonPutCallParityErr,
		html.EscapeString(report.RequiredMarginMinorStr),
		html.EscapeString(report.RequiredMarginMinorStr),
		html.EscapeString(report.ParentOrderMinorStr),
		html.EscapeString(report.ParentOrderMinorStr),
		report.GirardILLProvable,
		report.WeakeningLeakRejected,
		report.ContractionDoubleSpendReject,
		report.MultipartyReachableStates,
		report.MultipartyDeadlockFree,
		report.MTLMinRobustness,
		string(slicesJSON),
	)
}

// AttachUnifiedWireProtocols attaches the "EQLB " TCP and "EQUDP:" UDP wire protocols onto a unified.Server
// so standalone and MVC modes share bit-identical wire framing on a single port.
func AttachUnifiedWireProtocols(srv *unified.Server, mode string) error {
	if err := srv.RegisterTCPService(unified.TCPService{
		Name:        "eqlb-wire-" + mode,
		Prefix:      []byte(WireTCPPrefix),
		IdleTimeout: 5 * time.Second,
		ConnHandler: func(connCtx context.Context, conn net.Conn) error {
			defer conn.Close()
			scanner := bufio.NewScanner(conn)
			for scanner.Scan() {
				if err := connCtx.Err(); err != nil {
					return err
				}
				line := strings.TrimSpace(scanner.Text())
				resp := map[string]any{
					"ok":        line == "EQLB PING",
					"mode":      mode,
					"desk_code": LabDeskCode,
					"port":      srv.Port(),
					"command":   line,
				}
				raw, _ := json.Marshal(resp)
				raw = append(raw, '\n')
				if _, err := conn.Write(raw); err != nil {
					return err
				}
			}
			return scanner.Err()
		},
	}); err != nil {
		return err
	}

	return srv.RegisterUDPService(unified.UDPService{
		Name:                   "equdp-wire-" + mode,
		Prefix:                 []byte(WireUDPPrefix),
		MaxAmplificationFactor: 16,
		Handler: func(_ context.Context, pc net.PacketConn, remoteAddr net.Addr, packet []byte) error {
			cmd := strings.TrimSpace(string(packet[len(WireUDPPrefix):]))
			reply := fmt.Sprintf("EQUDP:OK mode=%s desk=%s cmd=%s port=%d", mode, LabDeskCode, cmd, srv.Port())
			_, err := pc.WriteTo([]byte(reply), remoteAddr)
			return err
		},
	})
}

// LabServer runs the zero-MVC standalone Epistemic & Regulated Quantitative Lab over rawgo-unified.
type LabServer struct {
	Ledger    *ledger.Engine
	Workflows *workflow.Engine
	Server    *unified.Server
	mu        sync.Mutex
	seq       int
}

// NewLabServer constructs a standalone LabServer with zero MVC imports.
func NewLabServer(listenAddr string) (*LabServer, error) {
	if strings.TrimSpace(listenAddr) == "" {
		listenAddr = "127.0.0.1:0"
	}
	led := ledger.NewEngine()
	wf := workflow.NewEngine(nil)
	RegisterLinearLabWorkflows(wf)

	srvCfg := unified.DefaultServerConfig()
	srvCfg.Addr = listenAddr
	srvCfg.HTTPConfig.ReadTimeout = 10 * time.Minute
	srvCfg.HTTPConfig.WriteTimeout = 10 * time.Minute
	srvCfg.ShutdownTimeout = 5 * time.Second
	srv, err := unified.NewServer(srvCfg)
	if err != nil {
		return nil, err
	}

	ls := &LabServer{
		Ledger:    led,
		Workflows: wf,
		Server:    srv,
	}

	rt := router.New()
	rt.Get("/", func(w http.ResponseWriter, r *http.Request) {
		ls.mu.Lock()
		ls.seq++
		cid := fmt.Sprintf("ssr-%d", ls.seq)
		ls.mu.Unlock()
		rep, err := ExecuteFourPillarDeskCycle(r.Context(), "standalone", ls.Ledger, ls.Workflows, DeskCycleRequest{
			CycleID:            cid,
			SimulateQuarantine: true,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, RenderLabDashboardHTML("standalone", rep))
	})

	rt.Get("/api/lab/status", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":        true,
			"mode":      "standalone",
			"desk_code": LabDeskCode,
			"port":      srv.Port(),
			"pillars":   []string{"epistemic_logic_cegar", "quant_dro_exact_ledger", "girard_linear_mpst_saga", "differentiable_scicomp_nuts"},
		})
	})

	rt.Post("/api/lab/cegar-check", func(w http.ResponseWriter, r *http.Request) {
		var req CEGARCheckRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := EvaluateStandaloneCEGAR(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if !res.Allowed {
			w.WriteHeader(http.StatusUnprocessableEntity)
		}
		_ = json.NewEncoder(w).Encode(res)
	})

	rt.Post("/api/lab/execute-cycle", func(w http.ResponseWriter, r *http.Request) {
		var req DeskCycleRequest
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		ls.mu.Lock()
		if strings.TrimSpace(req.CycleID) == "" {
			ls.seq++
			req.CycleID = fmt.Sprintf("api-%d", ls.seq)
		}
		ls.mu.Unlock()
		rep, err := ExecuteFourPillarDeskCycle(r.Context(), "standalone", ls.Ledger, ls.Workflows, req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	})

	rt.Post("/api/lab/reconcile-quarantine", func(w http.ResponseWriter, r *http.Request) {
		var req ReconcileQuarantineRequest
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		res, err := RunStandaloneQuarantineReconciliation(r.Context(), ls.Workflows, req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	})

	rt.Post("/api/lab/frontier-v100", func(w http.ResponseWriter, r *http.Request) {
		var req FrontierV100Request
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		ls.mu.Lock()
		if strings.TrimSpace(req.RunID) == "" {
			ls.seq++
			req.RunID = fmt.Sprintf("v100-api-%d", ls.seq)
		}
		ls.mu.Unlock()
		rep, err := ExecuteFrontierV100Suite("standalone", ls.Ledger, req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	})

	rt.Post("/api/lab/frontier-v110", func(w http.ResponseWriter, r *http.Request) {
		var req FrontierV110Request
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		ls.mu.Lock()
		if strings.TrimSpace(req.RunID) == "" {
			ls.seq++
			req.RunID = fmt.Sprintf("v110-api-%d", ls.seq)
		}
		ls.mu.Unlock()
		rep, err := ExecuteFrontierV110Suite("standalone", ls.Ledger, req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	})

	rt.Post("/api/lab/frontier-v130", func(w http.ResponseWriter, r *http.Request) {
		var req FrontierV130Request
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		ls.mu.Lock()
		if strings.TrimSpace(req.RunID) == "" {
			ls.seq++
			req.RunID = fmt.Sprintf("v130-api-%d", ls.seq)
		}
		ls.mu.Unlock()
		rep, err := ExecuteFrontierV130Suite("standalone", ls.Ledger, req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	})

	rt.Post("/api/lab/frontier-v140", func(w http.ResponseWriter, r *http.Request) {
		var req FrontierV140Request
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		ls.mu.Lock()
		if strings.TrimSpace(req.RunID) == "" {
			ls.seq++
			req.RunID = fmt.Sprintf("v140-api-%d", ls.seq)
		}
		ls.mu.Unlock()
		rep, err := ExecuteFrontierV140Suite("standalone", ls.Ledger, req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	})

	rt.Post("/api/lab/frontier-v150", func(w http.ResponseWriter, r *http.Request) {
		var req FrontierV150Request
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		ls.mu.Lock()
		if strings.TrimSpace(req.RunID) == "" {
			ls.seq++
			req.RunID = fmt.Sprintf("v150-api-%d", ls.seq)
		}
		ls.mu.Unlock()
		rep, err := ExecuteFrontierV150Suite("standalone", ls.Ledger, req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	})

	rt.Post("/api/lab/frontier-v160", func(w http.ResponseWriter, r *http.Request) {
		var req FrontierV160Request
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		ls.mu.Lock()
		if strings.TrimSpace(req.RunID) == "" {
			ls.seq++
			req.RunID = fmt.Sprintf("v160-api-%d", ls.seq)
		}
		ls.mu.Unlock()
		rep, err := ExecuteFrontierV160Suite("standalone", ls.Ledger, req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	})

	rt.Post("/api/lab/frontier-v170", func(w http.ResponseWriter, r *http.Request) {
		var req FrontierV170Request
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		ls.mu.Lock()
		if strings.TrimSpace(req.RunID) == "" {
			ls.seq++
			req.RunID = fmt.Sprintf("v170-api-%d", ls.seq)
		}
		ls.mu.Unlock()
		rep, err := ExecuteFrontierV170Suite("standalone", ls.Ledger, req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	})

	rt.Get("/api/lab/frontier-v180", func(w http.ResponseWriter, _ *http.Request) {
		rep, err := RunFrontierV180Evaluation("standalone", ls.Ledger, FrontierV180Request{
			RunID:                  "v180-default-snapshot",
			Currency:               "USD",
			PortfolioNotionalMinor: 5_000_000,
			ConductivityContrast:   1e4,
			SodNumCells:            160,
			SodCFL:                 0.45,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	})

	rt.Post("/api/lab/frontier-v180", func(w http.ResponseWriter, r *http.Request) {
		var req FrontierV180Request
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		ls.mu.Lock()
		if strings.TrimSpace(req.RunID) == "" {
			ls.seq++
			req.RunID = fmt.Sprintf("v180-api-%d", ls.seq)
		}
		ls.mu.Unlock()
		rep, err := RunFrontierV180Evaluation("standalone", ls.Ledger, req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	})

	rt.Get("/api/lab/frontier-v1120", func(w http.ResponseWriter, _ *http.Request) {
		rep, err := RunFrontierV1120Evaluation("standalone", ls.Ledger, FrontierV1120Request{
			RunID:                  "v1120-default-snapshot",
			Currency:               "USD",
			PortfolioNotionalMinor: 5_000_000,
			FVMGridN:               32,
			SDPDirection:           "NT",
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	})

	rt.Post("/api/lab/frontier-v1120", func(w http.ResponseWriter, r *http.Request) {
		var req FrontierV1120Request
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		ls.mu.Lock()
		if strings.TrimSpace(req.RunID) == "" {
			ls.seq++
			req.RunID = fmt.Sprintf("v1120-api-%d", ls.seq)
		}
		ls.mu.Unlock()
		rep, err := RunFrontierV1120Evaluation("standalone", ls.Ledger, req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	})

	handleWave10Get := func(w http.ResponseWriter, _ *http.Request) {
		rep, err := RunFrontierV1150Evaluation("standalone", ls.Ledger, FrontierV1150Request{
			RunID:                  "v1150-default-snapshot",
			Currency:               "USD",
			PortfolioNotionalMinor: 5_000_000,
			CavityLatticeSize:      33,
			OutputFloorRate:        0.725,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	}
	handleWave10Post := func(w http.ResponseWriter, r *http.Request) {
		var req FrontierV1150Request
		if r.ContentLength != 0 {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		ls.mu.Lock()
		if strings.TrimSpace(req.RunID) == "" {
			ls.seq++
			req.RunID = fmt.Sprintf("v1150-api-%d", ls.seq)
		}
		ls.mu.Unlock()
		rep, err := RunFrontierV1150Evaluation("standalone", ls.Ledger, req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	}
	rt.Get("/api/lab/frontier-wave10", handleWave10Get)
	rt.Post("/api/lab/frontier-wave10", handleWave10Post)
	rt.Get("/api/lab/frontier-v1150", handleWave10Get)
	rt.Post("/api/lab/frontier-v1150", handleWave10Post)

	rt.Get("/api/lab/observatory-snapshot", func(w http.ResponseWriter, _ *http.Request) {
		snap, err := BuildObservatorySnapshot("standalone", ls.Ledger)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(snap)
	})

	rt.Get("/lab/observatory", func(w http.ResponseWriter, r *http.Request) {
		snap, err := BuildObservatorySnapshot("standalone", ls.Ledger)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		comp := &ObservatoryLiveComponent{Mode: "standalone", Snapshot: snap}
		if err := comp.Mount(r.Context(), nil); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		liveFrag, err := comp.Render(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, RenderObservatoryPageHTML("standalone", snap, liveFrag))
	})

	if err := srv.SetHTTPHandler(rt); err != nil {
		return nil, err
	}
	srv.WS().On("lab.ping", func(c *unified.WSContext) error {
		return c.Reply(200, map[string]any{"ok": true, "mode": "standalone", "desk_code": LabDeskCode})
	})
	if err := AttachUnifiedWireProtocols(srv, "standalone"); err != nil {
		return nil, err
	}
	return ls, nil
}

func (s *LabServer) Start(ctx context.Context) error    { return s.Server.Start(ctx) }
func (s *LabServer) Shutdown(ctx context.Context) error { return s.Server.Shutdown(ctx) }
func (s *LabServer) Addr() string                       { return s.Server.Addr() }
func (s *LabServer) Port() int                          { return s.Server.Port() }
