package sinkhorn

import (
	"fmt"
	"math"
)

// TransportRequest configures an Entropic-Regularized Optimal Transport solve (and optional Wasserstein barycenter):
//   min_{P in U(r,c)} <P, C> + epsilon * sum_{i,j} P_{ij} (ln(P_{ij} / (r_i c_j)) - 1)
type TransportRequest struct {
	SourceMarginal       []float64   `json:"source_marginal"`                 // r in Delta_M (non-negative, sum = 1)
	TargetMarginal       []float64   `json:"target_marginal"`                 // c in Delta_N (non-negative, sum = 1)
	CostMatrix           [][]float64 `json:"cost_matrix"`                     // M x N non-negative ground cost C_{ij}
	Epsilon              float64     `json:"epsilon"`                         // Entropic regularization parameter > 0
	MaxIterations        int         `json:"max_iterations"`                  // Default 500
	Tolerance            float64     `json:"tolerance"`                       // Default 1e-9
	BarycenterHistograms [][]float64 `json:"barycenter_histograms,omitempty"` // Optional K histograms in Delta_M for Wasserstein barycenter
	BarycenterWeights    []float64   `json:"barycenter_weights,omitempty"`    // Optional K convex weights summing to 1
}

// TransportResult reports the optimal transport plan P, Kantorovich dual potentials (f, g),
// sharp transport cost <P, C>, entropic primal/dual objectives, Wasserstein barycenter, and verification flags.
type TransportResult struct {
	Rows                          int         `json:"rows"`
	Cols                          int         `json:"cols"`
	Epsilon                       float64     `json:"epsilon"`
	Iterations                    int         `json:"iterations"`
	CouplingPlan                  [][]float64 `json:"coupling_plan"`
	DualPotentialF                []float64   `json:"dual_potential_f"`
	DualPotentialG                []float64   `json:"dual_potential_g"`
	SharpTransportCost            float64     `json:"sharp_transport_cost"`
	EntropicPrimalObjective       float64     `json:"entropic_primal_objective"`
	KantorovichDualObjective      float64     `json:"kantorovich_dual_objective"`
	DualityGap                    float64     `json:"duality_gap"`
	RowMarginalL1Error            float64     `json:"row_marginal_l1_error"`
	ColMarginalL1Error            float64     `json:"col_marginal_l1_error"`
	WassersteinBarycenter         []float64   `json:"wasserstein_barycenter,omitempty"`
	RowColMarginalsVerified       bool        `json:"row_col_marginals_verified"`
	StrongDualityGapVerified      bool        `json:"strong_duality_gap_verified"`
	BarycenterNormalizedVerified  bool        `json:"barycenter_normalized_verified"`
}

func logSumExp(vals []float64) float64 {
	maxV := math.Inf(-1)
	for _, v := range vals {
		if v > maxV {
			maxV = v
		}
	}
	if math.IsInf(maxV, -1) {
		return math.Inf(-1)
	}
	sum := 0.0
	for _, v := range vals {
		sum += math.Exp(v - maxV)
	}
	return maxV + math.Log(sum)
}

func normalizeSimplex(v []float64) ([]float64, error) {
	n := len(v)
	if n == 0 {
		return nil, fmt.Errorf("sinkhorn: empty marginal")
	}
	out := make([]float64, n)
	sum := 0.0
	for i, x := range v {
		if x < 0 || math.IsNaN(x) {
			return nil, fmt.Errorf("sinkhorn: negative or NaN entry at %d", i)
		}
		val := math.Max(x, 1e-15)
		out[i] = val
		sum += val
	}
	for i := range out {
		out[i] /= sum
	}
	return out, nil
}

// ComputeSinkhornTransport solves entropic-regularized optimal transport using log-domain stabilized
// Sinkhorn-Knopp dual updates and optionally computes the Entropic Wasserstein Barycenter.
func ComputeSinkhornTransport(req TransportRequest) (TransportResult, error) {
	r, err := normalizeSimplex(req.SourceMarginal)
	if err != nil {
		return TransportResult{}, err
	}
	c, err := normalizeSimplex(req.TargetMarginal)
	if err != nil {
		return TransportResult{}, err
	}
	m := len(r)
	n := len(c)
	if len(req.CostMatrix) != m {
		return TransportResult{}, fmt.Errorf("sinkhorn: cost_matrix row count %d != len(source_marginal) %d", len(req.CostMatrix), m)
	}
	for i := 0; i < m; i++ {
		if len(req.CostMatrix[i]) != n {
			return TransportResult{}, fmt.Errorf("sinkhorn: cost_matrix row %d length %d != %d", i, len(req.CostMatrix[i]), n)
		}
		for j := 0; j < n; j++ {
			if req.CostMatrix[i][j] < 0 || math.IsNaN(req.CostMatrix[i][j]) {
				return TransportResult{}, fmt.Errorf("sinkhorn: negative cost C[%d][%d]", i, j)
			}
		}
	}
	eps := req.Epsilon
	if eps <= 0 || math.IsNaN(eps) {
		eps = 0.05
	}
	maxIter := req.MaxIterations
	if maxIter <= 0 {
		maxIter = 500
	}
	tol := req.Tolerance
	if tol <= 0 {
		tol = 1e-9
	}

	// Log-domain stabilized Sinkhorn-Knopp updates on dual potentials (f, g) for formulation:
	//   min_P <P, C> + eps * sum_{i,j} P_{ij} (ln(P_{ij}/(r_i c_j)) - 1)
	// First-order optimality: P_{ij} = r_i c_j exp((f_i + g_j - C_{ij}) / eps)
	// Row marginal P 1 = r  ==> f_i = -eps * ln( sum_j c_j exp((g_j - C_{ij}) / eps) )
	// Col marginal P^T 1 = c ==> g_j = -eps * ln( sum_i r_i exp((f_i - C_{ij}) / eps) )
	f := make([]float64, m)
	g := make([]float64, n)
	logR := make([]float64, m)
	logC := make([]float64, n)
	for i := 0; i < m; i++ {
		logR[i] = math.Log(r[i])
	}
	for j := 0; j < n; j++ {
		logC[j] = math.Log(c[j])
	}

	bufN := make([]float64, n)
	bufM := make([]float64, m)
	itersUsed := 0

	for iter := 1; iter <= maxIter; iter++ {
		itersUsed = iter
		maxDiff := 0.0
		for i := 0; i < m; i++ {
			for j := 0; j < n; j++ {
				bufN[j] = logC[j] + (g[j]-req.CostMatrix[i][j])/eps
			}
			newFi := -eps * logSumExp(bufN)
			if d := math.Abs(newFi - f[i]); d > maxDiff {
				maxDiff = d
			}
			f[i] = newFi
		}
		for j := 0; j < n; j++ {
			for i := 0; i < m; i++ {
				bufM[i] = logR[i] + (f[i]-req.CostMatrix[i][j])/eps
			}
			newGj := -eps * logSumExp(bufM)
			if d := math.Abs(newGj - g[j]); d > maxDiff {
				maxDiff = d
			}
			g[j] = newGj
		}
		if maxDiff <= tol {
			break
		}
	}

	P := make([][]float64, m)
	rowSums := make([]float64, m)
	colSums := make([]float64, n)
	sharpCost := 0.0
	klTerm := 0.0
	massSum := 0.0

	for i := 0; i < m; i++ {
		P[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			pij := r[i] * c[j] * math.Exp((f[i]+g[j]-req.CostMatrix[i][j])/eps)
			P[i][j] = pij
			rowSums[i] += pij
			colSums[j] += pij
			massSum += pij
			sharpCost += pij * req.CostMatrix[i][j]
			if pij > 0 {
				klTerm += pij * (math.Log(pij/(r[i]*c[j])) - 1.0)
			}
		}
	}

	primalObj := sharpCost + eps*klTerm
	dualObj := 0.0
	for i := 0; i < m; i++ {
		dualObj += f[i] * r[i]
	}
	for j := 0; j < n; j++ {
		dualObj += g[j] * c[j]
	}
	dualObj -= eps * massSum
	dualityGap := math.Abs(primalObj - dualObj)

	rowErr := 0.0
	for i := 0; i < m; i++ {
		rowErr += math.Abs(rowSums[i] - r[i])
	}
	colErr := 0.0
	for j := 0; j < n; j++ {
		colErr += math.Abs(colSums[j] - c[j])
	}

	// Optional Entropic Wasserstein Barycenter via Benamou-Carlier-Cuturi-Nenna-Peyré Bregman Iterative Projections
	var barycenter []float64
	baryOK := true
	if len(req.BarycenterHistograms) > 0 && m == n {
		K := len(req.BarycenterHistograms)
		weights := make([]float64, K)
		if len(req.BarycenterWeights) == K {
			wSum := 0.0
			for k, w := range req.BarycenterWeights {
				weights[k] = math.Max(w, 0)
				wSum += weights[k]
			}
			for k := range weights {
				weights[k] /= wSum
			}
		} else {
			for k := range weights {
				weights[k] = 1.0 / float64(K)
			}
		}

		hists := make([][]float64, K)
		for k := 0; k < K; k++ {
			if len(req.BarycenterHistograms[k]) != m {
				return TransportResult{}, fmt.Errorf("sinkhorn: barycenter_histograms[%d] length != %d", k, m)
			}
			hk, err := normalizeSimplex(req.BarycenterHistograms[k])
			if err != nil {
				return TransportResult{}, err
			}
			hists[k] = hk
		}

		// Gibbs kernel K_mat[i][j] = exp(-C_{ij} / eps)
		Kmat := make([][]float64, m)
		for i := 0; i < m; i++ {
			Kmat[i] = make([]float64, m)
			for j := 0; j < m; j++ {
				Kmat[i][j] = math.Max(math.Exp(-req.CostMatrix[i][j]/eps), 1e-100)
			}
		}
		u := make([][]float64, K)
		v := make([][]float64, K)
		for k := 0; k < K; k++ {
			u[k] = make([]float64, m)
			v[k] = make([]float64, m)
			for i := 0; i < m; i++ {
				u[k][i] = 1.0
				v[k][i] = 1.0
			}
		}
		barycenter = make([]float64, m)
		for iter := 0; iter < 150; iter++ {
			// u^{(k)} = hists[k] ./ (Kmat * v^{(k)})
			for k := 0; k < K; k++ {
				for i := 0; i < m; i++ {
					kv := 0.0
					for j := 0; j < m; j++ {
						kv += Kmat[i][j] * v[k][j]
					}
					u[k][i] = hists[k][i] / math.Max(kv, 1e-100)
				}
			}
			// barycenter_j = prod_k (Kmat^T u^{(k)})_j^{w_k}
			bSum := 0.0
			for j := 0; j < m; j++ {
				logB := 0.0
				for k := 0; k < K; k++ {
					ktu := 0.0
					for i := 0; i < m; i++ {
						ktu += Kmat[i][j] * u[k][i]
					}
					logB += weights[k] * math.Log(math.Max(ktu, 1e-100))
				}
				barycenter[j] = math.Exp(logB)
				bSum += barycenter[j]
			}
			for j := 0; j < m; j++ {
				barycenter[j] /= bSum
			}
			// v^{(k)} = barycenter ./ (Kmat^T u^{(k)})
			for k := 0; k < K; k++ {
				for j := 0; j < m; j++ {
					ktu := 0.0
					for i := 0; i < m; i++ {
						ktu += Kmat[i][j] * u[k][i]
					}
					v[k][j] = barycenter[j] / math.Max(ktu, 1e-100)
				}
			}
		}
		bMass := 0.0
		for _, val := range barycenter {
			if val < 0 || math.IsNaN(val) {
				baryOK = false
			}
			bMass += val
		}
		if math.Abs(bMass-1.0) > 1e-6 {
			baryOK = false
		}
	}

	return TransportResult{
		Rows:                         m,
		Cols:                         n,
		Epsilon:                      eps,
		Iterations:                   itersUsed,
		CouplingPlan:                 P,
		DualPotentialF:               f,
		DualPotentialG:               g,
		SharpTransportCost:           sharpCost,
		EntropicPrimalObjective:      primalObj,
		KantorovichDualObjective:     dualObj,
		DualityGap:                   dualityGap,
		RowMarginalL1Error:           rowErr,
		ColMarginalL1Error:           colErr,
		WassersteinBarycenter:        barycenter,
		RowColMarginalsVerified:      rowErr <= 1e-6 && colErr <= 1e-6,
		StrongDualityGapVerified:     dualityGap <= 1e-6,
		BarycenterNormalizedVerified: baryOK,
	}, nil
}
