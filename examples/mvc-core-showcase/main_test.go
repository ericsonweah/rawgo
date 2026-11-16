package main

import (
	"strings"
	"testing"
)

func TestRunDemo(t *testing.T) {
	activeCount, mcpText, err := runDemo()
	if err != nil {
		t.Fatalf("runDemo failed: %v", err)
	}
	if activeCount != 112 {
		t.Fatalf("expected 112 active primitives (20 core + 6 domain packs), got %d", activeCount)
	}
	if !strings.Contains(mcpText, "Lean Core + 6 Domain Packs + Pure-Go SQLite + MCP") {
		t.Fatalf("unexpected MCP tool result: %s", mcpText)
	}
}
