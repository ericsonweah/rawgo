package main

import (
	"strings"
	"testing"
)

func TestActorShowcase(t *testing.T) {
	out, err := RunShowcase()
	if err != nil {
		t.Fatalf("RunShowcase failed: %v", err)
	}
	if !strings.Contains(out, "before_restart=10") || !strings.Contains(out, "after_restart=5") {
		t.Fatalf("unexpected showcase output: %s", out)
	}
}
