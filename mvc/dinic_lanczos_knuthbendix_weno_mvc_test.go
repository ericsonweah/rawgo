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
	"github.com/ericsonweah/rawgo/primitives/dinic"
	"github.com/ericsonweah/rawgo/primitives/egraph"
	"github.com/ericsonweah/rawgo/primitives/fvm"
	"github.com/ericsonweah/rawgo/primitives/graph"
	"github.com/ericsonweah/rawgo/primitives/knuthbendix"
	"github.com/ericsonweah/rawgo/primitives/lanczos"
	"github.com/ericsonweah/rawgo/primitives/spectral"
	"github.com/ericsonweah/rawgo/primitives/weno"
)

func TestMVCDinicMaxFlowLanczosRitzKnuthBendixAndWENO5EndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-232-Primitives-E2E")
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

	if app.Dinic == nil || app.Lanczos == nil || app.KnuthBendix == nil || app.WENO == nil {
		t.Fatalf("expected Dinic, Lanczos, KnuthBendix, and WENO managers to be initialized on mvc.App")
	}
	if got := len(IntegratedPrimitives()); got < 232 {
		t.Fatalf("expected at least 232 IntegratedPrimitives(), got %d", got)
	}

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	// 1. Track 1: Yefim Dinitz Blocking-Flow Level-Graph Max-Flow (/api/dinic/maxflow & graph companion)
	dReq := dinic.BuildDinicLayeredNetworkBenchmark()
	dBody, _ := json.Marshal(dReq)
	resp1, err := http.Post(srv.URL+"/api/dinic/maxflow", "application/json", bytes.NewReader(dBody))
	if err != nil {
		t.Fatalf("POST /api/dinic/maxflow failed: %v", err)
	}
	defer resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/dinic/maxflow, got %d", resp1.StatusCode)
	}
	var dRes dinic.MaxFlowResult
	if err := json.NewDecoder(resp1.Body).Decode(&dRes); err != nil {
		t.Fatalf("decode dinic result failed: %v", err)
	}
	if !dRes.FlowConservationVerified || !dRes.CapacityBoundsVerified || !dRes.MaxFlowMinCutStrongDualityVerified || !dRes.NoAugmentingPathVerified {
		t.Fatalf("unexpected dinic certificates: %+v", dRes)
	}
	st1, err := http.Get(srv.URL + "/_rawgo/dinic/status")
	if err != nil || st1.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/dinic/status failed: err=%v status=%v", err, st1)
	}
	_ = st1.Body.Close()

	compArcs := make([]graph.DinicArc, len(dReq.Edges))
	for i, e := range dReq.Edges {
		compArcs[i] = graph.DinicArc{From: e.From, To: e.To, Capacity: e.Capacity}
	}
	compDinic, err := graph.ComputeGraphMaxFlowDinic(dReq.NumVertices, dReq.Source, dReq.Sink, compArcs)
	if err != nil {
		t.Fatalf("graph.ComputeGraphMaxFlowDinic failed: %v", err)
	}
	if math.Abs(compDinic.MaxFlowValue-dRes.MaxFlowValue) > 1e-12 || !compDinic.MaxFlowMinCutStrongDualityVerified {
		t.Fatalf("graph Dinic companion mismatch: comp=%+v mvc=%+v", compDinic, dRes)
	}

	// 2. Track 2: Cornelius Lanczos Symmetric Tridiagonalization & Sturm Slicing (/api/lanczos/solve & spectral companion)
	lReq := lanczos.BuildPoisson2DLanczosBenchmark()
	lBody, _ := json.Marshal(lReq)
	resp2, err := http.Post(srv.URL+"/api/lanczos/solve", "application/json", bytes.NewReader(lBody))
	if err != nil {
		t.Fatalf("POST /api/lanczos/solve failed: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/lanczos/solve, got %d", resp2.StatusCode)
	}
	var lRes lanczos.SolveResult
	if err := json.NewDecoder(resp2.Body).Decode(&lRes); err != nil {
		t.Fatalf("decode lanczos result failed: %v", err)
	}
	if !lRes.KrylovOrthonormalityVerified || !lRes.ThreeTermRelationVerified || !lRes.RitzResidualIdentityVerified || !lRes.SturmCountConsistencyVerified {
		t.Fatalf("unexpected lanczos certificates: %+v", lRes)
	}
	st2, err := http.Get(srv.URL + "/_rawgo/lanczos/status")
	if err != nil || st2.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/lanczos/status failed: err=%v status=%v", err, st2)
	}
	_ = st2.Body.Close()

	compSpec, err := spectral.ComputeLanczosExtremalRitzPairs(lReq.Matrix, lReq.KrylovSteps, lReq.IntervalLo, lReq.IntervalHi)
	if err != nil {
		t.Fatalf("spectral.ComputeLanczosExtremalRitzPairs failed: %v", err)
	}
	if math.Abs(compSpec.SmallestRitzValue-lRes.RitzPairs[0].Value) > 1e-10 || !compSpec.RitzResidualIdentityVerified {
		t.Fatalf("spectral Lanczos companion mismatch: comp=%+v mvc=%+v", compSpec, lRes)
	}

	// 3. Track 3: Knuth-Bendix Equational Completion & Newman Confluence (/api/knuthbendix/complete & egraph companion)
	kbReq := knuthbendix.BuildGroupTheoryCompletionBenchmark()
	kbBody, _ := json.Marshal(kbReq)
	resp3, err := http.Post(srv.URL+"/api/knuthbendix/complete", "application/json", bytes.NewReader(kbBody))
	if err != nil {
		t.Fatalf("POST /api/knuthbendix/complete failed: %v", err)
	}
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/knuthbendix/complete, got %d", resp3.StatusCode)
	}
	var kbRes knuthbendix.CompleteResult
	if err := json.NewDecoder(resp3.Body).Decode(&kbRes); err != nil {
		t.Fatalf("decode knuthbendix result failed: %v", err)
	}
	if kbRes.CompletedRuleCount != 10 || !kbRes.TerminationOrderingVerified || !kbRes.LocalConfluenceNewmanVerified || !kbRes.InterreducedCanonicalVerified || !kbRes.WordQueriesVerified {
		t.Fatalf("unexpected knuthbendix certificates: %+v", kbRes)
	}
	st3, err := http.Get(srv.URL + "/_rawgo/knuthbendix/status")
	if err != nil || st3.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/knuthbendix/status failed: err=%v status=%v", err, st3)
	}
	_ = st3.Body.Close()

	compKB, err := egraph.CompleteEquationalRulesKB([][2]string{
		{"(mul e ?x)", "?x"},
		{"(mul (inv ?x) ?x)", "e"},
		{"(mul (mul ?x ?y) ?z)", "(mul ?x (mul ?y ?z))"},
	}, []string{"inv", "mul", "e"})
	if err != nil {
		t.Fatalf("egraph.CompleteEquationalRulesKB failed: %v", err)
	}
	if compKB.CompletedRuleCount != kbRes.CompletedRuleCount || !compKB.LocalConfluenceNewmanVerified {
		t.Fatalf("egraph KB companion mismatch: comp=%+v mvc=%+v", compKB, kbRes)
	}

	// 4. Track 4: Jiang-Shu WENO5-Z + SSP-RK3 Shock-Capturing Solver (/api/weno/simulate & fvm companion)
	wReq := weno.BuildDefaultWENO5Request()
	wBody, _ := json.Marshal(wReq)
	resp4, err := http.Post(srv.URL+"/api/weno/simulate", "application/json", bytes.NewReader(wBody))
	if err != nil {
		t.Fatalf("POST /api/weno/simulate failed: %v", err)
	}
	defer resp4.Body.Close()
	if resp4.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/weno/simulate, got %d", resp4.StatusCode)
	}
	var wRes weno.SimulateResult
	if err := json.NewDecoder(resp4.Body).Decode(&wRes); err != nil {
		t.Fatalf("decode weno result failed: %v", err)
	}
	if !wRes.PartitionOfUnityVerified || !wRes.DiscreteMassConservationVerified || !wRes.NonOscillatoryShockVerified {
		t.Fatalf("unexpected weno certificates: %+v", wRes)
	}
	st4, err := http.Get(srv.URL + "/_rawgo/weno/status")
	if err != nil || st4.StatusCode != http.StatusOK {
		t.Fatalf("GET /_rawgo/weno/status failed: err=%v status=%v", err, st4)
	}
	_ = st4.Body.Close()

	compWENO, err := fvm.SimulateHyperbolicWENO5SSPRK3(wReq.Equation, wReq.Scheme, wReq.Boundary, 1.0, wReq.DomainLength, wReq.InitialState, wReq.Steps, wReq.DT)
	if err != nil {
		t.Fatalf("fvm.SimulateHyperbolicWENO5SSPRK3 failed: %v", err)
	}
	if !compWENO.DiscreteMassConservationVerified || math.Abs(compWENO.FinalCells[0]-wRes.FinalState[0]) > 1e-12 {
		t.Fatalf("fvm WENO5 companion mismatch: comp=%+v mvc=%+v", compWENO, wRes)
	}
}
