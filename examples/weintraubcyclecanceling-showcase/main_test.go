package main

import (
	"encoding/json"
	"testing"
)

func TestShowcaseRunReport(t *testing.T) {
	rep, err := runReport()
	if err != nil {
		t.Fatalf("runReport(weintraubcyclecanceling) failed: %v", err)
	}
	if rep["primitive"] != "weintraubcyclecanceling" || rep["report"] == nil {
		t.Fatalf("unexpected report envelope: %+v", rep)
	}
	raw, err := json.Marshal(rep)
	if err != nil || len(raw) < 16 {
		t.Fatalf("failed to serialize showcase report: len=%d err=%v", len(raw), err)
	}
}
