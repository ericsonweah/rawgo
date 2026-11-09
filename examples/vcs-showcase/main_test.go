package main

import (
	"strings"
	"testing"
)

func TestVCSShowcase(t *testing.T) {
	report, merged, err := runDemo()
	if err != nil {
		t.Fatalf("runDemo failed: %v", err)
	}
	if report.HasConflicts {
		t.Fatalf("expected clean merge, got conflicts=%v", report.ConflictFiles)
	}
	if !strings.Contains(merged, "Hero: Pure Go Full-Stack") || !strings.Contains(merged, "Footer: v2") {
		t.Fatalf("unexpected merged content:\n%s", merged)
	}
}
