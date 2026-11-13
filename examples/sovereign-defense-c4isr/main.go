package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/control"
	"github.com/ericsonweah/rawgo/primitives/dkg"
	"github.com/ericsonweah/rawgo/primitives/fountain"
	"github.com/ericsonweah/rawgo/primitives/gametheory"
	"github.com/ericsonweah/rawgo/primitives/mtl"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/sessiontype"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// DefenseC4ISRAuditReport summarizes the multi-primitive verification of the Multi-Domain C4ISR Command Mesh.
type DefenseC4ISRAuditReport struct {
	CommandMeshID             string    `json:"command_mesh_id"`
	RadarRegretStrategy       []float64 `json:"radar_regret_strategy"`
	RadarExploitability       float64   `json:"radar_exploitability"`
	BimatrixNashEquilibria    int       `json:"bimatrix_nash_equilibria"`
	SessionChoreographyDual   bool      `json:"session_choreography_dual"`
	StrongBisimulationProven  bool      `json:"strong_bisimulation_proven"`
	CSPFailuresRefined        bool      `json:"csp_failures_refined"`
	DKGQualifiedCommandNodes  int       `json:"dkg_qualified_command_nodes"`
	DKGDisqualifiedByzantine  int       `json:"dkg_disqualified_byzantine"`
	ThresholdSchnorrVerified  bool      `json:"threshold_schnorr_verified"`
	AllenTimelineConsistent   bool      `json:"allen_timeline_consistent"`
	MTLEngagementRobustness   float64   `json:"mtl_engagement_robustness"`
	KalmanTrackedVelocity     float64   `json:"kalman_tracked_velocity"`
	LQRGuidanceResidual       float64   `json:"lqr_guidance_residual"`
	SatcomFountainRecovered   bool      `json:"satcom_fountain_recovered"`
	Hamming74CorrectedNibble  uint8     `json:"hamming74_corrected_nibble"`
	ImportMapCSPHash          string    `json:"import_map_csp_hash"`
}

// DefenseC4ISREngine coordinates game-theoretic EW, bisimulation verification, threshold DKG, and LQR/MTL tracking.
type DefenseC4ISREngine struct {
	mu            sync.Mutex
	CommandMeshID string
}

// NewDefenseC4ISREngine constructs the Autonomous Multi-Domain C4ISR Command Mesh Engine.
func NewDefenseC4ISREngine() *DefenseC4ISREngine {
	return &DefenseC4ISREngine{
		CommandMeshID: "RAWGO-SOVEREIGN-C4ISR-COMMAND-v2026.11",
	}
}

// RunAudit executes a deterministic verification pass across all 8 composed RawGo primitives.
func (e *DefenseC4ISREngine) RunAudit() (DefenseC4ISRAuditReport, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	// 1. Game-Theoretic Regret Matching Radar Frequency Hopping & Bimatrix Nash Equilibrium (`primitives/gametheory`)
	ewPayoff := [][]float64{
		{0, -1, 1},
		{1, 0, -1},
		{-1, 1, 0},
	}
	regretEq, err := gametheory.SolveZeroSumRegretMatching(ewPayoff, 6000)
	if err != nil {
		return DefenseC4ISRAuditReport{}, fmt.Errorf("regret matching: %w", err)
	}
	bimatrixA := [][]float64{{3, 0}, {0, 2}}
	bimatrixB := [][]float64{{2, 0}, {0, 3}}
	nashEqs, err := gametheory.SolveBimatrixNashEquilibria(bimatrixA, bimatrixB)
	if err != nil {
		return DefenseC4ISRAuditReport{}, fmt.Errorf("bimatrix nash: %w", err)
	}

	// 2. Session-Typed C4ISR Choreography, Paige-Tarjan Strong Bisimulation & Hoare CSP Refinement (`primitives/sessiontype`)
	protocolSteps := []sessiontype.GlobalInteraction{
		{From: "AWACSSensor", To: "C2FusionNode", Label: "TrackVector", Payload: "HypersonicState"},
		{From: "C2FusionNode", To: "AWACSSensor", Label: "InterceptorLock", Payload: "FireControlSolution"},
	}
	awacsProj, err := sessiontype.ProjectGlobalProtocol(protocolSteps, "AWACSSensor")
	if err != nil {
		return DefenseC4ISRAuditReport{}, err
	}
	c2Proj, err := sessiontype.ProjectGlobalProtocol(protocolSteps, "C2FusionNode")
	if err != nil {
		return DefenseC4ISRAuditReport{}, err
	}
	stDual := sessiontype.AreDual(awacsProj, c2Proj)

	ltsSpec := &sessiontype.LTS{
		Initial: "idle",
		Transitions: []sessiontype.Transition{
			{From: "idle", Action: "acquire", To: "track"},
			{From: "track", Action: "illuminate", To: "lock"},
			{From: "track", Action: "abort", To: "idle"},
		},
	}
	ltsImpl := &sessiontype.LTS{
		Initial: "s0",
		Transitions: []sessiontype.Transition{
			{From: "s0", Action: "acquire", To: "s1"},
			{From: "s1", Action: "illuminate", To: "s2"},
			{From: "s1", Action: "abort", To: "s0"},
		},
	}
	bisimOK := sessiontype.AreStronglyBisimilar(ltsSpec, ltsImpl)
	cspRep := sessiontype.CheckCSPRefinement(ltsSpec, ltsImpl, 4)

	// 3. Dealerless Joint-Feldman DKG with Byzantine Disqualification & 3-of-5 Threshold Schnorr (`primitives/dkg`)
	grp := dkg.DefaultSafePrimeGroup()
	dkgRes, err := dkg.RunJointFeldmanDKG(grp, 3, 5, map[int]bool{4: true})
	if err != nil {
		return DefenseC4ISRAuditReport{}, fmt.Errorf("joint feldman dkg: %w", err)
	}
	signers := []dkg.DKGParticipantShare{
		dkgRes.ParticipantShares[0],
		dkgRes.ParticipantShares[1],
		dkgRes.ParticipantShares[2],
	}
	cmdPayload := []byte("C4ISR-DEFENSE-DIRECTIVE-INTERCEPT-ALPHA-2026")
	schnorrSig, err := dkg.ThresholdSignSchnorr(grp, dkgRes.JointPublicKey, 3, signers, cmdPayload)
	if err != nil {
		return DefenseC4ISRAuditReport{}, fmt.Errorf("threshold schnorr: %w", err)
	}
	schnorrOK := dkg.VerifySchnorrSignature(grp, dkgRes.JointPublicKey, cmdPayload, schnorrSig)

	// 4. Allen Interval Algebra Mission Synchronization & MTL Quantitative Robustness (`primitives/mtl`)
	allen := mtl.NewAllenNetwork(3)
	allen.AddConstraint(0, 1, mtl.AllenBefore)
	allen.AddConstraint(1, 2, mtl.AllenMeets)
	allenOK, _ := allen.PropagatePathConsistency()

	radarTrace := []mtl.SignalSample{
		{Time: 0.0, Values: map[string]float64{"snr_db": 28.0}},
		{Time: 1.0, Values: map[string]float64{"snr_db": 24.5}},
		{Time: 2.0, Values: map[string]float64{"snr_db": 26.0}},
	}
	snrSpec := &mtl.MTLFormula{
		Op:    "always",
		Start: 0.0,
		End:   2.0,
		Left: &mtl.MTLFormula{
			Op:        "geq",
			Signal:    "snr_db",
			Threshold: 18.0,
		},
	}
	mtlRho := mtl.EvaluateMTLRobustness(radarTrace, snrSpec, 0)

	// 5. Joseph-Form Kalman Filter Target Tracker & Discrete Algebraic Riccati LQR (`primitives/control`)
	dt := 0.1
	kf, err := control.NewKalmanFilter(
		[]float64{0, 0},
		[][]float64{{1, 0}, {0, 1}},
		[][]float64{{1, dt}, {0, 1}},
		nil,
		[][]float64{{1, 0}},
		[][]float64{{1e-4, 0}, {0, 1e-4}},
		[][]float64{{0.04}},
	)
	if err != nil {
		return DefenseC4ISRAuditReport{}, fmt.Errorf("kalman filter: %w", err)
	}
	for k := 1; k <= 30; k++ {
		_, _ = kf.Predict(nil)
		_, _ = kf.Update([]float64{3.2 * float64(k) * dt})
	}
	kfState := kf.State()

	lqr, err := control.SolveDiscreteLQR(
		[][]float64{{1, 0.1}, {0, 1}},
		[][]float64{{0.005}, {0.1}},
		[][]float64{{1, 0}, {0, 1}},
		[][]float64{{0.1}},
		500,
		1e-11,
	)
	if err != nil {
		return DefenseC4ISRAuditReport{}, fmt.Errorf("lqr dare: %w", err)
	}

	// 6. Luby Transform Rateless Tactical Satcom Fountain Coding & Hamming(7,4) FEC (`primitives/fountain`)
	satcomFrame := bytes.Repeat([]byte("C4ISR-SATCOM-LINK16-TELEMETRY-FRAME-2026|"), 10)
	ltEnc, err := fountain.NewLTEncoder(satcomFrame, 32, 0.1, 0.05)
	if err != nil {
		return DefenseC4ISRAuditReport{}, fmt.Errorf("lt encoder: %w", err)
	}
	ltDec, err := fountain.NewLTDecoder(ltEnc.K, ltEnc.BlockSize, ltEnc.OrigLen)
	if err != nil {
		return DefenseC4ISRAuditReport{}, fmt.Errorf("lt decoder: %w", err)
	}
	for step := 1; step <= ltEnc.K*4; step++ {
		drop := ltEnc.NextDroplet(uint64(step) * 2027)
		if step%5 == 0 {
			continue // 20% tactical satcom packet erasure
		}
		if ltDec.Absorb(drop) {
			break
		}
	}
	ltRec, err := ltDec.Reconstruct()
	if err != nil {
		return DefenseC4ISRAuditReport{}, fmt.Errorf("lt reconstruct: %w", err)
	}
	cw := fountain.Hamming74Encode(13)
	corrNib, _, _ := fountain.Hamming74DecodeWithSyndrome(cw ^ (1 << 2))

	return DefenseC4ISRAuditReport{
		CommandMeshID:            e.CommandMeshID,
		RadarRegretStrategy:      regretEq.RowStrategy,
		RadarExploitability:      regretEq.Exploitability,
		BimatrixNashEquilibria:   len(nashEqs),
		SessionChoreographyDual:  stDual,
		StrongBisimulationProven: bisimOK,
		CSPFailuresRefined:       cspRep.FailuresRefined,
		DKGQualifiedCommandNodes: len(dkgRes.QualifiedDealers),
		DKGDisqualifiedByzantine: dkgRes.DisqualifiedNodes[0],
		ThresholdSchnorrVerified: schnorrOK,
		AllenTimelineConsistent:  allenOK,
		MTLEngagementRobustness:  mtlRho,
		KalmanTrackedVelocity:    kfState[1],
		LQRGuidanceResidual:      lqr.Residual,
		SatcomFountainRecovered:  bytes.Equal(ltRec, satcomFrame),
		Hamming74CorrectedNibble: corrNib,
		ImportMapCSPHash:         view.FrontendImportMapCSPHash("/_frontend"),
	}, nil
}

// NewHTTPHandler wires the Autonomous Multi-Domain C4ISR Command Mesh HTTP routes.
func (e *DefenseC4ISREngine) NewHTTPHandler() http.Handler {
	r := router.New()

	r.Get("/", func(w http.ResponseWriter, req *http.Request) {
		rep, err := e.RunAudit()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <title>RawGo Autonomous Multi-Domain C4ISR Command Mesh</title>
  <style>
    body { font-family: system-ui, sans-serif; background: #090d16; color: #e2e8f0; margin: 2rem; }
    .card { background: #111827; border: 1px solid #374151; border-radius: 10px; padding: 1.25rem; margin-bottom: 1rem; }
    .badge { display: inline-block; background: #2563eb; color: #fff; padding: 0.2rem 0.6rem; border-radius: 6px; font-size: 0.8rem; }
    code { color: #93c5fd; }
  </style>
</head>
<body>
  <h1>RawGo Autonomous Multi-Domain C4ISR, Bisimulation &amp; Threshold Command Mesh</h1>
  <p><span class="badge">%s</span> <span class="badge">Zero Third-Party Dependencies</span></p>
  <div class="card">
    <h2>1. Game-Theoretic Anti-Jamming Regret Matching &amp; Formal Bisimulation/CSP</h2>
    <p>Radar Exploitability: <code>%.5f</code> | Bimatrix Equilibria: <code>%d</code> | Session Duality: <code>%v</code> | Strong Bisimulation: <code>%v</code> | CSP Refined: <code>%v</code></p>
  </div>
  <div class="card">
    <h2>2. Dealerless Joint-Feldman DKG &amp; 3-of-5 Threshold Schnorr Authorization</h2>
    <p>Qualified Command Nodes: <code>%d</code> | Disqualified Byzantine Node: <code>#%d</code> | Threshold Schnorr Verified: <code>%v</code></p>
  </div>
  <div class="card">
    <h2>3. Kalman/LQR Fire-Control, MTL Temporal Robustness &amp; Luby Fountain Satcom</h2>
    <p>Tracked Velocity: <code>%.2f m/s</code> | MTL SNR Margin: <code>+%.2f dB</code> | Satcom LT Recovered: <code>%v</code> | Hamming(7,4) Nibble: <code>%d</code></p>
  </div>
</body>
</html>`,
			rep.CommandMeshID,
			rep.RadarExploitability,
			rep.BimatrixNashEquilibria,
			rep.SessionChoreographyDual,
			rep.StrongBisimulationProven,
			rep.CSPFailuresRefined,
			rep.DKGQualifiedCommandNodes,
			rep.DKGDisqualifiedByzantine,
			rep.ThresholdSchnorrVerified,
			rep.KalmanTrackedVelocity,
			rep.MTLEngagementRobustness,
			rep.SatcomFountainRecovered,
			rep.Hamming74CorrectedNibble,
		)
	})

	r.Get("/api/c4isr/audit", func(w http.ResponseWriter, req *http.Request) {
		rep, err := e.RunAudit()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	})

	r.Post("/api/c4isr/authorize", func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Directive string `json:"directive"`
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if body.Directive == "" {
			body.Directive = "C4ISR-DEFAULT-TACTICAL-DIRECTIVE"
		}
		grp := dkg.DefaultSafePrimeGroup()
		dkgRes, err := dkg.RunJointFeldmanDKG(grp, 2, 3, nil)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		sig, err := dkg.ThresholdSignSchnorr(grp, dkgRes.JointPublicKey, 2, dkgRes.ParticipantShares[:2], []byte(body.Directive))
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		valid := dkg.VerifySchnorrSignature(grp, dkgRes.JointPublicKey, []byte(body.Directive), sig)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"directive":          body.Directive,
			"threshold_verified": valid,
			"schnorr_r":          sig.R.String(),
		})
	})

	return r
}

func main() {
	eng := NewDefenseC4ISREngine()
	rep, err := eng.RunAudit()
	if err != nil {
		fmt.Fprintf(os.Stderr, "sovereign-defense-c4isr audit failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
