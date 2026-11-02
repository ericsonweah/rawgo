package realtime_test

import (
	"bufio"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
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
