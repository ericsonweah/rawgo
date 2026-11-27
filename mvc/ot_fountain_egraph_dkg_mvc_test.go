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
	"github.com/ericsonweah/rawgo/primitives/ot"
)

func TestMVCOTSinkhornFountainLubyEGraphSaturationAndFeldmanDKGEndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-144-Primitives-E2E")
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

	if app.OT == nil || app.Fountain == nil || app.EGraph == nil || app.DKG == nil {
		t.Fatalf("expected OT, Fountain, EGraph, and DKG managers to be wired on mvc.App")
	}

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	// 1. Track 1: Optimal Transport (Sinkhorn-Knopp) & Fisher-Rao Information Geometry
	otBody, _ := json.Marshal(map[string]any{
		"a":       []float64{0.5, 0.5, 0.0, 0.0},
		"b":       []float64{0.0, 0.0, 0.5, 0.5},
		"epsilon": 0.01,
	})
	resp1, err := http.Post(srv.URL+"/api/ot/sinkhorn", "application/json", bytes.NewReader(otBody))
	if err != nil {
		t.Fatalf("POST /api/ot/sinkhorn: %v", err)
	}
	defer resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/ot/sinkhorn, got %d", resp1.StatusCode)
	}
	var otRes ot.SinkhornResult
	if err := json.NewDecoder(resp1.Body).Decode(&otRes); err != nil {
		t.Fatalf("decode ot response: %v", err)
	}
	if math.Abs(otRes.TransportCost-2.0) > 1e-3 {
		t.Fatalf("expected Sinkhorn transport cost ~ 2.0, got %.6f", otRes.TransportCost)
	}

	// 2. Track 2: Luby Transform Rateless Fountain Coding over Lossy Erasure Channel
	fnBody, _ := json.Marshal(map[string]any{
		"payload":     "RawGo-144-Luby-Transform-Rateless-Fountain-Codec-Verification!",
		"block_size":  8,
		"drop_stride": 3,
	})
	resp2, err := http.Post(srv.URL+"/api/fountain/simulate", "application/json", bytes.NewReader(fnBody))
	if err != nil {
		t.Fatalf("POST /api/fountain/simulate: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/fountain/simulate, got %d", resp2.StatusCode)
	}
	var fnRes struct {
		Recovered  string `json:"recovered"`
		ExactMatch bool   `json:"exact_match"`
	}
	if err := json.NewDecoder(resp2.Body).Decode(&fnRes); err != nil {
		t.Fatalf("decode fountain response: %v", err)
	}
	if !fnRes.ExactMatch {
		t.Fatalf("expected exact fountain recovery, got %+v", fnRes)
	}

	// 3. Track 3: E-Graph Congruence Closure, Equality Saturation & Cost-Optimal Extraction
	egBody, _ := json.Marshal(map[string]any{
		"expr": "(+ (/ (* a 2) 2) (- b b))",
	})
	resp3, err := http.Post(srv.URL+"/api/egraph/optimize", "application/json", bytes.NewReader(egBody))
	if err != nil {
		t.Fatalf("POST /api/egraph/optimize: %v", err)
	}
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/egraph/optimize, got %d", resp3.StatusCode)
	}
	var egRes struct {
		Optimal string  `json:"optimal"`
		Cost    float64 `json:"cost"`
	}
	if err := json.NewDecoder(resp3.Body).Decode(&egRes); err != nil {
		t.Fatalf("decode egraph response: %v", err)
	}
	if egRes.Optimal != "a" || egRes.Cost != 1.0 {
		t.Fatalf("expected optimal expression 'a' with cost 1.0, got %+v", egRes)
	}

	// 4. Track 4: Joint-Feldman DKG & 3-of-5 Threshold Schnorr Signing
	dkgBody, _ := json.Marshal(map[string]any{
		"threshold": 3,
		"nodes":     5,
		"message":   "rawgo-144-threshold-schnorr-epoch-commit",
	})
	resp4, err := http.Post(srv.URL+"/api/dkg/sign", "application/json", bytes.NewReader(dkgBody))
	if err != nil {
		t.Fatalf("POST /api/dkg/sign: %v", err)
	}
	defer resp4.Body.Close()
	if resp4.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/dkg/sign, got %d", resp4.StatusCode)
	}
	var dkgRes struct {
		SignatureVerified bool `json:"signature_verified"`
	}
	if err := json.NewDecoder(resp4.Body).Decode(&dkgRes); err != nil {
		t.Fatalf("decode dkg response: %v", err)
	}
	if !dkgRes.SignatureVerified {
		t.Fatalf("expected verified threshold Schnorr signature, got %+v", dkgRes)
	}
}
