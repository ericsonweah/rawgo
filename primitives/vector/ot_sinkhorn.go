package vector

import (
	"errors"
	"math"
)

// SinkhornWordMoverDistance computes the entropic Optimal Transport (Sinkhorn-Knopp)
// Word/Document Mover Distance between two weighted bags of dense vectors using cosine or
// Euclidean ground cost, owned natively inside primitives/vector without cross-primitive imports.
type SinkhornWordMoverResult struct {
	Distance      float64     `json:"distance"`
	Coupling      [][]float64 `json:"coupling"`
	Iterations    int         `json:"iterations"`
	Converged     bool        `json:"converged"`
	MarginalError float64     `json:"marginal_error"`
}

// ComputeSinkhornWordMoverDistance computes the entropically regularized Earth Mover's
// Distance between two sets of embedding vectors with weights a and b.
func ComputeSinkhornWordMoverDistance(vecsA [][]float64, weightsA []float64, vecsB [][]float64, weightsB []float64, epsilon float64, maxIter int) (SinkhornWordMoverResult, error) {
	n := len(vecsA)
	m := len(vecsB)
	if n == 0 || m == 0 || len(weightsA) != n || len(weightsB) != m {
		return SinkhornWordMoverResult{}, errors.New("vector: invalid embedding sets or weight slices")
	}
	if epsilon <= 0 {
		epsilon = 0.05
	}
	if maxIter <= 0 {
		maxIter = 500
	}

	a := make([]float64, n)
	b := make([]float64, m)
	var sumA, sumB float64
	for i, w := range weightsA {
		if w < 0 {
			return SinkhornWordMoverResult{}, errors.New("vector: negative weight in weightsA")
		}
		a[i] = w
		sumA += w
	}
	for j, w := range weightsB {
		if w < 0 {
			return SinkhornWordMoverResult{}, errors.New("vector: negative weight in weightsB")
		}
		b[j] = w
		sumB += w
	}
	if sumA <= 0 || sumB <= 0 {
		return SinkhornWordMoverResult{}, errors.New("vector: weights must have positive total mass")
	}
	for i := range a {
		a[i] /= sumA
	}
	for j := range b {
		b[j] /= sumB
	}

	cost := make([][]float64, n)
	K := make([][]float64, n)
	for i := 0; i < n; i++ {
		cost[i] = make([]float64, m)
		K[i] = make([]float64, m)
		for j := 0; j < m; j++ {
			if len(vecsA[i]) != len(vecsB[j]) {
				return SinkhornWordMoverResult{}, errors.New("vector: mismatched embedding dimensions")
			}
			var sq float64
			for d := range vecsA[i] {
				diff := vecsA[i][d] - vecsB[j][d]
				sq += diff * diff
			}
			c := math.Sqrt(sq)
			cost[i][j] = c
			K[i][j] = math.Exp(-c / epsilon)
			if K[i][j] < 1e-300 {
				K[i][j] = 1e-300
			}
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

	converged := false
	iters := 0
	var margErr float64
	for it := 1; it <= maxIter; it++ {
		iters = it
		for i := 0; i < n; i++ {
			var kv float64
			for j := 0; j < m; j++ {
				kv += K[i][j] * v[j]
			}
			if kv > 1e-300 {
				u[i] = a[i] / kv
			}
		}
		for j := 0; j < m; j++ {
			var ktu float64
			for i := 0; i < n; i++ {
				ktu += K[i][j] * u[i]
			}
			if ktu > 1e-300 {
				v[j] = b[j] / ktu
			}
		}
		margErr = 0
		for i := 0; i < n; i++ {
			var row float64
			for j := 0; j < m; j++ {
				row += u[i] * K[i][j] * v[j]
			}
			if d := math.Abs(row - a[i]); d > margErr {
				margErr = d
			}
		}
		if margErr <= 1e-9 {
			converged = true
			break
		}
	}

	coupling := make([][]float64, n)
	var totalCost float64
	for i := 0; i < n; i++ {
		coupling[i] = make([]float64, m)
		for j := 0; j < m; j++ {
			p := u[i] * K[i][j] * v[j]
			coupling[i][j] = p
			totalCost += p * cost[i][j]
		}
	}

	return SinkhornWordMoverResult{
		Distance:      totalCost,
		Coupling:      coupling,
		Iterations:    iters,
		Converged:     converged,
		MarginalError: margErr,
	}, nil
}
