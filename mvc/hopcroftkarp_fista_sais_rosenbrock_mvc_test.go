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

	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/csa"
	"github.com/ericsonweah/rawgo/primitives/fista"
	"github.com/ericsonweah/rawgo/primitives/hopcroftkarp"
	"github.com/ericsonweah/rawgo/primitives/matching"
	"github.com/ericsonweah/rawgo/primitives/ode"
	"github.com/ericsonweah/rawgo/primitives/opt"
	"github.com/ericsonweah/rawgo/primitives/rosenbrock"
	"github.com/ericsonweah/rawgo/primitives/sais"
)

func TestMVCHopcroftKarpDMFISTASAISAndRosenbrockRODAS4EndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-244-Primitives-E2E")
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

	if app.HopcroftKarp == nil || app.FISTA == nil || app.SAIS == nil || app.Rosenbrock == nil {
		t.Fatalf("expected HopcroftKarp, FISTA, SAIS, and Rosenbrock managers to be initialized on mvc.App")
	}
	if got := len(IntegratedPrimitives()); got < 244 {
		t.Fatalf("expected at least 244 IntegratedPrimitives(), got %d", got)
	}

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	// 1. Track 1: Hopcroft-Karp O(E*sqrt(V)) + Dulmage-Mendelsohn + Hall Deficiency (/api/hopcroftkarp/solve & matching companion)
	hkReq := hopcroftkarp.BuildSparseDAEBlockTriangularBenchmark()
	hkBody, _ := json.Marshal(hkReq)
	resp1, err := http.Post(srv.URL+"/api/hopcroftkarp/solve", "application/json", bytes.NewReader(hkBody))
	if err != nil {
		t.Fatalf("POST /api/hopcroftkarp/solve failed: %v", err)
	}
	defer resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/hopcroftkarp/solve, got %d", resp1.StatusCode)
	}
	var hkRes hopcroftkarp.MatchingResult
	if err := json.NewDecoder(resp1.Body).Decode(&hkRes); err != nil {
		t.Fatalf("decode hopcroftkarp result failed: %v", err)
	}
	if hkRes.Cardinality != 8 || len(hkRes.DulmageMendelsohn.FineSquareBlocks) != 3 ||
		!hkRes.ValidDisjointMatchingVerified || !hkRes.StrictlyIncreasingPhaseLengthsVerified ||
		!hkRes.KonigStrongDualityVerified || !hkRes.HallDeficiencyCertificateVerified || !hkRes.DMBlockUpperTriangularVerified {
		t.Fatalf("unexpected hopcroftkarp certificates: %+v", hkRes)
	}
	st1, err := http.Get(srv.URL + "/_rawgo/hopcroftkarp/status")
	if err != nil || st1.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/hopcroftkarp/status failed: err=%v status=%v", err, st1)
	}
	_ = st1.Body.Close()

	mEdges := make([]matching.Edge, len(hkReq.Edges))
	for i, e := range hkReq.Edges {
		mEdges[i] = matching.Edge{U: e.U, V: e.V}
	}
	compHK, err := matching.DecomposeDulmageMendelsohnAndHall(hkReq.LeftSize, hkReq.RightSize, mEdges)
	if err != nil {
		t.Fatalf("matching.DecomposeDulmageMendelsohnAndHall failed: %v", err)
	}
	if compHK.Cardinality != 8 || len(compHK.FineSquareBlocks) != 3 || !compHK.KonigDualityVerified || !compHK.BlockUpperTriangularVerified {
		t.Fatalf("matching Dulmage-Mendelsohn companion mismatch: %+v", compHK)
	}

	// 2. Track 2: Beck-Teboulle FISTA O(1/k^2) + O'Donoghue-Candes Restart (/api/fista/solve & opt companion)
	fiReq := fista.BuildCorrelatedLassoFISTABenchmark()
	fiBody, _ := json.Marshal(fiReq)
	resp2, err := http.Post(srv.URL+"/api/fista/solve", "application/json", bytes.NewReader(fiBody))
	if err != nil {
		t.Fatalf("POST /api/fista/solve failed: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/fista/solve, got %d", resp2.StatusCode)
	}
	var fiRes fista.SolveResult
	if err := json.NewDecoder(resp2.Body).Decode(&fiRes); err != nil {
		t.Fatalf("decode fista result failed: %v", err)
	}
	if !fiRes.QuadraticMajorantVerified || !fiRes.ProximalGradientMappingVerified ||
		!fiRes.SubdifferentialKKTVerified || !fiRes.AccelerationOverISTAVerified {
		t.Fatalf("unexpected fista certificates: %+v", fiRes)
	}
	st2, err := http.Get(srv.URL + "/_rawgo/fista/status")
	if err != nil || st2.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/fista/status failed: err=%v status=%v", err, st2)
	}
	_ = st2.Body.Close()

	compFI, err := opt.SolveCompositeFISTA(fiReq.Matrix, fiReq.Target, fiReq.Lambda, fiReq.MaxIterations, fiReq.Tolerance)
	if err != nil {
		t.Fatalf("opt.SolveCompositeFISTA failed: %v", err)
	}
	if !compFI.QuadraticMajorantVerified || !compFI.SubdifferentialKKTVerified || math.Abs(compFI.FinalObjective-fiRes.FinalObjective) > 1e-8 {
		t.Fatalf("opt FISTA companion mismatch: comp=%+v mvc=%+v", compFI, fiRes)
	}

	// 3. Track 3: Nong-Zhang-Chan O(N) SA-IS Induced Sorting + Kasai LCP + RMQ LCE (/api/sais/index & csa companion)
	saReq := sais.BuildRepetitiveGenomicSAISBenchmark()
	saBody, _ := json.Marshal(saReq)
	resp3, err := http.Post(srv.URL+"/api/sais/index", "application/json", bytes.NewReader(saBody))
	if err != nil {
		t.Fatalf("POST /api/sais/index failed: %v", err)
	}
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/sais/index, got %d", resp3.StatusCode)
	}
	var saRes sais.IndexResult
	if err := json.NewDecoder(resp3.Body).Decode(&saRes); err != nil {
		t.Fatalf("decode sais result failed: %v", err)
	}
	if saRes.RecursionDepth < 1 || !saRes.PermutationAndSentinelVerified || !saRes.StrictLexicographicAndLCPVerified ||
		!saRes.RMQLongestCommonExtensionVerified || !saRes.PatternSearchExactMatchVerified {
		t.Fatalf("unexpected sais certificates: %+v", saRes)
	}
	st3, err := http.Get(srv.URL + "/_rawgo/sais/status")
	if err != nil || st3.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/sais/status failed: err=%v status=%v", err, st3)
	}
	_ = st3.Body.Close()

	compCSA, compSARep := csa.BuildCSASAIS([]byte(saReq.Text), 4)
	if !compSARep.StrictLexicographicAndLCPVerified || compSARep.RecursionDepth < 1 || len(compCSA.SearchPattern([]byte("ACGTACGT"))) < 2 {
		t.Fatalf("csa SA-IS companion mismatch: %+v", compSARep)
	}

	// 4. Track 4: Hairer-Wanner Stiffly-Accurate 4th-Order L-Stable Rosenbrock RODAS4 (/api/rosenbrock/integrate & ode companion)
	rbReq := rosenbrock.BuildRobertsonRosenbrockDAEBenchmark()
	rbBody, _ := json.Marshal(rbReq)
	resp4, err := http.Post(srv.URL+"/api/rosenbrock/integrate", "application/json", bytes.NewReader(rbBody))
	if err != nil {
		t.Fatalf("POST /api/rosenbrock/integrate failed: %v", err)
	}
	defer resp4.Body.Close()
	if resp4.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/rosenbrock/integrate, got %d", resp4.StatusCode)
	}
	var rbRes rosenbrock.IntegrateResult
	if err := json.NewDecoder(resp4.Body).Decode(&rbRes); err != nil {
		t.Fatalf("decode rosenbrock result failed: %v", err)
	}
	if !rbRes.MassMatrixSingular || rbRes.NonlinearNewtonIterations != 0 || !rbRes.SingleLUPerStepVerified ||
		!rbRes.TableauOrderVerified || !rbRes.StabilityVerified || !rbRes.DAEOrAnalyticalTargetVerified {
		t.Fatalf("unexpected rosenbrock certificates: %+v", rbRes)
	}
	st4, err := http.Get(srv.URL + "/_rawgo/rosenbrock/status")
	if err != nil || st4.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/rosenbrock/status failed: err=%v status=%v", err, st4)
	}
	_ = st4.Body.Close()

	compRB, err := ode.IntegrateRosenbrockRODAS4(func(_ float64, y []float64) []float64 {
		r1 := 0.04 * y[0]
		r2 := 1e4 * y[1] * y[2]
		r3 := 3e7 * y[1] * y[1]
		return []float64{-r1 + r2, r1 - r2 - r3, y[0] + y[1] + y[2] - 1.0}
	}, 0.0, 100.0, []float64{1.0, 0.0, 0.0}, ode.RosenbrockOptions{
		MassMatrix: [][]float64{
			{1, 0, 0},
			{0, 1, 0},
			{0, 0, 0},
		},
		InitialStep: 1e-6,
		RelTol:      1e-7,
		AbsTol:      1e-10,
	})
	if err != nil {
		t.Fatalf("ode.IntegrateRosenbrockRODAS4 failed: %v", err)
	}
	lastY := compRB.Points[len(compRB.Points)-1].Y
	if !compRB.MassMatrixSingular || !compRB.SingleLUPerStepVerified || math.Abs((lastY[0]+lastY[1]+lastY[2])-1.0) > 1e-11 {
		t.Fatalf("ode Rosenbrock companion mismatch: %+v", compRB)
	}
}
