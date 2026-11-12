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
	if activeCount != 26 {
		t.Fatalf("expected 26 active primitives (20 core + 3 data + 3 ai), got %d", activeCount)
	}
	if !strings.Contains(mcpText, "Lean Core + Pure-Go SQLite + MCP") {
		t.Fatalf("unexpected MCP tool result: %s", mcpText)
	}
}
