package main

import (
	"testing"

	"github.com/ericsonweah/rawgo/primitives/processmine"
)

func TestProcessMineShowcase(t *testing.T) {
	traces := []processmine.Trace{
		{
			CaseID: "ord-1",
			Events: []processmine.TraceEvent{
				{Activity: "Create", TimestampMs: 0},
				{Activity: "Pay", TimestampMs: 100},
				{Activity: "Ship", TimestampMs: 900},
			},
		},
	}
	net, err := processmine.DiscoverAlphaNet(traces)
	if err != nil {
		t.Fatalf("DiscoverAlphaNet failed: %v", err)
	}
	conf := processmine.CheckTokenReplayConformance(net, traces)
	if conf.Fitness != 1.0 {
		t.Fatalf("expected fitness 1.0, got %.4f", conf.Fitness)
	}
}
