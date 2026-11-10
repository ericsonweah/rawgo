package changepoint

import "testing"

func TestDetectChangepointsPELTBOCPDAndCUSUM(t *testing.T) {
	// 3 regimes: [0..10) around 1.0, [10..20) around 6.0, [20..30) around 2.0
	sig := make([]float64, 30)
	for i := 0; i < 10; i++ {
		sig[i] = 1.0 + 0.05*float64(i%3-1)
	}
	for i := 10; i < 20; i++ {
		sig[i] = 6.0 + 0.05*float64(i%3-1)
	}
	for i := 20; i < 30; i++ {
		sig[i] = 2.0 + 0.05*float64(i%3-1)
	}

	res, err := DetectChangepoints(Config{
		Signal:         sig,
		PenaltyBeta:    4.0,
		MinSegLen:      3,
		HazardLambda:   15.0,
		PriorScale:     0.5,
		CUSUMAllowance: 0.5,
		CUSUMThreshold: 2.5,
	})
	if err != nil {
		t.Fatalf("DetectChangepoints failed: %v", err)
	}
	if len(res.Changepoints) != 2 || res.Changepoints[0] != 10 || res.Changepoints[1] != 20 {
		t.Fatalf("expected exact PELT changepoints [10, 20], got %v", res.Changepoints)
	}
	if res.CandidatesPrunedByPELT <= 0 {
		t.Fatalf("expected PELT inequality pruning to prune candidates, got %d", res.CandidatesPrunedByPELT)
	}
	if len(res.CUSUMAlarmIndices) == 0 {
		t.Fatalf("expected CUSUM alarms on regime jump")
	}
}
