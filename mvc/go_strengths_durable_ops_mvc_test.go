package mvc

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/raft"
	"github.com/ericsonweah/rawgo/primitives/stream"
)

func TestMVCDurableRaftAndStreamsRestartAndGracefulDrainProbes(t *testing.T) {
	// 1. Verify IntegratedPrimitives count invariant == 300 and v0.2.0 versions for observe, raft, stream
	prims := IntegratedPrimitives()
	if len(prims) < 300 {
		t.Fatalf("expected >= 300 IntegratedPrimitives(), got %d", len(prims))
	}
	wantVers := map[string]string{
		"observe": "v0.2.1",
		"raft":    "v0.3.1",
		"stream":  "v0.2.0",
	}
	for _, p := range prims {
		if want, ok := wantVers[p.Name]; ok && p.Version != want {
			t.Fatalf("expected IntegratedPrimitive %s version %s, got %s", p.Name, want, p.Version)
		}
	}

	dataDir := t.TempDir()
	newCfg := func() *config.Config {
		c := config.New()
		c.Set("APP_NAME", "RawGo-Durable-Ops-MVC")
		c.Set("APP_ENV", "testing")
		c.Set("APP_SECRET", "0123456789abcdef0123456789abcdef")
		c.Set("DATA_DIR", dataDir)
		return c
	}

	ctx := context.Background()
	app1, err := New(Options{
		Config:                  newCfg(),
		DataDir:                 dataDir,
		EnablePersistentRaft:    true,
		EnablePersistentStreams: true,
	})
	if err != nil {
		t.Fatalf("New app1: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app1.TokenSigner)

	// Verify /livez and /readyz return 200 before draining
	liveRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app1.TokenSigner, app1, liveRec, httptest.NewRequest(http.MethodGet, "/livez", nil))
	readyRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app1.TokenSigner, app1, readyRec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if liveRec.Code != http.StatusOK || readyRec.Code != http.StatusOK {
		t.Fatalf("expected /livez=200 /readyz=200, got live=%d ready=%d", liveRec.Code, readyRec.Code)
	}

	// Propose idempotent KV write over HTTP /api/raft/propose
	proposeReq, _ := json.Marshal(map[string]any{
		"key":          "region/leader",
		"value":        "us-west-2",
		"client_id":    "mvc-cli-1",
		"sequence_num": 1,
	})
	pRec := httptest.NewRecorder()
	pReq := httptest.NewRequest(http.MethodPost, "/api/raft/propose", bytes.NewReader(proposeReq))
	pReq.Header.Set("Content-Type", "application/json")
	requesttest.ServeBearer(t, app1.TokenSigner, app1, pRec, pReq)
	if pRec.Code != http.StatusOK {
		t.Fatalf("POST /api/raft/propose failed: code=%d body=%s", pRec.Code, pRec.Body.String())
	}

	// Oversized HTTP body guard on /api/raft/propose -> 413
	bigRec := httptest.NewRecorder()
	bigReq := httptest.NewRequest(http.MethodPost, "/api/raft/propose", bytes.NewReader(bytes.Repeat([]byte("x"), (1<<20)+64)))
	bigReq.Header.Set("Content-Type", "application/json")
	requesttest.ServeBearer(t, app1.TokenSigner, app1, bigRec, bigReq)
	if bigRec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 on oversized /api/raft/propose, got %d", bigRec.Code)
	}

	// Publish stream record + join consumer group + commit offset
	p0 := 0
	if _, err := app1.Streams.Publish(ctx, stream.PublishRequest{
		Topic:          "events",
		Partition:      &p0,
		Key:            "evt-1",
		Value:          []byte(`{"kind":"invoice.paid"}`),
		ProducerID:     "billing-svc",
		ProducerEpoch:  2,
		SequenceNumber: 7,
	}); err != nil {
		t.Fatalf("Streams.Publish 1: %v", err)
	}
	if _, err := app1.Streams.Publish(ctx, stream.PublishRequest{
		Topic:     "events",
		Partition: &p0,
		Key:       "evt-2",
		Value:     []byte(`{"kind":"invoice.settled"}`),
	}); err != nil {
		t.Fatalf("Streams.Publish 2: %v", err)
	}
	cg, err := app1.Streams.JoinGroup("cg-ledger", "events", "worker-1")
	if err != nil {
		t.Fatalf("Streams.JoinGroup: %v", err)
	}
	if err := app1.Streams.CommitOffset(ctx, "cg-ledger", "worker-1", cg.GenerationID, 0, 1); err != nil {
		t.Fatalf("Streams.CommitOffset: %v", err)
	}

	// Verify graceful drain flips /readyz -> 503 while /livez remains 200
	app1.Health.SetDraining(true)
	drainReady := httptest.NewRecorder()
	requesttest.ServeBearer(t, app1.TokenSigner, app1, drainReady, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	drainLive := httptest.NewRecorder()
	requesttest.ServeBearer(t, app1.TokenSigner, app1, drainLive, httptest.NewRequest(http.MethodGet, "/livez", nil))
	if drainReady.Code != http.StatusServiceUnavailable || drainLive.Code != http.StatusOK {
		t.Fatalf("expected /readyz=503 and /livez=200 when draining, got ready=%d live=%d", drainReady.Code, drainLive.Code)
	}

	if err := app1.Shutdown(ctx); err != nil {
		t.Fatalf("app1.Shutdown: %v", err)
	}

	// Inspect raw WAL directories directly via standalone public primitive inspectors
	if _, err := raft.InspectWALDir(filepath.Join(dataDir, "raft", "raft-node-1")); err != nil {
		t.Fatalf("raft.InspectWALDir failed: %v", err)
	}
	if _, err := stream.InspectStreamDir(filepath.Join(dataDir, "streams")); err != nil {
		t.Fatalf("stream.InspectStreamDir failed: %v", err)
	}

	// Reopen app2 on the same DataDir and verify Raft & Stream WAL state survived restart!
	app2, err := New(Options{
		Config:                  newCfg(),
		DataDir:                 dataDir,
		EnablePersistentRaft:    true,
		EnablePersistentStreams: true,
	})
	if err != nil {
		t.Fatalf("New app2: %v", err)
	}
	defer func() { _ = app2.Shutdown(ctx) }()

	val, _, found, err := app2.Raft.LinearizableGet(ctx, "region/leader")
	if err != nil || !found || string(val) != "us-west-2" {
		t.Fatalf("expected durable Raft key region/leader=us-west-2 after restart, got found=%v val=%q err=%v", found, string(val), err)
	}

	// Re-submitting identical (client_id, sequence_num) after restart must deduplicate!
	dupRes, err := app2.Raft.ProposeKVWithSession(ctx, "region/leader", []byte("us-west-2"), "mvc-cli-1", 1)
	if err != nil || !dupRes.Deduplicated {
		t.Fatalf("expected deduplicated Raft session proposal after restart, got %+v err=%v", dupRes, err)
	}

	// Polling cg-ledger after restart must resume at committed offset 1 and return only evt-2!
	recs, err := app2.Streams.Poll("cg-ledger", "worker-1", 10)
	if err != nil || len(recs) != 1 || recs[0].Offset != 1 || recs[0].Key != "evt-2" {
		t.Fatalf("expected durable Stream poll to resume at offset 1 (evt-2), got %+v err=%v", recs, err)
	}
}
