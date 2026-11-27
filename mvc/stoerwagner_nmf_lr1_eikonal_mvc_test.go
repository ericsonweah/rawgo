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
	"github.com/ericsonweah/rawgo/primitives/eikonal"
	"github.com/ericsonweah/rawgo/primitives/graph"
	"github.com/ericsonweah/rawgo/primitives/lr1"
	"github.com/ericsonweah/rawgo/primitives/nmf"
	"github.com/ericsonweah/rawgo/primitives/spatial"
	"github.com/ericsonweah/rawgo/primitives/stoerwagner"
	"github.com/ericsonweah/rawgo/primitives/tensor"
)

func TestMVCStoerWagnerGlobalCutNMFLeeSeungLR1ParserAndEikonalFMMEndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-208-Primitives-E2E")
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

	if app.StoerWagner == nil || app.NMF == nil || app.LR1 == nil || app.Eikonal == nil {
		t.Fatalf("expected StoerWagner, NMF, LR1, and Eikonal managers to be initialized on mvc.App")
	}
	if got := len(IntegratedPrimitives()); got < 208 {
		t.Fatalf("expected at least 208 IntegratedPrimitives(), got %d", got)
	}

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	// 1. Track 1: Stoer-Wagner Global Minimum Cut (/api/stoerwagner/cut & graph companion)
	swBody, _ := json.Marshal(stoerwagner.GlobalMinCutRequest{
		NumVertices: 8,
		Edges: []stoerwagner.Edge{
			{U: 0, V: 1, Capacity: 2}, {U: 0, V: 4, Capacity: 3},
			{U: 1, V: 2, Capacity: 3}, {U: 1, V: 4, Capacity: 2}, {U: 1, V: 5, Capacity: 2},
			{U: 2, V: 3, Capacity: 4}, {U: 2, V: 6, Capacity: 2},
			{U: 3, V: 6, Capacity: 2}, {U: 3, V: 7, Capacity: 2},
			{U: 4, V: 5, Capacity: 3},
			{U: 5, V: 6, Capacity: 1},
			{U: 6, V: 7, Capacity: 3},
		},
	})
	resp, err := http.Post(srv.URL+"/api/stoerwagner/cut", "application/json", bytes.NewReader(swBody))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/stoerwagner/cut failed: err=%v status=%d", err, resp.StatusCode)
	}
	var swRes stoerwagner.GlobalMinCutResult
	if err := json.NewDecoder(resp.Body).Decode(&swRes); err != nil {
		t.Fatalf("decode stoerwagner response: %v", err)
	}
	_ = resp.Body.Close()
	if swRes.GlobalMinCutWeight != 4 || swRes.PhasesExecuted != 7 || !swRes.PhaseCountVerified || !swRes.CutPartitionEqualityVerified || !swRes.DegreeUpperBoundVerified || !swRes.BruteForceCutMatchVerified {
		t.Fatalf("expected valid Stoer-Wagner min-cut = 4 with all invariants verified, got %+v", swRes)
	}
	statusResp, err := http.Get(srv.URL + "/_rawgo/stoerwagner/status")
	if err != nil || statusResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/stoerwagner/status failed: %v", err)
	}
	_ = statusResp.Body.Close()

	graphRep, err := graph.ComputeGraphGlobalMinCutStoerWagner([][]int64{
		{0, 2, 0, 0, 3, 0, 0, 0},
		{2, 0, 3, 0, 2, 2, 0, 0},
		{0, 3, 0, 4, 0, 0, 2, 0},
		{0, 0, 4, 0, 0, 0, 2, 2},
		{3, 2, 0, 0, 0, 3, 0, 0},
		{0, 2, 0, 0, 3, 0, 1, 0},
		{0, 0, 2, 2, 0, 1, 0, 3},
		{0, 0, 0, 2, 0, 0, 3, 0},
	})
	if err != nil || graphRep.GlobalMinCutWeight != 4 || !graphRep.PhaseCountVerified || !graphRep.CutPartitionEqualityVerified || !graphRep.BruteForceCutMatchVerified {
		t.Fatalf("graph.ComputeGraphGlobalMinCutStoerWagner failed: err=%v rep=%+v", err, graphRep)
	}

	// 2. Track 2: Non-Negative Matrix Factorization (/api/nmf/factorize & tensor companion)
	V := [][]float64{
		{2.42, 3.01, 0.31, 0.23, 0.42},
		{3.01, 3.74, 0.42, 0.34, 0.56},
		{0.31, 0.42, 2.34, 2.71, 0.38},
		{0.42, 0.56, 0.38, 0.32, 3.16},
		{1.67, 2.13, 1.38, 1.54, 1.85},
	}
	nmfBody, _ := json.Marshal(nmf.FactorizeRequest{
		V:             V,
		Rank:          3,
		Objective:     "frobenius",
		MaxIterations: 500,
		Tolerance:     1e-8,
		Seed:          42,
	})
	resp, err = http.Post(srv.URL+"/api/nmf/factorize", "application/json", bytes.NewReader(nmfBody))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/nmf/factorize failed: err=%v status=%d", err, resp.StatusCode)
	}
	var nmfRes nmf.FactorizeResult
	if err := json.NewDecoder(resp.Body).Decode(&nmfRes); err != nil {
		t.Fatalf("decode nmf response: %v", err)
	}
	_ = resp.Body.Close()
	if !nmfRes.NonNegativityVerified || !nmfRes.MonotonicDescentVerified || !nmfRes.KKTComplementarySlacknessVerified || nmfRes.RelativeFrobeniusError > 0.05 {
		t.Fatalf("expected valid NMF factorization and invariants, got %+v", nmfRes)
	}
	statusResp, err = http.Get(srv.URL + "/_rawgo/nmf/status")
	if err != nil || statusResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/nmf/status failed: %v", err)
	}
	_ = statusResp.Body.Close()

	tensorRep, err := tensor.FactorizeNonNegativeMatrixLeeSeung(V, 3, 500)
	if err != nil || !tensorRep.NonNegativityVerified || !tensorRep.MonotonicDescentVerified || !tensorRep.KKTComplementarySlacknessVerified {
		t.Fatalf("tensor.FactorizeNonNegativeMatrixLeeSeung failed: err=%v rep=%+v", err, tensorRep)
	}

	// 3. Track 3: Donald Knuth Canonical LR(1) & LALR(1) Parser (/api/lr1/parse & analyzer companion)
	lr1Body, _ := json.Marshal(lr1.ParseRequest{
		StartSymbol: "E",
		Mode:        "lr1",
		Productions: []lr1.Production{
			{LHS: "E", RHS: []string{"E", "+", "T"}},
			{LHS: "E", RHS: []string{"T"}},
			{LHS: "T", RHS: []string{"T", "*", "F"}},
			{LHS: "T", RHS: []string{"F"}},
			{LHS: "F", RHS: []string{"(", "E", ")"}},
			{LHS: "F", RHS: []string{"id"}},
		},
		Tokens: []string{"id", "+", "id", "*", "(", "id", "+", "id", ")"},
	})
	resp, err = http.Post(srv.URL+"/api/lr1/parse", "application/json", bytes.NewReader(lr1Body))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/lr1/parse failed: err=%v status=%d", err, resp.StatusCode)
	}
	var lr1Res lr1.ParseResult
	if err := json.NewDecoder(resp.Body).Decode(&lr1Res); err != nil {
		t.Fatalf("decode lr1 response: %v", err)
	}
	_ = resp.Body.Close()
	if !lr1Res.Accepted || !lr1Res.IsDeterministic || !lr1Res.LALRCompressionVerified || !lr1Res.TreeFrontierMatchesInputVerified || lr1Res.ShiftReduceConflicts != 0 || lr1Res.ReduceReduceConflicts != 0 {
		t.Fatalf("expected deterministic LR(1) acceptance and invariants, got %+v", lr1Res)
	}
	statusResp, err = http.Get(srv.URL + "/_rawgo/lr1/status")
	if err != nil || statusResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/lr1/status failed: %v", err)
	}
	_ = statusResp.Body.Close()

	anaRep, err := analyzer.VerifyGrammarLR1Determinism(
		"S",
		[]analyzer.LR1GrammarProduction{
			{LHS: "S", RHS: []string{"L", "=", "R"}},
			{LHS: "S", RHS: []string{"R"}},
			{LHS: "L", RHS: []string{"*", "R"}},
			{LHS: "L", RHS: []string{"id"}},
			{LHS: "R", RHS: []string{"L"}},
		},
		[]string{"*", "id", "=", "id"},
	)
	if err != nil || !anaRep.Accepted || !anaRep.IsDeterministic || !anaRep.LALRCompressionVerified || !anaRep.TreeFrontierMatchesInputVerified {
		t.Fatalf("analyzer.VerifyGrammarLR1Determinism failed: err=%v rep=%+v", err, anaRep)
	}

	// 4. Track 4: Fast Marching Eikonal Solver (/api/eikonal/solve & spatial companion)
	w, h := 15, 15
	speed := make([][]float64, h)
	for y := 0; y < h; y++ {
		speed[y] = make([]float64, w)
		for x := 0; x < w; x++ {
			speed[y][x] = 1.0
		}
	}
	eikBody, _ := json.Marshal(eikonal.EikonalRequest{
		Width:       w,
		Height:      h,
		GridSpacing: 1.0,
		SpeedField:  speed,
		Seeds:       []eikonal.GridPoint{{X: 1, Y: 1, T: 0.0}},
		TargetX:     13,
		TargetY:     13,
	})
	resp, err = http.Post(srv.URL+"/api/eikonal/solve", "application/json", bytes.NewReader(eikBody))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/eikonal/solve failed: err=%v status=%d", err, resp.StatusCode)
	}
	var eikRes eikonal.EikonalResult
	if err := json.NewDecoder(resp.Body).Decode(&eikRes); err != nil {
		t.Fatalf("decode eikonal response: %v", err)
	}
	_ = resp.Body.Close()
	if !eikRes.UpwindEikonalResidualVerified || !eikRes.CausalityMonotonicityVerified || !eikRes.GeodesicMonotoneDescentVerified || math.Abs(eikRes.TargetArrivalTime-12.0*math.Sqrt2) > 1.2 {
		t.Fatalf("expected valid Eikonal FMM travel time and invariants, got %+v", eikRes)
	}
	statusResp, err = http.Get(srv.URL + "/_rawgo/eikonal/status")
	if err != nil || statusResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/eikonal/status failed: %v", err)
	}
	_ = statusResp.Body.Close()

	spRep, err := spatial.SolveSpatialEikonalFastMarching2D(speed, 1.0, 1, 1, 13, 13)
	if err != nil || !spRep.UpwindEikonalResidualVerified || !spRep.CausalityMonotonicityVerified || !spRep.GeodesicMonotoneDescentVerified {
		t.Fatalf("spatial.SolveSpatialEikonalFastMarching2D failed: err=%v rep=%+v", err, spRep)
	}
}
