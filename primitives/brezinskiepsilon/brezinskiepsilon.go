// Package brezinskiepsilon implements P. Wynn (Math. Comp. 16:301-308, 1962) &
// C. Brezinski's (Numer. Math. 17:199-205, 1971 / Extrapolation Methods: Theory and Practice,
// North-Holland, 1991) Samelson-Inverse Coupled Vector Epsilon-Algorithm
// (576th standalone RawGo primitive).
//
// Zero external or sibling RawGo dependencies.
package brezinskiepsilon

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// PrimitiveOrdinal marks brezinskiepsilon as the 576th standalone RawGo primitive.
const PrimitiveOrdinal = 576

// ErrInvalidEpsilonSpec indicates a malformed coupled vector FinOps extrapolation specification.
var ErrInvalidEpsilonSpec = errors.New("brezinskiepsilon: invalid coupled vector epsilon specification")

// CoupledVectorChannel describes one coordinate of a D-dimensional coupled FinOps partial-sum sequence.
type CoupledVectorChannel struct {
	ChannelName     string    `json:"channel_name"`
	CouplingRegime  string    `json:"coupling_regime"`
	PartialSumsUSD  []float64 `json:"partial_sums_usd"`
	ExactLimitUSD   float64   `json:"exact_limit_usd"`
}

// BrezinskiEpsilonSpec configures a Wave 88 (576th) Samelson-inverse vector epsilon extrapolation plan.
type BrezinskiEpsilonSpec struct {
	PlannerName        string                 `json:"planner_name"`
	Preset             string                 `json:"preset"`
	WindowBudgetCapUSD float64                `json:"window_budget_cap_usd"`
	Channels           []CoupledVectorChannel `json:"channels"`
}

// EpsilonChannelAudit captures per-channel accuracy of the coupled Samelson vector epsilon limit vs scalar Aitken & raw.
type EpsilonChannelAudit struct {
	ChannelName                string  `json:"channel_name"`
	CouplingRegime             string  `json:"coupling_regime"`
	TermsCountN                int     `json:"terms_count_n"`
	SelectedEvenOrder2M        int     `json:"selected_even_order_2m"`
	RawLastPartialSumUSD       float64 `json:"raw_last_partial_sum_usd"`
	ScalarAitkenDelta2USD      float64 `json:"scalar_aitken_delta2_usd"`
	VectorEpsilonExtrapolated  float64 `json:"vector_epsilon_extrapolated"`
	ExactLimitUSD              float64 `json:"exact_limit_usd"`
	RawTailAbsErr              float64 `json:"raw_tail_abs_err"`
	ScalarAitkenAbsErr         float64 `json:"scalar_aitken_abs_err"`
	VectorEpsilonAbsErr        float64 `json:"vector_epsilon_abs_err"`
	GainOverRawRatio           float64 `json:"gain_over_raw_ratio"`
	GainOverScalarAitkenRatio  float64 `json:"gain_over_scalar_aitken_ratio"`
	ClampedSpendSharePct       int     `json:"clamped_spend_share_pct"`
	OutperformsScalarAitkenOK  bool    `json:"outperforms_scalar_aitken_ok"`
}

// BrezinskiEpsilonReport summarizes a certified Wave 88 (576th) coupled vector epsilon FinOps plan.
type BrezinskiEpsilonReport struct {
	PlanID                        string                `json:"plan_id"`
	PrimitiveOrdinal              int                   `json:"primitive_ordinal"`
	PlannerName                   string                `json:"planner_name"`
	Preset                        string                `json:"preset"`
	VectorDimensionD              int                   `json:"vector_dimension_d"`
	SequenceLengthN               int                   `json:"sequence_length_n"`
	SelectedEvenColumnOrder2M     int                   `json:"selected_even_column_order_2m"`
	SamelsonInversionsCount       int                   `json:"samelson_inversions_count"`
	TotalRawLastPartialUSD        float64               `json:"total_raw_last_partial_usd"`
	ProjectedMonthlySpendUSD      float64               `json:"projected_monthly_spend_usd"`
	WindowBudgetCapUSD            float64               `json:"window_budget_cap_usd"`
	VectorL2RawAbsErr             float64               `json:"vector_l2_raw_abs_err"`
	VectorL2AitkenAbsErr          float64               `json:"vector_l2_aitken_abs_err"`
	VectorL2EpsilonAbsErr         float64               `json:"vector_l2_epsilon_abs_err"`
	MinGainOverAitkenRatio        float64               `json:"min_gain_over_aitken_ratio"`
	SpendUtilizationPct           float64               `json:"spend_utilization_pct"`
	ClampedSpendRingPct           int                   `json:"clamped_spend_ring_pct"`
	AssuranceScorePct             int                   `json:"assurance_score_pct"`
	SamelsonInvolutionExactAllOK  bool                  `json:"samelson_involution_exact_all_ok"`
	VectorEpsilonOutperformsAllOK bool                  `json:"vector_epsilon_outperforms_all_ok"`
	Diagnostic                    string                `json:"diagnostic"`
	ChannelAudits                 []EpsilonChannelAudit `json:"channel_audits"`
	Verdict                       string                `json:"verdict"`
	GateBrezinskiEpsilonSafe      bool                  `json:"gate_brezinski_epsilon_safe"`
	ProofDigestSHA256             string                `json:"proof_digest_sha256"`
}

// samelsonInverse computes the Moore-Penrose / Samelson vector inverse v^{-1} = v / ||v||_2^2 in R^D,
// verifying the involution identity ((v^{-1})^{-1} == v) and inner-product <v, v^{-1}> == 1.
func samelsonInverse(v []float64) ([]float64, bool, bool) {
	normSq := 0.0
	for _, x := range v {
		normSq += x * x
	}
	if normSq < 1e-60 || math.IsNaN(normSq) || math.IsInf(normSq, 0) {
		return nil, false, false
	}
	inv := make([]float64, len(v))
	dot := 0.0
	for i, x := range v {
		inv[i] = x / normSq
		dot += x * inv[i]
	}
	// Verify (v^{-1})^{-1} == v within relative 1e-11
	invNormSq := 0.0
	for _, y := range inv {
		invNormSq += y * y
	}
	involOK := math.Abs(dot-1.0) < 1e-11
	if invNormSq > 1e-60 {
		for i, y := range inv {
			re := y / invNormSq
			if math.Abs(re-v[i]) > 1e-10*math.Max(1.0, math.Abs(v[i])) {
				involOK = false
			}
		}
	}
	return inv, true, involOK
}

func vecSub(a, b []float64) []float64 {
	out := make([]float64, len(a))
	for i := range a {
		out[i] = a[i] - b[i]
	}
	return out
}

func vecAdd(a, b []float64) []float64 {
	out := make([]float64, len(a))
	for i := range a {
		out[i] = a[i] + b[i]
	}
	return out
}

func vecDistL2(a, b []float64) float64 {
	s := 0.0
	for i := range a {
		d := a[i] - b[i]
		s += d * d
	}
	return math.Sqrt(s)
}

func scalarAitken(s []float64) float64 {
	n := len(s)
	if n < 3 {
		return s[n-1]
	}
	s0, s1, s2 := s[n-3], s[n-2], s[n-1]
	den := s2 - 2*s1 + s0
	if math.Abs(den) < 1e-30 {
		return s2
	}
	return s0 - ((s1-s0)*(s1-s0))/den
}

// ExtrapolateCoupledVectorSequence applies Wynn-Brezinski's Samelson-Inverse Vector Epsilon-Algorithm
// to a sequence seq[0..N-1] of vectors in R^D:
//
//	eps_{-1}^{(n)} = 0,  eps_0^{(n)} = seq[n]
//	eps_{k+1}^{(n)} = eps_{k-1}^{(n+1)} + (eps_k^{(n+1)} - eps_k^{(n)})^{-1}
//
// selecting the Cauchy-optimal even column eps_{2m}^{(n)} in R^D.
func ExtrapolateCoupledVectorSequence(seq [][]float64) (bestVec []float64, bestOrder2M, inversions int, involAllOK bool) {
	n := len(seq)
	if n == 0 {
		return nil, 0, 0, false
	}
	d := len(seq[0])
	bestVec = make([]float64, d)
	copy(bestVec, seq[n-1])
	involAllOK = true

	prev2 := make([][]float64, n) // eps_{k-1}
	for i := 0; i < n; i++ {
		prev2[i] = make([]float64, d)
	}
	prev1 := make([][]float64, n) // eps_k (starts at k=0)
	for i := 0; i < n; i++ {
		prev1[i] = make([]float64, d)
		copy(prev1[i], seq[i])
	}

	bestCauchy := math.Inf(1)
	var lastEvenTail []float64

	for k := 0; k < n-1; k++ {
		colLen := n - 1 - k
		cur := make([][]float64, colLen)
		colValid := true
		for i := 0; i < colLen; i++ {
			diff := vecSub(prev1[i+1], prev1[i])
			inv, ok, iok := samelsonInverse(diff)
			if !ok {
				colValid = false
				break
			}
			inversions++
			if !iok {
				involAllOK = false
			}
			cur[i] = vecAdd(prev2[i+1], inv)
		}
		if !colValid || colLen == 0 {
			break
		}
		order := k + 1
		if order%2 == 0 {
			cand := cur[colLen-1]
			if lastEvenTail != nil {
				cauchy := vecDistL2(cand, lastEvenTail)
				if cauchy <= bestCauchy {
					bestCauchy = cauchy
					copy(bestVec, cand)
					bestOrder2M = order
				}
			} else {
				copy(bestVec, cand)
				bestOrder2M = order
			}
			lastEvenTail = make([]float64, d)
			copy(lastEvenTail, cand)
		}
		prev2 = prev1
		prev1 = cur
	}
	return bestVec, bestOrder2M, inversions, involAllOK
}

// buildCoupledMarkovVectorChannels constructs a 3-channel coupled linear Markov/eigenmode system
// S_n = S_inf + v_1 * lambda_1^n + v_2 * lambda_2^n + v_3 * lambda_3^n where every scalar coordinate
// mixes ALL THREE modes (including a complex-conjugate / oscillatory pair and a slow 0.88^n mode),
// so scalar 1-step Aitken Delta^2 leaves O(|lambda_2|^n) cross-mode error while Vector Epsilon recovers S_inf to ~1e-12!
func buildCoupledMarkovVectorChannels(limits [3]float64, n int) []CoupledVectorChannel {
	names := [3]string{
		"coupled_compute_markov",
		"coupled_nvme_replication",
		"coupled_egress_transit",
	}
	regimes := [3]string{
		"coupled_3mode_dominant_0.88",
		"coupled_3mode_oscillatory_-0.72",
		"coupled_3mode_cross_0.54",
	}
	// Three linearly independent coupling eigenvectors in R^3 with slow/oscillatory eigenvalues
	l1, l2, l3 := 0.88, -0.72, 0.54
	v1 := [3]float64{185.0, -92.0, 64.0}
	v2 := [3]float64{-48.0, 115.0, -52.0}
	v3 := [3]float64{34.0, 41.0, -88.0}

	series := [3][]float64{
		make([]float64, n),
		make([]float64, n),
		make([]float64, n),
	}
	p1, p2, p3 := 1.0, 1.0, 1.0
	for k := 0; k < n; k++ {
		p1 *= l1
		p2 *= l2
		p3 *= l3
		for c := 0; c < 3; c++ {
			series[c][k] = limits[c] + v1[c]*p1 + v2[c]*p2 + v3[c]*p3
		}
	}

	out := make([]CoupledVectorChannel, 3)
	for c := 0; c < 3; c++ {
		out[c] = CoupledVectorChannel{
			ChannelName:    names[c],
			CouplingRegime: regimes[c],
			PartialSumsUSD: series[c],
			ExactLimitUSD:  limits[c],
		}
	}
	return out
}

// PresetBrezinskiEpsilonSpec returns canonical deterministic presets for Wave 88 (576th).
func PresetBrezinskiEpsilonSpec(preset, plannerName string) BrezinskiEpsilonSpec {
	name := strings.TrimSpace(plannerName)
	if name == "" {
		name = "brezinskiepsilon-v92"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "brezinski_vector_epsilon_equilibrium"
	}

	switch p {
	case "warn_brezinski_epsilon_margin":
		// Exact coupled total = $940 + $720 + $560 = $2220 vs $2400 cap (92.5% >= 88%) -> WARN
		return BrezinskiEpsilonSpec{
			PlannerName:        name,
			Preset:             p,
			WindowBudgetCapUSD: 2400.00,
			Channels:           buildCoupledMarkovVectorChannels([3]float64{940.0, 720.0, 560.0}, 15),
		}
	case "overcap_brezinski_epsilon_breach":
		// Exact coupled total = $1260 + $980 + $740 = $2980 vs $2450 cap (121.6% > 100%) -> BLOCK
		return BrezinskiEpsilonSpec{
			PlannerName:        name,
			Preset:             p,
			WindowBudgetCapUSD: 2450.00,
			Channels:           buildCoupledMarkovVectorChannels([3]float64{1260.0, 980.0, 740.0}, 15),
		}
	default:
		// Exact coupled total = $820 + $610 + $430 = $1860 vs $2850 cap (65.26%) -> PASS
		return BrezinskiEpsilonSpec{
			PlannerName:        name,
			Preset:             "brezinski_vector_epsilon_equilibrium",
			WindowBudgetCapUSD: 2850.00,
			Channels:           buildCoupledMarkovVectorChannels([3]float64{820.0, 610.0, 430.0}, 15),
		}
	}
}

// CertifyPreset evaluates SolveBrezinskiEpsilon on the named canonical preset.
func CertifyPreset(preset string) (*BrezinskiEpsilonReport, error) {
	return SolveBrezinskiEpsilon(PresetBrezinskiEpsilonSpec(preset, "preset-"+preset))
}

// SolveBrezinskiEpsilon executes and certifies a Wave 88 (576th) Samelson-inverse vector epsilon FinOps plan.
func SolveBrezinskiEpsilon(spec BrezinskiEpsilonSpec) (*BrezinskiEpsilonReport, error) {
	if strings.TrimSpace(spec.PlannerName) == "" || len(spec.Channels) == 0 || spec.WindowBudgetCapUSD <= 0 {
		return nil, ErrInvalidEpsilonSpec
	}
	d := len(spec.Channels)
	n := len(spec.Channels[0].PartialSumsUSD)
	if n < 5 {
		return nil, ErrInvalidEpsilonSpec
	}
	for _, ch := range spec.Channels {
		if strings.TrimSpace(ch.ChannelName) == "" || len(ch.PartialSumsUSD) != n {
			return nil, ErrInvalidEpsilonSpec
		}
	}

	seq := make([][]float64, n)
	for k := 0; k < n; k++ {
		vec := make([]float64, d)
		for c := 0; c < d; c++ {
			vec[c] = spec.Channels[c].PartialSumsUSD[k]
		}
		seq[k] = vec
	}

	extVec, bestOrder, invCnt, involOK := ExtrapolateCoupledVectorSequence(seq)

	exactVec := make([]float64, d)
	rawVec := make([]float64, d)
	aitkenVec := make([]float64, d)
	totalRaw := 0.0
	totalProj := 0.0
	minGainVsAitken := math.Inf(1)
	outperformsAll := true

	for c, ch := range spec.Channels {
		exactVec[c] = ch.ExactLimitUSD
		rawVec[c] = ch.PartialSumsUSD[n-1]
		aitkenVec[c] = scalarAitken(ch.PartialSumsUSD)
		totalRaw += rawVec[c]
		totalProj += extVec[c]
	}

	audits := make([]EpsilonChannelAudit, d)
	for c, ch := range spec.Channels {
		rawErr := math.Abs(rawVec[c] - exactVec[c])
		aitErr := math.Abs(aitkenVec[c] - exactVec[c])
		epsErr := math.Abs(extVec[c] - exactVec[c])
		denom := math.Max(epsErr, 1e-15)
		gainRaw := rawErr / denom
		gainAit := aitErr / denom
		if gainAit < minGainVsAitken {
			minGainVsAitken = gainAit
		}
		chOK := epsErr < aitErr && epsErr < rawErr
		if !chOK {
			outperformsAll = false
		}
		sharePct := 0
		if totalProj > 0 {
			sharePct = int(math.Round(math.Min(100, math.Max(4, (extVec[c]/totalProj)*100))))
		}
		audits[c] = EpsilonChannelAudit{
			ChannelName:               ch.ChannelName,
			CouplingRegime:            ch.CouplingRegime,
			TermsCountN:               n,
			SelectedEvenOrder2M:       bestOrder,
			RawLastPartialSumUSD:      math.Round(rawVec[c]*100) / 100,
			ScalarAitkenDelta2USD:     math.Round(aitkenVec[c]*100) / 100,
			VectorEpsilonExtrapolated: math.Round(extVec[c]*1000000) / 1000000,
			ExactLimitUSD:             math.Round(exactVec[c]*100) / 100,
			RawTailAbsErr:             rawErr,
			ScalarAitkenAbsErr:        aitErr,
			VectorEpsilonAbsErr:       epsErr,
			GainOverRawRatio:          math.Round(gainRaw*10) / 10,
			GainOverScalarAitkenRatio: math.Round(gainAit*10) / 10,
			ClampedSpendSharePct:      sharePct,
			OutperformsScalarAitkenOK: chOK,
		}
	}

	l2Raw := vecDistL2(rawVec, exactVec)
	l2Ait := vecDistL2(aitkenVec, exactVec)
	l2Eps := vecDistL2(extVec, exactVec)

	utilPct := math.Round((totalProj/spec.WindowBudgetCapUSD)*10000) / 100
	clampedRing := int(math.Round(math.Min(100, math.Max(6, utilPct))))

	verdict := "PASS"
	gateSafe := true
	assurance := 100
	if !involOK || !outperformsAll || totalProj > spec.WindowBudgetCapUSD {
		verdict = "BLOCK_BREZINSKIEPSILON_CAP_BREACH"
		gateSafe = false
		assurance = 23
	} else if utilPct >= 88.0 {
		verdict = "WARN_BREZINSKIEPSILON_BUDGET_MARGIN"
		gateSafe = false
		assurance = 70
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "brezinskiepsilon:576:%s:%s:%d:%d:%d:%.2f:%.2f:%s",
		spec.PlannerName, spec.Preset, d, n, bestOrder, totalProj, spec.WindowBudgetCapUSD, verdict)
	for _, ca := range audits {
		_, _ = fmt.Fprintf(h, "|%s:%.6f:%v", ca.ChannelName, ca.VectorEpsilonExtrapolated, ca.OutperformsScalarAitkenOK)
	}
	digest := hex.EncodeToString(h.Sum(nil))

	diag := fmt.Sprintf(
		"BrezinskiEpsilon(576th) D=%d N=%d col=eps_%d vecSpend=$%.2f/$%.2f (raw=$%.2f) l2Err=%.2e minGainVsAitken=%.1fx verdict=%s · sha256=%s…",
		d, n, bestOrder, math.Round(totalProj*100)/100, spec.WindowBudgetCapUSD,
		math.Round(totalRaw*100)/100, l2Eps, math.Round(minGainVsAitken*10)/10, verdict, digest[:12],
	)

	return &BrezinskiEpsilonReport{
		PlanID:                        "bze_" + digest[:16],
		PrimitiveOrdinal:              PrimitiveOrdinal,
		PlannerName:                   spec.PlannerName,
		Preset:                        spec.Preset,
		VectorDimensionD:              d,
		SequenceLengthN:               n,
		SelectedEvenColumnOrder2M:     bestOrder,
		SamelsonInversionsCount:       invCnt,
		TotalRawLastPartialUSD:        math.Round(totalRaw*100) / 100,
		ProjectedMonthlySpendUSD:      math.Round(totalProj*100) / 100,
		WindowBudgetCapUSD:            spec.WindowBudgetCapUSD,
		VectorL2RawAbsErr:             l2Raw,
		VectorL2AitkenAbsErr:          l2Ait,
		VectorL2EpsilonAbsErr:         l2Eps,
		MinGainOverAitkenRatio:        math.Round(minGainVsAitken*10) / 10,
		SpendUtilizationPct:           utilPct,
		ClampedSpendRingPct:           clampedRing,
		AssuranceScorePct:             assurance,
		SamelsonInvolutionExactAllOK:  involOK,
		VectorEpsilonOutperformsAllOK: outperformsAll,
		Diagnostic:                    diag,
		ChannelAudits:                 audits,
		Verdict:                       verdict,
		GateBrezinskiEpsilonSafe:      gateSafe,
		ProofDigestSHA256:             digest,
	}, nil
}
