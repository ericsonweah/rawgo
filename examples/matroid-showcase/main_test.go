package main

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/matroid"
)

func TestMatroidShowcaseEndToEnd(t *testing.T) {
	rep, err := runReport()
	if err != nil {
		t.Fatalf("runReport failed: %v", err)
	}
	inter := rep["intersection"].(*matroid.IntersectionResult)
	if !inter.IsForest || inter.Rank != 3 {
		t.Fatalf("expected rank-3 rainbow forest, got %+v", inter)
	}
	sub := rep["submodular"].(*matroid.SubmodularResult)
	if sub.TotalValue != 30.0 {
		t.Fatalf("expected submodular value 30.0, got %+v", sub)
	}
}
