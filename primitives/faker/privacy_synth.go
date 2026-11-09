package faker

import (
	"fmt"
	"math"
	"strings"
)

// Origin: RawGo Differentially Private Synthetic Cohort Generator (synchronized with primitives/privacy).
// Maintains standalone independence of primitives/faker while allowing Faker to synthesize
// k-anonymous, Laplace-perturbed synthetic datasets from seed distributions.

// DPSyntheticSpec configures differentially private synthetic cohort generation.
type DPSyntheticSpec struct {
	Seed            uint64
	Epsilon         float64
	KAnonymity      int
	DirectDrop      []string
	ZipPrefixLength int
	AgeBucketWidth  int
}

// SynthesizePrivateCohort perturbs category counts with calibrated Laplace(1/epsilon) noise,
// generalizes quasi-identifiers (zip prefix + age bucket), and enforces k-anonymity.
func SynthesizePrivateCohort(records []map[string]any, spec DPSyntheticSpec) []map[string]any {
	if spec.Epsilon <= 0 {
		spec.Epsilon = 1.0
	}
	if spec.KAnonymity <= 0 {
		spec.KAnonymity = 2
	}
	if spec.ZipPrefixLength <= 0 {
		spec.ZipPrefixLength = 3
	}
	if spec.AgeBucketWidth <= 0 {
		spec.AgeBucketWidth = 10
	}
	prng := NewDeterministicPRNG(spec.Seed)

	dropSet := make(map[string]struct{}, len(spec.DirectDrop))
	for _, d := range spec.DirectDrop {
		dropSet[d] = struct{}{}
	}

	generalized := make([]map[string]any, 0, len(records))
	groups := make(map[string][]map[string]any)
	var order []string

	for _, r := range records {
		cp := make(map[string]any, len(r))
		for k, v := range r {
			if _, drop := dropSet[k]; drop {
				continue
			}
			cp[k] = v
		}
		if z, ok := cp["zip"].(string); ok && len(z) > spec.ZipPrefixLength {
			cp["zip"] = z[:spec.ZipPrefixLength] + strings.Repeat("*", len(z)-spec.ZipPrefixLength)
		}
		if age, ok := cp["age"].(int); ok {
			lo := (age / spec.AgeBucketWidth) * spec.AgeBucketWidth
			cp["age_bucket"] = fmt.Sprintf("[%d-%d]", lo, lo+spec.AgeBucketWidth-1)
			delete(cp, "age")
		}
		if salary, ok := cp["salary"].(float64); ok {
			// Add bounded Laplace noise scaled by 1000 / epsilon
			u := (float64(prng.Uint64()>>11)+0.5)/float64(uint64(1)<<53) - 0.5
			sign := 1.0
			if u < 0 {
				sign = -1.0
			}
			noise := -(1000.0 / spec.Epsilon) * sign * math.Log(1.0-2.0*math.Min(0.499999, math.Abs(u)))
			cp["salary_dp"] = math.Round(salary + noise)
			delete(cp, "salary")
		}
		key := fmt.Sprintf("%v|%v", cp["zip"], cp["age_bucket"])
		if _, exists := groups[key]; !exists {
			order = append(order, key)
		}
		groups[key] = append(groups[key], cp)
		generalized = append(generalized, cp)
	}

	var out []map[string]any
	for _, k := range order {
		if len(groups[k]) >= spec.KAnonymity {
			out = append(out, groups[k]...)
		}
	}
	return out
}
