package mvc

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/admm"
	"github.com/ericsonweah/rawgo/primitives/analyzer"
	"github.com/ericsonweah/rawgo/primitives/automata"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/dominator"
	"github.com/ericsonweah/rawgo/primitives/hopcroft"
	"github.com/ericsonweah/rawgo/primitives/opt"
	"github.com/ericsonweah/rawgo/primitives/sim"
	"github.com/ericsonweah/rawgo/primitives/vortex"
)

func TestMVCHopcroftDFAMinADMMOptDominatorSSAAndVortexBiotSavartEndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-212-Primitives-E2E")
	cfg.Set("APP_ENV", "testing")
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	cfg.Set("DATA_DIR", t.TempDir())
	cfg.Set("DB_DRIVER", "memory")
	app, err := New(Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer func() { _ = app.Shutdown(context.Background()) }()

	if app.Hopcroft == nil || app.ADMM == nil || app.Dominator == nil || app.Vortex == nil {
		t.Fatalf("expected Hopcroft, ADMM, Dominator, and Vortex managers to be initialized on mvc.App")
	}
	if got := len(IntegratedPrimitives()); got < 212 {
		t.Fatalf("expected at least 212 IntegratedPrimitives(), got %d", got)
	}

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	// 1. Track 1: Hopcroft O(|Sigma| N log N) DFA Minimization (/api/hopcroft/minimize & automata companion)
	hopBody, _ := json.Marshal(hopcroft.MinimizeRequest{
		NumStates:       6,
		StartState:      0,
		AcceptingStates: []int{3, 4},
		Alphabet:        []string{"0", "1"},
		Transitions: []hopcroft.Transition{
			{From: 0, Symbol: "0", To: 1},
			{From: 0, Symbol: "1", To: 2},
			{From: 1, Symbol: "0", To: 1},
			{From: 1, Symbol: "1", To: 3},
			{From: 2, Symbol: "0", To: 1},
			{From: 2, Symbol: "1", To: 4},
			{From: 3, Symbol: "0", To: 3},
			{From: 3, Symbol: "1", To: 3},
			{From: 4, Symbol: "0", To: 4},
			{From: 4, Symbol: "1", To: 4},
			{From: 5, Symbol: "0", To: 5},
			{From: 5, Symbol: "1", To: 3},
		},
	})
	resp, err := http.Post(srv.URL+"/api/hopcroft/minimize", "application/json", bytes.NewReader(hopBody))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/hopcroft/minimize failed: err=%v status=%d", err, resp.StatusCode)
	}
	var hopRes hopcroft.MinimizeResult
	if err := json.NewDecoder(resp.Body).Decode(&hopRes); err != nil {
		t.Fatalf("decode hopcroft response: %v", err)
	}
	_ = resp.Body.Close()
	if hopRes.MinimizedNumStates != 3 || hopRes.UnreachableStatesRemoved != 1 || !hopRes.PairwiseDistinguishableVerified || !hopRes.LanguageEquivalenceVerified {
		t.Fatalf("expected valid Hopcroft DFA minimization to 3 states, got %+v", hopRes)
	}
	statusResp, err := http.Get(srv.URL + "/_rawgo/hopcroft/status")
	if err != nil || statusResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/hopcroft/status failed: %v", err)
	}
	_ = statusResp.Body.Close()

	autoRep, err := automata.MinimizeDFAHopcroft(
		6,
		0,
		[]int{3, 4},
		[]string{"0", "1"},
		[]automata.HopcroftTransition{
			{From: 0, Symbol: "0", To: 1},
			{From: 0, Symbol: "1", To: 2},
			{From: 1, Symbol: "0", To: 1},
			{From: 1, Symbol: "1", To: 3},
			{From: 2, Symbol: "0", To: 1},
			{From: 2, Symbol: "1", To: 4},
			{From: 3, Symbol: "0", To: 3},
			{From: 3, Symbol: "1", To: 3},
			{From: 4, Symbol: "0", To: 4},
			{From: 4, Symbol: "1", To: 4},
			{From: 5, Symbol: "0", To: 5},
			{From: 5, Symbol: "1", To: 3},
		},
	)
	if err != nil || autoRep.MinimizedNumStates != 3 || !autoRep.PairwiseDistinguishableVerified || !autoRep.LanguageEquivalenceVerified {
		t.Fatalf("automata.MinimizeDFAHopcroft failed: err=%v rep=%+v", err, autoRep)
	}

	// 2. Track 2: Boyd Alternating Direction Method of Multipliers (/api/admm/solve & opt companion)
	A := [][]float64{
		{1.0, 0.2, 0.0, 0.1, -0.1},
		{0.1, 1.0, 0.2, 0.0, 0.1},
		{0.0, 0.1, 1.0, 0.2, 0.0},
		{0.2, 0.0, 0.1, 1.0, 0.2},
		{-0.1, 0.2, 0.0, 0.1, 1.0},
		{0.8, -0.3, 0.5, 0.1, -0.2},
	}
	xTrue := []float64{2.5, 0.0, -1.8, 0.0, 0.0}
	b := make([]float64, len(A))
	for i := range A {
		for j := range xTrue {
			b[i] += A[i][j] * xTrue[j]
		}
	}
	admmBody, _ := json.Marshal(admm.ADMMRequest{
		Mode:          "lasso",
		A:             A,
		B:             b,
		Lambda:        0.15,
		Rho:           1.0,
		MaxIterations: 500,
		AbsTol:        1e-7,
		RelTol:        1e-5,
	})
	resp, err = http.Post(srv.URL+"/api/admm/solve", "application/json", bytes.NewReader(admmBody))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/admm/solve failed: err=%v status=%d", err, resp.StatusCode)
	}
	var admmRes admm.ADMMResult
	if err := json.NewDecoder(resp.Body).Decode(&admmRes); err != nil {
		t.Fatalf("decode admm response: %v", err)
	}
	_ = resp.Body.Close()
	if !admmRes.PrimalDualResidualConverged || !admmRes.SubdifferentialKKTVerified || !admmRes.ObjectiveDescentVerified || admmRes.NonZeroSupportCount != 2 {
		t.Fatalf("expected valid ADMM Lasso optimization and KKT invariants, got %+v", admmRes)
	}
	statusResp, err = http.Get(srv.URL + "/_rawgo/admm/status")
	if err != nil || statusResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/admm/status failed: %v", err)
	}
	_ = statusResp.Body.Close()

	optRep, err := opt.SolveLassoADMM(A, b, 0.15, 500)
	if err != nil || !optRep.PrimalDualResidualConverged || !optRep.SubdifferentialKKTVerified || optRep.NonZeroSupportCount != 2 {
		t.Fatalf("opt.SolveLassoADMM failed: err=%v rep=%+v", err, optRep)
	}

	// 3. Track 3: Lengauer-Tarjan Dominator Tree & SSA Phi Placement (/api/dominator/analyze & analyzer companion)
	domBody, _ := json.Marshal(dominator.AnalyzeRequest{
		NumVertices: 7,
		EntryVertex: 0,
		Edges: []dominator.CFGEdge{
			{From: 0, To: 1},
			{From: 1, To: 2},
			{From: 1, To: 5},
			{From: 2, To: 3},
			{From: 2, To: 4},
			{From: 3, To: 5},
			{From: 4, To: 5},
			{From: 5, To: 1},
			{From: 5, To: 6},
		},
		VariableDefSets: map[string][]int{
			"x": {0, 3},
			"y": {3, 4},
		},
	})
	resp, err = http.Post(srv.URL+"/api/dominator/analyze", "application/json", bytes.NewReader(domBody))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/dominator/analyze failed: err=%v status=%d", err, resp.StatusCode)
	}
	var domRes dominator.AnalyzeResult
	if err := json.NewDecoder(resp.Body).Decode(&domRes); err != nil {
		t.Fatalf("decode dominator response: %v", err)
	}
	_ = resp.Body.Close()
	if !domRes.DominatorTreeCrossVerified || !domRes.StrictDominancePathVerified || !domRes.SSAPhiPlacementMinimalVerified || domRes.ImmediateDominators[5] != 1 {
		t.Fatalf("expected valid Lengauer-Tarjan dominators and SSA phi placement, got %+v", domRes)
	}
	statusResp, err = http.Get(srv.URL + "/_rawgo/dominator/status")
	if err != nil || statusResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/dominator/status failed: %v", err)
	}
	_ = statusResp.Body.Close()

	anaRep, err := analyzer.ComputeCFGDominatorTreeAndSSA(
		7,
		0,
		[]analyzer.DominatorCFGEdge{
			{From: 0, To: 1},
			{From: 1, To: 2},
			{From: 1, To: 5},
			{From: 2, To: 3},
			{From: 2, To: 4},
			{From: 3, To: 5},
			{From: 4, To: 5},
			{From: 5, To: 1},
			{From: 5, To: 6},
		},
		map[string][]int{"x": {0, 3}},
	)
	if err != nil || !anaRep.DominatorTreeCrossVerified || !anaRep.StrictDominancePathVerified || !anaRep.SSAPhiPlacementMinimalVerified {
		t.Fatalf("analyzer.ComputeCFGDominatorTreeAndSSA failed: err=%v rep=%+v", err, anaRep)
	}

	// 4. Track 4: 2D Lagrangian Point-Vortex Biot-Savart Solver (/api/vortex/simulate & sim companion)
	vorBody, _ := json.Marshal(vortex.SimulationRequest{
		CoreRadius: 0.05,
		TimeStep:   0.005,
		Steps:      80,
		Vortices: []vortex.PointVortex{
			{X: -0.5, Y: 0.0, Gamma: math.Pi},
			{X: 0.5, Y: 0.0, Gamma: math.Pi},
			{X: 0.0, Y: 0.8, Gamma: -0.5 * math.Pi},
			{X: 0.2, Y: -0.6, Gamma: 0.75 * math.Pi},
		},
	})
	resp, err = http.Post(srv.URL+"/api/vortex/simulate", "application/json", bytes.NewReader(vorBody))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/vortex/simulate failed: err=%v status=%d", err, resp.StatusCode)
	}
	var vorRes vortex.SimulationResult
	if err := json.NewDecoder(resp.Body).Decode(&vorRes); err != nil {
		t.Fatalf("decode vortex response: %v", err)
	}
	_ = resp.Body.Close()
	if !vorRes.KelvinCirculationVerified || !vorRes.LinearImpulseConserved || !vorRes.AngularImpulseConserved || !vorRes.HamiltonianEnergyConserved {
		t.Fatalf("expected valid Biot-Savart vortex conservation invariants, got %+v", vorRes)
	}
	statusResp, err = http.Get(srv.URL + "/_rawgo/vortex/status")
	if err != nil || statusResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/vortex/status failed: %v", err)
	}
	_ = statusResp.Body.Close()

	simRep, err := sim.SimulatePointVortexDynamics2D(
		[]sim.SimPointVortex{
			{X: -0.5, Y: 0.0, Gamma: math.Pi},
			{X: 0.5, Y: 0.0, Gamma: math.Pi},
			{X: 0.0, Y: 0.8, Gamma: -0.5 * math.Pi},
			{X: 0.2, Y: -0.6, Gamma: 0.75 * math.Pi},
		},
		0.05,
		0.005,
		80,
	)
	if err != nil || !simRep.KelvinCirculationVerified || !simRep.LinearImpulseConserved || !simRep.AngularImpulseConserved || !simRep.HamiltonianEnergyConserved {
		t.Fatalf("sim.SimulatePointVortexDynamics2D failed: err=%v rep=%+v", err, simRep)
	}
}
