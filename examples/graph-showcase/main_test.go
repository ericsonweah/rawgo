package main

import (
	"strings"
	"testing"
)

func TestGraphShowcase(t *testing.T) {
	out, err := RunShowcase()
	if err != nil {
		t.Fatalf("RunShowcase failed: %v", err)
	}
	if !strings.Contains(out, "cypher_rows=2") || !strings.Contains(out, "path_hops=2") {
		t.Fatalf("unexpected showcase output: %s", out)
	}
}
