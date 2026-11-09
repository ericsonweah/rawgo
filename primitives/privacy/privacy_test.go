package privacy

import "testing"

func TestDifferentialPrivacyKAnonymityAndFederatedAveraging(t *testing.T) {
	acc := NewBudgetAccountant(2.0, 1e-4, 42)

	// 1. Laplace & Gaussian mechanisms + budget enforcement
	v1, err := acc.LaplaceMechanism("count_users", 1000, 1.0, 0.5)
	if err != nil || v1 < 900 || v1 > 1100 {
		t.Fatalf("unexpected LaplaceMechanism result: v=%f err=%v", v1, err)
	}
	hist, err := acc.DPHistogram("tier_hist", map[string]int{"pro": 500, "free": 1200}, 0.5)
	if err != nil || len(hist) != 2 {
		t.Fatalf("DPHistogram failed: %v", err)
	}

	// 2. k-Anonymity & l-Diversity dataset anonymizer
	records := []map[string]any{
		{"email": "a@example.com", "zip": "94107", "age": 31, "diagnosis": "flu"},
		{"email": "b@example.com", "zip": "94109", "age": 34, "diagnosis": "cold"},
		{"email": "c@example.com", "zip": "94102", "age": 38, "diagnosis": "allergy"},
		{"email": "outlier@example.com", "zip": "10001", "age": 72, "diagnosis": "rare"},
	}
	rep := AnonymizeDataset(records, AnonymizeConfig{
		DirectIdentifiers: []string{"email"},
		PrefixMaskFields:  map[string]int{"zip": 3},
		NumericBuckets:    map[string]int{"age": 10},
		QuasiIdentifiers:  []string{"zip", "age"},
		SensitiveField:    "diagnosis",
		K:                 3,
		L:                 2,
	})
	if rep.RecordsOut != 3 || rep.SuppressedRecords != 1 || rep.MinClassSize < 3 || rep.MinLDiversity < 2 {
		t.Fatalf("unexpected k-anonymity report: %+v", rep)
	}
	if _, hasEmail := rep.Records[0]["email"]; hasEmail {
		t.Fatalf("expected direct identifier 'email' suppressed")
	}

	// 3. L2-Clipped DP Federated Averaging
	fed := NewFedAvgCoordinator(5.0, acc)
	res, err := fed.AggregateRound([]ClientUpdate{
		{ClientID: "hospital-1", NumSamples: 100, Weights: []float64{1.0, 2.0}},
		{ClientID: "hospital-2", NumSamples: 100, Weights: []float64{1.2, 1.8}},
		{ClientID: "outlier-node", NumSamples: 50, Weights: []float64{30.0, 40.0}}, // clipped to norm 5.0
	}, 0.5, 1e-5)
	if err != nil {
		t.Fatalf("AggregateRound failed: %v", err)
	}
	if res.ClippedClients != 1 || len(res.GlobalWeights) != 2 {
		t.Fatalf("unexpected federated averaging result: %+v", res)
	}

	// Exhaust remaining budget and verify ErrPrivacyBudgetExceeded
	if _, err := acc.LaplaceMechanism("over_budget", 50, 1.0, 5.0); err != ErrPrivacyBudgetExceeded {
		t.Fatalf("expected ErrPrivacyBudgetExceeded, got %v", err)
	}
}
