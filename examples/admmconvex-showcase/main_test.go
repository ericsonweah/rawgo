package main

import (
	"encoding/json"
	"testing"
)

func TestShowcaseRunReport(t *testing.T) {
	rep, err := runReport()
	if err != nil {
		t.Fatalf("runReport(admmconvex) failed: %v", err)
	}
	if rep["primitive"] != "admmconvex" || rep["report"] == nil {
		t.Fatalf("unexpected report envelope: %+v", rep)
	}
	raw, err := json.Marshal(rep)
	if err != nil || len(raw) < 16 {
		t.Fatalf("failed to serialize showcase report: len=%d err=%v", len(raw), err)
	}
}
