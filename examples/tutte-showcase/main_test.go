package main

import "testing"

func TestTutteShowcase(t *testing.T) {
	res, err := runSummary()
	if err != nil {
		t.Fatalf("runSummary failed: %v", err)
	}
	if res.SpanningTrees != 16 || res.AcyclicOrientations != 24 || res.AllTerminalReliability <= 0.95 {
		t.Fatalf("unexpected Tutte K4 summary: %+v", res)
	}
}
