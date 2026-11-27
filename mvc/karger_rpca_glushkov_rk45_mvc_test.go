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
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/glushkov"
	"github.com/ericsonweah/rawgo/primitives/graph"
	"github.com/ericsonweah/rawgo/primitives/karger"
	"github.com/ericsonweah/rawgo/primitives/ode"
	"github.com/ericsonweah/rawgo/primitives/rk45"
	"github.com/ericsonweah/rawgo/primitives/rpca"
	"github.com/ericsonweah/rawgo/primitives/tensor"
)

func TestMVCKargerSteinMinCutRPCAPCPGlushkovNFAMilestone220AndRK45DOPRI5EndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-220-Primitives-Milestone-E2E")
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

	if app.Karger == nil || app.RPCA == nil || app.Glushkov == nil || app.RK45 == nil {
		t.Fatalf("expected Karger, RPCA, Glushkov, and RK45 managers to be initialized on mvc.App")
	}
	if got := len(IntegratedPrimitives()); got < 220 {
		t.Fatalf("expected at least 220 IntegratedPrimitives() for the 220 Standalone Primitives Milestone, got %d", got)
	}

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	// 1. Track 1: David Karger & Karger-Stein O(N^2 log^3 N) Global Min-Cut (/api/karger/mincut & graph companion)
	nVerts, edges := karger.BuildBarbellBridgeBenchmark()
	kargBody, _ := json.Marshal(karger.MinCutRequest{
		NumVertices: nVerts,
		Edges:       edges,
		Algorithm:   "karger_stein",
		Seed:        20261110,
	})
	resp1, err := http.Post(srv.URL+"/api/karger/mincut", "application/json", bytes.NewReader(kargBody))
	if err != nil {
		t.Fatalf("POST /api/karger/mincut failed: %v", err)
	}
	defer resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/karger/mincut, got %d", resp1.StatusCode)
	}
	var kargRes karger.MinCutResult
	if err := json.NewDecoder(resp1.Body).Decode(&kargRes); err != nil {
		t.Fatalf("decode karger response: %v", err)
	}
	if math.Abs(kargRes.MinCutWeight-3.0) > 1e-9 || !kargRes.PartitionValidVerified || !kargRes.CutCapacityExactVerified || !kargRes.StoerWagnerMatchVerified {
		t.Fatalf("unexpected Karger-Stein result: %+v", kargRes)
	}

	capMat := make([][]float64, 6)
	for i := range capMat {
		capMat[i] = make([]float64, 6)
	}
	for u := 0; u < 3; u++ {
		for v := u + 1; v < 3; v++ {
			capMat[u][v], capMat[v][u] = 9.0, 9.0
		}
	}
	for u := 3; u < 6; u++ {
		for v := u + 1; v < 6; v++ {
			capMat[u][v], capMat[v][u] = 9.0, 9.0
		}
	}
	capMat[0][3], capMat[3][0] = 1.75, 1.75
	capMat[2][5], capMat[5][2] = 1.25, 1.25
	compKarg, err := graph.ComputeGraphMinCutKargerStein(capMat, 8, 77)
	if err != nil || math.Abs(compKarg.MinCutWeight-3.0) > 1e-9 || !compKarg.StoerWagnerMatchVerified {
		t.Fatalf("graph companion ComputeGraphMinCutKargerStein failed: %+v, err=%v", compKarg, err)
	}

	// 2. Track 2: Emmanuel Candès & Yi Ma Robust PCA via Principal Component Pursuit (/api/rpca/pcp & tensor companion)
	M, _, _ := rpca.BuildCorruptedRank1Benchmark(10, 10)
	rpcaBody, _ := json.Marshal(rpca.PCPRequest{
		Matrix:    M,
		Tolerance: 1e-8,
	})
	resp2, err := http.Post(srv.URL+"/api/rpca/pcp", "application/json", bytes.NewReader(rpcaBody))
	if err != nil {
		t.Fatalf("POST /api/rpca/pcp failed: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/rpca/pcp, got %d", resp2.StatusCode)
	}
	var rpcaRes rpca.PCPResult
	if err := json.NewDecoder(resp2.Body).Decode(&rpcaRes); err != nil {
		t.Fatalf("decode rpca response: %v", err)
	}
	if rpcaRes.RecoveredRank != 1 || rpcaRes.SparseSupportSize != 4 || !rpcaRes.PrimalFeasibilityVerified || !rpcaRes.KKTSubdifferentialVerified || !rpcaRes.StrongDualityCertificateVerified {
		t.Fatalf("unexpected RPCA PCP result: %+v", rpcaRes)
	}

	compRPCA, err := tensor.DecomposeTensorRPCA(M, 0, 600)
	if err != nil || compRPCA.RecoveredRank != 1 || !compRPCA.PrimalFeasibilityVerified || !compRPCA.StrongDualityCertificateVerified {
		t.Fatalf("tensor companion DecomposeTensorRPCA failed: %+v, err=%v", compRPCA, err)
	}

	// 3. Track 3: Victor Glushkov O(|r|^2) Epsilon-Free Position Automaton (/api/glushkov/compile & automata companion)
	gluBody, _ := json.Marshal(glushkov.CompileRequest{
		Pattern:    "(a|b)*abb",
		TestInputs: []string{"abb", "aabb", "ab", ""},
	})
	resp3, err := http.Post(srv.URL+"/api/glushkov/compile", "application/json", bytes.NewReader(gluBody))
	if err != nil {
		t.Fatalf("POST /api/glushkov/compile failed: %v", err)
	}
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/glushkov/compile, got %d", resp3.StatusCode)
	}
	var gluRes glushkov.CompileResult
	if err := json.NewDecoder(resp3.Body).Decode(&gluRes); err != nil {
		t.Fatalf("decode glushkov response: %v", err)
	}
	if gluRes.NumPositions != 5 || gluRes.NumNFAStates != 6 || !gluRes.EpsilonFreeVerified || !gluRes.HomogeneousIncomingVerified || !gluRes.SubsetDeterminizationEquivalenceVerified {
		t.Fatalf("unexpected Glushkov NFA result: %+v", gluRes)
	}

	compGlu, err := automata.CompileRegexGlushkovNFA("(a|b)*abb", []string{"abb", "ab"})
	if err != nil || compGlu.NumNFAStates != 6 || !compGlu.EpsilonFreeVerified || !compGlu.SubsetDeterminizationEquivalenceVerified {
		t.Fatalf("automata companion CompileRegexGlushkovNFA failed: %+v, err=%v", compGlu, err)
	}

	// 4. Track 4: Dormand-Prince DOPRI5(4) FSAL + PI Controller + Quartic Dense Output (/api/rk45/integrate & ode companion)
	rkBody, _ := json.Marshal(rk45.IntegrateRequest{
		System:           "harmonic",
		T0:               0.0,
		TEnd:             2.0 * math.Pi,
		Y0:               []float64{1.0, 0.0},
		Params:           []float64{2.0, 0.0},
		AbsTol:           1e-11,
		RelTol:           1e-10,
		DenseSampleCount: 17,
	})
	resp4, err := http.Post(srv.URL+"/api/rk45/integrate", "application/json", bytes.NewReader(rkBody))
	if err != nil {
		t.Fatalf("POST /api/rk45/integrate failed: %v", err)
	}
	defer resp4.Body.Close()
	if resp4.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/rk45/integrate, got %d", resp4.StatusCode)
	}
	var rkRes rk45.IntegrateResult
	if err := json.NewDecoder(resp4.Body).Decode(&rkRes); err != nil {
		t.Fatalf("decode rk45 response: %v", err)
	}
	if !rkRes.ButcherTableauOrder5Verified || !rkRes.FSALPropertyVerified || !rkRes.LocalTruncationBoundVerified || !rkRes.DenseHermiteC1ContinuityVerified || !rkRes.AnalyticalOrInvariantVerified || rkRes.AnalyticalReferenceError > 1e-9 {
		t.Fatalf("unexpected RK45 DOPRI5 result: %+v", rkRes)
	}

	compODE, err := ode.IntegrateDOPRI5FSALDense(
		func(_ float64, y []float64) []float64 { return []float64{y[1], -4.0 * y[0]} },
		0.0, 2.0*math.Pi, []float64{1.0, 0.0},
		ode.RK45Options{AbsTol: 1e-10, RelTol: 1e-9}, 13,
	)
	if err != nil || !compODE.FSALPropertyVerified || !compODE.DenseHermiteC1ContinuityVerified {
		t.Fatalf("ode companion IntegrateDOPRI5FSALDense failed: %+v, err=%v", compODE, err)
	}

	// 5. Negative-path validation check (422 Unprocessable Entity on invalid regex)
	badGlu, _ := json.Marshal(glushkov.CompileRequest{Pattern: "(ab"})
	badResp, err := http.Post(srv.URL+"/api/glushkov/compile", "application/json", bytes.NewReader(badGlu))
	if err != nil {
		t.Fatalf("POST invalid /api/glushkov/compile failed: %v", err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 on invalid regex, got %d", badResp.StatusCode)
	}

	// 6. Verify all 4 /_rawgo/*/status endpoints return 200 OK
	for _, statusPath := range []string{
		"/_rawgo/karger/status",
		"/_rawgo/rpca/status",
		"/_rawgo/glushkov/status",
		"/_rawgo/rk45/status",
	} {
		stResp, err := http.Get(srv.URL + statusPath)
		if err != nil {
			t.Fatalf("GET %s failed: %v", statusPath, err)
		}
		stResp.Body.Close()
		if stResp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK from %s, got %d", statusPath, stResp.StatusCode)
		}
	}
}
