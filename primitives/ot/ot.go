package ot

import (
	"errors"
	"math"
)

var (
	// ErrInvalidDistribution is returned when histograms are empty, negative, or mismatch dimensions.
	ErrInvalidDistribution = errors.New("ot: invalid or mismatched probability distribution")
)

func normalizeSimplex(v []float64) ([]float64, error) {
	if len(v) == 0 {
		return nil, ErrInvalidDistribution
	}
	sum := 0.0
	out := make([]float64, len(v))
	for i, x := range v {
		if x < 0 || math.IsNaN(x) || math.IsInf(x, 0) {
			return nil, ErrInvalidDistribution
		}
		out[i] = x
		sum += x
	}
	if sum <= 0 {
		return nil, ErrInvalidDistribution
	}
	for i := range out {
		out[i] /= sum
		if out[i] < 1e-15 {
			out[i] = 1e-15
		}
	}
	// Re-normalize after floor
	sum = 0
	for _, x := range out {
		sum += x
	}
	for i := range out {
		out[i] /= sum
	}
	return out, nil
}

// CostMatrix1D builds an n x m ground cost matrix C_{ij} = |i - j|^power.
func CostMatrix1D(n, m int, power float64) [][]float64 {
	if power <= 0 {
		power = 1.0
	}
	c := make([][]float64, n)
	for i := 0; i < n; i++ {
		c[i] = make([]float64, m)
		for j := 0; j < m; j++ {
			c[i][j] = math.Pow(math.Abs(float64(i-j)), power)
		}
	}
	return c
}

// SinkhornResult contains the optimal transport coupling matrix and convergence metrics.
type SinkhornResult struct {
	Coupling          [][]float64 `json:"coupling"`
	TransportCost     float64     `json:"transport_cost"`
	EntropicObjective float64     `json:"entropic_objective"`
	ScalingU          []float64   `json:"scaling_u"`
	ScalingV          []float64   `json:"scaling_v"`
	Iterations        int         `json:"iterations"`
	MarginalError     float64     `json:"marginal_error"`
}

// SinkhornOptimalTransport solves entropic-regularized optimal transport between source histogram a (length n)
// and target histogram b (length m) over cost matrix C (n x m) with regularization epsilon > 0.
func SinkhornOptimalTransport(a, b []float64, cost [][]float64, epsilon float64, maxIter int, tol float64) (SinkhornResult, error) {
	na, err := normalizeSimplex(a)
	if err != nil {
		return SinkhornResult{}, err
	}
	nb, err := normalizeSimplex(b)
	if err != nil {
		return SinkhornResult{}, err
	}
	n := len(na)
	m := len(nb)
	if len(cost) != n {
		return SinkhornResult{}, ErrInvalidDistribution
	}
	for i := 0; i < n; i++ {
		if len(cost[i]) != m {
			return SinkhornResult{}, ErrInvalidDistribution
		}
	}
	if epsilon <= 0 {
		epsilon = 0.05
	}
	if maxIter <= 0 {
		maxIter = 300
	}
	if tol <= 0 {
		tol = 1e-9
	}

	// Gibbs kernel K_{ij} = exp(-C_{ij} / epsilon)
	K := make([][]float64, n)
	for i := 0; i < n; i++ {
		K[i] = make([]float64, m)
		for j := 0; j < m; j++ {
			v := math.Exp(-cost[i][j] / epsilon)
			if v < 1e-300 {
				v = 1e-300
			}
			K[i][j] = v
		}
	}

	u := make([]float64, n)
	v := make([]float64, m)
	for i := range u {
		u[i] = 1.0 / float64(n)
	}
	for j := range v {
		v[j] = 1.0 / float64(m)
	}

	iters := 0
	margErr := 1.0
	for iter := 1; iter <= maxIter; iter++ {
		iters = iter
		// u_i = a_i / (K v)_i
		for i := 0; i < n; i++ {
			kv := 0.0
			for j := 0; j < m; j++ {
				kv += K[i][j] * v[j]
			}
			if kv < 1e-300 {
				kv = 1e-300
			}
			u[i] = na[i] / kv
		}
		// v_j = b_j / (K^T u)_j
		for j := 0; j < m; j++ {
			ktu := 0.0
			for i := 0; i < n; i++ {
				ktu += K[i][j] * u[i]
			}
			if ktu < 1e-300 {
				ktu = 1e-300
			}
			v[j] = nb[j] / ktu
		}

		// Check row marginal error || (u .* (K v)) - a ||_1
		margErr = 0.0
		for i := 0; i < n; i++ {
			rowSum := 0.0
			for j := 0; j < m; j++ {
				rowSum += u[i] * K[i][j] * v[j]
			}
			margErr += math.Abs(rowSum - na[i])
		}
		if margErr <= tol {
			break
		}
	}

	P := make([][]float64, n)
	tCost := 0.0
	entropy := 0.0
	for i := 0; i < n; i++ {
		P[i] = make([]float64, m)
		for j := 0; j < m; j++ {
			pij := u[i] * K[i][j] * v[j]
			P[i][j] = pij
			tCost += pij * cost[i][j]
			if pij > 1e-300 {
				entropy -= pij * (math.Log(pij) - 1.0)
			}
		}
	}

	return SinkhornResult{
		Coupling:          P,
		TransportCost:     tCost,
		EntropicObjective: tCost - epsilon*entropy,
		ScalingU:          u,
		ScalingV:          v,
		Iterations:        iters,
		MarginalError:     margErr,
	}, nil
}

// ExactWasserstein1D computes the exact 1D 1-Wasserstein (Earth Mover's) distance
// between two histograms supported on the same 1D coordinates x_0 <= x_1 <= ... <= x_{n-1}.
func ExactWasserstein1D(a, b, coords []float64) (float64, error) {
	na, err := normalizeSimplex(a)
	if err != nil {
		return 0, err
	}
	nb, err := normalizeSimplex(b)
	if err != nil {
		return 0, err
	}
	if len(na) != len(nb) || len(na) != len(coords) {
		return 0, ErrInvalidDistribution
	}
	cdfDiff := 0.0
	w1 := 0.0
	for i := 0; i < len(na)-1; i++ {
		cdfDiff += na[i] - nb[i]
		dx := coords[i+1] - coords[i]
		if dx < 0 {
			dx = -dx
		}
		w1 += math.Abs(cdfDiff) * dx
	}
	return w1, nil
}

// WassersteinBarycenter computes the entropic-regularized Wasserstein barycenter of S histograms
// using Iterative Bregman Projections (Benamou et al. / Cuturi-Doucet).
func WassersteinBarycenter(histograms [][]float64, weights []float64, cost [][]float64, epsilon float64, maxIter int) ([]float64, error) {
	sCount := len(histograms)
	if sCount == 0 || len(weights) != sCount {
		return nil, ErrInvalidDistribution
	}
	m := len(histograms[0])
	if len(cost) != m {
		return nil, ErrInvalidDistribution
	}
	normHists := make([][]float64, sCount)
	for s := 0; s < sCount; s++ {
		nh, err := normalizeSimplex(histograms[s])
		if err != nil || len(nh) != m {
			return nil, ErrInvalidDistribution
		}
		normHists[s] = nh
	}
	nw, err := normalizeSimplex(weights)
	if err != nil {
		return nil, err
	}
	if epsilon <= 0 {
		epsilon = 0.05
	}
	if maxIter <= 0 {
		maxIter = 200
	}

	K := make([][]float64, m)
	for i := 0; i < m; i++ {
		K[i] = make([]float64, m)
		for j := 0; j < m; j++ {
			v := math.Exp(-cost[i][j] / epsilon)
			if v < 1e-300 {
				v = 1e-300
			}
			K[i][j] = v
		}
	}

	u := make([][]float64, sCount)
	v := make([][]float64, sCount)
	for s := 0; s < sCount; s++ {
		u[s] = make([]float64, m)
		v[s] = make([]float64, m)
		for i := 0; i < m; i++ {
			u[s][i] = 1.0
			v[s][i] = 1.0
		}
	}

	bary := make([]float64, m)
	for iter := 0; iter < maxIter; iter++ {
		// 1. Update u[s] = hist[s] / (K v[s])
		for s := 0; s < sCount; s++ {
			for i := 0; i < m; i++ {
				kv := 0.0
				for j := 0; j < m; j++ {
					kv += K[i][j] * v[s][j]
				}
				if kv < 1e-300 {
					kv = 1e-300
				}
				u[s][i] = normHists[s][i] / kv
			}
		}
		// 2. Geometric mean barycenter: log(bary_j) = sum_s w_s * log(v_s_j * (K^T u_s)_j)
		ktu := make([][]float64, sCount)
		for s := 0; s < sCount; s++ {
			ktu[s] = make([]float64, m)
			for j := 0; j < m; j++ {
				val := 0.0
				for i := 0; i < m; i++ {
					val += K[i][j] * u[s][i]
				}
				if val < 1e-300 {
					val = 1e-300
				}
				ktu[s][j] = val
			}
		}
		for j := 0; j < m; j++ {
			logB := 0.0
			for s := 0; s < sCount; s++ {
				logB += nw[s] * math.Log(ktu[s][j])
			}
			bary[j] = math.Exp(logB)
		}
		// 3. Update v[s] = bary / (K^T u[s])
		for s := 0; s < sCount; s++ {
			for j := 0; j < m; j++ {
				v[s][j] = bary[j] / ktu[s][j]
			}
		}
	}
	return normalizeSimplex(bary)
}

// FisherRaoGeodesicDistance computes the exact Riemannian geodesic distance on the probability simplex
// equipped with the Fisher Information metric: d_FR(p, q) = 2 * arccos( sum_i sqrt(p_i * q_i) ).
func FisherRaoGeodesicDistance(p, q []float64) (float64, error) {
	np, err := normalizeSimplex(p)
	if err != nil {
		return 0, err
	}
	nq, err := normalizeSimplex(q)
	if err != nil || len(np) != len(nq) {
		return 0, ErrInvalidDistribution
	}
	bhatt := 0.0
	for i := range np {
		bhatt += math.Sqrt(np[i] * nq[i])
	}
	if bhatt > 1.0 {
		bhatt = 1.0
	}
	if bhatt < -1.0 {
		bhatt = -1.0
	}
	return 2.0 * math.Acos(bhatt), nil
}

// JensenShannonDivergence computes the symmetric, bounded (in [0, ln 2]) Jensen-Shannon divergence.
func JensenShannonDivergence(p, q []float64) (float64, error) {
	np, err := normalizeSimplex(p)
	if err != nil {
		return 0, err
	}
	nq, err := normalizeSimplex(q)
	if err != nil || len(np) != len(nq) {
		return 0, ErrInvalidDistribution
	}
	js := 0.0
	for i := range np {
		m := 0.5 * (np[i] + nq[i])
		js += 0.5*np[i]*math.Log(np[i]/m) + 0.5*nq[i]*math.Log(nq[i]/m)
	}
	if js < 0 {
		js = 0
	}
	return js, nil
}

// NaturalGradientCategoricalStep performs an Amari natural gradient step on the categorical simplex
// using the inverse Fisher Information metric (mirror descent / exponentiated natural gradient).
func NaturalGradientCategoricalStep(probs, lossGrad []float64, lr float64) ([]float64, error) {
	np, err := normalizeSimplex(probs)
	if err != nil || len(np) != len(lossGrad) {
		return nil, ErrInvalidDistribution
	}
	// On the simplex, the Fisher metric is g_{ii} = 1/p_i, so natural gradient direction is p_i * (grad_i - <p, grad>)
	updated := make([]float64, len(np))
	for i := range np {
		updated[i] = np[i] * math.Exp(-lr*lossGrad[i])
	}
	return normalizeSimplex(updated)
}
