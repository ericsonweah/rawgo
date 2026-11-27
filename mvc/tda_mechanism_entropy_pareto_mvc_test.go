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
)

func TestMVCTDAPersistentHomologyVCGMechanismRANSEntropyAndNSGA2ParetoEndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-132-Primitives-E2E")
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

	if app.TDA == nil || app.Mechanism == nil || app.Entropy == nil || app.Pareto == nil {
		t.Fatalf("expected TDA, Mechanism, Entropy, and Pareto managers to be initialized on App")
	}

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	// 1. TDA Persistent Homology & Takens Regime E2E
	tdaResp, err := http.Post(srv.URL+"/api/tda/analyze", "application/json", bytes.NewReader([]byte(`{"max_radius":1.8,"scale":0.75}`)))
	if err != nil {
		t.Fatalf("POST /api/tda/analyze failed: %v", err)
	}
	defer tdaResp.Body.Close()
	if tdaResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /api/tda/analyze, got %d", tdaResp.StatusCode)
	}
	var tdaOut struct {
		BettiAtScale []int `json:"betti_at_scale"`
		TakensRegime struct {
			IsPeriodicAttractor bool `json:"is_periodic_attractor"`
		} `json:"takens_regime"`
	}
	if err := json.NewDecoder(tdaResp.Body).Decode(&tdaOut); err != nil {
		t.Fatalf("decode /api/tda/analyze failed: %v", err)
	}
	if len(tdaOut.BettiAtScale) != 2 || tdaOut.BettiAtScale[0] != 1 || tdaOut.BettiAtScale[1] != 1 || !tdaOut.TakensRegime.IsPeriodicAttractor {
		t.Fatalf("unexpected TDA output: %+v", tdaOut)
	}

	// 2. Mechanism VCG Combinatorial Auction, Gale-Shapley & Myerson E2E
	mechResp, err := http.Post(srv.URL+"/api/mechanism/clear", "application/json", bytes.NewReader([]byte(`{"num_items":2}`)))
	if err != nil {
		t.Fatalf("POST /api/mechanism/clear failed: %v", err)
	}
	defer mechResp.Body.Close()
	if mechResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /api/mechanism/clear, got %d", mechResp.StatusCode)
	}
	var mechOut struct {
		VCGResult struct {
			SocialWelfare float64 `json:"social_welfare"`
			TotalRevenue  float64 `json:"total_revenue"`
		} `json:"vcg_result"`
		GaleShapley struct {
			BlockingPairs int `json:"blocking_pairs"`
		} `json:"gale_shapley"`
		MyersonResult struct {
			WinnerID string  `json:"winner_id"`
			Payment  float64 `json:"payment"`
		} `json:"myerson_result"`
	}
	if err := json.NewDecoder(mechResp.Body).Decode(&mechOut); err != nil {
		t.Fatalf("decode /api/mechanism/clear failed: %v", err)
	}
	if mechOut.VCGResult.SocialWelfare != 130.0 || mechOut.VCGResult.TotalRevenue != 90.0 || mechOut.GaleShapley.BlockingPairs != 0 || mechOut.MyersonResult.WinnerID != "enterprise-1" {
		t.Fatalf("unexpected Mechanism output: %+v", mechOut)
	}

	// 3. Entropy rANS, Canonical Huffman & LZ77 E2E
	entResp, err := http.Post(srv.URL+"/api/entropy/compress", "application/json", bytes.NewReader([]byte(`{}`)))
	if err != nil {
		t.Fatalf("POST /api/entropy/compress failed: %v", err)
	}
	defer entResp.Body.Close()
	if entResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /api/entropy/compress, got %d", entResp.StatusCode)
	}
	var entOut struct {
		RawBytes      int  `json:"raw_bytes"`
		RANSBytes     int  `json:"rans_bytes"`
		LZ77RANSBytes int  `json:"lz77_rans_bytes"`
		LosslessOK    bool `json:"lossless_ok"`
	}
	if err := json.NewDecoder(entResp.Body).Decode(&entOut); err != nil {
		t.Fatalf("decode /api/entropy/compress failed: %v", err)
	}
	if !entOut.LosslessOK || entOut.RANSBytes >= entOut.RawBytes || entOut.LZ77RANSBytes >= entOut.RANSBytes {
		t.Fatalf("unexpected Entropy output: %+v", entOut)
	}

	// 4. Pareto NSGA-II & Rollout Ranking E2E
	parResp, err := http.Post(srv.URL+"/api/pareto/optimize", "application/json", bytes.NewReader([]byte(`{"pop_size":36,"generations":30}`)))
	if err != nil {
		t.Fatalf("POST /api/pareto/optimize failed: %v", err)
	}
	defer parResp.Body.Close()
	if parResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from /api/pareto/optimize, got %d", parResp.StatusCode)
	}
	var parOut struct {
		Rank0Count    int     `json:"rank0_count"`
		Hypervolume2D float64 `json:"hypervolume_2d"`
	}
	if err := json.NewDecoder(parResp.Body).Decode(&parOut); err != nil {
		t.Fatalf("decode /api/pareto/optimize failed: %v", err)
	}
	if parOut.Rank0Count < 8 || parOut.Hypervolume2D < 11.0 {
		t.Fatalf("unexpected Pareto output: %+v", parOut)
	}
}
