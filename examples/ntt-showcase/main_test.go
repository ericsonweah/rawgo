package main

import "testing"

func TestBuildSummary(t *testing.T) {
	sum, err := BuildSummary()
	if err != nil {
		t.Fatalf("BuildSummary: %v", err)
	}
	if !sum.ParsevalVerified || sum.DilithiumMode != "twisted-ntt" || !sum.CertificatesValid {
		t.Fatalf("unexpected ntt showcase summary: %+v", sum)
	}
}
