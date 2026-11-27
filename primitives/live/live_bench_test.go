package live_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/live"
)

// --- Reproducible Go Benchmarks (-bench=. -benchmem) ---

func BenchmarkNativeHTMLTemplateBaseline(b *testing.B) {
	tmpl := template.Must(template.New("base").Parse(`<div data-label="{{.Label}}" data-count="{{.Count}}">Count={{.Count}}</div>`))
	data := struct {
		Label string
		Count int
	}{Label: "Baseline", Count: 42}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var buf bytes.Buffer
		if err := tmpl.Execute(&buf, data); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkLiveSSRMountHMAC(b *testing.B) {
	eng := live.MustNewEngine(live.Config{
		Secret:           testSecret,
		EncryptSnapshots: false,
	})
	eng.Register("counter", func() live.Component { return &testCounter{} })
	ctx := live.ContextWithPrincipal(context.Background(), live.Principal{SessionID: "bench-sid", UserID: "u1"})
	params := live.Params{"initial": 42, "label": "Bench"}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := eng.Mount(ctx, nil, nil, "counter", "bench-1", params); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkLiveSSRMountAES256GCM(b *testing.B) {
	eng := live.MustNewEngine(live.Config{
		Secret:           testSecret,
		EncryptSnapshots: true,
	})
	eng.Register("counter", func() live.Component { return &testCounter{} })
	ctx := live.ContextWithPrincipal(context.Background(), live.Principal{SessionID: "bench-sid", UserID: "u1"})
	params := live.Params{"initial": 42, "label": "Bench"}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := eng.Mount(ctx, nil, nil, "counter", "bench-1", params); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSnapshotSealAndOpenHMAC(b *testing.B) {
	codec := &live.SnapshotCodec{Secret: testSecret, BindSession: true, BindUser: true}
	p := live.Principal{SessionID: "s1", UserID: "u1"}
	snap := live.SnapshotPayload{
		ID:       "c1",
		Name:     "counter",
		Revision: 5,
		State:    map[string]any{"count": 42, "label": "hello"},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tok, err := codec.Seal(snap, p)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := codec.Open(tok, p); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSnapshotSealAndOpenAES256GCM(b *testing.B) {
	codec := &live.SnapshotCodec{Secret: testSecret, Encrypt: true, BindSession: true, BindUser: true}
	p := live.Principal{SessionID: "s1", UserID: "u1"}
	snap := live.SnapshotPayload{
		ID:       "c1",
		Name:     "counter",
		Revision: 5,
		State:    map[string]any{"count": 42, "label": "hello"},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tok, err := codec.Seal(snap, p)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := codec.Open(tok, p); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkStatelessHTTPActionDispatch(b *testing.B) {
	eng := live.MustNewEngine(live.Config{
		Secret:          testSecret,
		RequireCSRF:     boolPtr(false),
		BindSession:     boolPtr(false),
		BindUser:        boolPtr(false),
		RateLimitPerSec: 1e9,
		RateLimitBurst:  1e9,
	})
	eng.Register("counter", func() live.Component { return &testCounter{} })
	mounted, _ := eng.Mount(context.Background(), nil, nil, "counter", "b-http", live.Params{"initial": 1})
	payload, _ := json.Marshal(live.Envelope{
		Version:   2,
		Type:      "action",
		ID:        "b-http",
		Component: "counter",
		Action:    "Increment",
		Snapshot:  mounted.Snapshot,
	})

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodPost, "/_live/action", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		eng.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("status=%d", rec.Code)
		}
	}
}

func BenchmarkWebSocketActionRoundtrip(b *testing.B) {
	eng := live.MustNewEngine(live.Config{
		Secret:          testSecret,
		RequireCSRF:     boolPtr(false),
		BindSession:     boolPtr(false),
		BindUser:        boolPtr(false),
		RateLimitPerSec: 1e9,
		RateLimitBurst:  1e9,
	})
	eng.Register("counter", func() live.Component { return &testCounter{} })
	srv := httptest.NewServer(eng.Handler())
	defer srv.Close()
	defer eng.Shutdown(context.Background())

	mounted, _ := eng.Mount(context.Background(), nil, nil, "counter", "b-ws", live.Params{"initial": 0})
	ws, err := live.DialWebSocket("ws" + strings.TrimPrefix(srv.URL, "http") + "/_live")
	if err != nil {
		b.Fatal(err)
	}
	defer ws.Close()

	_ = ws.WriteJSON(live.Envelope{Version: 2, Type: "mount", ID: "b-ws", Component: "counter", Snapshot: mounted.Snapshot})
	var ack live.Envelope
	_ = ws.ReadJSON(&ack)

	actionMsg := live.Envelope{Version: 2, Type: "action", ID: "b-ws", Action: "Increment"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := ws.WriteJSON(actionMsg); err != nil {
			b.Fatal(err)
		}
		// Read patch + ack
		var pEnv, aEnv live.Envelope
		if err := ws.ReadJSON(&pEnv); err != nil {
			b.Fatal(err)
		}
		if err := ws.ReadJSON(&aEnv); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkBroadcastRoomFanout64Clients(b *testing.B) {
	eng := live.MustNewEngine(live.Config{
		Secret:        testSecret,
		SendQueueSize: 4096,
		RequireCSRF:   boolPtr(false),
		BindSession:   boolPtr(false),
		BindUser:      boolPtr(false),
	})
	srv := httptest.NewServer(eng.Handler())
	defer srv.Close()
	defer eng.Shutdown(context.Background())

	const numClients = 64
	clients := make([]*live.WSConn, numClients)
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/_live"
	for i := 0; i < numClients; i++ {
		c, err := live.DialWebSocket(wsURL)
		if err != nil {
			b.Fatal(err)
		}
		clients[i] = c
		_ = c.WriteJSON(live.Envelope{Version: 2, Type: "join", Room: "public:bench"})
		// Drain initial presence_diff + ack asynchronously
		go func(conn *live.WSConn) {
			for {
				if _, _, err := conn.ReadMessage(); err != nil {
					return
				}
			}
		}(c)
	}
	time.Sleep(30 * time.Millisecond)

	payload := map[string]any{"rps": 14800, "status": "ok"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		eng.BroadcastRoom(context.Background(), "public:bench", "tick", payload)
	}
	b.StopTimer()
	for _, c := range clients {
		_ = c.Close()
	}
}

// --- Latency Distribution (p50 / p95 / p99) & Active Connection Memory Profile ---

func percentileDuration(sorted []time.Duration, pct float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(float64(len(sorted)-1) * pct)
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

func TestLatencyPercentilesAndConnectionMemoryProfile(t *testing.T) {
	eng := live.MustNewEngine(live.Config{
		Secret:          testSecret,
		RequireCSRF:     boolPtr(false),
		BindSession:     boolPtr(false),
		BindUser:        boolPtr(false),
		RateLimitPerSec: 1e9,
		RateLimitBurst:  1e9,
		SendQueueSize:   128,
	})
	eng.Register("counter", func() live.Component { return &testCounter{} })
	srv := httptest.NewServer(eng.Handler())
	defer srv.Close()
	defer eng.Shutdown(context.Background())

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/_live"
	mounted, _ := eng.Mount(context.Background(), nil, nil, "counter", "lat-1", live.Params{"initial": 0})

	// 1. Single-client WebSocket action -> patch roundtrip p50/p95/p99 (500 samples)
	ws1, err := live.DialWebSocket(wsURL)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	_ = ws1.WriteJSON(live.Envelope{Version: 2, Type: "mount", ID: "lat-1", Component: "counter", Snapshot: mounted.Snapshot})
	var mAck live.Envelope
	_ = ws1.ReadJSON(&mAck)

	const singleSamples = 500
	singleLat := make([]time.Duration, singleSamples)
	for i := 0; i < singleSamples; i++ {
		t0 := time.Now()
		_ = ws1.WriteJSON(live.Envelope{Version: 2, Type: "action", ID: "lat-1", Action: "Increment"})
		var pEnv, aEnv live.Envelope
		_ = ws1.ReadJSON(&pEnv)
		_ = ws1.ReadJSON(&aEnv)
		singleLat[i] = time.Since(t0)
	}
	_ = ws1.Close()
	slices.Sort(singleLat)

	// 2. Concurrent 32-client WebSocket load p50/p95/p99 + active connection memory overhead
	runtime.GC()
	var memBefore runtime.MemStats
	runtime.ReadMemStats(&memBefore)

	const numClients = 32
	const opsPerClient = 25
	conns := make([]*live.WSConn, numClients)
	for i := 0; i < numClients; i++ {
		c, err := live.DialWebSocket(wsURL)
		if err != nil {
			t.Fatalf("dial %d: %v", i, err)
		}
		conns[i] = c
		cid := fmt.Sprintf("cc-%d", i)
		cm, _ := eng.Mount(context.Background(), nil, nil, "counter", cid, live.Params{"initial": 0})
		_ = c.WriteJSON(live.Envelope{Version: 2, Type: "mount", ID: cid, Component: "counter", Snapshot: cm.Snapshot})
		var ack live.Envelope
		_ = c.ReadJSON(&ack)
	}

	runtime.GC()
	var memAfter runtime.MemStats
	runtime.ReadMemStats(&memAfter)
	var bytesPerConn uint64
	if memAfter.HeapAlloc > memBefore.HeapAlloc {
		bytesPerConn = (memAfter.HeapAlloc - memBefore.HeapAlloc) / numClients
	}

	concLat := make([]time.Duration, numClients*opsPerClient)
	var wg sync.WaitGroup
	batchStart := time.Now()
	for i := 0; i < numClients; i++ {
		wg.Add(1)
		go func(idx int, c *live.WSConn) {
			defer wg.Done()
			cid := fmt.Sprintf("cc-%d", idx)
			for j := 0; j < opsPerClient; j++ {
				t0 := time.Now()
				_ = c.WriteJSON(live.Envelope{Version: 2, Type: "action", ID: cid, Action: "Increment"})
				var pEnv, aEnv live.Envelope
				_ = c.ReadJSON(&pEnv)
				_ = c.ReadJSON(&aEnv)
				concLat[idx*opsPerClient+j] = time.Since(t0)
			}
		}(i, conns[i])
	}
	wg.Wait()
	batchDur := time.Since(batchStart)
	for _, c := range conns {
		_ = c.Close()
	}
	slices.Sort(concLat)

	t.Logf("PERF_REPORT single_ws_roundtrip samples=%d p50=%v p95=%v p99=%v",
		singleSamples,
		percentileDuration(singleLat, 0.50),
		percentileDuration(singleLat, 0.95),
		percentileDuration(singleLat, 0.99),
	)
	t.Logf("PERF_REPORT concurrent_32_clients total_ops=%d throughput=%.0f_ops/s p50=%v p95=%v p99=%v heap_per_conn_bytes=%d",
		numClients*opsPerClient,
		float64(numClients*opsPerClient)/batchDur.Seconds(),
		percentileDuration(concLat, 0.50),
		percentileDuration(concLat, 0.95),
		percentileDuration(concLat, 0.99),
		bytesPerConn,
	)
}
