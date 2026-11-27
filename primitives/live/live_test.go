package live_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/live"
)

var testSecret = []byte("rawgo-live-test-secret-key-32-bytes!!")

// --- Test Fixtures ---

type testCounter struct {
	live.ComponentBase `live:"-"`
	Count              int    `live:"count"`
	Label              string `live:"label"`
	SecretInternal     string `live:"-"`
	hydrated           bool
	dehydrated         bool
	unmounts           *atomic.Int64
}

func (c *testCounter) Name() string { return "counter" }

func (c *testCounter) Mount(_ context.Context, p live.Params) error {
	c.Count = p.Int("initial", 0)
	c.Label = p.String("label")
	c.SecretInternal = "server-only-token"
	return nil
}

func (c *testCounter) Hydrate(_ context.Context) error {
	c.hydrated = true
	return nil
}

func (c *testCounter) Dehydrate(_ context.Context) error {
	c.dehydrated = true
	return nil
}

func (c *testCounter) Unmount(_ context.Context) {
	if c.unmounts != nil {
		c.unmounts.Add(1)
	}
}

func (c *testCounter) AuthorizeAction(_ context.Context, action string, _ map[string]any) error {
	if action == "AdminReset" {
		for _, r := range c.Principal().Roles {
			if r == "admin" {
				return nil
			}
		}
		return errors.New("admin required")
	}
	return nil
}

func (c *testCounter) Increment() {
	c.Count++
}

func (c *testCounter) Add(delta int) {
	c.Count += delta
}

func (c *testCounter) AdminReset() {
	c.Count = 0
}

func (c *testCounter) FailInternal() error {
	return errors.New("sql: pq password=super-secret-db-pass failed on 10.0.1.9")
}

func (c *testCounter) TriggerAsyncIncrement() error {
	return c.StartTask("bg-inc", func(ctx context.Context) error {
		select {
		case <-time.After(15 * time.Millisecond):
			c.Mutate(func() {
				c.Count += 10
			})
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
}

func (c *testCounter) NotifySibling(targetID string) {
	c.EmitTo(targetID, "Add", map[string]any{"value": 7})
}

func (c *testCounter) Render(_ context.Context) (live.HTML, error) {
	return live.RenderTemplate("test-counter", `<div data-label="{{.Label}}" data-count="{{.Count}}">Count={{.Count}}</div>`, c)
}

type statelessBanner struct {
	text string
}

func (s *statelessBanner) Name() string    { return "banner" }
func (s *statelessBanner) Stateless() bool { return true }
func (s *statelessBanner) Mount(_ context.Context, p live.Params) error {
	s.text = p.String("text")
	return nil
}
func (s *statelessBanner) Render(_ context.Context) (live.HTML, error) {
	return live.RenderTemplate("banner", `<header>{{.}}</header>`, s.text)
}

func extractAttr(htmlStr, attrName string) string {
	needle := attrName + `="`
	idx := strings.Index(htmlStr, needle)
	if idx < 0 {
		return ""
	}
	rest := htmlStr[idx+len(needle):]
	end := strings.IndexByte(rest, '"')
	if end < 0 {
		return ""
	}
	return rest[:end]
}

// --- 1. SSR Mount, Stateless vs Stateful, XSS Escaping & Key Rotation ---

func TestSSRMountStatelessXssAndKeyRotation(t *testing.T) {
	oldSecret := []byte("old-secret-key-for-rotation-32bytes!")
	newSecret := []byte("new-secret-key-for-rotation-32bytes!")

	engOld := live.MustNewEngine(live.Config{
		Secret:           oldSecret,
		EncryptSnapshots: true,
	})
	engOld.Register("counter", func() live.Component { return &testCounter{} })
	engOld.Register("banner", func() live.Component { return &statelessBanner{} })

	ctx := live.ContextWithPrincipal(context.Background(), live.Principal{
		SessionID: "sess-1",
		UserID:    "alice",
		TenantID:  "acme",
	})

	// Test XSS payload in mount params is safely escaped by RenderTemplate
	xssAttempt := `"><script>alert('xss')</script>`
	res, err := engOld.Mount(ctx, nil, nil, "counter", "c-1", live.Params{"initial": 5, "label": xssAttempt})
	if err != nil {
		t.Fatalf("Mount failed: %v", err)
	}
	if strings.Contains(string(res.HTML), "<script>alert") {
		t.Fatalf("XSS payload was not escaped in rendered HTML: %s", res.HTML)
	}
	if strings.Contains(res.Snapshot, "server-only-token") || strings.Contains(res.Snapshot, `"count":5`) {
		t.Fatalf("Encrypted snapshot leaked plaintext state: %s", res.Snapshot)
	}

	// Stateless component produces empty snapshot
	bannerRes, err := engOld.Mount(ctx, nil, nil, "banner", "b-1", live.Params{"text": "Hello <World>"})
	if err != nil {
		t.Fatalf("stateless Mount: %v", err)
	}
	if bannerRes.Snapshot != "" {
		t.Fatalf("expected empty snapshot for stateless component, got %q", bannerRes.Snapshot)
	}
	if !strings.Contains(string(bannerRes.HTML), "Hello &lt;World&gt;") {
		t.Fatalf("expected escaped stateless HTML, got %s", bannerRes.HTML)
	}

	// Verify rotated engine (newSecret + PreviousSecrets=[oldSecret]) opens snapshot seamlessly
	engRotated := live.MustNewEngine(live.Config{
		Secret:           newSecret,
		PreviousSecrets:  [][]byte{oldSecret},
		EncryptSnapshots: true,
	})
	engRotated.Register("counter", func() live.Component { return &testCounter{} })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = r.WithContext(ctx)
		engRotated.ServeHTTP(w, r)
	}))
	defer srv.Close()

	csrf := live.GenerateCSRF(newSecret, "sess-1", time.Now())
	body, _ := json.Marshal(live.Envelope{
		Version:   live.ProtocolVersion,
		Type:      "action",
		ID:        "c-1",
		Component: "counter",
		Action:    "Increment",
		Snapshot:  res.Snapshot,
		CSRF:      csrf,
	})
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/_live/action", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /_live/action: %v", err)
	}
	defer resp.Body.Close()
	var envs []live.Envelope
	if err := json.NewDecoder(resp.Body).Decode(&envs); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(envs) < 2 || envs[0].Type != "patch" || !strings.Contains(envs[0].HTML, "Count=6") {
		t.Fatalf("expected rotated snapshot action to produce Count=6, got %+v", envs)
	}
}

// --- 2. Security Boundaries: Cross-User/Session Replay, CSRF, Origin, Per-Action Auth, Error Redaction & Rate Limit ---

func TestSecurityBoundariesAndIsolation(t *testing.T) {
	now := time.Now()
	currentNow := now
	eng := live.MustNewEngine(live.Config{
		Secret:           testSecret,
		EncryptSnapshots: true,
		SnapshotMaxAge:   5 * time.Minute,
		RateLimitPerSec:  5,
		RateLimitBurst:   3,
		Now:              func() time.Time { return currentNow },
		PrincipalExtractor: func(r *http.Request) live.Principal {
			return live.Principal{
				SessionID: r.Header.Get("X-Session"),
				UserID:    r.Header.Get("X-User"),
				TenantID:  r.Header.Get("X-Tenant"),
				Roles:     strings.Split(r.Header.Get("X-Roles"), ","),
			}
		},
	})
	eng.Register("counter", func() live.Component { return &testCounter{} })

	mux := http.NewServeMux()
	mux.Handle("/_live", eng.Handler())
	mux.Handle("/_live/", eng.Handler())
	mux.HandleFunc("/mount", func(w http.ResponseWriter, r *http.Request) {
		m, err := eng.Mount(r.Context(), w, r, "counter", "sec-1", live.Params{"initial": 10})
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		_ = json.NewEncoder(w).Encode(m)
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	// Mount as Alice (sess-alice, user=alice, tenant=t1)
	mountReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/mount", nil)
	mountReq.Header.Set("X-Session", "sess-alice")
	mountReq.Header.Set("X-User", "alice")
	mountReq.Header.Set("X-Tenant", "t1")
	mResp, err := http.DefaultClient.Do(mountReq)
	if err != nil {
		t.Fatalf("mount: %v", err)
	}
	var aliceMount live.MountResult
	_ = json.NewDecoder(mResp.Body).Decode(&aliceMount)
	mResp.Body.Close()

	postAction := func(sess, user, tenant, roles, origin, csrf, snap, action, actionID string) (int, []live.Envelope, live.Envelope) {
		payload, _ := json.Marshal(live.Envelope{
			Version:   2,
			Type:      "action",
			ID:        "sec-1",
			Component: "counter",
			Action:    action,
			ActionID:  actionID,
			Snapshot:  snap,
			CSRF:      csrf,
		})
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/_live/action", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Session", sess)
		req.Header.Set("X-User", user)
		req.Header.Set("X-Tenant", tenant)
		req.Header.Set("X-Roles", roles)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("postAction: %v", err)
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		var list []live.Envelope
		var single live.Envelope
		_ = json.Unmarshal(raw, &list)
		_ = json.Unmarshal(raw, &single)
		return res.StatusCode, list, single
	}

	// 2a. Missing/Invalid CSRF rejected with 403
	code, _, single := postAction("sess-alice", "alice", "t1", "", "", "bad-csrf", aliceMount.Snapshot, "Increment", "")
	if code != http.StatusForbidden || single.ErrorCode != "csrf_rejected" {
		t.Fatalf("expected 403 csrf_rejected, got code=%d env=%+v", code, single)
	}

	// 2b. Cross-Origin request rejected with 403
	code, _, _ = postAction("sess-alice", "alice", "t1", "", "https://evil.example.com", aliceMount.CSRF, aliceMount.Snapshot, "Increment", "")
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-origin POST, got %d", code)
	}

	// 2c. Cross-User / Cross-Session Snapshot Replay rejected!
	bobCSRF := live.GenerateCSRF(testSecret, "sess-bob", currentNow)
	_, list, _ := postAction("sess-bob", "bob", "t1", "", "", bobCSRF, aliceMount.Snapshot, "Increment", "")
	if len(list) == 0 || list[0].Status != "error" || list[0].ErrorCode != "session_mismatch" {
		t.Fatalf("expected session_mismatch when Bob replays Alice's snapshot, got %+v", list)
	}

	// 2d. Tampered Snapshot rejected!
	tampered := aliceMount.Snapshot[:len(aliceMount.Snapshot)-4] + "ffff"
	_, list, _ = postAction("sess-alice", "alice", "t1", "", "", aliceMount.CSRF, tampered, "Increment", "")
	if len(list) == 0 || list[0].ErrorCode != "invalid_snapshot" {
		t.Fatalf("expected invalid_snapshot for tampered token, got %+v", list)
	}

	// Note: 3 requests usedsess-alice so far; advance clock 2s to refill rate bucket
	currentNow = currentNow.Add(2 * time.Second)
	aliceCSRF2 := live.GenerateCSRF(testSecret, "sess-alice", currentNow)

	// 2e. Per-action authorization rejects non-admin AdminReset
	_, list, _ = postAction("sess-alice", "alice", "t1", "viewer", "", aliceCSRF2, aliceMount.Snapshot, "AdminReset", "")
	if len(list) == 0 || list[0].ErrorCode != "forbidden_action" {
		t.Fatalf("expected forbidden_action for viewer calling AdminReset, got %+v", list)
	}

	// 2f. Internal error details (DB password/IP) redacted from client response!
	_, list, _ = postAction("sess-alice", "alice", "t1", "admin", "", aliceCSRF2, aliceMount.Snapshot, "FailInternal", "")
	if len(list) == 0 || strings.Contains(list[0].Error, "super-secret-db-pass") || list[0].ErrorCode != "internal_error" {
		t.Fatalf("internal error leaked sensitive message: %+v", list)
	}

	// 2g. Duplicate ActionID idempotency deduplication
	currentNow = currentNow.Add(2 * time.Second)
	aliceCSRF3 := live.GenerateCSRF(testSecret, "sess-alice", currentNow)
	_, firstRun, _ := postAction("sess-alice", "alice", "t1", "admin", "", aliceCSRF3, aliceMount.Snapshot, "Increment", "act-unique-99")
	if len(firstRun) < 2 || !strings.Contains(firstRun[0].HTML, "Count=11") {
		t.Fatalf("expected Count=11 on first execution, got %+v", firstRun)
	}
	_, dupRun, _ := postAction("sess-alice", "alice", "t1", "admin", "", aliceCSRF3, aliceMount.Snapshot, "Increment", "act-unique-99")
	if len(dupRun) != 1 || dupRun[0].Status != "duplicate_ignored" {
		t.Fatalf("expected duplicate_ignored on replayed actionId, got %+v", dupRun)
	}

	// 2h. Snapshot TTL expiration enforced
	currentNow = currentNow.Add(10 * time.Minute)
	expiredCSRF := live.GenerateCSRF(testSecret, "sess-alice", currentNow)
	_, expList, _ := postAction("sess-alice", "alice", "t1", "admin", "", expiredCSRF, aliceMount.Snapshot, "Increment", "")
	if len(expList) == 0 || expList[0].ErrorCode != "expired_snapshot" {
		t.Fatalf("expected expired_snapshot after 10m > 5m MaxAge, got %+v", expList)
	}

	// 2i. Token-bucket rate limiter triggers 429 on rapid burst
	got429 := false
	for i := 0; i < 8; i++ {
		st, _, _ := postAction("sess-flood", "eve", "t9", "", "", live.GenerateCSRF(testSecret, "sess-flood", currentNow), aliceMount.Snapshot, "Increment", "")
		if st == http.StatusTooManyRequests {
			got429 = true
			break
		}
	}
	if !got429 {
		t.Fatalf("expected 429 Too Many Requests under burst flood")
	}
}

// --- 3. WebSocket Bidirectional Lifecycle, EmitTo Relay, Async StartTask, Backpressure & Graceful Shutdown ---

func TestWebSocketLifecycleRelayAsyncTasksBackpressureAndShutdown(t *testing.T) {
	baseGoroutines := runtime.NumGoroutine()
	var unmounts atomic.Int64

	eng := live.MustNewEngine(live.Config{
		Secret:        testSecret,
		SendQueueSize: 4,
		Backpressure:  live.BackpressureDropNewest,
		BindSession:   boolPtr(false),
		BindUser:      boolPtr(false),
		RequireCSRF:   boolPtr(false),
	})
	eng.Register("counter", func() live.Component { return &testCounter{unmounts: &unmounts} })

	srv := httptest.NewServer(eng.Handler())
	defer srv.Close()

	m1, err := eng.Mount(context.Background(), nil, nil, "counter", "ws-c1", live.Params{"initial": 1})
	if err != nil {
		t.Fatalf("Mount c1: %v", err)
	}
	m2, err := eng.Mount(context.Background(), nil, nil, "counter", "ws-c2", live.Params{"initial": 100})
	if err != nil {
		t.Fatalf("Mount c2: %v", err)
	}

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/_live"
	ws, err := live.DialWebSocket(wsURL)
	if err != nil {
		t.Fatalf("DialWebSocket: %v", err)
	}
	defer ws.Close()

	// Mount both components over WebSocket
	for _, m := range []live.MountResult{m1, m2} {
		if err := ws.WriteJSON(live.Envelope{Version: 2, Type: "mount", ID: m.ID, Component: "counter", Snapshot: m.Snapshot}); err != nil {
			t.Fatalf("ws mount: %v", err)
		}
		var ack live.Envelope
		if err := ws.ReadJSON(&ack); err != nil || ack.Status != "mounted" {
			t.Fatalf("expected mounted ack, got %+v err=%v", ack, err)
		}
	}

	// Component-to-component EmitTo relay: ws-c1 notifies ws-c2 (+7)
	if err := ws.WriteJSON(live.Envelope{
		Version:  2,
		Type:     "action",
		ID:       "ws-c1",
		Action:   "NotifySibling",
		ActionID: "relay-1",
		Params:   map[string]any{"value": "ws-c2"},
	}); err != nil {
		t.Fatalf("write NotifySibling: %v", err)
	}

	sawC2Patch := false
	for i := 0; i < 4; i++ {
		var env live.Envelope
		if err := ws.ReadJSON(&env); err != nil {
			t.Fatalf("read relay env: %v", err)
		}
		if env.Type == "patch" && env.ID == "ws-c2" && strings.Contains(env.HTML, "Count=107") {
			sawC2Patch = true
		}
	}
	if !sawC2Patch {
		t.Fatalf("expected EmitTo relay patch updating ws-c2 to Count=107")
	}

	// Async background task (StartTask) pushes delayed patch (+10 -> Count=11)
	if err := ws.WriteJSON(live.Envelope{
		Version:  2,
		Type:     "action",
		ID:       "ws-c1",
		Action:   "TriggerAsyncIncrement",
		ActionID: "async-1",
	}); err != nil {
		t.Fatalf("write TriggerAsyncIncrement: %v", err)
	}

	sawAsyncPatch := false
	ws.SetTimeouts(2*time.Second, 2*time.Second)
	for i := 0; i < 5; i++ {
		var env live.Envelope
		if err := ws.ReadJSON(&env); err != nil {
			break
		}
		if env.Type == "patch" && env.ID == "ws-c1" && strings.Contains(env.HTML, "Count=11") {
			sawAsyncPatch = true
			break
		}
	}
	if !sawAsyncPatch {
		t.Fatalf("expected StartTask background completion patch with Count=11")
	}

	// Backpressure verification: join room and flood 2,000 large frames without reading on client;
	// BroadcastRoom must NEVER block and sendCh must drop excess frames once kernel + send buffer fill!
	_ = ws.WriteJSON(live.Envelope{Version: 2, Type: "join", Room: "public:flood"})
	time.Sleep(15 * time.Millisecond)
	bigPayload := strings.Repeat("X", 4096)
	done := make(chan struct{})
	go func() {
		for i := 0; i < 2000; i++ {
			eng.BroadcastRoom(context.Background(), "public:flood", "burst", bigPayload)
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("BroadcastRoom blocked on slow WebSocket consumer!")
	}
	if eng.Stats().DroppedFrames == 0 {
		t.Fatalf("expected DroppedFrames > 0 when send buffer (size 4) overflowed")
	}

	// Graceful Shutdown triggers Unmount on both mounted components and leaves zero leaked sessions
	shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := eng.Shutdown(shutCtx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if unmounts.Load() != 2 {
		t.Fatalf("expected 2 Unmount calls on Shutdown, got %d", unmounts.Load())
	}
	if eng.Stats().ActiveConnections != 0 || eng.Stats().ActiveComponents != 0 {
		t.Fatalf("expected 0 active conns/components after Shutdown, got %+v", eng.Stats())
	}

	time.Sleep(40 * time.Millisecond)
	afterGoroutines := runtime.NumGoroutine()
	if afterGoroutines > baseGoroutines+6 {
		t.Fatalf("potential goroutine leak after Shutdown: before=%d after=%d", baseGoroutines, afterGoroutines)
	}
}

// --- 4. Server-Sent Events (SSE) Transport + Last-Event-ID Replay & Live File Upload ---

func TestSSETransportReplayAndBoundedUploads(t *testing.T) {
	eng := live.MustNewEngine(live.Config{
		Secret:      testSecret,
		RequireCSRF: boolPtr(false),
		Uploads: live.UploadConfig{
			MaxFileSize:  1024,
			MaxFiles:     2,
			AllowedMIMEs: []string{"text/plain", "text/csv"},
		},
	})
	srv := httptest.NewServer(eng.Handler())
	defer srv.Close()
	defer eng.Shutdown(context.Background())

	// Open SSE stream subscribed to public:ops
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/_live/sse?rooms=public:ops", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /_live/sse: %v", err)
	}
	defer resp.Body.Close()

	reader := bufio.NewReader(resp.Body)
	firstLine, err := reader.ReadString('\n')
	if err != nil || !strings.HasPrefix(firstLine, ": connected") {
		t.Fatalf("expected SSE connected comment, got %q err=%v", firstLine, err)
	}

	// Broadcast 2 events; read the first event's ID, then disconnect and reconnect with Last-Event-ID!
	eng.BroadcastRoom(context.Background(), "public:ops", "deploy", map[string]string{"v": "v1"})
	eng.BroadcastRoom(context.Background(), "public:ops", "deploy", map[string]string{"v": "v2"})

	var firstEventID string
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read SSE: %v", err)
		}
		if strings.HasPrefix(line, "id: ") {
			firstEventID = strings.TrimSpace(strings.TrimPrefix(line, "id: "))
			break
		}
	}
	cancel()

	// Reconnect with Last-Event-ID = firstEventID; should immediately replay v2!
	ctx2, cancel2 := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel2()
	req2, _ := http.NewRequestWithContext(ctx2, http.MethodGet, srv.URL+"/_live/sse?rooms=public:ops", nil)
	req2.Header.Set("Last-Event-ID", firstEventID)
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatalf("SSE reconnect: %v", err)
	}
	defer resp2.Body.Close()
	r2 := bufio.NewReader(resp2.Body)
	replayedV2 := false
	for i := 0; i < 10; i++ {
		line, err := r2.ReadString('\n')
		if err != nil {
			break
		}
		if strings.Contains(line, `"v":"v2"`) {
			replayedV2 = true
			break
		}
	}
	if !replayedV2 {
		t.Fatalf("expected SSE Last-Event-ID reconnect to replay missed event v2")
	}

	// Test bounded file upload: valid CSV succeeds, oversized file (>1024B) rejected!
	jar, _ := cookiejar.New(nil)
	uploadClient := &http.Client{Jar: jar}

	uploadFile := func(filename string, content []byte) (int, map[string]any) {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		part, _ := mw.CreateFormFile("files", filename)
		_, _ = part.Write(content)
		_ = mw.Close()

		uReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/_live/upload", &body)
		uReq.Header.Set("Content-Type", mw.FormDataContentType())
		uRes, err := uploadClient.Do(uReq)
		if err != nil {
			t.Fatalf("upload: %v", err)
		}
		defer uRes.Body.Close()
		var parsed map[string]any
		_ = json.NewDecoder(uRes.Body).Decode(&parsed)
		return uRes.StatusCode, parsed
	}

	code, okData := uploadFile("metrics.csv", []byte("service,latency\nlive,2\n"))
	if code != http.StatusOK || okData["ok"] != true {
		t.Fatalf("expected valid CSV upload 200 OK, got %d %+v", code, okData)
	}

	oversized := bytes.Repeat([]byte("A"), 2048)
	code, _ = uploadFile("huge.txt", oversized)
	if code != http.StatusBadRequest && code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected oversized upload rejection (400/413), got %d", code)
	}
}

// --- 5. Concurrent State Mutation Serialization ---

func TestConcurrentSocketActionsSerializedDeterministically(t *testing.T) {
	eng := live.MustNewEngine(live.Config{
		Secret:      testSecret,
		BindSession: boolPtr(false),
		BindUser:    boolPtr(false),
		RequireCSRF: boolPtr(false),
	})
	eng.Register("counter", func() live.Component { return &testCounter{} })
	srv := httptest.NewServer(eng.Handler())
	defer srv.Close()
	defer eng.Shutdown(context.Background())

	m, _ := eng.Mount(context.Background(), nil, nil, "counter", "conc-1", live.Params{"initial": 0})
	ws, err := live.DialWebSocket("ws" + strings.TrimPrefix(srv.URL, "http") + "/_live")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer ws.Close()

	_ = ws.WriteJSON(live.Envelope{Version: 2, Type: "mount", ID: "conc-1", Component: "counter", Snapshot: m.Snapshot})
	var mountAck live.Envelope
	_ = ws.ReadJSON(&mountAck)

	const totalIncrements = 25
	var wg sync.WaitGroup
	for i := 0; i < totalIncrements; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_ = ws.WriteJSON(live.Envelope{
				Version:  2,
				Type:     "action",
				ID:       "conc-1",
				Action:   "Increment",
				ActionID: fmt.Sprintf("inc-%d", idx),
			})
		}(i)
	}
	wg.Wait()

	acks := 0
	finalHTML := ""
	ws.SetTimeouts(2*time.Second, 2*time.Second)
	for acks < totalIncrements {
		var env live.Envelope
		if err := ws.ReadJSON(&env); err != nil {
			t.Fatalf("read concurrent env: %v", err)
		}
		if env.Type == "patch" {
			finalHTML = env.HTML
		}
		if env.Type == "ack" {
			acks++
		}
	}
	if !strings.Contains(finalHTML, fmt.Sprintf("Count=%d", totalIncrements)) {
		t.Fatalf("expected deterministic serialized final Count=%d, got %s", totalIncrements, finalHTML)
	}
}

// --- 6. Native Go Fuzzing Targets (Malformed Snapshots & Untrusted Wire Frames) ---

func FuzzSnapshotCodecOpen(f *testing.F) {
	codec := &live.SnapshotCodec{
		Secret:      testSecret,
		Encrypt:     true,
		BindSession: true,
		BindUser:    true,
	}
	p := live.Principal{SessionID: "s1", UserID: "u1", TenantID: "t1"}
	valid, _ := codec.Seal(live.SnapshotPayload{
		ID:       "c1",
		Name:     "counter",
		Revision: 1,
		State:    map[string]any{"count": 42},
	}, p)

	f.Add(valid)
	f.Add("")
	f.Add("not-a-valid-token")
	f.Add("eyJ2IjoxfQ.deadbeef")
	f.Add(strings.Repeat("A", 4096) + "." + strings.Repeat("f", 64))

	f.Fuzz(func(t *testing.T, input string) {
		// Must never panic on arbitrary untrusted snapshot tokens
		_, _ = codec.Open(input, p)
	})
}

func FuzzHTTPActionMalformedPayloads(f *testing.F) {
	f.Add([]byte(`{}`))
	f.Add([]byte(`{"v":2,"type":"action","id":"x","action":"$set","params":{"field":"count","value":"999999999999999999999"}}`))
	f.Add([]byte(`not json at all`))
	f.Add([]byte(`[{"nested":true}]`))

	eng := live.MustNewEngine(live.Config{
		Secret:          testSecret,
		RequireCSRF:     boolPtr(false),
		RateLimitPerSec: 100000,
		RateLimitBurst:  100000,
	})
	eng.Register("counter", func() live.Component { return &testCounter{} })

	f.Fuzz(func(t *testing.T, body []byte) {
		req := httptest.NewRequest(http.MethodPost, "/_live/action", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		eng.ServeHTTP(rec, req)
		if rec.Code == 0 {
			t.Fatalf("unexpected zero status code")
		}
	})
}

// Ensure url package used for query tests if needed
var _ = url.Values{}

func boolPtr(v bool) *bool { return &v }
