package mvc_test

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/discovery"
	"github.com/ericsonweah/rawgo/primitives/servicemesh"
)

func newWave3MVCConfig(t *testing.T, appName, actorNode, crdtNode string) *config.Config {
	t.Helper()
	cfg := config.New()
	cfg.Set("APP_NAME", appName)
	cfg.Set("APP_SECRET", "wave3-sqlite-v040-mvc-secret-value-2026")
	cfg.Set("ACTOR_NODE_NAME", actorNode)
	cfg.Set("CRDT_NODE_ID", crdtNode)
	cfg.Set("CRDT_CLUSTER_SECRET", "wave3-mvc-crdt-hmac-secret")
	return cfg
}

func TestMVCGoStrengthsWave3AndSQLiteV040EndToEnd(t *testing.T) {
	// 1. Verify 300 integrated primitives and exact Wave 3 + SQLite v0.4.0 semantic versions.
	prims := mvc.IntegratedPrimitives()
	if len(prims) < 300 {
		t.Fatalf("len(IntegratedPrimitives()) = %d, want >= 300", len(prims))
	}
	versions := make(map[string]string, len(prims))
	for _, p := range prims {
		versions[p.Name] = p.Version
	}
	for wantName, wantVer := range map[string]string{
		"lsm":         "v0.2.0",
		"discovery":   "v0.2.0",
		"servicemesh": "v0.2.0",
		"crdt":        "v0.3.0",
		"sqlite":      "v0.17.0",
	} {
		if got := versions[wantName]; got != wantVer {
			t.Fatalf("IntegratedPrimitives()[%q] = %q, want %q", wantName, got, wantVer)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	dirA := t.TempDir()
	dirB := t.TempDir()

	appA, err := mvc.New(mvc.Options{
		Config:               newWave3MVCConfig(t, "Wave3NodeA", "wave3-actor-a", "wave3-crdt-a"),
		DataDir:              dirA,
		EnablePersistentCRDT: true,
	})
	if err != nil {
		t.Fatalf("mvc.New appA: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, appA.TokenSigner)
	appAClosed := false
	defer func() {
		if !appAClosed {
			_ = appA.Shutdown(context.Background())
		}
	}()

	appB, err := mvc.New(mvc.Options{
		Config:  newWave3MVCConfig(t, "Wave3NodeB", "wave3-actor-b", "wave3-crdt-b"),
		DataDir: dirB,
	})
	if err != nil {
		t.Fatalf("mvc.New appB: %v", err)
	}
	defer func() { _ = appB.Shutdown(context.Background()) }()

	// =========================================================================
	// 2. LSM v0.2.0: MVCC Snapshot, Compaction, /api/lsm/inspect & LOCK Durability
	// =========================================================================
	if err := appA.LSM.Put(ctx, "acct:0001", []byte(`{"balance":1000}`)); err != nil {
		t.Fatalf("appA.LSM.Put: %v", err)
	}
	snap := appA.LSM.NewSnapshot()
	if err := appA.LSM.Put(ctx, "acct:0001", []byte(`{"balance":2500}`)); err != nil {
		_ = snap.Close()
		t.Fatalf("appA.LSM.Put update: %v", err)
	}
	if err := appA.LSM.Flush(ctx); err != nil {
		_ = snap.Close()
		t.Fatalf("appA.LSM.Flush: %v", err)
	}
	if err := appA.LSM.CompactAll(ctx); err != nil {
		_ = snap.Close()
		t.Fatalf("appA.LSM.CompactAll: %v", err)
	}
	snapVal, snapOK, err := snap.Get([]byte("acct:0001"))
	_ = snap.Close()
	if err != nil || !snapOK || string(snapVal) != `{"balance":1000}` {
		t.Fatalf("expected MVCC Snapshot isolation balance=1000, got ok=%v val=%q err=%v", snapOK, string(snapVal), err)
	}
	// Write one more key to RGLSMWL2 WAL without flushing before restart test
	if err := appA.LSM.Put(ctx, "acct:wal-only", []byte(`{"balance":777}`)); err != nil {
		t.Fatalf("appA.LSM.Put wal-only: %v", err)
	}

	inspReq := httptest.NewRequest(http.MethodGet, "/api/lsm/inspect", nil)
	inspRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, appA.TokenSigner, appA.Router, inspRec, inspReq)
	if inspRec.Code != http.StatusOK {
		t.Fatalf("GET /api/lsm/inspect = %d: %s", inspRec.Code, inspRec.Body.String())
	}
	if !strings.Contains(inspRec.Body.String(), `"manifest_valid":true`) || !strings.Contains(inspRec.Body.String(), `"all_sstables_crc_valid":true`) {
		t.Fatalf("unexpected /api/lsm/inspect payload: %s", inspRec.Body.String())
	}

	// =========================================================================
	// 3. Discovery v0.2.0 -> ServiceMesh v0.2.0 Live L7 ProxyHandler Coordination
	// =========================================================================
	var upstreamAttempts atomic.Int64
	upstreamSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if upstreamAttempts.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable) // first idempotent GET attempt fails -> retried
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"service":"billing","ok":true}`))
	}))
	defer upstreamSrv.Close()

	if _, err := appA.Discovery.Register(ctx, discovery.RegisterRequest{
		OwnerID:    "mvc-wave3-test",
		Generation: 1,
		TTL:        30 * time.Second,
		Instance: discovery.Instance{
			Namespace:  "prod",
			Service:    "billing",
			InstanceID: "billing-1",
			Version:    "v2.0.0",
			Zone:       "us-east-1a",
			Endpoints:  []discovery.Endpoint{{Name: "http", Protocol: "http", Address: upstreamSrv.URL}},
		},
	}); err != nil {
		t.Fatalf("appA.Discovery.Register: %v", err)
	}

	ackResps, err := appA.ServiceMesh.SyncClusterFromDiscovery(ctx, "prod", "billing", "/mesh/billing")
	if err != nil || len(ackResps) == 0 || !ackResps[0].ACK {
		t.Fatalf("SyncClusterFromDiscovery failed: resps=%+v err=%v", ackResps, err)
	}

	meshProxySrv := httptest.NewServer(appA.ServiceMesh.ProxyHandler(servicemesh.ProxyOptions{}))
	defer meshProxySrv.Close()

	proxyResp, err := http.Get(meshProxySrv.URL + "/mesh/billing/invoices")
	if err != nil {
		t.Fatalf("GET via ServiceMesh ProxyHandler failed: %v", err)
	}
	proxyBody, _ := io.ReadAll(proxyResp.Body)
	_ = proxyResp.Body.Close()
	if proxyResp.StatusCode != http.StatusOK || proxyResp.Header.Get("X-RawGo-Mesh-Cluster") != "billing" {
		t.Fatalf("unexpected ServiceMesh proxy response: code=%d cluster=%q body=%q",
			proxyResp.StatusCode, proxyResp.Header.Get("X-RawGo-Mesh-Cluster"), string(proxyBody))
	}
	if upstreamAttempts.Load() != 2 {
		t.Fatalf("expected 2 upstream attempts (1 transient 503 + 1 retry), got %d", upstreamAttempts.Load())
	}

	// =========================================================================
	// 4. CRDT v0.2.0: AWSet + DeleteText + Cross-MVC RCRD1 TCP Anti-Entropy Sync
	// =========================================================================
	addrA, err := appA.CRDT.StartSyncNode("127.0.0.1:0", "wave3-mvc-crdt-hmac-secret")
	if err != nil {
		t.Fatalf("appA.CRDT.StartSyncNode: %v", err)
	}
	addrB, err := appB.CRDT.StartSyncNode("127.0.0.1:0", "wave3-mvc-crdt-hmac-secret")
	if err != nil {
		t.Fatalf("appB.CRDT.StartSyncNode: %v", err)
	}
	_ = addrA

	postJSON := func(app *mvc.App, path string, payload any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		requesttest.ServeBearer(t, app.TokenSigner, app.Router, rec, req)
		return rec
	}

	// Bare form-style POST without Content-Type: application/json must still be blocked by CSRF (403)
	csrfRec := httptest.NewRecorder()
	appA.Router.ServeHTTP(csrfRec, httptest.NewRequest(http.MethodPost, "/api/crdt/sync-tcp", nil))
	if csrfRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 CSRF block on bare POST /api/crdt/sync-tcp, got %d", csrfRec.Code)
	}

	mutRecA := postJSON(appA, "/api/crdt/mutate", map[string]any{
		"doc_id":     "doc:runbook",
		"register":   "owner",
		"value":      "sre-platform",
		"counter":    "revisions",
		"delta":      5,
		"awset_key":  "labels",
		"awset_add":  "zero-deps",
		"text_key":   "title",
		"text_index": 0,
		"text_val":   "RawGo Legacy Mesh",
	})
	if mutRecA.Code != http.StatusOK {
		t.Fatalf("POST /api/crdt/mutate A1 = %d: %s", mutRecA.Code, mutRecA.Body.String())
	}
	// Delete "Legacy " from RGAText and add/remove an AWSet label
	mutRecA2 := postJSON(appA, "/api/crdt/mutate", map[string]any{
		"doc_id":          "doc:runbook",
		"awset_key":       "labels",
		"awset_add":       "obsolete",
		"text_key":        "title",
		"text_index":      6,
		"text_delete_len": 7,
	})
	if mutRecA2.Code != http.StatusOK {
		t.Fatalf("POST /api/crdt/mutate A2 = %d: %s", mutRecA2.Code, mutRecA2.Body.String())
	}
	_ = postJSON(appA, "/api/crdt/mutate", map[string]any{
		"doc_id":       "doc:runbook",
		"awset_key":    "labels",
		"awset_remove": "obsolete",
	})

	mutRecB := postJSON(appB, "/api/crdt/mutate", map[string]any{
		"doc_id":    "doc:runbook",
		"counter":   "revisions",
		"delta":     3,
		"awset_key": "labels",
		"awset_add": "rcrd1-tcp",
	})
	if mutRecB.Code != http.StatusOK {
		t.Fatalf("POST /api/crdt/mutate B = %d: %s", mutRecB.Code, mutRecB.Body.String())
	}

	syncRec := postJSON(appA, "/api/crdt/sync-tcp", map[string]any{
		"peer_addr": addrB,
		"doc_id":    "doc:runbook",
	})
	if syncRec.Code != http.StatusOK {
		t.Fatalf("POST /api/crdt/sync-tcp = %d: %s", syncRec.Code, syncRec.Body.String())
	}

	docA := appA.CRDT.Document("doc:runbook")
	docB := appB.CRDT.Document("doc:runbook")
	if docA.MerkleDigest() != docB.MerkleDigest() {
		t.Fatalf("CRDT MerkleDigest mismatch after RCRD1 TCP sync: A=%s B=%s", docA.MerkleDigest(), docB.MerkleDigest())
	}
	if gotText := docB.TextValue("title"); gotText != "RawGo Mesh" {
		t.Fatalf("converged RGAText = %q, want %q", gotText, "RawGo Mesh")
	}
	if gotRev := docB.CounterValue("revisions"); gotRev != 8 {
		t.Fatalf("converged PNCounter revisions = %d, want 8", gotRev)
	}

	// =========================================================================
	// 5. SQLite v0.4.0: WITHOUT ROWID + json_each/json_tree/->> + 2D R-Tree Spatial
	// =========================================================================
	sqlDB, err := appA.SQLite.Open("spatial_catalog_v040.sqlite")
	if err != nil {
		t.Fatalf("appA.SQLite.Open: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `
		PRAGMA journal_mode = WAL;
		PRAGMA foreign_keys = ON;

		CREATE TABLE hubs (
			region_code TEXT,
			hub_code TEXT,
			metadata_json TEXT NOT NULL,
			PRIMARY KEY (region_code, hub_code DESC)
		) WITHOUT ROWID;

		CREATE VIRTUAL TABLE hub_bounds USING rtree(
			id,
			min_lat, max_lat,
			min_lon, max_lon
		);

		CREATE TABLE hub_rtree_map (
			rtree_id INTEGER PRIMARY KEY,
			region_code TEXT NOT NULL,
			hub_code TEXT NOT NULL
		) WITHOUT ROWID;
	`); err != nil {
		t.Fatalf("SQLite v0.4.0 DDL failed: %v", err)
	}

	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO hubs (region_code, hub_code, metadata_json) VALUES
			('US-WEST', 'SFO-01', '{"tier":"edge","tags":["nvme","rtree"],"ports":[443,8443]}'),
			('US-WEST', 'SEA-02', '{"tier":"core","tags":["nvme","cold"],"ports":[443]}'),
			('US-EAST', 'NYC-01', '{"tier":"edge","tags":["rtree","fips"],"ports":[443,9443]}');

		INSERT INTO hub_bounds (id, min_lat, max_lat, min_lon, max_lon) VALUES
			(1, 37.60, 37.85, -122.55, -122.35),
			(2, 47.50, 47.75, -122.45, -122.25),
			(3, 40.65, 40.85, -74.10, -73.90);

		INSERT INTO hub_rtree_map (rtree_id, region_code, hub_code) VALUES
			(1, 'US-WEST', 'SFO-01'),
			(2, 'US-WEST', 'SEA-02'),
			(3, 'US-EAST', 'NYC-01');
	`); err != nil {
		t.Fatalf("SQLite v0.4.0 seed failed: %v", err)
	}

	// Query combining 2D R-Tree spatial bounding box, WITHOUT ROWID clustered lookup, ->> operator, and correlated json_each!
	var matchedHub, matchedTier, tagsAgg string
	if err := sqlDB.QueryRowContext(ctx, `
		SELECT
			h.hub_code,
			h.metadata_json ->> '$.tier',
			json_group_array(j.value)
		FROM hub_bounds AS b
		JOIN hub_rtree_map AS m ON m.rtree_id = b.id
		JOIN hubs AS h ON h.region_code = m.region_code AND h.hub_code = m.hub_code,
		json_each(h.metadata_json, '$.tags') AS j
		WHERE b.max_lat >= 37.70 AND b.min_lat <= 37.80
		  AND b.max_lon >= -122.50 AND b.min_lon <= -122.40
		GROUP BY h.hub_code, h.metadata_json
	`).Scan(&matchedHub, &matchedTier, &tagsAgg); err != nil {
		t.Fatalf("SQLite v0.4.0 R-Tree + WITHOUT ROWID + json_each query failed: %v", err)
	}
	if matchedHub != "SFO-01" || matchedTier != "edge" || tagsAgg != `["nvme","rtree"]` {
		t.Fatalf("unexpected spatial+JSON result: hub=%q tier=%q tags=%s", matchedHub, matchedTier, tagsAgg)
	}

	// Verify recursive json_tree over WITHOUT ROWID row
	var treeNodeCount int
	if err := sqlDB.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM hubs AS h, json_tree(h.metadata_json) AS jt
		WHERE h.region_code = 'US-WEST' AND h.hub_code = 'SFO-01'
	`).Scan(&treeNodeCount); err != nil || treeNodeCount < 7 {
		t.Fatalf("SQLite v0.4.0 json_tree count = %d (want >= 7), err=%v", treeNodeCount, err)
	}

	if _, err := sqlDB.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatalf("wal_checkpoint: %v", err)
	}

	// =========================================================================
	// 6. Shutdown appA cleanly (releasing LSM, CRDT & SQLite LOCKs) & Reopen on dirA
	// =========================================================================
	expectedDigest := docA.MerkleDigest()
	if err := appA.Shutdown(ctx); err != nil {
		t.Fatalf("appA.Shutdown: %v", err)
	}
	appAClosed = true

	sqliteFile := filepath.Join(dirA, "sqlite", "spatial_catalog_v040.sqlite")
	if sqliteBin, lookErr := exec.LookPath("sqlite3"); lookErr == nil {
		out, cErr := exec.Command(sqliteBin, sqliteFile, "PRAGMA integrity_check;").CombinedOutput()
		if cErr != nil || strings.TrimSpace(string(out)) != "ok" {
			t.Fatalf("/usr/bin/sqlite3 PRAGMA integrity_check failed: err=%v out=%q", cErr, string(out))
		}
	}

	appAReopened, err := mvc.New(mvc.Options{
		Config:               newWave3MVCConfig(t, "Wave3NodeA", "wave3-actor-a", "wave3-crdt-a"),
		DataDir:              dirA,
		EnablePersistentCRDT: true,
	})
	if err != nil {
		t.Fatalf("mvc.New appAReopened on same DataDir failed (LOCK leak?): %v", err)
	}
	defer func() { _ = appAReopened.Shutdown(context.Background()) }()

	// Verify LSM SSTable + WAL keys survived restart
	for wantKey, wantVal := range map[string]string{
		"acct:0001":     `{"balance":2500}`,
		"acct:wal-only": `{"balance":777}`,
	} {
		gotVal, ok, err := appAReopened.LSM.Get(ctx, wantKey)
		if err != nil || !ok || string(gotVal) != wantVal {
			t.Fatalf("reopened LSM.Get(%q) = (%q, %v, %v), want %q", wantKey, string(gotVal), ok, err, wantVal)
		}
	}

	// Verify CRDT RWCRDWL1 DocumentStore recovered exact converged document state & Merkle digest
	recoveredDoc := appAReopened.CRDT.Document("doc:runbook")
	if recoveredDoc.MerkleDigest() != expectedDigest || recoveredDoc.TextValue("title") != "RawGo Mesh" {
		t.Fatalf("reopened CRDT doc mismatch: digest=%s (want %s) title=%q",
			recoveredDoc.MerkleDigest(), expectedDigest, recoveredDoc.TextValue("title"))
	}

	// Verify SQLite FileReport marks WITHOUT ROWID tables and passes pure-Go IntegrityCheck
	fileRep, err := appAReopened.SQLite.Inspect("spatial_catalog_v040.sqlite")
	if err != nil || !fileRep.IntegrityOK {
		t.Fatalf("reopened SQLite.Inspect failed: rep=%+v err=%v", fileRep, err)
	}
	sawWithoutRowID := false
	for _, tbl := range fileRep.Tables {
		if tbl.Name == "hubs" && tbl.WithoutRowID {
			sawWithoutRowID = true
		}
	}
	if !sawWithoutRowID {
		t.Fatalf("expected TableReport(hubs).WithoutRowID == true, got tables=%+v", fileRep.Tables)
	}
}
