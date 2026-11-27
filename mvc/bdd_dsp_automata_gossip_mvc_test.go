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

func TestMVCROBDDProverCooleyTukeyFFTAhoCorasickSAMAndSWIMGossipEndToEnd(t *testing.T) {
	cfg := config.New()
	cfg.Set("APP_NAME", "rawgo-bdd-dsp-automata-gossip-test")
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

	// 1. Verify ROBDD Equivalence Prover & #SAT endpoint (/api/bdd/prove)
	bddBody, _ := json.Marshal(map[string]any{
		"formula_a": "(x & y) | (z & (x ^ y))",
		"formula_b": "(x & y) | (y & z) | (x & z)",
	})
	reqBDD := httptest.NewRequest(http.MethodPost, "/api/bdd/prove", bytes.NewReader(bddBody))
	reqBDD.Header.Set("Content-Type", "application/json")
	recBDD := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, recBDD, reqBDD)
	if recBDD.Code != http.StatusOK {
		t.Fatalf("POST /api/bdd/prove status=%d body=%s", recBDD.Code, recBDD.Body.String())
	}
	var bddResp struct {
		Equivalent bool   `json:"equivalent"`
		SatCountA  uint64 `json:"sat_count_a"`
		SatCountB  uint64 `json:"sat_count_b"`
	}
	if err := json.Unmarshal(recBDD.Body.Bytes(), &bddResp); err != nil {
		t.Fatalf("unmarshal bddResp: %v", err)
	}
	if !bddResp.Equivalent || bddResp.SatCountA != 4 || bddResp.SatCountB != 4 {
		t.Fatalf("unexpected bddResp: %+v", bddResp)
	}

	// 2. Verify Cooley-Tukey FFT & Kalman Filter endpoint (/api/dsp/analyze)
	sig := make([]float64, 64)
	for i := 0; i < 64; i++ {
		tm := float64(i) / 64.0
		sig[i] = 5.0 * math.Sin(2.0*math.Pi*8.0*tm)
	}
	dspBody, _ := json.Marshal(map[string]any{
		"signal":         sig,
		"sample_rate_hz": 64.0,
		"top_k":          1,
	})
	reqDSP := httptest.NewRequest(http.MethodPost, "/api/dsp/analyze", bytes.NewReader(dspBody))
	reqDSP.Header.Set("Content-Type", "application/json")
	recDSP := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, recDSP, reqDSP)
	if recDSP.Code != http.StatusOK {
		t.Fatalf("POST /api/dsp/analyze status=%d body=%s", recDSP.Code, recDSP.Body.String())
	}

	// 3. Verify Aho-Corasick & Blumer Suffix Automaton endpoint (/api/automata/scan)
	autoBody, _ := json.Marshal(map[string]any{
		"patterns": []string{"union select", "script"},
		"text":     "id=1 union select * from accounts <script>",
		"other":    "audit: union select * from logs",
	})
	reqAuto := httptest.NewRequest(http.MethodPost, "/api/automata/scan", bytes.NewReader(autoBody))
	reqAuto.Header.Set("Content-Type", "application/json")
	recAuto := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, recAuto, reqAuto)
	if recAuto.Code != http.StatusOK {
		t.Fatalf("POST /api/automata/scan status=%d body=%s", recAuto.Code, recAuto.Body.String())
	}
	var autoResp struct {
		LCSLength int `json:"lcs_length"`
	}
	if err := json.Unmarshal(recAuto.Body.Bytes(), &autoResp); err != nil {
		t.Fatalf("unmarshal autoResp: %v", err)
	}
	if autoResp.LCSLength < len(" union select * from ") {
		t.Fatalf("unexpected LCSLength=%d", autoResp.LCSLength)
	}

	// 4. Verify SWIM Phi-Accrual & Merkle Anti-Entropy endpoint (/api/gossip/sync)
	gossipBody, _ := json.Marshal(map[string]any{
		"peer_id":        "peer-alpha",
		"heartbeats_ms":  []int64{0, 100, 200, 300, 400, 500},
		"evaluate_at_ms": 1400,
		"entries": []map[string]any{
			{"key": "cluster:epoch", "value": "42", "timestamp_ns": 1000, "origin_node": "peer-alpha"},
		},
	})
	reqGos := httptest.NewRequest(http.MethodPost, "/api/gossip/sync", bytes.NewReader(gossipBody))
	reqGos.Header.Set("Content-Type", "application/json")
	recGos := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, recGos, reqGos)
	if recGos.Code != http.StatusOK {
		t.Fatalf("POST /api/gossip/sync status=%d body=%s", recGos.Code, recGos.Body.String())
	}
	var gosResp struct {
		Phi           float64 `json:"phi"`
		MergedEntries int     `json:"merged_entries"`
		MerkleRoot    string  `json:"merkle_root"`
	}
	if err := json.Unmarshal(recGos.Body.Bytes(), &gosResp); err != nil {
		t.Fatalf("unmarshal gosResp: %v", err)
	}
	if gosResp.Phi < 8.0 || gosResp.MergedEntries != 1 || len(gosResp.MerkleRoot) != 64 {
		t.Fatalf("unexpected gosResp: %+v", gosResp)
	}
}
