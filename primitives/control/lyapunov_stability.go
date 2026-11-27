package control

import (
	"fmt"
	"math"
)

// ControlLyapunovCertificate summarizes a continuous-time Lyapunov stability certificate V(x)=x^T P x.
type ControlLyapunovCertificate struct {
	Dimension             int         `json:"dimension"`
	P                     [][]float64 `json:"p"`
	ResidualFrobeniusNorm float64     `json:"residual_frobenius_norm"`
	PositiveDefinite      bool        `json:"positive_definite"`
	HurwitzStable         bool        `json:"hurwitz_stable"`
	TraceP                float64     `json:"trace_p"`
}

// CertifyContinuousLyapunovStability solves A^T P + P A = -I_n and verifies that P is symmetric
// positive-definite via Cholesky factorization, certifying continuous-time Hurwitz stability.
// Self-contained inside primitives/control (zero sibling imports).
func CertifyContinuousLyapunovStability(A [][]float64) (ControlLyapunovCertificate, error) {
	n := len(A)
	if n < 1 || n > 20 {
		return ControlLyapunovCertificate{}, fmt.Errorf("control: invalid dimension n=%d", n)
	}
	for i := 0; i < n; i++ {
		if len(A[i]) != n {
			return ControlLyapunovCertificate{}, fmt.Errorf("control: matrix A row %d mismatch", i)
		}
	}

	N := n * n
	aug := make([][]float64, N)
	for i := 0; i < N; i++ {
		aug[i] = make([]float64, N+1)
	}
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			row := i*n + j
			if i == j {
				aug[row][N] = -1.0
			}
			for k := 0; k < n; k++ {
				aug[row][k*n+j] += A[k][i]
				aug[row][i*n+k] += A[k][j]
			}
		}
	}

	for col := 0; col < N; col++ {
		piv := col
		best := math.Abs(aug[col][col])
		for r := col + 1; r < N; r++ {
			if v := math.Abs(aug[r][col]); v > best {
				best = v
				piv = r
			}
		}
		if best < 1e-13 {
			return ControlLyapunovCertificate{}, fmt.Errorf("control: singular Lyapunov operator")
		}
		aug[col], aug[piv] = aug[piv], aug[col]
		pv := aug[col][col]
		for j := col; j <= N; j++ {
			aug[col][j] /= pv
		}
		for r := 0; r < N; r++ {
			if r == col {
				continue
			}
			f := aug[r][col]
			for j := col; j <= N; j++ {
				aug[r][j] -= f * aug[col][j]
			}
		}
	}

	P := make([][]float64, n)
	tr := 0.0
	for i := 0; i < n; i++ {
		P[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			P[i][j] = 0.5 * (aug[i*n+j][N] + aug[j*n+i][N])
		}
		tr += P[i][i]
	}

	resSq := 0.0
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			lhs := 0.0
			for k := 0; k < n; k++ {
				lhs += A[k][i]*P[k][j] + P[i][k]*A[k][j]
			}
			if i == j {
				lhs += 1.0
			}
			resSq += lhs * lhs
		}
	}
	resNorm := math.Sqrt(resSq)

	// Cholesky check for P > 0
	L := make([][]float64, n)
	for i := 0; i < n; i++ {
		L[i] = make([]float64, n)
	}
	posDef := true
	for i := 0; i < n; i++ {
		for j := 0; j <= i; j++ {
			sum := P[i][j]
			for k := 0; k < j; k++ {
				sum -= L[i][k] * L[j][k]
			}
			if i == j {
				if sum <= 1e-11 {
					posDef = false
					break
				}
				L[i][i] = math.Sqrt(sum)
			} else if L[j][j] > 0 {
				L[i][j] = sum / L[j][j]
			}
		}
	}

	return ControlLyapunovCertificate{
		Dimension:             n,
		P:                     P,
		ResidualFrobeniusNorm: resNorm,
		PositiveDefinite:      posDef,
		HurwitzStable:         posDef && resNorm < 1e-9,
		TraceP:                tr,
	}, nil
}
