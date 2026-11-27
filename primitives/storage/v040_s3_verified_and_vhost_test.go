package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"
	"time"
)

func TestS3DiskVirtualHostedStyleAndVerifiedIntegrity(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	srv := NewTestS3Server("AKIA_RAWGO_TEST", "SECRET_RAWGO_SIGV4_KEY_2026", "eu-central-1")
	defer srv.Close()

	vhostDisk, err := NewS3Disk(S3Config{
		Endpoint:              srv.Server.URL,
		Region:                "eu-central-1",
		Bucket:                "forge-dr-vault",
		AccessKeyID:           "AKIA_RAWGO_TEST",
		SecretAccessKey:       "SECRET_RAWGO_SIGV4_KEY_2026",
		Prefix:                "orgs/org_01",
		UseVirtualHostedStyle: true,
	})
	if err != nil {
		t.Fatalf("NewS3Disk(vhost): %v", err)
	}

	if err := vhostDisk.VerifyBucketAccess(ctx, "probes"); err != nil {
		t.Fatalf("VerifyBucketAccess(vhost): %v", err)
	}

	payload := []byte("encrypted-backup-snapshot-payload-v1")
	sum := sha256.Sum256(payload)
	wantHex := hex.EncodeToString(sum[:])

	info, err := vhostDisk.PutVerified(ctx, "backups/bkp_001.tar.gz", payload, wantHex)
	if err != nil {
		t.Fatalf("PutVerified: %v", err)
	}
	if info.SHA256 != wantHex {
		t.Fatalf("expected info.SHA256=%s, got %s", wantHex, info.SHA256)
	}

	got, _, err := vhostDisk.GetVerified(ctx, "backups/bkp_001.tar.gz", wantHex)
	if err != nil || string(got) != string(payload) {
		t.Fatalf("GetVerified failed: err=%v got=%q", err, string(got))
	}

	// Tampered expected SHA-256 must fail closed with ErrChecksumMismatch!
	_, _, err = vhostDisk.GetVerified(ctx, "backups/bkp_001.tar.gz", "0000000000000000000000000000000000000000000000000000000000000000")
	if !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("expected ErrChecksumMismatch on wrong digest, got %v", err)
	}

	items, err := vhostDisk.ListContents(ctx, "backups", true)
	if err != nil || len(items) != 1 || items[0].Path != "backups/bkp_001.tar.gz" {
		t.Fatalf("unexpected ListContents(vhost): err=%v items=%+v", err, items)
	}
}
