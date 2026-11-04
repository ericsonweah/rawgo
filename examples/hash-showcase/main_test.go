package main

import (
	"context"
	"strings"
	"testing"
)

func TestRunShowcase(t *testing.T) {
	report, err := RunShowcase(context.Background())
	if err != nil {
		t.Fatalf("RunShowcase failed: %v", err)
	}
	if !strings.HasPrefix(report.AssetSRI, "sha384-") {
		t.Fatalf("expected sha384- SRI prefix, got %q", report.AssetSRI)
	}
	if report.MultiHashAlgorithms != 3 {
		t.Fatalf("expected 3 multi-hash algorithms, got %d", report.MultiHashAlgorithms)
	}
	if !strings.HasPrefix(report.UpgradedPasswordHash, "$argon2id$v=19$") {
		t.Fatalf("expected upgraded Argon2id password hash, got %q", report.UpgradedPasswordHash)
	}
	if report.WebhookRotatedKeyIdx != 1 {
		t.Fatalf("expected rotated key index 1, got %d", report.WebhookRotatedKeyIdx)
	}
	if !strings.HasPrefix(report.ManifestTreeDigest, "blake2b-256:") {
		t.Fatalf("expected blake2b-256 tree digest, got %q", report.ManifestTreeDigest)
	}
	if report.ManifestVerifiedFiles != 2 {
		t.Fatalf("expected 2 verified files, got %d", report.ManifestVerifiedFiles)
	}
}
