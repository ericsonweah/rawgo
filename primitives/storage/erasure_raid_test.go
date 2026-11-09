package storage

import (
	"bytes"
	"context"
	"testing"
)

func TestErasureRAIDPutAndSelfHealInStorage(t *testing.T) {
	svc, err := New(Options{
		RootDir: t.TempDir(),
		AllowedMIMETypes: []string{
			"application/octet-stream",
			"text/plain",
		},
	})
	if err != nil {
		t.Fatalf("New storage service failed: %v", err)
	}

	ctx := context.Background()
	payload := bytes.Repeat([]byte("RawGo-Storage-Erasure-RAID-Self-Healing-Payload-2026!"), 31)
	manifest, err := svc.PutErasureObject(ctx, "tenant-raid", "ledger-snapshot", payload, 4, 2)
	if err != nil {
		t.Fatalf("PutErasureObject failed: %v", err)
	}
	if len(manifest.Shards) != 6 {
		t.Fatalf("expected 6 shards, got %d", len(manifest.Shards))
	}

	// Simulate losing data shard 0 and parity shard 5
	manifest.Shards[0].Corrupted = true
	manifest.Shards[5].ObjectID = "missing-shard-id"

	recovered, healed, err := svc.GetAndHealErasureObject(ctx, manifest)
	if err != nil {
		t.Fatalf("GetAndHealErasureObject failed: %v", err)
	}
	if len(healed) != 2 || healed[0] != 0 || healed[1] != 5 {
		t.Fatalf("expected healed shards [0, 5], got %v", healed)
	}
	if !bytes.Equal(recovered, payload) {
		t.Fatalf("recovered payload mismatch")
	}

	// Subsequent read should require zero healing because shards 0 and 5 were re-persisted
	recovered2, healed2, err := svc.GetAndHealErasureObject(ctx, manifest)
	if err != nil {
		t.Fatalf("second GetAndHealErasureObject failed: %v", err)
	}
	if len(healed2) != 0 || !bytes.Equal(recovered2, payload) {
		t.Fatalf("expected zero healed shards on second read, got %v", healed2)
	}
}
