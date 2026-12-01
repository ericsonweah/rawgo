package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

type wrappedResponseWriter struct {
	inner      http.ResponseWriter
	statusCode int
}

func (w *wrappedResponseWriter) Header() http.Header { return w.inner.Header() }
func (w *wrappedResponseWriter) Write(b []byte) (int, error) {
	if w.statusCode == 0 {
		w.statusCode = http.StatusOK
	}
	return w.inner.Write(b)
}
func (w *wrappedResponseWriter) WriteHeader(code int) {
	w.statusCode = code
	w.inner.WriteHeader(code)
}
func (w *wrappedResponseWriter) Unwrap() http.ResponseWriter { return w.inner }

func TestHTTPWrappedResponseWriterSSEAndIdleReaper(t *testing.T) {
	srv := NewServer(ServerConfig{
		Name:                    "wrapped-sse-mcp",
		Version:                 "1.0.0",
		MaxBatchSize:            8,
		MaxConcurrentBatchCalls: 4,
	})

	var activeInflight atomic.Int32
	var peakInflight atomic.Int32
	if err := srv.RegisterTool(Tool{Name: "work"}, func(ctx context.Context, cc *CallContext, args map[string]any) (*CallToolResult, error) {
		cur := activeInflight.Add(1)
		for {
			old := peakInflight.Load()
			if cur <= old || peakInflight.CompareAndSwap(old, cur) {
				break
			}
		}
		defer activeInflight.Add(-1)

		_ = cc.ReportProgress(1, 1, "working")
		select {
		case <-time.After(15 * time.Millisecond):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return NewTextResult(fmt.Sprintf("item-%v", args["idx"])), nil
	}); err != nil {
		t.Fatalf("RegisterTool: %v", err)
	}

	handler := NewHTTPHandler(srv, HTTPConfig{
		ForceSSE:           true,
		SessionIdleTimeout: 40 * time.Millisecond,
	})
	defer handler.Close()

	baseGoroutines := runtime.NumGoroutine()
	reaperCtx, reaperCancel := context.WithCancel(context.Background())
	defer reaperCancel()
	stopReaper := handler.StartIdleReaper(reaperCtx, 10*time.Millisecond)
	defer stopReaper()

	// Wrap handler in standard logging-style middleware that hides direct http.Flusher assertion
	// unless http.ResponseController / Unwrap() is honored.
	middleware := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(&wrappedResponseWriter{inner: w}, r)
	})
	httpSrv := httptest.NewServer(middleware)
	defer httpSrv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var progressHits atomic.Int32
	client, err := DialHTTP(ctx, httpSrv.URL, HTTPClientConfig{
		ClientInfo: Implementation{Name: "wrapped-client", Version: "1.0.0"},
		OnProgress: func(_ ProgressNotification) {
			progressHits.Add(1)
		},
	})
	if err != nil {
		t.Fatalf("DialHTTP through wrapped ResponseWriter: %v", err)
	}

	// Execute a single SSE-streamed tool call with progress over the wrapped ResponseWriter.
	res, err := client.CallTool(ctx, "work", map[string]any{"idx": 0})
	if err != nil {
		t.Fatalf("CallTool over wrapped SSE: %v", err)
	}
	if len(res.Content) == 0 {
		t.Fatalf("expected non-empty content")
	}

	// Verify JSON-RPC batch executes bounded-parallel (<= MaxConcurrentBatchCalls=4) and preserves exact order!
	sid := client.SessionID()
	batchReq := make([]map[string]any, 6)
	for i := range batchReq {
		batchReq[i] = map[string]any{
			"jsonrpc": "2.0",
			"id":      i + 1,
			"method":  MethodToolsCall,
			"params": map[string]any{
				"name":      "work",
				"arguments": map[string]any{"idx": i},
			},
		}
	}
	rawBatch, _ := json.Marshal(batchReq)
	postReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, httpSrv.URL, bytes.NewReader(rawBatch))
	postReq.Header.Set("Content-Type", "application/json")
	postReq.Header.Set(HeaderSessionID, sid)
	postResp, err := http.DefaultClient.Do(postReq)
	if err != nil {
		t.Fatalf("batch POST: %v", err)
	}
	defer postResp.Body.Close()
	if postResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK for valid batch, got %d", postResp.StatusCode)
	}
	var batchResps []Response
	if err := json.NewDecoder(postResp.Body).Decode(&batchResps); err != nil {
		t.Fatalf("decode batch responses: %v", err)
	}
	if len(batchResps) != 6 {
		t.Fatalf("expected 6 batch responses, got %d", len(batchResps))
	}
	for i, br := range batchResps {
		if br.ID != IntID(int64(i+1)) {
			t.Fatalf("batch order mismatch at %d: got ID %v", i, br.ID)
		}
	}
	if peak := peakInflight.Load(); peak > 4 {
		t.Fatalf("expected bounded concurrency <= 4, saw peak=%d", peak)
	}
	if peak := peakInflight.Load(); peak < 2 {
		t.Fatalf("expected parallel batch execution >= 2, saw peak=%d", peak)
	}

	// Verify oversized batch (> MaxBatchSize=8) is rejected cleanly with HTTP 400.
	oversized := make([]map[string]any, 10)
	for i := range oversized {
		oversized[i] = map[string]any{"jsonrpc": "2.0", "id": i + 1, "method": MethodPing}
	}
	rawOver, _ := json.Marshal(oversized)
	overReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, httpSrv.URL, bytes.NewReader(rawOver))
	overReq.Header.Set("Content-Type", "application/json")
	overReq.Header.Set(HeaderSessionID, sid)
	overResp, err := http.DefaultClient.Do(overReq)
	if err != nil {
		t.Fatalf("oversized batch POST: %v", err)
	}
	_ = overResp.Body.Close()
	if overResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 Bad Request for oversized batch, got %d", overResp.StatusCode)
	}

	// Stop client push stream without sending DELETE so session becomes idle, then verify background reaper evicts it!
	if handler.ActiveSessionCount() != 1 {
		t.Fatalf("expected 1 active session before idle timeout, got %d", handler.ActiveSessionCount())
	}
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) && handler.ActiveSessionCount() > 0 {
		time.Sleep(15 * time.Millisecond)
	}
	if got := handler.ActiveSessionCount(); got != 0 {
		t.Fatalf("expected idle reaper to evict inactive session, still have %d", got)
	}

	_ = client.Close()
	stopReaper()
	_ = handler.Close()
	httpSrv.Close()

	time.Sleep(20 * time.Millisecond)
	if after := runtime.NumGoroutine(); after > baseGoroutines+4 {
		t.Fatalf("unexpected goroutine drift: before=%d after=%d", baseGoroutines, after)
	}
}

func TestMCPStandaloneCLI(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var stdout, stderr bytes.Buffer
	if code := RunCLI(ctx, []string{"self-test", "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("self-test failed code=%d stderr=%s", code, stderr.String())
	}
	if !bytes.Contains(stdout.Bytes(), []byte(`"status": "ok"`)) {
		t.Fatalf("unexpected self-test JSON: %s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := RunCLI(ctx, []string{"mint-capability", "--secret", "top-secret-key", "--tools", "echo,read", "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("mint-capability failed code=%d stderr=%s", code, stderr.String())
	}
	if !bytes.Contains(stdout.Bytes(), []byte(`"encoded_bearer"`)) {
		t.Fatalf("unexpected mint-capability JSON: %s", stdout.String())
	}
}

func BenchmarkMCPHTTPStreamedToolCall(b *testing.B) {
	srv := NewServer(ServerConfig{Name: "bench-http", Version: "1.0.0"})
	_ = RegisterTypedTool(srv, ToolSpec{Name: "echo"}, func(_ context.Context, cc *CallContext, in cliEchoInput) (cliEchoOutput, error) {
		_ = cc.ReportProgress(1, 1, "step")
		return cliEchoOutput{Echoed: in.Message}, nil
	})
	handler := NewHTTPHandler(srv, HTTPConfig{ForceSSE: true})
	defer handler.Close()
	httpSrv := httptest.NewServer(handler)
	defer httpSrv.Close()

	ctx := context.Background()
	client, err := DialHTTP(ctx, httpSrv.URL, HTTPClientConfig{
		ClientInfo:        Implementation{Name: "bench", Version: "1.0.0"},
		DisablePushStream: true,
	})
	if err != nil {
		b.Fatalf("DialHTTP: %v", err)
	}
	defer client.Close()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := CallTypedTool[cliEchoOutput](ctx, client, "echo", cliEchoInput{Message: "hello"}); err != nil {
			b.Fatalf("CallTypedTool: %v", err)
		}
	}
}
