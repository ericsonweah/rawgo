package main

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/shapley"
)

func TestShapleyShowcaseEndToEnd(t *testing.T) {
	rep, err := runReport()
	if err != nil {
		t.Fatalf("runReport failed: %v", err)
	}
	attr := rep["attribution"].(*shapley.ShapleyResult)
	if !attr.IsConvex || !attr.ShapleyInCore || attr.EfficiencyError > 1e-12 {
		t.Fatalf("unexpected Shapley attribution: %+v", attr)
	}
}
