package main

import (
	"strings"
	"testing"
)

func TestTelemetryShowcase(t *testing.T) {
	wf, fg, otlp, err := runDemo()
	if err != nil {
		t.Fatalf("runDemo failed: %v", err)
	}
	if wf.SpanCount != 3 || len(wf.Nodes) != 2 {
		t.Fatalf("expected 3 spans across 2 nodes, got spans=%d nodes=%v", wf.SpanCount, wf.Nodes)
	}
	if len(fg.FoldedStacks) == 0 {
		t.Fatalf("expected non-empty folded stacks")
	}
	if !strings.Contains(string(otlp), "resourceSpans") {
		t.Fatalf("expected OTLP JSON output to contain resourceSpans")
	}
}
