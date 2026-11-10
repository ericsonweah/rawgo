package main

import "testing"

func TestCDCLShowcase(t *testing.T) {
	res, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if !res.Satisfiable || !res.CertificateVerified {
		t.Fatalf("unexpected showcase result: %+v", res)
	}
}
