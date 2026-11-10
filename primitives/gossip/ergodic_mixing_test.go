package gossip

import (
	"math"
	"testing"
)

func TestAnalyzeGossipErgodicMixingAndKemenyInGossip(t *testing.T) {
	p := [][]float64{
		{0.50, 0.25, 0.25},
		{0.25, 0.50, 0.25},
		{0.25, 0.25, 0.50},
	}
	rep, err := AnalyzeGossipErgodicMixingAndKemeny(p, 1e-4)
	if err != nil {
		t.Fatalf("AnalyzeGossipErgodicMixingAndKemeny failed: %v", err)
	}
	if math.Abs(rep.KemenyConstant-8.0/3.0) > 1e-4 || rep.MixingSteps <= 1 {
		t.Fatalf("unexpected gossip ergodic report: %+v", rep)
	}
}
