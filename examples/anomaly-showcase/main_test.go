package main

import "testing"

func TestAnomalyShowcase(t *testing.T) {
	res, err := runDemo()
	if err != nil {
		t.Fatalf("runDemo failed: %v", err)
	}
	if res["detected_spike_index"] != true {
		t.Fatalf("expected detected_spike_index=true, got %+v", res)
	}
}
