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

	"github.com/ericsonweah/rawgo/primitives/blossom"
	"github.com/ericsonweah/rawgo/primitives/bwt"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/fmindex"
	"github.com/ericsonweah/rawgo/primitives/frankwolfe"
	"github.com/ericsonweah/rawgo/primitives/matching"
	"github.com/ericsonweah/rawgo/primitives/ode"
	"github.com/ericsonweah/rawgo/primitives/opt"
	"github.com/ericsonweah/rawgo/primitives/symplectic"
)

func TestMVCBlossomMatchingFrankWolfeOptBWTSAISAndSymplecticYoshidaEndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-224-Primitives-E2E")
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

	if app.Blossom == nil || app.FrankWolfe == nil || app.BWT == nil || app.Symplectic == nil {
		t.Fatalf("expected Blossom, FrankWolfe, BWT, and Symplectic managers to be initialized on mvc.App")
	}
	if got := len(IntegratedPrimitives()); got < 224 {
		t.Fatalf("expected at least 224 IntegratedPrimitives(), got %d", got)
	}

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	// 1. Track 1: Jack Edmonds Blossom Shrinking Weighted Matching (/api/blossom/match & matching companion)
	nVerts, edges := blossom.BuildWeightedBlossomBenchmark()
	blosBody, _ := json.Marshal(blossom.MatchingRequest{
		NumVertices: nVerts,
		Edges:       edges,
		Weighted:    true,
	})
	resp1, err := http.Post(srv.URL+"/api/blossom/match", "application/json", bytes.NewReader(blosBody))
	if err != nil {
		t.Fatalf("POST /api/blossom/match failed: %v", err)
	}
	defer resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/blossom/match, got %d", resp1.StatusCode)
	}
	var blosRes blossom.MatchingResult
	if err := json.NewDecoder(resp1.Body).Decode(&blosRes); err != nil {
		t.Fatalf("decode blossom result failed: %v", err)
	}
	if !blosRes.ValidMatchingVerified || !blosRes.TutteBergeVerified || !blosRes.DualFeasibilityVerified || !blosRes.StrongDualityVerified || math.Abs(blosRes.DualityGap) > 1e-8 {
		t.Fatalf("unexpected blossom certificates: %+v", blosRes)
	}
	st1, err := http.Get(srv.URL + "/_rawgo/blossom/status")
	if err != nil || st1.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/blossom/status failed: err=%v status=%v", err, st1)
	}
	_ = st1.Body.Close()

	mEdges := make([]matching.WeightedMatchingEdge, len(edges))
	for i, e := range edges {
		mEdges[i] = matching.WeightedMatchingEdge{U: e.U, V: e.V, Weight: e.Weight}
	}
	compMatch, err := matching.SolveWeightedEdmondsBlossom(nVerts, mEdges, false)
	if err != nil {
		t.Fatalf("matching.SolveWeightedEdmondsBlossom failed: %v", err)
	}
	if !compMatch.StrongDualityVerified || math.Abs(compMatch.TotalWeight-blosRes.TotalWeight) > 1e-9 {
		t.Fatalf("matching companion mismatch: comp=%+v mvc=%+v", compMatch, blosRes)
	}

	// 2. Track 2: Frank-Wolfe / Away-Step Conditional Gradient (/api/frankwolfe/solve & opt companion)
	qMat, cVec := frankwolfe.BuildPortfolioSimplexBenchmark()
	fwBody, _ := json.Marshal(frankwolfe.OptimizeRequest{
		Domain:        "simplex",
		Variant:       "away",
		Radius:        1.0,
		QuadraticQ:    qMat,
		LinearC:       cVec,
		Tolerance:     1e-9,
		MaxIterations: 300,
	})
	resp2, err := http.Post(srv.URL+"/api/frankwolfe/solve", "application/json", bytes.NewReader(fwBody))
	if err != nil {
		t.Fatalf("POST /api/frankwolfe/solve failed: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/frankwolfe/solve, got %d", resp2.StatusCode)
	}
	var fwRes frankwolfe.OptimizeResult
	if err := json.NewDecoder(resp2.Body).Decode(&fwRes); err != nil {
		t.Fatalf("decode frankwolfe result failed: %v", err)
	}
	if !fwRes.DomainFeasibilityVerified || !fwRes.LinearOracleExactnessVerified || !fwRes.JaggiDualityGapVerified || fwRes.FrankWolfeGap > 1e-7 {
		t.Fatalf("unexpected frankwolfe certificates: %+v", fwRes)
	}
	st2, err := http.Get(srv.URL + "/_rawgo/frankwolfe/status")
	if err != nil || st2.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/frankwolfe/status failed: err=%v status=%v", err, st2)
	}
	_ = st2.Body.Close()

	compFW, err := opt.SolveFrankWolfeConditionalGradient("simplex", qMat, cVec, 1.0, 300, 1e-9)
	if err != nil {
		t.Fatalf("opt.SolveFrankWolfeConditionalGradient failed: %v", err)
	}
	if !compFW.JaggiDualityGapVerified || math.Abs(compFW.PrimalObjective-fwRes.PrimalObjective) > 1e-7 {
		t.Fatalf("opt companion mismatch: comp=%+v mvc=%+v", compFW, fwRes)
	}

	// 3. Track 3: Burrows-Wheeler Transform & O(N) SA-IS (/api/bwt/transform & fmindex companion)
	corpus, queries := bwt.BuildRepetitiveCorpusBenchmark()
	bwtBody, _ := json.Marshal(bwt.TransformRequest{
		Input:         corpus,
		QueryPatterns: queries,
	})
	resp3, err := http.Post(srv.URL+"/api/bwt/transform", "application/json", bytes.NewReader(bwtBody))
	if err != nil {
		t.Fatalf("POST /api/bwt/transform failed: %v", err)
	}
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/bwt/transform, got %d", resp3.StatusCode)
	}
	var bwtRes bwt.TransformResult
	if err := json.NewDecoder(resp3.Body).Decode(&bwtRes); err != nil {
		t.Fatalf("decode bwt result failed: %v", err)
	}
	if !bwtRes.SAISOrderVerified || !bwtRes.LFBijectionVerified || !bwtRes.ExactLosslessInversionVerified || bwtRes.ReconstructedString != corpus || bwtRes.CompressionRatio >= 0.55 {
		t.Fatalf("unexpected bwt result: ratio=%g verified=(%v,%v,%v)", bwtRes.CompressionRatio, bwtRes.SAISOrderVerified, bwtRes.LFBijectionVerified, bwtRes.ExactLosslessInversionVerified)
	}
	st3, err := http.Get(srv.URL + "/_rawgo/bwt/status")
	if err != nil || st3.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/bwt/status failed: err=%v status=%v", err, st3)
	}
	_ = st3.Body.Close()

	compBWT, err := fmindex.BuildSAISBWTAndCompress([]byte(corpus))
	if err != nil {
		t.Fatalf("fmindex.BuildSAISBWTAndCompress failed: %v", err)
	}
	if !compBWT.ExactLosslessInversionVerified || compBWT.SentinelIndex != bwtRes.SentinelIndex {
		t.Fatalf("fmindex companion mismatch: comp=%+v sentinel=%d", compBWT, bwtRes.SentinelIndex)
	}

	// 4. Track 4: Haruo Yoshida 6th-Order Symplectic Geometric Integrator (/api/symplectic/integrate & ode companion)
	q0, p0 := symplectic.BuildEccentricKeplerBenchmark()
	steps := 400
	dt := (2.0 * math.Pi) / float64(steps)
	sympBody, _ := json.Marshal(symplectic.IntegrateRequest{
		System:     "kepler",
		Method:     "yoshida6",
		Q0:         q0,
		P0:         p0,
		StepSize:   dt,
		Steps:      steps,
		MaxSamples: 25,
	})
	resp4, err := http.Post(srv.URL+"/api/symplectic/integrate", "application/json", bytes.NewReader(sympBody))
	if err != nil {
		t.Fatalf("POST /api/symplectic/integrate failed: %v", err)
	}
	defer resp4.Body.Close()
	if resp4.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/symplectic/integrate, got %d", resp4.StatusCode)
	}
	var sympRes symplectic.IntegrateResult
	if err := json.NewDecoder(resp4.Body).Decode(&sympRes); err != nil {
		t.Fatalf("decode symplectic result failed: %v", err)
	}
	if !sympRes.OrderConditionsVerified || !sympRes.SymplecticityVerified || !sympRes.LiouvilleVolumeVerified || !sympRes.TimeReversibilityVerified || !sympRes.ShadowEnergyVerified {
		t.Fatalf("unexpected symplectic certificates: %+v", sympRes)
	}
	st4, err := http.Get(srv.URL + "/_rawgo/symplectic/status")
	if err != nil || st4.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/symplectic/status failed: err=%v status=%v", err, st4)
	}
	_ = st4.Body.Close()

	keplerSys := ode.SeparableHamiltonian{
		Masses: []float64{1.0, 1.0},
		GradV: func(q []float64) []float64 {
			r2 := q[0]*q[0] + q[1]*q[1]
			r3 := r2 * math.Sqrt(r2)
			return []float64{q[0] / r3, q[1] / r3}
		},
		Energy: func(q, p []float64) float64 {
			r := math.Hypot(q[0], q[1])
			return 0.5*(p[0]*p[0]+p[1]*p[1]) - 1.0/r
		},
	}
	compSymp, err := ode.IntegrateHamiltonianYoshida(keplerSys, "yoshida6", q0, p0, dt, steps)
	if err != nil {
		t.Fatalf("ode.IntegrateHamiltonianYoshida failed: %v", err)
	}
	if !compSymp.SymplecticityVerified || !compSymp.LiouvilleVolumeVerified || math.Abs(compSymp.FinalEnergy-sympRes.FinalEnergy) > 1e-11 {
		t.Fatalf("ode companion mismatch: comp=%+v mvc=%+v", compSymp, sympRes)
	}
}
