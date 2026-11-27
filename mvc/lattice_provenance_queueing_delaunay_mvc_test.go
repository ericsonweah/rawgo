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
	"github.com/ericsonweah/rawgo/primitives/delaunay"
	"github.com/ericsonweah/rawgo/primitives/lattice"
	"github.com/ericsonweah/rawgo/primitives/provenance"
	"github.com/ericsonweah/rawgo/primitives/queueing"
)

func TestMVCLatticeLLLProvenanceSemiringQueueingMVAAndDelaunayVoronoiEndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-160-Primitives-E2E")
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

	if app.Lattice == nil || app.Provenance == nil || app.Queueing == nil || app.Delaunay == nil {
		t.Fatalf("expected Lattice, Provenance, Queueing, and Delaunay managers to be wired on mvc.App")
	}

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	// 1. Track 1: LLL Basis Reduction, Babai Nearest-Plane CVP & SIS Short Vector
	lllBody, _ := json.Marshal(map[string]any{
		"basis": [][]int64{
			{1, 1, 1},
			{-1, 0, 2},
			{3, 5, 6},
		},
		"delta": 0.75,
	})
	resp1, err := http.Post(srv.URL+"/api/lattice/lll", "application/json", bytes.NewReader(lllBody))
	if err != nil {
		t.Fatalf("POST /api/lattice/lll: %v", err)
	}
	defer resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/lattice/lll, got %d", resp1.StatusCode)
	}
	var lllRes lattice.LLLResult
	if err := json.NewDecoder(resp1.Body).Decode(&lllRes); err != nil {
		t.Fatalf("decode lattice LLL response: %v", err)
	}
	if !lllRes.SizeReduced || !lllRes.LovaszSatisfied || lllRes.ShortestNorm > 2.0 {
		t.Fatalf("unexpected LLL response: %+v", lllRes)
	}

	sisBody, _ := json.Marshal(map[string]any{
		"a": [][]int64{
			{17, 29, 43, 61},
			{11, 37, 53, 71},
		},
		"modulus": 97,
		"delta":   0.75,
	})
	respSIS, err := http.Post(srv.URL+"/api/lattice/sis", "application/json", bytes.NewReader(sisBody))
	if err != nil {
		t.Fatalf("POST /api/lattice/sis: %v", err)
	}
	defer respSIS.Body.Close()
	if respSIS.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/lattice/sis, got %d", respSIS.StatusCode)
	}
	var sisRes lattice.SISResult
	if err := json.NewDecoder(respSIS.Body).Decode(&sisRes); err != nil {
		t.Fatalf("decode lattice SIS response: %v", err)
	}
	if !sisRes.SyndromeZeroMod || sisRes.EuclideanNorm <= 0 {
		t.Fatalf("unexpected SIS response: %+v", sisRes)
	}

	// 2. Track 2: Stratified Datalog Provenance Semiring N[X] & Counterfactual Deletion
	provBody, _ := json.Marshal(map[string]any{
		"base_facts": []provenance.BaseFact{
			{Predicate: "has_role", Args: []string{"alice", "eng"}, Token: "r_alice_eng"},
			{Predicate: "has_role", Args: []string{"alice", "sre"}, Token: "r_alice_sre"},
			{Predicate: "role_perm", Args: []string{"eng", "deploy"}, Token: "p_eng_deploy"},
			{Predicate: "role_perm", Args: []string{"sre", "deploy"}, Token: "p_sre_deploy"},
			{Predicate: "suspended", Args: []string{"bob"}, Token: "s_bob"},
		},
		"rules": []provenance.Rule{
			{
				ID:   "r_can_act",
				Head: provenance.Atom{Predicate: "can_execute", Args: []string{"?U", "?Act"}},
				Body: []provenance.Literal{
					{Predicate: "has_role", Args: []string{"?U", "?R"}, Negated: false},
					{Predicate: "role_perm", Args: []string{"?R", "?Act"}, Negated: false},
					{Predicate: "suspended", Args: []string{"?U"}, Negated: true},
				},
			},
		},
		"deleted_tokens": []string{"r_alice_eng"},
	})
	resp2, err := http.Post(srv.URL+"/api/provenance/evaluate", "application/json", bytes.NewReader(provBody))
	if err != nil {
		t.Fatalf("POST /api/provenance/evaluate: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/provenance/evaluate, got %d", resp2.StatusCode)
	}
	var provRes struct {
		Evaluation     provenance.EvaluationResult     `json:"evaluation"`
		Counterfactual provenance.CounterfactualReport `json:"counterfactual"`
	}
	if err := json.NewDecoder(resp2.Body).Decode(&provRes); err != nil {
		t.Fatalf("decode provenance response: %v", err)
	}
	df, ok := provRes.Evaluation.Facts["can_execute(alice,deploy)"]
	if !ok || df.HowPolynomial != "p_eng_deploy*r_alice_eng + p_sre_deploy*r_alice_sre" {
		t.Fatalf("unexpected provenance polynomial: %+v", df)
	}
	surv, ok := provRes.Counterfactual.SurvivingFacts["can_execute(alice,deploy)"]
	if !ok || surv.HowPolynomial != "p_sre_deploy*r_alice_sre" {
		t.Fatalf("unexpected counterfactual provenance: %+v", surv)
	}

	// 3. Track 3: Closed Queueing Network MVA & Buzen Convolution
	mvaBody, _ := json.Marshal(map[string]any{
		"demands":    []float64{0.4, 0.25, 0.15},
		"population": 8,
		"think_time": 0.0,
	})
	resp3, err := http.Post(srv.URL+"/api/queueing/mva", "application/json", bytes.NewReader(mvaBody))
	if err != nil {
		t.Fatalf("POST /api/queueing/mva: %v", err)
	}
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/queueing/mva, got %d", resp3.StatusCode)
	}
	var mvaRes queueing.ClosedMVAResult
	if err := json.NewDecoder(resp3.Body).Decode(&mvaRes); err != nil {
		t.Fatalf("decode queueing MVA response: %v", err)
	}
	if math.Abs(mvaRes.Throughput-mvaRes.BuzenThroughput) > 1e-12 || mvaRes.BottleneckIndex != 0 {
		t.Fatalf("unexpected queueing MVA response: %+v", mvaRes)
	}

	// 4. Track 4: Bowyer-Watson 2D Delaunay Triangulation, Dual Voronoi & Convex Hull
	delBody, _ := json.Marshal(map[string]any{
		"points": []delaunay.Point2D{
			{X: 0, Y: 0, ID: "sw"},
			{X: 10, Y: 0, ID: "se"},
			{X: 10, Y: 10, ID: "ne"},
			{X: 0, Y: 10, ID: "nw"},
			{X: 4, Y: 6, ID: "center"},
		},
		"query": delaunay.Point2D{X: 5, Y: 5},
	})
	resp4, err := http.Post(srv.URL+"/api/delaunay/triangulate", "application/json", bytes.NewReader(delBody))
	if err != nil {
		t.Fatalf("POST /api/delaunay/triangulate: %v", err)
	}
	defer resp4.Body.Close()
	if resp4.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/delaunay/triangulate, got %d", resp4.StatusCode)
	}
	var delRes struct {
		Triangulation delaunay.TriangulationResult `json:"triangulation"`
		QueryInHull   bool                         `json:"query_in_hull"`
	}
	if err := json.NewDecoder(resp4.Body).Decode(&delRes); err != nil {
		t.Fatalf("decode delaunay response: %v", err)
	}
	if !delRes.Triangulation.EmptyCircleVerified || len(delRes.Triangulation.Triangles) != 4 || !delRes.QueryInHull {
		t.Fatalf("unexpected delaunay response: %+v", delRes)
	}
}
