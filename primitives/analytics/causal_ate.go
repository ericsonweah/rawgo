// Origin: github.com/ericsonweah/rawgo/primitives/causal (Stratified Backdoor Causal ATE & Simpson's Paradox Detector)
package analytics

import "errors"

// ConfoundedObservation represents an analytics event with Stratum (confounder), Treatment (0/1), and Outcome.
type ConfoundedObservation struct {
	Stratum   string  `json:"stratum"`
	Treatment int     `json:"treatment"`
	Outcome   float64 `json:"outcome"`
}

// CausalAttributionReport compares naive observational lift against Pearl's backdoor-adjusted ATE.
type CausalAttributionReport struct {
	NaiveLift         float64 `json:"naive_lift"`
	BackdoorCausalATE float64 `json:"backdoor_causal_ate"`
	SimpsonsParadox   bool    `json:"simpsons_paradox"`
	StrataCount       int     `json:"strata_count"`
}

// ComputeBackdoorCausalAttribution computes Pearl's backdoor-adjusted Average Treatment Effect
// across strata and detects Simpson's Paradox reversals in product/funnel experiments.
func ComputeBackdoorCausalAttribution(obs []ConfoundedObservation) (*CausalAttributionReport, error) {
	n := len(obs)
	if n == 0 {
		return nil, errors.New("analytics: empty causal observation set")
	}
	type stat struct {
		sum1, sum0 float64
		cnt1, cnt0 int
		tot        int
	}
	byStratum := make(map[string]*stat)
	var allSum1, allSum0 float64
	var allCnt1, allCnt0 int

	for _, o := range obs {
		st, ok := byStratum[o.Stratum]
		if !ok {
			st = &stat{}
			byStratum[o.Stratum] = st
		}
		st.tot++
		if o.Treatment == 1 {
			st.sum1 += o.Outcome
			st.cnt1++
			allSum1 += o.Outcome
			allCnt1++
		} else {
			st.sum0 += o.Outcome
			st.cnt0++
			allSum0 += o.Outcome
			allCnt0++
		}
	}
	if allCnt1 == 0 || allCnt0 == 0 {
		return nil, errors.New("analytics: missing treatment or control observations")
	}
	naive := (allSum1 / float64(allCnt1)) - (allSum0 / float64(allCnt0))

	var do1, do0 float64
	for _, st := range byStratum {
		if st.cnt1 == 0 || st.cnt0 == 0 {
			return nil, errors.New("analytics: positivity violation in stratum")
		}
		pz := float64(st.tot) / float64(n)
		do1 += (st.sum1 / float64(st.cnt1)) * pz
		do0 += (st.sum0 / float64(st.cnt0)) * pz
	}
	ate := do1 - do0

	return &CausalAttributionReport{
		NaiveLift:         naive,
		BackdoorCausalATE: ate,
		SimpsonsParadox:   (naive*ate < 0),
		StrataCount:       len(byStratum),
	}, nil
}
