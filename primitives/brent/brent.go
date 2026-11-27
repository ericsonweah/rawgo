package brent

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// BrentTierChannelSpec defines one cloud commitment channel optimized via Brent parabolic-golden 1D minimization + Dekker-Brent break-even root finding.
type BrentTierChannelSpec struct {
	ChannelName       string  `json:"channel_name"`
	BracketLow        float64 `json:"bracket_low"`
	BracketHigh       float64 `json:"bracket_high"`
	LinearRateUSD     float64 `json:"linear_rate_usd"`
	ShortfallScaleUSD float64 `json:"shortfall_scale_usd"`
	DecayRate         float64 `json:"decay_rate"`
	CuspAsymmetryUSD  float64 `json:"cusp_asymmetry_usd"`
	CuspCenter        float64 `json:"cusp_center"`
}

// BrentSpec configures Brent safeguarded parabolic-golden minimization and Dekker-Brent Zeroin equilibrium solving.
type BrentSpec struct {
	SolverName         string                 `json:"solver_name"`
	Preset             string                 `json:"preset"`
	Channels           []BrentTierChannelSpec `json:"channels"`
	HourlyBudgetCapUSD float64                `json:"hourly_budget_cap_usd"`
	BracketTolerance   float64                `json:"bracket_tolerance"`
}

// BrentChannelItem reports Brent 1D minimizer x*, Dekker-Brent break-even root, and parabolic vs golden step counts.
type BrentChannelItem struct {
	ChannelName        string  `json:"channel_name"`
	OptimalUnits       float64 `json:"optimal_units"`
	BreakEvenUnitsRoot float64 `json:"break_even_units_root"`
	OptimalCostUSD     float64 `json:"optimal_cost_usd"`
	ParabolicSteps     int     `json:"parabolic_steps"`
	GoldenSteps        int     `json:"golden_steps"`
	ClampedSpendBarPct int     `json:"clamped_spend_bar_pct"`
}

// BrentReport captures Brent parabolic-golden minimization and Dekker-Brent Zeroin certificates.
type BrentReport struct {
	PlanID                     string             `json:"plan_id"`
	SolverName                 string             `json:"solver_name"`
	Preset                     string             `json:"preset"`
	ChannelsCount              int                `json:"channels_count"`
	TotalParabolicSteps        int                `json:"total_parabolic_steps"`
	TotalGoldenSectionSteps    int                `json:"total_golden_section_steps"`
	TotalDekkerRootSteps       int                `json:"total_dekker_root_steps"`
	TotalFunctionEvals         int                `json:"total_function_evals"`
	TotalOptimalSpendUSD       float64            `json:"total_optimal_spend_usd"`
	HourlyBudgetCapUSD         float64            `json:"hourly_budget_cap_usd"`
	MaxBracketWidthFinal       float64            `json:"max_bracket_width_final"`
	MaxDekkerRootResidual      float64            `json:"max_dekker_root_residual"`
	SpendUtilizationPct        float64            `json:"spend_utilization_pct"`
	ClampedSpendRingPct        int                `json:"clamped_spend_ring_pct"`
	BracketContractionVerified bool               `json:"bracket_contraction_verified"`
	DekkerZeroinVerified       bool               `json:"dekker_zeroin_verified"`
	StationarityVerified       bool               `json:"stationarity_verified"`
	AssuranceScorePct          int                `json:"assurance_score_pct"`
	Diagnostic                 string             `json:"diagnostic"`
	ChannelResults             []BrentChannelItem `json:"channel_results"`
	Verdict                    string             `json:"verdict"`
	GateBrentSafe              bool               `json:"gate_brent_safe"`
	ProofDigestSHA256          string             `json:"proof_digest_sha256"`
}

// PresetBrentSpec returns deterministic Brent parabolic-golden & Dekker-Brent equilibrium cloud spend presets.
func PresetBrentSpec(preset, solverName string) BrentSpec {
	name := strings.TrimSpace(solverName)
	if name == "" {
		name = "brent-parabolic-equilibrium-v49"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_brent_parabolic_equilibrium_optimal"
	}

	baseChannels := []BrentTierChannelSpec{
		{ChannelName: "committed_gpu_blocks", BracketLow: 0.5, BracketHigh: 14.0, LinearRateUSD: 28.0, ShortfallScaleUSD: 340.0, DecayRate: 0.48, CuspAsymmetryUSD: 0.0, CuspCenter: 5.2},
		{ChannelName: "reserved_arm_cores", BracketLow: 1.0, BracketHigh: 16.0, LinearRateUSD: 15.0, ShortfallScaleUSD: 240.0, DecayRate: 0.42, CuspAsymmetryUSD: 0.0, CuspCenter: 6.6},
		{ChannelName: "cdn_commit_tbps", BracketLow: 0.5, BracketHigh: 12.0, LinearRateUSD: 14.0, ShortfallScaleUSD: 190.0, DecayRate: 0.50, CuspAsymmetryUSD: 0.0, CuspCenter: 4.5},
		{ChannelName: "nvme_iops_pool", BracketLow: 0.5, BracketHigh: 12.0, LinearRateUSD: 16.0, ShortfallScaleUSD: 185.0, DecayRate: 0.46, CuspAsymmetryUSD: 0.0, CuspCenter: 4.6},
	}

	switch p {
	case "cusp_golden_fallback_tight_budget_warn":
		// Nonsmooth V-cusp tariff kink forces safeguarded golden-section fallbacks and places total spend in [86%..98%] of cap!
		cuspChannels := make([]BrentTierChannelSpec, len(baseChannels))
		copy(cuspChannels, baseChannels)
		for i := range cuspChannels {
			cuspChannels[i].CuspAsymmetryUSD = 18.0
			cuspChannels[i].CuspCenter = 3.8 + float64(i)*0.7
		}
		return BrentSpec{
			SolverName:         name,
			Preset:             p,
			Channels:           cuspChannels,
			HourlyBudgetCapUSD: 500.0,
			BracketTolerance:   1e-9,
		}

	case "surge_tariff_unbracketed_or_cap_breach":
		// Surge shortfall scale pushes even the exact Brent minimum above the $450/hr budget cap!
		surge := make([]BrentTierChannelSpec, len(baseChannels))
		copy(surge, baseChannels)
		for i := range surge {
			surge[i].LinearRateUSD *= 1.35
			surge[i].ShortfallScaleUSD *= 1.55
		}
		return BrentSpec{
			SolverName:         name,
			Preset:             p,
			Channels:           surge,
			HourlyBudgetCapUSD: 450.0,
			BracketTolerance:   1e-9,
		}

	default:
		// Smooth convex cloud commitment curves: inverse parabolic interpolation dominates golden-section steps, spend ~74% of $740/hr cap!
		return BrentSpec{
			SolverName:         name,
			Preset:             "certified_brent_parabolic_equilibrium_optimal",
			Channels:           baseChannels,
			HourlyBudgetCapUSD: 740.0,
			BracketTolerance:   1e-9,
		}
	}
}

// SolveBrentEquilibrium executes Brent's 1973 safeguarded parabolic-golden 1D minimizer + Dekker-Brent Zeroin root solver across channels.
func SolveBrentEquilibrium(spec BrentSpec) (*BrentReport, error) {
	n := len(spec.Channels)
	if n == 0 {
		return nil, errors.New("brent: at least 1 channel required")
	}
	for i, ch := range spec.Channels {
		if ch.BracketHigh <= ch.BracketLow || ch.LinearRateUSD <= 0 || ch.DecayRate <= 0 {
			return nil, fmt.Errorf("brent: invalid channel %d (%s)", i, ch.ChannelName)
		}
	}

	tol := spec.BracketTolerance
	if tol <= 0 {
		tol = 1e-9
	}
	capUSD := spec.HourlyBudgetCapUSD
	if capUSD <= 0 {
		capUSD = 740.0
	}
	name := strings.TrimSpace(spec.SolverName)
	if name == "" {
		name = "brent-parabolic-equilibrium-v49"
	}

	totPara, totGold, totDekker, totEvals := 0, 0, 0, 0
	totSpend := 0.0
	maxBrkWidth := 0.0
	maxRootRes := 0.0
	statOK := true
	dekkerOK := true
	brkOK := true

	items := make([]BrentChannelItem, n)

	for i, ch := range spec.Channels {
		costFn := func(x float64) float64 {
			totEvals++
			smooth := ch.LinearRateUSD*x + ch.ShortfallScaleUSD*math.Exp(-ch.DecayRate*x)
			if ch.CuspAsymmetryUSD > 0 {
				diff := x - ch.CuspCenter
				smooth += ch.CuspAsymmetryUSD * math.Sqrt(diff*diff+1e-12)
			}
			return smooth
		}

		xMin, fMin, bWidth, pSteps, gSteps := brentMinimize1D(costFn, ch.BracketLow, ch.BracketHigh, tol)
		totPara += pSteps
		totGold += gSteps
		totSpend += fMin
		if bWidth > maxBrkWidth {
			maxBrkWidth = bWidth
		}
		if bWidth > 1e-5 {
			brkOK = false
		}

		// Verify numerical stationarity at xMin (unless clamped at bracket boundary)
		probeH := 1e-5
		if xMin-probeH >= ch.BracketLow && xMin+probeH <= ch.BracketHigh {
			if costFn(xMin-probeH)+1e-9 < fMin || costFn(xMin+probeH)+1e-9 < fMin {
				statOK = false
			}
		}

		// Dekker-Brent Zeroin root solver: find exact break-even unit level where committed linear spend equals burst shortfall surcharge!
		eqFn := func(x float64) float64 {
			return ch.LinearRateUSD*x - ch.ShortfallScaleUSD*math.Exp(-ch.DecayRate*x)
		}
		xRoot, rRes, rSteps, okRoot := dekkerBrentZeroin(eqFn, 0.01, ch.BracketHigh*2.0, 1e-12)
		totDekker += rSteps
		if !okRoot || rRes > 1e-9 {
			dekkerOK = false
		}
		if rRes > maxRootRes {
			maxRootRes = rRes
		}

		items[i] = BrentChannelItem{
			ChannelName:        ch.ChannelName,
			OptimalUnits:       xMin,
			BreakEvenUnitsRoot: xRoot,
			OptimalCostUSD:     fMin,
			ParabolicSteps:     pSteps,
			GoldenSteps:        gSteps,
		}
	}

	for i := range items {
		pct := int(math.Round((items[i].OptimalCostUSD / capUSD) * 100.0))
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}
		items[i].ClampedSpendBarPct = pct
	}

	utilPct := (totSpend / capUSD) * 100.0
	ringPct := int(math.Round(utilPct))
	if ringPct < 0 {
		ringPct = 0
	}
	if ringPct > 100 {
		ringPct = 100
	}

	verdict := "CERTIFIED_BRENT_SUPERLINEAR_OPTIMAL"
	gateSafe := true
	score := 99
	var diag string

	switch {
	case !brkOK || !statOK || !dekkerOK || totSpend > capUSD+1e-6:
		verdict = "VIOLATED_BRENT_BUDGET_OR_BRACKET_BREACH"
		gateSafe = false
		score = 24
		diag = fmt.Sprintf("Brent spend $%.2f/hr breached $%.2f/hr cap on %s (parabolic=%d, golden=%d, root_res=%.1e).",
			totSpend, capUSD, name, totPara, totGold, maxRootRes)
	case utilPct >= 86.0 || totGold > totPara:
		verdict = "WARN_GOLDEN_FALLBACKS_OR_CAP_TIGHT"
		gateSafe = true
		score = 85
		diag = fmt.Sprintf("Brent safeguarded golden-section fallbacks active or cap tight on %s: $%.2f/$%.2f/hr (%.1f%%, golden=%d, parabolic=%d).",
			name, totSpend, capUSD, utilPct, totGold, totPara)
	default:
		diag = fmt.Sprintf("Brent superlinear parabolic-golden & Dekker-Brent Zeroin certified on %s: $%.2f/$%.2f/hr (parabolic=%d > golden=%d, root_res=%.1e).",
			name, totSpend, capUSD, totPara, totGold, maxRootRes)
	}

	rep := &BrentReport{
		SolverName:                 name,
		Preset:                     spec.Preset,
		ChannelsCount:              n,
		TotalParabolicSteps:        totPara,
		TotalGoldenSectionSteps:    totGold,
		TotalDekkerRootSteps:       totDekker,
		TotalFunctionEvals:         totEvals,
		TotalOptimalSpendUSD:       totSpend,
		HourlyBudgetCapUSD:         capUSD,
		MaxBracketWidthFinal:       maxBrkWidth,
		MaxDekkerRootResidual:      maxRootRes,
		SpendUtilizationPct:        utilPct,
		ClampedSpendRingPct:        ringPct,
		BracketContractionVerified: brkOK,
		DekkerZeroinVerified:       dekkerOK,
		StationarityVerified:       statOK,
		AssuranceScorePct:          score,
		Diagnostic:                 diag,
		ChannelResults:             items,
		Verdict:                    verdict,
		GateBrentSafe:              gateSafe,
	}
	rep.ProofDigestSHA256 = computeBrentDigest(rep)
	rep.PlanID = "brt_" + rep.ProofDigestSHA256[:12]
	return rep, nil
}

func brentMinimize1D(f func(float64) float64, ax, bx, tol float64) (xMin, fMin, finalWidth float64, parabolicSteps, goldenSteps int) {
	const cGold = 0.3819660112501051 // (3 - sqrt(5)) / 2
	const zeps = 1e-12

	a, b := ax, bx
	if a > b {
		a, b = b, a
	}
	x := a + cGold*(b-a)
	w, v := x, x
	fx := f(x)
	fw, fv := fx, fx
	d, e := 0.0, 0.0

	for iter := 0; iter < 120; iter++ {
		xm := 0.5 * (a + b)
		tol1 := tol*math.Abs(x) + zeps
		tol2 := 2.0 * tol1
		if math.Abs(x-xm) <= tol2-0.5*(b-a) {
			break
		}

		useGolden := true
		if math.Abs(e) > tol1 {
			r := (x - w) * (fx - fv)
			q := (x - v) * (fx - fw)
			p := (x-v)*q - (x-w)*r
			q = 2.0 * (q - r)
			if q > 0 {
				p = -p
			}
			q = math.Abs(q)
			etemp := e
			e = d
			if math.Abs(p) < math.Abs(0.5*q*etemp) && p > q*(a-x) && p < q*(b-x) {
				d = p / q
				u := x + d
				if u-a < tol2 || b-u < tol2 {
					if xm >= x {
						d = tol1
					} else {
						d = -tol1
					}
				}
				useGolden = false
				parabolicSteps++
			}
		}
		if useGolden {
			if x >= xm {
				e = a - x
			} else {
				e = b - x
			}
			d = cGold * e
			goldenSteps++
		}

		var u float64
		if math.Abs(d) >= tol1 {
			u = x + d
		} else if d >= 0 {
			u = x + tol1
		} else {
			u = x - tol1
		}
		fu := f(u)
		if fu <= fx {
			if u >= x {
				a = x
			} else {
				b = x
			}
			v, fv = w, fw
			w, fw = x, fx
			x, fx = u, fu
		} else {
			if u < x {
				a = u
			} else {
				b = u
			}
			if fu <= fw || w == x {
				v, fv = w, fw
				w, fw = u, fu
			} else if fu <= fv || v == x || v == w {
				v, fv = u, fu
			}
		}
	}
	return x, fx, b - a, parabolicSteps, goldenSteps
}

// dekkerBrentZeroin finds x in [ax, bx] with f(x) = 0 via Brent's safeguarded inverse-quadratic / secant / bisection Zeroin method.
func dekkerBrentZeroin(f func(float64) float64, ax, bx, tol float64) (root, absRes float64, steps int, ok bool) {
	a, b := ax, bx
	fa, fb := f(a), f(b)
	if (fa > 0 && fb > 0) || (fa < 0 && fb < 0) {
		return 0.5 * (a + b), math.Min(math.Abs(fa), math.Abs(fb)), 0, false
	}
	c, fc := b, fb
	var d, e float64

	for iter := 1; iter <= 100; iter++ {
		steps = iter
		if (fb > 0 && fc > 0) || (fb < 0 && fc < 0) {
			c, fc = a, fa
			d = b - a
			e = d
		}
		if math.Abs(fc) < math.Abs(fb) {
			a, b, c = b, c, b
			fa, fb, fc = fb, fc, fb
		}
		tol1 := 2.0*2.2e-16*math.Abs(b) + 0.5*tol
		xm := 0.5 * (c - b)
		if math.Abs(xm) <= tol1 || fb == 0.0 {
			return b, math.Abs(fb), steps, true
		}
		if math.Abs(e) >= tol1 && math.Abs(fa) > math.Abs(fb) {
			var p, q float64
			s := fb / fa
			if a == c {
				p = 2.0 * xm * s
				q = 1.0 - s
			} else {
				q = fa / fc
				r := fb / fc
				p = s * (2.0*xm*q*(q-r) - (b-a)*(r-1.0))
				q = (q - 1.0) * (r - 1.0) * (s - 1.0)
			}
			if p > 0 {
				q = -q
			}
			p = math.Abs(p)
			min1 := 3.0*xm*q - math.Abs(tol1*q)
			min2 := math.Abs(e * q)
			if 2.0*p < math.Min(min1, min2) {
				e = d
				d = p / q
			} else {
				d = xm
				e = d
			}
		} else {
			d = xm
			e = d
		}
		a, fa = b, fb
		if math.Abs(d) > tol1 {
			b += d
		} else if xm >= 0 {
			b += tol1
		} else {
			b -= tol1
		}
		fb = f(b)
	}
	return b, math.Abs(fb), steps, math.Abs(fb) <= 1e-8
}

func computeBrentDigest(r *BrentReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "name=%s|preset=%s|verdict=%s|spend=%.8f|para=%d|gold=%d|root=%.4e|",
		r.SolverName, r.Preset, r.Verdict, r.TotalOptimalSpendUSD, r.TotalParabolicSteps, r.TotalGoldenSectionSteps, r.MaxDekkerRootResidual)
	for _, ch := range r.ChannelResults {
		fmt.Fprintf(&b, "%s:%.8f:%.8f:%.8f|", ch.ChannelName, ch.OptimalUnits, ch.BreakEvenUnitsRoot, ch.OptimalCostUSD)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}
