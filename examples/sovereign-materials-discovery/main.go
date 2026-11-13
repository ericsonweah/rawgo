package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"

	"github.com/ericsonweah/rawgo/primitives/gp"
	"github.com/ericsonweah/rawgo/primitives/opt"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/tensor"
	"github.com/ericsonweah/rawgo/primitives/timedauto"
	"github.com/ericsonweah/rawgo/primitives/tucker"
	"github.com/ericsonweah/rawgo/primitives/view"
	"github.com/ericsonweah/rawgo/primitives/workflow"
)

// MaterialsDiscoveryReport summarizes the autonomous solid-state electrolyte discovery, tensor compression, and kiln Timed Automaton verification.
type MaterialsDiscoveryReport struct {
	CampaignID                    string    `json:"campaign_id"`
	GPLogMarginalLikelihood       float64   `json:"gp_log_marginal_likelihood"`
	GPBestObservedConductivity    float64   `json:"gp_best_observed_conductivity"`
	BayesOptRecommendedPoint      []float64 `json:"bayesopt_recommended_point"`
	BayesOptExpectedImprovement   float64   `json:"bayesopt_expected_improvement"`
	BayesOptUCBScore              float64   `json:"bayesopt_ucb_score"`
	Opt1DRecommendedDopant        float64   `json:"opt_1d_recommended_dopant"`
	TuckerHOSVDCompressionRatio   float64   `json:"tucker_hosvd_compression_ratio"`
	TuckerHOSVDRelativeError      float64   `json:"tucker_hosvd_relative_error"`
	CPALSRank2RelativeError       float64   `json:"cp_als_rank2_relative_error"`
	SoftImputeObservedRMSE        float64   `json:"soft_impute_observed_rmse"`
	TensorRank1CoreScalar         float64   `json:"tensor_rank1_core_scalar"`
	KilnAutomatonSafeReachable    bool      `json:"kiln_automaton_safe_reachable"`
	KilnAutomatonExploredZones    int       `json:"kiln_automaton_explored_zones"`
	WorkflowSLAChainFeasible      bool      `json:"workflow_sla_chain_feasible"`
	ImportMapCSPHash              string    `json:"import_map_csp_hash"`
}

// RunMaterialsDiscoveryPipeline executes the autonomous materials discovery, HOSVD tensor decomposition, and Alur-Dill kiln verification.
func RunMaterialsDiscoveryPipeline() (*MaterialsDiscoveryReport, error) {
	// 1. Gaussian Process Regression (Kriging) & Matérn 5/2 Bayesian Optimization (`primitives/gp`, `primitives/opt`)
	// Features: [Li-garnet Nb-dopant molarity (0..1), normalized sintering temperature (0..1)]
	// Target: log10 ionic conductivity (mS/cm)
	trainX := [][]float64{
		{0.10, 0.20},
		{0.25, 0.45},
		{0.40, 0.65},
		{0.55, 0.75},
		{0.70, 0.80},
		{0.85, 0.60},
	}
	trainY := []float64{1.20, 2.45, 3.80, 4.65, 4.10, 2.90}
	candidates := [][]float64{
		{0.48, 0.70},
		{0.52, 0.73},
		{0.60, 0.78},
		{0.30, 0.50},
	}
	spec := gp.KernelSpec{
		Type:           "matern52",
		LengthScale:    0.35,
		SignalVariance: 2.0,
		NoiseVariance:  1e-4,
	}
	boRec, err := gp.RecommendNextPointBayesOpt(spec, trainX, trainY, candidates, 0.01, 1.96)
	if err != nil {
		return nil, fmt.Errorf("GP BayesOpt failed: %w", err)
	}

	opt1D := opt.SuggestHyperparameterBayesOpt1D(
		[]float64{0.10, 0.25, 0.55, 0.85},
		[]float64{1.20, 2.45, 4.65, 2.90},
		[]float64{0.45, 0.52, 0.62, 0.75},
		0.25,
	)

	// 2. 3D X-Ray Diffraction Crystal Tensor Compression: Tucker HOSVD, CP-ALS & Soft-Impute (`primitives/tucker`, `primitives/tensor`)
	// Construct a 4x4x4 low-multilinear-rank crystal diffraction intensity tensor
	crystalTensor := make([][][]float64, 4)
	for i := 0; i < 4; i++ {
		crystalTensor[i] = make([][]float64, 4)
		for j := 0; j < 4; j++ {
			crystalTensor[i][j] = make([]float64, 4)
			for k := 0; k < 4; k++ {
				u := float64(i+1) * 0.8
				v := float64(j+1) * 0.6
				w := float64(k+1) * 0.5
				crystalTensor[i][j][k] = u*v*w + 0.15*math.Sin(float64(i+1))*math.Cos(float64(j+1))*float64(k+1)
			}
		}
	}

	hosvdRes, err := tucker.DecomposeTuckerHOSVD(crystalTensor, 2, 2, 2)
	if err != nil {
		return nil, fmt.Errorf("Tucker HOSVD failed: %w", err)
	}

	cpRes, err := tucker.DecomposeCPALS(crystalTensor, 2, 40)
	if err != nil {
		return nil, fmt.Errorf("CP-ALS failed: %w", err)
	}

	// Nuclear-norm Soft-Impute matrix completion on partially observed conductivity wafer grid
	waferMat := [][]float64{
		{2.0, 4.0, 6.0, 8.0},
		{3.0, 6.0, 0.0, 12.0}, // (1,2) missing
		{4.0, 0.0, 12.0, 16.0}, // (2,1) missing
		{5.0, 10.0, 15.0, 20.0},
	}
	observedMask := [][]bool{
		{true, true, true, true},
		{true, true, false, true},
		{true, false, true, true},
		{true, true, true, true},
	}
	softImp, err := tucker.CompleteMatrixSoftImpute(waferMat, observedMask, 0.1, 40)
	if err != nil {
		return nil, fmt.Errorf("Soft-Impute matrix completion failed: %w", err)
	}

	tensorRank1 := tensor.CompressTensor3DTuckerRank1(crystalTensor)

	// 3. Alur-Dill Timed Automaton DBM Verification of CVD Sintering Kiln Thermal Cycle (`primitives/timedauto`, `primitives/workflow`)
	kilnTA := &timedauto.TimedAutomaton{
		Clocks:          []string{"c_stage", "c_total"},
		InitialLocation: "Preheat",
		Locations: []timedauto.Location{
			{
				Name: "Preheat",
				Invariants: []timedauto.ClockConstraint{
					{Clock: "c_stage", Op: "<=", Bound: 4},
				},
			},
			{
				Name: "SinterHold",
				Invariants: []timedauto.ClockConstraint{
					{Clock: "c_stage", Op: "<=", Bound: 8},
					{Clock: "c_total", Op: "<=", Bound: 12},
				},
			},
			{
				Name: "QuenchComplete",
			},
		},
		Edges: []timedauto.Edge{
			{
				Source: "Preheat",
				Target: "SinterHold",
				Action: "begin_sinter",
				Guards: []timedauto.ClockConstraint{
					{Clock: "c_stage", Op: ">=", Bound: 2},
				},
				Resets: []string{"c_stage"},
			},
			{
				Source: "SinterHold",
				Target: "QuenchComplete",
				Action: "rapid_quench",
				Guards: []timedauto.ClockConstraint{
					{Clock: "c_stage", Op: ">=", Bound: 5},
					{Clock: "c_total", Op: "<=", Bound: 11},
				},
				Resets: []string{"c_stage"},
			},
		},
	}
	taReach, err := timedauto.VerifyTimedReachability(kilnTA, "QuenchComplete")
	if err != nil {
		return nil, fmt.Errorf("TimedAutomaton verification failed: %w", err)
	}

	wfSLA := workflow.VerifyWorkflowStageSLAChain([]workflow.WorkflowStageSLA{
		{StageName: "Preheat", MinGuard: 2, MaxInvariant: 4, ResetClock: true},
		{StageName: "SinterHold", MinGuard: 5, MaxInvariant: 8, ResetClock: true},
		{StageName: "QuenchCool", MinGuard: 1, MaxInvariant: 3, ResetClock: false},
	}, 15)

	return &MaterialsDiscoveryReport{
		CampaignID:                  "SOLID-STATE-LLZO-2026",
		GPLogMarginalLikelihood:     math.Round(boRec.LogMarginalLikelihood*1e4) / 1e4,
		GPBestObservedConductivity:  boRec.BestObservedY,
		BayesOptRecommendedPoint:    boRec.BestEIPoint,
		BayesOptExpectedImprovement: math.Round(boRec.BestEIScore*1e5) / 1e5,
		BayesOptUCBScore:            math.Round(boRec.BestUCBScore*1e4) / 1e4,
		Opt1DRecommendedDopant:      opt1D.RecommendedX,
		TuckerHOSVDCompressionRatio: math.Round(hosvdRes.CompressionRatio*1e4) / 1e4,
		TuckerHOSVDRelativeError:    math.Round(hosvdRes.RelativeError*1e6) / 1e6,
		CPALSRank2RelativeError:     math.Round(cpRes.RelativeError*1e6) / 1e6,
		SoftImputeObservedRMSE:      math.Round(softImp.ObservedRMSE*1e4) / 1e4,
		TensorRank1CoreScalar:       math.Round(tensorRank1.CoreScalar*1e4) / 1e4,
		KilnAutomatonSafeReachable:  taReach.TargetReachable,
		KilnAutomatonExploredZones:  taReach.ExploredZones,
		WorkflowSLAChainFeasible:    wfSLA.Feasible,
		ImportMapCSPHash:            view.FrontendImportMapCSPHash("/_frontend"),
	}, nil
}

// NewMaterialsDiscoveryRouter creates the HTTP router for the Sovereign Materials Discovery Studio.
func NewMaterialsDiscoveryRouter() *router.Router {
	r := router.New()

	r.Get("/healthz", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":  "ok",
			"service": "sovereign-materials-discovery",
		})
	})

	r.Get("/api/v1/materials/campaign", func(w http.ResponseWriter, req *http.Request) {
		rep, err := RunMaterialsDiscoveryPipeline()
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	})

	r.Get("/dashboard", func(w http.ResponseWriter, req *http.Request) {
		rep, err := RunMaterialsDiscoveryPipeline()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="en">
<head><meta charset="utf-8"><title>Sovereign Materials Discovery, GP BayesOpt &amp; Tucker HOSVD Foundry</title></head>
<body>
  <h1>Sovereign Materials Discovery, GP BayesOpt &amp; Tucker HOSVD Foundry</h1>
  <section id="gp-bayesopt">
    <h2>Matérn 5/2 Gaussian Process Kriging &amp; Expected Improvement</h2>
    <p>Campaign: <strong>%s</strong> (CSP: <code>%s</code>)</p>
    <p>Log-Marginal-Likelihood: %.4f | Best Conductivity: %.2f mS/cm | GP-UCB Score: %.4f</p>
  </section>
  <section id="tucker-timedauto">
    <h2>Tucker HOSVD Crystal Tensor Compression &amp; Alur-Dill Kiln Verification</h2>
    <p>HOSVD Compression Ratio: %.2fx (RelErr: %.6f) | CP-ALS RelErr: %.6f</p>
    <p>Kiln Timed Automaton Safe Quench Reachable: <strong>%v</strong> (%d DBM Zones Explored)</p>
  </section>
</body>
</html>`,
			rep.CampaignID,
			rep.ImportMapCSPHash[:18],
			rep.GPLogMarginalLikelihood,
			rep.GPBestObservedConductivity,
			rep.BayesOptUCBScore,
			rep.TuckerHOSVDCompressionRatio,
			rep.TuckerHOSVDRelativeError,
			rep.CPALSRank2RelativeError,
			rep.KilnAutomatonSafeReachable,
			rep.KilnAutomatonExploredZones,
		)
	})

	return r
}

func main() {
	rep, err := RunMaterialsDiscoveryPipeline()
	if err != nil {
		panic(err)
	}
	out, _ := json.MarshalIndent(rep, "", "  ")
	fmt.Println(string(out))
}
