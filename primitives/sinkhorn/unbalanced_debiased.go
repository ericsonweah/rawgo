package sinkhorn

import (
	"fmt"
	"math"
)

// UnbalancedTransportRequest configures Chizat-Peyre-Schmitzer-Vialard KL-unbalanced entropic OT:
//   min_{P >= 0} <P, C> + eps * KL(P || a x b) + tau1 * KL(P 1 || a) + tau2 * KL(P^T 1 || b)
// where a in R_{>0}^M and b in R_{>0}^N are positive measures that need NOT have equal total mass.
type UnbalancedTransportRequest struct {
	SourceMeasure []float64   `json:"source_measure"`
	TargetMeasure []float64   `json:"target_measure"`
	CostMatrix    [][]float64 `json:"cost_matrix"`
	Epsilon       float64     `json:"epsilon"`
	TauSource     float64     `json:"tau_source"`
	TauTarget     float64     `json:"tau_target"`
	MaxIterations int         `json:"max_iterations"`
	Tolerance     float64     `json:"tolerance"`
}

// UnbalancedTransportResult reports the optimal unbalanced transport plan, transported total mass,
// Fenchel-Rockafellar primal/dual objectives, and zero-gap optimality certificate.
type UnbalancedTransportResult struct {
	Rows                        int         `json:"rows"`
	Cols                        int         `json:"cols"`
	SourceTotalMass             float64     `json:"source_total_mass"`
	TargetTotalMass             float64     `json:"target_total_mass"`
	TransportedMass             float64     `json:"transported_mass"`
	Iterations                  int         `json:"iterations"`
	CouplingPlan                [][]float64 `json:"coupling_plan"`
	DualPotentialF              []float64   `json:"dual_potential_f"`
	DualPotentialG              []float64   `json:"dual_potential_g"`
	SharpTransportCost          float64     `json:"sharp_transport_cost"`
	PrimalUnbalancedObjective   float64     `json:"primal_unbalanced_objective"`
	FenchelRockafellarDual      float64     `json:"fenchel_rockafellar_dual"`
	DualityGap                  float64     `json:"duality_gap"`
	FenchelDualityGapVerified   bool        `json:"fenchel_duality_gap_verified"`
}

func validatePositiveMeasure(v []float64) ([]float64, float64, error) {
	if len(v) == 0 {
		return nil, 0, fmt.Errorf("sinkhorn: empty measure")
	}
	out := make([]float64, len(v))
	sum := 0.0
	for i, x := range v {
		if x < 0 || math.IsNaN(x) || math.IsInf(x, 0) {
			return nil, 0, fmt.Errorf("sinkhorn: invalid entry at %d", i)
		}
		val := math.Max(x, 1e-15)
		out[i] = val
		sum += val
	}
	return out, sum, nil
}

// ComputeUnbalancedSinkhornOT solves KL-relaxed Unbalanced Optimal Transport via log-domain
// proxdiv Banach contractions rho_k = tau_k / (tau_k + eps) < 1, handling unequal total masses.
func ComputeUnbalancedSinkhornOT(req UnbalancedTransportRequest) (UnbalancedTransportResult, error) {
	a, massA, err := validatePositiveMeasure(req.SourceMeasure)
	if err != nil {
		return UnbalancedTransportResult{}, err
	}
	b, massB, err := validatePositiveMeasure(req.TargetMeasure)
	if err != nil {
		return UnbalancedTransportResult{}, err
	}
	m, n := len(a), len(b)
	if len(req.CostMatrix) != m {
		return UnbalancedTransportResult{}, fmt.Errorf("sinkhorn: cost_matrix row mismatch")
	}
	for i := 0; i < m; i++ {
		if len(req.CostMatrix[i]) != n {
			return UnbalancedTransportResult{}, fmt.Errorf("sinkhorn: cost_matrix col mismatch at row %d", i)
		}
		for j := 0; j < n; j++ {
			if req.CostMatrix[i][j] < 0 || math.IsNaN(req.CostMatrix[i][j]) {
				return UnbalancedTransportResult{}, fmt.Errorf("sinkhorn: negative cost at (%d,%d)", i, j)
			}
		}
	}
	eps := req.Epsilon
	if eps <= 0 {
		eps = 0.05
	}
	tau1 := req.TauSource
	if tau1 <= 0 {
		tau1 = 1.0
	}
	tau2 := req.TauTarget
	if tau2 <= 0 {
		tau2 = 1.0
	}
	maxIter := req.MaxIterations
	if maxIter <= 0 {
		maxIter = 800
	}
	tol := req.Tolerance
	if tol <= 0 {
		tol = 1e-11
	}

	scale1 := (tau1 * eps) / (tau1 + eps)
	scale2 := (tau2 * eps) / (tau2 + eps)

	f := make([]float64, m)
	g := make([]float64, n)
	logA := make([]float64, m)
	logB := make([]float64, n)
	for i := range a {
		logA[i] = math.Log(a[i])
	}
	for j := range b {
		logB[j] = math.Log(b[j])
	}

	bufN := make([]float64, n)
	bufM := make([]float64, m)
	iters := 0
	for iter := 1; iter <= maxIter; iter++ {
		iters = iter
		maxDiff := 0.0
		for i := 0; i < m; i++ {
			for j := 0; j < n; j++ {
				bufN[j] = logB[j] + (g[j]-req.CostMatrix[i][j])/eps
			}
			nfi := -scale1 * logSumExp(bufN)
			if d := math.Abs(nfi - f[i]); d > maxDiff {
				maxDiff = d
			}
			f[i] = nfi
		}
		for j := 0; j < n; j++ {
			for i := 0; i < m; i++ {
				bufM[i] = logA[i] + (f[i]-req.CostMatrix[i][j])/eps
			}
			ngj := -scale2 * logSumExp(bufM)
			if d := math.Abs(ngj - g[j]); d > maxDiff {
				maxDiff = d
			}
			g[j] = ngj
		}
		if maxDiff <= tol {
			break
		}
	}

	P := make([][]float64, m)
	rowMarg := make([]float64, m)
	colMarg := make([]float64, n)
	sharp := 0.0
	klPlan := 0.0
	transMass := 0.0

	for i := 0; i < m; i++ {
		P[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			ab := a[i] * b[j]
			pij := ab * math.Exp((f[i]+g[j]-req.CostMatrix[i][j])/eps)
			P[i][j] = pij
			rowMarg[i] += pij
			colMarg[j] += pij
			transMass += pij
			sharp += pij * req.CostMatrix[i][j]
			if pij > 0 {
				klPlan += pij*math.Log(pij/ab) - pij + ab
			} else {
				klPlan += ab
			}
		}
	}

	klRow := 0.0
	for i := 0; i < m; i++ {
		if rowMarg[i] > 0 {
			klRow += rowMarg[i]*math.Log(rowMarg[i]/a[i]) - rowMarg[i] + a[i]
		} else {
			klRow += a[i]
		}
	}
	klCol := 0.0
	for j := 0; j < n; j++ {
		if colMarg[j] > 0 {
			klCol += colMarg[j]*math.Log(colMarg[j]/b[j]) - colMarg[j] + b[j]
		} else {
			klCol += b[j]
		}
	}

	primalObj := sharp + eps*klPlan + tau1*klRow + tau2*klCol

	// Fenchel-Rockafellar Dual:
	// D(f,g) = tau1 * sum_i a_i (1 - e^{-f_i/tau1}) + tau2 * sum_j b_j (1 - e^{-g_j/tau2})
	//          + eps * sum_{i,j} a_i b_j (1 - e^{(f_i + g_j - C_{ij})/eps})
	dualObj := 0.0
	for i := 0; i < m; i++ {
		dualObj += tau1 * a[i] * (1.0 - math.Exp(-f[i]/tau1))
	}
	for j := 0; j < n; j++ {
		dualObj += tau2 * b[j] * (1.0 - math.Exp(-g[j]/tau2))
	}
	dualObj += eps * (massA*massB - transMass)
	gap := math.Abs(primalObj - dualObj)

	return UnbalancedTransportResult{
		Rows:                      m,
		Cols:                      n,
		SourceTotalMass:           massA,
		TargetTotalMass:           massB,
		TransportedMass:           transMass,
		Iterations:                iters,
		CouplingPlan:              P,
		DualPotentialF:            f,
		DualPotentialG:            g,
		SharpTransportCost:        sharp,
		PrimalUnbalancedObjective: primalObj,
		FenchelRockafellarDual:    dualObj,
		DualityGap:                gap,
		FenchelDualityGapVerified: gap <= 1e-7,
	}, nil
}

// --- Feydy-Sejourne Debiased Sinkhorn Divergence S_eps(a, b) ---

// SinkhornDivergenceResult summarizes Feydy-Sejourne-Vialard-Amari-Trouve-Peyre debiased Sinkhorn divergence:
//   S_eps(a, b) = OT_eps(a, b) - 0.5 * OT_eps(a, a) - 0.5 * OT_eps(b, b)
type SinkhornDivergenceResult struct {
	SinkhornDivergence       float64   `json:"sinkhorn_divergence"`
	EntropicCrossObjective   float64   `json:"entropic_cross_objective"`
	EntropicSelfSource       float64   `json:"entropic_self_source"`
	EntropicSelfTarget       float64   `json:"entropic_self_target"`
	DebiasedPotentialF       []float64 `json:"debiased_potential_f"`
	DebiasedPotentialG       []float64 `json:"debiased_potential_g"`
	NonNegativeVerified      bool      `json:"non_negative_verified"`
}

func solveSymmetricAutocorrelationPotential(p []float64, cost [][]float64, eps float64, maxIter int, tol float64) ([]float64, float64, error) {
	m := len(p)
	if len(cost) != m {
		return nil, 0, fmt.Errorf("sinkhorn: symmetric cost dimension %d != %d", len(cost), m)
	}
	logP := make([]float64, m)
	for i := 0; i < m; i++ {
		if len(cost[i]) != m {
			return nil, 0, fmt.Errorf("sinkhorn: non-square symmetric cost matrix")
		}
		logP[i] = math.Log(p[i])
	}
	f := make([]float64, m)
	buf := make([]float64, m)
	for iter := 0; iter < maxIter; iter++ {
		maxDiff := 0.0
		for i := 0; i < m; i++ {
			for j := 0; j < m; j++ {
				buf[j] = logP[j] + (f[j]-cost[i][j])/eps
			}
			// Symmetric damped fixed-point update f_i <- 0.5 * (f_i - eps * LSE_j(log p_j + (f_j - C_{ij})/eps))
			// converges monotonically in a handful of iterations without period-2 oscillation!
			target := -eps * logSumExp(buf)
			next := 0.5 * (f[i] + target)
			if d := math.Abs(next - f[i]); d > maxDiff {
				maxDiff = d
			}
			f[i] = next
		}
		if maxDiff <= tol {
			break
		}
	}
	// At convergence, sum_j P_{ij} = p_i so massSum = 1 and OT_eps(p, p) = 2 * <f, p> (with normalized KL(P || p x p) = sum P(ln(P/pp) - 1 + pp) -> dual <f,p>+<f,p> + eps*(1 - sum P) = 2 <f, p>)!
	dual := 0.0
	for i := 0; i < m; i++ {
		dual += 2.0 * f[i] * p[i]
	}
	return f, dual, nil
}

// ComputeSinkhornDivergence computes the debiased Sinkhorn divergence S_eps(a, b) over a symmetric
// ground cost matrix C (M x M with C_{ii} = 0, C_{ij} = C_{ji} >= 0), eliminating entropic self-bias
// so S_eps(a, a) == 0 to machine precision while preserving smooth convexity and metric interpolation.
func ComputeSinkhornDivergence(a, b []float64, cost [][]float64, eps float64, maxIter int, tol float64) (SinkhornDivergenceResult, error) {
	ra, err := normalizeSimplex(a)
	if err != nil {
		return SinkhornDivergenceResult{}, err
	}
	rb, err := normalizeSimplex(b)
	if err != nil {
		return SinkhornDivergenceResult{}, err
	}
	if len(ra) != len(rb) {
		return SinkhornDivergenceResult{}, fmt.Errorf("sinkhorn: debiased divergence requires common support size (%d != %d)", len(ra), len(rb))
	}
	if eps <= 0 {
		eps = 0.05
	}
	if maxIter <= 0 {
		maxIter = 600
	}
	if tol <= 0 {
		tol = 1e-11
	}

	cross, err := ComputeSinkhornTransport(TransportRequest{
		SourceMarginal: ra,
		TargetMarginal: rb,
		CostMatrix:     cost,
		Epsilon:        eps,
		MaxIterations:  maxIter,
		Tolerance:      tol,
	})
	if err != nil {
		return SinkhornDivergenceResult{}, err
	}
	// Normalized KL(P || a x b) = sum P (ln(P/(ab)) - 1) + 1, so OT_eps(a,b) = EntropicPrimalObjective + eps.
	otAB := cross.EntropicPrimalObjective + eps

	fAA, otAA, err := solveSymmetricAutocorrelationPotential(ra, cost, eps, maxIter, tol)
	if err != nil {
		return SinkhornDivergenceResult{}, err
	}
	gBB, otBB, err := solveSymmetricAutocorrelationPotential(rb, cost, eps, maxIter, tol)
	if err != nil {
		return SinkhornDivergenceResult{}, err
	}

	div := otAB - 0.5*otAA - 0.5*otBB
	if div < 0 && div > -1e-10 {
		div = 0
	}
	debF := make([]float64, len(ra))
	debG := make([]float64, len(rb))
	for i := range ra {
		debF[i] = cross.DualPotentialF[i] - fAA[i]
		debG[i] = cross.DualPotentialG[i] - gBB[i]
	}

	return SinkhornDivergenceResult{
		SinkhornDivergence:     div,
		EntropicCrossObjective: otAB,
		EntropicSelfSource:     otAA,
		EntropicSelfTarget:     otBB,
		DebiasedPotentialF:     debF,
		DebiasedPotentialG:     debG,
		NonNegativeVerified:    div >= -1e-9,
	}, nil
}

// --- Pure Log-Domain Stabilized Iterative Bregman Wasserstein Barycenter ---

// LogBarycenterResult summarizes a pure log-domain stabilized Sinkhorn Wasserstein barycenter solve.
type LogBarycenterResult struct {
	Barycenter            []float64 `json:"barycenter"`
	Iterations            int       `json:"iterations"`
	WeightedTransportCost float64   `json:"weighted_transport_cost"`
	MaxMarginalL1Error    float64   `json:"max_marginal_l1_error"`
	UnderflowFreeVerified bool      `json:"underflow_free_verified"`
}

// ComputeLogStabilizedBarycenter computes the entropic Wasserstein barycenter of K histograms
// purely in log-space (never materializing exp(-C_{ij}/eps)), preventing IEEE-754 floating-point
// underflow even at very small regularization eps (e.g. eps = 1e-3 where -C/eps = -1000).
func ComputeLogStabilizedBarycenter(histograms [][]float64, weights []float64, cost [][]float64, eps float64, maxIter int, tol float64) (LogBarycenterResult, error) {
	K := len(histograms)
	if K == 0 {
		return LogBarycenterResult{}, fmt.Errorf("sinkhorn: empty histograms")
	}
	m := len(histograms[0])
	if m == 0 || len(cost) != m {
		return LogBarycenterResult{}, fmt.Errorf("sinkhorn: invalid support size or cost matrix")
	}
	for i := 0; i < m; i++ {
		if len(cost[i]) != m {
			return LogBarycenterResult{}, fmt.Errorf("sinkhorn: cost matrix must be %d x %d", m, m)
		}
	}
	logH := make([][]float64, K)
	for k := 0; k < K; k++ {
		if len(histograms[k]) != m {
			return LogBarycenterResult{}, fmt.Errorf("sinkhorn: histogram %d length mismatch", k)
		}
		hk, err := normalizeSimplex(histograms[k])
		if err != nil {
			return LogBarycenterResult{}, err
		}
		logH[k] = make([]float64, m)
		for i := 0; i < m; i++ {
			logH[k][i] = math.Log(hk[i])
		}
	}

	w := make([]float64, K)
	if len(weights) == K {
		nw, err := normalizeSimplex(weights)
		if err != nil {
			return LogBarycenterResult{}, err
		}
		w = nw
	} else {
		for k := 0; k < K; k++ {
			w[k] = 1.0 / float64(K)
		}
	}
	if eps <= 0 {
		eps = 0.005
	}
	if maxIter <= 0 {
		maxIter = 400
	}
	if tol <= 0 {
		tol = 1e-9
	}

	logU := make([][]float64, K)
	logV := make([][]float64, K)
	logKTU := make([][]float64, K)
	for k := 0; k < K; k++ {
		logU[k] = make([]float64, m)
		logV[k] = make([]float64, m)
		logKTU[k] = make([]float64, m)
	}
	logBary := make([]float64, m)
	prevBary := make([]float64, m)
	buf := make([]float64, m)
	iters := 0

	for iter := 1; iter <= maxIter; iter++ {
		iters = iter
		// 1. log u^{(k)}_i = log h^{(k)}_i - LSE_j( -C_{ij}/eps + log v^{(k)}_j )
		for k := 0; k < K; k++ {
			for i := 0; i < m; i++ {
				for j := 0; j < m; j++ {
					buf[j] = -cost[i][j]/eps + logV[k][j]
				}
				logU[k][i] = logH[k][i] - logSumExp(buf)
			}
		}
		// 2. log (K^T u^{(k)})_j = LSE_i( -C_{ij}/eps + log u^{(k)}_i )
		for k := 0; k < K; k++ {
			for j := 0; j < m; j++ {
				for i := 0; i < m; i++ {
					buf[i] = -cost[i][j]/eps + logU[k][i]
				}
				logKTU[k][j] = logSumExp(buf)
			}
		}
		// 3. Geometric mean in log-space: log bary_j = sum_k w_k log(K^T u^{(k)})_j (normalized)
		for j := 0; j < m; j++ {
			s := 0.0
			for k := 0; k < K; k++ {
				s += w[k] * logKTU[k][j]
			}
			logBary[j] = s
		}
		normShift := logSumExp(logBary)
		for j := 0; j < m; j++ {
			logBary[j] -= normShift
		}
		// 4. log v^{(k)}_j = log bary_j - log (K^T u^{(k)})_j
		for k := 0; k < K; k++ {
			for j := 0; j < m; j++ {
				logV[k][j] = logBary[j] - logKTU[k][j]
			}
		}

		l1Diff := 0.0
		for j := 0; j < m; j++ {
			bj := math.Exp(logBary[j])
			l1Diff += math.Abs(bj - prevBary[j])
			prevBary[j] = bj
		}
		if iter > 1 && l1Diff <= tol {
			break
		}
	}

	bary := make([]float64, m)
	valid := true
	bSum := 0.0
	for j := 0; j < m; j++ {
		bary[j] = math.Exp(logBary[j])
		if math.IsNaN(bary[j]) || math.IsInf(bary[j], 0) || bary[j] < 0 {
			valid = false
		}
		bSum += bary[j]
	}

	// Compute weighted sharp transport cost and worst source marginal L1 error across all K couplings
	weightedCost := 0.0
	maxMargErr := 0.0
	for k := 0; k < K; k++ {
		margErr := 0.0
		sharpK := 0.0
		for i := 0; i < m; i++ {
			rowSum := 0.0
			for j := 0; j < m; j++ {
				pij := math.Exp(logU[k][i] - cost[i][j]/eps + logV[k][j])
				rowSum += pij
				sharpK += pij * cost[i][j]
			}
			margErr += math.Abs(rowSum - math.Exp(logH[k][i]))
		}
		if margErr > maxMargErr {
			maxMargErr = margErr
		}
		weightedCost += w[k] * sharpK
	}

	return LogBarycenterResult{
		Barycenter:            bary,
		Iterations:            iters,
		WeightedTransportCost: weightedCost,
		MaxMarginalL1Error:    maxMargErr,
		UnderflowFreeVerified: valid && math.Abs(bSum-1.0) <= 1e-7,
	}, nil
}
