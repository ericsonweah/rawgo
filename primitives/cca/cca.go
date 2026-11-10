package cca

import (
	"fmt"
	"math"
	"sort"
)

// CCARequest configures a two-view Canonical Correlation Analysis on X (N x Dx) and Y (N x Dy).
type CCARequest struct {
	X              [][]float64 `json:"x"`               // N x Dx first view
	Y              [][]float64 `json:"y"`               // N x Dy second view
	Regularization float64     `json:"regularization"`  // Ridge regularization lambda >= 0 (default 1e-8)
}

// CCAResult reports canonical correlations, canonical projection weights, canonical variate scores,
// multivariate test statistics (Wilks' Lambda, Pillai's Trace, Hotelling-Lawley, Bartlett Chi-Square),
// and canonical variate bi-orthogonality verification.
type CCAResult struct {
	NumSamples                     int         `json:"num_samples"`
	DimX                           int         `json:"dim_x"`
	DimY                           int         `json:"dim_y"`
	Rank                           int         `json:"rank"`
	CanonicalCorrelations          []float64   `json:"canonical_correlations"`
	WeightsX                       [][]float64 `json:"weights_x"`
	WeightsY                       [][]float64 `json:"weights_y"`
	VariatesU                      [][]float64 `json:"variates_u"`
	VariatesV                      [][]float64 `json:"variates_v"`
	WilksLambda                    float64     `json:"wilks_lambda"`
	PillaiTrace                    float64     `json:"pillai_trace"`
	HotellingLawleyTrace           float64     `json:"hotelling_lawley_trace"`
	BartlettChiSquare              float64     `json:"bartlett_chi_square"`
	BartlettDegreesOfFreedom       int         `json:"bartlett_degrees_of_freedom"`
	WithinViewOrthogonalVerified   bool        `json:"within_view_orthogonal_verified"`
	CrossViewCorrelationVerified   bool        `json:"cross_view_correlation_verified"`
}

func jacobiEigenSym(S [][]float64) ([]float64, [][]float64) {
	n := len(S)
	A := make([][]float64, n)
	V := make([][]float64, n)
	for i := 0; i < n; i++ {
		A[i] = make([]float64, n)
		copy(A[i], S[i])
		V[i] = make([]float64, n)
		V[i][i] = 1.0
	}
	for sweep := 0; sweep < 80; sweep++ {
		maxOff := 0.0
		for i := 0; i < n; i++ {
			for j := i + 1; j < n; j++ {
				if math.Abs(A[i][j]) > maxOff {
					maxOff = math.Abs(A[i][j])
				}
			}
		}
		if maxOff < 1e-14 {
			break
		}
		for p := 0; p < n; p++ {
			for q := p + 1; q < n; q++ {
				apq := A[p][q]
				if math.Abs(apq) < 1e-15 {
					continue
				}
				tau := (A[q][q] - A[p][p]) / (2.0 * apq)
				var t float64
				if tau >= 0 {
					t = 1.0 / (tau + math.Sqrt(1.0+tau*tau))
				} else {
					t = -1.0 / (-tau + math.Sqrt(1.0+tau*tau))
				}
				c := 1.0 / math.Sqrt(1.0+t*t)
				s := t * c
				A[p][p] -= t * apq
				A[q][q] += t * apq
				A[p][q] = 0
				A[q][p] = 0
				for r := 0; r < n; r++ {
					if r != p && r != q {
						arp := A[r][p]
						arq := A[r][q]
						A[r][p] = c*arp - s*arq
						A[p][r] = A[r][p]
						A[r][q] = s*arp + c*arq
						A[q][r] = A[r][q]
					}
					vrp := V[r][p]
					vrq := V[r][q]
					V[r][p] = c*vrp - s*vrq
					V[r][q] = s*vrp + c*vrq
				}
			}
		}
	}
	eig := make([]float64, n)
	for i := 0; i < n; i++ {
		eig[i] = A[i][i]
	}
	return eig, V
}

func invSqrtSymPD(S [][]float64) [][]float64 {
	n := len(S)
	eig, V := jacobiEigenSym(S)
	out := make([][]float64, n)
	for i := 0; i < n; i++ {
		out[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			var sum float64
			for k := 0; k < n; k++ {
				ev := eig[k]
				if ev < 1e-12 {
					ev = 1e-12
				}
				sum += V[i][k] * (1.0 / math.Sqrt(ev)) * V[j][k]
			}
			out[i][j] = sum
		}
	}
	return out
}

func matMul(A, B [][]float64) [][]float64 {
	r := len(A)
	k := len(B)
	c := len(B[0])
	out := make([][]float64, r)
	for i := 0; i < r; i++ {
		out[i] = make([]float64, c)
		for m := 0; m < k; m++ {
			a := A[i][m]
			for j := 0; j < c; j++ {
				out[i][j] += a * B[m][j]
			}
		}
	}
	return out
}

func transpose(A [][]float64) [][]float64 {
	r := len(A)
	c := len(A[0])
	out := make([][]float64, c)
	for j := 0; j < c; j++ {
		out[j] = make([]float64, r)
		for i := 0; i < r; i++ {
			out[j][i] = A[i][j]
		}
	}
	return out
}

// ComputeCCA executes Hotelling's Canonical Correlation Analysis on multi-view datasets X and Y.
func ComputeCCA(req CCARequest) (CCAResult, error) {
	n := len(req.X)
	if n < 4 || len(req.Y) != n {
		return CCAResult{}, fmt.Errorf("cca: at least 4 samples with matching X and Y row counts required")
	}
	dx := len(req.X[0])
	dy := len(req.Y[0])
	if dx == 0 || dy == 0 {
		return CCAResult{}, fmt.Errorf("cca: non-empty feature dimensions required")
	}
	reg := req.Regularization
	if reg <= 0 {
		reg = 1e-8
	}

	// Center X and Y
	meanX := make([]float64, dx)
	meanY := make([]float64, dy)
	for i := 0; i < n; i++ {
		for j := 0; j < dx; j++ {
			meanX[j] += req.X[i][j]
		}
		for j := 0; j < dy; j++ {
			meanY[j] += req.Y[i][j]
		}
	}
	for j := 0; j < dx; j++ {
		meanX[j] /= float64(n)
	}
	for j := 0; j < dy; j++ {
		meanY[j] /= float64(n)
	}

	Xc := make([][]float64, n)
	Yc := make([][]float64, n)
	for i := 0; i < n; i++ {
		Xc[i] = make([]float64, dx)
		for j := 0; j < dx; j++ {
			Xc[i][j] = req.X[i][j] - meanX[j]
		}
		Yc[i] = make([]float64, dy)
		for j := 0; j < dy; j++ {
			Yc[i][j] = req.Y[i][j] - meanY[j]
		}
	}

	// Empirical covariances Sxx, Syy, Sxy (normalized by 1/N)
	invN := 1.0 / float64(n)
	Sxx := make([][]float64, dx)
	for i := 0; i < dx; i++ {
		Sxx[i] = make([]float64, dx)
		for j := 0; j < dx; j++ {
			var s float64
			for t := 0; t < n; t++ {
				s += Xc[t][i] * Xc[t][j]
			}
			Sxx[i][j] = s * invN
		}
		Sxx[i][i] += reg
	}
	Syy := make([][]float64, dy)
	for i := 0; i < dy; i++ {
		Syy[i] = make([]float64, dy)
		for j := 0; j < dy; j++ {
			var s float64
			for t := 0; t < n; t++ {
				s += Yc[t][i] * Yc[t][j]
			}
			Syy[i][j] = s * invN
		}
		Syy[i][i] += reg
	}
	Sxy := make([][]float64, dx)
	for i := 0; i < dx; i++ {
		Sxy[i] = make([]float64, dy)
		for j := 0; j < dy; j++ {
			var s float64
			for t := 0; t < n; t++ {
				s += Xc[t][i] * Yc[t][j]
			}
			Sxy[i][j] = s * invN
		}
	}

	SxxInvSqrt := invSqrtSymPD(Sxx)
	SyyInvSqrt := invSqrtSymPD(Syy)

	// Whitened cross-covariance T = Sxx^{-1/2} * Sxy * Syy^{-1/2} (dx x dy)
	T := matMul(matMul(SxxInvSqrt, Sxy), SyyInvSqrt)
	TTt := matMul(T, transpose(T)) // dx x dx

	eigU, vecU := jacobiEigenSym(TTt)
	order := make([]int, dx)
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(i, j int) bool {
		return eigU[order[i]] > eigU[order[j]]
	})

	rank := dx
	if dy < rank {
		rank = dy
	}

	corrs := make([]float64, rank)
	F := make([][]float64, dx) // dx x rank left singular vectors of T
	for i := 0; i < dx; i++ {
		F[i] = make([]float64, rank)
	}
	G := make([][]float64, dy) // dy x rank right singular vectors of T
	for j := 0; j < dy; j++ {
		G[j] = make([]float64, rank)
	}

	Tt := transpose(T)
	for k := 0; k < rank; k++ {
		idx := order[k]
		ev := eigU[idx]
		if ev < 0 {
			ev = 0
		}
		rho := math.Sqrt(ev)
		if rho > 1.0 {
			rho = 1.0
		}
		corrs[k] = rho
		for i := 0; i < dx; i++ {
			F[i][k] = vecU[i][idx]
		}
		if rho > 1e-10 {
			for j := 0; j < dy; j++ {
				var dot float64
				for i := 0; i < dx; i++ {
					dot += Tt[j][i] * F[i][k]
				}
				G[j][k] = dot / rho
			}
		} else if k < dy {
			G[k][k] = 1.0
		}
	}

	// Canonical projection weights A = Sxx^{-1/2} F, B = Syy^{-1/2} G
	Wx := matMul(SxxInvSqrt, F)
	Wy := matMul(SyyInvSqrt, G)

	// Canonical variates U = Xc * Wx, V = Yc * Wy (N x rank)
	U := matMul(Xc, Wx)
	V := matMul(Yc, Wy)

	// Verify within-view unit-variance orthogonality and cross-view canonical correlation
	withinOK := true
	crossOK := true
	for a := 0; a < rank; a++ {
		for b := 0; b < rank; b++ {
			var uu, vv, uv float64
			for t := 0; t < n; t++ {
				uu += U[t][a] * U[t][b]
				vv += V[t][a] * V[t][b]
				uv += U[t][a] * V[t][b]
			}
			uu *= invN
			vv *= invN
			uv *= invN
			targetW := 0.0
			targetC := 0.0
			if a == b {
				targetW = 1.0
				targetC = corrs[a]
			}
			if math.Abs(uu-targetW) > 1e-4 || math.Abs(vv-targetW) > 1e-4 {
				withinOK = false
			}
			if math.Abs(uv-targetC) > 1e-4 {
				crossOK = false
			}
		}
	}

	// Multivariate test statistics: Wilks' Lambda, Pillai's Trace, Hotelling-Lawley Trace, Bartlett Chi-Square
	wilks := 1.0
	pillai := 0.0
	hotelling := 0.0
	for _, r := range corrs {
		r2 := r * r
		if r2 > 1.0-1e-12 {
			r2 = 1.0 - 1e-12
		}
		wilks *= (1.0 - r2)
		pillai += r2
		hotelling += r2 / (1.0 - r2)
	}
	bartlett := -(float64(n) - 1.0 - 0.5*float64(dx+dy+1)) * math.Log(math.Max(wilks, 1e-15))

	return CCAResult{
		NumSamples:                   n,
		DimX:                         dx,
		DimY:                         dy,
		Rank:                         rank,
		CanonicalCorrelations:        corrs,
		WeightsX:                     Wx,
		WeightsY:                     Wy,
		VariatesU:                    U,
		VariatesV:                    V,
		WilksLambda:                  wilks,
		PillaiTrace:                  pillai,
		HotellingLawleyTrace:         hotelling,
		BartlettChiSquare:            bartlett,
		BartlettDegreesOfFreedom:     dx * dy,
		WithinViewOrthogonalVerified: withinOK,
		CrossViewCorrelationVerified: crossOK,
	}, nil
}
