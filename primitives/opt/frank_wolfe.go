package opt

import (
	"fmt"
	"math"
)

// FrankWolfeReport summarizes Away-Step / Conditional Gradient projection-free convex optimization
// and Jaggi's duality-gap optimality certificate inside primitives/opt.
type FrankWolfeReport struct {
	Domain                        string    `json:"domain"`
	Radius                        float64   `json:"radius"`
	Iterations                    int       `json:"iterations"`
	AwayStepsCount                int       `json:"away_steps_count"`
	DropStepsCount                int       `json:"drop_steps_count"`
	ActiveAtomsCount              int       `json:"active_atoms_count"`
	X                             []float64 `json:"x"`
	PrimalObjective               float64   `json:"primal_objective"`
	BestLowerBound                float64   `json:"best_lower_bound"`
	FrankWolfeGap                 float64   `json:"frank_wolfe_gap"`
	DomainFeasibilityVerified     bool      `json:"domain_feasibility_verified"`
	LinearOracleExactnessVerified bool      `json:"linear_oracle_exactness_verified"`
	JaggiDualityGapVerified       bool      `json:"jaggi_duality_gap_verified"`
}

// SolveFrankWolfeConditionalGradient minimizes 0.5 * x^T Q x + c^T x over either "simplex"
// ({x >= 0, sum(x) = radius}) or "l1_ball" ({||x||_1 <= radius}) using Away-Step Frank-Wolfe
// without Euclidean projections, certifying global optimality via Jaggi's surrogate duality gap.
func SolveFrankWolfeConditionalGradient(domain string, q [][]float64, c []float64, radius float64, maxIter int, tol float64) (FrankWolfeReport, error) {
	n := len(c)
	if n == 0 || len(q) != n || radius <= 0 {
		return FrankWolfeReport{}, ErrInvalidDimensions
	}
	symQ := make([][]float64, n)
	for i := 0; i < n; i++ {
		if len(q[i]) != n {
			return FrankWolfeReport{}, ErrInvalidDimensions
		}
		symQ[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			symQ[i][j] = 0.5 * (q[i][j] + q[j][i])
		}
	}
	if domain != "simplex" && domain != "l1_ball" {
		return FrankWolfeReport{}, fmt.Errorf("opt: unsupported Frank-Wolfe domain %q", domain)
	}
	if maxIter <= 0 {
		maxIter = 400
	}
	if tol <= 0 {
		tol = 1e-8
	}

	numAtoms := n
	if domain == "l1_ball" {
		numAtoms = 2 * n
	}
	weights := make([]float64, numAtoms)
	x := make([]float64, n)
	if domain == "simplex" {
		weights[0] = 1.0
		x[0] = radius
	} else {
		weights[0] = 0.5
		weights[n] = 0.5
	}

	fwLMO := func(grad []float64) (atom []float64, atomID int, minInner float64) {
		atom = make([]float64, n)
		if domain == "simplex" {
			best := 0
			for i := 1; i < n; i++ {
				if grad[i] < grad[best] {
					best = i
				}
			}
			atom[best] = radius
			return atom, best, radius * grad[best]
		}
		best := 0
		maxA := math.Abs(grad[0])
		for i := 1; i < n; i++ {
			if av := math.Abs(grad[i]); av > maxA {
				maxA = av
				best = i
			}
		}
		if grad[best] >= 0 {
			atom[best] = -radius
			return atom, n + best, -radius * grad[best]
		}
		atom[best] = radius
		return atom, best, radius * grad[best]
	}

	atomCoordVal := func(id int) (int, float64) {
		if domain == "simplex" || id < n {
			return id, radius
		}
		return id - n, -radius
	}

	bestLB := math.Inf(-1)
	awaySteps := 0
	dropSteps := 0
	iters := 0
	d := make([]float64, n)

	for iter := 0; iter < maxIter; iter++ {
		obj, grad := evalQP(symQ, c, x)
		fwAtom, fwID, _ := fwLMO(grad)
		var fwGap float64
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

		awayID := -1
		bestVal := math.Inf(-1)
		for id, w := range weights {
			if w <= 1e-14 {
				continue
			}
			idx, val := atomCoordVal(id)
			if inner := grad[idx] * val; inner > bestVal {
				bestVal = inner
				awayID = id
			}
		}
		useAway := false
		var slope, gammaMax float64
		if awayID >= 0 && weights[awayID] < 1.0-1e-14 {
			var gx float64
			for i := 0; i < n; i++ {
				gx += grad[i] * x[i]
			}
			awayGap := bestVal - gx
			if awayGap > fwGap && awayID != fwID {
				useAway = true
				awaySteps++
				wA := weights[awayID]
				gammaMax = wA / (1.0 - wA)
				idxA, valA := atomCoordVal(awayID)
				copy(d, x)
				d[idxA] -= valA
				slope = awayGap
			}
		}
		if !useAway {
			gammaMax = 1.0
			for i := 0; i < n; i++ {
				d[i] = fwAtom[i] - x[i]
			}
			slope = fwGap
		}

		var curv float64
		for i := 0; i < n; i++ {
			var row float64
			for j := 0; j < n; j++ {
				row += symQ[i][j] * d[j]
			}
			curv += d[i] * row
		}
		gamma := gammaMax
		if curv > 1e-16 {
			gamma = slope / curv
			if gamma < 0 {
				gamma = 0
			}
			if gamma > gammaMax {
				gamma = gammaMax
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
			weights[fwID] += gamma
		}
	}

	finalObj, finalGrad := evalQP(symQ, c, x)
	finalAtom, _, finalMinInner := fwLMO(finalGrad)
	var finalGap float64
	for i := 0; i < n; i++ {
		finalGap += finalGrad[i] * (x[i] - finalAtom[i])
	}
	if finalGap < 0 && finalGap > -1e-12 {
		finalGap = 0
	}
	if lb := finalObj - finalGap; lb > bestLB {
		bestLB = lb
	}

	active := 0
	for _, w := range weights {
		if w > 1e-10 {
			active++
		}
	}

	feas := true
	oracleOK := true
	if domain == "simplex" {
		var sum float64
		minG := finalGrad[0]
		for i, xi := range x {
			if xi < -1e-9 {
				feas = false
			}
			sum += xi
			if finalGrad[i] < minG {
				minG = finalGrad[i]
			}
		}
		if math.Abs(sum-radius) > 1e-7*(1.0+radius) {
			feas = false
		}
		oracleOK = math.Abs(finalMinInner-radius*minG) <= 1e-11*(1.0+math.Abs(minG))
	} else {
		var l1, maxG float64
		for i, xi := range x {
			l1 += math.Abs(xi)
			if ag := math.Abs(finalGrad[i]); ag > maxG {
				maxG = ag
			}
		}
		feas = l1 <= radius+1e-7*(1.0+radius)
		oracleOK = math.Abs(finalMinInner-(-radius*maxG)) <= 1e-11*(1.0+maxG)
	}

	return FrankWolfeReport{
		Domain:                        domain,
		Radius:                        radius,
		Iterations:                    iters,
		AwayStepsCount:                awaySteps,
		DropStepsCount:                dropSteps,
		ActiveAtomsCount:              active,
		X:                             x,
		PrimalObjective:               finalObj,
		BestLowerBound:                bestLB,
		FrankWolfeGap:                 finalGap,
		DomainFeasibilityVerified:     feas,
		LinearOracleExactnessVerified: oracleOK,
		JaggiDualityGapVerified:       finalGap >= -1e-11 && bestLB <= finalObj+1e-9,
	}, nil
}
