package main

import (
	"strings"
	"testing"
)

func TestTSDBShowcase(t *testing.T) {
	out, err := RunShowcase()
	if err != nil {
		t.Fatalf("RunShowcase failed: %v", err)
	}
	if !strings.Contains(out, "series=1") || !strings.Contains(out, "rate=12.0") {
		t.Fatalf("unexpected showcase output: %s", out)
	}
}
