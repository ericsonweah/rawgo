package main

import (
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/processmine"
)

func main() {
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
		fmt.Fprintf(os.Stderr, "alpha error: %v\n", err)
		os.Exit(1)
	}
	conf := processmine.CheckTokenReplayConformance(net, traces)
	bn := processmine.AnalyzeBottlenecks(traces)
	fmt.Printf("Discovered %d places, conformance fitness=%.2f, top bottleneck=%s->%s (%.1f ms)\n",
		len(net.Places), conf.Fitness, bn[0].From, bn[0].To, bn[0].MeanMs)
}
