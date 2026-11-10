package tropical

import (
	"errors"
	"math"
	"sort"
)

const (
	// PosInf represents the additive identity (+infinity) in the Min-Plus semiring.
	PosInf = 1e18
	// NegInf represents the additive identity (-infinity) in the Max-Plus semiring.
	NegInf = -1e18
)

var (
	// ErrInvalidTropicalMatrix indicates an empty or non-square tropical matrix.
	ErrInvalidTropicalMatrix = errors.New("tropical: matrix must be non-empty and square")
)

// TropicalCycleReport holds Karp's minimum or maximum mean cycle weight (tropical eigenvalue lambda*)
// and the corresponding discrete-event throughput.
type TropicalCycleReport struct {
	Dimension          int       `json:"dimension"`
	MinMeanCycleWeight float64   `json:"min_mean_cycle_weight"`
	MaxMeanCycleWeight float64   `json:"max_mean_cycle_weight"`
	CriticalCyclePeriod float64  `json:"critical_cycle_period"`
	MaxPlusThroughput  float64   `json:"max_plus_throughput"`
	KleeneStarDiagonal []float64 `json:"kleene_star_diagonal"`
}

// MinPlusMatMul computes (A (x) B)_{ij} = min_k (A_{ik} + B_{kj}) over the Min-Plus semiring.
func MinPlusMatMul(a, b [][]float64) ([][]float64, error) {
	n := len(a)
	if n == 0 || len(b) != n {
		return nil, ErrInvalidTropicalMatrix
	}
	c := make([][]float64, n)
	for i := 0; i < n; i++ {
		if len(a[i]) != n || len(b[i]) != n {
			return nil, ErrInvalidTropicalMatrix
		}
		c[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			best := PosInf
			for k := 0; k < n; k++ {
				if a[i][k] >= PosInf*0.5 || b[k][j] >= PosInf*0.5 {
					continue
				}
				cand := a[i][k] + b[k][j]
				if cand < best {
					best = cand
				}
			}
			c[i][j] = best
		}
	}
	return c, nil
}

// MaxPlusMatMul computes (A (x) B)_{ij} = max_k (A_{ik} + B_{kj}) over the Max-Plus semiring.
func MaxPlusMatMul(a, b [][]float64) ([][]float64, error) {
	n := len(a)
	if n == 0 || len(b) != n {
		return nil, ErrInvalidTropicalMatrix
	}
	c := make([][]float64, n)
	for i := 0; i < n; i++ {
		if len(a[i]) != n || len(b[i]) != n {
			return nil, ErrInvalidTropicalMatrix
		}
		c[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			best := NegInf
			for k := 0; k < n; k++ {
				if a[i][k] <= NegInf*0.5 || b[k][j] <= NegInf*0.5 {
					continue
				}
				cand := a[i][k] + b[k][j]
				if cand > best {
					best = cand
				}
			}
			c[i][j] = best
		}
	}
	return c, nil
}

// MinPlusKleeneStar computes the Kleene closure A* = I (+) A (+) A^2 (+) ... via tropical Gauss-Jordan elimination.
func MinPlusKleeneStar(a [][]float64) ([][]float64, error) {
	n := len(a)
	if n == 0 {
		return nil, ErrInvalidTropicalMatrix
	}
	star := make([][]float64, n)
	for i := 0; i < n; i++ {
		if len(a[i]) != n {
			return nil, ErrInvalidTropicalMatrix
		}
		star[i] = make([]float64, n)
		copy(star[i], a[i])
		if 0 < star[i][i] {
			star[i][i] = 0
		}
	}
	for k := 0; k < n; k++ {
		for i := 0; i < n; i++ {
			if star[i][k] >= PosInf*0.5 {
				continue
			}
			for j := 0; j < n; j++ {
				if star[k][j] >= PosInf*0.5 {
					continue
				}
				if star[i][k]+star[k][j] < star[i][j] {
					star[i][j] = star[i][k] + star[k][j]
				}
			}
		}
	}
	return star, nil
}

// KarpMinMeanCycle computes the minimum mean cycle weight lambda* = min_C (weight(C) / |C|)
// of a directed graph using Karp's O(n^3) dynamic programming theorem:
// lambda* = min_v max_{0 <= k <= n-1} ((d_n(v) - d_k(v)) / (n - k)).
func KarpMinMeanCycle(adj [][]float64) (float64, error) {
	n := len(adj)
	if n == 0 {
		return 0, ErrInvalidTropicalMatrix
	}
	// Use a super-source connected to all vertices with weight 0 at step 0
	d := make([][]float64, n+1)
	for k := 0; k <= n; k++ {
		d[k] = make([]float64, n)
		for v := 0; v < n; v++ {
			if k == 0 {
				d[k][v] = 0
			} else {
				d[k][v] = PosInf
			}
		}
	}
	for k := 1; k <= n; k++ {
		for u := 0; u < n; u++ {
			if d[k-1][u] >= PosInf*0.5 {
				continue
			}
			for v := 0; v < n; v++ {
				w := adj[u][v]
				if w >= PosInf*0.5 {
					continue
				}
				if d[k-1][u]+w < d[k][v] {
					d[k][v] = d[k-1][u] + w
				}
			}
		}
	}

	lambdaStar := PosInf
	for v := 0; v < n; v++ {
		if d[n][v] >= PosInf*0.5 {
			continue
		}
		maxRatio := NegInf
		for k := 0; k < n; k++ {
			if d[k][v] >= PosInf*0.5 {
				continue
			}
			ratio := (d[n][v] - d[k][v]) / float64(n-k)
			if ratio > maxRatio {
				maxRatio = ratio
			}
		}
		if maxRatio > NegInf*0.5 && maxRatio < lambdaStar {
			lambdaStar = maxRatio
		}
	}
	return lambdaStar, nil
}

// KarpMaxMeanCycle computes the Max-Plus spectral radius (maximum mean cycle weight)
// lambda_max* = max_C (weight(C) / |C|) of a Max-Plus discrete-event system.
func KarpMaxMeanCycle(adj [][]float64) (float64, error) {
	n := len(adj)
	if n == 0 {
		return 0, ErrInvalidTropicalMatrix
	}
	negAdj := make([][]float64, n)
	for i := 0; i < n; i++ {
		if len(adj[i]) != n {
			return 0, ErrInvalidTropicalMatrix
		}
		negAdj[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			if adj[i][j] <= NegInf*0.5 || adj[i][j] >= PosInf*0.5 {
				negAdj[i][j] = PosInf
			} else {
				negAdj[i][j] = -adj[i][j]
			}
		}
	}
	minNeg, err := KarpMinMeanCycle(negAdj)
	if err != nil {
		return 0, err
	}
	if minNeg >= PosInf*0.5 {
		return 0, nil
	}
	return -minNeg, nil
}

// AnalyzeTropicalSystem computes both Min-Plus and Max-Plus spectral cycle weights, Kleene closure,
// and steady-state Max-Plus throughput 1 / lambda_max*.
func AnalyzeTropicalSystem(minPlusAdj, maxPlusAdj [][]float64) (TropicalCycleReport, error) {
	minCycle, err := KarpMinMeanCycle(minPlusAdj)
	if err != nil {
		return TropicalCycleReport{}, err
	}
	maxCycle, err := KarpMaxMeanCycle(maxPlusAdj)
	if err != nil {
		return TropicalCycleReport{}, err
	}
	star, err := MinPlusKleeneStar(minPlusAdj)
	if err != nil {
		return TropicalCycleReport{}, err
	}
	diag := make([]float64, len(star))
	for i := range star {
		diag[i] = star[i][i]
	}
	var throughput float64
	if maxCycle > 0 {
		throughput = 1.0 / maxCycle
	}
	return TropicalCycleReport{
		Dimension:           len(minPlusAdj),
		MinMeanCycleWeight:  minCycle,
		MaxMeanCycleWeight:  maxCycle,
		CriticalCyclePeriod: maxCycle,
		MaxPlusThroughput:   throughput,
		KleeneStarDiagonal:  diag,
	}, nil
}

// EvalTropicalPolynomial evaluates P(x) = min_{0 <= i < len(coeffs)} (coeffs[i] + i * x)
// and computes its sorted tropical roots (bend points x where at least two linear terms tie for the minimum).
func EvalTropicalPolynomial(coeffs []float64, x float64) (float64, []float64) {
	best := PosInf
	for i, c := range coeffs {
		if c >= PosInf*0.5 {
			continue
		}
		val := c + float64(i)*x
		if val < best {
			best = val
		}
	}
	var roots []float64
	for i := 0; i < len(coeffs); i++ {
		if coeffs[i] >= PosInf*0.5 {
			continue
		}
		for j := i + 1; j < len(coeffs); j++ {
			if coeffs[j] >= PosInf*0.5 {
				continue
			}
			// coeffs[i] + i*r == coeffs[j] + j*r => r = (coeffs[i] - coeffs[j]) / (j - i)
			r := (coeffs[i] - coeffs[j]) / float64(j-i)
			valAtR := coeffs[i] + float64(i)*r
			isMin := true
			for k, ck := range coeffs {
				if ck >= PosInf*0.5 {
					continue
				}
				if ck+float64(k)*r < valAtR-1e-9 {
					isMin = false
					break
				}
			}
			if isMin {
				roots = append(roots, math.Round(r*1e6)/1e6)
			}
		}
	}
	sort.Float64s(roots)
	var unique []float64
	for _, r := range roots {
		if len(unique) == 0 || math.Abs(r-unique[len(unique)-1]) > 1e-6 {
			unique = append(unique, r)
		}
	}
	return best, unique
}
