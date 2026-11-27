// Package remez implements Evgeny Y. Remez's (1934) Chebyshev equioscillation
// exchange algorithm ("Sur la determination des polynomes d'approximation de
// degre donne", C. R. Acad. Sci. Paris 199:337-340) for best uniform (L_infinity
// minimax) polynomial approximation of continuous SLA & surge billing tariffs,
// certified via de la Vallee-Poussin lower/upper error brackets and Chebyshev's
// Alternation Theorem with zero external dependencies.
package remez

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// PrimitiveOrdinal marks remez as RawGo's 504th standalone primitive.
const PrimitiveOrdinal = 504

// ErrInvalidRemezSpec indicates an invalid minimax tariff specification.
var ErrInvalidRemezSpec = errors.New("remez: invalid minimax specification")

// RemezCurveSpec defines one continuous non-polynomial SLA or cloud surge tariff curve on [A, B].
type RemezCurveSpec struct {
	CurveName string  `json:"curve_name"`
	Kind      string  `json:"kind"` // "exp_surge", "log_commit", "runge_burst", "softplus_egress"
	IntervalA float64 `json:"interval_a"`
	IntervalB float64 `json:"interval_b"`
	DegreeN   int     `json:"degree_n"`
	BaseRate  float64 `json:"base_rate"`
	ShapeBeta float64 `json:"shape_beta"`
}

// RemezSpec configures a multi-curve Remez minimax polynomial tariff settlement run.
type RemezSpec struct {
	PlannerName        string           `json:"planner_name"`
	Preset             string           `json:"preset"`
	WindowBudgetCapUSD float64          `json:"window_budget_cap_usd"`
	Curves             []RemezCurveSpec `json:"curves"`
}

// RemezCurveAudit records Remez exchange convergence, de la Vallee-Poussin optimality bracket,
// equioscillation alternation, and settled SLA billing USD for one tariff curve.
type RemezCurveAudit struct {
	CurveName                  string  `json:"curve_name"`
	DegreeN                    int     `json:"degree_n"`
	AlternationPointsCount     int     `json:"alternation_points_count"`
	ExchangeIterations         int     `json:"exchange_iterations"`
	ValleePoussinLowerBound    float64 `json:"vallee_poussin_lower_bound"`
	MinimaxUpperLInfErr        float64 `json:"minimax_upper_linf_err"`
	RelativeBracketGap         float64 `json:"relative_bracket_gap"`
	ChebyshevInterpLInfErr     float64 `json:"chebyshev_interp_linf_err"`
	MinimaxGainPct             float64 `json:"minimax_gain_pct"`
	SettledMinimaxSpendUSD     float64 `json:"settled_minimax_spend_usd"`
	ExactReferenceSpendUSD     float64 `json:"exact_reference_spend_usd"`
	ClampedSpendSharePct       int     `json:"clamped_spend_share_pct"`
	AlternatingSignsVerifiedOK bool    `json:"alternating_signs_verified_ok"`
}

// RemezReport summarizes Remez (1934) Chebyshev equioscillation minimax polynomial billing certification.
type RemezReport struct {
	PlanID                        string            `json:"plan_id"`
	PrimitiveOrdinal              int               `json:"primitive_ordinal"`
	PlannerName                   string            `json:"planner_name"`
	Preset                        string            `json:"preset"`
	CurvesCount                   int               `json:"curves_count"`
	TotalAlternationNodes         int               `json:"total_alternation_nodes"`
	TotalExchangeIterations       int               `json:"total_exchange_iterations"`
	MaxMinimaxLInfErr             float64           `json:"max_minimax_linf_err"`
	MaxChebyshevInterpLInfErr     float64           `json:"max_chebyshev_interp_linf_err"`
	MaxRelativeBracketGap         float64           `json:"max_relative_bracket_gap"`
	MeanMinimaxGainOverChebPct    float64           `json:"mean_minimax_gain_over_cheb_pct"`
	TotalSettledSpendUSD          float64           `json:"total_settled_spend_usd"`
	WindowBudgetCapUSD            float64           `json:"window_budget_cap_usd"`
	SpendUtilizationPct           float64           `json:"spend_utilization_pct"`
	ClampedSpendRingPct           int               `json:"clamped_spend_ring_pct"`
	EquioscillationAlternatingOK  bool              `json:"equioscillation_alternating_ok"`
	DeLaValleePoussinBracketOK    bool              `json:"de_la_vallee_poussin_bracket_ok"`
	BeatsChebyshevInterpolantOK   bool              `json:"beats_chebyshev_interpolant_ok"`
	AssuranceScorePct             int               `json:"assurance_score_pct"`
	Diagnostic                    string            `json:"diagnostic"`
	CurveAudits                   []RemezCurveAudit `json:"curve_audits"`
	Verdict                       string            `json:"verdict"`
	GateRemezSafe                 bool              `json:"gate_remez_safe"`
	ProofDigestSHA256             string            `json:"proof_digest_sha256"`
}

func evalTariffFunc(c RemezCurveSpec, x float64) float64 {
	beta := c.ShapeBeta
	if beta <= 0 {
		beta = 1.5
	}
	base := c.BaseRate
	if base <= 0 {
		base = 100.0
	}
	switch strings.ToLower(strings.TrimSpace(c.Kind)) {
	case "log_commit":
		return base * math.Log1p(beta*(x-c.IntervalA+0.35))
	case "runge_burst":
		span := max(1e-9, c.IntervalB-c.IntervalA)
		center := c.IntervalA + 0.35*span
		u := (x - center) / (0.5 * span)
		return base * (0.45 + 1.0/(1.0+beta*beta*u*u))
	case "softplus_egress":
		mid := 0.5 * (c.IntervalA + c.IntervalB)
		z := beta * (x - mid)
		if z > 20 {
			return base * (0.5 + z)
		}
		return base * (0.5 + math.Log1p(math.Exp(z)))
	default: // "exp_surge"
		mid := c.IntervalA
		span := max(1e-9, c.IntervalB-c.IntervalA)
		u := (x - mid) / span
		return base * math.Exp(beta*u)
	}
}

// evalChebSeries evaluates sum_{k=0}^n coeffs[k] * T_k(xHat) via Clenshaw recurrence on xHat in [-1, 1].
func evalChebSeries(coeffs []float64, xHat float64) float64 {
	n := len(coeffs) - 1
	if n < 0 {
		return 0
	}
	if n == 0 {
		return coeffs[0]
	}
	bNext, bNext2 := 0.0, 0.0
	for k := n; k >= 1; k-- {
		bCur := 2.0*xHat*bNext - bNext2 + coeffs[k]
		bNext2 = bNext
		bNext = bCur
	}
	return xHat*bNext - bNext2 + coeffs[0]
}

func chebyshevBasisRow(n int, xHat float64) []float64 {
	row := make([]float64, n+1)
	row[0] = 1.0
	if n >= 1 {
		row[1] = xHat
	}
	for k := 2; k <= n; k++ {
		row[k] = 2.0*xHat*row[k-1] - row[k-2]
	}
	return row
}

// solveLinearSystem solves A * x = b via Gaussian elimination with scaled partial pivoting.
func solveLinearSystem(a [][]float64, b []float64) ([]float64, error) {
	m := len(b)
	aug := make([][]float64, m)
	for i := 0; i < m; i++ {
		aug[i] = make([]float64, m+1)
		copy(aug[i][:m], a[i])
		aug[i][m] = b[i]
	}

	for col := 0; col < m; col++ {
		pivRow := col
		pivAbs := math.Abs(aug[col][col])
		for r := col + 1; r < m; r++ {
			if v := math.Abs(aug[r][col]); v > pivAbs {
				pivAbs = v
				pivRow = r
			}
		}
		if pivAbs < 1e-15 {
			return nil, fmt.Errorf("%w: singular Remez reference matrix at col %d", ErrInvalidRemezSpec, col)
		}
		if pivRow != col {
			aug[col], aug[pivRow] = aug[pivRow], aug[col]
		}
		diag := aug[col][col]
		for r := col + 1; r < m; r++ {
			factor := aug[r][col] / diag
			aug[r][col] = 0
			for c := col + 1; c <= m; c++ {
				aug[r][c] -= factor * aug[col][c]
			}
		}
	}

	x := make([]float64, m)
	for i := m - 1; i >= 0; i-- {
		sum := aug[i][m]
		for j := i + 1; j < m; j++ {
			sum -= aug[i][j] * x[j]
		}
		x[i] = sum / aug[i][i]
	}
	return x, nil
}

// RemezFitResult holds the converged minimax Chebyshev polynomial and optimality certificates.
type RemezFitResult struct {
	ChebCoeffs              []float64
	ReferenceNodesX         []float64
	ReferenceErrors         []float64
	ValleePoussinLowerBound float64
	MinimaxUpperLInfErr     float64
	RelativeBracketGap      float64
	ChebyshevInterpLInfErr  float64
	Iterations              int
	AlternatingSignsOK      bool
}

// FitMinimaxPolynomial computes the degree-n minimax polynomial approximation on [a, b] via Remez exchange.
func FitMinimaxPolynomial(fn func(float64) float64, a, b float64, n int) (RemezFitResult, error) {
	if !(b > a) || math.IsNaN(a) || math.IsNaN(b) {
		return RemezFitResult{}, fmt.Errorf("%w: invalid interval [%v, %v]", ErrInvalidRemezSpec, a, b)
	}
	if n < 1 || n > 18 {
		return RemezFitResult{}, fmt.Errorf("%w: degree_n=%d must be in [1, 18]", ErrInvalidRemezSpec, n)
	}

	mid := 0.5 * (a + b)
	half := 0.5 * (b - a)
	toX := func(xHat float64) float64 { return mid + half*xHat }

	// Baseline comparison: standard degree-n Chebyshev first-kind node interpolant (n+1 zeros of T_{n+1}).
	chebNodes := make([]float64, n+1)
	chebA := make([][]float64, n+1)
	chebB := make([]float64, n+1)
	for i := 0; i <= n; i++ {
		xh := -math.Cos((float64(2*i+1) * math.Pi) / float64(2*(n+1)))
		chebNodes[i] = xh
		chebA[i] = chebyshevBasisRow(n, xh)
		chebB[i] = fn(toX(xh))
	}
	chebCoeffs, err := solveLinearSystem(chebA, chebB)
	if err != nil {
		return RemezFitResult{}, err
	}

	// Dense cosine-clustered + uniform hybrid evaluation grid on [-1, 1] (4097 points).
	const gridM = 4096
	gridHat := make([]float64, gridM+1)
	gridX := make([]float64, gridM+1)
	gridF := make([]float64, gridM+1)
	chebInterpMaxErr := 0.0
	for j := 0; j <= gridM; j++ {
		// Cosine grid clusters near endpoints while staying strictly ordered from -1 to +1
		theta := math.Pi * float64(gridM-j) / float64(gridM)
		xh := math.Cos(theta)
		if j == 0 {
			xh = -1.0
		} else if j == gridM {
			xh = 1.0
		}
		x := toX(xh)
		fv := fn(x)
		gridHat[j] = xh
		gridX[j] = x
		gridF[j] = fv
		if e := math.Abs(fv - evalChebSeries(chebCoeffs, xh)); e > chebInterpMaxErr {
			chebInterpMaxErr = e
		}
	}

	// Initialize Remez reference set of size r = n + 2 at Chebyshev second-kind extrema:
	// xHat_i = -cos(i * pi / (n + 1)), i = 0 .. n+1.
	r := n + 2
	refHat := make([]float64, r)
	for i := 0; i < r; i++ {
		refHat[i] = -math.Cos(float64(i) * math.Pi / float64(n+1))
	}
	refHat[0] = -1.0
	refHat[r-1] = 1.0

	var (
		bestCoeffs  []float64
		bestLower   float64
		bestUpper   = math.Inf(1)
		bestRefHat  []float64
		itersUsed   int
		gridErr     = make([]float64, gridM+1)
	)

	const maxIters = 30
	for iter := 1; iter <= maxIters; iter++ {
		itersUsed = iter
		mat := make([][]float64, r)
		rhs := make([]float64, r)
		sign := 1.0
		for i := 0; i < r; i++ {
			row := make([]float64, r)
			basis := chebyshevBasisRow(n, refHat[i])
			copy(row[:n+1], basis)
			row[n+1] = sign
			sign = -sign
			mat[i] = row
			rhs[i] = fn(toX(refHat[i]))
		}

		sol, sErr := solveLinearSystem(mat, rhs)
		if sErr != nil {
			break
		}
		coeffs := sol[:n+1]
		lowerE := math.Abs(sol[n+1])

		upperE := 0.0
		maxIdx := 0
		for j := 0; j <= gridM; j++ {
			e := gridF[j] - evalChebSeries(coeffs, gridHat[j])
			gridErr[j] = e
			if ae := math.Abs(e); ae > upperE {
				upperE = ae
				maxIdx = j
			}
		}

		// Polish local extremum around maxIdx via golden-section search on [-1, 1]
		polishExtremum := func(leftHat, rightHat float64, wantSign float64) (float64, float64) {
			lo := max(-1.0, leftHat)
			hi := min(1.0, rightHat)
			const phi = 0.6180339887498949
			c1 := hi - phi*(hi-lo)
			c2 := lo + phi*(hi-lo)
			evalSigned := func(xh float64) float64 {
				return wantSign * (fn(toX(xh)) - evalChebSeries(coeffs, xh))
			}
			f1 := evalSigned(c1)
			f2 := evalSigned(c2)
			for range 28 {
				if f1 < f2 {
					lo = c1
					c1 = c2
					f1 = f2
					c2 = lo + phi*(hi-lo)
					f2 = evalSigned(c2)
				} else {
					hi = c2
					c2 = c1
					f2 = f1
					c1 = hi - phi*(hi-lo)
					f1 = evalSigned(c1)
				}
			}
			bestH := 0.5 * (lo + hi)
			// Check endpoints of bracket too
			bestVal := evalSigned(bestH)
			for _, cand := range []float64{lo, hi} {
				if v := evalSigned(cand); v > bestVal {
					bestVal = v
					bestH = cand
				}
			}
			return bestH, wantSign * bestVal
		}

		if maxIdx > 0 && maxIdx < gridM {
			sgn := 1.0
			if gridErr[maxIdx] < 0 {
				sgn = -1.0
			}
			_, pe := polishExtremum(gridHat[maxIdx-1], gridHat[maxIdx+1], sgn)
			if math.Abs(pe) > upperE {
				upperE = math.Abs(pe)
			}
		}

		if upperE < bestUpper {
			bestUpper = upperE
			bestLower = max(bestLower, min(lowerE, upperE))
			bestCoeffs = coeffs
			bestRefHat = append([]float64(nil), refHat...)
		} else if lowerE > bestLower && lowerE <= bestUpper {
			bestLower = lowerE
		}

		relGap := 0.0
		if upperE > 1e-15 {
			relGap = max(0.0, upperE-lowerE) / upperE
		}
		if upperE <= 1e-14 || relGap <= 1e-11 {
			bestCoeffs = coeffs
			bestLower = min(lowerE, upperE)
			bestUpper = upperE
			bestRefHat = append([]float64(nil), refHat...)
			break
		}

		// Remez multiple-point exchange: partition [-1, 1] into sign-constant lobes of gridErr
		// and select the maximum-|e| point in each lobe.
		type extremum struct {
			idx  int
			xHat float64
			err  float64
		}
		var lobes []extremum
		curSign := 0
		var curBest extremum
		for j := 0; j <= gridM; j++ {
			e := gridErr[j]
			if math.Abs(e) < 1e-15 {
				continue
			}
			s := 1
			if e < 0 {
				s = -1
			}
			if curSign == 0 {
				curSign = s
				curBest = extremum{idx: j, xHat: gridHat[j], err: e}
			} else if s == curSign {
				if math.Abs(e) > math.Abs(curBest.err) {
					curBest = extremum{idx: j, xHat: gridHat[j], err: e}
				}
			} else {
				lobes = append(lobes, curBest)
				curSign = s
				curBest = extremum{idx: j, xHat: gridHat[j], err: e}
			}
		}
		if curSign != 0 {
			lobes = append(lobes, curBest)
		}

		// Polish each lobe's peak with golden-section search
		for k := range lobes {
			j := lobes[k].idx
			lH := gridHat[max(0, j-1)]
			rH := gridHat[min(gridM, j+1)]
			sgn := 1.0
			if lobes[k].err < 0 {
				sgn = -1.0
			}
			ph, pe := polishExtremum(lH, rH, sgn)
			if math.Abs(pe) >= math.Abs(lobes[k].err) {
				lobes[k].xHat = ph
				lobes[k].err = pe
			}
		}

		// Reduce lobes down to exactly r = n + 2 alternating extrema while preserving the global max:
		// dropping an adjacent pair of smallest |err| preserves strict sign alternation!
		for len(lobes) > r {
			if len(lobes)-r == 1 {
				// Drop whichever end has smaller |err|
				if math.Abs(lobes[0].err) <= math.Abs(lobes[len(lobes)-1].err) {
					lobes = lobes[1:]
				} else {
					lobes = lobes[:len(lobes)-1]
				}
			} else {
				// Drop adjacent pair (i, i+1) with smallest max(|e_i|, |e_{i+1}|), keeping neighbors alternating!
				dropIdx := 0
				dropScore := math.Inf(1)
				for i := 0; i+1 < len(lobes); i++ {
					sc := max(math.Abs(lobes[i].err), math.Abs(lobes[i+1].err))
					if sc < dropScore {
						dropScore = sc
						dropIdx = i
					}
				}
				lobes = append(lobes[:dropIdx], lobes[dropIdx+2:]...)
			}
		}

		if len(lobes) < r {
			break
		}
		nextRef := make([]float64, r)
		for i := 0; i < r; i++ {
			nextRef[i] = lobes[i].xHat
		}
		sort.Float64s(nextRef)
		refHat = nextRef
	}

	refX := make([]float64, len(bestRefHat))
	refErr := make([]float64, len(bestRefHat))
	altOK := len(bestRefHat) == r
	for i, xh := range bestRefHat {
		x := toX(xh)
		refX[i] = x
		refErr[i] = fn(x) - evalChebSeries(bestCoeffs, xh)
		if i > 0 {
			if !(bestRefHat[i] > bestRefHat[i-1]) {
				altOK = false
			}
			if bestUpper > 1e-13 && refErr[i]*refErr[i-1] >= 0 {
				altOK = false
			}
		}
	}

	relGap := 0.0
	if bestUpper > 1e-15 {
		relGap = max(0.0, bestUpper-bestLower) / bestUpper
	}

	return RemezFitResult{
		ChebCoeffs:              bestCoeffs,
		ReferenceNodesX:         refX,
		ReferenceErrors:         refErr,
		ValleePoussinLowerBound: bestLower,
		MinimaxUpperLInfErr:     bestUpper,
		RelativeBracketGap:      relGap,
		ChebyshevInterpLInfErr:  chebInterpMaxErr,
		Iterations:              itersUsed,
		AlternatingSignsOK:      altOK,
	}, nil
}

// integrateChebSeries computes exact integral int_a^b sum_{k=0}^n c_k T_k(xHat(x)) dx
// using int_{-1}^1 T_k(u) du = 2/(1 - k^2) for even k and 0 for odd k.
func integrateChebSeries(coeffs []float64, a, b float64) float64 {
	half := 0.5 * (b - a)
	sum := 0.0
	for k := 0; k < len(coeffs); k += 2 {
		sum += coeffs[k] * (2.0 / float64(1-k*k))
	}
	return half * sum
}

func simpsonReferenceIntegral(fn func(float64) float64, a, b float64, panels int) float64 {
	if panels%2 != 0 {
		panels++
	}
	h := (b - a) / float64(panels)
	sum := fn(a) + fn(b)
	for i := 1; i < panels; i++ {
		x := a + float64(i)*h
		if i%2 == 1 {
			sum += 4.0 * fn(x)
		} else {
			sum += 2.0 * fn(x)
		}
	}
	return (h / 3.0) * sum
}

// PresetRemezSpec returns deterministic FinOps minimax polynomial tariff presets for Remez (1934).
func PresetRemezSpec(preset, plannerName string) RemezSpec {
	name := strings.TrimSpace(plannerName)
	if name == "" {
		name = "remez-minimax-v74"
	}
	p := strings.TrimSpace(preset)
	if p == "" {
		p = "certified_remez_minimax_optimal"
	}

	switch p {
	case "elevated_remez_tariff_warn":
		return RemezSpec{
			PlannerName:        name,
			Preset:             p,
			WindowBudgetCapUSD: 2150.0,
			Curves: []RemezCurveSpec{
				{CurveName: "compute-exp-surge-iad", Kind: "exp_surge", IntervalA: 0.0, IntervalB: 2.0, DegreeN: 5, BaseRate: 215.0, ShapeBeta: 1.55},
				{CurveName: "edge-runge-burst-fra", Kind: "runge_burst", IntervalA: 0.0, IntervalB: 2.0, DegreeN: 5, BaseRate: 265.0, ShapeBeta: 2.4},
				{CurveName: "egress-softplus-sjc", Kind: "softplus_egress", IntervalA: 0.0, IntervalB: 2.0, DegreeN: 5, BaseRate: 165.0, ShapeBeta: 2.1},
			},
		}

	case "critical_remez_overcap":
		return RemezSpec{
			PlannerName:        name,
			Preset:             p,
			WindowBudgetCapUSD: 1800.0,
			Curves: []RemezCurveSpec{
				{CurveName: "compute-exp-surge-iad", Kind: "exp_surge", IntervalA: 0.0, IntervalB: 2.0, DegreeN: 5, BaseRate: 350.0, ShapeBeta: 1.70},
				{CurveName: "edge-runge-burst-fra", Kind: "runge_burst", IntervalA: 0.0, IntervalB: 2.0, DegreeN: 5, BaseRate: 390.0, ShapeBeta: 2.6},
				{CurveName: "egress-softplus-sjc", Kind: "softplus_egress", IntervalA: 0.0, IntervalB: 2.0, DegreeN: 5, BaseRate: 240.0, ShapeBeta: 2.3},
			},
		}

	default:
		return RemezSpec{
			PlannerName:        name,
			Preset:             "certified_remez_minimax_optimal",
			WindowBudgetCapUSD: 2600.0,
			Curves: []RemezCurveSpec{
				{CurveName: "compute-exp-surge-iad", Kind: "exp_surge", IntervalA: 0.0, IntervalB: 2.0, DegreeN: 5, BaseRate: 185.0, ShapeBeta: 1.45},
				{CurveName: "edge-runge-burst-fra", Kind: "runge_burst", IntervalA: 0.0, IntervalB: 2.0, DegreeN: 5, BaseRate: 220.0, ShapeBeta: 2.3},
				{CurveName: "commit-log-tier-ord", Kind: "log_commit", IntervalA: 0.0, IntervalB: 2.0, DegreeN: 5, BaseRate: 175.0, ShapeBeta: 1.9},
			},
		}
	}
}

// SolveRemez executes Remez (1934) Chebyshev equioscillation exchange across all configured tariff curves.
func SolveRemez(spec RemezSpec) (*RemezReport, error) {
	name := strings.TrimSpace(spec.PlannerName)
	if name == "" {
		name = "remez-minimax-v74"
	}
	if len(spec.Curves) == 0 {
		return nil, fmt.Errorf("%w: at least one tariff curve is required", ErrInvalidRemezSpec)
	}
	budgetCap := spec.WindowBudgetCapUSD
	if budgetCap <= 0 || math.IsNaN(budgetCap) || math.IsInf(budgetCap, 0) {
		budgetCap = 2500.0
	}

	var (
		audits         = make([]RemezCurveAudit, len(spec.Curves))
		totAltNodes    int
		totIters       int
		maxMinimaxErr  float64
		maxChebErr     float64
		maxRelGap      float64
		sumGainPct     float64
		totSettledUSD  float64
		allAltOK       = true
		allBracketOK   = true
		allBeatsChebOK = true
	)

	for i, cs := range spec.Curves {
		cName := strings.TrimSpace(cs.CurveName)
		if cName == "" {
			cName = fmt.Sprintf("tariff-curve-%02d", i+1)
		}
		fn := func(x float64) float64 { return evalTariffFunc(cs, x) }
		fit, err := FitMinimaxPolynomial(fn, cs.IntervalA, cs.IntervalB, cs.DegreeN)
		if err != nil {
			return nil, err
		}

		settledUSD := math.Round(integrateChebSeries(fit.ChebCoeffs, cs.IntervalA, cs.IntervalB)*100.0) / 100.0
		exactUSD := math.Round(simpsonReferenceIntegral(fn, cs.IntervalA, cs.IntervalB, 2000)*100.0) / 100.0

		gainPct := 0.0
		if fit.ChebyshevInterpLInfErr > 1e-15 {
			gainPct = math.Round(((fit.ChebyshevInterpLInfErr-fit.MinimaxUpperLInfErr)/fit.ChebyshevInterpLInfErr)*10000.0) / 100.0
		}

		if !fit.AlternatingSignsOK {
			allAltOK = false
		}
		if fit.ValleePoussinLowerBound > fit.MinimaxUpperLInfErr*(1.0+1e-9) || fit.RelativeBracketGap > 1e-4 {
			allBracketOK = false
		}
		if fit.MinimaxUpperLInfErr > fit.ChebyshevInterpLInfErr*(1.0+1e-7) {
			allBeatsChebOK = false
		}

		totAltNodes += len(fit.ReferenceNodesX)
		totIters += fit.Iterations
		maxMinimaxErr = max(maxMinimaxErr, fit.MinimaxUpperLInfErr)
		maxChebErr = max(maxChebErr, fit.ChebyshevInterpLInfErr)
		maxRelGap = max(maxRelGap, fit.RelativeBracketGap)
		sumGainPct += gainPct
		totSettledUSD += settledUSD

		audits[i] = RemezCurveAudit{
			CurveName:                  cName,
			DegreeN:                    cs.DegreeN,
			AlternationPointsCount:     len(fit.ReferenceNodesX),
			ExchangeIterations:         fit.Iterations,
			ValleePoussinLowerBound:    fit.ValleePoussinLowerBound,
			MinimaxUpperLInfErr:        fit.MinimaxUpperLInfErr,
			RelativeBracketGap:         fit.RelativeBracketGap,
			ChebyshevInterpLInfErr:     fit.ChebyshevInterpLInfErr,
			MinimaxGainPct:             gainPct,
			SettledMinimaxSpendUSD:     settledUSD,
			ExactReferenceSpendUSD:     exactUSD,
			AlternatingSignsVerifiedOK: fit.AlternatingSignsOK,
		}
	}

	totSettledUSD = math.Round(totSettledUSD*100.0) / 100.0
	for i := range audits {
		if totSettledUSD > 0 {
			audits[i].ClampedSpendSharePct = int(math.Round(min(100.0, max(0.0, (audits[i].SettledMinimaxSpendUSD/totSettledUSD)*100.0))))
		}
	}

	meanGainPct := math.Round((sumGainPct/float64(len(audits)))*100.0) / 100.0
	utilPct := math.Round((totSettledUSD/budgetCap)*1000.0) / 10.0
	ringPct := int(math.Round(min(100.0, max(0.0, utilPct))))

	verdict := "CERTIFIED_REMEZ_MINIMAX_OPTIMAL"
	gateSafe := true
	score := 99
	if !allAltOK || !allBracketOK || !allBeatsChebOK || totSettledUSD > budgetCap {
		verdict = "CRITICAL_REMEZ_BUDGET_EXCEEDED"
		gateSafe = false
		score = 33
	} else if utilPct >= 82.0 {
		verdict = "WARN_REMEZ_BUDGET_MARGIN"
		gateSafe = true
		score = 84
	}

	diag := fmt.Sprintf(
		"Remez(1934) Minimax: curves=%d alt_nodes=%d iters=%d max_Linf=%.3e (Cheb_Linf=%.3e gain=%.2f%% VP_gap=%.2e) spend=$%.2f/$%.2f (%.1f%%) -> %s",
		len(audits), totAltNodes, totIters, maxMinimaxErr, maxChebErr, meanGainPct, maxRelGap,
		totSettledUSD, budgetCap, utilPct, verdict,
	)

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "remez:v1:%d:%s:%s:%d:%d:%.6e:%.6e:%.2f:%.2f:%t:%t:%t:%s",
		PrimitiveOrdinal, name, spec.Preset, len(audits), totIters, maxMinimaxErr, maxRelGap,
		totSettledUSD, budgetCap, allAltOK, allBracketOK, allBeatsChebOK, verdict)
	for _, ca := range audits {
		_, _ = fmt.Fprintf(h, "|%s:%d:%.6e:%.2f", ca.CurveName, ca.ExchangeIterations, ca.MinimaxUpperLInfErr, ca.SettledMinimaxSpendUSD)
	}
	digest := hex.EncodeToString(h.Sum(nil))

	return &RemezReport{
		PlanID:                       "remz_" + digest[:12],
		PrimitiveOrdinal:             PrimitiveOrdinal,
		PlannerName:                  name,
		Preset:                       spec.Preset,
		CurvesCount:                  len(audits),
		TotalAlternationNodes:        totAltNodes,
		TotalExchangeIterations:      totIters,
		MaxMinimaxLInfErr:            maxMinimaxErr,
		MaxChebyshevInterpLInfErr:    maxChebErr,
		MaxRelativeBracketGap:        maxRelGap,
		MeanMinimaxGainOverChebPct:   meanGainPct,
		TotalSettledSpendUSD:         totSettledUSD,
		WindowBudgetCapUSD:           budgetCap,
		SpendUtilizationPct:          utilPct,
		ClampedSpendRingPct:          ringPct,
		EquioscillationAlternatingOK: allAltOK,
		DeLaValleePoussinBracketOK:   allBracketOK,
		BeatsChebyshevInterpolantOK:  allBeatsChebOK,
		AssuranceScorePct:            score,
		Diagnostic:                   diag,
		CurveAudits:                  audits,
		Verdict:                      verdict,
		GateRemezSafe:                gateSafe,
		ProofDigestSHA256:            digest,
	}, nil
}
