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

	"github.com/ericsonweah/rawgo/primitives/benders"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/etdrk4"
	"github.com/ericsonweah/rawgo/primitives/lobpcg"
	"github.com/ericsonweah/rawgo/primitives/ode"
	"github.com/ericsonweah/rawgo/primitives/repair"
	"github.com/ericsonweah/rawgo/primitives/solver"
	"github.com/ericsonweah/rawgo/primitives/spectral"
	"github.com/ericsonweah/rawgo/primitives/succinct"
)

func TestMVCBendersLOBPCGRePairSLGAndETDRK4EndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-260-Primitives-E2E")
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

	if app.Benders == nil || app.LOBPCG == nil || app.RePair == nil || app.ETDRK4 == nil {
		t.Fatalf("expected Benders, LOBPCG, RePair, and ETDRK4 managers initialized on mvc.App")
	}
	if got := len(IntegratedPrimitives()); got < 260 {
		t.Fatalf("expected at least 260 IntegratedPrimitives(), got %d", got)
	}

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	// 1. Track 1: Jacques F. Benders Decomposition (/api/benders/solve & solver.SolveTwoStageBenders companion)
	bendReq := benders.BuildStochasticCapacitatedFacilityBenchmark()
	bendBody, _ := json.Marshal(bendReq)
	resp1, err := http.Post(srv.URL+"/api/benders/solve", "application/json", bytes.NewReader(bendBody))
	if err != nil {
		t.Fatalf("POST /api/benders/solve failed: %v", err)
	}
	defer resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/benders/solve, got %d", resp1.StatusCode)
	}
	var bendRes benders.SolveResult
	if err := json.NewDecoder(resp1.Body).Decode(&bendRes); err != nil {
		t.Fatalf("decode benders result failed: %v", err)
	}
	if bendRes.FeasibilityCutsGenerated == 0 || bendRes.OptimalityCutsGenerated == 0 ||
		!bendRes.MonotoneLowerBoundsVerified || !bendRes.ZeroOptimalityGapVerified ||
		!bendRes.AllCutsValidAtOptimumVerified || !bendRes.MonolithicEquivalenceVerified {
		t.Fatalf("unexpected benders certificates: %+v", bendRes)
	}
	st1, err := http.Get(srv.URL + "/_rawgo/benders/status")
	if err != nil || st1.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/benders/status failed: err=%v status=%v", err, st1)
	}
	_ = st1.Body.Close()

	masterCons := make([]solver.LinearConstraint, 0, len(bendReq.MasterConstraints)+bendReq.NumMaster)
	for _, mc := range bendReq.MasterConstraints {
		op := solver.OpLE
		switch mc.Op {
		case benders.OpGE:
			op = solver.OpGE
		case benders.OpEQ:
			op = solver.OpEQ
		}
		masterCons = append(masterCons, solver.LinearConstraint{
			Coeffs: append([]float64(nil), mc.Coeffs...),
			Op:     op,
			RHS:    mc.RHS,
		})
	}
	for j, ub := range bendReq.MasterUpperBounds {
		if ub > 0 {
			row := make([]float64, bendReq.NumMaster)
			row[j] = 1.0
			masterCons = append(masterCons, solver.LinearConstraint{Coeffs: row, Op: solver.OpLE, RHS: ub})
		}
	}
	compScen := make([]solver.BendersScenario, len(bendReq.Scenarios))
	for s, sc := range bendReq.Scenarios {
		compScen[s] = solver.BendersScenario{
			Probability: sc.Probability,
			CostY:       sc.CostY,
			W:           sc.W,
			H:           sc.H,
			T:           sc.T,
		}
	}
	compBend, err := solver.SolveTwoStageBenders(solver.LPModel{
		NumVars:     bendReq.NumMaster,
		Objective:   bendReq.MasterCost,
		Maximize:    false,
		IntegerVars: bendReq.MasterIntegerVars,
		Constraints: masterCons,
	}, compScen, bendReq.CorePoint, 60)
	if err != nil {
		t.Fatalf("solver.SolveTwoStageBenders failed: %v", err)
	}
	if !compBend.MonotoneLowerBoundsVerified || !compBend.ZeroOptimalityGapVerified ||
		math.Abs(compBend.FinalUpperBound-bendRes.FinalUpperBound) > 1e-5 {
		t.Fatalf("solver Benders companion mismatch: comp=%+v standalone=%.6f", compBend, bendRes.FinalUpperBound)
	}

	// 2. Track 2: Andrew V. Knyazev LOBPCG Generalized Eigenvalue Solver (/api/lobpcg/solve & spectral companion)
	lobReq := lobpcg.Build1DFEMVibrationGeneralizedEigenBenchmark()
	lobBody, _ := json.Marshal(lobReq)
	resp2, err := http.Post(srv.URL+"/api/lobpcg/solve", "application/json", bytes.NewReader(lobBody))
	if err != nil {
		t.Fatalf("POST /api/lobpcg/solve failed: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/lobpcg/solve, got %d", resp2.StatusCode)
	}
	var lobRes lobpcg.SolveResult
	if err := json.NewDecoder(resp2.Body).Decode(&lobRes); err != nil {
		t.Fatalf("decode lobpcg result failed: %v", err)
	}
	if !lobRes.MonotoneRitzTraceVerified || !lobRes.BOrthogonalityVerified ||
		!lobRes.ResidualConvergenceVerified || !lobRes.PreconditionedFasterVerified ||
		!lobRes.DenseGeneralizedOracleVerified {
		t.Fatalf("unexpected lobpcg certificates: %+v", lobRes)
	}
	st2, err := http.Get(srv.URL + "/_rawgo/lobpcg/status")
	if err != nil || st2.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/lobpcg/status failed: err=%v status=%v", err, st2)
	}
	_ = st2.Body.Close()

	compLob, err := spectral.SolveGeneralizedLOBPCG(lobReq.MatrixA, lobReq.MatrixB, lobReq.NumEigenpairs, 1e-9, 180)
	if err != nil {
		t.Fatalf("spectral.SolveGeneralizedLOBPCG failed: %v", err)
	}
	if !compLob.BOrthogonalityVerified || !compLob.ResidualConvergenceVerified ||
		math.Abs(compLob.Eigenvalues[0]-lobRes.Eigenvalues[0]) > 1e-6 {
		t.Fatalf("spectral LOBPCG companion mismatch: comp=%+v standalone=%v", compLob, lobRes.Eigenvalues)
	}

	// 3. Track 3: Larsson-Moffat Re-Pair Straight-Line Grammar (/api/repair/analyze & succinct companion)
	repReq := repair.BuildFibonacciAndThueMorseGrammarBenchmark()
	repBody, _ := json.Marshal(repReq)
	resp3, err := http.Post(srv.URL+"/api/repair/analyze", "application/json", bytes.NewReader(repBody))
	if err != nil {
		t.Fatalf("POST /api/repair/analyze failed: %v", err)
	}
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/repair/analyze, got %d", resp3.StatusCode)
	}
	var repRes repair.AnalyzeResult
	if err := json.NewDecoder(resp3.Body).Decode(&repRes); err != nil {
		t.Fatalf("decode repair result failed: %v", err)
	}
	if !repRes.LosslessRoundTripVerified || !repRes.AcyclicSLGTopologicalVerified ||
		!repRes.DigramUniquenessVerified || !repRes.RandomAccessSlicesExactVerified ||
		!repRes.GrammarPatternCountVerified || repRes.CompressionRatio < 6.0 {
		t.Fatalf("unexpected repair certificates: %+v", repRes)
	}
	st3, err := http.Get(srv.URL + "/_rawgo/repair/status")
	if err != nil || st3.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/repair/status failed: err=%v status=%v", err, st3)
	}
	_ = st3.Body.Close()

	slg, err := succinct.BuildRePairGrammar(repReq.Text)
	if err != nil {
		t.Fatalf("succinct.BuildRePairGrammar failed: %v", err)
	}
	subSlice, err := slg.ExtractSubstring(repReq.Slices[0].Offset, repReq.Slices[0].Length)
	if err != nil || subSlice != repRes.ExtractedSlices[0] || !slg.DigramUniquenessVerified {
		t.Fatalf("succinct Re-Pair SLG companion mismatch: slice=%q want=%q err=%v", subSlice, repRes.ExtractedSlices[0], err)
	}

	// 4. Track 4: Cox-Matthews & Kassam-Trefethen ETDRK4 (/api/etdrk4/integrate & ode.IntegrateETDRK4Diagonal companion)
	etdReq := etdrk4.BuildManufacturedFourthOrderBiharmonicBenchmark()
	etdBody, _ := json.Marshal(etdReq)
	resp4, err := http.Post(srv.URL+"/api/etdrk4/integrate", "application/json", bytes.NewReader(etdBody))
	if err != nil {
		t.Fatalf("POST /api/etdrk4/integrate failed: %v", err)
	}
	defer resp4.Body.Close()
	if resp4.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/etdrk4/integrate, got %d", resp4.StatusCode)
	}
	var etdRes etdrk4.IntegrateResult
	if err := json.NewDecoder(resp4.Body).Decode(&etdRes); err != nil {
		t.Fatalf("decode etdrk4 result failed: %v", err)
	}
	if !etdRes.CancellationFreeContourOK || !etdRes.FourthOrderConvergenceVerified ||
		!etdRes.ZeroMatrixFactorizationsOK || !etdRes.StiffSuperCFLSteppingVerified {
		t.Fatalf("unexpected etdrk4 certificates: %+v", etdRes)
	}
	st4, err := http.Get(srv.URL + "/_rawgo/etdrk4/status")
	if err != nil || st4.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/etdrk4/status failed: err=%v status=%v", err, st4)
	}
	_ = st4.Body.Close()

	diag := []float64{0.0, -1e-9, -15.0, -1500.0}
	y0 := []float64{0.5, 0.5, 0.5, 0.5}
	compETD, err := ode.IntegrateETDRK4Diagonal(diag, func(_ float64, y []float64) []float64 {
		out := make([]float64, len(y))
		for i, v := range y {
			out[i] = -0.25 * v * v * v
		}
		return out
	}, 0.0, 0.5, y0, ode.ETDRK4Options{Steps: 20})
	if err != nil {
		t.Fatalf("ode.IntegrateETDRK4Diagonal failed: %v", err)
	}
	if !compETD.CancellationFreeContourOK || !compETD.ZeroMatrixFactorizationsOK || compETD.StepToExplicitRK4CFLRatio < 10.0 {
		t.Fatalf("ode ETDRK4 companion mismatch: %+v", compETD)
	}
}
