package live_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/live"
)

type memoryActionRecordStore struct {
	mu      sync.Mutex
	records map[string]live.ActionOutcome
}

func newMemoryActionRecordStore() *memoryActionRecordStore {
	return &memoryActionRecordStore{
		records: make(map[string]live.ActionOutcome),
	}
}

func (s *memoryActionRecordStore) LookupActionOutcome(_ context.Context, scopeKey, actionID string) (*live.ActionOutcome, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.records[scopeKey+"|"+actionID]
	if !ok {
		return nil, false, nil
	}
	cp := rec
	return &cp, true, nil
}

func (s *memoryActionRecordStore) SaveActionOutcome(_ context.Context, scopeKey string, outcome live.ActionOutcome, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.records[scopeKey+"|"+outcome.ActionID] = outcome
	return nil
}

type memoryStateStore struct {
	mu    sync.Mutex
	items map[string]live.SnapshotPayload
}

func newMemoryStateStore() *memoryStateStore {
	return &memoryStateStore{items: make(map[string]live.SnapshotPayload)}
}

func (s *memoryStateStore) Save(_ context.Context, id string, payload live.SnapshotPayload, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items[id] = payload
	return nil
}

func (s *memoryStateStore) Load(_ context.Context, id string) (live.SnapshotPayload, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.items[id]
	return v, ok, nil
}

func (s *memoryStateStore) Delete(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.items, id)
	return nil
}

type upgrade3CounterComponent struct {
	live.ComponentBase
	Count       int    `live:"count"`
	Label       string `live:"label"`
	RoomName    string `live:"room"`
	mutations   *atomic.Int64
	unmountHits *atomic.Int64
}

func (c *upgrade3CounterComponent) Name() string { return "u3-counter" }

func (c *upgrade3CounterComponent) Mount(_ context.Context, p live.Params) error {
	if c.Label == "" {
		c.Label = p.String("label")
		if c.Label == "" {
			c.Label = "initial"
		}
	}
	if c.RoomName == "" {
		c.RoomName = p.String("room")
	}
	return nil
}

func (c *upgrade3CounterComponent) Rooms() []string {
	if c.RoomName == "" {
		return nil
	}
	return []string{c.RoomName}
}

func (c *upgrade3CounterComponent) Unmount(_ context.Context) {
	if c.unmountHits != nil {
		c.unmountHits.Add(1)
	}
}

func (c *upgrade3CounterComponent) AuthorizeAction(ctx context.Context, action string, _ map[string]any) error {
	if action == "AdminReset" {
		p, _ := live.PrincipalFromContext(ctx)
		hasAdmin := false
		for _, r := range p.Roles {
			if r == "admin" {
				hasAdmin = true
				break
			}
		}
		if !hasAdmin {
			return fmt.Errorf("admin role required")
		}
	}
	return nil
}

func (c *upgrade3CounterComponent) Increment(_ context.Context, p live.Params) error {
	delta := p.Int("delta", 1)
	c.Count += delta
	if lbl := p.String("label"); lbl != "" {
		c.Label = lbl
	}
	if c.mutations != nil {
		c.mutations.Add(1)
	}
	return nil
}

func (c *upgrade3CounterComponent) AdminReset(_ context.Context, _ live.Params) error {
	c.Count = 0
	c.Label = "reset"
	if c.mutations != nil {
		c.mutations.Add(1)
	}
	return nil
}

func (c *upgrade3CounterComponent) Render(_ context.Context) (live.HTML, error) {
	return live.HTML(fmt.Sprintf(
		`<div data-u3-count="%d" data-u3-label="%s"><span class="val">%d</span><span class="lbl">%s</span></div>`,
		c.Count,
		live.Escape(c.Label),
		c.Count,
		live.Escape(c.Label),
	)), nil
}

func upgrade3TestEngine(t *testing.T, modify func(*live.Config)) (*live.Engine, *atomic.Int64, *atomic.Int64) {
	t.Helper()
	var mutations atomic.Int64
	var unmounts atomic.Int64
	cfg := live.Config{
		Secret:            []byte("upgrade3-hardening-secret-key-32b!"),
		EncryptSnapshots:  true,
		HeartbeatInterval: 35 * time.Millisecond,
		PrincipalExtractor: func(r *http.Request) live.Principal {
			sid := strings.TrimSpace(r.Header.Get("X-Test-Session"))
			uid := strings.TrimSpace(r.Header.Get("X-Test-User"))
			role := strings.TrimSpace(r.Header.Get("X-Test-Role"))
			if sid == "" && uid == "" {
				return live.Principal{}
			}
			var roles []string
			if role != "" {
				roles = []string{role}
			}
			return live.Principal{
				SessionID: sid,
				UserID:    uid,
				TenantID:  "tenant-u3",
				Roles:     roles,
			}
		},
		RoomAuthorizer: func(_ context.Context, p live.Principal, room string) error {
			if strings.HasPrefix(room, "public:") || (strings.HasPrefix(room, "team:") && p.UserID != "") {
				return nil
			}
			return live.ErrUnauthorizedRoom
		},
	}
	if modify != nil {
		modify(&cfg)
	}
	eng := live.MustNewEngine(cfg)
	eng.Register("u3-counter", func() live.Component {
		return &upgrade3CounterComponent{
			mutations:   &mutations,
			unmountHits: &unmounts,
		}
	})
	t.Cleanup(func() {
		_ = eng.Shutdown(context.Background())
	})
	return eng, &mutations, &unmounts
}

func mountU3ForSession(t *testing.T, eng *live.Engine, sid, uid, compID string, params live.Params) live.MountResult {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "http://example.test/", nil)
	req.Header.Set("X-Test-Session", sid)
	req.Header.Set("X-Test-User", uid)
	rec := httptest.NewRecorder()
	res, err := eng.Mount(req.Context(), rec, req, "u3-counter", compID, params)
	if err != nil {
		t.Fatalf("Mount(%s): %v", compID, err)
	}
	return res
}

// (a) Disconnect after server commit (with ActionRecordStore) before client receives ACK,
// followed by reconnect + retry of the same ActionID -> zero duplicate mutation,
// deterministic duplicate_ignored ACK with committed Revision and HTML.
func TestUpgrade3DisconnectAfterCommitReconnectRetryIdempotency(t *testing.T) {
	actionStore := newMemoryActionRecordStore()
	stateStore := newMemoryStateStore()
	var dropOnce atomic.Bool
	dropOnce.Store(true)

	eng, mutations, _ := upgrade3TestEngine(t, func(cfg *live.Config) {
		cfg.ActionStore = actionStore
		cfg.StateStore = stateStore
		cfg.AfterActionCommit = func(_ context.Context, env live.Envelope, _ live.ActionOutcome) bool {
			if env.ActionID == "act-drop-after-commit-1" && dropOnce.CompareAndSwap(true, false) {
				return false // drop socket after durable commit, before sending patch/ack
			}
			return true
		}
	})

	srv := httptest.NewServer(eng)
	defer srv.Close()

	mounted := mountU3ForSession(t, eng, "sess-u3-a", "alice", "comp-u3-a", live.Params{"label": "v1"})
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/_live"
	hdr := http.Header{
		"Origin":         []string{srv.URL},
		"X-Test-Session": []string{"sess-u3-a"},
		"X-Test-User":    []string{"alice"},
	}

	ws1, err := live.DialWebSocketWithOptions(wsURL, live.DialWebSocketOptions{Headers: hdr, ReadTimeout: 2 * time.Second})
	if err != nil {
		t.Fatalf("DialWebSocket ws1: %v", err)
	}
	defer ws1.Close()

	if err := ws1.WriteJSON(live.Envelope{
		Version:   live.ProtocolVersion,
		Type:      "mount",
		ID:        mounted.ID,
		Component: mounted.Name,
		Snapshot:  mounted.Snapshot,
	}); err != nil {
		t.Fatalf("ws1 mount: %v", err)
	}
	var mountAck live.Envelope
	if err := ws1.ReadJSON(&mountAck); err != nil || mountAck.Status != "mounted" {
		t.Fatalf("expected mounted ack, got %+v (err=%v)", mountAck, err)
	}

	// Send mutation that commits on server, then drops connection before ACK is delivered
	if err := ws1.WriteJSON(live.Envelope{
		Version:  live.ProtocolVersion,
		Type:     "action",
		ID:       mounted.ID,
		Action:   "Increment",
		ActionID: "act-drop-after-commit-1",
		Revision: 1,
		Params:   map[string]any{"delta": 5, "label": "committed-once"},
	}); err != nil {
		t.Fatalf("ws1 WriteJSON action: %v", err)
	}
	var droppedEnv live.Envelope
	if err := ws1.ReadJSON(&droppedEnv); err == nil {
		t.Fatalf("expected connection drop before ACK, but received frame: %+v", droppedEnv)
	}
	if got := mutations.Load(); got != 1 {
		t.Fatalf("expected exactly 1 domain mutation on commit, got %d", got)
	}

	// Reconnect on a new socket with the client's pre-commit v1 snapshot and retry the exact same ActionID
	ws2, err := live.DialWebSocketWithOptions(wsURL, live.DialWebSocketOptions{Headers: hdr, ReadTimeout: 2 * time.Second})
	if err != nil {
		t.Fatalf("DialWebSocket ws2: %v", err)
	}
	defer ws2.Close()

	if err := ws2.WriteJSON(live.Envelope{
		Version:   live.ProtocolVersion,
		Type:      "action",
		ID:        mounted.ID,
		Component: mounted.Name,
		Action:    "Increment",
		ActionID:  "act-drop-after-commit-1",
		Revision:  1,
		Snapshot:  mounted.Snapshot,
		Params:    map[string]any{"delta": 5, "label": "committed-once"},
	}); err != nil {
		t.Fatalf("ws2 retry action: %v", err)
	}

	var retryAck live.Envelope
	if err := ws2.ReadJSON(&retryAck); err != nil {
		t.Fatalf("ws2 ReadJSON retryAck: %v", err)
	}
	if retryAck.Type != "ack" || retryAck.Status != "duplicate_ignored" {
		t.Fatalf("expected duplicate_ignored ack on reconnect retry, got %+v", retryAck)
	}
	if retryAck.Revision != 2 {
		t.Fatalf("expected committed Revision=2 on duplicate_ignored ack, got %d", retryAck.Revision)
	}
	if !strings.Contains(retryAck.HTML, `data-u3-count="5"`) || !strings.Contains(retryAck.HTML, "committed-once") {
		t.Fatalf("expected committed HTML with count=5 and label=committed-once, got %s", retryAck.HTML)
	}
	if retryAck.Snapshot == "" {
		t.Fatalf("expected committed Snapshot on duplicate_ignored ack")
	}
	if got := mutations.Load(); got != 1 {
		t.Fatalf("expected zero duplicate mutation on retry (total=1), got %d", got)
	}
}

// (b) HTTP action Revision conflict detection matching WebSocket conflict behavior.
func TestUpgrade3HTTPStatelessActionConflictParityWithWebSocket(t *testing.T) {
	stateStore := newMemoryStateStore()
	eng, mutations, _ := upgrade3TestEngine(t, func(cfg *live.Config) {
		cfg.StateStore = stateStore
	})
	srv := httptest.NewServer(eng)
	defer srv.Close()

	// 1. Verify WebSocket conflict behavior first (component without custom ConflictResolver defaults to ErrRevisionConflict + resync patch)
	wsMount := mountU3ForSession(t, eng, "sess-u3-ws-conf", "alice", "comp-ws-conf", live.Params{"label": "v1"})
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/_live"
	hdr := http.Header{
		"Origin":         []string{srv.URL},
		"X-Test-Session": []string{"sess-u3-ws-conf"},
		"X-Test-User":    []string{"alice"},
	}
	ws, err := live.DialWebSocketWithOptions(wsURL, live.DialWebSocketOptions{Headers: hdr, ReadTimeout: 2 * time.Second})
	if err != nil {
		t.Fatalf("DialWebSocket: %v", err)
	}
	defer ws.Close()
	_ = ws.WriteJSON(live.Envelope{Version: 2, Type: "mount", ID: wsMount.ID, Component: wsMount.Name, Snapshot: wsMount.Snapshot})
	var mAck live.Envelope
	_ = ws.ReadJSON(&mAck)

	// Advance WS component from rev 1 -> rev 2
	_ = ws.WriteJSON(live.Envelope{
		Version:  2,
		Type:     "action",
		ID:       wsMount.ID,
		Action:   "Increment",
		ActionID: "ws-conf-step-1",
		Revision: 1,
		Params:   map[string]any{"delta": 10, "label": "authoritative-v2"},
	})
	var wsPatch1, wsAck1 live.Envelope
	_ = ws.ReadJSON(&wsPatch1)
	_ = ws.ReadJSON(&wsAck1)
	if wsAck1.Status != "ok" || wsAck1.Revision != 2 {
		t.Fatalf("expected WS rev 2 ok, got %+v", wsAck1)
	}

	// Send stale Revision=1 over WebSocket -> must get resync patch + revision_conflict ack
	_ = ws.WriteJSON(live.Envelope{
		Version:  2,
		Type:     "action",
		ID:       wsMount.ID,
		Action:   "Increment",
		ActionID: "ws-conf-stale",
		Revision: 1,
		Params:   map[string]any{"delta": 99, "label": "stale-overwrite"},
	})
	var wsResyncPatch, wsConflictAck live.Envelope
	_ = ws.ReadJSON(&wsResyncPatch)
	_ = ws.ReadJSON(&wsConflictAck)
	if wsConflictAck.Status != "error" || wsConflictAck.ErrorCode != "revision_conflict" {
		t.Fatalf("expected WS revision_conflict error ack, got %+v", wsConflictAck)
	}
	if wsResyncPatch.Type != "patch" || !strings.Contains(wsResyncPatch.HTML, "authoritative-v2") {
		t.Fatalf("expected WS resync patch with authoritative-v2, got %+v", wsResyncPatch)
	}

	// 2. Verify HTTP POST /_live/action produces the exact same structured [patch, ack] conflict + authoritative resync!
	httpMount := mountU3ForSession(t, eng, "sess-u3-http-conf", "alice", "comp-http-conf", live.Params{"label": "v1"})

	postHTTPAction := func(env live.Envelope) []live.Envelope {
		t.Helper()
		env.Version = live.ProtocolVersion
		env.Type = "action"
		env.CSRF = httpMount.CSRF
		body, _ := json.Marshal(env)
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/_live/action", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", srv.URL)
		req.Header.Set("X-Test-Session", "sess-u3-http-conf")
		req.Header.Set("X-Test-User", "alice")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("HTTP POST /_live/action: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected status 200, got %d", resp.StatusCode)
		}
		var out []live.Envelope
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode HTTP action envelopes: %v", err)
		}
		return out
	}

	// Advance HTTP component from rev 1 -> rev 2
	step1Envs := postHTTPAction(live.Envelope{
		ID:        httpMount.ID,
		Component: httpMount.Name,
		Action:    "Increment",
		ActionID:  "http-conf-step-1",
		Revision:  1,
		Snapshot:  httpMount.Snapshot,
		Params:    map[string]any{"delta": 10, "label": "http-authoritative-v2"},
	})
	if len(step1Envs) != 2 || step1Envs[1].Status != "ok" || step1Envs[1].Revision != 2 {
		t.Fatalf("expected HTTP rev 2 ok, got %+v", step1Envs)
	}

	mutBeforeConflict := mutations.Load()

	// Submit stale Revision=1 (both with v2 snapshot AND with stale v1 snapshot against StateStore!)
	for _, tc := range []struct {
		name string
		snap string
		act  string
	}{
		{name: "stale-rev-with-v2-snapshot", snap: step1Envs[1].Snapshot, act: "http-conf-stale-a"},
		{name: "stale-rev-with-v1-snapshot-vs-statestore", snap: httpMount.Snapshot, act: "http-conf-stale-b"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conflictEnvs := postHTTPAction(live.Envelope{
				ID:        httpMount.ID,
				Component: httpMount.Name,
				Action:    "Increment",
				ActionID:  tc.act,
				Revision:  1,
				Snapshot:  tc.snap,
				Params:    map[string]any{"delta": 99, "label": "stale-http-overwrite"},
			})
			if len(conflictEnvs) != 2 {
				t.Fatalf("expected [patch, ack] conflict parity response, got %+v", conflictEnvs)
			}
			resyncPatch, conflictAck := conflictEnvs[0], conflictEnvs[1]
			if resyncPatch.Type != "patch" || resyncPatch.Revision != 2 {
				t.Fatalf("expected resync patch at revision 2, got %+v", resyncPatch)
			}
			if !strings.Contains(resyncPatch.HTML, `data-u3-count="10"`) || !strings.Contains(resyncPatch.HTML, "http-authoritative-v2") {
				t.Fatalf("expected authoritative HTML resync in patch, got %s", resyncPatch.HTML)
			}
			if conflictAck.Type != "ack" || conflictAck.Status != "error" || conflictAck.ErrorCode != "revision_conflict" {
				t.Fatalf("expected ack errorCode=revision_conflict matching WS, got %+v", conflictAck)
			}
			if conflictAck.Revision != 2 || conflictAck.Snapshot == "" {
				t.Fatalf("expected authoritative revision=2 and snapshot on conflict ack, got %+v", conflictAck)
			}
		})
	}
	if mutations.Load() != mutBeforeConflict {
		t.Fatalf("expected stale HTTP conflicting actions not to mutate state")
	}
}

// (c) POST /_live/outbox executing queued items with deduplication, authorization, conflict reporting,
// and replay safety across disconnect-after-commit-before-ACK.
func TestUpgrade3HTTPOutboxExecutionDedupConflictAndPostCommitReplay(t *testing.T) {
	actionStore := newMemoryActionRecordStore()
	stateStore := newMemoryStateStore()
	var dropOutboxCommitOnce atomic.Bool

	eng, mutations, _ := upgrade3TestEngine(t, func(cfg *live.Config) {
		cfg.ActionStore = actionStore
		cfg.StateStore = stateStore
		cfg.AfterActionCommit = func(_ context.Context, env live.Envelope, _ live.ActionOutcome) bool {
			if env.ActionID == "outbox-drop-1" && dropOutboxCommitOnce.CompareAndSwap(true, false) {
				return false
			}
			return true
		}
	})
	srv := httptest.NewServer(eng)
	defer srv.Close()

	mounted := mountU3ForSession(t, eng, "sess-u3-outbox", "alice", "comp-u3-outbox", live.Params{"label": "start"})

	type outboxResp struct {
		OK       bool                    `json:"ok"`
		Received int                     `json:"received"`
		Results  []live.OutboxItemResult `json:"results"`
	}

	postOutbox := func(items []live.OutboxItem) (*outboxResp, error) {
		payload, _ := json.Marshal(map[string]any{
			"csrf":  mounted.CSRF,
			"items": items,
		})
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/_live/outbox", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", srv.URL)
		req.Header.Set("X-CSRF-Token", mounted.CSRF)
		req.Header.Set("X-Test-Session", "sess-u3-outbox")
		req.Header.Set("X-Test-User", "alice")
		req.Header.Set("X-Test-Role", "editor")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("unexpected HTTP status %d", resp.StatusCode)
		}
		var parsed outboxResp
		if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
			return nil, err
		}
		return &parsed, nil
	}

	// 1. Simulate disconnect-after-commit-before-ACK on POST /_live/outbox, then replay batch!
	dropOutboxCommitOnce.Store(true)
	_, err := postOutbox([]live.OutboxItem{{
		ActionID:     "outbox-drop-1",
		ComponentID:  mounted.ID,
		Component:    mounted.Name,
		Action:       "Increment",
		BaseRevision: 1,
		Snapshot:     mounted.Snapshot,
		Params:       map[string]any{"delta": 3, "label": "after-drop"},
	}})
	if err == nil {
		t.Fatalf("expected POST /_live/outbox connection drop before ACK when AfterActionCommit returns false")
	}
	if mutations.Load() != 1 {
		t.Fatalf("expected 1 committed mutation before HTTP outbox disconnect, got %d", mutations.Load())
	}

	// 2. Replay batch containing:
	//    [0] "outbox-drop-1" (already committed before disconnect -> duplicate_ignored with rev=2, html, snapshot)
	//    [1] "outbox-ok-2"   (advances rev 2 -> rev 3, status="ok")
	//    [2] "outbox-ok-2"   (duplicate within same batch -> status="duplicate_ignored")
	//    [3] "outbox-stale"  (stale BaseRevision=1 against rev 3 -> status="error", errorCode="revision_conflict", rev=3, html, snapshot)
	//    [4] "outbox-unauth" (AdminReset without admin role -> status="error", errorCode="unauthorized_action")
	res, err := postOutbox([]live.OutboxItem{
		{
			ActionID:     "outbox-drop-1",
			ComponentID:  mounted.ID,
			Component:    mounted.Name,
			Action:       "Increment",
			BaseRevision: 1,
			Snapshot:     mounted.Snapshot,
			Params:       map[string]any{"delta": 3, "label": "after-drop"},
		},
		{
			ActionID:     "outbox-ok-2",
			ComponentID:  mounted.ID,
			Component:    mounted.Name,
			Action:       "Increment",
			BaseRevision: 2,
			Params:       map[string]any{"delta": 4, "label": "step-two"},
		},
		{
			ActionID:    "outbox-ok-2",
			ComponentID: mounted.ID,
			Component:   mounted.Name,
			Action:      "Increment",
			Params:      map[string]any{"delta": 4, "label": "step-two"},
		},
		{
			ActionID:     "outbox-stale",
			ComponentID:  mounted.ID,
			Component:    mounted.Name,
			Action:       "Increment",
			BaseRevision: 1,
			Params:       map[string]any{"delta": 100, "label": "stale"},
		},
		{
			ActionID:     "outbox-unauth",
			ComponentID:  mounted.ID,
			Component:    mounted.Name,
			Action:       "AdminReset",
			BaseRevision: 3,
		},
	})
	if err != nil {
		t.Fatalf("postOutbox replay: %v", err)
	}
	if !res.OK || res.Received != 5 || len(res.Results) != 5 {
		t.Fatalf("expected 5 per-item outbox results, got %+v", res)
	}

	if r0 := res.Results[0]; r0.ActionID != "outbox-drop-1" || r0.Status != "duplicate_ignored" || r0.Revision != 2 || !strings.Contains(r0.HTML, `data-u3-count="3"`) || r0.Snapshot == "" {
		t.Fatalf("unexpected item[0] post-commit duplicate_ignored result: %+v", r0)
	}
	if r1 := res.Results[1]; r1.ActionID != "outbox-ok-2" || r1.Status != "ok" || r1.Revision != 3 || !strings.Contains(r1.HTML, `data-u3-count="7"`) || r1.Snapshot == "" {
		t.Fatalf("unexpected item[1] ok result: %+v", r1)
	}
	if r2 := res.Results[2]; r2.ActionID != "outbox-ok-2" || r2.Status != "duplicate_ignored" || r2.Revision != 3 {
		t.Fatalf("unexpected item[2] in-batch duplicate_ignored result: %+v", r2)
	}
	if r3 := res.Results[3]; r3.ActionID != "outbox-stale" || r3.Status != "error" || r3.ErrorCode != "revision_conflict" || r3.Revision != 3 || !strings.Contains(r3.HTML, `data-u3-count="7"`) || r3.Snapshot == "" {
		t.Fatalf("unexpected item[3] revision_conflict result: %+v", r3)
	}
	if r4 := res.Results[4]; r4.ActionID != "outbox-unauth" || r4.Status != "error" || r4.ErrorCode != "forbidden_action" {
		t.Fatalf("unexpected item[4] forbidden_action result: %+v", r4)
	}
	if mutations.Load() != 2 {
		t.Fatalf("expected total domain mutations == 2 (outbox-drop-1 + outbox-ok-2), got %d", mutations.Load())
	}
}

// (d) Open SSE + WebSocket session revocation recheck (SessionValidator expiry & RevokeSession) + SSE origin check.
func TestUpgrade3OpenSSEAndWebSocketSessionRevocationAndOriginCheck(t *testing.T) {
	var expiredSessions sync.Map

	eng, _, _ := upgrade3TestEngine(t, func(cfg *live.Config) {
		cfg.HeartbeatInterval = 25 * time.Millisecond
		cfg.AllowedOrigins = []string{"http://allowed.example"}
		cfg.SessionValidator = func(_ context.Context, p live.Principal) error {
			if _, expired := expiredSessions.Load(p.SessionID); expired {
				return live.ErrSessionExpired
			}
			return nil
		}
	})
	srv := httptest.NewServer(eng)
	defer srv.Close()

	// 1. Cross-origin SSE must be rejected with 403 Forbidden
	badOriginReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/_live/sse", nil)
	badOriginReq.Header.Set("Origin", "https://evil.example")
	badOriginReq.Header.Set("X-Test-Session", "sess-evil")
	badOriginReq.Header.Set("X-Test-User", "mallory")
	badResp, err := http.DefaultClient.Do(badOriginReq)
	if err != nil {
		t.Fatalf("SSE cross-origin request: %v", err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on cross-origin SSE connect, got %d", badResp.StatusCode)
	}

	// 2. Initial SSE connect with already-expired session must be rejected with 401 Unauthorized
	expiredSessions.Store("sess-initial-expired", true)
	expReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/_live/sse", nil)
	expReq.Header.Set("Origin", "http://allowed.example")
	expReq.Header.Set("X-Test-Session", "sess-initial-expired")
	expReq.Header.Set("X-Test-User", "alice")
	expResp, err := http.DefaultClient.Do(expReq)
	if err != nil {
		t.Fatalf("SSE expired initial connect: %v", err)
	}
	expResp.Body.Close()
	if expResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on expired initial SSE connect, got %d", expResp.StatusCode)
	}

	readSSEUntilClosed := func(resp *http.Response) string {
		done := make(chan string, 1)
		go func() {
			defer resp.Body.Close()
			var buf strings.Builder
			sc := bufio.NewScanner(resp.Body)
			for sc.Scan() {
				buf.WriteString(sc.Text())
				buf.WriteByte('\n')
			}
			done <- buf.String()
		}()
		select {
		case out := <-done:
			return out
		case <-time.After(2 * time.Second):
			_ = resp.Body.Close()
			t.Fatalf("timed out waiting for SSE stream to close after revocation")
			return ""
		}
	}

	// 3. Open SSE stream + SessionValidator expiry detected on heartbeat ticker loop -> event: session_expired & clean close
	sseReq1, _ := http.NewRequest(http.MethodGet, srv.URL+"/_live/sse", nil)
	sseReq1.Header.Set("Origin", "http://allowed.example")
	sseReq1.Header.Set("X-Test-Session", "sess-sse-tick-expire")
	sseReq1.Header.Set("X-Test-User", "alice")
	sseResp1, err := http.DefaultClient.Do(sseReq1)
	if err != nil || sseResp1.StatusCode != http.StatusOK {
		t.Fatalf("open SSE stream 1 failed: status=%v err=%v", sseResp1.StatusCode, err)
	}
	time.Sleep(15 * time.Millisecond)
	expiredSessions.Store("sess-sse-tick-expire", true)
	stream1Body := readSSEUntilClosed(sseResp1)
	if !strings.Contains(stream1Body, "event: session_expired") || !strings.Contains(stream1Body, `"session_expired"`) {
		t.Fatalf("expected open SSE stream to emit event: session_expired on SessionValidator expiry, got:\n%s", stream1Body)
	}

	// 4. Open SSE + Open WebSocket sharing session "sess-dual-revoke" -> RevokeSession closes both with session_expired
	sseReq2, _ := http.NewRequest(http.MethodGet, srv.URL+"/_live/sse", nil)
	sseReq2.Header.Set("Origin", "http://allowed.example")
	sseReq2.Header.Set("X-Test-Session", "sess-dual-revoke")
	sseReq2.Header.Set("X-Test-User", "bob")
	sseResp2, err := http.DefaultClient.Do(sseReq2)
	if err != nil || sseResp2.StatusCode != http.StatusOK {
		t.Fatalf("open SSE stream 2 failed: status=%v err=%v", sseResp2.StatusCode, err)
	}

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/_live"
	ws, err := live.DialWebSocketWithOptions(wsURL, live.DialWebSocketOptions{
		Headers: http.Header{
			"Origin":         []string{"http://allowed.example"},
			"X-Test-Session": []string{"sess-dual-revoke"},
			"X-Test-User":    []string{"bob"},
		},
		ReadTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("DialWebSocket sess-dual-revoke: %v", err)
	}
	defer ws.Close()

	// Also verify WebSocket SessionValidator expiry on open socket heartbeat
	wsTick, err := live.DialWebSocketWithOptions(wsURL, live.DialWebSocketOptions{
		Headers: http.Header{
			"Origin":         []string{"http://allowed.example"},
			"X-Test-Session": []string{"sess-ws-tick-expire"},
			"X-Test-User":    []string{"carol"},
		},
		ReadTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("DialWebSocket sess-ws-tick-expire: %v", err)
	}
	defer wsTick.Close()
	expiredSessions.Store("sess-ws-tick-expire", true)
	var wsTickEnv live.Envelope
	if err := wsTick.ReadJSON(&wsTickEnv); err != nil || wsTickEnv.Event != "session_expired" {
		t.Fatalf("expected open WS heartbeat to emit session_expired on SessionValidator expiry, got %+v (err=%v)", wsTickEnv, err)
	}

	closedCount := eng.RevokeSession("sess-dual-revoke")
	if closedCount != 2 {
		t.Fatalf("expected RevokeSession to target both SSE and WS connections (2), got %d", closedCount)
	}
	stream2Body := readSSEUntilClosed(sseResp2)
	if !strings.Contains(stream2Body, "event: session_expired") {
		t.Fatalf("expected RevokeSession to emit event: session_expired on SSE stream, got:\n%s", stream2Body)
	}
	var wsRevEnv live.Envelope
	if err := ws.ReadJSON(&wsRevEnv); err != nil || wsRevEnv.Event != "session_expired" {
		t.Fatalf("expected RevokeSession to emit session_expired on WS stream, got %+v (err=%v)", wsRevEnv, err)
	}
}

// (e) "unmount" frame cleaning up component instance & subscriptions while sibling components stay active,
// plus client JS RawGoLive.unmountSubtree(containerEl) and detached scan cleanup.
func TestUpgrade3ComponentUnmountLifecycleAndSiblingIsolation(t *testing.T) {
	eng, _, unmounts := upgrade3TestEngine(t, nil)
	srv := httptest.NewServer(eng)
	defer srv.Close()

	compA := mountU3ForSession(t, eng, "sess-unmount", "alice", "comp-alpha", live.Params{"label": "alpha", "room": "team:alpha"})
	compB := mountU3ForSession(t, eng, "sess-unmount", "alice", "comp-beta", live.Params{"label": "beta", "room": "team:beta"})

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/_live"
	ws, err := live.DialWebSocketWithOptions(wsURL, live.DialWebSocketOptions{
		Headers: http.Header{
			"Origin":         []string{srv.URL},
			"X-Test-Session": []string{"sess-unmount"},
			"X-Test-User":    []string{"alice"},
		},
		ReadTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("DialWebSocket: %v", err)
	}
	defer ws.Close()

	for _, m := range []live.MountResult{compA, compB} {
		_ = ws.WriteJSON(live.Envelope{Version: 2, Type: "mount", ID: m.ID, Component: m.Name, Snapshot: m.Snapshot})
		var ack live.Envelope
		if err := ws.ReadJSON(&ack); err != nil || ack.Status != "mounted" {
			t.Fatalf("mount %s failed: %+v (%v)", m.ID, ack, err)
		}
	}
	if active := eng.Stats().ActiveComponents; active != 2 {
		t.Fatalf("expected 2 active components before unmount, got %d", active)
	}

	// Unmount comp-alpha only
	if err := ws.WriteJSON(live.Envelope{
		Version:  live.ProtocolVersion,
		Type:     "unmount",
		ID:       compA.ID,
		ActionID: "unmount-alpha-1",
	}); err != nil {
		t.Fatalf("WriteJSON unmount: %v", err)
	}
	var unmountAck live.Envelope
	if err := ws.ReadJSON(&unmountAck); err != nil || unmountAck.Status != "unmounted" || unmountAck.ID != compA.ID {
		t.Fatalf("expected unmounted ack for comp-alpha, got %+v (err=%v)", unmountAck, err)
	}
	if unmounts.Load() != 1 {
		t.Fatalf("expected Unmount() hook to run once for comp-alpha, got %d", unmounts.Load())
	}
	if active := eng.Stats().ActiveComponents; active != 1 {
		t.Fatalf("expected 1 active component remaining, got %d", active)
	}

	// Room "team:alpha" must no longer deliver broadcasts to this socket, whereas "team:beta" MUST still deliver!
	if n := eng.BroadcastRoom(context.Background(), "team:alpha", "alpha_ping", map[string]any{"msg": "gone"}); n != 0 {
		t.Fatalf("expected 0 recipients in unmounted room team:alpha, got %d", n)
	}
	if n := eng.BroadcastRoom(context.Background(), "team:beta", "beta_ping", map[string]any{"msg": "still-here"}); n != 1 {
		t.Fatalf("expected 1 recipient in active sibling room team:beta, got %d", n)
	}
	var roomEnv live.Envelope
	if err := ws.ReadJSON(&roomEnv); err != nil || roomEnv.Event != "beta_ping" {
		t.Fatalf("expected beta_ping broadcast on sibling component room, got %+v (err=%v)", roomEnv, err)
	}

	// Actions on unmounted comp-alpha return not_mounted, while sibling comp-beta continues mutating cleanly!
	_ = ws.WriteJSON(live.Envelope{Version: 2, Type: "action", ID: compA.ID, Action: "Increment", ActionID: "act-alpha-after-unmount"})
	var alphaErrAck live.Envelope
	_ = ws.ReadJSON(&alphaErrAck)
	if alphaErrAck.Status != "error" || alphaErrAck.ErrorCode != "not_mounted" {
		t.Fatalf("expected not_mounted error for unmounted comp-alpha, got %+v", alphaErrAck)
	}

	_ = ws.WriteJSON(live.Envelope{Version: 2, Type: "action", ID: compB.ID, Action: "Increment", ActionID: "act-beta-alive", Revision: 1, Params: map[string]any{"delta": 7}})
	var betaPatch, betaAck live.Envelope
	_ = ws.ReadJSON(&betaPatch)
	_ = ws.ReadJSON(&betaAck)
	if betaAck.Status != "ok" || betaAck.Revision != 2 || !strings.Contains(betaPatch.HTML, `data-u3-count="7"`) {
		t.Fatalf("expected sibling comp-beta to stay active and advance to rev 2, got patch=%+v ack=%+v", betaPatch, betaAck)
	}

	// Verify browser client JS contract (RawGoLive.unmountSubtree + scan() detached cleanup) in Node if available
	if nodeBin, err := exec.LookPath("node"); err == nil {
		clientResp, gErr := http.Get(srv.URL + "/_live/client.js")
		if gErr != nil {
			t.Fatalf("GET /_live/client.js: %v", gErr)
		}
		var jsBuf bytes.Buffer
		_, _ = jsBuf.ReadFrom(clientResp.Body)
		clientResp.Body.Close()

		script := fmt.Sprintf(`
const clientCode = %q;
const sentFrames = [];
const unmountedEvents = [];
let cleanupRan = 0;
let hookDestroyedRan = 0;

class FakeElement {
  constructor(tag, attrs = {}) {
    this.tagName = tag.toUpperCase();
    this.nodeType = 1;
    this.attrs = new Map(Object.entries(attrs));
    this.dataset = {};
    this.children = [];
    this.parentNode = null;
    this.isConnected = true;
    this.attributes = [];
    this.style = {};
    this._syncAttrs();
  }
  _syncAttrs() {
    this.attributes = Array.from(this.attrs.entries()).map(([name, value]) => ({ name, value }));
    this.id = this.attrs.get("id") || "";
  }
  getAttribute(k) { return this.attrs.has(k) ? this.attrs.get(k) : null; }
  setAttribute(k, v) { this.attrs.set(k, String(v)); this._syncAttrs(); }
  removeAttribute(k) { this.attrs.delete(k); this._syncAttrs(); }
  hasAttribute(k) { return this.attrs.has(k); }
  appendChild(ch) { ch.parentNode = this; ch.isConnected = this.isConnected; this.children.push(ch); return ch; }
  removeChild(ch) {
    const i = this.children.indexOf(ch);
    if (i >= 0) this.children.splice(i, 1);
    ch.parentNode = null;
    ch.isConnected = false;
    return ch;
  }
  contains(target) {
    if (target === this) return true;
    return this.children.some((c) => c.contains && c.contains(target));
  }
  matches(sel) {
    if (sel.includes("[data-sdspa-permanent]") && this.hasAttribute("data-sdspa-permanent")) return true;
    if (sel.includes("[data-live-component]") && this.hasAttribute("data-live-component")) return true;
    if (sel.includes("[data-live-id]") && this.hasAttribute("data-live-id")) return true;
    return false;
  }
  closest(sel) {
    let cur = this;
    while (cur) {
      if (cur.matches && cur.matches(sel)) return cur;
      cur = cur.parentNode;
    }
    return null;
  }
  querySelectorAll(sel) {
    const out = [];
    const walk = (node) => {
      for (const ch of node.children || []) {
        if (sel.includes("[data-live-component]") && ch.hasAttribute("data-live-component")) out.push(ch);
        else if (sel.includes("data-live-owner") && ch.hasAttribute("data-live-owner") && sel.includes(ch.getAttribute("data-live-owner"))) out.push(ch);
        walk(ch);
      }
    };
    walk(this);
    return out;
  }
  querySelector(sel) { return this.querySelectorAll(sel)[0] || null; }
  dispatchEvent(ev) {
    if (ev.type === "live:unmounted") unmountedEvents.push(ev.detail.id);
    return true;
  }
}

globalThis.HTMLElement = FakeElement;
globalThis.Element = FakeElement;
globalThis.HTMLButtonElement = class extends FakeElement {};
globalThis.CSS = { escape: (s) => String(s) };
globalThis.CustomEvent = class { constructor(type, init = {}) { this.type = type; this.detail = init.detail; } };

const docEl = new FakeElement("html");
const body = docEl.appendChild(new FakeElement("body"));
const outlet = body.appendChild(new FakeElement("main", { id: "outlet" }));
const comp1 = outlet.appendChild(new FakeElement("div", { "data-live-component": "u3-counter", "data-live-id": "c-swap-1", "data-live-rev": "1", "data-live-hook": "ChartHook" }));
const permWrap = outlet.appendChild(new FakeElement("aside", { "data-sdspa-permanent": "true" }));
const compPerm = permWrap.appendChild(new FakeElement("div", { "data-live-component": "u3-counter", "data-live-id": "c-perm-1", "data-live-rev": "1" }));
const compDetached = body.appendChild(new FakeElement("div", { "data-live-component": "u3-counter", "data-live-id": "c-detach-1", "data-live-rev": "1" }));
const portal = body.appendChild(new FakeElement("div", { "data-live-owner": "c-swap-1" }));

class FakeWS {
  constructor() {
    this.readyState = 1;
    FakeWS.instance = this;
    queueMicrotask(() => { (this.listeners.open || []).forEach((fn) => fn()); });
  }
  addEventListener(type, fn) {
    this.listeners = this.listeners || {};
    (this.listeners[type] = this.listeners[type] || []).push(fn);
  }
  send(raw) { sentFrames.push(JSON.parse(raw)); }
}
FakeWS.OPEN = 1;
globalThis.WebSocket = FakeWS;

globalThis.document = {
  readyState: "complete",
  hidden: false,
  documentElement: docEl,
  body,
  createElement: (t) => new FakeElement(t),
  querySelector: (sel) => {
    if (sel.includes("live-csrf")) return { getAttribute: () => "csrf-tok-1" };
    return docEl.querySelector(sel);
  },
  querySelectorAll: (sel) => docEl.querySelectorAll(sel),
  addEventListener: () => {},
  dispatchEvent: (ev) => {
    if (ev.type === "live:unmounted") unmountedEvents.push(ev.detail.id);
    return true;
  },
  contains: (el) => docEl.contains(el),
};
globalThis.window = {
  location: { protocol: "http:", host: "example.test" },
  addEventListener: () => {},
  matchMedia: () => ({ matches: false }),
};

eval(clientCode);
window.RawGoLive.registerHook("ChartHook", { destroyed() { hookDestroyedRan++; } });

await new Promise((r) => setTimeout(r, 10));
// Register cleanup hook on c-swap-1 and verify unmountSubtree skips [data-sdspa-permanent]
window.RawGoLive.onCleanup("c-swap-1", () => { cleanupRan++; });
// Re-attach hook instance test on a dynamically scanned component
const comp2 = outlet.appendChild(new FakeElement("div", { "data-live-component": "u3-counter", "data-live-id": "c-swap-2", "data-live-rev": "1", "data-live-hook": "ChartHook" }));
window.RawGoLive.scan();

const removed = window.RawGoLive.unmountSubtree(outlet);
if (removed !== 2) throw new Error("expected 2 non-permanent components unmounted, got " + removed);
if (cleanupRan !== 1) throw new Error("expected cleanupRan === 1, got " + cleanupRan);
if (hookDestroyedRan !== 1) throw new Error("expected hookDestroyedRan === 1, got " + hookDestroyedRan);
if (body.contains(portal)) throw new Error("expected teleported portal owned by c-swap-1 to be removed");

// Now detach compDetached and run scan() -> must auto-clean and send unmount
body.removeChild(compDetached);
window.RawGoLive.scan();

const unmountIds = sentFrames.filter((f) => f.type === "unmount").map((f) => f.id);
if (!unmountIds.includes("c-swap-1") || !unmountIds.includes("c-swap-2") || !unmountIds.includes("c-detach-1")) {
  throw new Error("missing unmount frames: " + JSON.stringify(unmountIds));
}
if (unmountIds.includes("c-perm-1")) {
  throw new Error("permanent component c-perm-1 must NOT be unmounted");
}
`, jsBuf.String())

		cmd := exec.Command(nodeBin, "--input-type=module", "-e", script)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("morph_client.go unmountSubtree Node verification failed: %v\n%s", err, string(out))
		}
	}
}

// Verify bounded httpDedup eviction preserves active concurrent scopes instead of wiping all 4,096 scopes.
func TestUpgrade3BoundedHTTPDedupEvictionPreservesActiveScopes(t *testing.T) {
	nowUnix := atomic.Int64{}
	baseTime := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	nowUnix.Store(baseTime.UnixNano())

	eng, _, _ := upgrade3TestEngine(t, func(cfg *live.Config) {
		cfg.IdempotencyWindow = 10 * time.Minute
		cfg.Now = func() time.Time {
			return time.Unix(0, nowUnix.Load())
		}
	})

	ctx := context.Background()
	// Record 2,000 old scopes that will expire, then advance clock past IdempotencyWindow and record active scopes
	for i := 0; i < 2000; i++ {
		p := live.Principal{SessionID: fmt.Sprintf("old-sess-%d", i), UserID: "u"}
		scope := eng.DedupScopeKey(p, "comp-1")
		_ = eng.RecordActionOutcome(ctx, scope, live.ActionOutcome{
			ActionID: "act-1",
			Revision: 2,
		})
	}

	// Advance clock by 12 minutes so old scopes are expired (> 10m), then record active hot scope
	tHot := baseTime.Add(12 * time.Minute)
	nowUnix.Store(tHot.UnixNano())
	hotPrincipal := live.Principal{SessionID: "hot-active-session", UserID: "alice"}
	hotScope := eng.DedupScopeKey(hotPrincipal, "comp-hot")
	_ = eng.RecordActionOutcome(ctx, hotScope, live.ActionOutcome{
		ActionID: "hot-act-42",
		Revision: 9,
		HTML:     "<div>committed</div>",
	})

	// Flood 4,500 additional new scopes to cross the 4,096 cap multiple times while touching hotScope periodically
	for i := 0; i < 4500; i++ {
		nowUnix.Store(tHot.Add(time.Duration(i) * time.Millisecond).UnixNano())
		if i%500 == 0 {
			if _, ok := eng.LookupActionOutcome(ctx, hotScope, "hot-act-42"); !ok {
				t.Fatalf("hot active scope lost deduplication state at iteration %d", i)
			}
		}
		p := live.Principal{SessionID: fmt.Sprintf("burst-sess-%d", i), UserID: "u"}
		scope := eng.DedupScopeKey(p, "comp-1")
		_ = eng.RecordActionOutcome(ctx, scope, live.ActionOutcome{
			ActionID: "burst-act",
			Revision: 2,
		})
	}

	out, ok := eng.LookupActionOutcome(ctx, hotScope, "hot-act-42")
	if !ok || out.Revision != 9 {
		t.Fatalf("expected hot active scope to retain deduplication state across >4096 scope evictions, got ok=%v out=%+v", ok, out)
	}
}
