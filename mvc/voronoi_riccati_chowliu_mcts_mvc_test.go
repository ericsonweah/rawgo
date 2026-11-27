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

	"github.com/ericsonweah/rawgo/primitives/chowliu"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/control"
	"github.com/ericsonweah/rawgo/primitives/delaunay"
	"github.com/ericsonweah/rawgo/primitives/gametheory"
	"github.com/ericsonweah/rawgo/primitives/mcts"
	"github.com/ericsonweah/rawgo/primitives/pgm"
	"github.com/ericsonweah/rawgo/primitives/riccati"
	"github.com/ericsonweah/rawgo/primitives/voronoi"
)

func TestMVCVoronoiCVTRiccatiLQRChowLiuTreeAndMCTSUCTEndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-Voronoi-Riccati-ChowLiu-MCTS-E2E")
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

	if app.Voronoi == nil || app.Riccati == nil || app.ChowLiu == nil || app.MCTS == nil {
		t.Fatalf("expected Voronoi, Riccati, ChowLiu, and MCTS managers to be initialized on mvc.App")
	}
	if got := len(IntegratedPrimitives()); got < 240 {
		t.Fatalf("expected at least 240 IntegratedPrimitives(), got %d", got)
	}

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	// 1. Track 1: Voronoi Diagram, Lloyd CVT & Sibson C^1 Natural-Neighbor (/api/voronoi/tessellate & delaunay companion)
	vReq := voronoi.BuildLloydCVTAndSibsonBenchmark()
	vBody, _ := json.Marshal(vReq)
	resp1, err := http.Post(srv.URL+"/api/voronoi/tessellate", "application/json", bytes.NewReader(vBody))
	if err != nil {
		t.Fatalf("POST /api/voronoi/tessellate failed: %v", err)
	}
	defer resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/voronoi/tessellate, got %d", resp1.StatusCode)
	}
	var vRes voronoi.TessellateResult
	if err := json.NewDecoder(resp1.Body).Decode(&vRes); err != nil {
		t.Fatalf("decode voronoi result failed: %v", err)
	}
	if !vRes.PartitionAreaConservationVerified || !vRes.ConvexCellsVerified || !vRes.DelaunayDualSymmetryVerified ||
		!vRes.CircumcenterEquidistanceVerified || !vRes.LloydMonotonicEnergyDescentVerified || vRes.Sibson == nil || !vRes.Sibson.SibsonLinearReproductionOK {
		t.Fatalf("unexpected voronoi certificates: %+v", vRes)
	}
	st1, err := http.Get(srv.URL + "/_rawgo/voronoi/status")
	if err != nil || st1.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/voronoi/status failed: err=%v status=%v", err, st1)
	}
	_ = st1.Body.Close()

	dSites := make([]delaunay.Point2D, len(vReq.Sites))
	for i, s := range vReq.Sites {
		dSites[i] = delaunay.Point2D{X: s.X, Y: s.Y}
	}
	compCVT, err := delaunay.ComputeCentroidalVoronoiTessellation(
		dSites, vReq.Domain.XMin, vReq.Domain.XMax, vReq.Domain.YMin, vReq.Domain.YMax, vReq.LloydIterations,
	)
	if err != nil {
		t.Fatalf("delaunay.ComputeCentroidalVoronoiTessellation failed: %v", err)
	}
	if !compCVT.PartitionAreaConservationVerified || !compCVT.LloydMonotonicEnergyDescentVerified ||
		math.Abs(compCVT.FinalGershoEnergy-vRes.FinalGershoEnergy) > 1e-10 {
		t.Fatalf("delaunay CVT companion mismatch: comp=%+v mvc=%+v", compCVT, vRes)
	}

	// 2. Track 2: Continuous CARE & Discrete DARE Algebraic Riccati Equations (/api/riccati/solve & control companion)
	rReq := riccati.BuildInvertedPendulumCAREBenchmark()
	rBody, _ := json.Marshal(rReq)
	resp2, err := http.Post(srv.URL+"/api/riccati/solve", "application/json", bytes.NewReader(rBody))
	if err != nil {
		t.Fatalf("POST /api/riccati/solve failed: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/riccati/solve, got %d", resp2.StatusCode)
	}
	var rRes riccati.SolveResult
	if err := json.NewDecoder(resp2.Body).Decode(&rRes); err != nil {
		t.Fatalf("decode riccati result failed: %v", err)
	}
	if !rRes.SymmetricPSDVerified || !rRes.RiccatiResidualVerified || !rRes.ClosedLoopStabilityVerified || !rRes.BellmanCostIdentityVerified {
		t.Fatalf("unexpected riccati certificates: %+v", rRes)
	}
	st2, err := http.Get(srv.URL + "/_rawgo/riccati/status")
	if err != nil || st2.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/riccati/status failed: err=%v status=%v", err, st2)
	}
	_ = st2.Body.Close()

	compCARE, err := control.SolveInfiniteHorizonLQRCARE(rReq.A, rReq.B, rReq.Q, rReq.R)
	if err != nil {
		t.Fatalf("control.SolveInfiniteHorizonLQRCARE failed: %v", err)
	}
	if !compCARE.RiccatiResidualVerified || !compCARE.ClosedLoopHurwitzVerified ||
		math.Abs(compCARE.OptimalGainK[0][0]-rRes.OptimalGainK[0][0]) > 1e-8 {
		t.Fatalf("control CARE companion mismatch: comp=%+v mvc=%+v", compCARE, rRes)
	}

	// 3. Track 3: Chow-Liu Maximum-Weight Mutual-Information Tree & Pearl BP (/api/chowliu/learn & pgm companion)
	clReq := chowliu.BuildClinicalDiagnosticTreeBenchmark()
	clBody, _ := json.Marshal(clReq)
	resp3, err := http.Post(srv.URL+"/api/chowliu/learn", "application/json", bytes.NewReader(clBody))
	if err != nil {
		t.Fatalf("POST /api/chowliu/learn failed: %v", err)
	}
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/chowliu/learn, got %d", resp3.StatusCode)
	}
	var clRes chowliu.LearnResult
	if err := json.NewDecoder(resp3.Body).Decode(&clRes); err != nil {
		t.Fatalf("decode chowliu result failed: %v", err)
	}
	if !clRes.MutualInfoNonNegativeVerified || !clRes.SpanningTreeAcyclicConnectedVerified ||
		!clRes.ChowLiuKLDecompositionVerified || !clRes.GlobalMinKLCayleyTreeVerified || !clRes.ExactPearlBeliefPropagationVerified {
		t.Fatalf("unexpected chowliu certificates: %+v", clRes)
	}
	st3, err := http.Get(srv.URL + "/_rawgo/chowliu/status")
	if err != nil || st3.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/chowliu/status failed: err=%v status=%v", err, st3)
	}
	_ = st3.Body.Close()

	compCL, err := pgm.LearnChowLiuTreeAndInfer(clReq.Variables, clReq.Cardinalities, clReq.Samples, clReq.LaplaceAlpha, clReq.Evidence)
	if err != nil {
		t.Fatalf("pgm.LearnChowLiuTreeAndInfer failed: %v", err)
	}
	if !compCL.ChowLiuKLDecompositionVerified || !compCL.VariableEliminationVerified ||
		math.Abs(compCL.KLDivergenceNats-clRes.DirectKLDivergenceNats) > 1e-10 {
		t.Fatalf("pgm Chow-Liu companion mismatch: comp=%+v mvc=%+v", compCL, clRes)
	}

	// 4. Track 4: Kocsis-Szepesvari UCT / PUCT / MC-RAVE Monte Carlo Tree Search (/api/mcts/search & gametheory companion)
	mReq := mcts.BuildTacticalForkMCTSBenchmark()
	mBody, _ := json.Marshal(mReq)
	resp4, err := http.Post(srv.URL+"/api/mcts/search", "application/json", bytes.NewReader(mBody))
	if err != nil {
		t.Fatalf("POST /api/mcts/search failed: %v", err)
	}
	defer resp4.Body.Close()
	if resp4.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/mcts/search, got %d", resp4.StatusCode)
	}
	var mRes mcts.SearchResult
	if err := json.NewDecoder(resp4.Body).Decode(&mRes); err != nil {
		t.Fatalf("decode mcts result failed: %v", err)
	}
	if !mRes.VisitConservationVerified || !mRes.ValueBoundsVerified || !mRes.MinimaxOptimalMoveVerified {
		t.Fatalf("unexpected mcts certificates: %+v", mRes)
	}
	st4, err := http.Get(srv.URL + "/_rawgo/mcts/status")
	if err != nil || st4.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/mcts/status failed: err=%v status=%v", err, st4)
	}
	_ = st4.Body.Close()

	compMCTS, err := gametheory.SearchZeroSumGameMCTSUCT([]int{1, 2, 4}, 3000, 42)
	if err != nil {
		t.Fatalf("gametheory.SearchZeroSumGameMCTSUCT failed: %v", err)
	}
	if !compMCTS.VisitConservationVerified || !compMCTS.SpragueGrundyMatchVerified || compMCTS.BestAction != 201 {
		t.Fatalf("gametheory MCTS companion mismatch: %+v", compMCTS)
	}
}
