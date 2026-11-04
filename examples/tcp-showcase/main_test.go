package main

import (
	"context"
	"testing"
	"time"
)

func TestRunShowcase(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	res, err := RunShowcase(ctx)
	if err != nil {
		t.Fatalf("RunShowcase failed: %v", err)
	}
	if res["raw_stream"] != "RAW:HELLO-STREAM" {
		t.Fatalf("raw_stream mismatch: %v", res["raw_stream"])
	}
	if res["routed_kv_get"] != "active" {
		t.Fatalf("routed_kv_get mismatch: %v", res["routed_kv_get"])
	}
	if res["server_push"] != "KV.CHANGED:tenants/acme" {
		t.Fatalf("server_push mismatch: %v", res["server_push"])
	}
	if res["uncertain_non_idempotent_blocked"] != true {
		t.Fatalf("expected uncertain_non_idempotent_blocked == true, got %v", res["uncertain_non_idempotent_blocked"])
	}
	if res["idempotent_replay"] != "ORDER-OK-1" {
		t.Fatalf("idempotent_replay mismatch: %v", res["idempotent_replay"])
	}
	if res["mtls_status"] != "mTLS-OK:node-agent-1" {
		t.Fatalf("mtls_status mismatch: %v", res["mtls_status"])
	}
	if res["binary_opcode"] != "BINARY-OP" {
		t.Fatalf("binary_opcode mismatch: %v", res["binary_opcode"])
	}
	if res["protocol_ack_stage"] != "REMOTE_ACKNOWLEDGED" {
		t.Fatalf("protocol_ack_stage mismatch: %v", res["protocol_ack_stage"])
	}
	if res["stream_reassembled_bytes"] != int64(24<<10) {
		t.Fatalf("stream_reassembled_bytes mismatch: %v", res["stream_reassembled_bytes"])
	}
}
