package mvc

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/chordal"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/ergodic"
	"github.com/ericsonweah/rawgo/primitives/kalmansmooth"
	"github.com/ericsonweah/rawgo/primitives/kolmogorov"
)

func TestMVCErgodicKemenyChordalLexBFSKalmanSmoothRTSAndKolmogorovNCDEndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-176-Primitives-E2E")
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

	if app.Ergodic == nil || app.Chordal == nil || app.KalmanSmooth == nil || app.Kolmogorov == nil {
		t.Fatalf("expected Ergodic, Chordal, KalmanSmooth, and Kolmogorov managers to be initialized on mvc.App")
	}

	ts := httptest.NewServer(app.Router)
	defer ts.Close()

	// 1. Ergodic Theory, Kemeny's Constant & Propp-Wilson CFTP (/api/ergodic/analyze)
	ergPayload := map[string]any{
		"transition_matrix": [][]float64{
			{0.50, 0.25, 0.25},
			{0.25, 0.50, 0.25},
			{0.25, 0.25, 0.50},
		},
		"tv_epsilon":   1e-4,
		"cftp_samples": 128,
	}
	ergBody, _ := json.Marshal(ergPayload)
	resp1, err := http.Post(ts.URL+"/api/ergodic/analyze", "application/json", bytes.NewReader(ergBody))
	if err != nil {
		t.Fatalf("POST /api/ergodic/analyze failed: %v", err)
	}
	defer resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/ergodic/analyze, got %d", resp1.StatusCode)
	}
	var ergOut struct {
		ErgodicReport ergodic.ErgodicChainReport `json:"ergodic_report"`
		CFTPSample    ergodic.CFTPSampleResult   `json:"cftp_sample"`
	}
	if err := json.NewDecoder(resp1.Body).Decode(&ergOut); err != nil {
		t.Fatalf("decode /api/ergodic/analyze failed: %v", err)
	}
	if !ergOut.ErgodicReport.IsReversible || ergOut.ErgodicReport.KemenyConstant <= 2.5 || ergOut.CFTPSample.CoalescenceDepth <= 0 {
		t.Fatalf("unexpected Ergodic report: %+v", ergOut)
	}

	// 2. Rose-Tarjan-Lueker LexBFS Chordal Recognition & Clique Tree (/api/chordal/analyze)
	chordPayload := map[string]any{
		"num_vertices": 5,
		"edges": []chordal.Edge{
			{U: 0, V: 1}, {U: 0, V: 2}, {U: 0, V: 3},
			{U: 1, V: 2}, {U: 1, V: 3}, {U: 2, V: 3},
			{U: 4, V: 1}, {U: 4, V: 2}, {U: 4, V: 3},
		},
	}
	chordBody, _ := json.Marshal(chordPayload)
	resp2, err := http.Post(ts.URL+"/api/chordal/analyze", "application/json", bytes.NewReader(chordBody))
	if err != nil {
		t.Fatalf("POST /api/chordal/analyze failed: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/chordal/analyze, got %d", resp2.StatusCode)
	}
	var chordOut chordal.ChordalAnalysisReport
	if err := json.NewDecoder(resp2.Body).Decode(&chordOut); err != nil {
		t.Fatalf("decode /api/chordal/analyze failed: %v", err)
	}
	if !chordOut.IsChordal || chordOut.ChromaticNumberChi != 4 || chordOut.CliqueNumberOmega != 4 {
		t.Fatalf("unexpected Chordal analysis report: %+v", chordOut)
	}

	// 3. Rauch-Tung-Striebel Fixed-Interval Smoother & UKF (/api/kalmansmooth/rts)
	ksPayload := map[string]any{
		"observations":      []float64{0.2, 2.1, 3.9, 6.2, 7.8, 10.1, 12.2, 13.9},
		"dt":                1.0,
		"process_accel_var": 0.05,
		"meas_noise_var":    0.40,
	}
	ksBody, _ := json.Marshal(ksPayload)
	resp3, err := http.Post(ts.URL+"/api/kalmansmooth/rts", "application/json", bytes.NewReader(ksBody))
	if err != nil {
		t.Fatalf("POST /api/kalmansmooth/rts failed: %v", err)
	}
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/kalmansmooth/rts, got %d", resp3.StatusCode)
	}
	var ksOut struct {
		RTS kalmansmooth.RTSSmootherResult `json:"rts"`
		UKF kalmansmooth.UKFStepResult     `json:"ukf"`
	}
	if err := json.NewDecoder(resp3.Body).Decode(&ksOut); err != nil {
		t.Fatalf("decode /api/kalmansmooth/rts failed: %v", err)
	}
	if ksOut.RTS.VarianceReductionPc <= 15.0 || ksOut.UKF.PosteriorVar >= ksOut.UKF.PriorVar {
		t.Fatalf("unexpected KalmanSmooth RTS/UKF result: %+v", ksOut)
	}

	// 4. Lempel-Ziv Complexity, Cilibrasi-Vitányi NCD & Rissanen MDL (/api/kolmogorov/analyze)
	kolPayload := map[string]any{
		"text_x":     "SELECT id, email FROM users WHERE tenant_id = 'acme' ORDER BY id LIMIT 25;",
		"text_y":     "SELECT id, email FROM users WHERE tenant_id = 'beta' ORDER BY id LIMIT 25;",
		"sample_x":   []float64{0.0, 0.5, 1.0, 1.5, 2.0, 2.5, 3.0, 3.5},
		"sample_y":   []float64{1.0, 2.75, 6.0, 10.75, 17.0, 24.75, 34.0, 44.75},
		"max_degree": 3,
	}
	kolBody, _ := json.Marshal(kolPayload)
	resp4, err := http.Post(ts.URL+"/api/kolmogorov/analyze", "application/json", bytes.NewReader(kolBody))
	if err != nil {
		t.Fatalf("POST /api/kolmogorov/analyze failed: %v", err)
	}
	defer resp4.Body.Close()
	if resp4.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/kolmogorov/analyze, got %d", resp4.StatusCode)
	}
	var kolOut struct {
		LZComplexity kolmogorov.LZComplexityReport `json:"lz_complexity"`
		NCDReport    kolmogorov.NCDReport          `json:"ncd_report"`
		MDLReport    kolmogorov.MDLSelectionReport `json:"mdl_report"`
	}
	if err := json.NewDecoder(resp4.Body).Decode(&kolOut); err != nil {
		t.Fatalf("decode /api/kolmogorov/analyze failed: %v", err)
	}
	if kolOut.LZComplexity.PhraseCount <= 0 || kolOut.MDLReport.OptimalDegree != 2 {
		t.Fatalf("unexpected Kolmogorov LZ/NCD/MDL report: %+v", kolOut)
	}
}
