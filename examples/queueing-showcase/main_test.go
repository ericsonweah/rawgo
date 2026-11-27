package main

import (
	"math"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/queueing"
)

func TestQueueingShowcaseEndToEnd(t *testing.T) {
	rep, err := runReport()
	if err != nil {
		t.Fatalf("runReport failed: %v", err)
	}
	mmc := rep["mmc"].(*queueing.MMcMetrics)
	if mmc.LittlesLawError > 1e-12 {
		t.Fatalf("expected Little's Law satisfied")
	}
	jackson := rep["jackson"].(*queueing.OpenJacksonResult)
	if !jackson.Stable {
		t.Fatalf("expected stable Open Jackson network")
	}
	mva := rep["mva"].(*queueing.ClosedMVAResult)
	if math.Abs(mva.Throughput-mva.BuzenThroughput) > 1e-12 {
		t.Fatalf("expected MVA and Buzen throughput agreement")
	}
}
