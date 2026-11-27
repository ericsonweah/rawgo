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

func TestMVCPGMBayesianHMMOptHungarianWaveletPHashAndPathORAMPIREndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "rawgo-pgm-opt-wavelet-oram-test")
	cfg.Set("APP_ENV", "testing")
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef")
	cfg.Set("DATA_DIR", t.TempDir())
	cfg.Set("DB_DRIVER", "memory")

	app, err := New(Options{Config: cfg})
	if err != nil {
		t.Fatalf("mvc.New: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer func() { _ = app.Shutdown(context.Background()) }()

	// 1. Verify PGM Variable Elimination & HMM Viterbi endpoint (/api/pgm/infer)
	pgmBody, _ := json.Marshal(map[string]any{
		"evidence_wet_grass": "T",
		"observations":       []int{0, 0, 2, 2},
	})
	reqPGM := httptest.NewRequest(http.MethodPost, "/api/pgm/infer", bytes.NewReader(pgmBody))
	reqPGM.Header.Set("Content-Type", "application/json")
	recPGM := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, recPGM, reqPGM)
	if recPGM.Code != http.StatusOK {
		t.Fatalf("POST /api/pgm/infer status=%d body=%s", recPGM.Code, recPGM.Body.String())
	}
	var pgmResp struct {
		RainPosterior map[string]float64 `json:"rain_posterior"`
		ViterbiPath   []int              `json:"viterbi_path"`
	}
	if err := json.Unmarshal(recPGM.Body.Bytes(), &pgmResp); err != nil {
		t.Fatalf("unmarshal pgmResp: %v", err)
	}
	if math.Abs(pgmResp.RainPosterior["T"]-(0.16038/0.44838)) > 1e-6 || len(pgmResp.ViterbiPath) != 4 {
		t.Fatalf("unexpected pgmResp: %+v", pgmResp)
	}

	// 2. Verify Hungarian O(N^3) Assignment & Simplex QP endpoint (/api/opt/solve)
	optBody, _ := json.Marshal(map[string]any{
		"cost_matrix": [][]float64{
			{90, 75, 75, 80},
			{35, 85, 55, 65},
			{125, 95, 90, 105},
			{45, 110, 95, 115},
		},
		"target_vec": []float64{0.7, 0.3},
	})
	reqOpt := httptest.NewRequest(http.MethodPost, "/api/opt/solve", bytes.NewReader(optBody))
	reqOpt.Header.Set("Content-Type", "application/json")
	recOpt := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, recOpt, reqOpt)
	if recOpt.Code != http.StatusOK {
		t.Fatalf("POST /api/opt/solve status=%d body=%s", recOpt.Code, recOpt.Body.String())
	}

	// 3. Verify Daubechies-D4 Wavelet & DCT Perceptual Hash endpoint (/api/wavelet/transform)
	gA := make([][]float64, 8)
	gB := make([][]float64, 8)
	for r := 0; r < 8; r++ {
		gA[r] = make([]float64, 8)
		gB[r] = make([]float64, 8)
		for c := 0; c < 8; c++ {
			v := 100.0 + math.Sin(float64(r*r+c))*40.0 + math.Cos(float64(r+c*c))*30.0
			gA[r][c] = v
			gB[r][c] = v*1.02 + 2.0
		}
	}
	wavBody, _ := json.Marshal(map[string]any{
		"signal": []float64{2, 4, 8, 10, 6, 4, 2, 2},
		"grid_a": gA,
		"grid_b": gB,
	})
	reqWav := httptest.NewRequest(http.MethodPost, "/api/wavelet/transform", bytes.NewReader(wavBody))
	reqWav.Header.Set("Content-Type", "application/json")
	recWav := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, recWav, reqWav)
	if recWav.Code != http.StatusOK {
		t.Fatalf("POST /api/wavelet/transform status=%d body=%s", recWav.Code, recWav.Body.String())
	}
	var wavResp struct {
		HammingDistance int `json:"hamming_distance"`
	}
	if err := json.Unmarshal(recWav.Body.Bytes(), &wavResp); err != nil {
		t.Fatalf("unmarshal wavResp: %v", err)
	}
	if wavResp.HammingDistance > 4 {
		t.Fatalf("unexpected wavResp HammingDistance=%d", wavResp.HammingDistance)
	}

	// 4. Verify Stefanov Path ORAM, 2-Server PIR & SSE endpoint (/api/oram/access)
	oramBody, _ := json.Marshal(map[string]any{
		"block_id":   5,
		"value":      "confidential-payload-05",
		"pir_target": 1,
		"keyword":    "clearance:alpha",
		"doc_id":     "doc-500",
	})
	reqORAM := httptest.NewRequest(http.MethodPost, "/api/oram/access", bytes.NewReader(oramBody))
	reqORAM.Header.Set("Content-Type", "application/json")
	recORAM := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, recORAM, reqORAM)
	if recORAM.Code != http.StatusOK {
		t.Fatalf("POST /api/oram/access status=%d body=%s", recORAM.Code, recORAM.Body.String())
	}
	var oramResp struct {
		ORAMValue string   `json:"oram_value"`
		SSEHits   []string `json:"sse_hits"`
	}
	if err := json.Unmarshal(recORAM.Body.Bytes(), &oramResp); err != nil {
		t.Fatalf("unmarshal oramResp: %v", err)
	}
	if oramResp.ORAMValue != "confidential-payload-05" || len(oramResp.SSEHits) != 1 || oramResp.SSEHits[0] != "doc-500" {
		t.Fatalf("unexpected oramResp: %+v", oramResp)
	}
}
