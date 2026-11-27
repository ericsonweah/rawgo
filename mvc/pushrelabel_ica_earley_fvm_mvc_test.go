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

	"github.com/ericsonweah/rawgo/primitives/analyzer"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/dsp"
	"github.com/ericsonweah/rawgo/primitives/earley"
	"github.com/ericsonweah/rawgo/primitives/fvm"
	"github.com/ericsonweah/rawgo/primitives/graph"
	"github.com/ericsonweah/rawgo/primitives/ica"
	"github.com/ericsonweah/rawgo/primitives/pushrelabel"
	"github.com/ericsonweah/rawgo/primitives/sim"
)

func TestMVCPushRelabelMaxFlowICAFastICAEarleyCFGAndFVMShockCapturingEndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-196-Primitives-E2E")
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

	if app.PushRelabel == nil || app.ICA == nil || app.Earley == nil || app.FVM == nil {
		t.Fatalf("expected PushRelabel, ICA, Earley, and FVM managers to be initialized on mvc.App")
	}
	if got := len(IntegratedPrimitives()); got < 196 {
		t.Fatalf("expected >= 196 IntegratedPrimitives(), got %d", got)
	}

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	// 1. Track 1: Goldberg-Tarjan Push-Relabel Max-Flow & Min-Cut Strong Duality (/api/pushrelabel/solve & graph companion)
	prBody, _ := json.Marshal(pushrelabel.MaxFlowRequest{
		NumNodes: 6,
		Source:   0,
		Sink:     5,
		Edges: []pushrelabel.Edge{
			{From: 0, To: 1, Capacity: 16},
			{From: 0, To: 2, Capacity: 13},
			{From: 1, To: 2, Capacity: 10},
			{From: 2, To: 1, Capacity: 4},
			{From: 1, To: 3, Capacity: 12},
			{From: 3, To: 2, Capacity: 9},
			{From: 2, To: 4, Capacity: 14},
			{From: 4, To: 3, Capacity: 7},
			{From: 3, To: 5, Capacity: 20},
			{From: 4, To: 5, Capacity: 4},
		},
	})
	resp1, err := http.Post(srv.URL+"/api/pushrelabel/solve", "application/json", bytes.NewReader(prBody))
	if err != nil {
		t.Fatalf("POST /api/pushrelabel/solve: %v", err)
	}
	defer resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /api/pushrelabel/solve, got %d", resp1.StatusCode)
	}
	var prRes pushrelabel.MaxFlowResult
	if err := json.NewDecoder(resp1.Body).Decode(&prRes); err != nil {
		t.Fatalf("decode pushrelabel: %v", err)
	}
	if prRes.MaxFlow != 23 || prRes.MinCutCapacity != 23 || !prRes.MaxFlowMinCutDualityValid || !prRes.FlowConservationValid {
		t.Fatalf("unexpected Push-Relabel result: %+v", prRes)
	}
	grRep, err := graph.ComputeGraphMaxFlowMinCutPushRelabel([][]int64{
		{0, 16, 13, 0, 0, 0},
		{0, 0, 10, 12, 0, 0},
		{0, 4, 0, 0, 14, 0},
		{0, 0, 9, 0, 0, 20},
		{0, 0, 0, 7, 0, 4},
		{0, 0, 0, 0, 0, 0},
	}, 0, 5)
	if err != nil || grRep.MaxFlow != 23 || !grRep.MaxFlowMinCutDualityValid {
		t.Fatalf("ComputeGraphMaxFlowMinCutPushRelabel failed: %+v, err=%v", grRep, err)
	}

	// 2. Track 2: FastICA Blind Source Separation & Amari Error (/api/ica/separate & dsp companion)
	T := 200
	s0 := make([]float64, T)
	s1 := make([]float64, T)
	A := [][]float64{{0.8, 0.5}, {-0.4, 0.9}}
	mix0 := make([]float64, T)
	mix1 := make([]float64, T)
	for i := 0; i < T; i++ {
		tm := float64(i) / float64(T)
		s0[i] = math.Sin(2.0 * math.Pi * 5.0 * tm)
		ph := 11.0 * tm
		s1[i] = 2.0 * (ph - math.Floor(ph+0.5))
		mix0[i] = A[0][0]*s0[i] + A[0][1]*s1[i]
		mix1[i] = A[1][0]*s0[i] + A[1][1]*s1[i]
	}
	icaBody, _ := json.Marshal(ica.ICARequest{
		MixedSignals: [][]float64{mix0, mix1},
		TrueSources:  [][]float64{s0, s1},
		MixingMatrix: A,
		Contrast:     "cube",
	})
	resp2, err := http.Post(srv.URL+"/api/ica/separate", "application/json", bytes.NewReader(icaBody))
	if err != nil {
		t.Fatalf("POST /api/ica/separate: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /api/ica/separate, got %d", resp2.StatusCode)
	}
	var icaRes ica.ICAResult
	if err := json.NewDecoder(resp2.Body).Decode(&icaRes); err != nil {
		t.Fatalf("decode ica: %v", err)
	}
	if !icaRes.Converged || !icaRes.WhitenedCovarianceIdentity || !icaRes.UncorrelatedComponents || icaRes.MeanMatchedCorrelation < 0.98 {
		t.Fatalf("unexpected FastICA result: %+v", icaRes)
	}
	dspRep, err := dsp.SeparateDualChannelFastICA(mix0, mix1)
	if err != nil || !dspRep.WhitenedCovarianceIdentity || !dspRep.UncorrelatedComponents {
		t.Fatalf("SeparateDualChannelFastICA failed: %+v, err=%v", dspRep, err)
	}

	// 3. Track 3: Jay Earley O(N^3) Context-Free Grammar Chart Parser (/api/earley/parse & analyzer companion)
	earleyBody, _ := json.Marshal(earley.ParseRequest{
		StartSymbol: "E",
		Rules: []earley.Rule{
			{LHS: "E", RHS: []string{"E", "+", "E"}},
			{LHS: "E", RHS: []string{"E", "*", "E"}},
			{LHS: "E", RHS: []string{"a"}},
		},
		Tokens:   []string{"a", "+", "a", "*", "a"},
		MaxTrees: 16,
	})
	resp3, err := http.Post(srv.URL+"/api/earley/parse", "application/json", bytes.NewReader(earleyBody))
	if err != nil {
		t.Fatalf("POST /api/earley/parse: %v", err)
	}
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /api/earley/parse, got %d", resp3.StatusCode)
	}
	var earleyRes earley.ParseResult
	if err := json.NewDecoder(resp3.Body).Decode(&earleyRes); err != nil {
		t.Fatalf("decode earley: %v", err)
	}
	if !earleyRes.Recognized || !earleyRes.Ambiguous || earleyRes.ParseTreeCount != 2 || !earleyRes.TreeYieldsVerified {
		t.Fatalf("unexpected Earley CFG result: %+v", earleyRes)
	}
	anRep, err := analyzer.AnalyzeGrammarAmbiguityEarley(
		"E",
		[]analyzer.EarleyRule{
			{LHS: "E", RHS: []string{"E", "+", "E"}},
			{LHS: "E", RHS: []string{"E", "*", "E"}},
			{LHS: "E", RHS: []string{"a"}},
		},
		[]string{"a", "+", "a", "*", "a"},
		16,
	)
	if err != nil || !anRep.Recognized || !anRep.Ambiguous || anRep.ParseTreeCount != 2 {
		t.Fatalf("AnalyzeGrammarAmbiguityEarley failed: %+v, err=%v", anRep, err)
	}

	// 4. Track 4: 1D Finite Volume Method (Rusanov/Godunov + MUSCL Minmod TVD) (/api/fvm/simulate & sim companion)
	nCells := 48
	initCells := make([]float64, nCells)
	for i := 0; i < nCells; i++ {
		x := (float64(i) + 0.5) / float64(nCells)
		initCells[i] = 1.0 + 0.5*math.Sin(2.0*math.Pi*x)
	}
	fvmBody, _ := json.Marshal(fvm.SimulationRequest{
		Equation:     "burgers",
		FluxScheme:   "rusanov",
		Limiter:      "minmod",
		Boundary:     "periodic",
		DomainLength: 1.0,
		InitialCells: initCells,
		Steps:        35,
		DT:           0.004,
	})
	resp4, err := http.Post(srv.URL+"/api/fvm/simulate", "application/json", bytes.NewReader(fvmBody))
	if err != nil {
		t.Fatalf("POST /api/fvm/simulate: %v", err)
	}
	defer resp4.Body.Close()
	if resp4.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /api/fvm/simulate, got %d", resp4.StatusCode)
	}
	var fvmRes fvm.SimulationResult
	if err := json.NewDecoder(resp4.Body).Decode(&fvmRes); err != nil {
		t.Fatalf("decode fvm: %v", err)
	}
	if !fvmRes.MassConserved || !fvmRes.TVDVerified || fvmRes.MassDefect > 1e-12 {
		t.Fatalf("unexpected FVM result: %+v", fvmRes)
	}
	simRep, err := sim.SimulateTrafficShockwaveFVM1D(initCells, 1.0, 35, 0.004)
	if err != nil || !simRep.MassConserved || !simRep.TVDVerified {
		t.Fatalf("SimulateTrafficShockwaveFVM1D failed: %+v, err=%v", simRep, err)
	}

	// Verify status endpoints
	for _, ep := range []string{
		"/_rawgo/pushrelabel/status",
		"/_rawgo/ica/status",
		"/_rawgo/earley/status",
		"/_rawgo/fvm/status",
	} {
		stResp, err := http.Get(srv.URL + ep)
		if err != nil {
			t.Fatalf("GET %s: %v", ep, err)
		}
		_ = stResp.Body.Close()
		if stResp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 from %s, got %d", ep, stResp.StatusCode)
		}
	}
}
