package mvc

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/analyzer"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/ledger"
	"github.com/ericsonweah/rawgo/primitives/webrtc"
)

func TestMVCTensorAutogradWebRTCSignalingMerkleLedgerAndASTTaintAnalyzerEndToEnd(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-Tensor-WebRTC-Ledger-Analyzer")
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

	if len(IntegratedPrimitives()) < 96 {
		t.Fatalf("expected >= 96 IntegratedPrimitives, got %d", len(IntegratedPrimitives()))
	}

	// =========================================================================
	// 1. Tensor Autograd Training & `ai.EvaluateLocalTensorModel` Inference
	// =========================================================================
	trainBody, _ := json.Marshal(map[string]any{
		"name":         "fraud-risk-linear",
		"in_features":  2,
		"out_features": 1,
		"x_data":       []float64{1, 0, 0, 1, 1, 1, 2, 1},
		"y_data":       []float64{2.0, 3.0, 5.0, 7.0},
		"epochs":       80,
		"lr":           0.1,
	})
	trainReq := httptest.NewRequest(http.MethodPost, "/api/tensor/train", bytes.NewReader(trainBody))
	trainReq.Header.Set("Content-Type", "application/json")
	trainRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, trainRec, trainReq)
	if trainRec.Code != http.StatusOK {
		t.Fatalf("POST /api/tensor/train status=%d body=%s", trainRec.Code, trainRec.Body.String())
	}
	var trainResp struct {
		OK          bool    `json:"ok"`
		InitialLoss float64 `json:"initial_loss"`
		FinalLoss   float64 `json:"final_loss"`
	}
	if err := json.Unmarshal(trainRec.Body.Bytes(), &trainResp); err != nil {
		t.Fatalf("unmarshal tensor train response: %v", err)
	}
	if !trainResp.OK || trainResp.FinalLoss >= trainResp.InitialLoss*0.2 {
		t.Fatalf("expected tensor training loss reduction: %+v", trainResp)
	}

	predBody, _ := json.Marshal(map[string]any{
		"name":     "fraud-risk-linear",
		"features": []float64{2, 1},
	})
	predReq := httptest.NewRequest(http.MethodPost, "/api/tensor/predict", bytes.NewReader(predBody))
	predReq.Header.Set("Content-Type", "application/json")
	predRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, predRec, predReq)
	if predRec.Code != http.StatusOK {
		t.Fatalf("POST /api/tensor/predict status=%d body=%s", predRec.Code, predRec.Body.String())
	}

	// =========================================================================
	// 2. WebRTC STUN/ICE/SDP Room Signaling & TURN-Style P2P DataChannel Relay
	// =========================================================================
	sigBody, _ := json.Marshal(map[string]any{
		"room_id":   "studio-room-1",
		"from_peer": "peer-alpha",
		"to_peer":   "peer-beta",
		"kind":      "offer",
		"description": webrtc.SessionDescription{
			Type:     "offer",
			ICEUfrag: "ufragAlpha",
			ICEPwd:   "pwdAlpha1234567890123456",
			Candidates: []webrtc.Candidate{
				{
					Foundation: "1",
					Component:  1,
					Protocol:   "udp",
					Priority:   webrtc.ComputeCandidatePriority(webrtc.CandidateHost, 65535, 1),
					Address:    "192.168.1.50",
					Port:       51000,
					Type:       webrtc.CandidateHost,
				},
			},
		},
	})
	sigReq := httptest.NewRequest(http.MethodPost, "/api/webrtc/signal", bytes.NewReader(sigBody))
	sigReq.Header.Set("Content-Type", "application/json")
	sigRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, sigRec, sigReq)
	if sigRec.Code != http.StatusOK {
		t.Fatalf("POST /api/webrtc/signal status=%d body=%s", sigRec.Code, sigRec.Body.String())
	}

	relayBody, _ := json.Marshal(map[string]any{
		"peer_id": "peer-beta",
		"payload": "encrypted-media-chunk-01",
	})
	relayReq := httptest.NewRequest(http.MethodPost, "/api/webrtc/relay", bytes.NewReader(relayBody))
	relayReq.Header.Set("Content-Type", "application/json")
	relayRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, relayRec, relayReq)
	if relayRec.Code != http.StatusOK {
		t.Fatalf("POST /api/webrtc/relay status=%d body=%s", relayRec.Code, relayRec.Body.String())
	}

	// =========================================================================
	// 3. Double-Entry Financial Ledger, Smart-Contract VM & Merkle-Patricia Proof
	// =========================================================================
	app.Ledger.Engine.RegisterContract(ledger.ContractProgram{
		Name:     "dual_sig_escrow",
		GasLimit: 40,
		Instructions: []ledger.Instruction{
			{Op: ledger.OpLoadSignatures},
			{Op: ledger.OpPushInt, OperandInt: 2},
			{Op: ledger.OpGTE},
			{Op: ledger.OpAssertTrue},
		},
	})
	if _, err := app.Ledger.Engine.Mint("mint-escrow", "escrow_1", 50000); err != nil {
		t.Fatalf("Ledger Mint failed: %v", err)
	}
	commitBody, _ := json.Marshal(ledger.Transaction{
		TxID:       "tx-payout-1",
		Contract:   "dual_sig_escrow",
		Signatures: []string{"sig-1", "sig-2"},
		Postings: []ledger.Posting{
			{AccountID: "escrow_1", Type: ledger.EntryDebit, AmountCents: 18000},
			{AccountID: "seller_9", Type: ledger.EntryCredit, AmountCents: 18000},
		},
	})
	commitReq := httptest.NewRequest(http.MethodPost, "/api/ledger/commit", bytes.NewReader(commitBody))
	commitReq.Header.Set("Content-Type", "application/json")
	commitRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, commitRec, commitReq)
	if commitRec.Code != http.StatusOK {
		t.Fatalf("POST /api/ledger/commit status=%d body=%s", commitRec.Code, commitRec.Body.String())
	}

	sealReq := httptest.NewRequest(http.MethodPost, "/api/ledger/seal", bytes.NewReader([]byte(`{}`)))
	sealReq.Header.Set("Content-Type", "application/json")
	sealRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, sealRec, sealReq)
	if sealRec.Code != http.StatusOK {
		t.Fatalf("POST /api/ledger/seal status=%d body=%s", sealRec.Code, sealRec.Body.String())
	}

	proveReq := httptest.NewRequest(http.MethodGet, "/api/ledger/prove?account_id=seller_9", nil)
	proveRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, proveRec, proveReq)
	if proveRec.Code != http.StatusOK {
		t.Fatalf("GET /api/ledger/prove status=%d body=%s", proveRec.Code, proveRec.Body.String())
	}
	var proveResp struct {
		OK       bool               `json:"ok"`
		Balance  int64              `json:"balance"`
		Verified bool               `json:"verified"`
		Proof    ledger.MerkleProof `json:"proof"`
	}
	if err := json.Unmarshal(proveRec.Body.Bytes(), &proveResp); err != nil {
		t.Fatalf("unmarshal ledger proof: %v", err)
	}
	if !proveResp.OK || !proveResp.Verified || proveResp.Balance != 18000 || len(app.Ledger.Anchors.Anchors()) != 1 {
		t.Fatalf("unexpected ledger proof response: %+v", proveResp)
	}

	// =========================================================================
	// 4. Static Program Analyzer, AST Security Taint Scanner & Refactoring Engine
	// =========================================================================
	scanBody, _ := json.Marshal(map[string]any{
		"pipeline_name": "ci-security-gate",
		"filename":      "OrderController.go",
		"source": `package controllers
import (
	"database/sql"
	"net/http"
)
func Lookup(r *http.Request, db *sql.DB) {
	q := r.URL.Query().Get("filter")
	_, _ = db.Query("SELECT * FROM orders WHERE " + q)
}
`,
	})
	scanReq := httptest.NewRequest(http.MethodPost, "/api/analyzer/scan", bytes.NewReader(scanBody))
	scanReq.Header.Set("Content-Type", "application/json")
	scanRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, scanRec, scanReq)
	if scanRec.Code != http.StatusOK {
		t.Fatalf("POST /api/analyzer/scan status=%d body=%s", scanRec.Code, scanRec.Body.String())
	}
	var scanResp struct {
		OK     bool                   `json:"ok"`
		Report analyzer.AnalyzeReport `json:"report"`
	}
	if err := json.Unmarshal(scanRec.Body.Bytes(), &scanResp); err != nil {
		t.Fatalf("unmarshal analyzer scan: %v", err)
	}
	if !scanResp.OK || scanResp.Report.Passed || len(scanResp.Report.Diagnostics) != 1 {
		t.Fatalf("expected 1 SQL taint diagnostic, got %+v", scanResp)
	}

	refBody, _ := json.Marshal(map[string]any{
		"source": `package controllers
import "io/ioutil"
func Read(p string) ([]byte, error) { return ioutil.ReadFile(p) }
`,
		"rules": []analyzer.SelectorRewriteRule{
			{FromPkg: "ioutil", FromSel: "ReadFile", ToPkg: "os", ToSel: "ReadFile"},
		},
	})
	refReq := httptest.NewRequest(http.MethodPost, "/api/analyzer/refactor", bytes.NewReader(refBody))
	refReq.Header.Set("Content-Type", "application/json")
	refRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, refRec, refReq)
	if refRec.Code != http.StatusOK {
		t.Fatalf("POST /api/analyzer/refactor status=%d body=%s", refRec.Code, refRec.Body.String())
	}
	var refResp struct {
		OK     bool                    `json:"ok"`
		Result analyzer.RefactorResult `json:"result"`
	}
	if err := json.Unmarshal(refRec.Body.Bytes(), &refResp); err != nil {
		t.Fatalf("unmarshal analyzer refactor: %v", err)
	}
	if !refResp.OK || refResp.Result.Replacements != 1 || !strings.Contains(refResp.Result.FormattedSource, "os.ReadFile(p)") {
		t.Fatalf("unexpected AST refactor response: %+v", refResp)
	}
}
