package deploy

import "testing"

func TestRankRolloutTopologiesNSGA2InDeploy(t *testing.T) {
	ranked, err := RankRolloutTopologiesNSGA2([]RolloutTopologyOption{
		{TopologyID: "multi-region-active", LatencyMS: 12.0, HourlyCostUSD: 45.0, FailureRiskBps: 2.0},
		{TopologyID: "single-region-ha", LatencyMS: 28.0, HourlyCostUSD: 18.0, FailureRiskBps: 8.0},
		{TopologyID: "spot-canary", LatencyMS: 40.0, HourlyCostUSD: 6.0, FailureRiskBps: 25.0},
		{TopologyID: "dominated-legacy", LatencyMS: 35.0, HourlyCostUSD: 50.0, FailureRiskBps: 15.0},
	})
	if err != nil {
		t.Fatalf("RankRolloutTopologiesNSGA2 failed: %v", err)
	}
	if ranked[len(ranked)-1].TopologyID != "dominated-legacy" || ranked[len(ranked)-1].ParetoRank != 1 {
		t.Fatalf("expected dominated-legacy to have ParetoRank=1, got %+v", ranked)
	}
}
