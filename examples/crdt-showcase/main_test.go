package main

import (
	"strings"
	"testing"
)

func TestCRDTShowcase(t *testing.T) {
	out, err := RunShowcase()
	if err != nil {
		t.Fatalf("RunShowcase failed: %v", err)
	}
	for _, want := range []string{
		"converged=true",
		"short_circuit=true",
		"fallback=true",
		"wal_valid=true",
		"views=50",
		`text="Zero-Dependency CRDTs"`,
		"aw_tags=[crdt mesh]",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("showcase output missing %q: %s", want, out)
		}
	}
}
