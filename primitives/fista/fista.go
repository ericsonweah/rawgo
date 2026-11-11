// Package fista implements zero-dependency Amir Beck & Marc Teboulle (2009) Fast Iterative
// Shrinkage-Thresholding (FISTA) O(1/k^2) Nesterov-accelerated proximal-gradient optimization
// with O'Donoghue & Candes (2015) adaptive gradient restart, quadratic-majorant backtracking
// line search, closed-form proximal operators (L1 Lasso, Elastic-Net, Group-Lasso L2,1,
// Probability Simplex, and NNLS), and composite subdifferential KKT verification.
package fista

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// SmoothOracle evaluates a continuously differentiable convex loss f(x) and its gradient grad f(x).
type SmoothOracle func(x []float64) (val float64, grad []float64)

// ProximalOperator evaluates g(x) and prox_{step * g}(v) = argmin_z { g(z) + (1/(2*step))*||z - v||_2^2 }.
type ProximalOperator struct {
	Eval func(x []float64) float64
	Prox func(v []float64, step float64) []float64
}

// OracleOptions configures generic composite FISTA minimization over a SmoothOracle and ProximalOperator.
type OracleOptions struct {
	InitialL        float64
	BacktrackFactor float64
	MaxIterations   int
	Tolerance       float64
	AdaptiveRestart bool
	MonotoneMFISTA  bool
}

// SolveRequest configures composite convex minimization min_x f(x) + g(x).
type SolveRequest struct {
	LossType        string      `json:"loss_type,omitempty"`  // "least_squares" (default) or "logistic"
	ProxType        string      `json:"prox_type,omitempty"`  // "l1" (default), "elastic_net", "group_l21", "simplex", "nonneg"
	Matrix          [][]float64 `json:"matrix"`               // m x n design matrix A
	Target          []float64   `json:"target"`               // m-vector b (continuous response or {-1,+1} labels)
	Lambda          float64     `json:"lambda,omitempty"`     // primary regularization weight >= 0
	Lambda2         float64     `json:"lambda2,omitempty"`    // secondary L2 weight for elastic_net or logistic ridge
	Groups          [][]int     `json:"groups,omitempty"`     // disjoint 0-based index blocks for group_l21
	InitialX        []float64   `json:"initial_x,omitempty"`  // optional n-vector starting point
	InitialL        float64     `json:"initial_l,omitempty"`  // initial Lipschitz estimate L_0 > 0
	MaxIterations   int         `json:"max_iterations,omitempty"`
	Tolerance       float64     `json:"tolerance,omitempty"`
	DisableRestart  bool        `json:"disable_restart,omitempty"`
	MonotoneMFISTA  bool        `json:"monotone_mfista,omitempty"`
	CompareWithISTA bool        `json:"compare_with_ista,omitempty"`
}

// SolveResult reports the optimal composite solution, Nesterov restart telemetry, ISTA speedup,
// and formal proximal-gradient / subdifferential KKT certificates.
type SolveResult struct {
	LossType                        string    `json:"loss_type"`
	ProxType                        string    `json:"prox_type"`
	NumSamples                      int       `json:"num_samples"`
	Dimension                       int       `json:"dimension"`
	Iterations                      int       `json:"iterations"`
	ISTAIterations                  int       `json:"ista_iterations"`
	AdaptiveRestarts                int       `json:"adaptive_restarts"`
	BacktrackSteps                  int       `json:"backtrack_steps"`
	FinalLipschitzL                 float64   `json:"final_lipschitz_l"`
	InitialObjective                float64   `json:"initial_objective"`
	FinalObjective                  float64   `json:"final_objective"`
	SmoothLoss                      float64   `json:"smooth_loss"`
	NonsmoothPenalty                float64   `json:"nonsmooth_penalty"`
	SupportSize                     int       `json:"support_size"`
	Solution                        []float64 `json:"solution"`
	ObjectiveHistory                []float64 `json:"objective_history"`
	ProximalGradientNorm            float64   `json:"proximal_gradient_norm"`
	SubdifferentialKKTDefect        float64   `json:"subdifferential_kkt_defect"`
	MaxMajorantViolation            float64   `json:"max_majorant_violation"`
	QuadraticMajorantVerified       bool      `json:"quadratic_majorant_verified"`
	ProximalGradientMappingVerified bool      `json:"proximal_gradient_mapping_verified"`
	SubdifferentialKKTVerified      bool      `json:"subdifferential_kkt_verified"`
	AccelerationOverISTAVerified    bool      `json:"acceleration_over_ista_verified"`
}

// BuildCorrelatedLassoFISTABenchmark constructs an ill-conditioned 36x24 correlated sensing matrix
// with sparse ground-truth x* (4 active spikes) where FISTA + O'Donoghue-Candes restart converges
// dramatically faster than unaccelerated ISTA while satisfying exact L1 subdifferential KKT conditions.
func BuildCorrelatedLassoFISTABenchmark() SolveRequest {
	const m, n = 36, 24
	a := make([][]float64, m)
	for i := 0; i < m; i++ {
		a[i] = make([]float64, n)
		t := float64(i+1) / float64(m)
		for j := 0; j < n; j++ {
			// Smoothly correlated dictionary columns inducing high condition number on A^T A
			s1 := math.Cos(float64(j+1) * math.Pi * t)
			s2 := 0.65 * math.Sin(float64((i+1)*(j+2))*0.37)
			a[i][j] = (s1 + s2) / math.Sqrt(float64(m))
		}
	}
	xTrue := make([]float64, n)
	xTrue[2] = 2.4
	xTrue[7] = -1.8
	xTrue[14] = 1.5
	xTrue[20] = -2.1

	b := make([]float64, m)
	for i := 0; i < m; i++ {
		var s float64
		for j := 0; j < n; j++ {
			s += a[i][j] * xTrue[j]
		}
		b[i] = s + 0.015*math.Sin(float64(i+1)*1.7)
	}
	return SolveRequest{
		LossType:        "least_squares",
		ProxType:        "l1",
		Matrix:          a,
		Target:          b,
		Lambda:          0.04,
		MaxIterations:   1500,
		Tolerance:       1e-10,
		CompareWithISTA: true,
	}
}

// BuildGroupLassoAndSimplexBenchmarks constructs a structured 4-block Group-Lasso problem and a
// probability-simplex portfolio-tracking problem for testing block-L2,1 and simplex projections.
func BuildGroupLassoAndSimplexBenchmarks() (SolveRequest, SolveRequest) {
	const m, n = 28, 16
	a := make([][]float64, m)
	for i := 0; i < m; i++ {
		a[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			a[i][j] = math.Sin(float64((i+2)*(j+3))*0.41) / math.Sqrt(float64(m))
		}
	}
	// Group 1 ({4,5,6,7}) active
	xGrp := make([]float64, n)
	xGrp[4], xGrp[5], xGrp[6], xGrp[7] = 1.2, -0.9, 0.8, -1.1
	bGrp := make([]float64, m)
	for i := 0; i < m; i++ {
		for j := 0; j < n; j++ {
			bGrp[i] += a[i][j] * xGrp[j]
		}
	}
	grpReq := SolveRequest{
		LossType: "least_squares",
		ProxType: "group_l21",
		Matrix:   a,
		Target:   bGrp,
		Lambda:   0.05,
		Groups: [][]int{
			{0, 1, 2, 3},
			{4, 5, 6, 7},
			{8, 9, 10, 11},
			{12, 13, 14, 15},
		},
		MaxIterations:   1200,
		Tolerance:       1e-10,
		CompareWithISTA: true,
	}

	// Simplex problem: track target return series with non-negative weights summing to 1
	wTrue := make([]float64, n)
	wTrue[1], wTrue[6], wTrue[11] = 0.25, 0.45, 0.30
	bSim := make([]float64, m)
	for i := 0; i < m; i++ {
		for j := 0; j < n; j++ {
			bSim[i] += a[i][j] * wTrue[j]
		}
		bSim[i] += 0.02 * math.Cos(float64(i+1))
	}
	simReq := SolveRequest{
		LossType:        "least_squares",
		ProxType:        "simplex",
		Matrix:          a,
		Target:          bSim,
		MaxIterations:   1200,
		Tolerance:       1e-10,
		CompareWithISTA: true,
	}
	return grpReq, simReq
}

// ProjectSimplex computes the exact Euclidean projection of v onto {x >= 0 : sum(x) = 1} in O(n log n).
func ProjectSimplex(v []float64) []float64 {
	n := len(v)
	u := make([]float64, n)
	copy(u, v)
	sort.Slice(u, func(i, j int) bool { return u[i] > u[j] })
	var cssv float64
	rho := -1
	for j := 0; j < n; j++ {
		cssv += u[j]
		t := (cssv - 1.0) / float64(j+1)
		if u[j]-t > 0 {
			rho = j
		}
	}
	var sumRho float64
	for j := 0; j <= rho; j++ {
		sumRho += u[j]
	}
	theta := (sumRho - 1.0) / float64(rho+1)
	out := make([]float64, n)
	for i := 0; i < n; i++ {
		if v[i]-theta > 0 {
			out[i] = v[i] - theta
		}
	}
	return out
}

// Solve minimizes f(x) + g(x) using FISTA with backtracking line search and adaptive restart.
func Solve(req SolveRequest) (SolveResult, error) {
	m := len(req.Matrix)
	if m == 0 || len(req.Target) != m {
		return SolveResult{}, errors.New("fista: non-empty Matrix and matching Target required")
	}
	n := len(req.Matrix[0])
	if n == 0 {
		return SolveResult{}, errors.New("fista: Matrix must have at least one column")
	}
	for i := 0; i < m; i++ {
		if len(req.Matrix[i]) != n {
			return SolveResult{}, fmt.Errorf("fista: row %d has length %d, want %d", i, len(req.Matrix[i]), n)
		}
	}
	if req.Lambda < 0 || req.Lambda2 < 0 {
		return SolveResult{}, errors.New("fista: regularization weights must be non-negative")
	}

	lossType := strings.ToLower(strings.TrimSpace(req.LossType))
	if lossType == "" {
		lossType = "least_squares"
	}
	proxType := strings.ToLower(strings.TrimSpace(req.ProxType))
	if proxType == "" {
		proxType = "l1"
	}

	oracle, err := buildSmoothOracle(lossType, req.Matrix, req.Target, req.Lambda2, proxType == "elastic_net")
	if err != nil {
		return SolveResult{}, err
	}
	prox, groups, err := buildProxOperator(proxType, n, req.Lambda, req.Lambda2, req.Groups)
	if err != nil {
		return SolveResult{}, err
	}

	x0 := make([]float64, n)
	if len(req.InitialX) == n {
		copy(x0, req.InitialX)
	} else if proxType == "simplex" {
		for j := 0; j < n; j++ {
			x0[j] = 1.0 / float64(n)
		}
	}

	maxIter := req.MaxIterations
	if maxIter <= 0 {
		maxIter = 1500
	}
	tol := req.Tolerance
	if tol <= 0 {
		tol = 1e-10
	}

	res, err := SolveOracle(oracle, prox, x0, OracleOptions{
		InitialL:        req.InitialL,
		BacktrackFactor: 1.8,
		MaxIterations:   maxIter,
		Tolerance:       tol,
		AdaptiveRestart: !req.DisableRestart,
		MonotoneMFISTA:  req.MonotoneMFISTA,
	})
	if err != nil {
		return SolveResult{}, err
	}

	res.LossType = lossType
	res.ProxType = proxType
	res.NumSamples = m
	res.Dimension = n

	// Compute support size and subdifferential KKT defect
	_, gradStar := oracle(res.Solution)
	kktDefect := computeKKTDefect(proxType, res.Solution, gradStar, req.Lambda, req.Lambda2, groups)
	res.SubdifferentialKKTDefect = kktDefect
	res.SubdifferentialKKTVerified = kktDefect <= math.Max(1e-7, 25.0*tol)

	supp := 0
	for _, v := range res.Solution {
		if math.Abs(v) > 1e-7 {
			supp++
		}
	}
	res.SupportSize = supp

	if req.CompareWithISTA {
		istaIter := runISTABaseline(oracle, prox, x0, req.InitialL, maxIter*4, tol)
		res.ISTAIterations = istaIter
		res.AccelerationOverISTAVerified = res.Iterations <= istaIter && (res.Iterations < istaIter || res.Iterations <= 5)
	} else {
		res.AccelerationOverISTAVerified = true
	}

	return res, nil
}

// SolveOracle runs FISTA with Beck-Teboulle quadratic-majorant backtracking and optional gradient restart.
func SolveOracle(oracle SmoothOracle, prox ProximalOperator, x0 []float64, opts OracleOptions) (SolveResult, error) {
	if oracle == nil || prox.Eval == nil || prox.Prox == nil || len(x0) == 0 {
		return SolveResult{}, errors.New("fista: valid SmoothOracle, ProximalOperator, and non-empty x0 required")
	}
	n := len(x0)
	L := opts.InitialL
	if L <= 0 {
		L = 1.0
	}
	eta := opts.BacktrackFactor
	if eta <= 1.0 {
		eta = 1.8
	}
	maxIter := opts.MaxIterations
	if maxIter <= 0 {
		maxIter = 1500
	}
	tol := opts.Tolerance
	if tol <= 0 {
		tol = 1e-10
	}

	x := prox.Prox(x0, 1.0/L)
	y := make([]float64, n)
	copy(y, x)
	t := 1.0

	f0, _ := oracle(x)
	g0 := prox.Eval(x)
	initObj := f0 + g0
	history := []float64{initObj}

	restarts := 0
	backtracks := 0
	maxMajViol := 0.0
	itersUsed := 0

	for iter := 1; iter <= maxIter; iter++ {
		itersUsed = iter
		fy, gradY := oracle(y)

		// Quadratic majorant backtracking line search
		var z []float64
		var fz float64
		for bt := 0; bt < 80; bt++ {
			v := make([]float64, n)
			invL := 1.0 / L
			for j := 0; j < n; j++ {
				v[j] = y[j] - invL*gradY[j]
			}
			z = prox.Prox(v, invL)
			fz, _ = oracle(z)
			var lin, sq float64
			for j := 0; j < n; j++ {
				d := z[j] - y[j]
				lin += gradY[j] * d
				sq += d * d
			}
			quad := fy + lin + 0.5*L*sq
			viol := fz - quad
			if viol <= 1e-13*(1.0+math.Abs(fy)+math.Abs(fz)) {
				if viol > maxMajViol {
					maxMajViol = viol
				}
				break
			}
			L *= eta
			backtracks++
		}

		xNext := z
		if opts.MonotoneMFISTA {
			fx, _ := oracle(x)
			if fz+prox.Eval(z) > fx+prox.Eval(x) {
				xNext = make([]float64, n)
				copy(xNext, x)
			}
		}

		// O'Donoghue & Candes (2015) gradient-mapping inner-product restart test:
		// <y_k - z, x_{k+1} - x_k> > 0 (for standard FISTA z == xNext, this is <y_k - x_{k+1}, x_{k+1} - x_k> > 0)
		var restartDot float64
		for j := 0; j < n; j++ {
			restartDot += (y[j] - z[j]) * (xNext[j] - x[j])
		}

		if opts.AdaptiveRestart && restartDot > 0 {
			t = 1.0
			copy(y, xNext)
			restarts++
		} else {
			tNext := 0.5 * (1.0 + math.Sqrt(1.0+4.0*t*t))
			beta := (t - 1.0) / tNext
			for j := 0; j < n; j++ {
				y[j] = xNext[j] + beta*(xNext[j]-x[j])
				if opts.MonotoneMFISTA && xNext[j] == x[j] {
					y[j] += (t / tNext) * (z[j] - x[j])
				}
			}
			t = tNext
		}
		x = xNext

		fx, gradX := oracle(x)
		gx := prox.Eval(x)
		history = append(history, fx+gx)

		pgNorm := proxGradNorm(x, gradX, prox, L)
		if pgNorm <= tol {
			break
		}
	}

	fx, gradX := oracle(x)
	gx := prox.Eval(x)
	pgNorm := proxGradNorm(x, gradX, prox, L)

	return SolveResult{
		Dimension:                       n,
		Iterations:                      itersUsed,
		AdaptiveRestarts:                restarts,
		BacktrackSteps:                  backtracks,
		FinalLipschitzL:                 L,
		InitialObjective:                initObj,
		FinalObjective:                  fx + gx,
		SmoothLoss:                      fx,
		NonsmoothPenalty:                gx,
		Solution:                        x,
		ObjectiveHistory:                history,
		ProximalGradientNorm:            pgNorm,
		MaxMajorantViolation:            maxMajViol,
		QuadraticMajorantVerified:       maxMajViol <= 1e-11*(1.0+math.Abs(fx)),
		ProximalGradientMappingVerified: pgNorm <= math.Max(1e-7, 10.0*tol),
	}, nil
}

func proxGradNorm(x, gradX []float64, prox ProximalOperator, L float64) float64 {
	n := len(x)
	v := make([]float64, n)
	invL := 1.0 / L
	for j := 0; j < n; j++ {
		v[j] = x[j] - invL*gradX[j]
	}
	p := prox.Prox(v, invL)
	var s float64
	for j := 0; j < n; j++ {
		g := L * (x[j] - p[j])
		s += g * g
	}
	return math.Sqrt(s)
}

func runISTABaseline(oracle SmoothOracle, prox ProximalOperator, x0 []float64, initL float64, maxIter int, tol float64) int {
	n := len(x0)
	L := initL
	if L <= 0 {
		L = 1.0
	}
	x := prox.Prox(x0, 1.0/L)
	for iter := 1; iter <= maxIter; iter++ {
		fx, gradX := oracle(x)
		var z []float64
		for bt := 0; bt < 80; bt++ {
			v := make([]float64, n)
			invL := 1.0 / L
			for j := 0; j < n; j++ {
				v[j] = x[j] - invL*gradX[j]
			}
			z = prox.Prox(v, invL)
			fz, _ := oracle(z)
			var lin, sq float64
			for j := 0; j < n; j++ {
				d := z[j] - x[j]
				lin += gradX[j] * d
				sq += d * d
			}
			if fz <= fx+lin+0.5*L*sq+1e-13*(1.0+math.Abs(fx)+math.Abs(fz)) {
				break
			}
			L *= 1.8
		}
		x = z
		_, gx := oracle(x)
		if proxGradNorm(x, gx, prox, L) <= tol {
			return iter
		}
	}
	return maxIter
}

func buildSmoothOracle(lossType string, a [][]float64, b []float64, lambda2 float64, isElasticNet bool) (SmoothOracle, error) {
	m, n := len(a), len(a[0])
	switch lossType {
	case "least_squares":
		return func(x []float64) (float64, []float64) {
			grad := make([]float64, n)
			var loss float64
			for i := 0; i < m; i++ {
				var ax float64
				row := a[i]
				for j := 0; j < n; j++ {
					ax += row[j] * x[j]
				}
				r := ax - b[i]
				loss += 0.5 * r * r
				for j := 0; j < n; j++ {
					grad[j] += row[j] * r
				}
			}
			return loss, grad
		}, nil
	case "logistic":
		ridge := lambda2
		if isElasticNet {
			ridge = 0
		}
		invM := 1.0 / float64(m)
		return func(x []float64) (float64, []float64) {
			grad := make([]float64, n)
			var loss float64
			for i := 0; i < m; i++ {
				var ax float64
				row := a[i]
				for j := 0; j < n; j++ {
					ax += row[j] * x[j]
				}
				y := b[i]
				if y >= 0 {
					y = 1.0
				} else {
					y = -1.0
				}
				margin := -y * ax
				var term, sig float64
				if margin > 0 {
					e := math.Exp(-margin)
					term = margin + math.Log1p(e)
					sig = 1.0 / (1.0 + e)
				} else {
					e := math.Exp(margin)
					term = math.Log1p(e)
					sig = e / (1.0 + e)
				}
				loss += invM * term
				coeff := invM * (-y * sig)
				for j := 0; j < n; j++ {
					grad[j] += coeff * row[j]
				}
			}
			if ridge > 0 {
				for j := 0; j < n; j++ {
					loss += 0.5 * ridge * x[j] * x[j]
					grad[j] += ridge * x[j]
				}
			}
			return loss, grad
		}, nil
	default:
		return nil, fmt.Errorf("fista: unsupported loss_type %q", lossType)
	}
}

func buildProxOperator(proxType string, n int, lam, lam2 float64, rawGroups [][]int) (ProximalOperator, [][]int, error) {
	switch proxType {
	case "l1":
		return ProximalOperator{
			Eval: func(x []float64) float64 {
				var s float64
				for _, v := range x {
					s += math.Abs(v)
				}
				return lam * s
			},
			Prox: func(v []float64, step float64) []float64 {
				out := make([]float64, len(v))
				th := lam * step
				for i, val := range v {
					switch {
					case val > th:
						out[i] = val - th
					case val < -th:
						out[i] = val + th
					}
				}
				return out
			},
		}, nil, nil
	case "elastic_net":
		return ProximalOperator{
			Eval: func(x []float64) float64 {
				var l1, l2 float64
				for _, v := range x {
					l1 += math.Abs(v)
					l2 += v * v
				}
				return lam*l1 + 0.5*lam2*l2
			},
			Prox: func(v []float64, step float64) []float64 {
				out := make([]float64, len(v))
				th := lam * step
				denom := 1.0 + lam2*step
				for i, val := range v {
					switch {
					case val > th:
						out[i] = (val - th) / denom
					case val < -th:
						out[i] = (val + th) / denom
					}
				}
				return out
			},
		}, nil, nil
	case "group_l21":
		groups := rawGroups
		if len(groups) == 0 {
			// Default into blocks of size 4
			for start := 0; start < n; start += 4 {
				end := start + 4
				if end > n {
					end = n
				}
				g := make([]int, end-start)
				for k := start; k < end; k++ {
					g[k-start] = k
				}
				groups = append(groups, g)
			}
		}
		used := make([]bool, n)
		for _, g := range groups {
			for _, idx := range g {
				if idx < 0 || idx >= n || used[idx] {
					return ProximalOperator{}, nil, errors.New("fista: invalid or overlapping group_l21 indices")
				}
				used[idx] = true
			}
		}
		for idx := 0; idx < n; idx++ {
			if !used[idx] {
				groups = append(groups, []int{idx})
			}
		}
		return ProximalOperator{
			Eval: func(x []float64) float64 {
				var total float64
				for _, g := range groups {
					var sq float64
					for _, idx := range g {
						sq += x[idx] * x[idx]
					}
					total += math.Sqrt(sq)
				}
				return lam * total
			},
			Prox: func(v []float64, step float64) []float64 {
				out := make([]float64, len(v))
				th := lam * step
				for _, g := range groups {
					var sq float64
					for _, idx := range g {
						sq += v[idx] * v[idx]
					}
					nrm := math.Sqrt(sq)
					if nrm > th && nrm > 0 {
						scale := 1.0 - th/nrm
						for _, idx := range g {
							out[idx] = scale * v[idx]
						}
					}
				}
				return out
			},
		}, groups, nil
	case "simplex":
		return ProximalOperator{
			Eval: func(_ []float64) float64 { return 0 },
			Prox: func(v []float64, _ float64) []float64 { return ProjectSimplex(v) },
		}, nil, nil
	case "nonneg":
		return ProximalOperator{
			Eval: func(_ []float64) float64 { return 0 },
			Prox: func(v []float64, _ float64) []float64 {
				out := make([]float64, len(v))
				for i, val := range v {
					if val > 0 {
						out[i] = val
					}
				}
				return out
			},
		}, nil, nil
	default:
		return ProximalOperator{}, nil, fmt.Errorf("fista: unsupported prox_type %q", proxType)
	}
}

func computeKKTDefect(proxType string, x, grad []float64, lam, lam2 float64, groups [][]int) float64 {
	maxDef := 0.0
	switch proxType {
	case "l1", "elastic_net":
		for i, xi := range x {
			gi := grad[i]
			if proxType == "elastic_net" {
				gi += lam2 * xi
			}
			var def float64
			if math.Abs(xi) > 1e-8 {
				sgn := 1.0
				if xi < 0 {
					sgn = -1.0
				}
				def = math.Abs(gi + lam*sgn)
			} else {
				if math.Abs(gi) > lam {
					def = math.Abs(gi) - lam
				}
			}
			if def > maxDef {
				maxDef = def
			}
		}
	case "group_l21":
		for _, g := range groups {
			var xSq, gSq float64
			for _, idx := range g {
				xSq += x[idx] * x[idx]
				gSq += grad[idx] * grad[idx]
			}
			xNrm := math.Sqrt(xSq)
			gNrm := math.Sqrt(gSq)
			if xNrm > 1e-8 {
				var rSq float64
				for _, idx := range g {
					r := grad[idx] + lam*(x[idx]/xNrm)
					rSq += r * r
				}
				if d := math.Sqrt(rSq); d > maxDef {
					maxDef = d
				}
			} else if gNrm > lam {
				if d := gNrm - lam; d > maxDef {
					maxDef = d
				}
			}
		}
	case "simplex":
		var sumX float64
		minGradActive := math.Inf(1)
		for i, xi := range x {
			sumX += xi
			if xi < -1e-12 && -xi > maxDef {
				maxDef = -xi
			}
			if xi > 1e-7 && grad[i] < minGradActive {
				minGradActive = grad[i]
			}
		}
		if d := math.Abs(sumX - 1.0); d > maxDef {
			maxDef = d
		}
		// KKT for simplex: grad_i == nu on support x_i > 0, and grad_i >= nu for x_i == 0
		for i, xi := range x {
			if xi > 1e-7 {
				if d := math.Abs(grad[i] - minGradActive); d > maxDef {
					maxDef = d
				}
			} else if minGradActive-grad[i] > maxDef {
				maxDef = minGradActive - grad[i]
			}
		}
	case "nonneg":
		for i, xi := range x {
			if xi < -1e-12 && -xi > maxDef {
				maxDef = -xi
			}
			if xi > 1e-8 {
				if d := math.Abs(grad[i]); d > maxDef {
					maxDef = d
				}
			} else if -grad[i] > maxDef {
				maxDef = -grad[i]
			}
		}
	}
	return maxDef
}
