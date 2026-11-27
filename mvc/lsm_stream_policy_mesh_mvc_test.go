package mvc

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/access"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/policy"
	"github.com/ericsonweah/rawgo/primitives/stream"
)

func TestMVCLSMStorageStreamBrokerPolicyEngineAndNoiseMeshTunnelEndToEnd(t *testing.T) {
	tmpDir := t.TempDir()
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-LSM-Stream-Policy-Mesh-MVC")
	cfg.Set("APP_ENV", "testing")
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef")
	cfg.Set("DATA_DIR", tmpDir)

	app, err := New(Options{
		Config:  cfg,
		DataDir: tmpDir,
	})
	if err != nil {
		t.Fatalf("New app: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	defer func() { _ = app.Shutdown(context.Background()) }()

	ctx := context.Background()

	// Verify all 4 new primitives are registered in IntegratedPrimitives()
	for _, want := range []string{"lsm", "stream", "policy", "mesh"} {
		found := false
		for _, p := range IntegratedPrimitives() {
			if p.Name == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("expected %q in IntegratedPrimitives()", want)
		}
	}

	// =========================================================================
	// 1. LSM-Tree & SSTable Storage Engine (app.LSM + store.DB + app.Cache)
	// =========================================================================
	for i := 0; i < 40; i++ {
		k := fmt.Sprintf("tenant:acme:account:%03d", i)
		v := fmt.Sprintf("balance-%d", i*100)
		if err := app.LSM.Put(ctx, k, []byte(v)); err != nil {
			t.Fatalf("app.LSM.Put(%s) failed: %v", k, err)
		}
	}
	if err := app.LSM.Flush(ctx); err != nil {
		t.Fatalf("app.LSM.Flush failed: %v", err)
	}
	if err := app.LSM.CompactAll(ctx); err != nil {
		t.Fatalf("app.LSM.CompactAll failed: %v", err)
	}

	val, found, err := app.LSM.Get(ctx, "tenant:acme:account:007")
	if err != nil || !found || string(val) != "balance-700" {
		t.Fatalf("app.LSM.Get failed: found=%v val=%q err=%v", found, string(val), err)
	}

	// Verify store.DB persistence of LSM key-value and SSTable manifest
	kvRec, hasKV, err := app.DB.GetLSMKeyValue(ctx, "tenant:acme:account:007")
	if err != nil || !hasKV || kvRec.Value != "balance-700" {
		t.Fatalf("app.DB.GetLSMKeyValue failed: has=%v rec=%+v err=%v", hasKV, kvRec, err)
	}
	manifests, err := app.DB.ListLSMManifestEntries(ctx)
	if err != nil || len(manifests) == 0 {
		t.Fatalf("expected persisted LSM manifest entries in store.DB, got %d (err=%v)", len(manifests), err)
	}

	// Verify HTTP /api/lsm/scan endpoint
	scanReq := httptest.NewRequest(http.MethodGet, "/api/lsm/scan?prefix=tenant:acme:account:00", nil)
	scanRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app, scanRec, scanReq)
	if scanRec.Code != http.StatusOK {
		t.Fatalf("GET /api/lsm/scan status=%d body=%s", scanRec.Code, scanRec.Body.String())
	}

	// =========================================================================
	// 2. Distributed Pub/Sub Log Broker & Consumer Groups (app.Streams + store.DB)
	// =========================================================================
	if _, err := app.Streams.CreateTopic("payments", 2); err != nil {
		t.Fatalf("CreateTopic(payments) failed: %v", err)
	}
	epoch := uint64(1)
	if err := app.Streams.RegisterProducerEpoch("prod-mvc-1", epoch); err != nil {
		t.Fatalf("RegisterProducerEpoch failed: %v", err)
	}
	if err := app.Streams.BeginTransaction("tx-mvc-1", "prod-mvc-1", epoch); err != nil {
		t.Fatalf("BeginTransaction failed: %v", err)
	}
	p0 := 0
	for i := 1; i <= 2; i++ {
		if _, err := app.Streams.Publish(ctx, stream.PublishRequest{
			Topic:          "payments",
			Partition:      &p0,
			Key:            fmt.Sprintf("pay-%d", i),
			Value:          []byte(fmt.Sprintf(`{"id":%d}`, i)),
			ProducerID:     "prod-mvc-1",
			ProducerEpoch:  epoch,
			SequenceNumber: uint64(i),
			TransactionID:  "tx-mvc-1",
		}); err != nil {
			t.Fatalf("Publish(%d) failed: %v", i, err)
		}
	}
	if err := app.Streams.CommitTransaction(ctx, "tx-mvc-1"); err != nil {
		t.Fatalf("CommitTransaction failed: %v", err)
	}

	grpState, err := app.Streams.JoinGroup("cg-billing", "payments", "worker-1")
	if err != nil {
		t.Fatalf("JoinGroup failed: %v", err)
	}
	polled, err := app.Streams.Poll("cg-billing", "worker-1", 10)
	if err != nil || len(polled) != 2 {
		t.Fatalf("Poll failed: len=%d err=%v", len(polled), err)
	}
	if err := app.Streams.CommitOffset(ctx, "cg-billing", "worker-1", grpState.GenerationID, 0, 2); err != nil {
		t.Fatalf("CommitOffset failed: %v", err)
	}

	// Verify store.DB persistence of stream records and consumer offsets
	dbStreamRecs, err := app.DB.ListStreamRecords(ctx, "payments", 0, 0)
	if err != nil || len(dbStreamRecs) != 2 {
		t.Fatalf("ListStreamRecords failed: len=%d err=%v", len(dbStreamRecs), err)
	}
	dbOffsets, err := app.DB.ListStreamConsumerOffsets(ctx, "cg-billing")
	if err != nil || len(dbOffsets) != 1 || dbOffsets[0].NextOffset != 2 {
		t.Fatalf("ListStreamConsumerOffsets failed: %+v err=%v", dbOffsets, err)
	}

	// =========================================================================
	// 3. Policy-as-Code Rule Engine & Datalog/Rego Evaluator (app.Policy + app.Access + app.ReBAC)
	// =========================================================================
	_, err = app.ReBAC.WriteTuple(ctx, access.RelationshipTuple{
		TenantID:     "default",
		ResourceType: "cluster",
		ResourceID:   "prod-eu",
		Relation:     "maintainer",
		SubjectType:  "user",
		SubjectID:    "alice",
	})
	if err != nil {
		t.Fatalf("ReBAC.WriteTuple failed: %v", err)
	}

	policyDatalog := `
		suspended("user:mallory").
		allow(User, "cluster:deploy", Cluster) :-
			rebac_tuple(Cluster, "maintainer", User),
			context_attr("mfa", "verified"),
			not suspended(User).
	`
	bundle, err := app.Policy.SignAndLoadBundle("zero-trust-deploy", "v1.0.0", policyDatalog)
	if err != nil || bundle.Signature == "" {
		t.Fatalf("SignAndLoadBundle failed: %v", err)
	}

	// Hook PolicyManager into app.Access and verify EvaluateWithAccessAndReBAC
	app.Policy.EnableAccessEngineBridge()
	accessDec := app.Access.Evaluate(ctx, access.Request{
		Subject:  access.Subject{ID: "user:alice", TenantID: "default"},
		Action:   "cluster:deploy",
		Resource: access.Resource{Type: "cluster", ID: "prod-eu", TenantID: "default"},
		Context:  map[string]string{"mfa": "verified"},
	})
	if !accessDec.Allowed {
		t.Fatalf("expected app.Access + app.Policy Datalog bridge to allow user:alice, got %+v", accessDec)
	}

	// Verify HTTP /api/policy/evaluate endpoint returns explanation proof tree
	evalBody, _ := json.Marshal(map[string]any{
		"tenant_id": "default",
		"subject":   "user:alice",
		"action":    "cluster:deploy",
		"resource":  "cluster:prod-eu",
		"facts": [][]string{
			{"context_attr", "mfa", "verified"},
		},
	})
	evalReq := httptest.NewRequest(http.MethodPost, "/api/policy/evaluate", bytes.NewReader(evalBody))
	evalReq.Header.Set("Content-Type", "application/json")
	evalRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app, evalRec, evalReq)
	if evalRec.Code != http.StatusOK {
		t.Fatalf("POST /api/policy/evaluate status=%d body=%s", evalRec.Code, evalRec.Body.String())
	}
	var evalResp struct {
		OK       bool                  `json:"ok"`
		Decision policy.DecisionResult `json:"decision"`
	}
	if err := json.Unmarshal(evalRec.Body.Bytes(), &evalResp); err != nil || !evalResp.OK || !evalResp.Decision.Allowed || len(evalResp.Decision.Explanations) == 0 {
		t.Fatalf("unexpected /api/policy/evaluate response: %+v (err=%v)", evalResp, err)
	}

	// =========================================================================
	// 4. WireGuard-Style Noise Protocol & Mutual-TLS Mesh Tunnel (app.Mesh + app.Raft)
	// =========================================================================
	pkt, raftRes, err := app.Mesh.ProposeEncryptedRaftKV(ctx, "raft-peer-2", "mesh-replicated-key", []byte("zero-trust-value"))
	if err != nil || pkt.SessionID == "" {
		t.Fatalf("ProposeEncryptedRaftKV failed: pkt=%+v res=%+v err=%v", pkt, raftRes, err)
	}
	readVal, _, foundRaft, err := app.Raft.LinearizableGet(ctx, "mesh-replicated-key")
	if err != nil || !foundRaft || string(readVal) != "zero-trust-value" {
		t.Fatalf("LinearizableGet(mesh-replicated-key) failed: found=%v val=%q err=%v", foundRaft, string(readVal), err)
	}

	// Verify HTTP /api/mesh/rekey and /api/mesh/send endpoints
	rekeyBody, _ := json.Marshal(map[string]string{"peer_id": "raft-peer-2"})
	rekeyReq := httptest.NewRequest(http.MethodPost, "/api/mesh/rekey", bytes.NewReader(rekeyBody))
	rekeyReq.Header.Set("Content-Type", "application/json")
	rekeyRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app, rekeyRec, rekeyReq)
	if rekeyRec.Code != http.StatusOK {
		t.Fatalf("POST /api/mesh/rekey status=%d body=%s", rekeyRec.Code, rekeyRec.Body.String())
	}

	sendBody, _ := json.Marshal(map[string]string{
		"peer_id":  "raft-peer-2",
		"protocol": "cluster",
		"payload":  "gossip-state-sync-after-rekey",
	})
	sendReq := httptest.NewRequest(http.MethodPost, "/api/mesh/send", bytes.NewReader(sendBody))
	sendReq.Header.Set("Content-Type", "application/json")
	sendRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app, sendRec, sendReq)
	if sendRec.Code != http.StatusOK {
		t.Fatalf("POST /api/mesh/send status=%d body=%s", sendRec.Code, sendRec.Body.String())
	}
}
