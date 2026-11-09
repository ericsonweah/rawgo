package processmine

import (
	"testing"
)

func TestAlphaMinerHeuristicDependenciesTokenReplayAndBottlenecks(t *testing.T) {
	// Normative workflow with parallel AND-split/join (A -> (B || C) -> D) and XOR-choice
	log := []Trace{
		{
			CaseID: "case-1",
			Events: []TraceEvent{
				{Activity: "Submit", TimestampMs: 100},
				{Activity: "VerifyKYC", TimestampMs: 200},
				{Activity: "RiskScore", TimestampMs: 250},
				{Activity: "Settle", TimestampMs: 950},
			},
		},
		{
			CaseID: "case-2",
			Events: []TraceEvent{
				{Activity: "Submit", TimestampMs: 1000},
				{Activity: "RiskScore", TimestampMs: 1080},
				{Activity: "VerifyKYC", TimestampMs: 1150},
				{Activity: "Settle", TimestampMs: 1950},
			},
		},
	}

	net, err := DiscoverAlphaNet(log)
	if err != nil {
		t.Fatalf("DiscoverAlphaNet failed: %v", err)
	}
	// VerifyKYC and RiskScore occur in both orders -> Parallel (||)
	if net.Footprint["VerifyKYC"]["RiskScore"] != RelParallel {
		t.Fatalf("expected VerifyKYC || RiskScore, got %s", net.Footprint["VerifyKYC"]["RiskScore"])
	}
	// Submit -> VerifyKYC and Submit -> RiskScore
	if net.Footprint["Submit"]["VerifyKYC"] != RelCausal || net.Footprint["Submit"]["RiskScore"] != RelCausal {
		t.Fatalf("expected Submit -> VerifyKYC and Submit -> RiskScore")
	}

	// Replay conforming log -> Fitness == 1.0
	conf := CheckTokenReplayConformance(net, log)
	if conf.Fitness != 1.0 || conf.MissingTokens != 0 || conf.RemainingTokens != 0 {
		t.Fatalf("expected 1.0 fitness on conforming log, got %+v", conf)
	}

	// Replay deviant trace that skips VerifyKYC and RiskScore and jumps straight Submit -> Settle
	deviantLog := []Trace{
		{
			CaseID: "deviant-case-99",
			Events: []TraceEvent{
				{Activity: "Submit", TimestampMs: 100},
				{Activity: "Settle", TimestampMs: 200},
			},
		},
	}
	devConf := CheckTokenReplayConformance(net, deviantLog)
	if devConf.Fitness >= 0.9 || devConf.MissingTokens == 0 || len(devConf.DeviantCases) != 1 {
		t.Fatalf("expected deviant trace to have missing tokens and reduced fitness, got %+v", devConf)
	}

	// Heuristic Miner & Bottleneck Discovery
	arcs, err := DiscoverHeuristicDependencies(log, 1, 0.4)
	if err != nil || len(arcs) == 0 {
		t.Fatalf("DiscoverHeuristicDependencies failed: %v", err)
	}
	bottlenecks := AnalyzeBottlenecks(log)
	if len(bottlenecks) == 0 || bottlenecks[0].To != "Settle" {
		t.Fatalf("expected transition into Settle to be the top latency bottleneck, got %+v", bottlenecks)
	}
}
