package mvc

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/copula"
	"github.com/ericsonweah/rawgo/primitives/matching"
	"github.com/ericsonweah/rawgo/primitives/treewidth"
	"github.com/ericsonweah/rawgo/primitives/tropical"
)

func TestMVCCopulaTailDependenceTreewidthMWISEdmondsBlossomAndTropicalKarpEndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-172-Primitives-E2E")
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

	if app.Copula == nil || app.Treewidth == nil || app.Matching == nil || app.Tropical == nil {
		t.Fatalf("expected Copula, Treewidth, Matching, and Tropical managers to be initialized on mvc.App")
	}

	ts := httptest.NewServer(app.Router)
	defer ts.Close()

	// 1. Multivariate Copula & Tail-Dependence (/api/copula/fit)
	copPayload := map[string]any{
		"series_x": []float64{10, 12, 14, 15, 18, 21, 24, 28, 35, 42, 85, 140},
		"series_y": []float64{20, 22, 25, 24, 29, 33, 38, 41, 50, 58, 92, 165},
		"quantile": 0.90,
	}
	copBody, _ := json.Marshal(copPayload)
	resp1, err := http.Post(ts.URL+"/api/copula/fit", "application/json", bytes.NewReader(copBody))
	if err != nil {
		t.Fatalf("POST /api/copula/fit failed: %v", err)
	}
	defer resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/copula/fit, got %d", resp1.StatusCode)
	}
	var copOut copula.CopulaFitReport
	if err := json.NewDecoder(resp1.Body).Decode(&copOut); err != nil {
		t.Fatalf("decode /api/copula/fit failed: %v", err)
	}
	if copOut.Summary.KendallsTau < 0.85 || copOut.Gumbel.TailRiskAmplifier <= 2.0 {
		t.Fatalf("unexpected Copula fit report: %+v", copOut)
	}

	// 2. Robertson-Seymour Tree Decomposition & Exact FPT MWIS (/api/treewidth/decompose)
	twPayload := map[string]any{
		"num_vertices": 6,
		"edges": []treewidth.Edge{
			{U: 0, V: 1}, {U: 1, V: 2}, {U: 0, V: 2},
			{U: 2, V: 3}, {U: 3, V: 4}, {U: 2, V: 4},
			{U: 4, V: 5},
		},
		"weights": []float64{10, 25, 30, 20, 15, 40},
	}
	twBody, _ := json.Marshal(twPayload)
	resp2, err := http.Post(ts.URL+"/api/treewidth/decompose", "application/json", bytes.NewReader(twBody))
	if err != nil {
		t.Fatalf("POST /api/treewidth/decompose failed: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/treewidth/decompose, got %d", resp2.StatusCode)
	}
	var twOut struct {
		Decomposition treewidth.TreeDecomposition `json:"decomposition"`
		MWIS          treewidth.MWISResult        `json:"mwis"`
	}
	if err := json.NewDecoder(resp2.Body).Decode(&twOut); err != nil {
		t.Fatalf("decode /api/treewidth/decompose failed: %v", err)
	}
	if !twOut.Decomposition.ValidRunningIntersection || twOut.Decomposition.Width != 2 || twOut.MWIS.TotalWeight != 85.0 {
		t.Fatalf("unexpected Treewidth / MWIS output: %+v", twOut)
	}

	// 3. Edmonds' Blossom General-Graph Maximum Matching (/api/matching/blossom)
	matchPayload := map[string]any{
		"num_vertices": 6,
		"edges": []matching.Edge{
			{U: 0, V: 1}, {U: 1, V: 2}, {U: 2, V: 3},
			{U: 3, V: 4}, {U: 4, V: 0}, {U: 4, V: 5},
		},
	}
	matchBody, _ := json.Marshal(matchPayload)
	resp3, err := http.Post(ts.URL+"/api/matching/blossom", "application/json", bytes.NewReader(matchBody))
	if err != nil {
		t.Fatalf("POST /api/matching/blossom failed: %v", err)
	}
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/matching/blossom, got %d", resp3.StatusCode)
	}
	var matchOut matching.BlossomMatchingResult
	if err := json.NewDecoder(resp3.Body).Decode(&matchOut); err != nil {
		t.Fatalf("decode /api/matching/blossom failed: %v", err)
	}
	if !matchOut.IsPerfect || matchOut.Cardinality != 3 {
		t.Fatalf("unexpected Edmonds' Blossom matching result: %+v", matchOut)
	}

	// 4. Tropical Geometry, Kleene Star & Karp Mean-Cycle Throughput (/api/tropical/analyze)
	tropPayload := map[string]any{
		"min_plus_adj": [][]float64{
			{tropical.PosInf, 4, tropical.PosInf},
			{2, tropical.PosInf, 5},
			{3, 3, tropical.PosInf},
		},
		"max_plus_adj": [][]float64{
			{tropical.NegInf, 4, tropical.NegInf},
			{2, tropical.NegInf, 5},
			{3, 3, tropical.NegInf},
		},
		"poly_coeffs": []float64{6, 2, 0},
		"eval_x":      3.0,
	}
	tropBody, _ := json.Marshal(tropPayload)
	resp4, err := http.Post(ts.URL+"/api/tropical/analyze", "application/json", bytes.NewReader(tropBody))
	if err != nil {
		t.Fatalf("POST /api/tropical/analyze failed: %v", err)
	}
	defer resp4.Body.Close()
	if resp4.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/tropical/analyze, got %d", resp4.StatusCode)
	}
	var tropOut struct {
		CycleReport   tropical.TropicalCycleReport `json:"cycle_report"`
		PolyValue     float64                      `json:"poly_value"`
		TropicalRoots []float64                    `json:"tropical_roots"`
	}
	if err := json.NewDecoder(resp4.Body).Decode(&tropOut); err != nil {
		t.Fatalf("decode /api/tropical/analyze failed: %v", err)
	}
	if tropOut.CycleReport.MinMeanCycleWeight != 3.0 || tropOut.CycleReport.MaxMeanCycleWeight != 4.0 || len(tropOut.TropicalRoots) != 2 {
		t.Fatalf("unexpected Tropical cycle report: %+v", tropOut)
	}
}
