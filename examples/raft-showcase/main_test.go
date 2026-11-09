package main

import (
	"strings"
	"testing"
)

func TestRaftShowcase(t *testing.T) {
	out, err := runShowcase()
	if err != nil {
		t.Fatalf("runShowcase failed: %v", err)
	}
	if !strings.Contains(out, "leader=node-a") || !strings.Contains(out, "val=epoch-42") {
		t.Fatalf("unexpected showcase output: %s", out)
	}
}
