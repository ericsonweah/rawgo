package main

import "testing"

func TestRunShowcase(t *testing.T) {
	report, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if report.Algorithm != "Ed25519" {
		t.Fatalf("Algorithm = %q, want Ed25519", report.Algorithm)
	}
	if report.JWKSKeyCount != 2 {
		t.Fatalf("JWKSKeyCount = %d, want 2", report.JWKSKeyCount)
	}
	if report.RemoteCacheHits < 1 {
		t.Fatalf("RemoteCacheHits = %d, want >= 1", report.RemoteCacheHits)
	}
	if !report.ReplayBlocked {
		t.Fatalf("expected ReplayBlocked = true")
	}
	if !report.NoneAttackRejected {
		t.Fatalf("expected NoneAttackRejected = true")
	}
}
