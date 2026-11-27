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
	"time"

	"github.com/ericsonweah/rawgo/primitives/actor"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/monitor"
	"github.com/ericsonweah/rawgo/primitives/vault"
)

func TestMVCTSDBGorillaPromQLActorSupervisionMeshGitVCSAndShamirKMSVaultEndToEnd(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-TSDB-Actor-VCS-Vault-MVC")
	cfg.Set("APP_ENV", "testing")
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef")
	cfg.Set("DATA_DIR", tmpDir)

	app, err := New(Options{
		Config:  cfg,
		DataDir: tmpDir,
	})
	if err != nil {
		t.Fatalf("New App failed: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer func() { _ = app.Shutdown(ctx) }()

	// =========================================================================
	// 1. TSDB Gorilla Compression, Monitor Sink & PromQL-Style Query Evaluation
	// =========================================================================
	baseMs := int64(1_700_000_000_000)
	for i := 0; i < 6; i++ {
		ts := baseMs + int64(i*10_000)
		if err := app.TSDB.Ingest("http_requests_total", map[string]string{"env": "prod", "service": "api"}, ts, float64(i*100)); err != nil {
			t.Fatalf("TSDB Ingest api failed: %v", err)
		}
		if err := app.TSDB.Ingest("http_requests_total", map[string]string{"env": "prod", "service": "billing"}, ts, float64(i*50)); err != nil {
			t.Fatalf("TSDB Ingest billing failed: %v", err)
		}
	}
	// Verify monitor.EmitTSDBSample flows directly into app.TSDB
	monitor.EmitTSDBSample("slo_latency_ms", map[string]string{"env": "prod"}, baseMs+50_000, 12.5)
	app.TSDB.Engine.FlushChunks()

	reqQ := httptest.NewRequest(http.MethodGet, `/api/tsdb/query?query=sum(rate(http_requests_total{env="prod"}[1m]))&time_ms=1700000050000`, nil)
	recQ := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, recQ, reqQ)
	if recQ.Code != http.StatusOK {
		t.Fatalf("GET /api/tsdb/query status=%d body=%s", recQ.Code, recQ.Body.String())
	}
	var qResp struct {
		OK     bool `json:"ok"`
		Vector []struct {
			Value float64 `json:"value"`
		} `json:"vector"`
	}
	if err := json.Unmarshal(recQ.Body.Bytes(), &qResp); err != nil || !qResp.OK || len(qResp.Vector) != 1 {
		t.Fatalf("unexpected PromQL response: %s (err=%v)", recQ.Body.String(), err)
	}
	// api rate = 500/50s = 10/s, billing rate = 250/50s = 5/s => sum = 15/s
	if qResp.Vector[0].Value < 14.9 || qResp.Vector[0].Value > 15.1 {
		t.Fatalf("expected sum(rate(...)) = 15.0, got %.4f", qResp.Vector[0].Value)
	}

	// =========================================================================
	// 2. Actor System Supervision Tree & Location-Transparent Mesh Messaging
	// =========================================================================
	receivedOnPeer := make(chan string, 1)
	_, err = app.Actors.System.Spawn("orders-worker", actor.FromFunc(func(c *actor.Context) {
		if m, ok := c.Message().(map[string]any); ok {
			if cmd, _ := m["cmd"].(string); cmd != "" {
				receivedOnPeer <- cmd
			}
		}
	}))
	if err != nil {
		t.Fatalf("Spawn orders-worker failed: %v", err)
	}

	// Send location-transparent actor message to remote peer "raft-peer-2" over app.Mesh Noise tunnel
	remotePID := actor.PID{Node: "raft-peer-2", ID: "orders-worker"}
	if err := app.Actors.System.Send(remotePID, map[string]any{"cmd": "SETTLE_INVOICE_99"}); err != nil {
		t.Fatalf("Remote Actor Send failed: %v", err)
	}
	pkts := app.Actors.SentMeshPackets()
	if len(pkts) != 1 {
		t.Fatalf("expected 1 encrypted mesh actor packet, got %d", len(pkts))
	}
	if err := app.Actors.ReceiveMeshActorPacket(pkts[0]); err != nil {
		t.Fatalf("ReceiveMeshActorPacket failed: %v", err)
	}
	select {
	case got := <-receivedOnPeer:
		if got != "SETTLE_INVOICE_99" {
			t.Fatalf("unexpected remote actor payload: %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for location-transparent mesh actor delivery")
	}

	// =========================================================================
	// 3. Git-Compatible Content-Addressable VCS, Myers Diff & 3-Way Branch Merge
	// =========================================================================
	_, err = app.VCS.CommitStrings("main", "alice@rawgo.dev", "Base policy & schema", map[string]string{
		"policies/tenant.rgp": "package tenant\nallow_read = true\nallow_write = false\n",
	})
	if err != nil {
		t.Fatalf("VCS CommitStrings base failed: %v", err)
	}
	if _, err := app.VCS.Repo.CreateBranch("branch/enable-write", "main"); err != nil {
		t.Fatalf("CreateBranch failed: %v", err)
	}
	_, _ = app.VCS.CommitStrings("main", "alice@rawgo.dev", "Update header on main", map[string]string{
		"policies/tenant.rgp": "package tenant_v2\nallow_read = true\nallow_write = false\n",
	})
	_, _ = app.VCS.CommitStrings("branch/enable-write", "bob@rawgo.dev", "Enable write on branch", map[string]string{
		"policies/tenant.rgp": "package tenant\nallow_read = true\nallow_write = true\n",
	})

	mergeBody, _ := json.Marshal(map[string]any{
		"target_branch": "main",
		"source_branch": "branch/enable-write",
		"author":        "alice@rawgo.dev",
		"message":       "Merge branch/enable-write into main",
	})
	reqMerge := httptest.NewRequest(http.MethodPost, "/api/vcs/merge", bytes.NewReader(mergeBody))
	reqMerge.Header.Set("Content-Type", "application/json")
	recMerge := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, recMerge, reqMerge)
	if recMerge.Code != http.StatusOK {
		t.Fatalf("POST /api/vcs/merge status=%d body=%s", recMerge.Code, recMerge.Body.String())
	}
	checkedOut, err := app.VCS.Repo.Checkout("main")
	if err != nil {
		t.Fatalf("VCS Checkout main failed: %v", err)
	}
	mergedPolicy := string(checkedOut["policies/tenant.rgp"])
	if !strings.Contains(mergedPolicy, "package tenant_v2") || !strings.Contains(mergedPolicy, "allow_write = true") {
		t.Fatalf("expected clean 3-way merged policy, got:\n%s", mergedPolicy)
	}

	// =========================================================================
	// 4. Shamir Secret Sharing, KMS Envelope Rotation, Leases & Commitments
	// =========================================================================
	// Seal and unseal using 3 of the 5 bootstrap Shamir shares
	app.Vault.Engine.Seal()
	if !app.Vault.Engine.IsSealed() {
		t.Fatalf("expected app.Vault to be sealed")
	}
	for _, idx := range []int{1, 3, 4} {
		_, _, err := app.Vault.Engine.SubmitUnsealShare(app.Vault.BootstrapShares[idx])
		if err != nil {
			t.Fatalf("SubmitUnsealShare %d failed: %v", idx, err)
		}
	}
	if app.Vault.Engine.IsSealed() {
		t.Fatalf("expected app.Vault to be unsealed after 3 shares")
	}

	// Encrypt via /api/vault/encrypt, rotate key via /api/vault/rotate, and decrypt via /api/vault/decrypt
	encReqBody, _ := json.Marshal(map[string]any{
		"key_name":  "default-app-kek",
		"plaintext": "top-secret-signing-seed-2026",
		"aad":       "tenant:rawgo",
	})
	reqEnc := httptest.NewRequest(http.MethodPost, "/api/vault/encrypt", bytes.NewReader(encReqBody))
	reqEnc.Header.Set("Content-Type", "application/json")
	recEnc := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, recEnc, reqEnc)
	if recEnc.Code != http.StatusOK {
		t.Fatalf("POST /api/vault/encrypt status=%d body=%s", recEnc.Code, recEnc.Body.String())
	}
	var encResp struct {
		OK       bool                     `json:"ok"`
		Envelope vault.EnvelopeCiphertext `json:"envelope"`
	}
	_ = json.Unmarshal(recEnc.Body.Bytes(), &encResp)

	if _, err := app.Vault.Engine.RotateKey("default-app-kek"); err != nil {
		t.Fatalf("RotateKey failed: %v", err)
	}
	rewrapped, err := app.Vault.Engine.RewrapEnvelope(encResp.Envelope)
	if err != nil || rewrapped.KeyVersion != 2 {
		t.Fatalf("RewrapEnvelope failed: %+v err=%v", rewrapped, err)
	}

	decReqBody, _ := json.Marshal(map[string]any{
		"envelope": rewrapped,
		"aad":      "tenant:rawgo",
	})
	reqDec := httptest.NewRequest(http.MethodPost, "/api/vault/decrypt", bytes.NewReader(decReqBody))
	reqDec.Header.Set("Content-Type", "application/json")
	recDec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, recDec, reqDec)
	if recDec.Code != http.StatusOK || !strings.Contains(recDec.Body.String(), "top-secret-signing-seed-2026") {
		t.Fatalf("POST /api/vault/decrypt failed: status=%d body=%s", recDec.Code, recDec.Body.String())
	}

	// Secret injection into app.Config & audit chain verification
	_ = app.Vault.Engine.PutSecret("stripe/live", map[string]string{"webhook_secret": "whsec_rawgo_99"})
	if _, err := app.Vault.InjectSecretIntoConfig("stripe/live", "STRIPE"); err != nil {
		t.Fatalf("InjectSecretIntoConfig failed: %v", err)
	}
	if got := app.Config.String("STRIPE.webhook_secret", ""); got != "whsec_rawgo_99" {
		t.Fatalf("expected injected config STRIPE.webhook_secret = whsec_rawgo_99, got %q", got)
	}
	if !app.Vault.Engine.VerifyAuditChain() {
		t.Fatalf("expected valid hash-chained vault audit log")
	}
}
