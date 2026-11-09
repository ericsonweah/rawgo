package policy

import (
	"testing"
)

func TestComputeMinimaxSecurityPostureInPolicy(t *testing.T) {
	// Target 0 has 2x higher loss than Target 1 -> Defender must allocate strictly higher protection probability to Target 0
	eq, err := ComputeMinimaxSecurityPosture([]float64{100.0, 50.0}, []float64{0.8, 0.8}, 4000)
	if err != nil {
		t.Fatalf("ComputeMinimaxSecurityPosture failed: %v", err)
	}
	if eq.DefenderAllocation[0] <= eq.DefenderAllocation[1] {
		t.Fatalf("expected higher defender weight on high-value target 0, got %v", eq.DefenderAllocation)
	}
	if eq.WorstCaseLoss >= 70.0 {
		t.Fatalf("expected minimax worst-case loss < 70, got %.2f", eq.WorstCaseLoss)
	}
}
