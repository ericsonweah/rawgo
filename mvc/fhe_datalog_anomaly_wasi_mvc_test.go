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

func TestMVCPaillierFHEDatalogFixpointHoltWintersAnomalyAndWASISandboxEndToEnd(t *testing.T) {
	tmpDir := t.TempDir()
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-116-Primitives-Suite")
	cfg.Set("APP_ENV", "testing")
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef")
	cfg.Set("DATA_DIR", tmpDir)
	app, err := New(Options{
		Config:  cfg,
		DataDir: tmpDir,
	})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer func() { _ = app.Shutdown(context.Background()) }()

	if len(IntegratedPrimitives()) < 116 {
		t.Fatalf("expected at least 116 integrated primitives, got %d", len(IntegratedPrimitives()))
	}

	// 1. Track 1: Paillier Additive & Linear Homomorphic Encryption (`app.FHE`)
	// Evaluate 2 * 1500 + 3 * (-400) + 50 = 3000 - 1200 + 50 = 1850 on encrypted ciphertexts
	fheBody, _ := json.Marshal(map[string]any{
		"values":  []int64{1500, -400},
		"weights": []int64{2, 3},
		"bias":    int64(50),
	})
	fheReq := httptest.NewRequest(http.MethodPost, "/api/fhe/linear", bytes.NewReader(fheBody))
	fheReq.Header.Set("Content-Type", "application/json")
	fheRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, fheRec, fheReq)
	if fheRec.Code != http.StatusOK {
		t.Fatalf("POST /api/fhe/linear status=%d body=%s", fheRec.Code, fheRec.Body.String())
	}
	var fheResp map[string]any
	_ = json.Unmarshal(fheRec.Body.Bytes(), &fheResp)
	if int64(fheResp["decrypted_result"].(float64)) != 1850 {
		t.Fatalf("expected homomorphic linear result 1850, got %+v", fheResp)
	}

	// 2. Track 2: Declarative Datalog Semi-Naive Stratified Fixpoint Engine (`app.Datalog`)
	dlBody, _ := json.Marshal(map[string]any{
		"program": `
			link("n1", "n2").
			link("n2", "n3").
			link("n3", "n4").
			quarantined("n4").
			path(X, Y) :- link(X, Y).
			path(X, Z) :- link(X, Y), path(Y, Z).
			safe_path(X, Y) :- path(X, Y), not quarantined(Y).
		`,
		"query": `safe_path("n1", Dest)`,
	})
	dlReq := httptest.NewRequest(http.MethodPost, "/api/datalog/query", bytes.NewReader(dlBody))
	dlReq.Header.Set("Content-Type", "application/json")
	dlRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, dlRec, dlReq)
	if dlRec.Code != http.StatusOK {
		t.Fatalf("POST /api/datalog/query status=%d body=%s", dlRec.Code, dlRec.Body.String())
	}
	var dlResp map[string]any
	_ = json.Unmarshal(dlRec.Body.Bytes(), &dlResp)
	if int(dlResp["count"].(float64)) != 2 {
		t.Fatalf("expected 2 safe_path bindings (n2, n3; excluding quarantined n4), got %+v", dlResp)
	}

	// 3. Track 3: Holt-Winters & Seasonal Hybrid ESD Time-Series Anomaly Detector (`app.Anomaly`)
	season := []float64{10, 20, 35, 20, 10, 5}
	series := make([]float64, 36)
	for i := range series {
		series[i] = 100.0 + season[i%6]
	}
	series[25] = 420.0 // spike at index 25
	anomBody, _ := json.Marshal(map[string]any{
		"series":        series,
		"season_length": 6,
		"max_anomalies": 3,
		"z_threshold":   3.5,
	})
	anomReq := httptest.NewRequest(http.MethodPost, "/api/anomaly/detect", bytes.NewReader(anomBody))
	anomReq.Header.Set("Content-Type", "application/json")
	anomRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, anomRec, anomReq)
	if anomRec.Code != http.StatusOK {
		t.Fatalf("POST /api/anomaly/detect status=%d body=%s", anomRec.Code, anomRec.Body.String())
	}
	var anomResp map[string]any
	_ = json.Unmarshal(anomRec.Body.Bytes(), &anomResp)
	esdList := anomResp["seasonal_esd_outliers"].([]any)
	if len(esdList) != 1 {
		t.Fatalf("expected 1 seasonal ESD outlier at index 25, got %+v", anomResp)
	}

	// 4. Track 4: WASI Preview1 Capability Sandbox & Path-Traversal Confinement (`app.WASI`)
	escapeBody, _ := json.Marshal(map[string]any{
		"rel_path": "../../etc/passwd",
		"content":  "exploit",
	})
	escapeReq := httptest.NewRequest(http.MethodPost, "/api/wasi/exec-vfs", bytes.NewReader(escapeBody))
	escapeReq.Header.Set("Content-Type", "application/json")
	escapeRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, escapeRec, escapeReq)
	if escapeRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden (ENOTCAPABLE) on WASI path traversal, got %d (%s)", escapeRec.Code, escapeRec.Body.String())
	}

	validBody, _ := json.Marshal(map[string]any{
		"rel_path": "artifacts/result.txt",
		"content":  "verified-wasi-vfs",
	})
	validReq := httptest.NewRequest(http.MethodPost, "/api/wasi/exec-vfs", bytes.NewReader(validBody))
	validReq.Header.Set("Content-Type", "application/json")
	validRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, validRec, validReq)
	if validRec.Code != http.StatusOK {
		t.Fatalf("POST /api/wasi/exec-vfs status=%d body=%s", validRec.Code, validRec.Body.String())
	}
}
