package push

import (
	"encoding/hex"
	"os"
	"os/exec"
	"testing"
)

func TestBrowserNotificationPayloadAndVAPIDKeyParityWithFrontendPush(t *testing.T) {
	vapidKey, err := GenerateVAPIDKey()
	if err != nil {
		t.Fatalf("GenerateVAPIDKey: %v", err)
	}
	pub65 := vapidKey.UncompressedPublicKeyBytes()
	if len(pub65) != 65 || pub65[0] != 0x04 {
		t.Fatalf("unexpected uncompressed P-256 public key bytes: len=%d", len(pub65))
	}

	origin := "https://studio.rawgo.dev"
	allowed := []string{"/incidents", "/studio"}

	validPayload := NewBrowserNotificationPayload(
		"notif_2026_01",
		"Incident #42 Escalated",
		"Database primary failover completed in 180ms.",
		"/incidents/42?tab=timeline",
	)
	if err := validPayload.Validate(origin, allowed); err != nil {
		t.Fatalf("expected validPayload to pass Validate: %v", err)
	}
	flatBytes, err := validPayload.MarshalFlatJSON()
	if err != nil {
		t.Fatalf("MarshalFlatJSON: %v", err)
	}

	// Negative path checks: traversal & disallowed prefix must be rejected by Go
	badTraversal := NewBrowserNotificationPayload("notif_bad_1", "Alert", "Body", "/incidents/%2e%2e/admin")
	if err := badTraversal.Validate(origin, allowed); err == nil {
		t.Fatal("expected encoded dot traversal to be rejected")
	}
	badPrefix := NewBrowserNotificationPayload("notif_bad_2", "Alert", "Body", "/billing/invoices")
	if err := badPrefix.Validate(origin, allowed); err == nil {
		t.Fatal("expected path outside allowedPathPrefixes to be rejected")
	}

	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not in PATH")
	}
	if _, err := os.Stat("../../frontend/push/index.js"); err != nil {
		t.Skip("sibling ../../frontend not present in standalone isolated checkout; pure-Go payload & VAPID key verified")
	}

	script := `
import {
  decodeNotificationPayload,
  assertPushSubscriptionBinding,
  exportPushSubscription,
} from '../../frontend/push/index.js';

const flatHex = process.argv[1];
const pubKeyHex = process.argv[2];

const payloadBytes = Uint8Array.from(Buffer.from(flatHex, 'hex'));
const pubKeyBytes = Uint8Array.from(Buffer.from(pubKeyHex, 'hex'));

const context = {
  applicationOrigin: 'https://studio.rawgo.dev',
  allowedPathPrefixes: ['/incidents', '/studio'],
};

const decoded = decodeNotificationPayload(payloadBytes, context);
if (decoded.id !== 'notif_2026_01' || decoded.title !== 'Incident #42 Escalated' || decoded.url !== '/incidents/42?tab=timeline') {
  throw new Error('unexpected decoded notification payload: ' + JSON.stringify(decoded));
}

// Verify 65-byte P-256 key binding and subscription export
const authSecret = new Uint8Array(16);
authSecret.fill(7);
const mockSub = {
  endpoint: 'https://fcm.googleapis.com/fcm/send/sub-123',
  expirationTime: null,
  options: {
    applicationServerKey: pubKeyBytes.buffer.slice(pubKeyBytes.byteOffset, pubKeyBytes.byteOffset + pubKeyBytes.byteLength),
  },
  getKey(name) {
    if (name === 'p256dh') return pubKeyBytes.buffer.slice(pubKeyBytes.byteOffset, pubKeyBytes.byteOffset + pubKeyBytes.byteLength);
    if (name === 'auth') return authSecret.buffer;
    return null;
  },
};

assertPushSubscriptionBinding(mockSub, pubKeyBytes);
const exported = exportPushSubscription(mockSub);
if (!exported.keys.p256dh || !exported.keys.auth || exported.endpoint !== mockSub.endpoint) {
  throw new Error('unexpected exported push subscription: ' + JSON.stringify(exported));
}
`
	cmd := exec.Command("node", "--input-type=module", "-e", script, hex.EncodeToString(flatBytes), hex.EncodeToString(pub65))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Node frontend/push verification failed: %v\nOutput: %s", err, string(out))
	}
}
