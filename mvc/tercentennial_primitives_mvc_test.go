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

	"github.com/ericsonweah/rawgo/primitives/bch"
	"github.com/ericsonweah/rawgo/primitives/bronkerbosch"
	"github.com/ericsonweah/rawgo/primitives/cdcl"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/control"
	"github.com/ericsonweah/rawgo/primitives/erasure"
	"github.com/ericsonweah/rawgo/primitives/fem"
	"github.com/ericsonweah/rawgo/primitives/fmm"
	"github.com/ericsonweah/rawgo/primitives/gaussquad"
	"github.com/ericsonweah/rawgo/primitives/gentzen"
	"github.com/ericsonweah/rawgo/primitives/graph"
	"github.com/ericsonweah/rawgo/primitives/ode"
	"github.com/ericsonweah/rawgo/primitives/opt"
	"github.com/ericsonweah/rawgo/primitives/parareal"
	"github.com/ericsonweah/rawgo/primitives/pdhg"
	"github.com/ericsonweah/rawgo/primitives/spatial"
	"github.com/ericsonweah/rawgo/primitives/sylvester"
)

func TestTercentennial300PrimitivesAndCompanionsMVCIntegration(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-Tercentennial-300-Primitives-E2E")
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

	if app.BronKerbosch == nil || app.PDHG == nil || app.BCH == nil || app.FMM == nil ||
		app.Sylvester == nil || app.Gentzen == nil || app.GaussQuad == nil || app.Parareal == nil {
		t.Fatalf("expected all 8 Tercentennial managers initialized on mvc.App")
	}

	prims := IntegratedPrimitives()
	if len(prims) < 300 {
		t.Fatalf("expected >= 300 IntegratedPrimitives() for the Tercentennial Milestone, got %d", len(prims))
	}
	seen := make(map[string]bool, len(prims))
	for _, p := range prims {
		seen[p.Name] = true
	}
	for _, want := range []string{"bronkerbosch", "pdhg", "bch", "fmm", "sylvester", "gentzen", "gaussquad", "parareal"} {
		if !seen[want] {
			t.Fatalf("expected %q in IntegratedPrimitives()", want)
		}
	}

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	postJSON := func(path string, reqBody any, dst any) {
		t.Helper()
		var raw []byte
		if reqBody != nil {
			var err error
			raw, err = json.Marshal(reqBody)
			if err != nil {
				t.Fatalf("marshal %s: %v", path, err)
			}
		}
		resp, err := http.Post(srv.URL+path, "application/json", bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("POST %s failed: %v", path, err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("POST %s unexpected status %d", path, resp.StatusCode)
		}
		if dst != nil {
			if err := json.NewDecoder(resp.Body).Decode(dst); err != nil {
				t.Fatalf("decode %s: %v", path, err)
			}
		}
	}
	checkStatus := func(path string) map[string]any {
		t.Helper()
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatalf("GET %s failed: %v", path, err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status %d", path, resp.StatusCode)
		}
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
		return out
	}

	// 1. #293 bronkerbosch + graph.EnumerateCliquesBronKerbosch
	mmReq := bronkerbosch.BuildMoonMoser3n3Benchmark()
	var bkRes bronkerbosch.SolveResult
	postJSON("/api/bronkerbosch/solve", mmReq, &bkRes)
	if bkRes.MaximalCliqueCount != 27 || !bkRes.AllCliquesCompleteVerified || !bkRes.AllCliquesMaximalVerified {
		t.Fatalf("unexpected bronkerbosch Moon-Moser result: %+v", bkRes)
	}
	pairs := make([][2]int, len(mmReq.Edges))
	for i, e := range mmReq.Edges {
		pairs[i] = [2]int{e.U, e.V}
	}
	gRep, err := graph.EnumerateCliquesBronKerbosch(mmReq.NumVertices, pairs, nil)
	if err != nil || gRep.MaximalCliqueCount != bkRes.MaximalCliqueCount || !gRep.DegeneracyBoundVerified {
		t.Fatalf("graph.EnumerateCliquesBronKerbosch companion mismatch: err=%v rep=%+v", err, gRep)
	}
	_ = checkStatus("/_rawgo/bronkerbosch/status")

	// 2. #294 pdhg + opt.SolveChambollePockPDHG
	rofReq := pdhg.Build2DRudinOsherFatemiTVBenchmark()
	var pdhgRes pdhg.SolveResult
	postJSON("/api/pdhg/solve", rofReq, &pdhgRes)
	if !pdhgRes.StepSizeStabilityVerified || !pdhgRes.PrimalDualGapVerified || !pdhgRes.KKTSaddlePointVerified {
		t.Fatalf("unexpected pdhg result: %+v", pdhgRes)
	}
	optRep, err := opt.SolveChambollePockPDHG(rofReq.Image2D, rofReq.Lambda, false, 600, 1e-6)
	if err != nil || !optRep.StepSizeStabilityVerified || !optRep.PrimalDualGapVerified {
		t.Fatalf("opt.SolveChambollePockPDHG companion mismatch: err=%v rep=%+v", err, optRep)
	}
	_ = checkStatus("/_rawgo/pdhg/status")

	// 3. #295 bch + erasure.EncodeDecodeBCHCyclic
	bchReq := bch.BuildBCH15_7_2DoubleErrorBenchmark()
	var bchRes bch.SolveResult
	postJSON("/api/bch/solve", bchReq, &bchRes)
	if !bchRes.GeneratorRootsZeroVerified || !bchRes.SystematicCodewordDivisibleVerified || !bchRes.AllUpToTErrorsCorrectedVerified {
		t.Fatalf("unexpected bch result: %+v", bchRes)
	}
	erRep, err := erasure.EncodeDecodeBCHCyclic(bchReq.M, bchReq.T, bchReq.MessageBits, bchReq.ErrorPositions)
	if err != nil || !erRep.GeneratorRootsZeroVerified || !erRep.ChienRootCountMatchesLocatorVerified {
		t.Fatalf("erasure.EncodeDecodeBCHCyclic companion mismatch: err=%v rep=%+v", err, erRep)
	}
	_ = checkStatus("/_rawgo/bch/status")

	// 4. #296 fmm + spatial.Evaluate2DFastMultipole
	fmmReq := fmm.BuildClusteredDipolePlumeFMMBenchmark()
	var fmmRes fmm.SolveResult
	postJSON("/api/fmm/solve", fmmReq, &fmmRes)
	if !fmmRes.WellSeparatedCriterionVerified || !fmmRes.DirectNBodyRelativeErrorVerified || !fmmRes.ZeroNetForceNewtonThirdLawVerified {
		t.Fatalf("unexpected fmm result: %+v", fmmRes)
	}
	xs := make([]float64, len(fmmReq.Particles))
	ys := make([]float64, len(fmmReq.Particles))
	qs := make([]float64, len(fmmReq.Particles))
	for i, pt := range fmmReq.Particles {
		xs[i], ys[i], qs[i] = pt.X, pt.Y, pt.Charge
	}
	spRep, err := spatial.Evaluate2DFastMultipole(xs, ys, qs, fmmReq.OrderP, fmmReq.MaxLeafCapacity)
	if err != nil || !spRep.DirectNBodyRelativeErrorVerified || math.Abs(spRep.Potentials[0]-fmmRes.Potentials[0]) > 1e-6 {
		t.Fatalf("spatial.Evaluate2DFastMultipole companion mismatch: err=%v rep=%+v", err, spRep)
	}
	_ = checkStatus("/_rawgo/fmm/status")

	// 5. #297 sylvester + control.SolveSylvesterBartelsStewart
	sylReq := sylvester.BuildComplexConjugateObserverSylvesterBenchmark()
	var sylRes sylvester.SolveResult
	postJSON("/api/sylvester/solve", sylReq, &sylRes)
	if !sylRes.SchurOrthogonalityVerified || !sylRes.SylvesterResidualVerified || !sylRes.KroneckerCrossCheckVerified {
		t.Fatalf("unexpected sylvester result: %+v", sylRes)
	}
	ctrlRep, err := control.SolveSylvesterBartelsStewart("continuous", sylReq.A, sylReq.B, sylReq.C)
	if err != nil || !ctrlRep.SylvesterResidualVerified || math.Abs(ctrlRep.SolutionX[0][0]-sylRes.SolutionX[0][0]) > 1e-9 {
		t.Fatalf("control.SolveSylvesterBartelsStewart companion mismatch: err=%v rep=%+v", err, ctrlRep)
	}
	_ = checkStatus("/_rawgo/sylvester/status")

	// 6. #298 gentzen + cdcl.ProveSequentAndCraigInterpolant
	p, q, rAtom := gentzen.Atom("p"), gentzen.Atom("q"), gentzen.Atom("r")
	seq := gentzen.Sequent{
		Antecedent: []gentzen.Formula{gentzen.And(p, gentzen.Imp(p, q))},
		Succedent:  []gentzen.Formula{gentzen.Or(q, rAtom)},
	}
	var gtzRes gentzen.ProofResult
	postJSON("/api/gentzen/prove", map[string]any{"calculus": "LK", "sequent": seq}, &gtzRes)
	if !gtzRes.Provable || !gtzRes.ProofTreeValidVerified || !gtzRes.SubformulaPropertyVerified {
		t.Fatalf("unexpected gentzen proof result: %+v", gtzRes)
	}
	cdclRep, err := cdcl.ProveSequentAndCraigInterpolant(
		cdcl.SeqAnd(cdcl.SeqAtom("p"), cdcl.SeqImp(cdcl.SeqAtom("p"), cdcl.SeqAtom("q"))),
		cdcl.SeqOr(cdcl.SeqAtom("q"), cdcl.SeqAtom("r")),
		"LK",
	)
	if err != nil || !cdclRep.Provable || !cdclRep.CraigInterpolantVocabularyVerified || !cdclRep.CDCLRefutationCrossVerified {
		t.Fatalf("cdcl.ProveSequentAndCraigInterpolant companion mismatch: err=%v rep=%+v", err, cdclRep)
	}
	_ = checkStatus("/_rawgo/gentzen/status")

	// 7. #299 gaussquad + fem.IntegrateGaussKronrodG7K15
	var gqRule gaussquad.QuadratureRule
	postJSON("/api/gaussquad/rule", gaussquad.RuleSpec{Family: gaussquad.FamilyLegendre, OrderN: 8}, &gqRule)
	if gqRule.OrderN != 8 || len(gqRule.Nodes) != 8 {
		t.Fatalf("unexpected gaussquad rule: %+v", gqRule)
	}
	femRep, err := fem.IntegrateGaussKronrodG7K15(func(x float64) float64 { return math.Cos(x) }, 0, math.Pi/2, 1e-12, 1e-12, 256)
	if err != nil || !femRep.KronrodAdaptiveToleranceVerified || math.Abs(femRep.Integral-1.0) > 1e-11 {
		t.Fatalf("fem.IntegrateGaussKronrodG7K15 companion mismatch: err=%v rep=%+v", err, femRep)
	}
	_ = checkStatus("/_rawgo/gaussquad/status")

	// 8. #300 parareal + ode.IntegratePararealParallelInTime
	var paraRes parareal.SolveResult
	postJSON("/api/parareal/solve", map[string]any{"num_slices_p": 8, "max_iterations": 8}, &paraRes)
	if !paraRes.SuperlinearDefectContractionVerified || !paraRes.ExactFiniteStepTerminationAtKeqPVerified || !paraRes.ParallelFineSliceDeterminismVerified {
		t.Fatalf("unexpected parareal result: %+v", paraRes)
	}
	odeRep, err := ode.IntegratePararealParallelInTime(
		func(_ float64, y []float64) []float64 { return []float64{-1.5 * y[0]} },
		0, 2.0, []float64{1.0},
		ode.PararealOptions{NumSlicesP: 12, CoarseSubsteps: 1, FineSubsteps: 32, DefectTol: 1e-10, MaxIterations: 12},
	)
	if err != nil || !odeRep.SuperlinearDefectContractionVerified || !odeRep.ExactFiniteStepTerminationAtKeqPVerified {
		t.Fatalf("ode.IntegratePararealParallelInTime companion mismatch: err=%v rep=%+v", err, odeRep)
	}
	stPara := checkStatus("/_rawgo/parareal/status")
	if gotNum, _ := stPara["tercentennial_primitive_number"].(float64); int(gotNum) != 300 {
		t.Fatalf("expected tercentennial_primitive_number=300, got %v", stPara["tercentennial_primitive_number"])
	}
}
