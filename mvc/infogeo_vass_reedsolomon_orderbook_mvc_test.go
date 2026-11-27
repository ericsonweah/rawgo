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
)

func TestMVCInfoGeoAmariVASSKarpMillerReedSolomonForneyAndOrderBookAlmgrenChrissEndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-156-Primitives-E2E")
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

	if app.InfoGeo == nil || app.VASS == nil || app.ReedSolomon == nil || app.OrderBook == nil {
		t.Fatalf("expected InfoGeo, VASS, ReedSolomon, and OrderBook managers to be wired on mvc.App")
	}

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	// 1. Track 1: Information Geometry (Fisher-Rao Geodesic & Amari Alpha-Divergence)
	igBody, _ := json.Marshal(map[string]any{
		"p":     []float64{0.7, 0.2, 0.1},
		"q":     []float64{0.1, 0.3, 0.6},
		"alpha": 0.5,
	})
	resp1, err := http.Post(srv.URL+"/api/infogeo/analyze", "application/json", bytes.NewReader(igBody))
	if err != nil {
		t.Fatalf("POST /api/infogeo/analyze: %v", err)
	}
	defer resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/infogeo/analyze, got %d", resp1.StatusCode)
	}
	var igRes struct {
		GaussianFR float64   `json:"gaussian_fisher_rao"`
		SimplexFR  float64   `json:"simplex_fisher_rao"`
		AlphaDiv   float64   `json:"alpha_divergence"`
		Midpoint   []float64 `json:"geodesic_midpoint"`
	}
	if err := json.NewDecoder(resp1.Body).Decode(&igRes); err != nil {
		t.Fatalf("decode infogeo response: %v", err)
	}
	if igRes.GaussianFR <= 0 || igRes.SimplexFR <= 0 || igRes.AlphaDiv <= 0 || len(igRes.Midpoint) != 3 {
		t.Fatalf("unexpected infogeo response: %+v", igRes)
	}

	// 2. Track 2: Petri-Net / VASS Karp-Miller Coverability Tree & Farkas Place Invariants
	vassBody, _ := json.Marshal(map[string]any{})
	resp2, err := http.Post(srv.URL+"/api/vass/verify", "application/json", bytes.NewReader(vassBody))
	if err != nil {
		t.Fatalf("POST /api/vass/verify: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/vass/verify, got %d", resp2.StatusCode)
	}
	var vassRes struct {
		Bounded      bool    `json:"bounded"`
		DeadlockFree bool    `json:"deadlock_free"`
		PlaceBounds  []int   `json:"place_bounds"`
		Invariants   [][]int `json:"place_invariants"`
	}
	if err := json.NewDecoder(resp2.Body).Decode(&vassRes); err != nil {
		t.Fatalf("decode vass response: %v", err)
	}
	if !vassRes.Bounded || !vassRes.DeadlockFree || len(vassRes.Invariants) < 2 {
		t.Fatalf("unexpected vass response: %+v", vassRes)
	}

	// 3. Track 3: Reed-Solomon GF(2^8) Berlekamp-Massey, Chien Search & Forney Error Correction
	rsBody, _ := json.Marshal(map[string]any{
		"message":        "RawGo-156-ReedSolomon-Payload",
		"parity_symbols": 10,
	})
	resp3, err := http.Post(srv.URL+"/api/reedsolomon/repair", "application/json", bytes.NewReader(rsBody))
	if err != nil {
		t.Fatalf("POST /api/reedsolomon/repair: %v", err)
	}
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/reedsolomon/repair, got %d", resp3.StatusCode)
	}
	var rsRes struct {
		RecoveredMessage   string `json:"recovered_message"`
		CorrectedPositions []int  `json:"corrected_positions"`
	}
	if err := json.NewDecoder(resp3.Body).Decode(&rsRes); err != nil {
		t.Fatalf("decode reedsolomon response: %v", err)
	}
	if rsRes.RecoveredMessage != "RawGo-156-ReedSolomon-Payload" || len(rsRes.CorrectedPositions) != 2 {
		t.Fatalf("unexpected reedsolomon response: %+v", rsRes)
	}

	// 4. Track 4: Price-Time Priority LOB, Kyle's Lambda & Almgren-Chriss Optimal Execution
	obBody, _ := json.Marshal(map[string]any{
		"symbol":         "RAW-USD",
		"initial_shares": 10000.0,
		"risk_aversion":  0.5,
	})
	resp4, err := http.Post(srv.URL+"/api/orderbook/match", "application/json", bytes.NewReader(obBody))
	if err != nil {
		t.Fatalf("POST /api/orderbook/match: %v", err)
	}
	defer resp4.Body.Close()
	if resp4.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/orderbook/match, got %d", resp4.StatusCode)
	}
	var obRes struct {
		KyleLambda float64 `json:"kyle_lambda"`
		Metrics    struct {
			VWAP float64 `json:"vwap"`
		} `json:"metrics"`
	}
	if err := json.NewDecoder(resp4.Body).Decode(&obRes); err != nil {
		t.Fatalf("decode orderbook response: %v", err)
	}
	if math.Abs(obRes.KyleLambda-0.025) > 1e-9 || math.Abs(obRes.Metrics.VWAP-10100.0) > 1e-6 {
		t.Fatalf("unexpected orderbook response: %+v", obRes)
	}
}
