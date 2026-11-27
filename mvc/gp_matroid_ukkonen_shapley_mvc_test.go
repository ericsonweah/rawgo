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
	"github.com/ericsonweah/rawgo/primitives/gp"
	"github.com/ericsonweah/rawgo/primitives/matroid"
	"github.com/ericsonweah/rawgo/primitives/shapley"
	"github.com/ericsonweah/rawgo/primitives/ukkonen"
)

func TestMVCGPKrigingMatroidIntersectionUkkonenSuffixTreeAndShapleyCoreEndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-168-Primitives-E2E")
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

	if app.GP == nil || app.Matroid == nil || app.Ukkonen == nil || app.Shapley == nil {
		t.Fatalf("expected GP, Matroid, Ukkonen, and Shapley managers to be initialized on mvc.App")
	}

	ts := httptest.NewServer(app.Router)
	defer ts.Close()

	// 1. Gaussian Process Kriging & Bayesian Optimization (/api/gp/bayesopt)
	gpPayload := map[string]any{
		"kernel": gp.KernelSpec{
			Type:           "matern52",
			LengthScale:    0.25,
			SignalVariance: 1.5,
			NoiseVariance:  1e-4,
		},
		"train_x":    [][]float64{{0.1}, {0.4}, {0.7}, {0.9}},
		"train_y":    []float64{12.5, 48.0, 62.0, 35.0},
		"candidates": [][]float64{{0.25}, {0.55}, {0.65}, {0.80}},
		"xi":         0.01,
		"kappa":      1.96,
	}
	gpBody, _ := json.Marshal(gpPayload)
	resp1, err := http.Post(ts.URL+"/api/gp/bayesopt", "application/json", bytes.NewReader(gpBody))
	if err != nil {
		t.Fatalf("POST /api/gp/bayesopt failed: %v", err)
	}
	defer resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/gp/bayesopt, got %d", resp1.StatusCode)
	}
	var gpOut gp.BayesOptRecommendation
	if err := json.NewDecoder(resp1.Body).Decode(&gpOut); err != nil {
		t.Fatalf("decode /api/gp/bayesopt failed: %v", err)
	}
	if len(gpOut.BestEIPoint) != 1 || gpOut.BestUCBScore <= 40.0 {
		t.Fatalf("unexpected GP BayesOpt recommendation: %+v", gpOut)
	}

	// 2. Lawler's Matroid Intersection & Rado-Edmonds Greedy (/api/matroid/intersect)
	matroidPayload := map[string]any{
		"num_vertices": 4,
		"edges": []matroid.ColoredEdge{
			{ID: 0, U: 0, V: 1, Color: 0, Weight: 100.0},
			{ID: 1, U: 1, V: 2, Color: 0, Weight: 90.0},
			{ID: 2, U: 1, V: 2, Color: 1, Weight: 80.0},
			{ID: 3, U: 2, V: 3, Color: 1, Weight: 70.0},
			{ID: 4, U: 0, V: 3, Color: 2, Weight: 60.0},
		},
		"color_caps": map[int]int{
			0: 1,
			1: 1,
			2: 1,
		},
	}
	matroidBody, _ := json.Marshal(matroidPayload)
	resp2, err := http.Post(ts.URL+"/api/matroid/intersect", "application/json", bytes.NewReader(matroidBody))
	if err != nil {
		t.Fatalf("POST /api/matroid/intersect failed: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/matroid/intersect, got %d", resp2.StatusCode)
	}
	var matroidOut struct {
		Intersection matroid.IntersectionResult  `json:"intersection"`
		Greedy       matroid.GreedyMatroidResult `json:"greedy"`
	}
	if err := json.NewDecoder(resp2.Body).Decode(&matroidOut); err != nil {
		t.Fatalf("decode /api/matroid/intersect failed: %v", err)
	}
	if !matroidOut.Intersection.IsForest || matroidOut.Intersection.Rank != 3 {
		t.Fatalf("unexpected Matroid intersection result: %+v", matroidOut)
	}

	// 3. Ukkonen Suffix Tree, Generalized LCS & Eertree (/api/ukkonen/analyze)
	ukkonenPayload := map[string]any{
		"text":    "racecar_consensus_raft_log",
		"pattern": "consensus",
		"documents": []string{
			"racecar_consensus_raft_log",
			"abacaba_consensus_raft_state",
			"level_consensus_raft_commit",
		},
	}
	ukkonenBody, _ := json.Marshal(ukkonenPayload)
	resp3, err := http.Post(ts.URL+"/api/ukkonen/analyze", "application/json", bytes.NewReader(ukkonenBody))
	if err != nil {
		t.Fatalf("POST /api/ukkonen/analyze failed: %v", err)
	}
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/ukkonen/analyze, got %d", resp3.StatusCode)
	}
	var ukkonenOut struct {
		GeneralizedLCS string                `json:"generalized_lcs"`
		Eertree        ukkonen.EertreeResult `json:"eertree"`
	}
	if err := json.NewDecoder(resp3.Body).Decode(&ukkonenOut); err != nil {
		t.Fatalf("decode /api/ukkonen/analyze failed: %v", err)
	}
	if ukkonenOut.GeneralizedLCS != "_consensus_raft_" || ukkonenOut.Eertree.LongestPalindrome != "racecar" {
		t.Fatalf("unexpected Ukkonen GST/Eertree report: %+v", ukkonenOut)
	}

	// 4. Shapley Attribution, Core Stability & Banzhaf Power (/api/shapley/attribute)
	shapleyPayload := map[string]any{
		"players":          []string{"Search", "Social", "Email"},
		"coalition_values": []float64{0, 30, 40, 90, 50, 100, 110, 180},
		"weights":          []float64{45, 35, 20},
		"quota":            51,
	}
	shapleyBody, _ := json.Marshal(shapleyPayload)
	resp4, err := http.Post(ts.URL+"/api/shapley/attribute", "application/json", bytes.NewReader(shapleyBody))
	if err != nil {
		t.Fatalf("POST /api/shapley/attribute failed: %v", err)
	}
	defer resp4.Body.Close()
	if resp4.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/shapley/attribute, got %d", resp4.StatusCode)
	}
	var shapleyOut struct {
		Attribution shapley.ShapleyResult `json:"attribution"`
	}
	if err := json.NewDecoder(resp4.Body).Decode(&shapleyOut); err != nil {
		t.Fatalf("decode /api/shapley/attribute failed: %v", err)
	}
	if !shapleyOut.Attribution.ShapleyInCore || shapleyOut.Attribution.GrandCoalitionV != 180.0 {
		t.Fatalf("unexpected Shapley attribution report: %+v", shapleyOut.Attribution)
	}
}
