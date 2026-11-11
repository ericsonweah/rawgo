package cmaes

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

var (
	ErrInvalidDimension = errors.New("cmaes: invalid dimension or initial mean")
	ErrInvalidBounds    = errors.New("cmaes: mismatched or inverted box bounds")
	ErrNilObjective     = errors.New("cmaes: nil objective function")
)

// ObjectiveFunc evaluates a black-box scalar objective f(x) to be minimized.
type ObjectiveFunc func(x []float64) float64

// MinimizeRequest configures (mu/mu_W, lambda)-CMA-ES derivative-free optimization.
type MinimizeRequest struct {
	Objective        string      `json:"objective,omitempty"` // "rosenbrock", "rotated_rosenbrock", "rotated_ellipsoid", "rastrigin", "ackley", "quadratic_custom"
	Dimension        int         `json:"dimension"`
	InitialMean      []float64   `json:"initial_mean,omitempty"`
	InitialSigma     float64     `json:"initial_sigma,omitempty"`
	PopulationLambda int         `json:"population_lambda,omitempty"`
	ParentsMu        int         `json:"parents_mu,omitempty"`
	MaxGenerations   int         `json:"max_generations,omitempty"`
	MaxEvaluations   int         `json:"max_evaluations,omitempty"`
	TolFun           float64     `json:"tol_fun,omitempty"`
	TolX             float64     `json:"tol_x,omitempty"`
	TargetFitness    float64     `json:"target_fitness,omitempty"`
	HasTargetFitness bool        `json:"has_target_fitness,omitempty"`
	MirroredSampling bool        `json:"mirrored_sampling,omitempty"`
	IPOPRestarts     int         `json:"ipop_restarts,omitempty"`
	Seed             uint64      `json:"seed,omitempty"`
	LowerBounds      []float64   `json:"lower_bounds,omitempty"`
	UpperBounds      []float64   `json:"upper_bounds,omitempty"`
	QuadraticMatrix  [][]float64 `json:"quadratic_matrix,omitempty"`
	QuadraticTarget  []float64   `json:"quadratic_target,omitempty"`
}

// MinimizeResult summarizes a CMA-ES optimization trajectory and its SPD/metric certificates.
type MinimizeResult struct {
	Objective                    string    `json:"objective"`
	Dimension                    int       `json:"dimension"`
	PopulationLambda             int       `json:"population_lambda"`
	ParentsMu                    int       `json:"parents_mu"`
	MuEff                        float64   `json:"mu_eff"`
	Generations                  int       `json:"generations"`
	FunctionEvaluations          int       `json:"function_evaluations"`
	RestartsPerformed            int       `json:"restarts_performed"`
	InitialBestFitness           float64   `json:"initial_best_fitness"`
	BestFitness                  float64   `json:"best_fitness"`
	BestX                        []float64 `json:"best_x"`
	FinalMean                    []float64 `json:"final_mean"`
	FinalSigma                   float64   `json:"final_sigma"`
	CovarianceConditionNumber    float64   `json:"covariance_condition_number"`
	EigenDecompositionDefect     float64   `json:"eigen_decomposition_defect"`
	PreconditionedHessianCond    float64   `json:"preconditioned_hessian_cond,omitempty"`
	BestFitnessTrajectory        []float64 `json:"best_fitness_trajectory,omitempty"`
	WeightsNormalizedVerified    bool      `json:"weights_normalized_verified"`
	CovarianceSPDVerified        bool      `json:"covariance_spd_verified"`
	MonotoneBestFitnessVerified  bool      `json:"monotone_best_fitness_verified"`
	BoxFeasibleVerified          bool      `json:"box_feasible_verified"`
	InverseMetricAdaptedVerified bool      `json:"inverse_metric_adapted_verified"`
}

type splitMixRNG struct {
	state uint64
	hasG  bool
	spare float64
}

func newSplitMixRNG(seed uint64) *splitMixRNG {
	if seed == 0 {
		seed = 0x9e3779b97f4a7c15
	}
	return &splitMixRNG{state: seed}
}

func (r *splitMixRNG) nextUint64() uint64 {
	r.state += 0x9e3779b97f4a7c15
	z := r.state
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

func (r *splitMixRNG) float64Open01() float64 {
	// Uniform in (0, 1) strictly avoiding 0 and 1.
	u := (float64(r.nextUint64()>>11) + 0.5) * (1.0 / float64(uint64(1)<<53))
	return u
}

func (r *splitMixRNG) normFloat64() float64 {
	if r.hasG {
		r.hasG = false
		return r.spare
	}
	u1 := r.float64Open01()
	u2 := r.float64Open01()
	mag := math.Sqrt(-2.0 * math.Log(u1))
	ang := 2.0 * math.Pi * u2
	r.spare = mag * math.Sin(ang)
	r.hasG = true
	return mag * math.Cos(ang)
}

// deterministicCayleyOrthogonal builds a smooth deterministic orthogonal matrix R in O(n)
// via a sequence of Givens rotations so non-separable rotated benchmarks have exact condition numbers.
func deterministicOrthogonalBasis(n int) [][]float64 {
	q := make([][]float64, n)
	for i := 0; i < n; i++ {
		q[i] = make([]float64, n)
		q[i][i] = 1.0
	}
	for pass := 0; pass < 2; pass++ {
		for i := 0; i < n-1; i++ {
			for j := i + 1; j < n; j++ {
				theta := 0.37*float64(i+1) - 0.23*float64(j+1) + 0.19*float64(pass)
				c, s := math.Cos(theta), math.Sin(theta)
				for k := 0; k < n; k++ {
					qi, qj := q[k][i], q[k][j]
					q[k][i] = c*qi - s*qj
					q[k][j] = s*qi + c*qj
				}
			}
		}
	}
	return q
}

func buildNamedObjective(req MinimizeRequest) (string, ObjectiveFunc, [][]float64, error) {
	name := strings.ToLower(strings.TrimSpace(req.Objective))
	if name == "" {
		name = "rotated_rosenbrock"
	}
	n := req.Dimension
	switch name {
	case "rosenbrock":
		return name, func(x []float64) float64 {
			var s float64
			for i := 0; i < len(x)-1; i++ {
				t1 := x[i+1] - x[i]*x[i]
				t2 := 1.0 - x[i]
				s += 100.0*t1*t1 + t2*t2
			}
			return s
		}, nil, nil
	case "rotated_rosenbrock":
		rot := deterministicOrthogonalBasis(n)
		return name, func(x []float64) float64 {
			z := make([]float64, n)
			for i := 0; i < n; i++ {
				var dot float64
				for j := 0; j < n; j++ {
					dot += rot[j][i] * (x[j] - 1.0)
				}
				z[i] = dot + 1.0
			}
			var s float64
			for i := 0; i < n-1; i++ {
				t1 := z[i+1] - z[i]*z[i]
				t2 := 1.0 - z[i]
				s += 100.0*t1*t1 + t2*t2
			}
			return s
		}, nil, nil
	case "rotated_ellipsoid":
		rot := deterministicOrthogonalBasis(n)
		scales := make([]float64, n)
		for i := 0; i < n; i++ {
			if n == 1 {
				scales[i] = 1.0
			} else {
				scales[i] = math.Pow(1e4, float64(i)/float64(n-1))
			}
		}
		hess := make([][]float64, n)
		for r := 0; r < n; r++ {
			hess[r] = make([]float64, n)
			for c := 0; c < n; c++ {
				var sum float64
				for k := 0; k < n; k++ {
					sum += rot[r][k] * scales[k] * rot[c][k]
				}
				hess[r][c] = sum
			}
		}
		target := make([]float64, n)
		for i := 0; i < n; i++ {
			target[i] = 0.5 - 0.15*float64(i)
		}
		return name, func(x []float64) float64 {
			var s float64
			for k := 0; k < n; k++ {
				var dot float64
				for j := 0; j < n; j++ {
					dot += rot[j][k] * (x[j] - target[j])
				}
				s += 0.5 * scales[k] * dot * dot
			}
			return s
		}, hess, nil
	case "rastrigin":
		return name, func(x []float64) float64 {
			s := 10.0 * float64(len(x))
			for _, xi := range x {
				s += xi*xi - 10.0*math.Cos(2.0*math.Pi*xi)
			}
			return s
		}, nil, nil
	case "ackley":
		return name, func(x []float64) float64 {
			var sq, cs float64
			for _, xi := range x {
				sq += xi * xi
				cs += math.Cos(2.0 * math.Pi * xi)
			}
			invN := 1.0 / float64(len(x))
			return -20.0*math.Exp(-0.2*math.Sqrt(invN*sq)) - math.Exp(invN*cs) + 20.0 + math.E
		}, nil, nil
	case "quadratic_custom":
		if len(req.QuadraticMatrix) != n {
			return "", nil, nil, fmt.Errorf("cmaes: quadratic_custom requires %dx%d matrix", n, n)
		}
		for i := 0; i < n; i++ {
			if len(req.QuadraticMatrix[i]) != n {
				return "", nil, nil, fmt.Errorf("cmaes: quadratic_custom row %d mismatch", i)
			}
		}
		tgt := make([]float64, n)
		if len(req.QuadraticTarget) == n {
			copy(tgt, req.QuadraticTarget)
		}
		return name, func(x []float64) float64 {
			d := make([]float64, n)
			for i := 0; i < n; i++ {
				d[i] = x[i] - tgt[i]
			}
			var s float64
			for i := 0; i < n; i++ {
				var row float64
				for j := 0; j < n; j++ {
					row += req.QuadraticMatrix[i][j] * d[j]
				}
				s += 0.5 * d[i] * row
			}
			return s
		}, req.QuadraticMatrix, nil
	default:
		return "", nil, nil, fmt.Errorf("cmaes: unsupported objective %q", req.Objective)
	}
}

// jacobiSymmetricEigen computes C = B * diag(evals) * B^T for symmetric n x n matrix C.
func jacobiSymmetricEigen(c [][]float64) ([][]float64, []float64) {
	n := len(c)
	a := make([][]float64, n)
	b := make([][]float64, n)
	for i := 0; i < n; i++ {
		a[i] = make([]float64, n)
		b[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			a[i][j] = 0.5 * (c[i][j] + c[j][i])
		}
		b[i][i] = 1.0
	}
	maxSweeps := 60
	for sweep := 0; sweep < maxSweeps; sweep++ {
		var offNorm float64
		for p := 0; p < n-1; p++ {
			for q := p + 1; q < n; q++ {
				offNorm += a[p][q] * a[p][q]
			}
		}
		if math.Sqrt(offNorm) <= 1e-15 {
			break
		}
		for p := 0; p < n-1; p++ {
			for q := p + 1; q < n; q++ {
				apq := a[p][q]
				if math.Abs(apq) <= 1e-16*(math.Abs(a[p][p])+math.Abs(a[q][q])) {
					a[p][q] = 0
					a[q][p] = 0
					continue
				}
				tau := (a[q][q] - a[p][p]) / (2.0 * apq)
				var t float64
				if tau >= 0 {
					t = 1.0 / (tau + math.Sqrt(1.0+tau*tau))
				} else {
					t = -1.0 / (-tau + math.Sqrt(1.0+tau*tau))
				}
				cs := 1.0 / math.Sqrt(1.0+t*t)
				sn := t * cs
				app := a[p][p]
				aqq := a[q][q]
				a[p][p] = app - t*apq
				a[q][q] = aqq + t*apq
				a[p][q] = 0
				a[q][p] = 0
				for r := 0; r < n; r++ {
					if r != p && r != q {
						arp := a[r][p]
						arq := a[r][q]
						a[r][p] = cs*arp - sn*arq
						a[p][r] = a[r][p]
						a[r][q] = sn*arp + cs*arq
						a[q][r] = a[r][q]
					}
					brp := b[r][p]
					brq := b[r][q]
					b[r][p] = cs*brp - sn*brq
					b[r][q] = sn*brp + cs*brq
				}
			}
		}
	}
	idx := make([]int, n)
	for i := 0; i < n; i++ {
		idx[i] = i
	}
	sort.Slice(idx, func(i, j int) bool {
		return a[idx[i]][idx[i]] < a[idx[j]][idx[j]]
	})
	evals := make([]float64, n)
	bSorted := make([][]float64, n)
	for r := 0; r < n; r++ {
		bSorted[r] = make([]float64, n)
	}
	for col, oldCol := range idx {
		evals[col] = a[oldCol][oldCol]
		for r := 0; r < n; r++ {
			bSorted[r][col] = b[r][oldCol]
		}
	}
	return bSorted, evals
}

// Minimize optimizes a named benchmark objective using (mu/mu_W, lambda)-CMA-ES.
func Minimize(req MinimizeRequest) (MinimizeResult, error) {
	if req.Dimension <= 0 && len(req.InitialMean) > 0 {
		req.Dimension = len(req.InitialMean)
	}
	if req.Dimension <= 0 {
		return MinimizeResult{}, ErrInvalidDimension
	}
	name, fn, hess, err := buildNamedObjective(req)
	if err != nil {
		return MinimizeResult{}, err
	}
	req.Objective = name
	return minimizeInternal(fn, hess, req)
}

// MinimizeFunc optimizes an arbitrary black-box Go function fn using (mu/mu_W, lambda)-CMA-ES.
func MinimizeFunc(fn ObjectiveFunc, req MinimizeRequest) (MinimizeResult, error) {
	if fn == nil {
		return MinimizeResult{}, ErrNilObjective
	}
	if req.Dimension <= 0 && len(req.InitialMean) > 0 {
		req.Dimension = len(req.InitialMean)
	}
	if req.Dimension <= 0 {
		return MinimizeResult{}, ErrInvalidDimension
	}
	if req.Objective == "" {
		req.Objective = "custom_func"
	}
	return minimizeInternal(fn, req.QuadraticMatrix, req)
}

func minimizeInternal(fn ObjectiveFunc, refHess [][]float64, req MinimizeRequest) (MinimizeResult, error) {
	n := req.Dimension
	if len(req.InitialMean) != 0 && len(req.InitialMean) != n {
		return MinimizeResult{}, ErrInvalidDimension
	}
	hasBounds := len(req.LowerBounds) > 0 || len(req.UpperBounds) > 0
	if hasBounds {
		if len(req.LowerBounds) != n || len(req.UpperBounds) != n {
			return MinimizeResult{}, ErrInvalidBounds
		}
		for i := 0; i < n; i++ {
			if req.LowerBounds[i] > req.UpperBounds[i] {
				return MinimizeResult{}, ErrInvalidBounds
			}
		}
	}

	clipX := func(x []float64) ([]float64, float64) {
		if !hasBounds {
			out := make([]float64, n)
			copy(out, x)
			return out, 0
		}
		out := make([]float64, n)
		var pen float64
		for i := 0; i < n; i++ {
			v := x[i]
			if v < req.LowerBounds[i] {
				d := req.LowerBounds[i] - v
				pen += d * d
				v = req.LowerBounds[i]
			} else if v > req.UpperBounds[i] {
				d := v - req.UpperBounds[i]
				pen += d * d
				v = req.UpperBounds[i]
			}
			out[i] = v
		}
		return out, 1e4 * pen
	}

	m0 := make([]float64, n)
	if len(req.InitialMean) == n {
		copy(m0, req.InitialMean)
	}
	m0, _ = clipX(m0)

	sigma0 := req.InitialSigma
	if sigma0 <= 0 {
		sigma0 = 0.5
	}
	baseLambda := req.PopulationLambda
	if baseLambda < 4 {
		baseLambda = 4 + int(math.Floor(3.0*math.Log(float64(n)+1.0)))
		if baseLambda < 6 {
			baseLambda = 6
		}
	}
	maxGen := req.MaxGenerations
	if maxGen <= 0 {
		maxGen = 600
	}
	maxEvals := req.MaxEvaluations
	if maxEvals <= 0 {
		maxEvals = maxGen * baseLambda * (req.IPOPRestarts + 1)
	}
	tolFun := req.TolFun
	if tolFun <= 0 {
		tolFun = 1e-12
	}
	tolX := req.TolX
	if tolX <= 0 {
		tolX = 1e-12
	}

	rng := newSplitMixRNG(req.Seed)
	totalEvals := 0
	totalGens := 0

	initFeas, _ := clipX(m0)
	globalBestF := fn(initFeas)
	totalEvals++
	initialBestF := globalBestF
	globalBestX := make([]float64, n)
	copy(globalBestX, initFeas)
	var bestHistory []float64
	bestHistory = append(bestHistory, globalBestF)

	var lastMean []float64
	var lastSigma float64
	var lastC [][]float64
	var lastWeights []float64
	var lastMu int
	var lastLambda int
	var lastMuEff float64
	restartsUsed := 0

	chiN := math.Sqrt(float64(n)) * (1.0 - 1.0/(4.0*float64(n)) + 1.0/(21.0*float64(n*n)))

	for run := 0; run <= req.IPOPRestarts; run++ {
		if run > 0 {
			restartsUsed = run
		}
		lam := baseLambda * (1 << run)
		mu := req.ParentsMu
		if run > 0 || mu <= 0 || mu >= lam {
			mu = lam / 2
		}
		if mu < 1 {
			mu = 1
		}

		weights := make([]float64, mu)
		var wSum float64
		for i := 0; i < mu; i++ {
			weights[i] = math.Log(float64(mu)+0.5) - math.Log(float64(i+1))
			wSum += weights[i]
		}
		var wSqSum float64
		for i := 0; i < mu; i++ {
			weights[i] /= wSum
			wSqSum += weights[i] * weights[i]
		}
		muEff := 1.0 / wSqSum

		nf := float64(n)
		cSigma := (muEff + 2.0) / (nf + muEff + 5.0)
		dSigma := 1.0 + 2.0*math.Max(0.0, math.Sqrt((muEff-1.0)/(nf+1.0))-1.0) + cSigma
		cC := (4.0 + muEff/nf) / (nf + 4.0 + 2.0*muEff/nf)
		c1 := 2.0 / ((nf+1.3)*(nf+1.3) + muEff)
		cMu := math.Min(1.0-c1, 2.0*(muEff-2.0+1.0/muEff)/((nf+2.0)*(nf+2.0)+muEff))

		mean := make([]float64, n)
		if run == 0 {
			copy(mean, m0)
		} else {
			for i := 0; i < n; i++ {
				if hasBounds {
					mean[i] = req.LowerBounds[i] + rng.float64Open01()*(req.UpperBounds[i]-req.LowerBounds[i])
				} else {
					mean[i] = m0[i] + sigma0*(2.0*rng.float64Open01()-1.0)*2.0
				}
			}
		}
		sigma := sigma0
		pSigma := make([]float64, n)
		pC := make([]float64, n)
		cov := make([][]float64, n)
		bMat := make([][]float64, n)
		dDiag := make([]float64, n)
		for i := 0; i < n; i++ {
			cov[i] = make([]float64, n)
			cov[i][i] = 1.0
			bMat[i] = make([]float64, n)
			bMat[i][i] = 1.0
			dDiag[i] = 1.0
		}

		eigenPeriod := int(math.Max(1.0, math.Floor(1.0/(10.0*nf*(c1+cMu)))))
		type cand struct {
			xFeas []float64
			y     []float64
			fit   float64
			rawF  float64
		}
		pop := make([]cand, lam)
		recentGenBest := make([]float64, 0, 20)

		for gen := 1; gen <= maxGen && totalEvals < maxEvals; gen++ {
			totalGens++
			var mirrorZ []float64
			for k := 0; k < lam; k++ {
				z := make([]float64, n)
				if req.MirroredSampling && k%2 == 1 && mirrorZ != nil {
					for i := 0; i < n; i++ {
						z[i] = -mirrorZ[i]
					}
				} else {
					for i := 0; i < n; i++ {
						z[i] = rng.normFloat64()
					}
					if req.MirroredSampling {
						mirrorZ = z
					}
				}
				y := make([]float64, n)
				for i := 0; i < n; i++ {
					var s float64
					for j := 0; j < n; j++ {
						s += bMat[i][j] * (dDiag[j] * z[j])
					}
					y[i] = s
				}
				xRaw := make([]float64, n)
				for i := 0; i < n; i++ {
					xRaw[i] = mean[i] + sigma*y[i]
				}
				xFeas, pen := clipX(xRaw)
				fVal := fn(xFeas)
				totalEvals++
				pop[k] = cand{xFeas: xFeas, y: y, fit: fVal + pen, rawF: fVal}
				if fVal < globalBestF {
					globalBestF = fVal
					copy(globalBestX, xFeas)
				}
				if totalEvals >= maxEvals {
					pop = pop[:k+1]
					break
				}
			}
			bestHistory = append(bestHistory, globalBestF)
			if len(pop) < mu {
				break
			}
			sort.Slice(pop, func(i, j int) bool {
				return pop[i].fit < pop[j].fit
			})

			// Weighted mean displacement yW = sum_{i=1}^mu w_i * y_{i:lambda}.
			yW := make([]float64, n)
			for i := 0; i < mu; i++ {
				wi := weights[i]
				for d := 0; d < n; d++ {
					yW[d] += wi * pop[i].y[d]
				}
			}
			for d := 0; d < n; d++ {
				mean[d] += sigma * yW[d]
			}

			// Compute C^{-1/2} * yW = B * D^{-1} * B^T * yW.
			btYW := make([]float64, n)
			for j := 0; j < n; j++ {
				var s float64
				for i := 0; i < n; i++ {
					s += bMat[i][j] * yW[i]
				}
				btYW[j] = s / math.Max(dDiag[j], 1e-15)
			}
			invSqrtCYW := make([]float64, n)
			for i := 0; i < n; i++ {
				var s float64
				for j := 0; j < n; j++ {
					s += bMat[i][j] * btYW[j]
				}
				invSqrtCYW[i] = s
			}

			// Isotropic evolution path p_sigma & CSA update.
			coefPS := math.Sqrt(cSigma * (2.0 - cSigma) * muEff)
			var psNormSq float64
			for i := 0; i < n; i++ {
				pSigma[i] = (1.0-cSigma)*pSigma[i] + coefPS*invSqrtCYW[i]
				psNormSq += pSigma[i] * pSigma[i]
			}
			psNorm := math.Sqrt(psNormSq)

			decayFactor := math.Sqrt(1.0 - math.Pow(1.0-cSigma, float64(2*gen)))
			hSigma := 0.0
			if psNorm/math.Max(decayFactor, 1e-12) < (1.4+2.0/(nf+1.0))*chiN {
				hSigma = 1.0
			}

			// Anisotropic evolution path p_c & Rank-1 + Rank-mu covariance matrix update.
			coefPC := hSigma * math.Sqrt(cC*(2.0-cC)*muEff)
			for i := 0; i < n; i++ {
				pC[i] = (1.0-cC)*pC[i] + coefPC*yW[i]
			}

			oldScale := 1.0 - c1 - cMu + (1.0-hSigma)*c1*cC*(2.0-cC)
			for r := 0; r < n; r++ {
				for c := r; c < n; c++ {
					var rankMu float64
					for k := 0; k < mu; k++ {
						rankMu += weights[k] * pop[k].y[r] * pop[k].y[c]
					}
					val := oldScale*cov[r][c] + c1*pC[r]*pC[c] + cMu*rankMu
					cov[r][c] = val
					cov[c][r] = val
				}
			}

			// Step-size update.
			expArg := (cSigma / dSigma) * (psNorm/chiN - 1.0)
			if expArg > 5.0 {
				expArg = 5.0
			} else if expArg < -5.0 {
				expArg = -5.0
			}
			sigma *= math.Exp(expArg)
			if sigma < 1e-16 {
				sigma = 1e-16
			} else if sigma > 1e8 {
				sigma = 1e8
			}

			if gen%eigenPeriod == 0 || gen == 1 {
				bNew, evals := jacobiSymmetricEigen(cov)
				bMat = bNew
				needRepair := false
				for i, ev := range evals {
					if ev < 1e-28 {
						evals[i] = 1e-28
						needRepair = true
					}
					dDiag[i] = math.Sqrt(evals[i])
				}
				if needRepair {
					for r := 0; r < n; r++ {
						for c := r; c < n; c++ {
							var s float64
							for k := 0; k < n; k++ {
								s += bMat[r][k] * evals[k] * bMat[c][k]
							}
							cov[r][c] = s
							cov[c][r] = s
						}
					}
				}
			}

			if req.HasTargetFitness && globalBestF <= req.TargetFitness {
				break
			}

			maxD := dDiag[len(dDiag)-1]
			if sigma*maxD <= tolX {
				break
			}
			recentGenBest = append(recentGenBest, pop[0].rawF)
			if len(recentGenBest) > 15 {
				recentGenBest = recentGenBest[1:]
				minR, maxR := recentGenBest[0], recentGenBest[0]
				for _, v := range recentGenBest[1:] {
					if v < minR {
						minR = v
					}
					if v > maxR {
						maxR = v
					}
				}
				if maxR-minR <= tolFun && pop[len(pop)-1].rawF-pop[0].rawF <= tolFun {
					break
				}
			}
		}

		lastMean = mean
		lastSigma = sigma
		lastC = cov
		lastWeights = weights
		lastMu = mu
		lastLambda = lam
		lastMuEff = muEff

		if req.HasTargetFitness && globalBestF <= req.TargetFitness {
			break
		}
		if totalEvals >= maxEvals {
			break
		}
	}

	// Final eigendecomposition & SPD verification of C.
	bFinal, evalsFinal := jacobiSymmetricEigen(lastC)
	spdOK := len(evalsFinal) == n && evalsFinal[0] > 0
	var frobC, frobDiff float64
	for r := 0; r < n; r++ {
		for c := 0; c < n; c++ {
			if math.Abs(lastC[r][c]-lastC[c][r]) > 1e-12 {
				spdOK = false
			}
			var rec float64
			for k := 0; k < n; k++ {
				rec += bFinal[r][k] * evalsFinal[k] * bFinal[c][k]
			}
			diff := rec - lastC[r][c]
			frobDiff += diff * diff
			frobC += lastC[r][c] * lastC[r][c]
		}
	}
	eigDefect := math.Sqrt(frobDiff) / math.Max(1e-15, math.Sqrt(frobC))
	if eigDefect > 1e-9 {
		spdOK = false
	}
	condC := 1.0
	if len(evalsFinal) > 0 && evalsFinal[0] > 0 {
		condC = evalsFinal[len(evalsFinal)-1] / evalsFinal[0]
	}

	// Verify weight normalization and monotonicity.
	wOK := len(lastWeights) == lastMu
	var wCheck float64
	for i, w := range lastWeights {
		if w <= 0 || (i > 0 && w > lastWeights[i-1]+1e-14) {
			wOK = false
		}
		wCheck += w
	}
	if math.Abs(wCheck-1.0) > 1e-12 || lastMuEff < 1.0-1e-12 || lastMuEff > float64(lastMu)+1e-12 {
		wOK = false
	}

	// Verify monotone best-so-far trajectory.
	monoOK := len(bestHistory) > 0
	for i := 1; i < len(bestHistory); i++ {
		if bestHistory[i] > bestHistory[i-1]+1e-15 {
			monoOK = false
			break
		}
	}

	// Verify box feasibility.
	boxOK := true
	if hasBounds {
		for i := 0; i < n; i++ {
			if globalBestX[i] < req.LowerBounds[i]-1e-12 || globalBestX[i] > req.UpperBounds[i]+1e-12 {
				boxOK = false
				break
			}
		}
	}

	// Verify inverse-Hessian metric adaptation if reference Hessian H is available:
	// compute condition number of C^{1/2} * H * C^{1/2} and verify strong preconditioning reduction vs cond(H).
	metricOK := true
	var precondCond float64
	if len(refHess) == n {
		_, hEvals := jacobiSymmetricEigen(refHess)
		if hEvals[0] > 1e-12 {
			origCond := hEvals[n-1] / hEvals[0]
			// Build C^{1/2} = B * diag(sqrt(evalsFinal)) * B^T.
			cHalf := make([][]float64, n)
			for r := 0; r < n; r++ {
				cHalf[r] = make([]float64, n)
				for c := 0; c < n; c++ {
					var s float64
					for k := 0; k < n; k++ {
						s += bFinal[r][k] * math.Sqrt(math.Max(evalsFinal[k], 0)) * bFinal[c][k]
					}
					cHalf[r][c] = s
				}
			}
			tmp := make([][]float64, n)
			for r := 0; r < n; r++ {
				tmp[r] = make([]float64, n)
				for c := 0; c < n; c++ {
					var s float64
					for k := 0; k < n; k++ {
						s += refHess[r][k] * cHalf[k][c]
					}
					tmp[r][c] = s
				}
			}
			prod := make([][]float64, n)
			for r := 0; r < n; r++ {
				prod[r] = make([]float64, n)
				for c := 0; c < n; c++ {
					var s float64
					for k := 0; k < n; k++ {
						s += cHalf[r][k] * tmp[k][c]
					}
					prod[r][c] = s
				}
			}
			_, pEvals := jacobiSymmetricEigen(prod)
			if pEvals[0] > 0 {
				precondCond = pEvals[n-1] / pEvals[0]
				if origCond > 50.0 && precondCond >= 0.25*origCond {
					metricOK = false
				}
			}
		}
	}

	return MinimizeResult{
		Objective:                    req.Objective,
		Dimension:                    n,
		PopulationLambda:             lastLambda,
		ParentsMu:                    lastMu,
		MuEff:                        lastMuEff,
		Generations:                  totalGens,
		FunctionEvaluations:          totalEvals,
		RestartsPerformed:            restartsUsed,
		InitialBestFitness:           initialBestF,
		BestFitness:                  globalBestF,
		BestX:                        globalBestX,
		FinalMean:                    lastMean,
		FinalSigma:                   lastSigma,
		CovarianceConditionNumber:    condC,
		EigenDecompositionDefect:     eigDefect,
		PreconditionedHessianCond:    precondCond,
		BestFitnessTrajectory:        bestHistory,
		WeightsNormalizedVerified:    wOK,
		CovarianceSPDVerified:        spdOK,
		MonotoneBestFitnessVerified:  monoOK,
		BoxFeasibleVerified:          boxOK,
		InverseMetricAdaptedVerified: metricOK,
	}, nil
}

// BuildRotatedRosenbrockCMAESBenchmark builds a 5D rotated non-separable Rosenbrock valley benchmark.
func BuildRotatedRosenbrockCMAESBenchmark() MinimizeRequest {
	return MinimizeRequest{
		Objective:        "rotated_rosenbrock",
		Dimension:        5,
		InitialMean:      []float64{-1.2, 0.8, -0.5, 1.4, 0.2},
		InitialSigma:     0.6,
		PopulationLambda: 12,
		MaxGenerations:   700,
		TolFun:           1e-13,
		TolX:             1e-13,
		TargetFitness:    1e-9,
		HasTargetFitness: true,
		MirroredSampling: true,
		Seed:             20261110,
	}
}

// BuildRotatedEllipsoidMetricBenchmark builds a 6D rotated ellipsoid with condition number 10^4
// to demonstrate CMA-ES learning the inverse Hessian metric without any gradient evaluations.
func BuildRotatedEllipsoidMetricBenchmark() MinimizeRequest {
	return MinimizeRequest{
		Objective:        "rotated_ellipsoid",
		Dimension:        6,
		InitialMean:      []float64{2.0, -1.5, 1.0, -2.0, 1.5, -1.0},
		InitialSigma:     0.8,
		PopulationLambda: 12,
		MaxGenerations:   550,
		TolFun:           1e-14,
		TolX:             1e-14,
		MirroredSampling: true,
		Seed:             424242,
	}
}

// BuildMultimodalRastriginIPOPBenchmark builds a multimodal 4D Rastrigin minimization solved
// via IPOP-CMA-ES population-doubling restarts within [-5.12, 5.12]^4.
func BuildMultimodalRastriginIPOPBenchmark() MinimizeRequest {
	return MinimizeRequest{
		Objective:        "rastrigin",
		Dimension:        4,
		InitialMean:      []float64{3.2, -2.8, 2.4, -3.1},
		InitialSigma:     1.8,
		PopulationLambda: 10,
		MaxGenerations:   250,
		IPOPRestarts:     4,
		TargetFitness:    1e-8,
		HasTargetFitness: true,
		MirroredSampling: true,
		LowerBounds:      []float64{-5.12, -5.12, -5.12, -5.12},
		UpperBounds:      []float64{5.12, 5.12, 5.12, 5.12},
		Seed:             77777,
	}
}
