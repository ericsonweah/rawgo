package event_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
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

	// Verify pure-Go round-trip ingestion & SeenEventWindow replay protection independently of sibling checkouts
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

	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not found in PATH; skipping JS UniversalEventFabric execution check")
	}

	fabricJSPath, err := filepath.Abs("../../frontend/events/browser/BrowserEventFabric.js")
	if err != nil {
		t.Fatalf("filepath.Abs: %v", err)
	}
	if _, err := os.Stat(fabricJSPath); err != nil {
		t.Skip("sibling ../../frontend not present in standalone isolated checkout; pure-Go envelope round-trip verified")
	}
	envelopeJSPath, err := filepath.Abs("../../frontend/events/universal/envelope/UniversalEventEnvelope.js")
	if err != nil {
		t.Fatalf("filepath.Abs: %v", err)
	}
	cryptoJSPath, err := filepath.Abs("../../frontend/events/browser/crypto/WebEventCrypto.js")
	if err != nil {
		t.Fatalf("filepath.Abs: %v", err)
	}

	script := `
import { BrowserEventFabric } from "` + fabricJSPath + `";
import { UniversalEventEnvelope } from "` + envelopeJSPath + `";
import { WebEventCrypto } from "` + cryptoJSPath + `";

const secret = "` + string(secret) + `";
const goEnvelope = JSON.parse(process.argv[1]);

const cryptoProvider = new WebEventCrypto({ keyId: "events-primary", secret });
const fabric = new BrowserEventFabric({
	profile: "strict",
	cryptoProvider,
	compatibilityOverrides: {
		allowUnknownEvents: true,
		requireRemoteAuthentication: false
	}
});
fabric.channel("orders", () => ({ allowed: true }));
await fabric.start();

let receivedPayload = null;
fabric.dispatcher.on("order.created", (payload) => {
	receivedPayload = payload;
});

const inboundResult = await fabric.inbound(goEnvelope, { remote: true });
if (!inboundResult.accepted) {
	throw new Error("JS fabric rejected Go envelope: " + JSON.stringify(inboundResult));
}
const dupResult = await fabric.inbound(goEnvelope, { remote: true });

// Now create and sign an envelope in JS to send back to Go
const jsEnvelope = await UniversalEventEnvelope.create({
	id: "evt_js_client_2002",
	name: "client.checkout.confirmed",
	version: 1,
	channel: "orders",
	audience: "broadcast",
	payload: {
		orderId: "1001",
		confirmedBy: "browser-tab-1"
	}
}, {
	cryptoProvider,
	sign: true,
	application: "rawgo-browser"
});

await fabric.close();

console.log(JSON.stringify({
	accepted: inboundResult.accepted,
	receivedPayload,
	dupAccepted: dupResult.accepted,
	dupCode: dupResult.code,
	jsEnvelope
}));
`
	cmd := exec.Command("node", "--input-type=module", "-e", script, string(goEnvJSON))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Node BrowserEventFabric test failed: %v\nOutput: %s", err, string(out))
	}

	var jsRes struct {
		Accepted        bool            `json:"accepted"`
		ReceivedPayload map[string]any  `json:"receivedPayload"`
		DupAccepted     bool            `json:"dupAccepted"`
		DupCode         string          `json:"dupCode"`
		JSEnvelope      json.RawMessage `json:"jsEnvelope"`
	}
	if err := json.Unmarshal(out, &jsRes); err != nil {
		t.Fatalf("json.Unmarshal node output: %v\nraw: %s", err, string(out))
	}
	if !jsRes.Accepted || jsRes.ReceivedPayload["orderId"] != "1001" {
		t.Fatalf("unexpected JS admission result: %+v", jsRes)
	}
	if jsRes.DupAccepted || jsRes.DupCode != "EVENT_DUPLICATE" {
		t.Fatalf("expected JS SeenEventWindow to reject duplicate envelope, got: %+v", jsRes)
	}

	// 2. Now ingest the JS-created and WebCrypto-signed envelope into the Go Event Bus
	var goReceived event.Event
	_ = bus.Subscribe("client.checkout.*", func(ctx context.Context, ev event.Event) error {
		goReceived = ev
		return nil
	})

	rep, admittedEnv, err := bus.IngestUniversalEnvelope(ctx, jsRes.JSEnvelope, event.UniversalIngestOptions{
		Secret:           secret,
		RequireSignature: true,
		SeenWindow:       seen,
		ChannelAllowlist: []string{"orders", "orders.*"},
	})
	if err != nil {
		t.Fatalf("bus.IngestUniversalEnvelope failed on JS-signed envelope: %v", err)
	}
	if rep.CompletedDeliveries != 1 || goReceived.ID != "evt_js_client_2002" || admittedEnv.Name != "client.checkout.confirmed" {
		t.Fatalf("unexpected Go ingest report: rep=%+v ev=%+v", rep, goReceived)
	}

	// Verify duplicate rejection on Go SeenEventWindow
	_, _, err = bus.IngestUniversalEnvelope(ctx, jsRes.JSEnvelope, event.UniversalIngestOptions{
		Secret:           secret,
		RequireSignature: true,
		SeenWindow:       seen,
	})
	if !errors.Is(err, event.ErrUniversalEnvelopeDuplicate) {
		t.Fatalf("expected ErrUniversalEnvelopeDuplicate on replay, got: %v", err)
	}
}
