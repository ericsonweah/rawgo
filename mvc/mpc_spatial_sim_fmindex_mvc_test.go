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

func TestMVCBeaverMPCHilbertRTreeErlangCSimAndFMIndexMyersEndToEnd(t *testing.T) {
	tmpDir := t.TempDir()
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-120-Primitives-Suite")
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

	if len(IntegratedPrimitives()) < 120 {
		t.Fatalf("expected at least 120 integrated primitives, got %d", len(IntegratedPrimitives()))
	}

	// 1. Track 1: Beaver-Triple Secret-Shared MPC (`app.MPC`)
	mpcBody, _ := json.Marshal(map[string]any{
		"x":       uint64(350),
		"y":       uint64(40),
		"parties": 4,
	})
	mpcReq := httptest.NewRequest(http.MethodPost, "/api/mpc/multiply", bytes.NewReader(mpcBody))
	mpcReq.Header.Set("Content-Type", "application/json")
	mpcRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, mpcRec, mpcReq)
	if mpcRec.Code != http.StatusOK {
		t.Fatalf("POST /api/mpc/multiply status=%d body=%s", mpcRec.Code, mpcRec.Body.String())
	}
	var mpcResp map[string]any
	_ = json.Unmarshal(mpcRec.Body.Bytes(), &mpcResp)
	if uint64(mpcResp["reconstructed"].(float64)) != 14000 {
		t.Fatalf("expected reconstructed MPC product 14000, got %+v", mpcResp)
	}

	// 2. Track 2: Sutherland-Hodgman Polygon Clipping & Ear-Clipping Triangulation (`app.Spatial`)
	spatialBody, _ := json.Marshal(map[string]any{
		"polygon": []map[string]float64{
			{"x": 0, "y": 0},
			{"x": 10, "y": 0},
			{"x": 10, "y": 10},
			{"x": 0, "y": 10},
		},
		"clip_rect": map[string]float64{
			"min_x": 0, "min_y": 0,
			"max_x": 6, "max_y": 6,
		},
	})
	spatialReq := httptest.NewRequest(http.MethodPost, "/api/spatial/clip-triangulate", bytes.NewReader(spatialBody))
	spatialReq.Header.Set("Content-Type", "application/json")
	spatialRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, spatialRec, spatialReq)
	if spatialRec.Code != http.StatusOK {
		t.Fatalf("POST /api/spatial/clip-triangulate status=%d body=%s", spatialRec.Code, spatialRec.Body.String())
	}
	var spatialResp map[string]any
	_ = json.Unmarshal(spatialRec.Body.Bytes(), &spatialResp)
	if spatialResp["clipped_area"].(float64) != 36.0 || int(spatialResp["triangle_count"].(float64)) != 2 {
		t.Fatalf("expected clipped_area=36.0 and triangle_count=2, got %+v", spatialResp)
	}

	// 3. Track 3: Erlang-C M/M/c Analytical & Discrete-Event Queueing Simulator (`app.Sim`)
	simBody, _ := json.Marshal(map[string]any{
		"arrival_rate":  8.0,
		"service_rate":  5.0,
		"servers":       2,
		"max_customers": 1000,
	})
	simReq := httptest.NewRequest(http.MethodPost, "/api/sim/mmc", bytes.NewReader(simBody))
	simReq.Header.Set("Content-Type", "application/json")
	simRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, simRec, simReq)
	if simRec.Code != http.StatusOK {
		t.Fatalf("POST /api/sim/mmc status=%d body=%s", simRec.Code, simRec.Body.String())
	}

	// 4. Track 4: Ferragina-Manzini FM-Index & Myers Bit-Parallel Substring Search (`app.FMIndex`)
	fmBody, _ := json.Marshal(map[string]any{
		"corpus":        "alpha::beta::gamma::beta::delta",
		"pattern":       "beta",
		"max_edit_dist": 1,
	})
	fmReq := httptest.NewRequest(http.MethodPost, "/api/fmindex/search", bytes.NewReader(fmBody))
	fmReq.Header.Set("Content-Type", "application/json")
	fmRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, fmRec, fmReq)
	if fmRec.Code != http.StatusOK {
		t.Fatalf("POST /api/fmindex/search status=%d body=%s", fmRec.Code, fmRec.Body.String())
	}
	var fmResp map[string]any
	_ = json.Unmarshal(fmRec.Body.Bytes(), &fmResp)
	if int(fmResp["exact_count"].(float64)) != 2 {
		t.Fatalf("expected exact_count=2 for 'beta', got %+v", fmResp)
	}
}
