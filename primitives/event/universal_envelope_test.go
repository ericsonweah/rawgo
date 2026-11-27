package event_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/event"
)

func TestUniversalEventEnvelopeBidirectionalGoAndJSFabricParity(t *testing.T) {
	ctx := context.Background()
	bus := event.NewBus(false)
	seen := event.NewSeenEventWindow(128, 5*time.Minute)
	secret := []byte("isomorphic-event-fabric-hmac-secret-32b")

	// 1. Create and sign a Go Event -> UniversalEventEnvelope v3
	goEv := event.Event{
		ID:             "evt_go_order_1001",
		Name:           "order.created",
		Source:         "orders-service",
		TraceID:        "trace-abc-123",
		SpanID:         "span-def-456",
		Broadcast:      true,
		BroadcastTopic: "orders",
		CoalesceKey:    "order:1001",
		Payload: map[string]any{
			"orderId": "1001",
			"total":   149.95,
			"status":  "paid",
		},
		Metadata: map[string]any{
			"region": "us-west",
		},
		CreatedAt: time.Now().UTC(),
	}

	goEnv, err := goEv.ToUniversalEnvelope(
		event.WithEnvelopeApplication("rawgo-commerce"),
		event.WithEnvelopeNodeID("go-node-1"),
		event.WithEnvelopeTenantAndActor("tenant-acme", "user-ada"),
		event.WithEnvelopeChannel("orders", "broadcast", "websocket", "live"),
		event.WithEnvelopeSigning("events-primary", secret),
		event.WithEnvelopeTTL(10*time.Minute),
	)
	if err != nil {
		t.Fatalf("ToUniversalEnvelope: %v", err)
	}
	if goEnv.Protocol != event.UniversalEventProtocol || goEnv.ProtocolVersion != 3 {
		t.Fatalf("unexpected envelope header: %+v", goEnv)
	}
	if err := goEnv.VerifyHMACSHA256(secret); err != nil {
		t.Fatalf("Go VerifyHMACSHA256 failed on self-signed envelope: %v", err)
	}
	if err := goEnv.VerifyHMACSHA256([]byte("wrong-secret")); !errors.Is(err, event.ErrUniversalEnvelopeSignatureInvalid) {
		t.Fatalf("expected ErrUniversalEnvelopeSignatureInvalid with wrong secret, got: %v", err)
	}

	goEnvJSON, err := json.Marshal(goEnv)
	if err != nil {
		t.Fatalf("json.Marshal(goEnv): %v", err)
	}

	// 2. Verify pure-Go round-trip ingestion & SeenEventWindow replay protection independently of sibling checkouts
	pureGoBus := event.NewBus(false)
	pureGoSeen := event.NewSeenEventWindow(128, 5*time.Minute)
	var pureGoReceived event.Event
	_ = pureGoBus.Subscribe("order.*", func(_ context.Context, ev event.Event) error {
		pureGoReceived = ev
		return nil
	})
	pureRep, _, err := pureGoBus.IngestUniversalEnvelope(ctx, goEnvJSON, event.UniversalIngestOptions{
		Secret:           secret,
		RequireSignature: true,
		SeenWindow:       pureGoSeen,
		ChannelAllowlist: []string{"orders"},
	})
	if err != nil || pureRep.CompletedDeliveries != 1 || pureGoReceived.ID != "evt_go_order_1001" {
		t.Fatalf("pure-Go IngestUniversalEnvelope failed: rep=%+v ev=%+v err=%v", pureRep, pureGoReceived, err)
	}
	if _, _, err := pureGoBus.IngestUniversalEnvelope(ctx, goEnvJSON, event.UniversalIngestOptions{
		Secret:           secret,
		RequireSignature: true,
		SeenWindow:       pureGoSeen,
	}); !errors.Is(err, event.ErrUniversalEnvelopeDuplicate) {
		t.Fatalf("expected ErrUniversalEnvelopeDuplicate in pure-Go replay check, got: %v", err)
	}

	// 3. Verify browser-originated UniversalEventEnvelope v3 contract ingestion & replay rejection in pure Go
	clientEv := event.Event{
		ID:             "evt_js_client_2002",
		Name:           "client.checkout.confirmed",
		Source:         "rawgo-browser",
		Broadcast:      true,
		BroadcastTopic: "orders",
		Payload: map[string]any{
			"orderId":     "1001",
			"confirmedBy": "browser-tab-1",
		},
		CreatedAt: time.Now().UTC(),
	}
	clientEnv, err := clientEv.ToUniversalEnvelope(
		event.WithEnvelopeApplication("rawgo-browser"),
		event.WithEnvelopeChannel("orders", "broadcast", "websocket"),
		event.WithEnvelopeSigning("events-primary", secret),
	)
	if err != nil {
		t.Fatalf("clientEv.ToUniversalEnvelope: %v", err)
	}
	clientEnvJSON, err := json.Marshal(clientEnv)
	if err != nil {
		t.Fatalf("json.Marshal(clientEnv): %v", err)
	}

	var goReceived event.Event
	_ = bus.Subscribe("client.checkout.*", func(_ context.Context, ev event.Event) error {
		goReceived = ev
		return nil
	})
	rep, admittedEnv, err := bus.IngestUniversalEnvelope(ctx, clientEnvJSON, event.UniversalIngestOptions{
		Secret:           secret,
		RequireSignature: true,
		SeenWindow:       seen,
		ChannelAllowlist: []string{"orders", "orders.*"},
	})
	if err != nil {
		t.Fatalf("bus.IngestUniversalEnvelope failed on client envelope: %v", err)
	}
	if rep.CompletedDeliveries != 1 || goReceived.ID != "evt_js_client_2002" || admittedEnv.Name != "client.checkout.confirmed" {
		t.Fatalf("unexpected Go ingest report: rep=%+v ev=%+v", rep, goReceived)
	}
	if _, _, err = bus.IngestUniversalEnvelope(ctx, clientEnvJSON, event.UniversalIngestOptions{
		Secret:           secret,
		RequireSignature: true,
		SeenWindow:       seen,
	}); !errors.Is(err, event.ErrUniversalEnvelopeDuplicate) {
		t.Fatalf("expected ErrUniversalEnvelopeDuplicate on replay, got: %v", err)
	}
}
