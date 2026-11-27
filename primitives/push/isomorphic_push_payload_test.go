package push

import (
	"crypto/ecdh"
	"encoding/json"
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
	if _, err := ecdh.P256().NewPublicKey(pub65); err != nil {
		t.Fatalf("expected valid uncompressed P-256 point for WebPush applicationServerKey: %v", err)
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
	var flatMap map[string]any
	if err := json.Unmarshal(flatBytes, &flatMap); err != nil {
		t.Fatalf("json.Unmarshal flatBytes: %v", err)
	}
	if flatMap["id"] != "notif_2026_01" || flatMap["title"] != "Incident #42 Escalated" || flatMap["url"] != "/incidents/42?tab=timeline" {
		t.Fatalf("unexpected flat JSON notification wire payload: %+v", flatMap)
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
}
