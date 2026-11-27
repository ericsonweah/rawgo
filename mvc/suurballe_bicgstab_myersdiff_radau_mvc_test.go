package mvc

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/bicgstab"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/graph"
	"github.com/ericsonweah/rawgo/primitives/myersdiff"
	"github.com/ericsonweah/rawgo/primitives/ode"
	"github.com/ericsonweah/rawgo/primitives/radau"
	"github.com/ericsonweah/rawgo/primitives/solver"
	"github.com/ericsonweah/rawgo/primitives/suurballe"
	"github.com/ericsonweah/rawgo/primitives/vcs"
)

func TestMVCSuurballeProtectionBiCGSTABMyersDiffAndRadauIIAEndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-240-Primitives-E2E")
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

	if app.Suurballe == nil || app.BiCGSTAB == nil || app.MyersDiff == nil || app.Radau == nil {
		t.Fatalf("expected Suurballe, BiCGSTAB, MyersDiff, and Radau managers to be initialized on mvc.App")
	}
	if got := len(IntegratedPrimitives()); got < 240 {
		t.Fatalf("expected at least 240 IntegratedPrimitives(), got %d", got)
	}

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	// 1. Track 1: J. W. Suurballe & R. E. Tarjan Disjoint 1+1 Protection Routing (/api/suurballe/solve & graph companion)
	sbReq := suurballe.BuildSuurballeProtectionTrapBenchmark()
	sbBody, _ := json.Marshal(sbReq)
	resp1, err := http.Post(srv.URL+"/api/suurballe/solve", "application/json", bytes.NewReader(sbBody))
	if err != nil {
		t.Fatalf("POST /api/suurballe/solve failed: %v", err)
	}
	defer resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/suurballe/solve, got %d", resp1.StatusCode)
	}
	var sbRes suurballe.DisjointPairResult
	if err := json.NewDecoder(resp1.Body).Decode(&sbRes); err != nil {
		t.Fatalf("decode suurballe result failed: %v", err)
	}
	if !sbRes.FoundPair || math.Abs(sbRes.TotalCost-10.0) > 1e-11 || sbRes.SharedReversedArcsUncrossed < 1 ||
		!sbRes.ReducedCostsNonNegativeVerified || !sbRes.DisjointnessVerified || !sbRes.PotentialTelescopingVerified ||
		!sbRes.BeatsOrMatchesGreedyVerified || !sbRes.MengerOrOptimalityVerified {
		t.Fatalf("unexpected suurballe certificates: %+v", sbRes)
	}
	st1, err := http.Get(srv.URL + "/_rawgo/suurballe/status")
	if err != nil || st1.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/suurballe/status failed: err=%v status=%v", err, st1)
	}
	_ = st1.Body.Close()

	gArcs := make([]graph.SuurballeArc, len(sbReq.Edges))
	for i, e := range sbReq.Edges {
		gArcs[i] = graph.SuurballeArc{From: e.From, To: e.To, Weight: e.Weight}
	}
	compSB, err := graph.ComputeSuurballeDisjointPaths(sbReq.NumVertices, sbReq.Source, sbReq.Sink, gArcs, false)
	if err != nil {
		t.Fatalf("graph.ComputeSuurballeDisjointPaths failed: %v", err)
	}
	if !compSB.FoundPair || !compSB.DisjointnessVerified || !compSB.PotentialTelescopingVerified || math.Abs(compSB.TotalCost-sbRes.TotalCost) > 1e-11 {
		t.Fatalf("graph Suurballe companion mismatch: comp=%+v mvc=%+v", compSB, sbRes)
	}

	// 2. Track 2: Henk van der Vorst ILU(0)-BiCGSTAB & IC(0)-PCG (/api/bicgstab/solve & solver companion)
	biReq := bicgstab.Build2DAdvectionDiffusionBiCGSTABBenchmark()
	biBody, _ := json.Marshal(biReq)
	resp2, err := http.Post(srv.URL+"/api/bicgstab/solve", "application/json", bytes.NewReader(biBody))
	if err != nil {
		t.Fatalf("POST /api/bicgstab/solve failed: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/bicgstab/solve, got %d", resp2.StatusCode)
	}
	var biRes bicgstab.SolveResult
	if err := json.NewDecoder(resp2.Body).Decode(&biRes); err != nil {
		t.Fatalf("decode bicgstab result failed: %v", err)
	}
	if !biRes.ZeroFillSparsityVerified || !biRes.LocalMROrConjugacyVerified || !biRes.PreconditionerAccelerationVerified || !biRes.LinearSystemConvergedVerified {
		t.Fatalf("unexpected bicgstab certificates: %+v", biRes)
	}
	st2, err := http.Get(srv.URL + "/_rawgo/bicgstab/status")
	if err != nil || st2.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/bicgstab/status failed: err=%v status=%v", err, st2)
	}
	_ = st2.Body.Close()

	compBi, err := solver.SolveILU0BiCGSTAB(biReq.Matrix, biReq.RHS, biReq.MaxIterations, biReq.Tolerance)
	if err != nil {
		t.Fatalf("solver.SolveILU0BiCGSTAB failed: %v", err)
	}
	if !compBi.Converged || !compBi.ZeroFillSparsityVerified || !compBi.LocalMRStabilizationVerified {
		t.Fatalf("solver BiCGSTAB companion mismatch: %+v", compBi)
	}

	// 3. Track 3: Eugene W. Myers O(ND) Linear-Space SES/LCS & Patience Diff (/api/myersdiff/diff & vcs companion)
	mdReq := myersdiff.BuildSourceRefactoringDiffBenchmark()
	mdBody, _ := json.Marshal(mdReq)
	resp3, err := http.Post(srv.URL+"/api/myersdiff/diff", "application/json", bytes.NewReader(mdBody))
	if err != nil {
		t.Fatalf("POST /api/myersdiff/diff failed: %v", err)
	}
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/myersdiff/diff, got %d", resp3.StatusCode)
	}
	var mdRes myersdiff.DiffResult
	if err := json.NewDecoder(resp3.Body).Decode(&mdRes); err != nil {
		t.Fatalf("decode myersdiff result failed: %v", err)
	}
	if !mdRes.SESIdentity2LPlusDEqualsNMVerified || !mdRes.MinimalEditDistanceVerified ||
		!mdRes.LosslessBidirectionalPatchVerified || !mdRes.UnifiedDiffRoundtripVerified {
		t.Fatalf("unexpected myersdiff certificates: %+v", mdRes)
	}
	st3, err := http.Get(srv.URL + "/_rawgo/myersdiff/status")
	if err != nil || st3.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/myersdiff/status failed: err=%v status=%v", err, st3)
	}
	_ = st3.Body.Close()

	compVCS, err := vcs.ComputeMyersUnifiedDiff([]byte(mdReq.OldText), []byte(mdReq.NewText), 3)
	if err != nil {
		t.Fatalf("vcs.ComputeMyersUnifiedDiff failed: %v", err)
	}
	patchedLines, err := vcs.ApplyMyersUnifiedPatch(strings.Split(mdReq.OldText, "\n"), compVCS.UnifiedPatch)
	if err != nil || strings.Join(patchedLines, "\n") != mdReq.NewText || !compVCS.SESIdentityVerified || !compVCS.UnifiedPatchRoundtripVerified || compVCS.EditDistance != mdRes.EditDistance {
		t.Fatalf("vcs Myers diff companion mismatch: err=%v comp=%+v mvc=%+v", err, compVCS, mdRes)
	}

	// 4. Track 4: Hairer & Wanner 3-Stage Order-5 L-Stable Radau IIA Stiff ODE & Index-1 DAE (/api/radau/integrate & ode companion)
	rdReq := radau.BuildRobertsonIndex1DAEBenchmark()
	rdBody, _ := json.Marshal(rdReq)
	resp4, err := http.Post(srv.URL+"/api/radau/integrate", "application/json", bytes.NewReader(rdBody))
	if err != nil {
		t.Fatalf("POST /api/radau/integrate failed: %v", err)
	}
	defer resp4.Body.Close()
	if resp4.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/radau/integrate, got %d", resp4.StatusCode)
	}
	var rdRes radau.IntegrateResult
	if err := json.NewDecoder(resp4.Body).Decode(&rdRes); err != nil {
		t.Fatalf("decode radau result failed: %v", err)
	}
	if !rdRes.MassMatrixSingular || !rdRes.TableauOrder5Verified || !rdRes.LStabilityAndSplitVerified ||
		!rdRes.StageNewtonConvergedVerified || !rdRes.DAEOrAnalyticalTargetVerified {
		t.Fatalf("unexpected radau certificates: %+v", rdRes)
	}
	st4, err := http.Get(srv.URL + "/_rawgo/radau/status")
	if err != nil || st4.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/radau/status failed: err=%v status=%v", err, st4)
	}
	_ = st4.Body.Close()

	compRadau, err := ode.IntegrateRadauIIA(func(_ float64, y []float64) []float64 {
		r1 := 0.04 * y[0]
		r2 := 1e4 * y[1] * y[2]
		r3 := 3e7 * y[1] * y[1]
		return []float64{-r1 + r2, r1 - r2 - r3, y[0] + y[1] + y[2] - 1.0}
	}, 0.0, 100.0, []float64{1.0, 0.0, 0.0}, ode.RadauIIAOptions{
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
		t.Fatalf("ode.IntegrateRadauIIA failed: %v", err)
	}
	lastY := compRadau.Points[len(compRadau.Points)-1].Y
	if !compRadau.MassMatrixSingular || math.Abs((lastY[0]+lastY[1]+lastY[2])-1.0) > 1e-10 || compRadau.RealAndComplexLUPairs < 1 {
		t.Fatalf("ode Radau IIA companion mismatch: %+v", compRadau)
	}
}
