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
	"github.com/ericsonweah/rawgo/primitives/parquet"
)

func TestMVCParquetColumnarArchiveSTMConcurrencyZKPCircuitAndShardingRouterEndToEnd(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-108-Primitives-Suite")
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

	if len(IntegratedPrimitives()) < 108 {
		t.Fatalf("expected >= 108 IntegratedPrimitives, got %d", len(IntegratedPrimitives()))
	}

	// =========================================================================
	// 1. Columnar RGPQ Parquet File Format, Zone-Map Pruning & Storage Archive
	// =========================================================================
	rawParquet, err := app.Parquet.ArchiveAndStore(
		ctx,
		"warehouse",
		"orders.rgpq",
		[]parquet.ColumnSchema{
			{Name: "order_id", Type: parquet.ColInt64},
			{Name: "status", Type: parquet.ColString},
		},
		map[string][]int64{"order_id": {500, 501, 502}},
		map[string][]string{"status": {"shipped", "shipped", "delivered"}},
		3,
	)
	if err != nil {
		t.Fatalf("ArchiveAndStore failed: %v", err)
	}

	scanBody, _ := json.Marshal(map[string]any{
		"file_base64": base64.StdEncoding.EncodeToString(rawParquet),
		"predicate": parquet.Predicate{
			IntColumn: "order_id",
			MinInt:    500,
			MaxInt:    505,
			StrColumn: "status",
			StrEquals: "shipped",
		},
	})
	scanReq := httptest.NewRequest(http.MethodPost, "/api/parquet/scan", bytes.NewReader(scanBody))
	scanReq.Header.Set("Content-Type", "application/json")
	scanRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, scanRec, scanReq)
	if scanRec.Code != http.StatusOK {
		t.Fatalf("POST /api/parquet/scan status=%d body=%s", scanRec.Code, scanRec.Body.String())
	}
	var scanResp parquet.ScanResult
	if err := json.Unmarshal(scanRec.Body.Bytes(), &scanResp); err != nil {
		t.Fatalf("unmarshal parquet scan: %v", err)
	}
	if len(scanResp.Rows) != 2 || scanResp.RowGroupsScanned != 1 {
		t.Fatalf("unexpected parquet scan result: %+v", scanResp)
	}

	// =========================================================================
	// 2. Software Transactional Memory (STM) & Concurrency OptimisticStateMap
	// =========================================================================
	stmBody, _ := json.Marshal(map[string]any{
		"from":         "vault-alpha",
		"to":           "vault-beta",
		"initial_from": 1000,
		"initial_to":   500,
		"amount":       250,
	})
	stmReq := httptest.NewRequest(http.MethodPost, "/api/stm/transfer", bytes.NewReader(stmBody))
	stmReq.Header.Set("Content-Type", "application/json")
	stmRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, stmRec, stmReq)
	if stmRec.Code != http.StatusOK {
		t.Fatalf("POST /api/stm/transfer status=%d body=%s", stmRec.Code, stmRec.Body.String())
	}
	var stmResp struct {
		FromBal int64 `json:"from_bal"`
		ToBal   int64 `json:"to_bal"`
	}
	if err := json.Unmarshal(stmRec.Body.Bytes(), &stmResp); err != nil || stmResp.FromBal != 750 || stmResp.ToBal != 750 {
		t.Fatalf("unexpected STM transfer response: %+v (err=%v)", stmResp, err)
	}
	_ = app.STM.StateMap().UpdateAtomically(func(read func(string) int64) (map[string]int64, error) {
		return map[string]int64{"committed_tx": read("committed_tx") + 1}, nil
	})
	if app.STM.StateMap().Get("committed_tx") != 1 {
		t.Fatalf("expected OptimisticStateMap committed_tx=1")
	}

	// =========================================================================
	// 3. Zero-Knowledge Succinct R1CS/QAP Circuit Prover & Vault Attestation
	// =========================================================================
	zkpBody, _ := json.Marshal(map[string]any{
		"product":  221,
		"secret_a": 13,
		"secret_b": 17,
	})
	zkpReq := httptest.NewRequest(http.MethodPost, "/api/zkp/prove-factors", bytes.NewReader(zkpBody))
	zkpReq.Header.Set("Content-Type", "application/json")
	zkpRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, zkpRec, zkpReq)
	if zkpRec.Code != http.StatusOK {
		t.Fatalf("POST /api/zkp/prove-factors status=%d body=%s", zkpRec.Code, zkpRec.Body.String())
	}
	var zkpResp struct {
		Verified bool `json:"verified"`
	}
	if err := json.Unmarshal(zkpRec.Body.Bytes(), &zkpResp); err != nil || !zkpResp.Verified {
		t.Fatalf("expected ZKP factor proof verified=true, got %+v", zkpResp)
	}

	// =========================================================================
	// 4. Bounded-Load Consistent Hashing, Rendezvous HRW & Jump Consistent Hash
	// =========================================================================
	shardBody, _ := json.Marshal(map[string]any{
		"nodes":       []string{"shard-eu-1", "shard-us-1", "shard-ap-1"},
		"key":         "org-enterprise-777",
		"numeric_key": 777,
		"buckets":     16,
	})
	shardReq := httptest.NewRequest(http.MethodPost, "/api/sharding/route", bytes.NewReader(shardBody))
	shardReq.Header.Set("Content-Type", "application/json")
	shardRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, shardRec, shardReq)
	if shardRec.Code != http.StatusOK {
		t.Fatalf("POST /api/sharding/route status=%d body=%s", shardRec.Code, shardRec.Body.String())
	}
	var shardResp struct {
		Primary    string   `json:"primary"`
		HRWTop2    []string `json:"hrw_top2"`
		JumpBucket int32    `json:"jump_bucket"`
	}
	if err := json.Unmarshal(shardRec.Body.Bytes(), &shardResp); err != nil {
		t.Fatalf("unmarshal sharding response: %v", err)
	}
	if shardResp.Primary == "" || len(shardResp.HRWTop2) != 2 || shardResp.JumpBucket < 0 || shardResp.JumpBucket >= 16 {
		t.Fatalf("unexpected sharding route response: %+v", shardResp)
	}
	if top := app.Sharding.SelectDiscoveryReplicas("org-enterprise-777", []string{"inst-a", "inst-b"}, 1); len(top) != 1 {
		t.Fatalf("expected 1 discovery HRW replica, got %v", top)
	}
}
