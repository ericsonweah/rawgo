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

	"github.com/ericsonweah/rawgo/primitives/automata"
	"github.com/ericsonweah/rawgo/primitives/cmaes"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/dirk"
	"github.com/ericsonweah/rawgo/primitives/graph"
	"github.com/ericsonweah/rawgo/primitives/manacher"
	"github.com/ericsonweah/rawgo/primitives/ode"
	"github.com/ericsonweah/rawgo/primitives/opt"
	"github.com/ericsonweah/rawgo/primitives/yen"
)

func TestMVCYenKShortestCMAESManacherEertreeAndDIRKSDIRKEndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-248-Primitives-E2E")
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

	if app.Yen == nil || app.CMAES == nil || app.Manacher == nil || app.DIRK == nil {
		t.Fatalf("expected Yen, CMAES, Manacher, and DIRK managers to be initialized on mvc.App")
	}
	if got := len(IntegratedPrimitives()); got < 248 {
		t.Fatalf("expected at least 248 IntegratedPrimitives(), got %d", got)
	}

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	// 1. Track 1: Jin Y. Yen Loop-Free K-Shortest Simple Paths & Eppstein Walks (/api/yen/solve & graph companion)
	yenReq := yen.BuildOpticalMeshKShortestBenchmark()
	yenBody, _ := json.Marshal(yenReq)
	resp1, err := http.Post(srv.URL+"/api/yen/solve", "application/json", bytes.NewReader(yenBody))
	if err != nil {
		t.Fatalf("POST /api/yen/solve failed: %v", err)
	}
	defer resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/yen/solve, got %d", resp1.StatusCode)
	}
	var yenRes yen.KShortestResult
	if err := json.NewDecoder(resp1.Body).Decode(&yenRes); err != nil {
		t.Fatalf("decode yen result failed: %v", err)
	}
	if len(yenRes.SimplePaths) != 6 || len(yenRes.WalkPaths) != 6 || yenRes.WalkStrictlyBeatsSimpleAt == 0 ||
		!yenRes.LoopFreeSimpleVerified || !yenRes.MonotoneCostVerified || !yenRes.SidetrackTelescopingVerified || !yenRes.ExhaustiveOracleVerified {
		t.Fatalf("unexpected yen certificates: %+v", yenRes)
	}
	st1, err := http.Get(srv.URL + "/_rawgo/yen/status")
	if err != nil || st1.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/yen/status failed: err=%v status=%v", err, st1)
	}
	_ = st1.Body.Close()

	gArcs := make([]graph.YenArc, len(yenReq.Arcs))
	for i, a := range yenReq.Arcs {
		gArcs[i] = graph.YenArc{ID: a.ID, From: a.From, To: a.To, Weight: a.Weight}
	}
	compYen, err := graph.ComputeYenKShortestSimplePaths(yenReq.NumVertices, yenReq.Source, yenReq.Sink, yenReq.K, gArcs)
	if err != nil {
		t.Fatalf("graph.ComputeYenKShortestSimplePaths failed: %v", err)
	}
	if len(compYen.Paths) != 6 || !compYen.LoopFreeSimpleVerified || !compYen.MonotoneCostsVerified ||
		math.Abs(compYen.Paths[5].Cost-yenRes.SimplePaths[5].Cost) > 1e-9 {
		t.Fatalf("graph Yen companion mismatch: comp=%+v mvc=%+v", compYen, yenRes)
	}

	// 2. Track 2: Nikolaus Hansen (mu/mu_W, lambda)-CMA-ES (/api/cmaes/minimize & opt companion)
	cmaReq := cmaes.BuildRotatedEllipsoidMetricBenchmark()
	cmaBody, _ := json.Marshal(cmaReq)
	resp2, err := http.Post(srv.URL+"/api/cmaes/minimize", "application/json", bytes.NewReader(cmaBody))
	if err != nil {
		t.Fatalf("POST /api/cmaes/minimize failed: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/cmaes/minimize, got %d", resp2.StatusCode)
	}
	var cmaRes cmaes.MinimizeResult
	if err := json.NewDecoder(resp2.Body).Decode(&cmaRes); err != nil {
		t.Fatalf("decode cmaes result failed: %v", err)
	}
	if cmaRes.BestFitness > 1e-9 || !cmaRes.WeightsNormalizedVerified || !cmaRes.CovarianceSPDVerified ||
		!cmaRes.MonotoneBestFitnessVerified || !cmaRes.InverseMetricAdaptedVerified {
		t.Fatalf("unexpected cmaes certificates: %+v", cmaRes)
	}
	st2, err := http.Get(srv.URL + "/_rawgo/cmaes/status")
	if err != nil || st2.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/cmaes/status failed: err=%v status=%v", err, st2)
	}
	_ = st2.Body.Close()

	compCMA, err := opt.MinimizeCMAES(func(x []float64) float64 {
		var s float64
		for i := 0; i < len(x)-1; i++ {
			t1 := x[i+1] - x[i]*x[i]
			t2 := 1.0 - x[i]
			s += 100.0*t1*t1 + t2*t2
		}
		return s
	}, []float64{-1.2, 1.0, -0.4}, 0.6, 550, 20261110)
	if err != nil {
		t.Fatalf("opt.MinimizeCMAES failed: %v", err)
	}
	if compCMA.BestFitness > 1e-8 || !compCMA.CovarianceSPDVerified || !compCMA.MonotoneBestFitnessVerified {
		t.Fatalf("opt CMA-ES companion mismatch: %+v", compCMA)
	}

	// 3. Track 3: Glenn K. Manacher O(N) + Rubinchik-Shur Eertree + Series-Link Partition (/api/manacher/analyze & automata companion)
	manReq := manacher.BuildCRISPRInvertedRepeatPalindromeBenchmark()
	manBody, _ := json.Marshal(manReq)
	resp3, err := http.Post(srv.URL+"/api/manacher/analyze", "application/json", bytes.NewReader(manBody))
	if err != nil {
		t.Fatalf("POST /api/manacher/analyze failed: %v", err)
	}
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/manacher/analyze, got %d", resp3.StatusCode)
	}
	var manRes manacher.AnalyzeResult
	if err := json.NewDecoder(resp3.Body).Decode(&manRes); err != nil {
		t.Fatalf("decode manacher result failed: %v", err)
	}
	if !manRes.CenterRadiiExactVerified || !manRes.EertreeMultiplicitySumVerified ||
		!manRes.RichnessBoundVerified || !manRes.MinPartitionExactVerified {
		t.Fatalf("unexpected manacher certificates: %+v", manRes)
	}
	st3, err := http.Get(srv.URL + "/_rawgo/manacher/status")
	if err != nil || st3.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/manacher/status failed: err=%v status=%v", err, st3)
	}
	_ = st3.Body.Close()

	compMan := automata.BuildPalindromicEertreeAndManacher(manReq.Text)
	if compMan.NumDistinctPalindromes != manRes.NumDistinctPalindromes ||
		compMan.TotalPalindromicOccurrences != manRes.TotalPalindromicOccurrences ||
		compMan.MinPartitionCount != manRes.MinPartitionCount ||
		!compMan.EertreeMultiplicitySumVerified || !compMan.MinPartitionExactVerified {
		t.Fatalf("automata Eertree companion mismatch: comp=%+v mvc=%+v", compMan, manRes)
	}

	// 4. Track 4: Hairer-Wanner SDIRK4(3) & Stage-Order-2 ESDIRK3(2) (/api/dirk/integrate & ode companion)
	dkReq := dirk.BuildRobertsonSDIRKDAEBenchmark()
	dkBody, _ := json.Marshal(dkReq)
	resp4, err := http.Post(srv.URL+"/api/dirk/integrate", "application/json", bytes.NewReader(dkBody))
	if err != nil {
		t.Fatalf("POST /api/dirk/integrate failed: %v", err)
	}
	defer resp4.Body.Close()
	if resp4.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/dirk/integrate, got %d", resp4.StatusCode)
	}
	var dkRes dirk.IntegrateResult
	if err := json.NewDecoder(resp4.Body).Decode(&dkRes); err != nil {
		t.Fatalf("decode dirk result failed: %v", err)
	}
	if !dkRes.MassMatrixSingular || !dkRes.TableauOrderVerified || !dkRes.LStabilityVerified ||
		!dkRes.SharedStageLUVerified || !dkRes.NonlinearStageResidualVerified || !dkRes.TargetAccuracyVerified {
		t.Fatalf("unexpected dirk certificates: %+v", dkRes)
	}
	st4, err := http.Get(srv.URL + "/_rawgo/dirk/status")
	if err != nil || st4.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/dirk/status failed: err=%v status=%v", err, st4)
	}
	_ = st4.Body.Close()

	compDK, err := ode.IntegrateSDIRK4(func(_ float64, y []float64) []float64 {
		return []float64{
			-0.04*y[0] + 1e4*y[1]*y[2],
			0.04*y[0] - 1e4*y[1]*y[2] - 3e7*y[1]*y[1],
			y[0] + y[1] + y[2] - 1.0,
		}
	}, 0.0, 100.0, []float64{1.0, 0.0, 0.0}, ode.SDIRKOptions{
		MassMatrix:  [][]float64{{1, 0, 0}, {0, 1, 0}, {0, 0, 0}},
		InitialStep: 1e-6,
		MaxStep:     20.0,
		RelTol:      1e-7,
		AbsTol:      1e-10,
	})
	if err != nil {
		t.Fatalf("ode.IntegrateSDIRK4 failed: %v", err)
	}
	lastY := compDK.Points[len(compDK.Points)-1].Y
	if !compDK.MassMatrixSingular || !compDK.SharedStageLUVerified || !compDK.NonlinearStageResidualVerified ||
		math.Abs((lastY[0]+lastY[1]+lastY[2])-1.0) > 1e-11 {
		t.Fatalf("ode SDIRK4 companion mismatch: %+v", compDK)
	}
}
