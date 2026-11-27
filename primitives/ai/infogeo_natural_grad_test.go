package ai

import "testing"

func TestUpdateRoutingPolicyNaturalGradientInAI(t *testing.T) {
	prior := []float64{0.5, 0.3, 0.2}
	losses := []float64{0.8, 0.1, 0.4} // provider 1 has lowest loss (0.1)
	rep := UpdateRoutingPolicyNaturalGradient(prior, losses, 0.5)
	if rep.UpdatedPolicy[1] <= prior[1] {
		t.Fatalf("expected Amari Natural Gradient to increase weight on lowest-loss provider 1: %v -> %v",
			prior, rep.UpdatedPolicy)
	}
	if rep.FisherRaoStepSize <= 0 {
		t.Fatalf("expected positive Fisher-Rao geodesic step size, got %f", rep.FisherRaoStepSize)
	}
}
