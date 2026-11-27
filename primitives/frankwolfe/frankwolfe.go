package frankwolfe

import (
	"fmt"
	"math"
	"sort"
)

// OptimizeRequest configures Frank-Wolfe or Away-Step Frank-Wolfe projection-free convex optimization.
type OptimizeRequest struct {
	Domain        string      `json:"domain"`                   // "simplex", "l1_ball", "trace_ball" ("nuclear_ball")
	Variant       string      `json:"variant,omitempty"`        // "away" (default for simplex/l1_ball) or "fw"
	StepRule      string      `json:"step_rule,omitempty"`      // "exact" (default) or "open_loop"
	Radius        float64     `json:"radius,omitempty"`         // constraint radius tau > 0 (defaults to 1.0)
	QuadraticQ    [][]float64 `json:"quadratic_q,omitempty"`    // symmetric PSD matrix Q for 0.5 x^T Q x + c^T x
	LinearC       []float64   `json:"linear_c,omitempty"`       // linear vector c
	DesignA       [][]float64 `json:"design_a,omitempty"`       // least-squares matrix A for 0.5 ||A x - b||_2^2
	TargetB       []float64   `json:"target_b,omitempty"`       // least-squares target vector b
	TargetMatrix  [][]float64 `json:"target_matrix,omitempty"`  // target matrix M for trace_ball completion/sensing
	ObservedMask  [][]bool    `json:"observed_mask,omitempty"`  // optional observation mask Omega for trace_ball
	Tolerance     float64     `json:"tolerance,omitempty"`      // Jaggi FW gap tolerance (defaults to 1e-7)
	MaxIterations int         `json:"max_iterations,omitempty"` // defaults to 500
}

// OptimizeResult summarizes the optimal primal iterate, active atom cardinality, Jaggi surrogate
// duality-gap bounds, and formal LMO/feasibility/convergence certificates.
type OptimizeResult struct {
	Domain                        string      `json:"domain"`
	Variant                       string      `json:"variant"`
	Radius                        float64     `json:"radius"`
	Iterations                    int         `json:"iterations"`
	AwayStepsCount                int         `json:"away_steps_count"`
	DropStepsCount                int         `json:"drop_steps_count"`
	ActiveAtomsCount              int         `json:"active_atoms_count"`
	SolutionVector                []float64   `json:"solution_vector,omitempty"`
	SolutionMatrix                [][]float64 `json:"solution_matrix,omitempty"`
	RecoveredRank                 int         `json:"recovered_rank,omitempty"`
	NuclearNorm                   float64     `json:"nuclear_norm,omitempty"`
	PrimalObjective               float64     `json:"primal_objective"`
	BestLowerBound                float64     `json:"best_lower_bound"`
	FrankWolfeGap                 float64     `json:"frank_wolfe_gap"`
	CertifiedSuboptimality        float64     `json:"certified_suboptimality"`
	DomainFeasibilityVerified     bool        `json:"domain_feasibility_verified"`
	LinearOracleExactnessVerified bool        `json:"linear_oracle_exactness_verified"`
	JaggiDualityGapVerified       bool        `json:"jaggi_duality_gap_verified"`
	MonotoneDescentVerified       bool        `json:"monotone_descent_verified"`
}

// LinearMinimizeSimplex evaluates s* = argmin_{x >= 0, sum(x) = radius} <grad, x>.
func LinearMinimizeSimplex(grad []float64, radius float64) (atom []float64, bestIdx int, minInner float64) {
	bestIdx = 0
	for i := 1; i < len(grad); i++ {
		if grad[i] < grad[bestIdx] {
			bestIdx = i
		}
	}
	atom = make([]float64, len(grad))
	atom[bestIdx] = radius
	return atom, bestIdx, radius * grad[bestIdx]
}

// LinearMinimizeL1Ball evaluates s* = argmin_{||x||_1 <= radius} <grad, x>.
// Signed atom ID encoding: 0..n-1 represents +radius*e_i; n..2n-1 represents -radius*e_{i-n}.
func LinearMinimizeL1Ball(grad []float64, radius float64) (atom []float64, atomID int, minInner float64) {
	n := len(grad)
	bestIdx := 0
	maxAbs := math.Abs(grad[0])
	for i := 1; i < n; i++ {
		if av := math.Abs(grad[i]); av > maxAbs {
			maxAbs = av
			bestIdx = i
		}
	}
	atom = make([]float64, n)
	if grad[bestIdx] >= 0 {
		atom[bestIdx] = -radius
		atomID = n + bestIdx
		minInner = -radius * grad[bestIdx]
	} else {
		atom[bestIdx] = radius
		atomID = bestIdx
		minInner = radius * grad[bestIdx]
	}
	return atom, atomID, minInner
}

// Solve executes Frank-Wolfe or Away-Step Frank-Wolfe projection-free convex optimization.
func Solve(req OptimizeRequest) (OptimizeResult, error) {
	radius := req.Radius
	if radius <= 0 {
		radius = 1.0
	}
	if math.IsNaN(radius) || math.IsInf(radius, 0) {
		return OptimizeResult{}, fmt.Errorf("frankwolfe: invalid radius %v", radius)
	}
	tol := req.Tolerance
	if tol <= 0 {
		tol = 1e-7
	}
	maxIter := req.MaxIterations
	if maxIter <= 0 {
		maxIter = 500
	}
	stepRule := req.StepRule
	if stepRule == "" {
		stepRule = "exact"
	}
	if stepRule != "exact" && stepRule != "open_loop" {
		return OptimizeResult{}, fmt.Errorf("frankwolfe: unsupported step_rule %q", stepRule)
	}

	switch req.Domain {
	case "simplex", "l1_ball":
		return solvePolytopeFW(req, radius, tol, maxIter, stepRule)
	case "trace_ball", "nuclear_ball":
		return solveTraceBallFW(req, radius, tol, maxIter, stepRule)
	default:
		return OptimizeResult{}, fmt.Errorf("frankwolfe: unsupported domain %q (expected \"simplex\", \"l1_ball\", or \"trace_ball\")", req.Domain)
	}
}

func buildQuadraticModel(req OptimizeRequest) (Q [][]float64, c []float64, constTerm float64, err error) {
	if len(req.DesignA) > 0 {
		m := len(req.DesignA)
		if len(req.TargetB) != m {
			return nil, nil, 0, fmt.Errorf("frankwolfe: target_b length %d must match design_a rows %d", len(req.TargetB), m)
		}
		n := len(req.DesignA[0])
		if n == 0 {
			return nil, nil, 0, fmt.Errorf("frankwolfe: empty design_a columns")
		}
		for r := 0; r < m; r++ {
			if len(req.DesignA[r]) != n {
				return nil, nil, 0, fmt.Errorf("frankwolfe: ragged design_a at row %d", r)
			}
		}
		Q = make([][]float64, n)
		for i := 0; i < n; i++ {
			Q[i] = make([]float64, n)
		}
		for i := 0; i < n; i++ {
			for j := i; j < n; j++ {
				var s float64
				for r := 0; r < m; r++ {
					s += req.DesignA[r][i] * req.DesignA[r][j]
				}
				Q[i][j] = s
				Q[j][i] = s
			}
		}
		c = make([]float64, n)
		for i := 0; i < n; i++ {
			var s float64
			for r := 0; r < m; r++ {
				s -= req.DesignA[r][i] * req.TargetB[r]
			}
			c[i] = s
		}
		for r := 0; r < m; r++ {
			constTerm += 0.5 * req.TargetB[r] * req.TargetB[r]
		}
		if len(req.LinearC) == n {
			for i := 0; i < n; i++ {
				c[i] += req.LinearC[i]
			}
		}
		return Q, c, constTerm, nil
	}

	n := len(req.LinearC)
	if n == 0 && len(req.QuadraticQ) > 0 {
		n = len(req.QuadraticQ)
	}
	if n == 0 {
		return nil, nil, 0, fmt.Errorf("frankwolfe: provide either design_a/target_b or quadratic_q/linear_c")
	}
	Q = make([][]float64, n)
	for i := 0; i < n; i++ {
		Q[i] = make([]float64, n)
	}
	if len(req.QuadraticQ) > 0 {
		if len(req.QuadraticQ) != n {
			return nil, nil, 0, fmt.Errorf("frankwolfe: quadratic_q dimension mismatch")
		}
		for i := 0; i < n; i++ {
			if len(req.QuadraticQ[i]) != n {
				return nil, nil, 0, fmt.Errorf("frankwolfe: ragged quadratic_q at row %d", i)
			}
			for j := 0; j < n; j++ {
				Q[i][j] = 0.5 * (req.QuadraticQ[i][j] + req.QuadraticQ[j][i])
			}
		}
	}
	c = make([]float64, n)
	if len(req.LinearC) > 0 {
		if len(req.LinearC) != n {
			return nil, nil, 0, fmt.Errorf("frankwolfe: linear_c length mismatch")
		}
		copy(c, req.LinearC)
	}
	return Q, c, 0, nil
}

func evalPolyObjAndGrad(Q [][]float64, c []float64, constTerm float64, x []float64) (float64, []float64) {
	n := len(x)
	grad := make([]float64, n)
	var quad, lin float64
	for i := 0; i < n; i++ {
		var qx float64
		for j := 0; j < n; j++ {
			qx += Q[i][j] * x[j]
		}
		grad[i] = qx + c[i]
		quad += 0.5 * x[i] * qx
		lin += c[i] * x[i]
	}
	return quad + lin + constTerm, grad
}

func quadCurvature(Q [][]float64, d []float64) float64 {
	n := len(d)
	var sum float64
	for i := 0; i < n; i++ {
		if d[i] == 0 {
			continue
		}
		var row float64
		for j := 0; j < n; j++ {
			row += Q[i][j] * d[j]
		}
		sum += d[i] * row
	}
	return sum
}

func atomCoordAndSign(domain string, n, atomID int, radius float64) (coord int, val float64) {
	if domain == "simplex" {
		return atomID, radius
	}
	if atomID < n {
		return atomID, radius
	}
	return atomID - n, -radius
}

func solvePolytopeFW(req OptimizeRequest, radius, tol float64, maxIter int, stepRule string) (OptimizeResult, error) {
	Q, c, constTerm, err := buildQuadraticModel(req)
	if err != nil {
		return OptimizeResult{}, err
	}
	n := len(c)

	variant := req.Variant
	if variant == "" {
		if stepRule == "open_loop" {
			variant = "fw"
		} else {
			variant = "away"
		}
	}
	if variant != "fw" && variant != "away" {
		return OptimizeResult{}, fmt.Errorf("frankwolfe: unsupported variant %q", variant)
	}

	// Represent x = sum_{id in active} weights[id] * atom(id)
	numAtoms := n
	if req.Domain == "l1_ball" {
		numAtoms = 2 * n
	}
	weights := make([]float64, numAtoms)
	x := make([]float64, n)
	if req.Domain == "simplex" {
		weights[0] = 1.0
		x[0] = radius
	} else {
		// Initialize origin 0 = 0.5*(+radius*e_0) + 0.5*(-radius*e_0) inside conv({+-radius*e_i})!
		weights[0] = 0.5
		weights[n] = 0.5
	}

	bestLB := math.Inf(-1)
	prevObj, _ := evalPolyObjAndGrad(Q, c, constTerm, x)
	monotoneOK := true
	awaySteps := 0
	dropSteps := 0
	iters := 0
	var fwGap float64

	d := make([]float64, n)
	for iter := 0; iter < maxIter; iter++ {
		obj, grad := evalPolyObjAndGrad(Q, c, constTerm, x)
		if stepRule == "exact" && obj > prevObj+1e-10*(1.0+math.Abs(prevObj)) {
			monotoneOK = false
		}
		prevObj = obj

		var fwAtom []float64
		var fwAtomID int
		if req.Domain == "simplex" {
			fwAtom, fwAtomID, _ = LinearMinimizeSimplex(grad, radius)
		} else {
			fwAtom, fwAtomID, _ = LinearMinimizeL1Ball(grad, radius)
		}

		// Compute Jaggi surrogate duality gap g(x) = <grad, x - s_FW>
		fwGap = 0
		for i := 0; i < n; i++ {
			fwGap += grad[i] * (x[i] - fwAtom[i])
		}
		if fwGap < 0 && fwGap > -1e-13 {
			fwGap = 0
		}
		if lb := obj - fwGap; lb > bestLB {
			bestLB = lb
		}
		if fwGap <= tol {
			break
		}
		iters = iter + 1

		useAway := false
		awayID := -1
		awayGap := -1.0
		if variant == "away" && stepRule == "exact" {
			// Find worst active atom v_A = argmax_{id : weights[id] > 0} <grad, atom(id)>
			bestVal := math.Inf(-1)
			for id, w := range weights {
				if w <= 1e-14 {
					continue
				}
				coord, val := atomCoordAndSign(req.Domain, n, id, radius)
				inner := grad[coord] * val
				if inner > bestVal {
					bestVal = inner
					awayID = id
				}
			}
			if awayID >= 0 && weights[awayID] < 1.0-1e-14 {
				var gx float64
				for i := 0; i < n; i++ {
					gx += grad[i] * x[i]
				}
				awayGap = bestVal - gx // <grad, v_A - x> = <-grad, x - v_A>
				if awayGap > fwGap && awayID != fwAtomID {
					useAway = true
				}
			}
		}

		var gammaMax, directionalSlope float64
		if useAway {
			awaySteps++
			wA := weights[awayID]
			gammaMax = wA / (1.0 - wA)
			coordA, valA := atomCoordAndSign(req.Domain, n, awayID, radius)
			for i := 0; i < n; i++ {
				d[i] = x[i]
			}
			d[coordA] -= valA
			directionalSlope = awayGap
		} else {
			gammaMax = 1.0
			for i := 0; i < n; i++ {
				d[i] = fwAtom[i] - x[i]
			}
			directionalSlope = fwGap
		}

		var gamma float64
		if stepRule == "open_loop" {
			gamma = 2.0 / float64(iter+2)
		} else {
			curv := quadCurvature(Q, d)
			if curv <= 1e-16 {
				gamma = gammaMax
			} else {
				gamma = directionalSlope / curv
				if gamma < 0 {
					gamma = 0
				}
				if gamma > gammaMax {
					gamma = gammaMax
				}
			}
		}

		for i := 0; i < n; i++ {
			x[i] += gamma * d[i]
		}
		if useAway {
			for id := range weights {
				if id == awayID {
					weights[id] -= gamma * (1.0 - weights[id])
					if weights[id] <= 1e-13 {
						weights[id] = 0
						dropSteps++
					}
				} else if weights[id] > 0 {
					weights[id] *= (1.0 + gamma)
				}
			}
		} else {
			for id := range weights {
				weights[id] *= (1.0 - gamma)
				if weights[id] <= 1e-14 {
					weights[id] = 0
				}
			}
			weights[fwAtomID] += gamma
		}
	}

	finalObj, finalGrad := evalPolyObjAndGrad(Q, c, constTerm, x)
	var finalAtom []float64
	var finalMinInner float64
	if req.Domain == "simplex" {
		finalAtom, _, finalMinInner = LinearMinimizeSimplex(finalGrad, radius)
	} else {
		finalAtom, _, finalMinInner = LinearMinimizeL1Ball(finalGrad, radius)
	}
	fwGap = 0
	for i := 0; i < n; i++ {
		fwGap += finalGrad[i] * (x[i] - finalAtom[i])
	}
	if fwGap < 0 && fwGap > -1e-12 {
		fwGap = 0
	}
	if lb := finalObj - fwGap; lb > bestLB {
		bestLB = lb
	}

	activeCount := 0
	for _, w := range weights {
		if w > 1e-10 {
			activeCount++
		}
	}

	// Verify domain feasibility & exact LMO optimality
	feasible := true
	oracleExact := true
	if req.Domain == "simplex" {
		var sum float64
		minG := finalGrad[0]
		for i, xi := range x {
			if xi < -1e-9 {
				feasible = false
			}
			sum += xi
			if finalGrad[i] < minG {
				minG = finalGrad[i]
			}
		}
		if math.Abs(sum-radius) > 1e-7*(1.0+radius) {
			feasible = false
		}
		if math.Abs(finalMinInner-radius*minG) > 1e-11*(1.0+math.Abs(minG)) {
			oracleExact = false
		}
	} else {
		var l1 float64
		var maxAbsG float64
		for i, xi := range x {
			l1 += math.Abs(xi)
			if ag := math.Abs(finalGrad[i]); ag > maxAbsG {
				maxAbsG = ag
			}
		}
		if l1 > radius+1e-7*(1.0+radius) {
			feasible = false
		}
		if math.Abs(finalMinInner-(-radius*maxAbsG)) > 1e-11*(1.0+maxAbsG) {
			oracleExact = false
		}
	}

	subopt := finalObj - bestLB
	if subopt < 0 && subopt > -1e-11 {
		subopt = 0
	}
	jaggiOK := fwGap >= -1e-11 && bestLB <= finalObj+1e-9 && subopt <= fwGap+1e-9

	return OptimizeResult{
		Domain:                        req.Domain,
		Variant:                       variant,
		Radius:                        radius,
		Iterations:                    iters,
		AwayStepsCount:                awaySteps,
		DropStepsCount:                dropSteps,
		ActiveAtomsCount:              activeCount,
		SolutionVector:                x,
		PrimalObjective:               finalObj,
		BestLowerBound:                bestLB,
		FrankWolfeGap:                 fwGap,
		CertifiedSuboptimality:        subopt,
		DomainFeasibilityVerified:     feasible,
		LinearOracleExactnessVerified: oracleExact,
		JaggiDualityGapVerified:       jaggiOK,
		MonotoneDescentVerified:       monotoneOK,
	}, nil
}

func thinJacobiSVD(A [][]float64) (U [][]float64, S []float64, V [][]float64) {
	m := len(A)
	n := len(A[0])
	if m < n {
		AT := make([][]float64, n)
		for j := 0; j < n; j++ {
			AT[j] = make([]float64, m)
			for i := 0; i < m; i++ {
				AT[j][i] = A[i][j]
			}
		}
		uT, sT, vT := thinJacobiSVD(AT)
		return vT, sT, uT
	}
	W := make([][]float64, m)
	for i := 0; i < m; i++ {
		W[i] = make([]float64, n)
		copy(W[i], A[i])
	}
	V = make([][]float64, n)
	for j := 0; j < n; j++ {
		V[j] = make([]float64, n)
		V[j][j] = 1.0
	}
	for sweep := 0; sweep < 45; sweep++ {
		maxOff := 0.0
		for p := 0; p < n-1; p++ {
			for q := p + 1; q < n; q++ {
				var alpha, beta, gamma float64
				for i := 0; i < m; i++ {
					wp, wq := W[i][p], W[i][q]
					alpha += wp * wp
					beta += wq * wq
					gamma += wp * wq
				}
				denom := math.Sqrt(alpha * beta)
				if denom <= 1e-30 || math.Abs(gamma) <= 1e-15*denom {
					continue
				}
				if rel := math.Abs(gamma) / denom; rel > maxOff {
					maxOff = rel
				}
				zeta := (beta - alpha) / (2.0 * gamma)
				var t float64
				if zeta >= 0 {
					t = 1.0 / (zeta + math.Sqrt(1.0+zeta*zeta))
				} else {
					t = -1.0 / (-zeta + math.Sqrt(1.0+zeta*zeta))
				}
				cs := 1.0 / math.Sqrt(1.0+t*t)
				sn := cs * t
				for i := 0; i < m; i++ {
					wp, wq := W[i][p], W[i][q]
					W[i][p] = cs*wp - sn*wq
					W[i][q] = sn*wp + cs*wq
				}
				for i := 0; i < n; i++ {
					vp, vq := V[i][p], V[i][q]
					V[i][p] = cs*vp - sn*vq
					V[i][q] = sn*vp + cs*vq
				}
			}
		}
		if maxOff < 1e-14 {
			break
		}
	}
	rawS := make([]float64, n)
	ord := make([]int, n)
	for j := 0; j < n; j++ {
		ord[j] = j
		var sq float64
		for i := 0; i < m; i++ {
			sq += W[i][j] * W[i][j]
		}
		rawS[j] = math.Sqrt(sq)
	}
	sort.Slice(ord, func(a, b int) bool { return rawS[ord[a]] > rawS[ord[b]] })
	U = make([][]float64, m)
	for i := 0; i < m; i++ {
		U[i] = make([]float64, n)
	}
	S = make([]float64, n)
	sV := make([][]float64, n)
	for j := 0; j < n; j++ {
		sV[j] = make([]float64, n)
	}
	for k, old := range ord {
		sig := rawS[old]
		S[k] = sig
		for j := 0; j < n; j++ {
			sV[j][k] = V[j][old]
		}
		if sig > 1e-14 {
			inv := 1.0 / sig
			for i := 0; i < m; i++ {
				U[i][k] = W[i][old] * inv
			}
		} else if k < m {
			U[k][k] = 1.0
		}
	}
	return U, S, sV
}

func solveTraceBallFW(req OptimizeRequest, radius, tol float64, maxIter int, stepRule string) (OptimizeResult, error) {
	m := len(req.TargetMatrix)
	if m < 2 || len(req.TargetMatrix[0]) < 2 {
		return OptimizeResult{}, fmt.Errorf("frankwolfe: target_matrix must be at least 2x2")
	}
	n := len(req.TargetMatrix[0])
	for i := 0; i < m; i++ {
		if len(req.TargetMatrix[i]) != n {
			return OptimizeResult{}, fmt.Errorf("frankwolfe: ragged target_matrix at row %d", i)
		}
	}
	hasMask := len(req.ObservedMask) > 0
	if hasMask {
		if len(req.ObservedMask) != m {
			return OptimizeResult{}, fmt.Errorf("frankwolfe: observed_mask row mismatch")
		}
		for i := 0; i < m; i++ {
			if len(req.ObservedMask[i]) != n {
				return OptimizeResult{}, fmt.Errorf("frankwolfe: observed_mask col mismatch at row %d", i)
			}
		}
	}

	X := make([][]float64, m)
	G := make([][]float64, m)
	D := make([][]float64, m)
	for i := 0; i < m; i++ {
		X[i] = make([]float64, n)
		G[i] = make([]float64, n)
		D[i] = make([]float64, n)
	}

	evalMatrix := func() float64 {
		var obj float64
		for i := 0; i < m; i++ {
			for j := 0; j < n; j++ {
				if !hasMask || req.ObservedMask[i][j] {
					diff := X[i][j] - req.TargetMatrix[i][j]
					G[i][j] = diff
					obj += 0.5 * diff * diff
				} else {
					G[i][j] = 0
				}
			}
		}
		return obj
	}

	bestLB := math.Inf(-1)
	prevObj := evalMatrix()
	monotoneOK := true
	iters := 0
	var fwGap float64

	for iter := 0; iter < maxIter; iter++ {
		obj := evalMatrix()
		if stepRule == "exact" && obj > prevObj+1e-10*(1.0+math.Abs(prevObj)) {
			monotoneOK = false
		}
		prevObj = obj

		// LMO on nuclear-norm ball {||S||_* <= radius}: S_FW = -radius * u_1 * v_1^T if ||G||_2 > 0
		U, S, V := thinJacobiSVD(G)
		sigMax := S[0]
		fwGap = 0
		for i := 0; i < m; i++ {
			for j := 0; j < n; j++ {
				sij := 0.0
				if sigMax > 1e-15 {
					sij = -radius * U[i][0] * V[j][0]
				}
				D[i][j] = sij - X[i][j]
				fwGap += G[i][j] * (X[i][j] - sij)
			}
		}
		if fwGap < 0 && fwGap > -1e-12 {
			fwGap = 0
		}
		if lb := obj - fwGap; lb > bestLB {
			bestLB = lb
		}
		if fwGap <= tol {
			break
		}
		iters = iter + 1

		var gamma float64
		if stepRule == "open_loop" {
			gamma = 2.0 / float64(iter+2)
		} else {
			var curv float64
			for i := 0; i < m; i++ {
				for j := 0; j < n; j++ {
					if !hasMask || req.ObservedMask[i][j] {
						curv += D[i][j] * D[i][j]
					}
				}
			}
			if curv <= 1e-16 {
				gamma = 1.0
			} else {
				gamma = fwGap / curv
				if gamma < 0 {
					gamma = 0
				}
				if gamma > 1.0 {
					gamma = 1.0
				}
			}
		}

		for i := 0; i < m; i++ {
			for j := 0; j < n; j++ {
				X[i][j] += gamma * D[i][j]
			}
		}
	}

	finalObj := evalMatrix()
	UG, SG, VG := thinJacobiSVD(G)
	sigMaxG := SG[0]
	var oracleInner float64
	fwGap = 0
	for i := 0; i < m; i++ {
		for j := 0; j < n; j++ {
			sij := 0.0
			if sigMaxG > 1e-15 {
				sij = -radius * UG[i][0] * VG[j][0]
			}
			oracleInner += G[i][j] * sij
			fwGap += G[i][j] * (X[i][j] - sij)
		}
	}
	if fwGap < 0 && fwGap > -1e-12 {
		fwGap = 0
	}
	if lb := finalObj - fwGap; lb > bestLB {
		bestLB = lb
	}

	_, SX, _ := thinJacobiSVD(X)
	var nucNorm float64
	rank := 0
	if len(SX) > 0 && SX[0] > 1e-12 {
		for _, s := range SX {
			nucNorm += s
			if s > 1e-3*SX[0] {
				rank++
			}
		}
	}

	feasible := nucNorm <= radius+1e-6*(1.0+radius)
	oracleExact := math.Abs(oracleInner-(-radius*sigMaxG)) <= 1e-10*(1.0+sigMaxG)
	subopt := finalObj - bestLB
	if subopt < 0 && subopt > -1e-11 {
		subopt = 0
	}
	jaggiOK := fwGap >= -1e-11 && bestLB <= finalObj+1e-9 && subopt <= fwGap+1e-9

	return OptimizeResult{
		Domain:                        req.Domain,
		Variant:                       "fw",
		Radius:                        radius,
		Iterations:                    iters,
		ActiveAtomsCount:              iters + 1,
		SolutionMatrix:                X,
		RecoveredRank:                 rank,
		NuclearNorm:                   nucNorm,
		PrimalObjective:               finalObj,
		BestLowerBound:                bestLB,
		FrankWolfeGap:                 fwGap,
		CertifiedSuboptimality:        subopt,
		DomainFeasibilityVerified:     feasible,
		LinearOracleExactnessVerified: oracleExact,
		JaggiDualityGapVerified:       jaggiOK,
		MonotoneDescentVerified:       monotoneOK,
	}, nil
}

// BuildPortfolioSimplexBenchmark constructs a canonical 5-asset portfolio quadratic optimization
// benchmark over the probability simplex where the global optimum lies strictly on a 2-vertex
// boundary face, exercising Away-Step Frank-Wolfe drop steps and linear convergence.
func BuildPortfolioSimplexBenchmark() ([][]float64, []float64) {
	Q := [][]float64{
		{4.0, 0.6, 0.2, 0.1, 0.0},
		{0.6, 3.0, 0.4, 0.2, 0.1},
		{0.2, 0.4, 5.0, 0.5, 0.3},
		{0.1, 0.2, 0.5, 4.5, 0.4},
		{0.0, 0.1, 0.3, 0.4, 6.0},
	}
	c := []float64{-2.8, -2.5, -0.4, -0.2, 0.5}
	return Q, c
}
