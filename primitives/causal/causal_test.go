package causal

import (
	"math"
	"testing"
)

func TestCausalDAGBackdoorCriterionSimpsonsParadoxFrontdoorAndPropensityATE(t *testing.T) {
	// 1. Causal DAG d-separation and Pearl's Backdoor Criterion:
	// Z (Severity) -> T (Treatment), Z -> Y (Recovery), T -> M (DosageMediator) -> Y
	dag := NewCausalDAG()
	dag.AddEdge("Z", "T")
	dag.AddEdge("Z", "Y")
	dag.AddEdge("T", "M")
	dag.AddEdge("M", "Y")

	if !dag.VerifyBackdoorCriterion("T", "Y", []string{"Z"}) {
		t.Fatalf("expected {Z} to satisfy Pearl's Backdoor Criterion for (T, Y)")
	}
	if dag.VerifyBackdoorCriterion("T", "Y", []string{"M"}) {
		t.Fatalf("expected descendant {M} NOT to satisfy Backdoor Criterion for (T, Y)")
	}
	if dag.VerifyBackdoorCriterion("T", "Y", nil) {
		t.Fatalf("expected empty set NOT to block backdoor path T <- Z -> Y")
	}

	// 2. Simpson's Paradox resolution via Pearl's Backdoor Adjustment:
	// True causal effect in BOTH strata is +0.20 (+20%), but Z=severe patients overwhelmingly receive T=1:
	// Mild (Z="mild"):
	//   T=0: 40 units with E[Y]=0.70; T=1: 10 units with E[Y]=0.90 (effect = +0.20)
	// Severe (Z="severe"):
	//   T=0: 10 units with E[Y]=0.20; T=1: 40 units with E[Y]=0.40 (effect = +0.20)
	// Naive observational difference:
	//   E[Y|T=1] = (10*0.90 + 40*0.40)/50 = 25/50 = 0.50
	//   E[Y|T=0] = (40*0.70 + 10*0.20)/50 = 30/50 = 0.60
	//   Naive diff = 0.50 - 0.60 = -0.10 (wrong sign due to confounding!)
	//   Backdoor ATE = 0.5*(0.90 - 0.70) + 0.5*(0.40 - 0.20) = +0.20!
	var records []DiscreteRecord
	for i := 0; i < 40; i++ {
		records = append(records, DiscreteRecord{Stratum: "mild", Treatment: 0, Mediator: 0, Outcome: 0.70})
	}
	for i := 0; i < 10; i++ {
		records = append(records, DiscreteRecord{Stratum: "mild", Treatment: 1, Mediator: 1, Outcome: 0.90})
	}
	for i := 0; i < 10; i++ {
		records = append(records, DiscreteRecord{Stratum: "severe", Treatment: 0, Mediator: 0, Outcome: 0.20})
	}
	for i := 0; i < 40; i++ {
		records = append(records, DiscreteRecord{Stratum: "severe", Treatment: 1, Mediator: 1, Outcome: 0.40})
	}

	bdRes, err := EstimateBackdoorATE(records)
	if err != nil {
		t.Fatalf("EstimateBackdoorATE failed: %v", err)
	}
	if !bdRes.SimpsonsReversal || math.Abs(bdRes.NaiveObservationalDiff - -0.10) > 1e-9 || math.Abs(bdRes.CausalBackdoorATE-0.20) > 1e-9 {
		t.Fatalf("expected Simpson's reversal (naive=-0.10, backdoor=+0.20), got %+v", bdRes)
	}

	// 3. Continuous Propensity-Score IPW & Matching ATE with true treatment effect = +3.0:
	// Y = 3.0*T - 4.0*X, where X ~ [-1, 1] and T=1 is much more likely when X > 0 (so naive ATE < 0!)
	var samples []ContinuousSample
	for i := 0; i < 80; i++ {
		x := -1.0 + 2.0*float64(i)/79.0
		p := 1.0 / (1.0 + math.Exp(-2.5*x))
		tVal := 0
		if (float64((i*7)%10)+0.5)/10.0 < p {
			tVal = 1
		}
		y := 3.0*float64(tVal) - 4.0*x
		samples = append(samples, ContinuousSample{
			Covariates: []float64{x},
			Treatment:  tVal,
			Outcome:    y,
		})
	}
	propRes, err := EstimatePropensityATE(samples)
	if err != nil {
		t.Fatalf("EstimatePropensityATE failed: %v", err)
	}
	if math.Abs(propRes.MatchedATE-3.0) >= math.Abs(propRes.NaiveATE-3.0) || math.Abs(propRes.MatchedATE-3.0) > 0.6 {
		t.Fatalf("expected MatchedATE near +3.0 (closer than NaiveATE=%.3f), got Matched=%.3f IPW=%.3f", propRes.NaiveATE, propRes.MatchedATE, propRes.IPWATE)
	}
}
