package mvc

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/actor"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/gossip"
	"github.com/ericsonweah/rawgo/primitives/tsdb"
)

func TestMVCGoStrengthsWave2DurableTSDBRemoteActorAndGossipCluster(t *testing.T) {
	// 1. Verify IntegratedPrimitives count invariant == 300 and v0.2.0 versions for actor, gossip, tsdb
	prims := IntegratedPrimitives()
	if len(prims) < 300 {
		t.Fatalf("expected >= 300 IntegratedPrimitives(), got %d", len(prims))
	}
	wantVers := map[string]string{
		"actor":  "v0.2.0",
		"gossip": "v0.2.0",
		"tsdb":   "v0.2.0",
	}
	for _, p := range prims {
		if want, ok := wantVers[p.Name]; ok && p.Version != want {
			t.Fatalf("expected IntegratedPrimitive %s version %s, got %s", p.Name, want, p.Version)
		}
	}

	dirA := t.TempDir()
	dirB := t.TempDir()
	mkCfg := func(name, dir string) *config.Config {
		c := config.New()
		c.Set("APP_NAME", name)
		c.Set("ACTOR_NODE_NAME", name)
		c.Set("APP_ENV", "testing")
		c.Set("APP_SECRET", "0123456789abcdef0123456789abcdef")
		c.Set("DATA_DIR", dir)
		return c
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	appA, err := New(Options{
		Config:               mkCfg("RawGo-Wave2-A", dirA),
		DataDir:              dirA,
		EnablePersistentTSDB: true,
	})
	if err != nil {
		t.Fatalf("New appA: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, appA.TokenSigner)
	appB, err := New(Options{
		Config:  mkCfg("RawGo-Wave2-B", dirB),
		DataDir: dirB,
	})
	if err != nil {
		_ = appA.Shutdown(ctx)
		t.Fatalf("New appB: %v", err)
	}
	defer appB.Shutdown(context.Background())

	// 2. Durable TSDB ingest, checkpoint, Prometheus exposition & restart recovery via MVC routes
	baseTS := int64(1700002000000)
	for i := int64(1); i <= 10; i++ {
		body, _ := json.Marshal(map[string]any{
			"metric":       "mvc_http_latency_ms",
			"labels":       map[string]string{"service": "orders", "env": "prod"},
			"timestamp_ms": baseTS + i*1000,
			"value":        float64(i * 10),
		})
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/tsdb/ingest", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		requesttest.ServeBearer(t, appA.TokenSigner, appA, rec, req)
		if rec.Code != http.StatusOK {
			_ = appA.Shutdown(ctx)
			t.Fatalf("POST /api/tsdb/ingest status=%d body=%s", rec.Code, rec.Body.String())
		}
	}

	unauthCpRec := httptest.NewRecorder()
	appA.ServeHTTP(unauthCpRec, httptest.NewRequest(http.MethodPost, "/api/tsdb/checkpoint", nil))
	if unauthCpRec.Code != http.StatusForbidden {
		_ = appA.Shutdown(ctx)
		t.Fatalf("expected CSRF 403 on bare form-style POST /api/tsdb/checkpoint, got %d", unauthCpRec.Code)
	}

	cpRec := httptest.NewRecorder()
	cpReq := httptest.NewRequest(http.MethodPost, "/api/tsdb/checkpoint", strings.NewReader("{}"))
	cpReq.Header.Set("Content-Type", "application/json")
	requesttest.ServeBearer(t, appA.TokenSigner, appA, cpRec, cpReq)
	if cpRec.Code != http.StatusOK {
		_ = appA.Shutdown(ctx)
		t.Fatalf("POST /api/tsdb/checkpoint status=%d body=%s", cpRec.Code, cpRec.Body.String())
	}

	mRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, appA.TokenSigner, appA, mRec, httptest.NewRequest(http.MethodGet, "/api/tsdb/metrics", nil))
	if mRec.Code != http.StatusOK || !strings.Contains(mRec.Body.String(), `mvc_http_latency_ms{env="prod",service="orders"} 100`) {
		_ = appA.Shutdown(ctx)
		t.Fatalf("unexpected /api/tsdb/metrics: code=%d body=%s", mRec.Code, mRec.Body.String())
	}

	// 3. Cross-MVC-App "RACT1" TCP Actor Ask & "RGS1"/"RGST1" UDP+TCP Gossip sync
	secret := []byte("mvc-wave2-cluster-secret")
	trA, err := appA.Actors.StartTCPTransport(ctx, actor.TCPTransportConfig{BindAddr: "127.0.0.1:0", ClusterSecret: secret})
	if err != nil {
		_ = appA.Shutdown(ctx)
		t.Fatalf("appA StartTCPTransport: %v", err)
	}
	trB, err := appB.Actors.StartTCPTransport(ctx, actor.TCPTransportConfig{BindAddr: "127.0.0.1:0", ClusterSecret: secret})
	if err != nil {
		_ = appA.Shutdown(ctx)
		t.Fatalf("appB StartTCPTransport: %v", err)
	}
	trA.RegisterPeer(appB.Actors.System.NodeName(), trB.Addr())
	trB.RegisterPeer(appA.Actors.System.NodeName(), trA.Addr())

	appB.Actors.System.RegisterGrainKind("cart", actor.FromProducer(func() actor.Actor {
		items := 0
		return actor.ActorFunc(func(c *actor.Context) {
			if add, ok := c.Message().(float64); ok {
				items += int(add)
				c.Respond(items)
			}
		})
	}))
	remoteCart := actor.PID{Node: appB.Actors.System.NodeName(), ID: "grain:cart/user-77"}
	cartRes, err := appA.Actors.System.Ask(ctx, remoteCart, 3.0, 2*time.Second)
	if err != nil || cartRes != float64(3) {
		_ = appA.Shutdown(ctx)
		t.Fatalf("expected cross-MVC RACT1 Ask result 3, got %v err=%v", cartRes, err)
	}

	agA, err := appA.Gossip.StartClusterAgent(ctx, gossip.ClusterConfig{
		NodeID:        "mvc-gossip-a",
		BindUDPAddr:   "127.0.0.1:0",
		BindTCPAddr:   "127.0.0.1:0",
		ClusterSecret: secret,
	})
	if err != nil {
		_ = appA.Shutdown(ctx)
		t.Fatalf("appA StartClusterAgent: %v", err)
	}
	agB, err := appB.Gossip.StartClusterAgent(ctx, gossip.ClusterConfig{
		NodeID:        "mvc-gossip-b",
		BindUDPAddr:   "127.0.0.1:0",
		BindTCPAddr:   "127.0.0.1:0",
		ClusterSecret: secret,
	})
	if err != nil {
		_ = appA.Shutdown(ctx)
		t.Fatalf("appB StartClusterAgent: %v", err)
	}
	if err := agB.Join(ctx, agA.UDPAddr()); err != nil {
		_ = appA.Shutdown(ctx)
		t.Fatalf("agB.Join: %v", err)
	}
	agA.Store().Put("release:flag", "canary-42", 500)
	if _, _, err := agB.SyncAntiEntropyTCP(ctx, agA.TCPAddr()); err != nil {
		_ = appA.Shutdown(ctx)
		t.Fatalf("agB.SyncAntiEntropyTCP: %v", err)
	}
	if got, ok := agB.Store().Get("release:flag"); !ok || got.Value != "canary-42" {
		_ = appA.Shutdown(ctx)
		t.Fatalf("expected agB store to receive release:flag=canary-42, got %+v", got)
	}

	// Shut down appA (releasing TSDB flock + closing Actor TCP & Gossip UDP/TCP sockets) and verify durable TSDB reopen!
	if err := appA.Shutdown(ctx); err != nil {
		t.Fatalf("appA.Shutdown: %v", err)
	}
	insp, err := tsdb.InspectWALDir(filepath.Join(dirA, "tsdb"))
	if err != nil || !insp.SnapshotExists || !insp.CRC32CValid {
		t.Fatalf("expected valid TSDB checkpoint/WAL on disk after Shutdown, got %+v err=%v", insp, err)
	}

	appA2, err := New(Options{
		Config:               mkCfg("RawGo-Wave2-A", dirA),
		DataDir:              dirA,
		EnablePersistentTSDB: true,
	})
	if err != nil {
		t.Fatalf("reopen appA2: %v", err)
	}
	defer appA2.Shutdown(context.Background())

	qVec, err := appA2.TSDB.QueryInstant(`quantile_over_time(0.90, mvc_http_latency_ms{service="orders",env="prod"}[1m])`, baseTS+10_000)
	if err != nil || len(qVec) != 1 || qVec[0].Value < 90.0 {
		t.Fatalf("expected recovered p90 >= 90ms on appA2, got %+v err=%v", qVec, err)
	}
}
