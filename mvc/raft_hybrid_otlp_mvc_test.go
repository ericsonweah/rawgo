package mvc

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/ericsonweah/rawgo/mvc/internal/requesttest"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/config"
	"github.com/ericsonweah/rawgo/primitives/observe"
	"github.com/ericsonweah/rawgo/primitives/raft"
	"github.com/ericsonweah/rawgo/primitives/security"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/telemetry"
	"github.com/ericsonweah/rawgo/primitives/workflow"
)

type mvcHybridKnowledgeDoc struct {
	ID      string `db:"id,pk" json:"id"`
	Title   string `db:"title" json:"title"`
	Content string `db:"content" json:"content"`
	Domain  string `db:"domain" json:"domain"`
}

func (mvcHybridKnowledgeDoc) TableName() string {
	return "mvc_hybrid_knowledge_docs"
}

func TestMVCRaftConsensusHybridBM25HNSWRAGAndOTLPProfilerRootCauseEndToEnd(t *testing.T) {
	tmpDir := t.TempDir()
	cfg := config.New()
	cfg.Set("APP_NAME", "RawGo-Raft-Hybrid-OTLP-MVC")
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

	// Verify raft is registered in IntegratedPrimitives()
	foundRaft := false
	for _, p := range IntegratedPrimitives() {
		if p.Name == "raft" {
			foundRaft = true
			break
		}
	}
	if !foundRaft {
		t.Fatalf("expected 'raft' in IntegratedPrimitives()")
	}

	srv := httptest.NewServer(app.Router)
	defer srv.Close()

	// =========================================================================
	// 1. Distributed Raft Consensus, Replicated Log & Leases Engine
	// =========================================================================
	if app.Raft == nil || app.Raft.Node == nil {
		t.Fatalf("expected app.Raft and app.Raft.Node to be initialized")
	}

	// Propose replicated KV entries over HTTP POST /api/raft/propose
	proposeBody := []byte(`{"key":"cluster/primary-region","value":"us-east-1"}`)
	resp, err := http.Post(srv.URL+"/api/raft/propose", "application/json", bytes.NewReader(proposeBody))
	if err != nil {
		t.Fatalf("POST /api/raft/propose: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 200 on /api/raft/propose, got %d: %s", resp.StatusCode, string(b))
	}

	// Linearizable lease/ReadIndex read over HTTP GET /api/raft/kv?key=cluster/primary-region
	kvResp, err := http.Get(srv.URL + "/api/raft/kv?key=cluster/primary-region")
	if err != nil {
		t.Fatalf("GET /api/raft/kv: %v", err)
	}
	defer kvResp.Body.Close()
	var kvPayload map[string]any
	if err := json.NewDecoder(kvResp.Body).Decode(&kvPayload); err != nil {
		t.Fatalf("decode /api/raft/kv: %v", err)
	}
	if kvPayload["found"] != true || kvPayload["value"] != "us-east-1" {
		t.Fatalf("expected linearizable value us-east-1, got %+v", kvPayload)
	}

	// Acquire distributed lock with monotonic fencing token over HTTP POST /api/raft/locks/acquire
	lockBody := []byte(`{"resource":"billing/ledger-shard-1","owner":"worker-alpha","ttl_ms":5000}`)
	lockResp, err := http.Post(srv.URL+"/api/raft/locks/acquire", "application/json", bytes.NewReader(lockBody))
	if err != nil {
		t.Fatalf("POST /api/raft/locks/acquire: %v", err)
	}
	defer lockResp.Body.Close()
	var lockPayload struct {
		OK    bool                 `json:"ok"`
		Lease raft.DistributedLock `json:"lease"`
	}
	if err := json.NewDecoder(lockResp.Body).Decode(&lockPayload); err != nil {
		t.Fatalf("decode /api/raft/locks/acquire: %v", err)
	}
	if !lockPayload.OK || lockPayload.Lease.FencingToken == 0 {
		t.Fatalf("expected acquired lease with non-zero fencing token, got %+v", lockPayload)
	}
	if !app.Raft.ValidateFencingToken("billing/ledger-shard-1", lockPayload.Lease.FencingToken) {
		t.Fatalf("expected fencing token %d to validate", lockPayload.Lease.FencingToken)
	}

	// Verify workflow transitions replicate into Raft state machine
	app.Workflows.RegisterActivity("step-1", func(actx *workflow.ActivityContext, input map[string]any) (map[string]any, error) {
		return map[string]any{"res": "raft-ok"}, nil
	})
	app.Workflows.RegisterWorkflow("raft-replicated-wf", func(wctx *workflow.WorkflowContext, input map[string]any) (map[string]any, error) {
		res, err := wctx.ExecuteActivity("step-1", input, workflow.WithStepKey("step-1"))
		if err != nil {
			return nil, err
		}
		return res, nil
	})
	wfRun, err := app.Workflows.Start(ctx, workflow.StartOptions{
		RunID:        "wf-raft-1",
		WorkflowName: "raft-replicated-wf",
		Input:        map[string]any{"k": "v"},
	})
	if err != nil {
		t.Fatalf("Workflows.Start: %v", err)
	}
	if wfRun.Status != workflow.StatusCompleted {
		t.Fatalf("expected workflow completed, got %s", wfRun.Status)
	}
	wfState, foundWF := app.Raft.ActiveLeader().DefaultStateMachine().GetWorkflow("wf-raft-1")
	if !foundWF || wfState.Status != string(workflow.StatusCompleted) {
		t.Fatalf("expected workflow wf-raft-1 replicated in Raft state machine, got found=%v state=%+v", foundWF, wfState)
	}

	// Trigger log compaction snapshot over HTTP POST /api/raft/snapshot
	for i := 0; i < 6; i++ {
		_, _ = app.Raft.ProposeKV(ctx, "k-"+string(rune('a'+i)), []byte("v"))
	}
	snapResp, err := http.Post(srv.URL+"/api/raft/snapshot", "application/json", bytes.NewReader([]byte(`{}`)))
	if err != nil {
		t.Fatalf("POST /api/raft/snapshot: %v", err)
	}
	defer snapResp.Body.Close()
	var snapPayload struct {
		OK       bool          `json:"ok"`
		Snapshot raft.Snapshot `json:"snapshot"`
	}
	if err := json.NewDecoder(snapResp.Body).Decode(&snapPayload); err != nil {
		t.Fatalf("decode /api/raft/snapshot: %v", err)
	}
	if !snapPayload.OK || snapPayload.Snapshot.Metadata.LastIncludedIndex == 0 {
		t.Fatalf("expected compacted Raft snapshot with LastIncludedIndex > 0, got %+v", snapPayload)
	}

	// Verify durable Raft persistence in app.DB (_rawgo_raft_*)
	persistedLogs, err := app.DB.ListRaftLogEntries(ctx, app.Raft.Node.Status().NodeID, 1)
	if err != nil || len(persistedLogs) == 0 {
		t.Fatalf("expected durable Raft log entries in store, got len=%d err=%v", len(persistedLogs), err)
	}

	// =========================================================================
	// 2. Full-Text BM25 + HNSW Hybrid Vector Search & RAG Pipeline Engine
	// =========================================================================
	if app.HybridSearch == nil {
		t.Fatalf("expected app.HybridSearch to be initialized")
	}

	docs := []struct {
		ID       string         `json:"id"`
		Title    string         `json:"title"`
		Content  string         `json:"content"`
		Metadata map[string]any `json:"metadata"`
	}{
		{
			ID:       "doc-raft-leases",
			Title:    "Raft Consensus Leader Election and Linearizable Lease Reads",
			Content:  "Raft consensus guarantees linearizable reads using ReadIndex quorum heartbeats and bounded leader lease intervals with monotonic fencing tokens.",
			Metadata: map[string]any{"category": "consensus"},
		},
		{
			ID:       "doc-hnsw-bm25",
			Title:    "Hybrid BM25F Inverted Index and HNSW Vector Graph Retrieval",
			Content:  "Reciprocal Rank Fusion combines positional phrase matching from BM25F lexical postings with HNSW approximate nearest neighbor semantic embeddings.",
			Metadata: map[string]any{"category": "search"},
		},
		{
			ID:       "doc-otlp-profiler",
			Title:    "OpenTelemetry OTLP Wire Protocol and Continuous Flamegraph Profiler",
			Content:  "OTLP binary protobuf trace ingestion correlates span anomalies with continuous CPU and heap profile diffs and runtime probe events.",
			Metadata: map[string]any{"category": "observability"},
		},
	}

	for _, d := range docs {
		raw, _ := json.Marshal(d)
		idxResp, err := http.Post(srv.URL+"/api/rag/index", "application/json", bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("POST /api/rag/index: %v", err)
		}
		idxResp.Body.Close()
		if idxResp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 on /api/rag/index, got %d", idxResp.StatusCode)
		}
	}

	// Query Hybrid BM25 + HNSW Vector RRF search over HTTP POST /api/search/hybrid
	hybridSearchReq := []byte(`{"query":"linearizable ReadIndex fencing tokens","phrase_slop":2,"limit":3}`)
	hsResp, err := http.Post(srv.URL+"/api/search/hybrid", "application/json", bytes.NewReader(hybridSearchReq))
	if err != nil {
		t.Fatalf("POST /api/search/hybrid: %v", err)
	}
	defer hsResp.Body.Close()
	var hsPayload struct {
		OK   bool                         `json:"ok"`
		Hits []HybridSearchDocumentResult `json:"hits"`
	}
	if err := json.NewDecoder(hsResp.Body).Decode(&hsPayload); err != nil {
		t.Fatalf("decode /api/search/hybrid: %v", err)
	}
	if !hsPayload.OK || len(hsPayload.Hits) == 0 || hsPayload.Hits[0].ID != "doc-raft-leases" {
		t.Fatalf("expected top hybrid hit doc-raft-leases, got %+v", hsPayload)
	}

	// Query full RAG pipeline over HTTP POST /api/rag/query
	ragQueryReq := []byte(`{"question":"How does Raft achieve linearizable reads and fencing?","top_k":2}`)
	ragResp, err := http.Post(srv.URL+"/api/rag/query", "application/json", bytes.NewReader(ragQueryReq))
	if err != nil {
		t.Fatalf("POST /api/rag/query: %v", err)
	}
	defer ragResp.Body.Close()
	var ragPayload struct {
		OK       bool `json:"ok"`
		Response struct {
			Answer    string `json:"answer"`
			Citations []struct {
				DocID string `json:"doc_id"`
			} `json:"citations"`
		} `json:"response"`
	}
	if err := json.NewDecoder(ragResp.Body).Decode(&ragPayload); err != nil {
		t.Fatalf("decode /api/rag/query: %v", err)
	}
	if !ragPayload.OK || ragPayload.Response.Answer == "" || len(ragPayload.Response.Citations) == 0 {
		t.Fatalf("expected grounded RAG answer with citations, got %+v", ragPayload)
	}

	// Declarative Eloquent SearchHybrid(ctx, query, embedding) scope on store.ModelQuery[T]
	if err := store.AutoMigrate[mvcHybridKnowledgeDoc](ctx, app.DB); err != nil {
		t.Fatalf("AutoMigrate mvcHybridKnowledgeDoc: %v", err)
	}
	for _, d := range docs {
		err := store.Model[mvcHybridKnowledgeDoc](app.DB).Create(ctx, &mvcHybridKnowledgeDoc{
			ID:      d.ID,
			Title:   d.Title,
			Content: d.Content,
			Domain:  "architecture",
		})
		if err != nil {
			t.Fatalf("Create mvcHybridKnowledgeDoc: %v", err)
		}
	}
	qVec := store.StoreDeterministicTextEmbedding("Reciprocal Rank Fusion HNSW BM25F", 64)
	eloquentResults, err := store.Model[mvcHybridKnowledgeDoc](app.DB).
		Where("domain", "=", "architecture").
		SearchHybrid(ctx, "Reciprocal Rank Fusion HNSW", qVec).
		Get(ctx)
	if err != nil {
		t.Fatalf("Eloquent SearchHybrid Get: %v", err)
	}
	if len(eloquentResults) == 0 || !strings.Contains(eloquentResults[0].Title, "Hybrid BM25F") {
		t.Fatalf("expected Eloquent SearchHybrid top record to be Hybrid BM25F doc, got %+v", eloquentResults)
	}

	// =========================================================================
	// 3. OpenTelemetry OTLP Binary Wire Protocol, Continuous Profiler & Root-Cause Correlation
	// =========================================================================
	if app.OTLP == nil {
		t.Fatalf("expected app.OTLP to be initialized")
	}

	// Create an error span and export to OTLP binary Protobuf wire format
	_, badSpan := app.Telemetry.Start(ctx, "POST /api/payments/settle", telemetry.WithSpanKind(telemetry.SpanKindServer))
	badSpan.SetAttribute("http.route", "/api/payments/settle")
	badSpan.SetStatus(telemetry.StatusError, "database deadlock timeout on settlement ledger")
	badSpan.End()
	traceID := badSpan.SpanContext().TraceID
	spanID := badSpan.SpanContext().SpanID

	otlpWireBytes, err := telemetry.MarshalOTLPTracesProtobuf(app.Telemetry.AllSpans())
	if err != nil || len(otlpWireBytes) == 0 {
		t.Fatalf("MarshalOTLPTracesProtobuf: len=%d err=%v", len(otlpWireBytes), err)
	}

	// Ingest binary OTLP Protobuf over HTTP POST /v1/traces with Content-Type: application/x-protobuf
	otlpReq, err := http.NewRequest(http.MethodPost, srv.URL+"/v1/traces", bytes.NewReader(otlpWireBytes))
	if err != nil {
		t.Fatalf("NewRequest /v1/traces: %v", err)
	}
	otlpReq.Header.Set("Content-Type", "application/x-protobuf")
	otlpResp, err := http.DefaultClient.Do(otlpReq)
	if err != nil {
		t.Fatalf("POST /v1/traces: %v", err)
	}
	defer otlpResp.Body.Close()
	if otlpResp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(otlpResp.Body)
		t.Fatalf("expected 200 from /v1/traces, got %d: %s", otlpResp.StatusCode, string(b))
	}

	// Ingest OTLP binary Protobuf metrics & logs over /v1/metrics and /v1/logs
	metricsWire, err := telemetry.MarshalOTLPMetricsProtobuf([]telemetry.OTLPMetricPoint{
		{Name: "payment.deadlocks", Description: "Deadlock count", Unit: "1", Kind: "gauge", Value: 4, TimeUnixNano: time.Now().UnixNano(), ServiceName: "rawgo-payment-svc"},
	})
	if err != nil {
		t.Fatalf("MarshalOTLPMetricsProtobuf: %v", err)
	}
	mReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/metrics", bytes.NewReader(metricsWire))
	mReq.Header.Set("Content-Type", "application/x-protobuf")
	mResp, err := http.DefaultClient.Do(mReq)
	if err != nil || mResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/metrics failed: %v", err)
	}
	mResp.Body.Close()

	logsWire, err := telemetry.MarshalOTLPLogsProtobuf([]telemetry.OTLPLogRecord{
		{
			TimeUnixNano:   time.Now().UnixNano(),
			SeverityText:   "ERROR",
			SeverityNumber: 17,
			Body:           "settlement transaction rolled back after lock wait timeout",
			TraceID:        traceID,
			SpanID:         spanID,
			ServiceName:    "rawgo-payment-svc",
		},
	})
	if err != nil {
		t.Fatalf("MarshalOTLPLogsProtobuf: %v", err)
	}
	lReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/logs", bytes.NewReader(logsWire))
	lReq.Header.Set("Content-Type", "application/x-protobuf")
	lResp, err := http.DefaultClient.Do(lReq)
	if err != nil || lResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/logs failed: %v", err)
	}
	lResp.Body.Close()

	// Emit eBPF-style runtime probe event and continuous profiler diff
	app.OTLP.EmitProbe(telemetry.ProbeEvent{
		Probe:     "lock_contention",
		Point:     telemetry.ProbeLockContention,
		Symbol:    "mvc.SettlementLedger.Commit",
		TraceID:   traceID,
		SpanID:    spanID,
		LatencyMs: 185.0,
		Error:     "settlement worker pool lock contention spike",
		Attributes: map[string]string{
			"pool": "settlement-workers",
		},
	})
	// Also record matching slow SQL query in Inspector for automated root-cause correlation
	if app.Inspector != nil {
		app.Inspector.RecordQuery(observe.QueryInspectorRecord{
			Timestamp:  time.Now().UTC(),
			TraceID:    traceID,
			SpanID:     spanID,
			Table:      "settlement_ledger",
			Operation:  "UPDATE",
			DurationMs: 420.5,
			Error:      "database table is locked",
		})
	}

	// Capture two profile snapshots and compute differential flamegraph SVG over /_rawgo/profiler/diff.svg
	snapA := app.OTLP.CaptureProfile(telemetry.ProfileCPU, map[string]int64{
		"runtime.main;mvc.SettlementLedger.Commit": 100,
	})
	snapB := app.OTLP.CaptureProfile(telemetry.ProfileCPU, map[string]int64{
		"runtime.main;mvc.SettlementLedger.Commit": 850,
	})
	svgResp, err := http.Get(srv.URL + "/_rawgo/profiler/diff.svg?baseline=" + snapA.ID + "&target=" + snapB.ID)
	if err != nil {
		t.Fatalf("GET /_rawgo/profiler/diff.svg: %v", err)
	}
	defer svgResp.Body.Close()
	svgBytes, _ := io.ReadAll(svgResp.Body)
	if svgResp.StatusCode != http.StatusOK || !strings.Contains(string(svgBytes), "<svg") {
		t.Fatalf("expected valid diff flamegraph SVG, got status=%d body=%s", svgResp.StatusCode, string(svgBytes))
	}

	// Verify automated Root-Cause Analysis (RCA) correlation in /_rawgo/inspector/rca (401 anonymous, 200 admin)
	anonClient := &http.Client{Transport: &http.Transport{}}
	defer anonClient.CloseIdleConnections()
	anonRcaResp, err := anonClient.Get(srv.URL + "/_rawgo/inspector/rca?trace_id=" + traceID)
	if err != nil {
		t.Fatalf("anonymous GET /_rawgo/inspector/rca: %v", err)
	}
	anonRcaResp.Body.Close()
	if anonRcaResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized on anonymous /_rawgo/inspector/rca, got %d", anonRcaResp.StatusCode)
	}

	app.SetPrincipalResolver(func(_ context.Context, userID string) (*security.Principal, error) {
		return &security.Principal{ID: userID, Roles: []string{"admin"}}, nil
	})
	rcaAdminTok, err := app.TokenSigner.Sign("rca-admin", time.Minute, nil)
	if err != nil {
		t.Fatalf("TokenSigner.Sign: %v", err)
	}
	rcaReq, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/_rawgo/inspector/rca?trace_id="+traceID, nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	rcaReq.Header.Set("Authorization", "Bearer "+rcaAdminTok)
	rcaResp, err := http.DefaultClient.Do(rcaReq)
	if err != nil {
		t.Fatalf("GET /_rawgo/inspector/rca: %v", err)
	}
	defer rcaResp.Body.Close()
	if rcaResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on admin /_rawgo/inspector/rca, got %d", rcaResp.StatusCode)
	}
	var rcaReport observe.RootCauseReport
	if err := json.NewDecoder(rcaResp.Body).Decode(&rcaReport); err != nil {
		t.Fatalf("decode /_rawgo/inspector/rca: %v", err)
	}
	if rcaReport.TraceID != traceID || rcaReport.TopSuspect == nil || rcaReport.TopSuspect.Confidence <= 0.5 || len(rcaReport.Suspects) == 0 || len(rcaReport.CorrelatedQueries) == 0 {
		t.Fatalf("expected correlated RootCauseReport for trace %s with suspects and correlated queries, got %+v", traceID, rcaReport)
	}

	// =========================================================================
	// 4. Verify Multiprotocol Parity (UnifiedServer WS, TCP, UDP)
	// =========================================================================
	if app.UnifiedServer == nil || app.TCPServer == nil || app.UDPServer == nil {
		t.Fatalf("expected UnifiedServer, TCPServer, and UDPServer initialized")
	}
}
