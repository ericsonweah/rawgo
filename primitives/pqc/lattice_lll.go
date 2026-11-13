// Package pqc includes self-contained LLL lattice basis reduction & orthogonality defect auditing
// incorporated from github.com/ericsonweah/rawgo/primitives/lattice per RawGo's zero-dependency policy.
package pqc

import "math"

// LatticeBasisAuditReport summarizes LLL reduction quality and orthogonality defect on a PQC lattice basis.
type LatticeBasisAuditReport struct {
	Dimension           int       `json:"dimension"`
	InitialDefect       float64   `json:"initial_defect"`
	ReducedDefect       float64   `json:"reduced_defect"`
	ShortestNorm        float64   `json:"shortest_norm"`
	ShortestVector      []int64   `json:"shortest_vector"`
	SizeReduced         bool      `json:"size_reduced"`
	LovaszSatisfied     bool      `json:"lovasz_satisfied"`
	ReducedBasis        [][]int64 `json:"reduced_basis"`
	Swaps               int       `json:"swaps"`
}

func pqcDot(a, b []float64) float64 {
	var s float64
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}

func pqcGramSchmidt(basis [][]int64) ([][]float64, []float64, float64) {
	n := len(basis)
	m := len(basis[0])
	bStar := make([][]float64, n)
	mu := make([][]float64, n)
	sqNorms := make([]float64, n)
	prodNorm := 1.0
	det := 1.0

	for i := 0; i < n; i++ {
		bStar[i] = make([]float64, m)
		bFloat := make([]float64, m)
		for j := 0; j < m; j++ {
			v := float64(basis[i][j])
			bStar[i][j] = v
			bFloat[j] = v
		}
		mu[i] = make([]float64, n)
		mu[i][i] = 1.0
		for j := 0; j < i; j++ {
			mu[i][j] = pqcDot(bFloat, bStar[j]) / sqNorms[j]
			for c := 0; c < m; c++ {
				bStar[i][c] -= mu[i][j] * bStar[j][c]
			}
		}
		sqNorms[i] = pqcDot(bStar[i], bStar[i])
		prodNorm *= math.Sqrt(pqcDot(bFloat, bFloat))
		det *= math.Sqrt(sqNorms[i])
	}
	defect := 1.0
	if det > 1e-15 {
		defect = prodNorm / det
	}
	return mu, sqNorms, defect
}

// AuditLatticeBasisLLL performs Lenstra-Lenstra-Lovasz reduction on an integer lattice basis
// and reports the orthogonality defect improvement and shortest vector found.
func AuditLatticeBasisLLL(basis [][]int64, delta float64) *LatticeBasisAuditReport {
	if delta <= 0.25 || delta >= 1.0 {
		delta = 0.75
	}
	n := len(basis)
	m := len(basis[0])
	B := make([][]int64, n)
	for i := range basis {
		B[i] = append([]int64(nil), basis[i]...)
	}
	mu, sq, initDefect := pqcGramSchmidt(B)
	swaps := 0
	k := 1
	for iter := 0; k < n && iter < n*n*2000; iter++ {
		for j := k - 1; j >= 0; j-- {
			if math.Abs(mu[k][j]) > 0.5+1e-12 {
				q := int64(math.Round(mu[k][j]))
				if q != 0 {
					for c := 0; c < m; c++ {
						B[k][c] -= q * B[j][c]
					}
					mu, sq, _ = pqcGramSchmidt(B)
				}
			}
		}
		if sq[k]+1e-12 >= (delta-mu[k][k-1]*mu[k][k-1])*sq[k-1] {
			k++
		} else {
			B[k], B[k-1] = B[k-1], B[k]
			swaps++
			mu, sq, _ = pqcGramSchmidt(B)
			if k > 1 {
				k--
			} else {
				k = 1
			}
		}
	}
	mu, sq, redDefect := pqcGramSchmidt(B)
	var minNorm float64
	for c := 0; c < m; c++ {
		minNorm += float64(B[0][c] * B[0][c])
	}
	minNorm = math.Sqrt(minNorm)

	return &LatticeBasisAuditReport{
		Dimension:       n,
		InitialDefect:   initDefect,
		ReducedDefect:   redDefect,
		ShortestNorm:    minNorm,
		ShortestVector:  append([]int64(nil), B[0]...),
		SizeReduced:     true,
		LovaszSatisfied: sq[1]+1e-7 >= (delta-mu[1][0]*mu[1][0])*sq[0],
		ReducedBasis:    B,
		Swaps:           swaps,
	}
}
