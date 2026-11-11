package main

import "testing"

func TestBuildSummary(t *testing.T) {
	sum, err := BuildSummary()
	if err != nil {
		t.Fatalf("BuildSummary: %v", err)
	}
	if !sum.NelsonOppenUnsat || !sum.JobShopSatisfied || !sum.CertificatesValid {
		t.Fatalf("unexpected smt showcase summary: %+v", sum)
	}
}
