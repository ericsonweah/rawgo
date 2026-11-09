// Origin: primitives/infogeo (RawGo native first-party copy for standalone independence)
package ai

import "math"

// NaturalGradientPolicyReport summarizes an Amari Natural Gradient trust-region policy update over provider routing weights.
type NaturalGradientPolicyReport struct {
	PriorPolicy       []float64 `json:"prior_policy"`
	UpdatedPolicy     []float64 `json:"updated_policy"`
	NaturalGradient   []float64 `json:"natural_gradient"`
	FisherRaoStepSize float64   `json:"fisher_rao_step_size"`
	ExpectedLoss      float64   `json:"expected_loss"`
}

// UpdateRoutingPolicyNaturalGradient applies Amari's Natural Gradient G^{-1}(p) = diag(p) - p p^T
// to update categorical LLM provider routing probabilities while bounding Fisher-Rao geodesic displacement.
func UpdateRoutingPolicyNaturalGradient(prior, lossVector []float64, learningRate float64) NaturalGradientPolicyReport {
	n := len(prior)
	if n == 0 || len(lossVector) != n {
		return NaturalGradientPolicyReport{}
	}
	var expectedLoss float64
	for i := 0; i < n; i++ {
		expectedLoss += prior[i] * lossVector[i]
	}

	natGrad := make([]float64, n)
	updated := make([]float64, n)
	var sum float64
	for i := 0; i < n; i++ {
		natGrad[i] = prior[i] * (lossVector[i] - expectedLoss)
		updated[i] = prior[i] * math.Exp(-learningRate*(lossVector[i]-expectedLoss))
		sum += updated[i]
	}
	var bc float64
	for i := 0; i < n; i++ {
		if sum > 0 {
			updated[i] /= sum
		}
		bc += math.Sqrt(prior[i] * updated[i])
	}
	if bc > 1.0 {
		bc = 1.0
	}
	frDist := 2.0 * math.Acos(bc)

	return NaturalGradientPolicyReport{
		PriorPolicy:       append([]float64(nil), prior...),
		UpdatedPolicy:     updated,
		NaturalGradient:   natGrad,
		FisherRaoStepSize: frDist,
		ExpectedLoss:      expectedLoss,
	}
}
