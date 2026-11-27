package mvc

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/crdt"
	"github.com/ericsonweah/rawgo/primitives/deploy"
	"github.com/ericsonweah/rawgo/primitives/graph"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/waf"
)

type mvcGraphDeveloper struct {
	ID       string `db:"id,primary"`
	TenantID string `db:"tenant_id,rls"`
	Name     string `db:"name"`
	Team     string `db:"team"`
}

func (mvcGraphDeveloper) TableName() string { return "mvc_graph_developers" }

func TestMVCGraphDatabaseCRDTSyncL7WAFAndOCICanaryDeployerEndToEnd(t *testing.T) {
	tmpDir := t.TempDir()
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-Graph-CRDT-WAF-Deploy-MVC")
	cfg.Set("APP_ENV", "testing")
	cfg.Set("APP_SECRET", "0123456789abcdef0123456789abcdef")
	cfg.Set("DATA_DIR", tmpDir)

	app, err := New(Options{
		Config:  cfg,
		DataDir: tmpDir,
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	defer func() {
		_ = app.Shutdown(context.Background())
	}()

	ctx := store.WithTenant(context.Background(), "tenant-core")

	// =========================================================================
	// 1. Distributed Graph Database, Cypher Pattern Query, PageRank & Eloquent Traversal Scope
	// =========================================================================
	if err := store.AutoMigrate[mvcGraphDeveloper](ctx, app.DB); err != nil {
		t.Fatalf("AutoMigrate mvcGraphDeveloper: %v", err)
	}
	devs := []mvcGraphDeveloper{
		{ID: "dev:ada", Name: "Ada Lovelace", Team: "Compilers"},
		{ID: "dev:grace", Name: "Grace Hopper", Team: "Runtime"},
		{ID: "dev:ken", Name: "Ken Thompson", Team: "Systems"},
	}
	for i := range devs {
		if err := store.Model[mvcGraphDeveloper](app.DB).Create(ctx, &devs[i]); err != nil {
			t.Fatalf("Create dev %s: %v", devs[i].ID, err)
		}
		if _, err := app.Graph.UpsertNode(ctx, graph.Node{
			ID:         devs[i].ID,
			Labels:     []string{"Developer"},
			Properties: map[string]any{"name": devs[i].Name, "team": devs[i].Team, "score": 90 + i*5},
		}); err != nil {
			t.Fatalf("app.Graph.UpsertNode(%s): %v", devs[i].ID, err)
		}
	}
	_, _ = app.Graph.UpsertEdge(ctx, graph.Edge{From: "dev:ada", To: "dev:grace", Type: "MENTORS", Weight: 1.0})
	_, _ = app.Graph.UpsertEdge(ctx, graph.Edge{From: "dev:grace", To: "dev:ken", Type: "MENTORS", Weight: 1.5})

	cypherRes, err := app.Graph.ExecuteCypher(ctx, `MATCH (a:Developer {name: "Ada Lovelace"})-[:MENTORS*1..2]->(b:Developer) WHERE b.score >= 95 RETURN b.id, b.name ORDER BY b.score DESC`)
	if err != nil {
		t.Fatalf("app.Graph.ExecuteCypher failed: %v", err)
	}
	if len(cypherRes.Rows) != 2 || cypherRes.Rows[0]["b.id"] != "dev:ken" {
		t.Fatalf("expected 2 Cypher rows with dev:ken first, got %+v", cypherRes.Rows)
	}

	pathRes, err := app.Graph.ShortestPathDijkstra("dev:ada", "dev:ken", "MENTORS")
	if err != nil || pathRes.Hops != 2 || pathRes.TotalWeight != 2.5 {
		t.Fatalf("unexpected Dijkstra shortest path: %+v err=%v", pathRes, err)
	}

	ranks := app.Graph.PageRank(graph.PageRankOptions{DampingFactor: 0.85})
	if len(ranks) != 3 {
		t.Fatalf("expected 3 PageRank scores, got %d", len(ranks))
	}

	eloquentConnected, err := store.Model[mvcGraphDeveloper](app.DB).
		Scopes(store.GraphTraversalScope[mvcGraphDeveloper](ctx, "dev:ada", "MENTORS", 1, 2)).
		OrderBy("id", false).
		Get(ctx)
	if err != nil || len(eloquentConnected) != 2 {
		t.Fatalf("expected 2 Eloquent models via GraphTraversalScope, got %+v err=%v", eloquentConnected, err)
	}

	// =========================================================================
	// 2. Distributed CRDT State Engine, Mesh Delta Sync & /ws/live Convergence
	// =========================================================================
	localDoc := app.CRDT.Document("doc:incident-runbook")
	peerDoc := crdt.NewDocument("doc:incident-runbook", "raft-peer-2")

	localDoc.SetRegister("severity", "SEV-2")
	localDoc.AddCounter("responders", 3)
	localDoc.AddSetElement("services", "checkout-api")
	if _, err := localDoc.InsertText("notes", 0, "Investigating "); err != nil {
		t.Fatalf("localDoc.InsertText: %v", err)
	}

	// Concurrent edit on peerDoc
	peerDoc.AddCounter("responders", 2)
	peerDoc.AddSetElement("services", "edge-proxy")
	if _, err := peerDoc.InsertText("notes", 0, "[LIVE] "); err != nil {
		t.Fatalf("peerDoc.InsertText: %v", err)
	}

	// Synchronize deltas over the encrypted Noise Mesh tunnel (app.Mesh)
	pkt, _, applied, err := app.CRDT.SyncDeltaOverMesh("raft-peer-2", "doc:incident-runbook", peerDoc)
	if err != nil {
		t.Fatalf("SyncDeltaOverMesh failed: %v", err)
	}
	if pkt.SessionID == "" || applied == 0 {
		t.Fatalf("expected encrypted mesh packet and applied delta ops > 0, got pkt=%+v applied=%d", pkt, applied)
	}
	if localDoc.MerkleDigest() != peerDoc.MerkleDigest() {
		t.Fatalf("CRDT MerkleDigest mismatch after mesh delta sync: local=%s peer=%s", localDoc.MerkleDigest(), peerDoc.MerkleDigest())
	}
	if localDoc.CounterValue("responders") != 5 {
		t.Fatalf("expected converged responders counter = 5, got %d", localDoc.CounterValue("responders"))
	}
	liveEnv, ok := app.CRDT.LiveTracker.LatestDocumentEnvelope("doc:incident-runbook")
	if !ok || liveEnv.MerkleDigest != localDoc.MerkleDigest() {
		t.Fatalf("expected /ws/live CRDT convergence envelope with matching MerkleDigest, got %+v", liveEnv)
	}

	// =========================================================================
	// 3. eBPF/Bytecode Packet Filter, L7 WAF & Behavioural Bot/Anomaly Shield
	// =========================================================================
	attackPayload, _ := json.Marshal(map[string]any{
		"packet": waf.RequestPacket{
			ClientIP: "198.51.100.77",
			Method:   "GET",
			Path:     "/api/accounts",
			RawQuery: "filter=1%27+UNION+SELECT+password+FROM+users--",
		},
		"fingerprint": waf.ClientFingerprint{
			TLSVersion:     0x0301,
			CipherSuites:   []uint16{0x002f},
			UserAgent:      "Mozilla/5.0 Chrome/125.0.0.0 sqlmap/1.8",
			AcceptLanguage: "",
		},
	})
	app.SetPrincipalResolver(func(_ context.Context, userID string) (*security.Principal, error) {
		return &security.Principal{ID: userID, Roles: []string{"admin"}}, nil
	})
	wafAdminTok, err := app.TokenSigner.Sign("waf-admin", time.Minute, nil)
	if err != nil {
		t.Fatalf("TokenSigner.Sign: %v", err)
	}

	wafRec := httptest.NewRecorder()
	wafReq := httptest.NewRequest(http.MethodPost, "/api/waf/inspect", bytes.NewReader(attackPayload))
	wafReq.Header.Set("Content-Type", "application/json")
	wafReq.Header.Set("Authorization", "Bearer "+wafAdminTok)
	app.ServeHTTP(wafRec, wafReq)
	if wafRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden from /api/waf/inspect, got %d (%s)", wafRec.Code, wafRec.Body.String())
	}
	if len(app.WAF.RecentAttackEvents()) == 0 {
		t.Fatalf("expected recorded WAF attack telemetry events")
	}
	anonTelRec := httptest.NewRecorder()
	anonTelReq := httptest.NewRequest(http.MethodGet, "/_rawgo/inspector/waf/telemetry", nil)
	app.ServeHTTP(anonTelRec, anonTelReq)
	if anonTelRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized from anonymous /_rawgo/inspector/waf/telemetry, got %d", anonTelRec.Code)
	}

	telRec := httptest.NewRecorder()
	telReq := httptest.NewRequest(http.MethodGet, "/_rawgo/inspector/waf/telemetry", nil)
	telReq.Header.Set("Authorization", "Bearer "+wafAdminTok)
	app.ServeHTTP(telRec, telReq)
	if telRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from /_rawgo/inspector/waf/telemetry, got %d", telRec.Code)
	}

	hookDec := security.EvaluateWAFHook(httptest.NewRequest("GET", "//.env", nil))
	if hookDec.Allowed || hookDec.Verdict != "BLOCK" {
		t.Fatalf("expected security.EvaluateWAFHook to block /.env via BPF program, got %+v", hookDec)
	}

	// =========================================================================
	// 4. Content-Addressable OCI Layer Store, Sandbox RootFS & Blue-Green Canary Rollout with Auto-SLO Rollback
	// =========================================================================
	layerDesc, err := app.Deploy.Layers.BuildLayerFromFiles(map[string][]byte{
		"bin/checkout":   []byte("checkout-v2-binary"),
		"etc/app.config": []byte("mode=canary\n"),
	}, nil)
	if err != nil {
		t.Fatalf("BuildLayerFromFiles failed: %v", err)
	}
	manifestDesc, _, err := app.Deploy.Layers.BuildManifest("rawgo/checkout:v2.1.0", deploy.OCIImageConfig{
		Architecture: "arm64",
		OS:           "linux",
	}, []deploy.OCIDescriptor{layerDesc}, nil)
	if err != nil {
		t.Fatalf("BuildManifest failed: %v", err)
	}
	extracted, err := app.Deploy.Layers.AssembleRootFS("rawgo/checkout:v2.1.0", filepath.Join(tmpDir, "sandbox-rootfs"))
	if err != nil || len(extracted) != 2 {
		t.Fatalf("AssembleRootFS failed: extracted=%v err=%v", extracted, err)
	}

	rolloutSt, err := app.Deploy.StartRollout(deploy.RolloutSpec{
		ServiceName:      "checkout",
		StableSlot:       "blue",
		CanarySlot:       "green",
		StableImage:      "rawgo/checkout:v2.0.0",
		CanaryImage:      manifestDesc.Digest,
		StableBackendURL: "http://127.0.0.1:18081",
		CanaryBackendURL: "http://127.0.0.1:18082",
		CanarySteps:      []int{20, 50, 100},
		SLO: deploy.SLOThresholds{
			MaxErrorRate:   0.02,
			MaxP99Latency:  200 * time.Millisecond,
			MinSampleCount: 5,
		},
	})
	if err != nil || rolloutSt.CanaryWeight != 20 || rolloutSt.StableWeight != 80 {
		t.Fatalf("unexpected initial rollout status: %+v err=%v", rolloutSt, err)
	}

	// Record elevated error rate in app.Monitor for "canary:checkout" and verify automatic rollback!
	now := time.Now().UTC()
	for i := 0; i < 10; i++ {
		success := i >= 3 // 30% error rate (> 2% threshold)
		app.Monitor.SLOs.RecordEventAt("canary:checkout", now, success, 85.0)
	}
	afterEval, rolledBack, err := app.Deploy.EvaluateCanaryFromMonitor("checkout")
	if err != nil || !rolledBack || afterEval.Phase != deploy.PhaseRolledBack || afterEval.CanaryWeight != 0 || afterEval.StableWeight != 100 {
		t.Fatalf("expected automatic SLO rollback via app.Monitor, got rolledBack=%v st=%+v err=%v", rolledBack, afterEval, err)
	}
	slotSt, ok := app.Deploy.SlotTracker.GetSlotStatus("checkout")
	if !ok || slotSt.StableWeight != 100 || slotSt.CanaryWeight != 0 {
		t.Fatalf("expected pm.RolloutSlotTracker to reflect 100%% stable after rollback, got %+v", slotSt)
	}
}
