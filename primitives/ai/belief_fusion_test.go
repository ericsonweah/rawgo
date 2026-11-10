package ai

import "testing"

func TestFuseMultiAgentEvidenceDempster(t *testing.T) {
	rep, err := FuseMultiAgentEvidenceDempster(
		3,
		[]AgentEvidenceFocalSet{
			{Mask: 0b011, Mass: 0.6},
			{Mask: 0b001, Mass: 0.3},
			{Mask: 0b111, Mass: 0.1},
		},
		[]AgentEvidenceFocalSet{
			{Mask: 0b001, Mass: 0.5},
			{Mask: 0b110, Mass: 0.3},
			{Mask: 0b111, Mass: 0.2},
		},
	)
	if err != nil {
		t.Fatalf("FuseMultiAgentEvidenceDempster failed: %v", err)
	}
	if !rep.SubadditiveVerified || rep.BestHypothesisIndex != 0 || rep.PignisticBetP[0] <= 0.6 {
		t.Fatalf("unexpected agent Dempster-Shafer fusion report: %+v", rep)
	}
}
