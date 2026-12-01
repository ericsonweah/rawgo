package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

type aiWrappedResponseWriter struct {
	inner   http.ResponseWriter
	flushes atomic.Int32
}

func (w *aiWrappedResponseWriter) Header() http.Header         { return w.inner.Header() }
func (w *aiWrappedResponseWriter) Write(b []byte) (int, error) { return w.inner.Write(b) }
func (w *aiWrappedResponseWriter) WriteHeader(code int)        { w.inner.WriteHeader(code) }
func (w *aiWrappedResponseWriter) Unwrap() http.ResponseWriter { return w.inner }

type countingFlusherRecorder struct {
	*httptest.ResponseRecorder
	flushes atomic.Int32
}

func (c *countingFlusherRecorder) Flush() {
	c.flushes.Add(1)
	c.ResponseRecorder.Flush()
}

type fixedSliceStream struct {
	events []StreamEvent
	idx    int
}

func (s *fixedSliceStream) Next() (StreamEvent, error) {
	if s.idx >= len(s.events) {
		return StreamEvent{}, io.EOF
	}
	ev := s.events[s.idx]
	s.idx++
	return ev, nil
}

func (s *fixedSliceStream) Close() error { return nil }

func TestWriteSSEResponseUnwrapsMiddlewareFlusher(t *testing.T) {
	rec := &countingFlusherRecorder{ResponseRecorder: httptest.NewRecorder()}
	wrapped := &aiWrappedResponseWriter{inner: rec}
	req := httptest.NewRequest(http.MethodPost, "/stream", nil)

	stream := &fixedSliceStream{
		events: []StreamEvent{
			{Type: EventTextDelta, Delta: "Hello "},
			{Type: EventTextDelta, Delta: "Go!"},
			{Type: EventCompleted, Usage: &Usage{InputTokens: 4, OutputTokens: 2, TotalTokens: 6}},
		},
	}
	if err := WriteSSEResponse(wrapped, req, stream); err != nil {
		t.Fatalf("WriteSSEResponse: %v", err)
	}
	if rec.flushes.Load() < 4 {
		t.Fatalf("expected >= 4 flushes through ResponseController Unwrap(), got %d", rec.flushes.Load())
	}
	body := rec.Body.String()
	if !bytes.Contains([]byte(body), []byte("event: text.delta")) || !bytes.Contains([]byte(body), []byte("data: [DONE]")) {
		t.Fatalf("unexpected SSE output: %s", body)
	}
}

func TestAgentGraphParallelToolsWithApprovalGatePartition(t *testing.T) {
	reg := NewToolRegistry()
	var active, peak atomic.Int32
	reg.Register(ToolSpec{Name: "fast_read"}, func(ctx context.Context, args json.RawMessage) (any, error) {
		cur := active.Add(1)
		for {
			old := peak.Load()
			if cur <= old || peak.CompareAndSwap(old, cur) {
				break
			}
		}
		defer active.Add(-1)
		select {
		case <-time.After(20 * time.Millisecond):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return map[string]any{"read": string(args)}, nil
	})
	reg.RegisterWithApproval(
		ToolSpec{Name: "mutate_prod"},
		ToolApprovalPolicy{RequireApproval: true, Reason: "production write"},
		func(_ context.Context, args json.RawMessage) (any, error) {
			return map[string]any{"mutated": string(args)}, nil
		},
	)

	var turns atomic.Int32
	prov := NewDeterministicProvider("mock-graph")
	prov.Responder = func(_ context.Context, _ *Request) (*Response, error) {
		turn := turns.Add(1)
		if turn == 1 {
			// 3 read-only calls first (should execute concurrently!) followed by 1 approval-gated call!
			return &Response{
				Provider: "mock-graph",
				Model:    DefaultGeminiModel,
				ToolCalls: []ToolCall{
					{ID: "r1", Name: "fast_read", Arguments: json.RawMessage(`"a"`)},
					{ID: "r2", Name: "fast_read", Arguments: json.RawMessage(`"b"`)},
					{ID: "r3", Name: "fast_read", Arguments: json.RawMessage(`"c"`)},
					{ID: "m1", Name: "mutate_prod", Arguments: json.RawMessage(`"deploy"`)},
				},
			}, nil
		}
		return &Response{
			Provider: "mock-graph",
			Model:    DefaultGeminiModel,
			Text:     "GRAPH_DONE",
		}, nil
	}

	client, err := NewClient(ClientConfig{DefaultProvider: "mock-graph", Providers: []Provider{prov}})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	runner := NewAgentRunner(client, NewMemoryCheckpointStore())
	g := NewAgentGraph("parallel-approval-graph").SetDefaults("mock-graph", DefaultGeminiModel, "").SetTools(reg)
	g.AddNode(AgentNode{
		ID:                 "worker",
		Kind:               NodeKindLLM,
		MaxToolConcurrency: 4,
		PerToolTimeout:     2 * time.Second,
	})
	runner.RegisterGraph(g)

	ctx := context.Background()
	st, err := runner.Run(ctx, AgentRunRequest{GraphID: "parallel-approval-graph", Prompt: "Read a,b,c then deploy"})
	if err != nil {
		t.Fatalf("runner.Run: %v", err)
	}
	if st.Status != AgentStatusWaitingApproval || len(st.PendingApprovals) != 1 {
		t.Fatalf("expected waiting_approval with 1 pending approval, got status=%s approvals=%d", st.Status, len(st.PendingApprovals))
	}
	if peak.Load() < 2 {
		t.Fatalf("expected parallel execution of approval-free prefix (>=2 inflight), got peak=%d", peak.Load())
	}

	finalSt, err := runner.SubmitApproval(ctx, ApprovalDecision{
		RunID:      st.RunID,
		ApprovalID: st.PendingApprovals[0].ApprovalID,
		Approved:   true,
		Reviewer:   "sre-lead",
	}, nil)
	if err != nil {
		t.Fatalf("SubmitApproval: %v", err)
	}
	if finalSt.Status != AgentStatusCompleted || finalSt.FinalOutput != "GRAPH_DONE" {
		t.Fatalf("expected completed GRAPH_DONE, got status=%s output=%q", finalSt.Status, finalSt.FinalOutput)
	}
}

func TestAgentStateCloneIsolationAndCLI(t *testing.T) {
	orig := &AgentRunState{
		RunID:        "run_1",
		GraphID:      "g1",
		Status:       AgentStatusRunning,
		VisitedNodes: []string{"n1", "n2"},
		Memory: map[string]any{
			"tags":   []string{"alpha", "beta"},
			"nested": map[string]any{"count": 42},
		},
		Steps: []Step{
			{
				Type:         StepFunctionCall,
				FunctionCall: &ToolCall{ID: "c1", Name: "t1", Arguments: json.RawMessage(`{"x":1}`)},
			},
		},
	}
	cloned := orig.Clone()
	cloned.VisitedNodes[0] = "mutated"
	cloned.Memory["tags"].([]string)[0] = "mutated"
	cloned.Memory["nested"].(map[string]any)["count"] = 999
	cloned.Steps[0].FunctionCall.Arguments[2] = 'y'

	if orig.VisitedNodes[0] != "n1" || orig.Memory["tags"].([]string)[0] != "alpha" || orig.Memory["nested"].(map[string]any)["count"] != 42 {
		t.Fatalf("Clone leaked mutable references back into orig: %+v", orig)
	}
	if string(orig.Steps[0].FunctionCall.Arguments) != `{"x":1}` {
		t.Fatalf("Clone leaked ToolCall.Arguments slice: %s", orig.Steps[0].FunctionCall.Arguments)
	}

	// Verify SchemaFromType cache returns isolated maps.
	type sampleStruct struct {
		Name string `json:"name" ai:"required"`
	}
	s1, err := SchemaFor[sampleStruct]()
	if err != nil {
		t.Fatalf("SchemaFor: %v", err)
	}
	s1["type"] = "corrupted"
	s2, err := SchemaFor[sampleStruct]()
	if err != nil || s2["type"] != "object" {
		t.Fatalf("SchemaFor cache did not isolate caller mutation: %+v", s2)
	}

	var stdout, stderr bytes.Buffer
	if code := RunCLI(context.Background(), []string{"self-test", "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("ai RunCLI self-test failed code=%d stderr=%s", code, stderr.String())
	}
	if !bytes.Contains(stdout.Bytes(), []byte(`"ALL_SHARDS_VERIFIED"`)) {
		t.Fatalf("unexpected CLI output: %s", stdout.String())
	}
}

func BenchmarkAgentRunStateClone(b *testing.B) {
	st := &AgentRunState{
		RunID:        "run_bench",
		GraphID:      "ops_graph",
		Status:       AgentStatusRunning,
		VisitedNodes: []string{"ingest", "plan", "execute", "verify"},
		Memory: map[string]any{
			"region": "us-east-1",
			"shards": []string{"s0", "s1", "s2", "s3"},
			"meta":   map[string]any{"attempt": 2, "ok": true},
		},
		Steps: make([]Step, 12),
		TraceLog: make([]AgentTraceEvent, 16),
	}
	for i := range st.Steps {
		st.Steps[i] = Step{
			Type:           StepFunctionResult,
			FunctionResult: &ToolResult{CallID: fmt.Sprintf("c%d", i), Name: "probe", Content: json.RawMessage(`{"latency_ms":1.4,"healthy":true}`)},
		}
	}
	for i := range st.TraceLog {
		st.TraceLog[i] = AgentTraceEvent{Sequence: uint64(i + 1), Type: TraceTextDelta, Delta: "chunk"}
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = st.Clone()
	}
}

func BenchmarkSchemaForCached(b *testing.B) {
	type benchDecision struct {
		Action     string   `json:"action" ai:"enum=allow|deny|escalate,required"`
		Confidence float64  `json:"confidence" ai:"description=0..1 score,required"`
		Reasons    []string `json:"reasons"`
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := SchemaFor[benchDecision](); err != nil {
			b.Fatal(err)
		}
	}
}
