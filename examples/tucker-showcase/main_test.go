package main

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/tucker"
)

func TestTuckerShowcaseEndToEnd(t *testing.T) {
	rep, err := runReport()
	if err != nil {
		t.Fatalf("runReport failed: %v", err)
	}
	hosvd := rep["hosvd"].(*tucker.HOSVDResult)
	if hosvd.RelativeError > 1e-9 {
		t.Fatalf("expected HOSVD relative error <= 1e-9, got %e", hosvd.RelativeError)
	}
	cp := rep["cp_als"].(*tucker.CPALSResult)
	if cp.RelativeError > 1e-7 {
		t.Fatalf("expected CP-ALS relative error <= 1e-7, got %e", cp.RelativeError)
	}
}
