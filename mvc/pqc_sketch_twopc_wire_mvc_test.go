package mvc

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/rpc"
	"github.com/ericsonweah/rawgo/primitives/twopc"
	"github.com/ericsonweah/rawgo/primitives/wire"
)

func TestMVCPostQuantumLatticeCryptoProbabilisticSketchesTwoPhaseCommitAndZeroCopyWireEndToEnd(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-104-Primitives-Suite")
	cfg.Set("APP_ENV", "testing")
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef")
	cfg.Set("DATA_DIR", tmpDir)
	app, err := New(Options{
		DataDir: tmpDir,
		Config:  cfg,
	})
	if err != nil {
		t.Fatalf("mvc.New failed: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer func() { _ = app.Shutdown(ctx) }()

	if len(IntegratedPrimitives()) < 104 {
		t.Fatalf("expected >= 104 IntegratedPrimitives, got %d", len(IntegratedPrimitives()))
	}

	// =========================================================================
	// 1. Post-Quantum Lattice Cryptography (ML-KEM / Lattice Signatures + Hybrid KDF)
	// =========================================================================
	ct, hybridEnc, err := app.PQC.EncapsulateHybrid([]byte("classical-x25519-shared-secret"), "rawgo-mesh-session")
	if err != nil {
		t.Fatalf("EncapsulateHybrid failed: %v", err)
	}
	hybridDec, err := app.PQC.DecapsulateHybrid(ct, []byte("classical-x25519-shared-secret"), "rawgo-mesh-session")
	if err != nil || hybridEnc != hybridDec {
		t.Fatalf("hybrid PQC decapsulation mismatch: enc=%x dec=%x err=%v", hybridEnc, hybridDec, err)
	}

	signBody, _ := json.Marshal(map[string]any{
		"message": "quantum-resistant-checkpoint-104",
	})
	signReq := httptest.NewRequest(http.MethodPost, "/api/pqc/sign", bytes.NewReader(signBody))
	signReq.Header.Set("Content-Type", "application/json")
	signRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, signRec, signReq)
	if signRec.Code != http.StatusOK {
		t.Fatalf("POST /api/pqc/sign status=%d body=%s", signRec.Code, signRec.Body.String())
	}
	var signResp struct {
		Verified bool `json:"verified"`
	}
	if err := json.Unmarshal(signRec.Body.Bytes(), &signResp); err != nil || !signResp.Verified {
		t.Fatalf("expected PQC signature verified=true, got %+v (err=%v)", signResp, err)
	}

	// =========================================================================
	// 2. Probabilistic Data Structures & Analytics Sketch Rollup
	// =========================================================================
	obsBody, _ := json.Marshal(map[string]any{
		"metric": "checkout_latency",
		"keys":   []string{"u1", "u2", "u3", "u1", "u4"},
		"values": []float64{10, 20, 30, 40, 50, 95},
	})
	obsReq := httptest.NewRequest(http.MethodPost, "/api/sketch/observe", bytes.NewReader(obsBody))
	obsReq.Header.Set("Content-Type", "application/json")
	obsRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, obsRec, obsReq)
	if obsRec.Code != http.StatusOK {
		t.Fatalf("POST /api/sketch/observe status=%d body=%s", obsRec.Code, obsRec.Body.String())
	}
	if !app.Sketch.Cuckoo().Lookup("u1") || app.Sketch.CountMin().Estimate("u1") < 2 {
		t.Fatalf("expected Cuckoo and CountMinSketch to record u1")
	}

	// Verify Analytics ComputeTableSketchSummary integration
	for i := 1; i <= 20; i++ {
		_ = app.Analytics.Upsert("rpc_calls", map[string]any{
			"id":     i,
			"caller": i % 5,
			"ms":     float64(i * 5),
		})
	}
	sketchSum, err := app.Analytics.ComputeTableSketchSummary("rpc_calls", "caller", "ms")
	if err != nil || sketchSum.ApproxDistinct == 0 || sketchSum.P95 < 80 {
		t.Fatalf("unexpected Analytics ComputeTableSketchSummary: %+v (err=%v)", sketchSum, err)
	}

	// =========================================================================
	// 3. Distributed Two-Phase Commit, Reverse Compensation & Deadlock Detector
	// =========================================================================
	twopcBody, _ := json.Marshal(map[string]any{
		"tx_id": "tx-mvc-900",
		"order": []string{"ledger-a", "ledger-b", "ledger-c"},
		"votes": map[string]bool{"ledger-a": true, "ledger-b": true, "ledger-c": false},
	})
	twopcReq := httptest.NewRequest(http.MethodPost, "/api/twopc/execute", bytes.NewReader(twopcBody))
	twopcReq.Header.Set("Content-Type", "application/json")
	twopcRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, twopcRec, twopcReq)
	if twopcRec.Code != http.StatusOK {
		t.Fatalf("POST /api/twopc/execute status=%d body=%s", twopcRec.Code, twopcRec.Body.String())
	}
	var txOut twopc.TransactionRecord
	if err := json.Unmarshal(twopcRec.Body.Bytes(), &txOut); err != nil {
		t.Fatalf("unmarshal twopc record: %v", err)
	}
	if txOut.State != twopc.StateCompensated || len(txOut.CompensatedStep) != 2 || txOut.CompensatedStep[0] != "ledger-b" {
		t.Fatalf("expected reverse compensation [ledger-b, ledger-a], got %+v", txOut)
	}
	if bSt, ok := app.TwoPC.Barriers().GetBarrier("tx-mvc-900"); !ok || !bSt.Aborted {
		t.Fatalf("expected reconcile TwoPCBarrierRegistry to record aborted barrier, got %+v", bSt)
	}

	// =========================================================================
	// 4. Zero-Copy Binary Wire Codec, Schema Evolution & RPC Zero-Copy Envelope
	// =========================================================================
	schemaV1, _ := json.Marshal(wire.Schema{
		Name:    "PaymentAuthorized",
		Version: 1,
		Fields: []wire.FieldSpec{
			{Tag: 1, Name: "payment_id", Type: wire.TypeUint64, Required: true},
			{Tag: 2, Name: "currency", Type: wire.TypeString, Required: false},
		},
		ReservedTags: []uint16{50},
	})
	sReq := httptest.NewRequest(http.MethodPost, "/api/wire/schema", bytes.NewReader(schemaV1))
	sReq.Header.Set("Content-Type", "application/json")
	sRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, sRec, sReq)
	if sRec.Code != http.StatusOK {
		t.Fatalf("POST /api/wire/schema status=%d body=%s", sRec.Code, sRec.Body.String())
	}

	encBody, _ := json.Marshal(map[string]any{
		"schema_version": 1,
		"fields": []wire.FieldValue{
			{Tag: 1, Type: wire.TypeUint64, Uint64: 555001},
			{Tag: 2, Type: wire.TypeString, String: "USD"},
		},
	})
	encReq := httptest.NewRequest(http.MethodPost, "/api/wire/encode", bytes.NewReader(encBody))
	encReq.Header.Set("Content-Type", "application/json")
	encRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, encRec, encReq)
	if encRec.Code != http.StatusOK {
		t.Fatalf("POST /api/wire/encode status=%d body=%s", encRec.Code, encRec.Body.String())
	}
	var encResp struct {
		FrameBase64 string `json:"frame_base64"`
	}
	_ = json.Unmarshal(encRec.Body.Bytes(), &encResp)
	rawFrame, _ := base64.StdEncoding.DecodeString(encResp.FrameBase64)
	zcView, err := wire.OpenZeroCopyView(rawFrame)
	if err != nil {
		t.Fatalf("OpenZeroCopyView failed: %v", err)
	}
	if pid, _ := zcView.GetUint64(1); pid != 555001 {
		t.Fatalf("expected zero-copy payment_id=555001, got %d", pid)
	}

	rpcEnv := rpc.EncodeZeroCopyEnvelope(901, 1, "Payments.Authorize", rawFrame)
	callID, _, method, payload, err := rpc.PeekZeroCopyEnvelope(rpcEnv)
	if err != nil || callID != 901 || method != "Payments.Authorize" || len(payload) != len(rawFrame) {
		t.Fatalf("unexpected PeekZeroCopyEnvelope: id=%d method=%q err=%v", callID, method, err)
	}
}
