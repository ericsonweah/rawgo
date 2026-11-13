package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"sync"

	"github.com/ericsonweah/rawgo/primitives/control"
	"github.com/ericsonweah/rawgo/primitives/csa"
	"github.com/ericsonweah/rawgo/primitives/ipa"
	"github.com/ericsonweah/rawgo/primitives/mtl"
	"github.com/ericsonweah/rawgo/primitives/processmine"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/spectral"
	"github.com/ericsonweah/rawgo/primitives/view"
	"github.com/ericsonweah/rawgo/primitives/wavelet"
)

// RoboticsControlReport summarizes a full verification pass across all 9 Robotics & Control primitives.
type RoboticsControlReport struct {
	RobotID                  string  `json:"robot_id"`
	KalmanEstimatedVel       float64 `json:"kalman_estimated_vel"`
	LQRDAREResidual          float64 `json:"lqr_dare_residual"`
	LQRFinalStateNorm        float64 `json:"lqr_final_state_norm"`
	PIDTrackedPosition       float64 `json:"pid_tracked_position"`
	AllenPathConsistent      bool    `json:"allen_path_consistent"`
	MTLRobustnessDegree      float64 `json:"mtl_robustness_degree"`
	IPAInnerProduct          int64   `json:"ipa_inner_product"`
	IPAProofVerified         bool    `json:"ipa_proof_verified"`
	IPARangeProofVerified    bool    `json:"ipa_range_proof_verified"`
	FiedlerAlgebraicConn     float64 `json:"fiedler_algebraic_conn"`
	CheegerInequalityHolds   bool    `json:"cheeger_inequality_holds"`
	DaubechiesD4MaxError     float64 `json:"daubechies_d4_max_error"`
	PHashSimilarHammingDist  int     `json:"phash_similar_hamming_dist"`
	AlphaMinerReplayFitness  float64 `json:"alpha_miner_replay_fitness"`
	CSAMaximalExactMatch     string  `json:"csa_maximal_exact_match"`
	ImportMapCSPHash         string  `json:"import_map_csp_hash"`
}

// RoboticsControlPlatform coordinates the 9 RawGo primitives for autonomous robotics control & formal safety.
type RoboticsControlPlatform struct {
	mu          sync.RWMutex
	robotID     string
	rt          *router.Router
	lastReport  RoboticsControlReport
	controlStep int
}

// NewRoboticsControlPlatform initializes the Autonomous Robotics, LQR/MPC Control & MTL Safety Platform.
func NewRoboticsControlPlatform() (*RoboticsControlPlatform, error) {
	rc := &RoboticsControlPlatform{
		robotID: "AUTONOMOUS-BIPEDAL-UNIT-01",
	}
	if _, err := rc.ExecuteRoboticsCycle(context.Background()); err != nil {
		return nil, err
	}
	rc.setupRouter()
	return rc, nil
}

// ExecuteRoboticsCycle runs an end-to-end verification across all 9 Robotics & Control primitives.
func (rc *RoboticsControlPlatform) ExecuteRoboticsCycle(ctx context.Context) (RoboticsControlReport, error) {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	rc.controlStep++

	// 1. Optimal Control: Joseph-Form Kalman Filter, Discrete Algebraic Riccati LQR & Anti-Windup PID (primitives/control)
	dt := 0.1
	kf, err := control.NewKalmanFilter(
		[]float64{0, 0},
		[][]float64{{1, 0}, {0, 1}},
		[][]float64{{1, dt}, {0, 1}},
		nil,
		[][]float64{{1, 0}},
		[][]float64{{1e-4, 0}, {0, 1e-4}},
		[][]float64{{0.05}},
	)
	if err != nil {
		return RoboticsControlReport{}, fmt.Errorf("kalman filter: %w", err)
	}
	for k := 1; k <= 40; k++ {
		_, _ = kf.Predict(nil)
		_, _ = kf.Update([]float64{2.5 * float64(k) * dt})
	}
	kfState := kf.State()

	aMat := [][]float64{{1, 0.1}, {0, 1}}
	bMat := [][]float64{{0.005}, {0.1}}
	lqr, err := control.SolveDiscreteLQR(aMat, bMat, [][]float64{{1, 0}, {0, 1}}, [][]float64{{0.1}}, 500, 1e-11)
	if err != nil {
		return RoboticsControlReport{}, fmt.Errorf("discrete lqr: %w", err)
	}
	x := []float64{5.0, -2.0}
	for step := 0; step < 120; step++ {
		u := -(lqr.GainK[0][0]*x[0] + lqr.GainK[0][1]*x[1])
		x[0], x[1] = aMat[0][0]*x[0]+aMat[0][1]*x[1]+bMat[0][0]*u, aMat[1][0]*x[0]+aMat[1][1]*x[1]+bMat[1][0]*u
	}
	lqrNorm := math.Hypot(x[0], x[1])

	pid := control.ZieglerNicholsPID(4.0, 1.0, -10.0, 10.0)
	plant := 0.0
	for step := 0; step < 200; step++ {
		u := pid.Step(1.0, plant, 0.02)
		plant += 0.02 * (-plant + u)
	}

	// 2. Metric Temporal Logic Quantitative Robustness & Allen Interval Algebra (primitives/mtl)
	allenNet := mtl.NewAllenNetwork(3)
	allenNet.AddConstraint(0, 1, mtl.AllenBefore)
	allenNet.AddConstraint(1, 2, mtl.AllenMeets)
	allenConsistent, _ := allenNet.PropagatePathConsistency()

	trace := []mtl.SignalSample{
		{Time: 0.0, Values: map[string]float64{"joint_torque": 80, "safety_margin": 35}},
		{Time: 1.0, Values: map[string]float64{"joint_torque": 140, "safety_margin": 15}},
		{Time: 2.0, Values: map[string]float64{"joint_torque": 130, "safety_margin": 28}},
		{Time: 3.0, Values: map[string]float64{"joint_torque": 90, "safety_margin": 32}},
	}
	safetySpec := &mtl.MTLFormula{
		Op:    "always",
		Start: 0.0,
		End:   3.0,
		Left: &mtl.MTLFormula{
			Op: "or",
			Left: &mtl.MTLFormula{
				Op:        "leq",
				Signal:    "joint_torque",
				Threshold: 100.0,
			},
			Right: &mtl.MTLFormula{
				Op:    "eventually",
				Start: 0.0,
				End:   1.0,
				Left: &mtl.MTLFormula{
					Op:        "geq",
					Signal:    "safety_margin",
					Threshold: 20.0,
				},
			},
		},
	}
	mtlRho := mtl.EvaluateMTLRobustness(trace, safetySpec, 0)

	// 3. Bulletproofs Logarithmic Inner-Product Arguments & Pedersen Range Proofs (primitives/ipa)
	ipaParams, err := ipa.DefaultIPAParams(8)
	if err != nil {
		return RoboticsControlReport{}, fmt.Errorf("ipa params: %w", err)
	}
	ipaProof, err := ipa.ProveInnerProduct(ipaParams, []int64{3, 1, 4, 1, 5, 9, 2, 6}, []int64{2, 7, 1, 8, 2, 8, 1, 8})
	if err != nil {
		return RoboticsControlReport{}, fmt.Errorf("ipa prove: %w", err)
	}
	ipaValid := ipa.VerifyInnerProduct(ipaParams, ipaProof)
	rangeProof, err := ipa.ProveRangeBitDecomposition(ipaParams, 173, 42)
	if err != nil {
		return RoboticsControlReport{}, fmt.Errorf("ipa range prove: %w", err)
	}
	rangeValid := ipa.VerifyRangeBitDecomposition(ipaParams, rangeProof)

	// 4. Spectral Graph Partitioning: Fiedler Vector & Cheeger Conductance (primitives/spectral)
	meshGraph, err := spectral.NewWeightedGraph(6)
	if err != nil {
		return RoboticsControlReport{}, fmt.Errorf("spectral graph: %w", err)
	}
	_ = meshGraph.AddUndirectedEdge(0, 1, 2.0)
	_ = meshGraph.AddUndirectedEdge(1, 2, 2.0)
	_ = meshGraph.AddUndirectedEdge(0, 2, 2.0)
	_ = meshGraph.AddUndirectedEdge(3, 4, 2.0)
	_ = meshGraph.AddUndirectedEdge(4, 5, 2.0)
	_ = meshGraph.AddUndirectedEdge(3, 5, 2.0)
	_ = meshGraph.AddUndirectedEdge(2, 3, 0.2)
	fiedlerRes, err := spectral.ComputeFiedlerBisection(meshGraph)
	if err != nil {
		return RoboticsControlReport{}, fmt.Errorf("fiedler bisection: %w", err)
	}

	// 5. Wavelet Multiresolution DWT (Daubechies D4) & 64-Bit Perceptual Hash (primitives/wavelet)
	sig := []float64{4.0, 6.0, 10.0, 12.0, 8.0, 6.0, 5.0, 5.0}
	d4Coeffs, err := wavelet.DaubechiesD4DWT(sig)
	if err != nil {
		return RoboticsControlReport{}, fmt.Errorf("daubechies d4 dwt: %w", err)
	}
	d4Rec, err := wavelet.DaubechiesD4IDWT(d4Coeffs)
	if err != nil {
		return RoboticsControlReport{}, fmt.Errorf("daubechies d4 idwt: %w", err)
	}
	maxD4Err := 0.0
	for i := range sig {
		if d := math.Abs(d4Rec[i] - sig[i]); d > maxD4Err {
			maxD4Err = d
		}
	}

	gridA := make([][]float64, 8)
	gridB := make([][]float64, 8)
	for r := 0; r < 8; r++ {
		gridA[r] = make([]float64, 8)
		gridB[r] = make([]float64, 8)
		for c := 0; c < 8; c++ {
			base := 100.0 + 40.0*math.Cos(float64(r)*0.4)*math.Cos(float64(c)*0.5) + 3.5*float64((r+1)*(c+1))
			gridA[r][c] = base
			gridB[r][c] = base*1.02 + 2.0
		}
	}
	hA, _ := wavelet.ComputePerceptualHash64(gridA)
	hB, _ := wavelet.ComputePerceptualHash64(gridB)
	pHashDist := wavelet.PHashHammingDistance(hA, hB)

	// 6. Van der Aalst Alpha Process Miner & Grossi-Vitter Compressed Suffix Array (primitives/processmine, primitives/csa)
	eventLog := []processmine.Trace{
		{
			CaseID: "mission-1",
			Events: []processmine.TraceEvent{
				{Activity: "AcquireTarget", TimestampMs: 100},
				{Activity: "PlanTrajectory", TimestampMs: 200},
				{Activity: "CheckCollision", TimestampMs: 250},
				{Activity: "ActuateServos", TimestampMs: 900},
			},
		},
		{
			CaseID: "mission-2",
			Events: []processmine.TraceEvent{
				{Activity: "AcquireTarget", TimestampMs: 1000},
				{Activity: "CheckCollision", TimestampMs: 1100},
				{Activity: "PlanTrajectory", TimestampMs: 1200},
				{Activity: "ActuateServos", TimestampMs: 1900},
			},
		},
	}
	alphaNet, err := processmine.DiscoverAlphaNet(eventLog)
	if err != nil {
		return RoboticsControlReport{}, fmt.Errorf("alpha miner: %w", err)
	}
	conformance := processmine.CheckTokenReplayConformance(alphaNet, eventLog)

	csaIdx := csa.BuildCSA([]byte("banana_bandana_bananas"), 4)
	mems := csaIdx.FindMaximalExactMatches([]byte("xyz_bandana_123_bananas!"), 6)

	report := RoboticsControlReport{
		RobotID:                 rc.robotID,
		KalmanEstimatedVel:      kfState[1],
		LQRDAREResidual:         lqr.Residual,
		LQRFinalStateNorm:       lqrNorm,
		PIDTrackedPosition:      plant,
		AllenPathConsistent:     allenConsistent,
		MTLRobustnessDegree:     mtlRho,
		IPAInnerProduct:         ipaProof.InnerProduct,
		IPAProofVerified:        ipaValid,
		IPARangeProofVerified:   rangeValid,
		FiedlerAlgebraicConn:    fiedlerRes.AlgebraicConnectivity,
		CheegerInequalityHolds:  fiedlerRes.CheegerSatisfied,
		DaubechiesD4MaxError:    maxD4Err,
		PHashSimilarHammingDist: pHashDist,
		AlphaMinerReplayFitness: conformance.Fitness,
		CSAMaximalExactMatch:    mems[0].Substring,
		ImportMapCSPHash:        view.FrontendImportMapCSPHash("/_frontend"),
	}
	rc.lastReport = report
	return report, nil
}

func (rc *RoboticsControlPlatform) setupRouter() {
	rt := router.New()

	rt.Get("/api/robotics/status", func(w http.ResponseWriter, r *http.Request) {
		rc.mu.RLock()
		rep := rc.lastReport
		rc.mu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	})

	rt.Get("/robots/:robotId/:panel", func(w http.ResponseWriter, r *http.Request) {
		robotID := router.Param(r, "robotId")
		panel := router.Param(r, "panel")
		rc.mu.RLock()
		rep := rc.lastReport
		rc.mu.RUnlock()

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!doctype html><html><head>%s</head><body><section data-robot=%q data-panel=%q><h1>Robotics Control [%s]</h1><p>KF Vel: %.3f | MTL Rho: +%.1f | IPA: %d | Lambda2: %.4f</p></section></body></html>`,
			view.FrontendImportMap("/_frontend"), robotID, panel, panel,
			rep.KalmanEstimatedVel, rep.MTLRobustnessDegree, rep.IPAInnerProduct, rep.FiedlerAlgebraicConn)
	})

	rt.MustCompile()
	rc.rt = rt
}

// Handler returns the compiled Radix-Trie HTTP router for the Autonomous Robotics platform.
func (rc *RoboticsControlPlatform) Handler() http.Handler {
	return rc.rt
}

func main() {
	rc, err := NewRoboticsControlPlatform()
	if err != nil {
		panic(err)
	}
	r := rc.lastReport
	fmt.Printf("=== RawGo Autonomous Robotics, LQR Control, MTL Safety & Bulletproofs Platform (%s) ===\n", r.RobotID)
	fmt.Printf("[Control]     KF Vel=%.3f m/s | LQR DARE Residual=%.2e (StateNorm=%.2e) | PID Setpoint=%.4f\n",
		r.KalmanEstimatedVel, r.LQRDAREResidual, r.LQRFinalStateNorm, r.PIDTrackedPosition)
	fmt.Printf("[MTL/IPA]     Allen Consistent=%v | MTL Robustness=+%.1f | Bulletproofs IPA=%d (Verified=%v, Range=%v)\n",
		r.AllenPathConsistent, r.MTLRobustnessDegree, r.IPAInnerProduct, r.IPAProofVerified, r.IPARangeProofVerified)
	fmt.Printf("[Vision/Mine] Fiedler Lambda2=%.4f (Cheeger=%v) | D4 Err=%.2e (pHash=%d) | Alpha Fitness=%.2f | CSA=%q\n",
		r.FiedlerAlgebraicConn, r.CheegerInequalityHolds, r.DaubechiesD4MaxError, r.PHashSimilarHammingDist, r.AlphaMinerReplayFitness, r.CSAMaximalExactMatch)
}
