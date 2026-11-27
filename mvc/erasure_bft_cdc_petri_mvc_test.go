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
)

func TestMVCErasureCodingPBFTQuorumFastCDCDedupAndPetriNetModelCheckerEndToEnd(t *testing.T) {
	tmpDir := t.TempDir()
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-112-Primitives-Suite")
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

	if len(IntegratedPrimitives()) < 112 {
		t.Fatalf("expected at least 112 integrated primitives, got %d", len(IntegratedPrimitives()))
	}

	// 1. Track 1: Reed-Solomon GF(2^8) Erasure Coding & Self-Healing (`app.Erasure`)
	origPayload := bytes.Repeat([]byte("RawGo-MVC-Erasure-Coding-RS-4-2-Self-Healing-Payload!"), 16)
	encBody, _ := json.Marshal(map[string]any{
		"key":            "blob-001",
		"payload_base64": base64.StdEncoding.EncodeToString(origPayload),
		"data_shards":    4,
		"parity_shards":  2,
	})
	encReq := httptest.NewRequest(http.MethodPost, "/api/erasure/encode", bytes.NewReader(encBody))
	encReq.Header.Set("Content-Type", "application/json")
	encRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, encRec, encReq)
	if encRec.Code != http.StatusOK {
		t.Fatalf("POST /api/erasure/encode status=%d body=%s", encRec.Code, encRec.Body.String())
	}

	// Corrupt shards 1 and 4 (2 losses out of 6, within m=2 tolerance) and heal via /api/erasure/heal
	healBody, _ := json.Marshal(map[string]any{
		"key":                   "blob-001",
		"corrupt_shard_indices": []int{1, 4},
	})
	healReq := httptest.NewRequest(http.MethodPost, "/api/erasure/heal", bytes.NewReader(healBody))
	healReq.Header.Set("Content-Type", "application/json")
	healRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, healRec, healReq)
	if healRec.Code != http.StatusOK {
		t.Fatalf("POST /api/erasure/heal status=%d body=%s", healRec.Code, healRec.Body.String())
	}
	var healResp map[string]any
	_ = json.Unmarshal(healRec.Body.Bytes(), &healResp)
	decodedHealed, _ := base64.StdEncoding.DecodeString(healResp["payload_base64"].(string))
	if !bytes.Equal(decodedHealed, origPayload) {
		t.Fatalf("healed erasure payload mismatch")
	}

	// 2. Track 2: 3f+1 Byzantine Fault Tolerant Consensus & Equivocation Slashing (`app.BFT`)
	propBody, _ := json.Marshal(map[string]any{
		"proposer_id":    "val-0",
		"payload_base64": base64.StdEncoding.EncodeToString([]byte("bft-block-tx-100")),
	})
	propReq := httptest.NewRequest(http.MethodPost, "/api/bft/propose", bytes.NewReader(propBody))
	propReq.Header.Set("Content-Type", "application/json")
	propRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, propRec, propReq)
	if propRec.Code != http.StatusOK {
		t.Fatalf("POST /api/bft/propose status=%d body=%s", propRec.Code, propRec.Body.String())
	}
	var propResp map[string]any
	_ = json.Unmarshal(propRec.Body.Bytes(), &propResp)
	blockHash := propResp["block_hash"].(string)

	for _, phase := range []string{"PREPARE", "COMMIT"} {
		for _, vID := range []string{"val-0", "val-1", "val-2"} {
			vBody, _ := json.Marshal(map[string]any{
				"validator_id": vID,
				"phase":        phase,
				"view":         0,
				"height":       1,
				"block_hash":   blockHash,
			})
			vReq := httptest.NewRequest(http.MethodPost, "/api/bft/vote", bytes.NewReader(vBody))
			vReq.Header.Set("Content-Type", "application/json")
			vRec := httptest.NewRecorder()
			requesttest.ServeBearer(t, app.TokenSigner, app.Router, vRec, vReq)
			if vRec.Code != http.StatusOK {
				t.Fatalf("POST /api/bft/vote (%s, %s) status=%d body=%s", phase, vID, vRec.Code, vRec.Body.String())
			}
		}
	}
	if len(app.BFT.Engine().FinalizedBlocks()) != 1 {
		t.Fatalf("expected 1 finalized BFT block, got %d", len(app.BFT.Engine().FinalizedBlocks()))
	}

	// 3. Track 3: FastCDC Content-Defined Chunking & Delta-Compression (`app.CDCDedup`)
	baseStream := make([]byte, 16*1024)
	seed := uint64(0x9876543210FEDCBA)
	for i := range baseStream {
		seed = seed*6364136223846793005 + 1
		baseStream[i] = byte(seed >> 32)
	}
	targetStream := append([]byte("SHIFTED-PREFIX-BANNER::"), baseStream...)

	deltaBody, _ := json.Marshal(map[string]any{
		"base_base64":   base64.StdEncoding.EncodeToString(baseStream),
		"target_base64": base64.StdEncoding.EncodeToString(targetStream),
	})
	deltaReq := httptest.NewRequest(http.MethodPost, "/api/cdcdedup/delta", bytes.NewReader(deltaBody))
	deltaReq.Header.Set("Content-Type", "application/json")
	deltaRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, deltaRec, deltaReq)
	if deltaRec.Code != http.StatusOK {
		t.Fatalf("POST /api/cdcdedup/delta status=%d body=%s", deltaRec.Code, deltaRec.Body.String())
	}
	var deltaResp map[string]any
	_ = json.Unmarshal(deltaRec.Body.Bytes(), &deltaResp)
	rebuiltTarget, _ := base64.StdEncoding.DecodeString(deltaResp["rebuilt_base64"].(string))
	if !bytes.Equal(rebuiltTarget, targetStream) {
		t.Fatalf("FastCDC delta rebuilt payload mismatch")
	}

	// 4. Track 4: Petri-Net Formal Verification & Model Checker (`app.Petri`)
	petriBody, _ := json.Marshal(map[string]any{
		"name": "mutex-critical-section",
		"places": []map[string]any{
			{"id": "p1_idle", "initial_tokens": 1, "capacity": 1},
			{"id": "p1_crit", "initial_tokens": 0, "capacity": 1},
			{"id": "mutex", "initial_tokens": 1, "capacity": 1},
		},
		"transitions": []map[string]any{
			{"id": "enter", "inputs": map[string]int{"p1_idle": 1, "mutex": 1}, "outputs": map[string]int{"p1_crit": 1}},
			{"id": "exit", "inputs": map[string]int{"p1_crit": 1}, "outputs": map[string]int{"p1_idle": 1, "mutex": 1}},
		},
		"invariants": []map[string]any{
			{"name": "at_most_one_in_crit", "places": []string{"p1_crit"}, "max_tokens": 1},
		},
	})
	petriReq := httptest.NewRequest(http.MethodPost, "/api/petri/verify", bytes.NewReader(petriBody))
	petriReq.Header.Set("Content-Type", "application/json")
	petriRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, petriRec, petriReq)
	if petriRec.Code != http.StatusOK {
		t.Fatalf("POST /api/petri/verify status=%d body=%s", petriRec.Code, petriRec.Body.String())
	}
	var petriResp map[string]any
	_ = json.Unmarshal(petriRec.Body.Bytes(), &petriResp)
	pRep := petriResp["petri_report"].(map[string]any)
	if pRep["deadlock_free"] != true || pRep["invariants_verified"] != true {
		t.Fatalf("expected deadlock_free=true and invariants_verified=true, got %+v", pRep)
	}
}
