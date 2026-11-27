package main

import "testing"

func TestBuildSummary(t *testing.T) {
	sum, err := BuildSummary()
	if err != nil {
		t.Fatalf("BuildSummary: %v", err)
	}
	if sum.Queens8Solutions != 92 || !sum.ShidokuUnique || !sum.CertificatesOK || len(sum.KnuthUniqueCover) != 3 {
		t.Fatalf("unexpected dlx showcase summary: %+v", sum)
	}
}
