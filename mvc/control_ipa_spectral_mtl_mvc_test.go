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
	"github.com/ericsonweah/rawgo/primitives/control"
)

func TestMVCControlKalmanLQRIPABulletproofsSpectralFiedlerAndMTLRobustnessEndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-152-Primitives-E2E")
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

	if app.Control == nil || app.IPA == nil || app.Spectral == nil || app.MTL == nil {
		t.Fatalf("expected Control, IPA, Spectral, and MTL managers to be wired on mvc.App")
	}

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	// 1. Track 1: Control Theory (Discrete Algebraic Riccati Equation LQR Solver)
	lqrBody, _ := json.Marshal(map[string]any{
		"a": [][]float64{{1, 0.1}, {0, 1}},
		"b": [][]float64{{0.005}, {0.1}},
		"q": [][]float64{{1, 0}, {0, 1}},
		"r": [][]float64{{0.1}},
	})
	resp1, err := http.Post(srv.URL+"/api/control/lqr", "application/json", bytes.NewReader(lqrBody))
	if err != nil {
		t.Fatalf("POST /api/control/lqr: %v", err)
	}
	defer resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/control/lqr, got %d", resp1.StatusCode)
	}
	var lqrRes control.LQRResult
	if err := json.NewDecoder(resp1.Body).Decode(&lqrRes); err != nil {
		t.Fatalf("decode control LQR response: %v", err)
	}
	if lqrRes.Residual > 1e-8 || len(lqrRes.GainK) != 1 || len(lqrRes.GainK[0]) != 2 {
		t.Fatalf("unexpected LQR result: %+v", lqrRes)
	}

	// 2. Track 2: Homomorphic Pedersen Vector Commitments & Bulletproofs-Style Recursive IPA
	ipaBody, _ := json.Marshal(map[string]any{
		"a":           []int64{3, 1, 4, 1, 5, 9, 2, 6},
		"b":           []int64{2, 7, 1, 8, 2, 8, 1, 8},
		"range_value": 173,
	})
	resp2, err := http.Post(srv.URL+"/api/ipa/prove", "application/json", bytes.NewReader(ipaBody))
	if err != nil {
		t.Fatalf("POST /api/ipa/prove: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/ipa/prove, got %d", resp2.StatusCode)
	}
	var ipaRes struct {
		InnerProduct int64 `json:"inner_product"`
		Rounds       int   `json:"rounds"`
		Verified     bool  `json:"verified"`
	}
	if err := json.NewDecoder(resp2.Body).Decode(&ipaRes); err != nil {
		t.Fatalf("decode ipa response: %v", err)
	}
	if !ipaRes.Verified || ipaRes.InnerProduct != 157 || ipaRes.Rounds != 3 {
		t.Fatalf("unexpected IPA response: %+v", ipaRes)
	}

	// 3. Track 3: Spectral Graph Theory (Fiedler Vector, Algebraic Connectivity & Cheeger Conductance)
	specBody, _ := json.Marshal(map[string]any{
		"num_nodes": 6,
	})
	resp3, err := http.Post(srv.URL+"/api/spectral/bisect", "application/json", bytes.NewReader(specBody))
	if err != nil {
		t.Fatalf("POST /api/spectral/bisect: %v", err)
	}
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/spectral/bisect, got %d", resp3.StatusCode)
	}
	var specRes struct {
		AlgebraicConnectivity float64 `json:"algebraic_connectivity"`
		Conductance           float64 `json:"conductance"`
		CheegerSatisfied      bool    `json:"cheeger_satisfied"`
	}
	if err := json.NewDecoder(resp3.Body).Decode(&specRes); err != nil {
		t.Fatalf("decode spectral response: %v", err)
	}
	if !specRes.CheegerSatisfied || specRes.AlgebraicConnectivity <= 0 {
		t.Fatalf("unexpected spectral response: %+v", specRes)
	}

	// 4. Track 4: Interval Temporal Logic (Allen's 13 Interval Algebra & MTL Quantitative Robustness)
	mtlBody, _ := json.Marshal(map[string]any{})
	resp4, err := http.Post(srv.URL+"/api/mtl/evaluate", "application/json", bytes.NewReader(mtlBody))
	if err != nil {
		t.Fatalf("POST /api/mtl/evaluate: %v", err)
	}
	defer resp4.Body.Close()
	if resp4.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/mtl/evaluate, got %d", resp4.StatusCode)
	}
	var mtlRes struct {
		AllenConsistent bool    `json:"allen_consistent"`
		AllenRelation   string  `json:"allen_0_2_relation"`
		MTLRobustness   float64 `json:"mtl_robustness"`
		Satisfied       bool    `json:"satisfied"`
	}
	if err := json.NewDecoder(resp4.Body).Decode(&mtlRes); err != nil {
		t.Fatalf("decode mtl response: %v", err)
	}
	if !mtlRes.AllenConsistent || mtlRes.AllenRelation != "Before" || math.Abs(mtlRes.MTLRobustness-8.0) > 1e-9 || !mtlRes.Satisfied {
		t.Fatalf("unexpected MTL response: %+v", mtlRes)
	}
}
