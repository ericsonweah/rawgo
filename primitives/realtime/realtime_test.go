package realtime_test

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"rawgo.local/primitives/realtime"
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


