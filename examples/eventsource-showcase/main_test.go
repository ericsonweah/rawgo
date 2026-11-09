package main

import "testing"

func TestEventSourceShowcase(t *testing.T) {
	insp, diffs, err := runDemo()
	if err != nil {
		t.Fatalf("runDemo failed: %v", err)
	}
	if insp.TargetVersion != 3 || insp.SnapshotUsedVer != 2 || insp.State["status"] != "SHIPPED" || len(diffs) == 0 {
		t.Fatalf("unexpected eventsource showcase result: insp=%+v diffs=%+v", insp, diffs)
	}
}
