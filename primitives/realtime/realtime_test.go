package realtime_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/realtime"
)

func TestSSEAuthorizationReplayDisconnectAndSlowClientBounds(t *testing.T) {
	broker := realtime.NewBroker(realtime.Options{
		Authorize: func(r *http.Request, topic string) error {
			token := r.Header.Get("X-Auth-User")
			if token == "" {
				return errors.New("unauthenticated")
			}
			if topic == "admin-alerts" && token != "admin" {
				return realtime.ErrUnauthorizedTopic
			}
			return nil
		},
		ClientBuffer:             2,
		ReplayCapacity:           10,
		MaxClients:               5,
		DisconnectOnSlowConsumer: true,
		HeartbeatInterval:        50 * time.Millisecond,
	})
	defer broker.Shutdown(context.Background())

	// 1. Unauthenticated subscription is rejected with 401
	unauthRec := httptest.NewRecorder()
	broker.ServeHTTP(unauthRec, httptest.NewRequest(http.MethodGet, "/events?topic=incidents", nil))
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", unauthRec.Code)
	}

	// 2. Unauthorized topic subscription is rejected with 403
	forbidReq := httptest.NewRequest(http.MethodGet, "/events?topic=admin-alerts", nil)
	forbidReq.Header.Set("X-Auth-User", "member")
	forbidRec := httptest.NewRecorder()
	broker.ServeHTTP(forbidRec, forbidReq)
	if forbidRec.Code != http.StatusForbidden {
		t.Fatalf("forbidden topic status = %d, want 403", forbidRec.Code)
	}

	// 3. Authorized real HTTP client receives live SSE frame and Last-Event-ID replay
	srv := httptest.NewServer(broker)
	defer srv.Close()

	// Publish event #1 before client connects, and event #2 to test replay
	_, _ = broker.Publish("incidents", "incident.created", map[string]string{"id": "inc-1"})
	_, _ = broker.Publish("incidents", "incident.updated", map[string]string{"id": "inc-2"})

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"?topic=incidents", nil)
	req.Header.Set("X-Auth-User", "member")
	req.Header.Set("Last-Event-ID", "1")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("SSE connect: %v", err)
	}
	defer resp.Body.Close()

	scanner := bufio.NewScanner(resp.Body)
	var lines []string
	for scanner.Scan() {
		line := scanner.Text()
		lines = append(lines, line)
		if strings.Contains(line, `"inc-2"`) {
			break
		}
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "id: 2") || !strings.Contains(joined, "event: incident.updated") {
		t.Fatalf("expected replayed event #2, got:\n%s", joined)
	}
	cancel() // Disconnect client

	// 4. Slow client pressure: a subscriber that never reads its buffer (size 2) gets disconnected without blocking Publish
	_, discCh, cleanup, err := broker.Subscribe("incidents", 0)
	if err != nil {
		t.Fatalf("Subscribe slow client: %v", err)
	}
	defer cleanup()

	for i := 0; i < 5; i++ {
		if _, err := broker.Publish("incidents", "burst", "msg"); err != nil {
			t.Fatalf("Publish burst %d: %v", i, err)
		}
	}
	select {
	case <-discCh:
		// Expected disconnect of slow client
	case <-time.After(200 * time.Millisecond):
		t.Error("expected slow client to be disconnected when buffer overflowed")
	}
	if broker.Stats().SlowDisconnects == 0 {
		t.Error("expected SlowDisconnects > 0")
	}
}

type testCounterLive struct {
	Count  int    `json:"count"`
	Filter string `json:"filter"`
	Active bool   `json:"active"`
}

func (c *testCounterLive) View() string {
	return "counter-view"
}

func (c *testCounterLive) Mount(_ context.Context, props map[string]any) error {
	if start, ok := props["start"].(int); ok {
		c.Count = start
	}
	if c.Filter == "" {
		c.Filter = "all"
	}
	return nil
}

func (c *testCounterLive) Increment(step int) int {
	if step <= 0 {
		step = 1
	}
	c.Count += step
	return c.Count
}

func (c *testCounterLive) BroadcastAfterAction(action string) bool {
	return action == "increment" || action == "Increment"
}

func TestRFC6455WebSocketAndRawGoLiveProtocolV2(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	hub, err := realtime.NewLiveHub(realtime.LiveOptions{
		Secret: secret,
		Renderer: func(_ context.Context, viewOrSource string, data map[string]any) (string, error) {
			return fmt.Sprintf(`<span class="count" data-filter="%v" data-active="%v">%v</span>`, data["filter"], data["active"], data["count"]), nil
		},
	})
	if err != nil {
		t.Fatalf("NewLiveHub: %v", err)
	}
	defer hub.Shutdown(context.Background())

	hub.Register("counter", func() realtime.LiveComponent {
		return &testCounterLive{}
	})

	// 1. SSR MountHTML produces signed raw-snapshot and raw-signature
	mountedHTML, err := hub.MountHTML(context.Background(), "counter", map[string]any{"id": "live-counter-1", "start": 10})
	if err != nil {
		t.Fatalf("MountHTML: %v", err)
	}
	if !strings.Contains(mountedHTML, `data-rn-component-id="live-counter-1"`) ||
		!strings.Contains(mountedHTML, `raw-live="counter"`) ||
		!strings.Contains(mountedHTML, `<span class="count" data-filter="all" data-active="false">10</span>`) {
		t.Fatalf("unexpected MountHTML output:\n%s", mountedHTML)
	}

	snapRe := regexp.MustCompile(`raw-snapshot="([^"]+)"`)
	sigRe := regexp.MustCompile(`raw-signature="([^"]+)"`)
	rawSnap := snapRe.FindStringSubmatch(mountedHTML)[1]
	rawSig := sigRe.FindStringSubmatch(mountedHTML)[1]

	// 2. Tamper verification rejects altered snapshots or forged signatures
	if _, err := hub.VerifySnapshot(rawSnap, rawSig+"00"); !errors.Is(err, realtime.ErrInvalidLiveSignature) {
		t.Fatalf("expected ErrInvalidLiveSignature for tampered signature, got %v", err)
	}

	// 3. Connect two RFC 6455 WebSocket clients to verify action -> ack + patch AND multi-client broadcast
	srv := httptest.NewServer(hub)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ws1, err := realtime.DialWebSocket(ctx, srv.URL, nil)
	if err != nil {
		t.Fatalf("DialWebSocket 1: %v", err)
	}
	defer ws1.Close()

	ws2, err := realtime.DialWebSocket(ctx, srv.URL, nil)
	if err != nil {
		t.Fatalf("DialWebSocket 2: %v", err)
	}
	defer ws2.Close()

	// Hydrate ws2 with the same component via recovery_sync so it receives broadcasts
	if err := ws2.WriteJSON(realtime.LiveEnvelope{
		Version: 2,
		ID:      "sync_1",
		Type:    "recovery_sync",
		AckID:   "sync_1",
		Payload: map[string]any{
			"snapshots": map[string]any{
				"live-counter-1": map[string]any{
					"snapshot":  rawSnap,
					"signature": rawSig,
				},
			},
		},
	}); err != nil {
		t.Fatalf("ws2 WriteJSON recovery_sync: %v", err)
	}
	var syncAck realtime.LiveEnvelope
	if err := ws2.ReadJSON(&syncAck); err != nil || syncAck.Type != "ack" {
		t.Fatalf("ws2 ReadJSON syncAck: %v (%+v)", err, syncAck)
	}

	// 4. Send ping on ws1 -> receive pong
	if err := ws1.WriteJSON(realtime.LiveEnvelope{
		Version: 2,
		ID:      "ping_1",
		Type:    "ping",
		AckID:   "ping_1",
	}); err != nil {
		t.Fatalf("ws1 WriteJSON ping: %v", err)
	}
	var pongEnv realtime.LiveEnvelope
	if err := ws1.ReadJSON(&pongEnv); err != nil || pongEnv.Type != "pong" {
		t.Fatalf("expected pong envelope, got %+v (err=%v)", pongEnv, err)
	}

	// 5. Invoke action "increment" with step=5 and model update filter="critical" on ws1
	gen := 1
	if err := ws1.WriteJSON(realtime.LiveEnvelope{
		Version:     2,
		ID:          "act_1",
		Type:        "action",
		ComponentID: "live-counter-1",
		Generation:  &gen,
		AckID:       "act_1",
		Payload: map[string]any{
			"action":    "increment",
			"params":    []any{5},
			"models":    map[string]any{"filter": "critical"},
			"snapshot":  rawSnap,
			"signature": rawSig,
			"renderId":  "r_1",
		},
	}); err != nil {
		t.Fatalf("ws1 WriteJSON action: %v", err)
	}

	var ackEnv realtime.LiveEnvelope
	if err := ws1.ReadJSON(&ackEnv); err != nil {
		t.Fatalf("ws1 ReadJSON ack: %v", err)
	}
	if ackEnv.Type != "ack" || ackEnv.AckID != "act_1" {
		t.Fatalf("expected ack for act_1, got %+v", ackEnv)
	}
	if ackEnv.Sequence != nil {
		t.Fatalf("expected Sequence on ACK to be nil so PATCH sequence is not marked stale, got %v", *ackEnv.Sequence)
	}

	var patchEnv realtime.LiveEnvelope
	if err := ws1.ReadJSON(&patchEnv); err != nil {
		t.Fatalf("ws1 ReadJSON patch: %v", err)
	}
	if patchEnv.Type != "patch" || patchEnv.ComponentID != "live-counter-1" || patchEnv.Sequence == nil || *patchEnv.Sequence != 1 {
		t.Fatalf("unexpected patch envelope: %+v", patchEnv)
	}
	patchPayload, _ := patchEnv.Payload.(map[string]any)
	patchHTML, _ := patchPayload["html"].(string)
	if !strings.Contains(patchHTML, `<span class="count" data-filter="critical" data-active="false">15</span>`) {
		t.Fatalf("expected morphed HTML with count=15 and filter=critical, got:\n%s", patchHTML)
	}

	// 6. Verify ws2 automatically received the broadcast patch
	var broadcastPatch realtime.LiveEnvelope
	if err := ws2.ReadJSON(&broadcastPatch); err != nil {
		t.Fatalf("ws2 ReadJSON broadcast patch: %v", err)
	}
	if broadcastPatch.Type != "patch" || broadcastPatch.ComponentID != "live-counter-1" {
		t.Fatalf("expected broadcast patch on ws2, got %+v", broadcastPatch)
	}

	// 7. Test built-in $toggle magic action on ws1
	if err := ws1.WriteJSON(realtime.LiveEnvelope{
		Version:     2,
		ID:          "act_2",
		Type:        "action",
		ComponentID: "live-counter-1",
		Generation:  &gen,
		AckID:       "act_2",
		Payload: map[string]any{
			"action": "$toggle",
			"params": []any{"active"},
		},
	}); err != nil {
		t.Fatalf("ws1 WriteJSON $toggle: %v", err)
	}
	_ = ws1.ReadJSON(&ackEnv)
	if err := ws1.ReadJSON(&patchEnv); err != nil {
		t.Fatalf("ws1 ReadJSON patch after $toggle: %v", err)
	}
	patchPayload, _ = patchEnv.Payload.(map[string]any)
	patchHTML, _ = patchPayload["html"].(string)
	if !strings.Contains(patchHTML, `data-active="true"`) || *patchEnv.Sequence != 2 {
		t.Fatalf("expected data-active=true and sequence=2, got:\n%s", patchHTML)
	}
}

type fakeLiveQueryAdapter struct {
	mu       sync.Mutex
	revision uint64
	rows     []map[string]any
	subs     map[string]struct {
		spec realtime.LiveQuerySpec
		cb   func(ctx context.Context, delta realtime.LiveQueryDelta)
	}
}

func newFakeLiveQueryAdapter(initial []map[string]any) *fakeLiveQueryAdapter {
	return &fakeLiveQueryAdapter{
		revision: 1,
		rows:     initial,
		subs: make(map[string]struct {
			spec realtime.LiveQuerySpec
			cb   func(ctx context.Context, delta realtime.LiveQueryDelta)
		}),
	}
}

func (f *fakeLiveQueryAdapter) filterRowsLocked(spec realtime.LiveQuerySpec) []map[string]any {
	var out []map[string]any
	for _, r := range f.rows {
		match := true
		for _, w := range spec.Where {
			if fmt.Sprint(r[w.Column]) != fmt.Sprint(w.Value) {
				match = false
				break
			}
		}
		if match {
			out = append(out, r)
		}
	}
	return out
}

func (f *fakeLiveQueryAdapter) Subscribe(_ context.Context, spec realtime.LiveQuerySpec, cb func(ctx context.Context, delta realtime.LiveQueryDelta)) (realtime.LiveQueryDelta, func(), error) {
	f.mu.Lock()
	matched := f.filterRowsLocked(spec)
	subID := spec.Name
	if subID == "" {
		subID = fmt.Sprintf("sub_%d", len(f.subs)+1)
	}
	subKey := fmt.Sprintf("%s_%d", subID, len(f.subs)+1)
	f.subs[subKey] = struct {
		spec realtime.LiveQuerySpec
		cb   func(ctx context.Context, delta realtime.LiveQueryDelta)
	}{spec: spec, cb: cb}
	rev := f.revision
	f.mu.Unlock()

	return realtime.LiveQueryDelta{
			SubscriptionID: subKey,
			Table:          spec.Table,
			Kind:           "snapshot",
			Revision:       rev,
			Total:          len(matched),
			Items:          matched,
		}, func() {
			f.mu.Lock()
			delete(f.subs, subKey)
			f.mu.Unlock()
		}, nil
}

func (f *fakeLiveQueryAdapter) InsertRow(ctx context.Context, row map[string]any) {
	f.mu.Lock()
	f.rows = append(f.rows, row)
	f.revision++
	rev := f.revision
	type pending struct {
		cb    func(ctx context.Context, delta realtime.LiveQueryDelta)
		delta realtime.LiveQueryDelta
	}
	var notifications []pending
	for id, sub := range f.subs {
		matched := f.filterRowsLocked(sub.spec)
		notifications = append(notifications, pending{
			cb: sub.cb,
			delta: realtime.LiveQueryDelta{
				SubscriptionID: id,
				Table:          sub.spec.Table,
				Kind:           "delta",
				Revision:       rev,
				Total:          len(matched),
				Items:          matched,
				Added:          []map[string]any{row},
			},
		})
	}
	f.mu.Unlock()

	for _, n := range notifications {
		n.cb(ctx, n.delta)
	}
}

func TestDeclarativeAndCustomLiveQueryReactiveComponents(t *testing.T) {
	adapter := newFakeLiveQueryAdapter([]map[string]any{
		{"id": "1", "title": "Deploy Cluster", "status": "open"},
		{"id": "2", "title": "Rotate Keys", "status": "closed"},
	})

	hub, err := realtime.NewLiveHub(realtime.LiveOptions{
		Secret:       []byte("0123456789abcdef0123456789abcdef"),
		QueryAdapter: adapter.Subscribe,
		Renderer: func(_ context.Context, viewName string, data map[string]any) (string, error) {
			rows, _ := data["items"].([]map[string]any)
			var titles []string
			for _, r := range rows {
				titles = append(titles, fmt.Sprint(r["title"]))
			}
			return fmt.Sprintf(`<ul data-view=%q data-total="%v">%s</ul>`, viewName, data["total"], strings.Join(titles, ",")), nil
		},
	})
	if err != nil {
		t.Fatalf("NewLiveHub: %v", err)
	}

	// 1. Mount declarative live-query component via MountHTML
	mountedHTML, err := hub.MountHTML(context.Background(), "live-query", map[string]any{
		"id":     "lq-tasks-1",
		"view":   "partials.tasks",
		"table":  "tasks",
		"where":  map[string]any{"status": "open"},
		"limit":  10,
	})
	if err != nil {
		t.Fatalf("MountHTML: %v", err)
	}
	for _, want := range []string{
		`id="lq-tasks-1"`,
		`data-rn-component-id="lq-tasks-1"`,
		`data-rn-live-query="tasks"`,
		`data-rn-query-total="1"`,
		`Deploy Cluster`,
	} {
		if !strings.Contains(mountedHTML, want) {
			t.Fatalf("expected %q in mountedHTML:\n%s", want, mountedHTML)
		}
	}
	if strings.Contains(mountedHTML, "Rotate Keys") {
		t.Fatalf("did not expect closed task in open filter:\n%s", mountedHTML)
	}

	// 2. Connect via /ws/live, send recovery_sync, and verify tamper-protection on readonly fields + auto-patch on DB row insert
	snapRe := regexp.MustCompile(`raw-snapshot="([^"]+)"`)
	sigRe := regexp.MustCompile(`raw-signature="([^"]+)"`)
	rawSnap := strings.ReplaceAll(snapRe.FindStringSubmatch(mountedHTML)[1], "&quot;", `"`)
	rawSig := sigRe.FindStringSubmatch(mountedHTML)[1]

	srv := httptest.NewServer(hub)
	defer srv.Close()

	ws, err := realtime.DialWebSocket(context.Background(), "ws"+strings.TrimPrefix(srv.URL, "http")+"/ws/live", nil)
	if err != nil {
		t.Fatalf("DialWebSocket: %v", err)
	}
	defer ws.Close()

	if err := ws.WriteJSON(realtime.LiveEnvelope{
		Version: 2,
		ID:      "sync_lq",
		Type:    "recovery_sync",
		Payload: map[string]any{
			"components": []map[string]any{
				{
					"componentId": "lq-tasks-1",
					"name":        "live-query",
					"generation":  1,
					"snapshot":    rawSnap,
					"signature":   rawSig,
				},
			},
		},
	}); err != nil {
		t.Fatalf("WriteJSON recovery_sync: %v", err)
	}
	var ack realtime.LiveEnvelope
	if err := ws.ReadJSON(&ack); err != nil || ack.Type != "ack" {
		t.Fatalf("expected recovery_sync ack, got %+v (err=%v)", ack, err)
	}

	// Attempt to tamper with readonly `table` property via $set -> must return FORBIDDEN_ACTION error
	gen := 1
	if err := ws.WriteJSON(realtime.LiveEnvelope{
		Version:     2,
		ID:          "tamper_1",
		Type:        "action",
		ComponentID: "lq-tasks-1",
		Generation:  &gen,
		AckID:       "tamper_1",
		Payload: map[string]any{
			"action": "$set",
			"params": []any{"table", "users"},
		},
	}); err != nil {
		t.Fatalf("WriteJSON tamper: %v", err)
	}
	var errEnv realtime.LiveEnvelope
	if err := ws.ReadJSON(&errEnv); err != nil || errEnv.Type != "ack" {
		t.Fatalf("expected ack error envelope on readonly property tamper, got %+v (err=%v)", errEnv, err)
	}
	if errPayload, _ := errEnv.Payload.(map[string]any); errPayload["error"] == nil {
		t.Fatalf("expected error field in ack payload on readonly property tamper, got %+v", errEnv.Payload)
	}

	// Insert a new open task into adapter -> ws automatically receives a LiveProtocol v2 "patch" with re-rendered HTML + liveQueryDelta!
	adapter.InsertRow(context.Background(), map[string]any{"id": "3", "title": "Scale Workers", "status": "open"})

	var pushPatch realtime.LiveEnvelope
	if err := ws.ReadJSON(&pushPatch); err != nil {
		t.Fatalf("ReadJSON pushPatch: %v", err)
	}
	if pushPatch.Type != "patch" || pushPatch.ComponentID != "lq-tasks-1" {
		t.Fatalf("expected push patch for lq-tasks-1, got %+v", pushPatch)
	}
	payload, _ := pushPatch.Payload.(map[string]any)
	htmlStr, _ := payload["html"].(string)
	if !strings.Contains(htmlStr, "Deploy Cluster,Scale Workers") || !strings.Contains(htmlStr, `data-total="2"`) {
		t.Fatalf("expected updated Blade HTML with 2 open tasks, got:\n%s", htmlStr)
	}
	if payload["liveQueryDelta"] == nil {
		t.Fatalf("expected liveQueryDelta metadata in push patch payload, got %+v", payload)
	}

	// Switch filter to status="closed" via SetFilter action -> immediate ack + patch showing "Rotate Keys"
	if err := ws.WriteJSON(realtime.LiveEnvelope{
		Version:     2,
		ID:          "act_filter",
		Type:        "action",
		ComponentID: "lq-tasks-1",
		Generation:  &gen,
		AckID:       "act_filter",
		Payload: map[string]any{
			"action": "SetFilter",
			"params": []any{"status", "closed"},
		},
	}); err != nil {
		t.Fatalf("WriteJSON SetFilter: %v", err)
	}
	_ = ws.ReadJSON(&ack)
	var filterPatch realtime.LiveEnvelope
	if err := ws.ReadJSON(&filterPatch); err != nil {
		t.Fatalf("ReadJSON filterPatch: %v", err)
	}
	filterPayload, _ := filterPatch.Payload.(map[string]any)
	filterHTML, _ := filterPayload["html"].(string)
	if !strings.Contains(filterHTML, "Rotate Keys") || strings.Contains(filterHTML, "Deploy Cluster") {
		t.Fatalf("expected SetFilter(status=closed) HTML to show only Rotate Keys, got:\n%s", filterHTML)
	}
}

func TestPresenceHubTypingCursorAndCRDTConvergence(t *testing.T) {
	ctx := context.Background()
	hubA := realtime.NewPresenceHub("node-a")
	hubB := realtime.NewPresenceHub("node-b")
	hubC := realtime.NewPresenceHub("node-c")

	const channel = "doc:architecture-v2"

	var receivedOnA []realtime.PresenceChannelDelta
	var muA sync.Mutex
	_, unsubA, err := hubA.Subscribe(ctx, channel, nil, func(_ context.Context, d realtime.PresenceChannelDelta) {
		muA.Lock()
		receivedOnA = append(receivedOnA, d)
		muA.Unlock()
	})
	if err != nil {
		t.Fatalf("Subscribe on hubA: %v", err)
	}
	defer unsubA()

	// 1. Presence Joins, Typing, Cursor, and Tombstone LWW Semantics
	_, joinAlice, err := hubA.Join(ctx, channel, realtime.PresenceMember{
		ClientID: "client-alice",
		UserID:   "u-alice",
		Name:     "Alice Vance",
		Role:     "architect",
	})
	if err != nil {
		t.Fatalf("Join Alice: %v", err)
	}
	typingAlice, err := hubA.UpdateTyping(ctx, channel, "client-alice", "section:consensus", true, "Quorum fencing ensures...")
	if err != nil {
		t.Fatalf("UpdateTyping: %v", err)
	}
	cursorAlice, err := hubA.UpdateCursor(ctx, channel, "client-alice", realtime.CursorPosition{
		X:              420.5,
		Y:              188.0,
		Line:           42,
		Column:         18,
		SelectionStart: 100,
		SelectionEnd:   124,
		ElementID:      "editor-main",
		Color:          "#10b981",
	})
	if err != nil {
		t.Fatalf("UpdateCursor: %v", err)
	}

	_, joinBob, err := hubB.Join(ctx, channel, realtime.PresenceMember{
		ClientID: "client-bob",
		UserID:   "u-bob",
		Name:     "Bob Chen",
		Role:     "reviewer",
	})
	if err != nil {
		t.Fatalf("Join Bob: %v", err)
	}
	_, joinCharlie, err := hubC.Join(ctx, channel, realtime.PresenceMember{
		ClientID: "client-charlie",
		UserID:   "u-charlie",
		Name:     "Charlie Day",
		Role:     "observer",
	})
	if err != nil {
		t.Fatalf("Join Charlie: %v", err)
	}
	leaveCharlie, ok := hubC.Leave(ctx, channel, "client-charlie")
	if !ok {
		t.Fatalf("expected Leave for client-charlie to succeed")
	}

	// Replicate presence deltas to all hubs, intentionally applying joinCharlie AFTER leaveCharlie on hubA
	// to prove LWW tombstone prevents out-of-order join resurrection!
	for _, d := range []realtime.PresenceChannelDelta{joinBob, leaveCharlie, joinCharlie} {
		if _, err := hubA.ApplyDelta(ctx, d); err != nil {
			t.Fatalf("hubA ApplyDelta: %v", err)
		}
	}
	for _, d := range []realtime.PresenceChannelDelta{joinAlice, typingAlice, cursorAlice, joinCharlie, leaveCharlie} {
		if _, err := hubB.ApplyDelta(ctx, d); err != nil {
			t.Fatalf("hubB ApplyDelta: %v", err)
		}
	}
	for _, d := range []realtime.PresenceChannelDelta{joinAlice, typingAlice, cursorAlice, joinBob} {
		if _, err := hubC.ApplyDelta(ctx, d); err != nil {
			t.Fatalf("hubC ApplyDelta: %v", err)
		}
	}

	snapA := hubA.ChannelSnapshot(channel)
	if len(snapA.Members) != 2 {
		t.Fatalf("expected 2 active members (Alice & Bob, with Charlie tombstoned), got %d: %+v", len(snapA.Members), snapA.Members)
	}

	// 2. Concurrent CRDT Mutations across Node A, Node B, and Node C:
	// (a) LWW-Element-Map: concurrent updates and deletes
	_, dMapA, err := hubA.MutateCRDT(ctx, channel, realtime.CRDTOperation{
		Op:       "lww_set",
		Key:      "title",
		ClientID: "client-alice",
		Value:    "Draft v1",
	})
	if err != nil {
		t.Fatalf("MutateCRDT lww_set A: %v", err)
	}
	// Apply dMapA to B first so B advances its Lamport clock and wins LWW on "title"
	_, _ = hubB.ApplyDelta(ctx, dMapA)
	_, dMapB, err := hubB.MutateCRDT(ctx, channel, realtime.CRDTOperation{
		Op:       "lww_set",
		Key:      "title",
		ClientID: "client-bob",
		Value:    "Final Architecture Spec v2",
	})
	if err != nil {
		t.Fatalf("MutateCRDT lww_set B: %v", err)
	}
	_, dMapBStatus, err := hubB.MutateCRDT(ctx, channel, realtime.CRDTOperation{
		Op:       "lww_set",
		Key:      "status",
		ClientID: "client-bob",
		Value:    "approved",
	})
	if err != nil {
		t.Fatalf("MutateCRDT lww_set status B: %v", err)
	}
	_, dMapTempA, err := hubA.MutateCRDT(ctx, channel, realtime.CRDTOperation{
		Op:       "lww_set",
		Key:      "legacy_flag",
		ClientID: "client-alice",
		Value:    true,
	})
	if err != nil {
		t.Fatalf("MutateCRDT lww_set legacy_flag A: %v", err)
	}
	_, _ = hubC.ApplyDelta(ctx, dMapTempA)
	_, dMapDelC, err := hubC.MutateCRDT(ctx, channel, realtime.CRDTOperation{
		Op:       "lww_delete",
		Key:      "legacy_flag",
		ClientID: "client-charlie",
	})
	if err != nil {
		t.Fatalf("MutateCRDT lww_delete legacy_flag C: %v", err)
	}

	// (b) PN-Counter: concurrent positive and negative increments across all 3 nodes
	_, dCntA, err := hubA.MutateCRDT(ctx, channel, realtime.CRDTOperation{
		Op:       "pn_increment",
		Key:      "active_edits",
		ClientID: "client-alice",
		Delta:    10,
	})
	if err != nil {
		t.Fatalf("MutateCRDT pn_increment A: %v", err)
	}
	_, dCntB, err := hubB.MutateCRDT(ctx, channel, realtime.CRDTOperation{
		Op:       "pn_increment",
		Key:      "active_edits",
		ClientID: "client-bob",
		Delta:    5,
	})
	if err != nil {
		t.Fatalf("MutateCRDT pn_increment B: %v", err)
	}
	_, dCntC, err := hubC.MutateCRDT(ctx, channel, realtime.CRDTOperation{
		Op:       "pn_increment",
		Key:      "active_edits",
		ClientID: "client-charlie",
		Delta:    -3,
	})
	if err != nil {
		t.Fatalf("MutateCRDT pn_increment C: %v", err)
	}

	// (c) OR-Set: add-wins observed-remove semantics
	_, dSetAddA, err := hubA.MutateCRDT(ctx, channel, realtime.CRDTOperation{
		Op:      "orset_add",
		Key:     "tags",
		Element: "consensus",
	})
	if err != nil {
		t.Fatalf("MutateCRDT orset_add consensus: %v", err)
	}
	_, dSetAddTemp, err := hubA.MutateCRDT(ctx, channel, realtime.CRDTOperation{
		Op:      "orset_add",
		Key:     "tags",
		Element: "obsolete-tag",
	})
	if err != nil {
		t.Fatalf("MutateCRDT orset_add obsolete-tag: %v", err)
	}
	_, _ = hubB.ApplyDelta(ctx, dSetAddTemp)
	// Node B removes "obsolete-tag" after observing Node A's add tag, while Node C adds "crdt-verified"
	_, dSetRemB, err := hubB.MutateCRDT(ctx, channel, realtime.CRDTOperation{
		Op:      "orset_remove",
		Key:     "tags",
		Element: "obsolete-tag",
	})
	if err != nil {
		t.Fatalf("MutateCRDT orset_remove B: %v", err)
	}
	_, dSetAddConcurrentC, err := hubC.MutateCRDT(ctx, channel, realtime.CRDTOperation{
		Op:      "orset_add",
		Key:     "tags",
		Element: "crdt-verified",
	})
	if err != nil {
		t.Fatalf("MutateCRDT orset_add C: %v", err)
	}

	// (d) RGA Sequence: collaborative ordered outline with concurrent insertions after the same anchor
	_, dRga1, err := hubA.MutateCRDT(ctx, channel, realtime.CRDTOperation{
		Op:        "rga_insert",
		Key:       "outline",
		AfterID:   "",
		ElementID: "sec-1",
		Value:     "1. Introduction",
	})
	if err != nil {
		t.Fatalf("MutateCRDT rga_insert sec-1: %v", err)
	}
	_, _ = hubB.ApplyDelta(ctx, dRga1)
	_, _ = hubC.ApplyDelta(ctx, dRga1)

	// Node B and Node C concurrently insert after "sec-1"
	_, dRgaB, err := hubB.MutateCRDT(ctx, channel, realtime.CRDTOperation{
		Op:        "rga_insert",
		Key:       "outline",
		AfterID:   "sec-1",
		ElementID: "sec-2b",
		Value:     "2. Raft Consensus",
	})
	if err != nil {
		t.Fatalf("MutateCRDT rga_insert sec-2b: %v", err)
	}
	_, dRgaC, err := hubC.MutateCRDT(ctx, channel, realtime.CRDTOperation{
		Op:        "rga_insert",
		Key:       "outline",
		AfterID:   "sec-1",
		ElementID: "sec-2c",
		Value:     "3. CRDT Replication",
	})
	if err != nil {
		t.Fatalf("MutateCRDT rga_insert sec-2c: %v", err)
	}

	// Exchange all CRDT deltas in different orders and duplicate times across hubA, hubB, hubC
	allDeltas := []realtime.PresenceChannelDelta{
		dMapA, dMapB, dMapBStatus, dMapTempA, dMapDelC,
		dCntA, dCntB, dCntC,
		dSetAddA, dSetAddTemp, dSetRemB, dSetAddConcurrentC,
		dRga1, dRgaB, dRgaC,
	}
	for _, d := range allDeltas {
		_, _ = hubA.ApplyDelta(ctx, d)
		_, _ = hubB.ApplyDelta(ctx, d)
	}
	// Apply in reverse order + duplicate on hubC to verify commutativity and idempotency
	for i := len(allDeltas) - 1; i >= 0; i-- {
		_, _ = hubC.ApplyDelta(ctx, allDeltas[i])
		_, _ = hubC.ApplyDelta(ctx, allDeltas[i])
	}

	// Also test full anti-entropy ExportSnapshot / MergeSnapshot onto a 4th node hubD
	hubD := realtime.NewPresenceHub("node-d")
	if _, err := hubD.MergeSnapshot(ctx, hubA.ExportSnapshot()); err != nil {
		t.Fatalf("hubD MergeSnapshot: %v", err)
	}

	for name, h := range map[string]*realtime.PresenceHub{
		"hubA": hubA,
		"hubB": hubB,
		"hubC": hubC,
		"hubD": hubD,
	} {
		snap := h.ChannelSnapshot(channel)
		if len(snap.Members) != 2 {
			t.Fatalf("%s: expected 2 members, got %d", name, len(snap.Members))
		}
		if got := snap.CRDT.Map["title"]; got != "Final Architecture Spec v2" {
			t.Fatalf("%s: expected LWW title 'Final Architecture Spec v2', got %v", name, got)
		}
		if got := snap.CRDT.Map["status"]; got != "approved" {
			t.Fatalf("%s: expected LWW status 'approved', got %v", name, got)
		}
		if _, exists := snap.CRDT.Map["legacy_flag"]; exists {
			t.Fatalf("%s: expected legacy_flag to be deleted via lww_delete tombstone", name)
		}
		if got := snap.CRDT.Counters["active_edits"]; got != 12 {
			t.Fatalf("%s: expected PNCounter active_edits = 12 (10 + 5 - 3), got %d", name, got)
		}
		tags := snap.CRDT.Sets["tags"]
		if len(tags) != 2 || tags[0] != "consensus" || tags[1] != "crdt-verified" {
			t.Fatalf("%s: expected ORSet tags [consensus crdt-verified], got %v", name, tags)
		}
		outline := snap.CRDT.Lists["outline"]
		if len(outline) != 3 || outline[0] != "1. Introduction" {
			t.Fatalf("%s: expected RGA outline of 3 items starting with '1. Introduction', got %v", name, outline)
		}
	}

	// Ensure RGA order is identical across all 4 nodes
	outlineA := hubA.ChannelSnapshot(channel).CRDT.Lists["outline"]
	outlineC := hubC.ChannelSnapshot(channel).CRDT.Lists["outline"]
	for i := range outlineA {
		if outlineA[i] != outlineC[i] {
			t.Fatalf("RGA sequence diverged between hubA (%v) and hubC (%v)", outlineA, outlineC)
		}
	}

	muA.Lock()
	subCount := len(receivedOnA)
	muA.Unlock()
	if subCount == 0 {
		t.Fatalf("expected subscriber on hubA to receive realtime PresenceChannelDelta callbacks")
	}
}

func TestLiveHubDeclarativePresenceAndCRDTComponentsOverWS(t *testing.T) {
	ctx := context.Background()
	presenceHub := realtime.NewPresenceHub("node-test")

	liveHub, err := realtime.NewLiveHub(realtime.LiveOptions{
		Secret:   []byte("0123456789abcdef0123456789abcdef"),
		Presence: presenceHub,
	})
	if err != nil {
		t.Fatalf("NewLiveHub: %v", err)
	}

	// 1. Mount a declarative "presence" component via MountHTML with auto-join enabled
	presHTML, err := liveHub.MountHTML(ctx, "presence", map[string]any{
		"id":      "live-presence-room-1",
		"channel": "design-room",
		"user_id": "u-alice",
		"name":    "Alice Cooper",
		"role":    "architect",
		"color":   "#7c3aed",
	})
	if err != nil {
		t.Fatalf("MountHTML presence: %v", err)
	}
	for _, want := range []string{
		`id="live-presence-room-1"`,
		`raw-live="presence"`,
		`data-rn-presence-channel="design-room"`,
		`data-rn-presence-members="1"`,
		`Alice Cooper`,
	} {
		if !strings.Contains(presHTML, want) {
			t.Fatalf("expected mounted presence HTML to contain %s, got:\n%s", want, presHTML)
		}
	}

	// 2. Subscribe programmatically to a declarative "crdt" component on the same room
	var patchMu sync.Mutex
	var receivedPatches []realtime.LivePatchPacket
	initialCRDT, crdtSub, err := liveHub.SubscribeComponent(ctx, "crdt", map[string]any{
		"id":      "live-crdt-doc-1",
		"channel": "design-room",
		"doc":     "spec-v1",
		"user_id": "u-bob",
		"name":    "Bob Martin",
	}, func(_ context.Context, patch realtime.LivePatchPacket) {
		patchMu.Lock()
		receivedPatches = append(receivedPatches, patch)
		patchMu.Unlock()
	})
	if err != nil {
		t.Fatalf("SubscribeComponent crdt: %v", err)
	}
	defer crdtSub.Close()

	if !strings.Contains(initialCRDT.HTML, `data-raw-crdt-doc="spec-v1"`) || !strings.Contains(initialCRDT.HTML, `2 online`) {
		t.Fatalf("unexpected initial CRDT HTML:\n%s", initialCRDT.HTML)
	}

	// 3. Spin up an HTTP test server for /ws/live and connect a WebSocket client hydrating the presence component
	srv := httptest.NewServer(liveHub)
	defer srv.Close()

	ws, err := realtime.DialWebSocket(ctx, srv.URL, nil)
	if err != nil {
		t.Fatalf("DialWebSocket: %v", err)
	}
	defer ws.Close()

	snapRe := regexp.MustCompile(`raw-snapshot="([^"]+)"`)
	sigRe := regexp.MustCompile(`raw-signature="([^"]+)"`)
	rawSnap := snapRe.FindStringSubmatch(presHTML)[1]
	rawSig := sigRe.FindStringSubmatch(presHTML)[1]

	if err := ws.WriteJSON(realtime.LiveEnvelope{
		Version:     2,
		ID:          "rec_1",
		Type:        "recovery_sync",
		ComponentID: "live-presence-room-1",
		AckID:       "rec_1",
		Payload: map[string]any{
			"snapshot":  rawSnap,
			"signature": rawSig,
		},
	}); err != nil {
		t.Fatalf("WriteJSON recovery_sync: %v", err)
	}
	var recAck realtime.LiveEnvelope
	if err := ws.ReadJSON(&recAck); err != nil || recAck.Type != "ack" {
		t.Fatalf("expected recovery_sync ack, got %+v (err=%v)", recAck, err)
	}

	// 4. Execute CRDT mutations via crdtSub.Action (SetValue, Increment, AddItem, AppendItem)
	// and verify both crdtSub and the WebSocket client receive real-time patches!
	if _, _, err := crdtSub.Action(ctx, "SetValue", []any{"Distributed Consensus Spec"}, nil); err != nil {
		t.Fatalf("crdtSub SetValue: %v", err)
	}
	// Read the real-time patch pushed to the WebSocket client subscribed to "design-room"
	var wsPatch realtime.LiveEnvelope
	if err := ws.ReadJSON(&wsPatch); err != nil {
		t.Fatalf("ws ReadJSON patch after SetValue: %v", err)
	}
	if wsPatch.Type != "patch" || wsPatch.ComponentID != "live-presence-room-1" {
		t.Fatalf("expected patch on ws for live-presence-room-1, got %+v", wsPatch)
	}

	pktInc, _, err := crdtSub.Action(ctx, "Increment", []any{5}, nil)
	if err != nil {
		t.Fatalf("crdtSub Increment: %v", err)
	}
	if !strings.Contains(pktInc.HTML, `data-crdt-counter-value="5"`) {
		t.Fatalf("expected counter value 5 in CRDT HTML, got:\n%s", pktInc.HTML)
	}
	_ = ws.ReadJSON(&wsPatch)

	pktSet, _, err := crdtSub.Action(ctx, "AddItem", []any{"raft-quorum"}, nil)
	if err != nil {
		t.Fatalf("crdtSub AddItem: %v", err)
	}
	if !strings.Contains(pktSet.HTML, `data-crdt-set-item="raft-quorum"`) {
		t.Fatalf("expected raft-quorum in OR-Set HTML, got:\n%s", pktSet.HTML)
	}
	_ = ws.ReadJSON(&wsPatch)

	pktRGA, _, err := crdtSub.Action(ctx, "AppendItem", []any{"Section 1: Overview"}, nil)
	if err != nil {
		t.Fatalf("crdtSub AppendItem: %v", err)
	}
	if !strings.Contains(pktRGA.HTML, `Section 1: Overview`) {
		t.Fatalf("expected RGA text in HTML, got:\n%s", pktRGA.HTML)
	}
	_ = ws.ReadJSON(&wsPatch)

	// 5. Send direct presence_typing and presence_cursor envelopes over /ws/live
	if err := ws.WriteJSON(realtime.LiveEnvelope{
		Version: 2,
		ID:      "typ_1",
		Type:    "presence_typing",
		AckID:   "typ_1",
		Payload: map[string]any{
			"channel":       "design-room",
			"client_id":     "client-u-alice",
			"is_typing":     true,
			"field":         "spec-v1",
			"draft_preview": "editing section 2...",
		},
	}); err != nil {
		t.Fatalf("ws WriteJSON presence_typing: %v", err)
	}

	// Read until we get the patch reflecting Alice typing
	foundTypingPatch := false
	for i := 0; i < 3; i++ {
		var env realtime.LiveEnvelope
		if err := ws.ReadJSON(&env); err != nil {
			t.Fatalf("ws ReadJSON after presence_typing: %v", err)
		}
		if env.Type == "patch" {
			pm, _ := env.Payload.(map[string]any)
			htmlStr, _ := pm["html"].(string)
			if strings.Contains(htmlStr, "Alice Cooper is typing...") {
				foundTypingPatch = true
				break
			}
		}
	}
	if !foundTypingPatch {
		t.Fatalf("expected WebSocket patch containing 'Alice Cooper is typing...'")
	}

	patchMu.Lock()
	crdtPatchCount := len(receivedPatches)
	patchMu.Unlock()
	if crdtPatchCount == 0 {
		t.Fatalf("expected crdtSub to receive real-time patches")
	}
}

func TestRealtimeLiveAgentTraceStreamingAndDeclarativeComponent(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	hub, err := realtime.NewLiveHub(realtime.LiveOptions{
		Secret: []byte("0123456789abcdef0123456789abcdef"),
	})
	if err != nil {
		t.Fatalf("NewLiveHub: %v", err)
	}
	defer hub.Shutdown(ctx)

	hub.SetAgentBridge(realtime.LiveAgentBridge{
		StartRun: func(ctx context.Context, graphID, runID, prompt string, memory map[string]any, async bool) (map[string]any, error) {
			return map[string]any{
				"run_id":   runID,
				"graph_id": graphID,
				"status":   "waiting_approval",
				"revision": 2,
				"pending_approvals": []map[string]any{{
					"approval_id": "appr_ws_1",
					"tool_name":   "eloquent_tickets_update",
					"reason":      "Supervisor approval required",
				}},
			}, nil
		},
		SubmitApproval: func(ctx context.Context, runID, approvalID string, approved bool, reviewer, comment string, _ json.RawMessage) (map[string]any, error) {
			return map[string]any{
				"run_id":       runID,
				"status":       "completed",
				"revision":     4,
				"final_output": "Approved by " + reviewer,
			}, nil
		},
	})

	htmlOut, err := hub.MountHTML(ctx, "ai-agent", map[string]any{
		"id":       "agent-comp-1",
		"graph_id": "triage-graph",
		"run_id":   "run_ws_1",
	})
	if err != nil {
		t.Fatalf("MountHTML(ai-agent): %v", err)
	}
	if !strings.Contains(htmlOut, `data-raw-agent-graph="triage-graph"`) || !strings.Contains(htmlOut, `raw:stream="agent-thoughts"`) {
		t.Fatalf("unexpected ai-agent MountHTML:\n%s", htmlOut)
	}

	srv := httptest.NewServer(hub)
	defer srv.Close()

	ws, err := realtime.DialWebSocket(ctx, srv.URL, nil)
	if err != nil {
		t.Fatalf("DialWebSocket: %v", err)
	}
	defer ws.Close()

	// Subscribe to run_ws_1 traces
	if err := ws.WriteJSON(realtime.LiveEnvelope{
		Version: 2,
		ID:      "sub_1",
		AckID:   "sub_1",
		Type:    "agent_subscribe",
		Payload: map[string]any{"run_id": "run_ws_1", "graph_id": "triage-graph"},
	}); err != nil {
		t.Fatalf("WriteJSON agent_subscribe: %v", err)
	}
	var ackEnv realtime.LiveEnvelope
	if err := ws.ReadJSON(&ackEnv); err != nil || ackEnv.Type != "ack" {
		t.Fatalf("ReadJSON sub ack: %+v err=%v", ackEnv, err)
	}

	// Stream a thought delta and verify both "stream" and "event" frames arrive over /ws/live
	hub.StreamAgentTrace(ctx, realtime.LiveAgentTraceEvent{
		Sequence:  1,
		RunID:     "run_ws_1",
		GraphID:   "triage-graph",
		NodeID:    "reason",
		Type:      "thought.delta",
		Thought:   "Analyzing SLA policy...",
		Timestamp: time.Now().UTC(),
	})

	var f1, f2 realtime.LiveEnvelope
	if err := ws.ReadJSON(&f1); err != nil {
		t.Fatalf("ReadJSON frame 1: %v", err)
	}
	if err := ws.ReadJSON(&f2); err != nil {
		t.Fatalf("ReadJSON frame 2: %v", err)
	}
	if (f1.Type != "stream" && f2.Type != "stream") || (f1.Type != "event" && f2.Type != "event") {
		t.Fatalf("expected stream + event frames on /ws/live, got %q and %q", f1.Type, f2.Type)
	}
}





