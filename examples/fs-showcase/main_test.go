package main

import (
	"net/http"
	"testing"
)

func TestRunShowcaseStandalone(t *testing.T) {
	report, err := runShowcase(t.TempDir())
	if err != nil {
		t.Fatalf("runShowcase: %v", err)
	}
	if report.LocalDiskFiles != 2 {
		t.Fatalf("expected 2 LocalDisk files, got %d", report.LocalDiskFiles)
	}
	if report.CASUniqueBlobs != 1 {
		t.Fatalf("expected 1 unique CAS blob from 2 identical uploads, got %d", report.CASUniqueBlobs)
	}
	if !report.EncryptedRoundTrip {
		t.Fatalf("expected EncryptedRoundTrip=true")
	}
	if report.RetainedVersions != 2 {
		t.Fatalf("expected 2 retained versions, got %d", report.RetainedVersions)
	}
	if report.SyncedCopied != 2 {
		t.Fatalf("expected 2 synced files, got %d", report.SyncedCopied)
	}
	if report.HTTPRangeStatusCode != http.StatusPartialContent {
		t.Fatalf("expected HTTP 206 Partial Content, got %d", report.HTTPRangeStatusCode)
	}
	if !report.S3PresignedVerified {
		t.Fatalf("expected S3PresignedVerified=true")
	}
	if !report.WebDAVVerified {
		t.Fatalf("expected WebDAVVerified=true")
	}
	if report.TieredHotHits == 0 {
		t.Fatalf("expected TieredHotHits > 0")
	}
	if report.ReplicatedWrites != 2 {
		t.Fatalf("expected ReplicatedWrites == 2, got %d", report.ReplicatedWrites)
	}
	if report.ObservedOps == 0 {
		t.Fatalf("expected ObservedOps > 0")
	}
}
