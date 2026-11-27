package rawws

import (
	"encoding/json"
	"testing"
)

func TestClientWSManifestAndRawSocketClientParity(t *testing.T) {
	manifest := NewClientWSManifest([]ClientWSRouteEntry{
		{
			Name:      "orders.create",
			Direction: "client-to-server",
			Namespace: "/commerce",
			Event:     "orders:create",
			Ack:       ClientWSAckSpec{Mode: "required", TimeoutMs: 3000},
		},
		{
			Name:      "orders.updated",
			Direction: "server-to-client",
			Namespace: "/commerce",
			Event:     "orders:updated",
			Ack:       ClientWSAckSpec{Mode: "none", TimeoutMs: 5000},
		},
	})
	if manifest.SchemaVersion != 1 || manifest.Fingerprint == "" || len(manifest.Routes) != 2 {
		t.Fatalf("unexpected manifest: %+v", manifest)
	}

	// Deterministic fingerprint across identical route sets
	manifest2 := NewClientWSManifest(manifest.Routes)
	if manifest2.Fingerprint != manifest.Fingerprint {
		t.Fatalf("expected deterministic manifest fingerprint: %q vs %q", manifest.Fingerprint, manifest2.Fingerprint)
	}

	rawManifest, err := json.Marshal(manifest)
	if err != nil {
		t.Fatalf("json.Marshal manifest: %v", err)
	}
	var decodedManifest ClientWSManifest
	if err := json.Unmarshal(rawManifest, &decodedManifest); err != nil {
		t.Fatalf("json.Unmarshal manifest: %v", err)
	}
	if decodedManifest.Fingerprint != manifest.Fingerprint || len(decodedManifest.Routes) != 2 {
		t.Fatalf("round-trip manifest mismatch: %+v", decodedManifest)
	}

	// Verify RawSocket tuple encoding/decoding round-trip
	tupleBytes, err := EncodeRawSocketTuple("orders:create", map[string]any{"sku": "RAW-01", "qty": 2}, "ack_42")
	if err != nil {
		t.Fatalf("EncodeRawSocketTuple: %v", err)
	}
	parsedTuple, err := DecodeRawSocketTuple(tupleBytes)
	if err != nil || parsedTuple.Event != "orders:create" || parsedTuple.AckID != "ack_42" {
		t.Fatalf("DecodeRawSocketTuple failed: err=%v tuple=%+v", err, parsedTuple)
	}

	legacyAck, err := EncodeRawSocketAckLegacy("ack_42", map[string]any{"ok": true, "orderId": "ORD-900"})
	if err != nil {
		t.Fatalf("EncodeRawSocketAckLegacy: %v", err)
	}
	var ackFrame []any
	if err := json.Unmarshal(legacyAck, &ackFrame); err != nil || len(ackFrame) != 3 {
		t.Fatalf("unexpected legacyAck JSON tuple: err=%v frame=%+v", err, ackFrame)
	}
	if ackFrame[0] != "__ack__" || ackFrame[1] != "ack_42" {
		t.Fatalf("unexpected legacyAck header elements: %+v", ackFrame)
	}
}
