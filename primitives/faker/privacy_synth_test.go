package faker

import "testing"

func TestSynthesizePrivateCohort(t *testing.T) {
	cohort := SynthesizePrivateCohort([]map[string]any{
		{"name": "Alice", "zip": "94107", "age": 32, "salary": 120000.0},
		{"name": "Bob", "zip": "94109", "age": 36, "salary": 125000.0},
		{"name": "Outlier", "zip": "10001", "age": 65, "salary": 200000.0},
	}, DPSyntheticSpec{
		Seed:            77,
		Epsilon:         1.5,
		KAnonymity:      2,
		DirectDrop:      []string{"name"},
		ZipPrefixLength: 3,
		AgeBucketWidth:  10,
	})
	if len(cohort) != 2 {
		t.Fatalf("expected 2 k-anonymous cohort records, got %d", len(cohort))
	}
	if _, hasName := cohort[0]["name"]; hasName {
		t.Fatalf("expected direct identifier 'name' dropped")
	}
	if cohort[0]["zip"] != "941**" || cohort[0]["age_bucket"] != "[30-39]" {
		t.Fatalf("unexpected generalized quasi-identifiers: %+v", cohort[0])
	}
}
