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

	"github.com/ericsonweah/rawgo/primitives/chebyshev"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/entropy"
	"github.com/ericsonweah/rawgo/primitives/fem"
	"github.com/ericsonweah/rawgo/primitives/graph"
	"github.com/ericsonweah/rawgo/primitives/lbfgs"
	"github.com/ericsonweah/rawgo/primitives/lz77"
	"github.com/ericsonweah/rawgo/primitives/opt"
	"github.com/ericsonweah/rawgo/primitives/tarjan"
)

func TestMVCTarjanSCCLBFGSWolfeLZ77OptimalAndChebyshevSpectralEndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-228-Primitives-E2E")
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

	if app.Tarjan == nil || app.LBFGS == nil || app.LZ77 == nil || app.Chebyshev == nil {
		t.Fatalf("expected Tarjan, LBFGS, LZ77, and Chebyshev managers to be initialized on mvc.App")
	}
	if got := len(IntegratedPrimitives()); got < 228 {
		t.Fatalf("expected at least 228 IntegratedPrimitives(), got %d", got)
	}

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	// 1. Track 1: Robert Tarjan O(V + E) SCC, Biconnectivity & 2-SAT (/api/tarjan/analyze & graph companion)
	tReq := tarjan.BuildTarjanConnectivityBenchmark()
	tBody, _ := json.Marshal(tReq)
	resp1, err := http.Post(srv.URL+"/api/tarjan/analyze", "application/json", bytes.NewReader(tBody))
	if err != nil {
		t.Fatalf("POST /api/tarjan/analyze failed: %v", err)
	}
	defer resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/tarjan/analyze, got %d", resp1.StatusCode)
	}
	var tRes tarjan.AnalyzeResult
	if err := json.NewDecoder(resp1.Body).Decode(&tRes); err != nil {
		t.Fatalf("decode tarjan result failed: %v", err)
	}
	if !tRes.GabowSCCEquivalenceVerified || !tRes.CondensationDAGVerified || !tRes.ArticulationDeletionVerified || !tRes.BridgeDeletionVerified || tRes.TwoSAT == nil || !tRes.TwoSAT.ClausesVerified {
		t.Fatalf("unexpected tarjan certificates: %+v", tRes)
	}
	st1, err := http.Get(srv.URL + "/_rawgo/tarjan/status")
	if err != nil || st1.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/tarjan/status failed: err=%v status=%v", err, st1)
	}
	_ = st1.Body.Close()

	dirPairs := make([][2]int, len(tReq.DirectedEdges))
	for i, e := range tReq.DirectedEdges {
		dirPairs[i] = [2]int{e.From, e.To}
	}
	undirPairs := make([][2]int, len(tReq.UndirectedEdges))
	for i, e := range tReq.UndirectedEdges {
		undirPairs[i] = [2]int{e.U, e.V}
	}
	compTarjan, err := graph.AnalyzeTarjanSCCAndBiconnectivity(tReq.NumVertices, dirPairs, undirPairs)
	if err != nil {
		t.Fatalf("graph.AnalyzeTarjanSCCAndBiconnectivity failed: %v", err)
	}
	if compTarjan.SCCCount != tRes.SCCCount || !compTarjan.BridgeDeletionVerified {
		t.Fatalf("graph companion mismatch: comp=%+v mvc=%+v", compTarjan, tRes)
	}

	// 2. Track 2: Nocedal-Liu L-BFGS & L-BFGS-B (/api/lbfgs/minimize & opt companion)
	lbReq := lbfgs.BuildChainedRosenbrockBenchmark(6)
	lbBody, _ := json.Marshal(lbReq)
	resp2, err := http.Post(srv.URL+"/api/lbfgs/minimize", "application/json", bytes.NewReader(lbBody))
	if err != nil {
		t.Fatalf("POST /api/lbfgs/minimize failed: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/lbfgs/minimize, got %d", resp2.StatusCode)
	}
	var lbRes lbfgs.MinimizeResult
	if err := json.NewDecoder(resp2.Body).Decode(&lbRes); err != nil {
		t.Fatalf("decode lbfgs result failed: %v", err)
	}
	if !lbRes.Converged || !lbRes.SecantCurvatureVerified || !lbRes.StrongWolfeVerified || !lbRes.KKTStationarityVerified || lbRes.FinalObjective > 1e-13 {
		t.Fatalf("unexpected lbfgs certificates: %+v", lbRes)
	}
	st2, err := http.Get(srv.URL + "/_rawgo/lbfgs/status")
	if err != nil || st2.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/lbfgs/status failed: err=%v status=%v", err, st2)
	}
	_ = st2.Body.Close()

	compLBFGS, err := opt.MinimizeChainedRosenbrockLBFGS(6, 8)
	if err != nil {
		t.Fatalf("opt.MinimizeChainedRosenbrockLBFGS failed: %v", err)
	}
	if !compLBFGS.StationarityVerified || math.Abs(compLBFGS.X[0]-1.0) > 1e-6 {
		t.Fatalf("opt companion mismatch: %+v", compLBFGS)
	}

	// 3. Track 3: DP Bit-Optimal LZSS & Variable-Width LZW (/api/lz77/compress & entropy companion)
	corpus := lz77.BuildStructuredLogCorpusBenchmark()
	lzBody, _ := json.Marshal(lz77.CompressRequest{
		Input:    corpus,
		Strategy: "optimal",
	})
	resp3, err := http.Post(srv.URL+"/api/lz77/compress", "application/json", bytes.NewReader(lzBody))
	if err != nil {
		t.Fatalf("POST /api/lz77/compress failed: %v", err)
	}
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/lz77/compress, got %d", resp3.StatusCode)
	}
	var lzRes lz77.CompressResult
	if err := json.NewDecoder(resp3.Body).Decode(&lzRes); err != nil {
		t.Fatalf("decode lz77 result failed: %v", err)
	}
	if !lzRes.WindowBoundsVerified || !lzRes.OptimalBeatsGreedyVerified || !lzRes.LZSSLosslessVerified || !lzRes.LZWLosslessVerified || lzRes.LZSSCompressionRatio >= 0.45 {
		t.Fatalf("unexpected lz77 result: %+v", lzRes)
	}
	st3, err := http.Get(srv.URL + "/_rawgo/lz77/status")
	if err != nil || st3.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/lz77/status failed: err=%v status=%v", err, st3)
	}
	_ = st3.Body.Close()

	compLZ, err := entropy.CompressLempelZivOptimalAndLZW([]byte(corpus))
	if err != nil {
		t.Fatalf("entropy.CompressLempelZivOptimalAndLZW failed: %v", err)
	}
	if !compLZ.LZSSLosslessVerified || !compLZ.LZWLosslessVerified || compLZ.OptimalLZSSBitCost != lzRes.OptimalBitCost {
		t.Fatalf("entropy companion mismatch: comp=%+v mvc=%+v", compLZ, lzRes)
	}

	// 4. Track 4: Chebyshev Pseudospectral Collocation & Clenshaw-Curtis (/api/chebyshev/solve & fem companion)
	chReq := chebyshev.BuildHelmholtzSpectralBenchmark()
	chBody, _ := json.Marshal(chReq)
	resp4, err := http.Post(srv.URL+"/api/chebyshev/solve", "application/json", bytes.NewReader(chBody))
	if err != nil {
		t.Fatalf("POST /api/chebyshev/solve failed: %v", err)
	}
	defer resp4.Body.Close()
	if resp4.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/chebyshev/solve, got %d", resp4.StatusCode)
	}
	var chRes chebyshev.SolveResult
	if err := json.NewDecoder(resp4.Body).Decode(&chRes); err != nil {
		t.Fatalf("decode chebyshev result failed: %v", err)
	}
	if !chRes.NullspaceZeroRowSumVerified || !chRes.QuadratureExactnessVerified || !chRes.BarycentricConsistencyVerified || !chRes.SpectralExponentialDecayVerified || chRes.FineDegreeErrorLInf > 1e-10 {
		t.Fatalf("unexpected chebyshev certificates: %+v", chRes)
	}
	st4, err := http.Get(srv.URL + "/_rawgo/chebyshev/status")
	if err != nil || st4.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/chebyshev/status failed: err=%v status=%v", err, st4)
	}
	_ = st4.Body.Close()

	compFEM, err := fem.SolveHelmholtzChebyshevSpectral2D(12, 1.0, 2.0)
	if err != nil {
		t.Fatalf("fem.SolveHelmholtzChebyshevSpectral2D failed: %v", err)
	}
	if !compFEM.SpectralAccuracyVerified || !compFEM.NullspaceZeroRowSumVerified {
		t.Fatalf("fem companion mismatch: %+v", compFEM)
	}
}
