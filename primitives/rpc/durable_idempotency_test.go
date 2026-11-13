package rpc_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/rpc"
)

func TestFileIdempotencyStoreAndEpochFencePersistenceAcrossRestarts(t *testing.T) {
	dir := t.TempDir()
	idemPath := filepath.Join(dir, "idem.json")
	fencePath := filepath.Join(dir, "fence.json")

	st1, err := rpc.OpenFileIdempotencyStore(idemPath, rpc.IdempotencyConfig{
		MaxEntries:     64,
		TTL:            10 * time.Minute,
		WaitOnInFlight: true,
	})
	if err != nil {
		t.Fatalf("OpenFileIdempotencyStore st1: %v", err)
	}

	scope := rpc.FormatIdempotencyScope("forge-ctrl", "rawx.agent", "DeployRelease", "v1", "op-deploy-42")
	hash := rpc.HashPayloadSHA256([]byte(`{"release":"v2"}`))

	status, _, complete, _, err := st1.BeginOrLookup(context.Background(), scope, hash)
	if err != nil || status != rpc.IdempotencyProceed {
		t.Fatalf("BeginOrLookup initial: status=%v err=%v", status, err)
	}
	complete(rpc.IdempotencyRecord{
		StatusCode: rpc.CodeOK,
		Payload:    []byte(`{"status":"activated","release":"v2"}`),
	})

	// Simulate agent restart by opening a fresh FileIdempotencyStore on idemPath
	st2, err := rpc.OpenFileIdempotencyStore(idemPath, rpc.DefaultIdempotencyConfig())
	if err != nil {
		t.Fatalf("OpenFileIdempotencyStore st2: %v", err)
	}
	status2, rec2, _, _, err := st2.BeginOrLookup(context.Background(), scope, hash)
	if err != nil || status2 != rpc.IdempotencyReplayed || rec2 == nil {
		t.Fatalf("expected IdempotencyReplayed after restart, got status=%v rec=%v err=%v", status2, rec2, err)
	}
	if string(rec2.Payload) != `{"status":"activated","release":"v2"}` {
		t.Fatalf("replayed payload mismatch: %s", string(rec2.Payload))
	}

	// Conflicting payload with same idempotency key after restart must return CodeConflict
	badHash := rpc.HashPayloadSHA256([]byte(`{"release":"v3-tampered"}`))
	if _, _, _, _, err := st2.BeginOrLookup(context.Background(), scope, badHash); !errors.Is(err, rpc.ErrIdempotencyConflict) {
		t.Fatalf("expected ErrIdempotencyConflict after restart, got %v", err)
	}

	// Verify durable FileEpochFenceStore rejects stale worker epochs across restarts
	fs1, err := rpc.OpenFileEpochFenceStore(fencePath)
	if err != nil {
		t.Fatalf("OpenFileEpochFenceStore fs1: %v", err)
	}
	if _, err := fs1.VerifyAndAdvance("env/prod", 5); err != nil {
		t.Fatalf("VerifyAndAdvance epoch 5: %v", err)
	}
	fs2, err := rpc.OpenFileEpochFenceStore(fencePath)
	if err != nil {
		t.Fatalf("OpenFileEpochFenceStore fs2: %v", err)
	}
	if _, err := fs2.VerifyAndAdvance("env/prod", 4); !errors.Is(err, rpc.ErrStaleEpoch) {
		t.Fatalf("expected ErrStaleEpoch for late stale worker epoch 4 after restart, got %v", err)
	}
	if cur, err := fs2.VerifyAndAdvance("env/prod", 6); err != nil || cur != 6 {
		t.Fatalf("expected epoch 6 accepted, got cur=%d err=%v", cur, err)
	}
}
