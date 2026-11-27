package mvc

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/event"
	"github.com/ericsonweah/rawgo/primitives/reconcile"
	"github.com/ericsonweah/rawgo/primitives/resilience"
	rawtest "github.com/ericsonweah/rawgo/primitives/test"
	"github.com/ericsonweah/rawgo/primitives/wasm"
	"github.com/ericsonweah/rawgo/primitives/workflow"
)

func buildTestMVCWasmPlugin() []byte {
	mb := wasm.NewModuleBuilder().WithMemory(1, 2)

	// func 0: udf(a, b) -> a * b + 10
	mb.AddFunction("udf", []wasm.ValType{wasm.ValI32, wasm.ValI32}, []wasm.ValType{wasm.ValI32}, nil, []byte{
		wasm.OpLocalGet, 0x00,
		wasm.OpLocalGet, 0x01,
		wasm.OpI32Mul,
		wasm.OpI32Const, 10,
		wasm.OpI32Add,
	})

	// func 1: middleware_check(ptr, len) -> if len > 20 return 403 else return 200
	var mwCode []byte
	mwCode = append(mwCode, wasm.OpLocalGet, 0x01)
	mwCode = append(mwCode, wasm.I32Const(20)...)
	mwCode = append(mwCode, wasm.OpI32GtU, wasm.OpIf, wasm.BlockEmptyType)
	mwCode = append(mwCode, wasm.I32Const(403)...)
	mwCode = append(mwCode, wasm.OpReturn, wasm.OpEnd)
	mwCode = append(mwCode, wasm.I32Const(200)...)
	mb.AddFunction("middleware_check", []wasm.ValType{wasm.ValI32, wasm.ValI32}, []wasm.ValType{wasm.ValI32}, nil, mwCode)

	return mb.Build()
}

func TestMVCAllFourAdvancedSubsystemsEndToEnd(t *testing.T) {
	tmpDir := t.TempDir()
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo Advanced Four Test")
	cfg.Set("APP_ENV", "testing")
	cfg.Set("APP_SECRET", "super-secret-testing-key-32bytes!")
	cfg.Set("DATA_DIR", tmpDir)

	app, err := New(Options{
		Config:  cfg,
		DataDir: tmpDir,
	})
	if err != nil {
		t.Fatalf("New app: %v", err)
	}
	requesttest.InstallLoopbackBearer(t, app.TokenSigner)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := app.Start(ctx); err != nil {
		t.Fatalf("app.Start: %v", err)
	}
	defer func() { _ = app.Shutdown(context.Background()) }()

	// Verify IntegratedPrimitives includes workflow and wasm
	foundWorkflow, foundWasm := false, false
	for _, p := range IntegratedPrimitives() {
		if p.Name == "workflow" {
			foundWorkflow = true
		}
		if p.Name == "wasm" {
			foundWasm = true
		}
	}
	if !foundWorkflow || !foundWasm {
		t.Fatalf("expected workflow and wasm in IntegratedPrimitives(), got workflow=%v wasm=%v", foundWorkflow, foundWasm)
	}

	// =========================================================================
	// 1. Distributed Workflow & Durable Execution Engine
	// =========================================================================
	attempts := 0
	app.Workflows.RegisterActivity("provision_account", func(actx *workflow.ActivityContext, in map[string]any) (map[string]any, error) {
		attempts++
		actx.RecordHeartbeat(map[string]any{"attempt": attempts})
		if attempts == 1 {
			return nil, context.DeadlineExceeded
		}
		return map[string]any{"account_id": "acct_900"}, nil
	}, workflow.ActivityRetryPolicy{
		MaxAttempts:        3,
		InitialInterval:    2 * time.Millisecond,
		BackoffCoefficient: 1.5,
		MaxInterval:        20 * time.Millisecond,
	})

	app.Workflows.RegisterWorkflow("kyc_verify", func(wctx *workflow.WorkflowContext, input map[string]any) (map[string]any, error) {
		return map[string]any{
			"kyc_passed": true,
			"merchant":   input["merchant"],
		}, nil
	})

	app.Workflows.RegisterWorkflow("merchant_onboarding", func(wctx *workflow.WorkflowContext, input map[string]any) (map[string]any, error) {
		actOut, err := wctx.ExecuteActivity("provision_account", input)
		if err != nil {
			return nil, err
		}

		if err := wctx.Sleep(5 * time.Millisecond); err != nil {
			return nil, err
		}

		sig, err := wctx.WaitForSignal("compliance_signoff")
		if err != nil {
			return nil, err
		}

		childOut, err := wctx.ExecuteChild("kyc_verify", map[string]any{
			"merchant": input["merchant"],
		})
		if err != nil {
			return nil, err
		}

		return map[string]any{
			"account_id": actOut["account_id"],
			"approver":   sig["approver"],
			"kyc_passed": childOut["kyc_passed"],
		}, nil
	})

	// Subscribe to workflow timeline events via app.Events (which also feeds /ws/live via PublishLiveEnvelope)
	liveCh := make(chan event.Event, 32)
	app.Events.Subscribe("workflow.*", func(_ context.Context, ev event.Event) error {
		select {
		case liveCh <- ev:
		default:
		}
		return nil
	})

	startBody, _ := json.Marshal(map[string]any{
		"run_id":        "wf-mvc-merchant-1",
		"workflow_name": "merchant_onboarding",
		"tenant_id":     "tenant_alpha",
		"input":         map[string]any{"merchant": "Acme Corp"},
	})
	startReq := httptest.NewRequest(http.MethodPost, "/api/workflows/start", bytes.NewReader(startBody))
	startReq.Header.Set("Content-Type", "application/json")
	startRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, startRec, startReq)
	if startRec.Code != http.StatusOK {
		t.Fatalf("POST /api/workflows/start status=%d body=%s", startRec.Code, startRec.Body.String())
	}

	// Send external signal via HTTP POST /api/workflows/signal to resume and complete workflow
	sigBody, _ := json.Marshal(map[string]any{
		"run_id":      "wf-mvc-merchant-1",
		"tenant_id":   "tenant_alpha",
		"signal_name": "compliance_signoff",
		"payload":     map[string]any{"approver": "alice@rawgo.dev"},
	})
	sigReq := httptest.NewRequest(http.MethodPost, "/api/workflows/signal", bytes.NewReader(sigBody))
	sigReq.Header.Set("Content-Type", "application/json")
	sigRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, sigRec, sigReq)
	if sigRec.Code != http.StatusOK {
		t.Fatalf("POST /api/workflows/signal status=%d body=%s", sigRec.Code, sigRec.Body.String())
	}

	// Verify workflow timeline events were published
	select {
	case ev := <-liveCh:
		if ev.Name == "" {
			t.Fatalf("expected non-empty workflow timeline event")
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for workflow timeline event")
	}

	// Deterministically replay workflow from durable store and verify 0 side-effect re-executions
	prevAttempts := attempts
	replayedExec, err := app.Workflows.Replay(ctx, "wf-mvc-merchant-1")
	if err != nil {
		t.Fatalf("app.Workflows.Replay: %v", err)
	}
	if attempts != prevAttempts {
		t.Fatalf("expected deterministic replay not to re-run activity side effects: attempts before=%d after=%d", prevAttempts, attempts)
	}
	if replayedExec.Status != workflow.StatusCompleted || replayedExec.Output["account_id"] != "acct_900" {
		t.Fatalf("unexpected replayed workflow execution: %+v", replayedExec)
	}

	// Test reusable MVC operation for workflow.inspect
	dispRaw, err := app.ExecuteOperation(ctx, "workflow.inspect", map[string]any{
		"run_id":    "wf-mvc-merchant-1",
		"tenant_id": "tenant_alpha",
	})
	dispResp, _ := dispRaw.(map[string]any)
	if err != nil || dispResp["ok"] != true {
		t.Fatalf("ExecuteOperation workflow.inspect failed: resp=%v err=%v", dispResp, err)
	}

	// =========================================================================
	// 2. Columnar Parquet/Arrow-Style Binary (.rgcol) & Streaming RGIPC Engine
	// =========================================================================
	if _, err := app.Analytics.InsertBatch("orders_col", []map[string]any{
		{"id": "o1", "order_id": "o1", "region": "us-east", "amount": 120.5},
		{"id": "o2", "order_id": "o2", "region": "eu-west", "amount": 450.0},
		{"id": "o3", "order_id": "o3", "region": "us-east", "amount": 890.25},
	}); err != nil {
		t.Fatalf("InsertBatch orders_col: %v", err)
	}

	// Export to app.Storage via POST /api/analytics/rgcol/export
	expBody, _ := json.Marshal(map[string]any{
		"table":          "orders_col",
		"storage_path":   "exports/orders_col.rgcol",
		"row_group_size": 2,
	})
	expReq := httptest.NewRequest(http.MethodPost, "/api/analytics/rgcol/export", bytes.NewReader(expBody))
	expReq.Header.Set("Content-Type", "application/json")
	expRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, expRec, expReq)
	if expRec.Code != http.StatusOK {
		t.Fatalf("POST /api/analytics/rgcol/export status=%d body=%s", expRec.Code, expRec.Body.String())
	}

	// Query with predicate pushdown from app.Storage via POST /api/analytics/rgcol/query
	qBody, _ := json.Marshal(map[string]any{
		"storage_path": "exports/orders_col.rgcol",
		"options": map[string]any{
			"columns": []string{"order_id", "amount"},
			"where": []map[string]any{
				{"column": "region", "operator": "=", "value": "us-east"},
				{"column": "amount", "operator": ">", "value": 200.0},
			},
		},
	})
	qReq := httptest.NewRequest(http.MethodPost, "/api/analytics/rgcol/query", bytes.NewReader(qBody))
	qReq.Header.Set("Content-Type", "application/json")
	qRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, qRec, qReq)
	if qRec.Code != http.StatusOK {
		t.Fatalf("POST /api/analytics/rgcol/query status=%d body=%s", qRec.Code, qRec.Body.String())
	}
	var qResp map[string]any
	_ = json.Unmarshal(qRec.Body.Bytes(), &qResp)
	resMap, _ := qResp["result"].(map[string]any)
	if int(resMap["matched_rows"].(float64)) != 1 {
		t.Fatalf("expected 1 row from predicate pushdown query, got %v", qResp)
	}

	// Stream RGIPC frames via GET /api/analytics/ipc/stream and ingest into orders_ipc_copy
	ipcReq := httptest.NewRequest(http.MethodGet, "/api/analytics/ipc/stream?table=orders_col&batch_size=2", nil)
	ipcRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, ipcRec, ipcReq)
	if ipcRec.Code != http.StatusOK {
		t.Fatalf("GET /api/analytics/ipc/stream status=%d", ipcRec.Code)
	}

	ingestReq := httptest.NewRequest(http.MethodPost, "/api/analytics/ipc/ingest?table=orders_ipc_copy", bytes.NewReader(ipcRec.Body.Bytes()))
	ingestReq.Header.Set("Content-Type", "application/x-rawgo-ipc")
	ingestRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, ingestRec, ingestReq)
	if ingestRec.Code != http.StatusOK {
		t.Fatalf("POST /api/analytics/ipc/ingest status=%d body=%s", ingestRec.Code, ingestRec.Body.String())
	}

	// =========================================================================
	// 3. WebAssembly (Wasm) Sandboxed Plugin & Edge Function Runtime
	// =========================================================================
	wasmBytes := buildTestMVCWasmPlugin()
	deployBody, _ := json.Marshal(map[string]any{
		"name":     "edge_guard",
		"bytecode": base64.StdEncoding.EncodeToString(wasmBytes),
	})
	depReq := httptest.NewRequest(http.MethodPost, "/api/wasm/deploy", bytes.NewReader(deployBody))
	depReq.Header.Set("Content-Type", "application/json")
	depRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, depRec, depReq)
	if depRec.Code != http.StatusOK {
		t.Fatalf("POST /api/wasm/deploy status=%d body=%s", depRec.Code, depRec.Body.String())
	}

	// Evaluate CEP UDF over HTTP POST /api/wasm/cep-udf (udf(6, 7) = 6*7 + 10 = 52)
	udfBody, _ := json.Marshal(map[string]any{
		"plugin": "edge_guard",
		"export": "udf",
		"args":   []int64{6, 7},
	})
	udfReq := httptest.NewRequest(http.MethodPost, "/api/wasm/cep-udf", bytes.NewReader(udfBody))
	udfReq.Header.Set("Content-Type", "application/json")
	udfRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, udfRec, udfReq)
	if udfRec.Code != http.StatusOK {
		t.Fatalf("POST /api/wasm/cep-udf status=%d body=%s", udfRec.Code, udfRec.Body.String())
	}
	var udfResp map[string]any
	_ = json.Unmarshal(udfRec.Body.Bytes(), &udfResp)
	if int64(udfResp["result"].(float64)) != 52 {
		t.Fatalf("expected udf result 52, got %v", udfResp)
	}

	// Verify Wasm HTTP Middleware allows short path and blocks long path (>20 chars) with 403
	mwHandler := app.Wasm.Middleware("edge_guard", "middleware_check")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("allowed"))
	}))
	shortReq := httptest.NewRequest(http.MethodGet, "/ok", nil)
	shortRec := httptest.NewRecorder()
	mwHandler.ServeHTTP(shortRec, shortReq)
	if shortRec.Code != http.StatusOK || shortRec.Header().Get("X-RawGo-Wasm-Plugin") != "edge_guard" {
		t.Fatalf("expected Wasm middleware to allow /ok with header, got status=%d headers=%v", shortRec.Code, shortRec.Header())
	}
	longReq := httptest.NewRequest(http.MethodGet, "/this-path-is-longer-than-twenty-bytes", nil)
	longRec := httptest.NewRecorder()
	mwHandler.ServeHTTP(longRec, longReq)
	if longRec.Code != http.StatusForbidden {
		t.Fatalf("expected Wasm middleware to block long path with 403, got status=%d", longRec.Code)
	}

	// =========================================================================
	// 4. Chaos Engineering, Fault Injection & Jepsen Linearizability Verifier
	// =========================================================================
	if err := app.Chaos.RecordClusterPut(ctx, 1, "node-1", "acct:balance", "100"); err != nil {
		t.Fatalf("RecordClusterPut 100: %v", err)
	}
	val, ok, err := app.Chaos.RecordClusterGet(ctx, 2, "node-1", "acct:balance")
	if err != nil || !ok || val != "100" {
		t.Fatalf("RecordClusterGet expected 100, got val=%v ok=%v err=%v", val, ok, err)
	}

	// Partition client-2 from node-1 via POST /api/chaos/partition
	partBody, _ := json.Marshal(map[string]any{
		"node_a":     "client-2",
		"node_b":     "node-1",
		"asymmetric": true,
	})
	partReq := httptest.NewRequest(http.MethodPost, "/api/chaos/partition", bytes.NewReader(partBody))
	partReq.Header.Set("Content-Type", "application/json")
	partRec := httptest.NewRecorder()
	requesttest.ServeBearer(t, app.TokenSigner, app.Router, partRec, partReq)
	if partRec.Code != http.StatusOK {
		t.Fatalf("POST /api/chaos/partition status=%d", partRec.Code)
	}

	// Verify partitioned client-2 fails with ErrChaosNetworkPartition
	if _, _, err := app.Chaos.RecordClusterGet(ctx, 2, "node-1", "acct:balance"); !errors.Is(err, resilience.ErrChaosNetworkPartition) {
		t.Fatalf("expected ErrChaosNetworkPartition for partitioned client-2, got %v", err)
	}

	// Heal partition and run a compensating Saga to verify Saga invariants + Linearizability + ReBAC zookies
	app.Chaos.Engine.ClearRules()

	sagaDef := reconcile.NewSaga("chaos_order_saga").
		Step("reserve_stock", func(ctx context.Context, sc *reconcile.SagaContext) (map[string]any, error) {
			return map[string]any{"reserved": true}, nil
		}, func(ctx context.Context, sc *reconcile.SagaContext) (map[string]any, error) {
			return map[string]any{"released": true}, nil
		}).
		Step("charge_card", func(ctx context.Context, sc *reconcile.SagaContext) (map[string]any, error) {
			return nil, errors.New("simulated payment gateway fault")
		}, func(ctx context.Context, sc *reconcile.SagaContext) (map[string]any, error) {
			return map[string]any{"refunded": true}, nil
		})
	if err := app.Sagas.Register(sagaDef); err != nil {
		t.Fatalf("Register saga: %v", err)
	}
	_, _ = app.Sagas.Execute(ctx, "chaos_order_saga", map[string]any{"order": "123"}, reconcile.WithSagaID("chaos-saga-1"))

	// Record ReBAC zookie traces
	app.Chaos.RecordReBACZookieTrace(rawtest.ReBACZookieHistoryEvent{
		Kind:   "write_tuple",
		Tuple:  "doc:plan#viewer@user:bob",
		Zookie: 10,
	})
	app.Chaos.RecordReBACZookieTrace(rawtest.ReBACZookieHistoryEvent{
		Kind:      "check",
		Tuple:     "doc:plan#viewer@user:bob",
		MinZookie: 10,
		Zookie:    10,
		Allowed:   true,
	})

	// Verify all three via ExecuteOperation ("chaos.verify")
	verifyRaw, err := app.ExecuteOperation(ctx, "chaos.verify", map[string]any{})
	if err != nil {
		t.Fatalf("ExecuteOperation chaos.verify: %v", err)
	}
	verifyResp := verifyRaw.(map[string]any)
	linRep := verifyResp["linearizability"].(rawtest.LinearizabilityResult)
	zookieRep := verifyResp["rebac_zookies"].(rawtest.ZookieVerificationResult)
	sagaRep := verifyResp["sagas"].(rawtest.SagaInvariantResult)
	if !linRep.Linearizable {
		t.Fatalf("expected linearizable ClusterMesh history, got %+v", linRep)
	}
	if !zookieRep.Valid {
		t.Fatalf("expected consistent ReBAC zookies, got %+v", zookieRep)
	}
	if !sagaRep.Valid || sagaRep.SagasChecked == 0 {
		t.Fatalf("expected valid live Saga invariants, got %+v", sagaRep)
	}
}
