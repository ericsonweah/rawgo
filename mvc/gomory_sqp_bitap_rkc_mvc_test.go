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
	"github.com/ericsonweah/rawgo/primitives/bitap"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/gomory"
	"github.com/ericsonweah/rawgo/primitives/ode"
	"github.com/ericsonweah/rawgo/primitives/opt"
	"github.com/ericsonweah/rawgo/primitives/rkc"
	"github.com/ericsonweah/rawgo/primitives/solver"
	"github.com/ericsonweah/rawgo/primitives/sqp"
)

func TestMVCGomoryCutsSQPBitapMyersAndRKC2EndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-256-Primitives-E2E")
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

	if app.Gomory == nil || app.SQP == nil || app.Bitap == nil || app.RKC == nil {
		t.Fatalf("expected Gomory, SQP, Bitap, and RKC managers initialized on mvc.App")
	}
	if got := len(IntegratedPrimitives()); got < 256 {
		t.Fatalf("expected at least 256 IntegratedPrimitives(), got %d", got)
	}

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	// 1. Track 1: Ralph E. Gomory GMI Cutting-Plane & Dual-Simplex Branch-and-Cut (/api/gomory/solve & solver companion)
	gomReq := gomory.BuildChvatalGomoryPolytopeBenchmark()
	gomBody, _ := json.Marshal(gomReq)
	resp1, err := http.Post(srv.URL+"/api/gomory/solve", "application/json", bytes.NewReader(gomBody))
	if err != nil {
		t.Fatalf("POST /api/gomory/solve failed: %v", err)
	}
	defer resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/gomory/solve, got %d", resp1.StatusCode)
	}
	var gomRes gomory.SolveResult
	if err := json.NewDecoder(resp1.Body).Decode(&gomRes); err != nil {
		t.Fatalf("decode gomory result failed: %v", err)
	}
	if !gomRes.SolvedPurelyByRootCuts || gomRes.TotalCutsGenerated == 0 ||
		!gomRes.LPBoundTightenedVerified || !gomRes.DualSimplexMonotoneBoundVerified ||
		!gomRes.AllCutsValidForOptimumVerified || !gomRes.GlobalIntegerOptimumVerified {
		t.Fatalf("unexpected gomory certificates: %+v", gomRes)
	}
	st1, err := http.Get(srv.URL + "/_rawgo/gomory/status")
	if err != nil || st1.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/gomory/status failed: err=%v status=%v", err, st1)
	}
	_ = st1.Body.Close()

	sCons := make([]solver.LinearConstraint, 0, len(gomReq.Constraints)+gomReq.NumVars)
	for _, c := range gomReq.Constraints {
		op := solver.OpLE
		switch c.Op {
		case gomory.OpGE:
			op = solver.OpGE
		case gomory.OpEQ:
			op = solver.OpEQ
		}
		sCons = append(sCons, solver.LinearConstraint{
			Coeffs: append([]float64(nil), c.Coeffs...),
			Op:     op,
			RHS:    c.RHS,
		})
	}
	for j, ub := range gomReq.UpperBounds {
		if ub > 0 {
			row := make([]float64, gomReq.NumVars)
			row[j] = 1.0
			sCons = append(sCons, solver.LinearConstraint{Coeffs: row, Op: solver.OpLE, RHS: ub})
		}
	}
	compGom, err := solver.SolveGomoryBranchAndCut(solver.LPModel{
		NumVars:     gomReq.NumVars,
		Objective:   gomReq.Objective,
		Maximize:    gomReq.Maximize,
		IntegerVars: gomReq.IntegerVars,
		Constraints: sCons,
	}, 25)
	if err != nil {
		t.Fatalf("solver.SolveGomoryBranchAndCut failed: %v", err)
	}
	if math.Abs(compGom.ObjectiveValue-gomRes.OptimalIntegerObjective) > 1e-6 ||
		!compGom.LPBoundTightenedVerified || !compGom.DualSimplexMonotoneBoundVerified {
		t.Fatalf("solver Gomory companion mismatch: comp=%+v mvc=%+v", compGom, gomRes)
	}

	// 2. Track 2: Sequential Quadratic Programming SQP (/api/sqp/optimize & opt companion)
	sqpReq := sqp.BuildHockSchittkowski71Benchmark()
	sqpBody, _ := json.Marshal(sqpReq)
	resp2, err := http.Post(srv.URL+"/api/sqp/optimize", "application/json", bytes.NewReader(sqpBody))
	if err != nil {
		t.Fatalf("POST /api/sqp/optimize failed: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/sqp/optimize, got %d", resp2.StatusCode)
	}
	var sqpRes sqp.OptimizeResult
	if err := json.NewDecoder(resp2.Body).Decode(&sqpRes); err != nil {
		t.Fatalf("decode sqp result failed: %v", err)
	}
	if !sqpRes.HessianSPDVerified || !sqpRes.PrimalDualFeasibleVerified ||
		!sqpRes.ComplementarySlacknessVerified || !sqpRes.KKTStationarityVerified || !sqpRes.LICQVerified ||
		math.Abs(sqpRes.FinalObjective-17.014017289) > 1e-5 {
		t.Fatalf("unexpected sqp HS71 certificates: %+v", sqpRes)
	}
	st2, err := http.Get(srv.URL + "/_rawgo/sqp/status")
	if err != nil || st2.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/sqp/status failed: err=%v status=%v", err, st2)
	}
	_ = st2.Body.Close()

	compSQP, err := opt.MinimizeConstrainedSQP(
		func(x []float64) float64 {
			d0 := 1.0 - x[0]
			d1 := x[1] - x[0]*x[0]
			return d0*d0 + 100.0*d1*d1
		},
		func(x []float64) []float64 {
			return []float64{x[0]*x[0] + x[1]*x[1] - 2.0}
		},
		func(x []float64) []float64 {
			return []float64{x[0] - 2.0*x[1] + 0.5}
		},
		[]float64{0.4, 1.4},
		1e-8,
		90,
	)
	if err != nil {
		t.Fatalf("opt.MinimizeConstrainedSQP failed: %v", err)
	}
	if !compSQP.PrimalDualFeasibleVerified || !compSQP.KKTStationarityVerified || compSQP.FinalObjective > 1e-10 {
		t.Fatalf("opt SQP companion mismatch: %+v", compSQP)
	}

	// 3. Track 3: Wu-Manber Shift-And k-Edit & Gene Myers Bit-Vector Levenshtein (/api/bitap/search & automata companion)
	bitReq := bitap.BuildCRISPROffTargetGuideBitapBenchmark()
	bitBody, _ := json.Marshal(bitReq)
	resp3, err := http.Post(srv.URL+"/api/bitap/search", "application/json", bytes.NewReader(bitBody))
	if err != nil {
		t.Fatalf("POST /api/bitap/search failed: %v", err)
	}
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/bitap/search, got %d", resp3.StatusCode)
	}
	var bitRes bitap.SearchResult
	if err := json.NewDecoder(resp3.Body).Decode(&bitRes); err != nil {
		t.Fatalf("decode bitap result failed: %v", err)
	}
	if len(bitRes.Hits) < 2 || !bitRes.BitapMatchesMyersVerified ||
		!bitRes.WagnerFischerExactVerified || !bitRes.OptimalAlignmentReconstructedVerified {
		t.Fatalf("unexpected bitap certificates: %+v", bitRes)
	}
	st3, err := http.Get(srv.URL + "/_rawgo/bitap/status")
	if err != nil || st3.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/bitap/status failed: err=%v status=%v", err, st3)
	}
	_ = st3.Body.Close()

	compBit := automata.SearchApproximateBitapAndMyers(bitReq.Text, bitReq.Pattern, bitReq.MaxDistance)
	if !compBit.BitapMatchesMyersVerified || compBit.GlobalEditDistance != bitRes.GlobalEditDistance ||
		len(compBit.EndOffsets) != len(bitRes.Hits) {
		t.Fatalf("automata Bitap/Myers companion mismatch: comp=%+v mvc=%+v", compBit, bitRes)
	}

	// 4. Track 4: Sommeijer-Shampine-Verwer RKC2 Damped Chebyshev Explicit Stabilized RK (/api/rkc/integrate & ode companion)
	rkcReq := rkc.Build2DAnisotropicHeatDiffusionRKCBenchmark()
	rkcBody, _ := json.Marshal(rkcReq)
	resp4, err := http.Post(srv.URL+"/api/rkc/integrate", "application/json", bytes.NewReader(rkcBody))
	if err != nil {
		t.Fatalf("POST /api/rkc/integrate failed: %v", err)
	}
	defer resp4.Body.Close()
	if resp4.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/rkc/integrate, got %d", resp4.StatusCode)
	}
	var rkcRes rkc.IntegrateResult
	if err := json.NewDecoder(resp4.Body).Decode(&rkcRes); err != nil {
		t.Fatalf("decode rkc result failed: %v", err)
	}
	if rkcRes.Dimension != 256 || rkcRes.MatrixFactorizations != 0 ||
		!rkcRes.ZeroMatrixFactorizationsVerified || !rkcRes.ChebyshevOrderAndDampingVerified ||
		!rkcRes.SuperEulerStepAmplificationVerified || !rkcRes.TargetAccuracyVerified ||
		rkcRes.MeanStepToEulerCFLRatio < 3.0 {
		t.Fatalf("unexpected rkc certificates: %+v", rkcRes)
	}
	st4, err := http.Get(srv.URL + "/_rawgo/rkc/status")
	if err != nil || st4.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/rkc/status failed: err=%v status=%v", err, st4)
	}
	_ = st4.Body.Close()

	const nHeat = 64
	dx := 2.0 * math.Pi / float64(nHeat)
	cDiff := 0.8 / (dx * dx)
	y0 := make([]float64, nHeat)
	for j := 0; j < nHeat; j++ {
		y0[j] = 1.0 + math.Sin(float64(j)*dx)
	}
	compRKC, err := ode.IntegrateRKC2(
		func(_ float64, u []float64) []float64 {
			out := make([]float64, nHeat)
			for j := 0; j < nHeat; j++ {
				out[j] = cDiff * (u[(j+1)%nHeat] - 2.0*u[j] + u[(j-1+nHeat)%nHeat])
			}
			return out
		},
		0.0,
		0.5,
		y0,
		ode.RKCOptions{InitialStep: 0.05, RelTol: 1e-5, AbsTol: 1e-7},
	)
	if err != nil {
		t.Fatalf("ode.IntegrateRKC2 failed: %v", err)
	}
	if !compRKC.ZeroMatrixFactorizationsVerified || !compRKC.ChebyshevOrderAndDampingVerified ||
		compRKC.MeanStepToEulerCFLRatio < 3.0 {
		t.Fatalf("ode RKC2 companion mismatch: %+v", compRKC)
	}
}
