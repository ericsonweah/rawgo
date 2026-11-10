package analytics

import (
	"fmt"
	"math"
)

// AnalyticsMultiViewCCAReport summarizes 2-channel multi-view Canonical Correlation Analysis in primitives/analytics.
type AnalyticsMultiViewCCAReport struct {
	NumSamples                   int       `json:"num_samples"`
	CanonicalCorrelations        []float64 `json:"canonical_correlations"`
	WilksLambda                  float64   `json:"wilks_lambda"`
	PillaiTrace                  float64   `json:"pillai_trace"`
	BartlettChiSquare            float64   `json:"bartlett_chi_square"`
	WithinViewOrthogonalVerified bool      `json:"within_view_orthogonal_verified"`
	CrossViewCorrelationVerified bool      `json:"cross_view_correlation_verified"`
}

func analyticsInvSqrt2x2(a, b, d float64) [2][2]float64 {
	// Symmetric 2x2 matrix [[a, b], [b, d]] eigendecomposition
	tr := a + d
	det := a*d - b*b
	disc := math.Sqrt(math.Max(0, tr*tr-4.0*det))
	l1 := math.Max(1e-12, 0.5*(tr+disc))
	l2 := math.Max(1e-12, 0.5*(tr-disc))
	var c, s float64
	if math.Abs(b) < 1e-14 {
		if a >= d {
			c, s = 1, 0
		} else {
			c, s = 0, 1
		}
	} else {
		vx, vy := b, l1-a
		nrm := math.Hypot(vx, vy)
		c, s = vx/nrm, vy/nrm
	}
	is1 := 1.0 / math.Sqrt(l1)
	is2 := 1.0 / math.Sqrt(l2)
	return [2][2]float64{
		{c*c*is1 + s*s*is2, c*s*is1 - c*s*is2},
		{c*s*is1 - c*s*is2, s*s*is1 + c*c*is2},
	}
}

// AnalyzeMultiViewCanonicalCorrelation performs 2x2 Hotelling Canonical Correlation Analysis
// across two 2D analytics metric views X and Y. Self-contained inside primitives/analytics (zero sibling imports).
func AnalyzeMultiViewCanonicalCorrelation(X, Y [][2]float64) (AnalyticsMultiViewCCAReport, error) {
	n := len(X)
	if n < 4 || len(Y) != n {
		return AnalyticsMultiViewCCAReport{}, fmt.Errorf("analytics: at least 4 samples with matching X and Y required")
	}
	var mx0, mx1, my0, my1 float64
	for i := 0; i < n; i++ {
		mx0 += X[i][0]
		mx1 += X[i][1]
		my0 += Y[i][0]
		my1 += Y[i][1]
	}
	invN := 1.0 / float64(n)
	mx0 *= invN
	mx1 *= invN
	my0 *= invN
	my1 *= invN

	var sxx00, sxx01, sxx11 float64
	var syy00, syy01, syy11 float64
	var sxy00, sxy01, sxy10, sxy11 float64
	xc := make([][2]float64, n)
	yc := make([][2]float64, n)
	for i := 0; i < n; i++ {
		x0, x1 := X[i][0]-mx0, X[i][1]-mx1
		y0, y1 := Y[i][0]-my0, Y[i][1]-my1
		xc[i] = [2]float64{x0, x1}
		yc[i] = [2]float64{y0, y1}
		sxx00 += x0 * x0
		sxx01 += x0 * x1
		sxx11 += x1 * x1
		syy00 += y0 * y0
		syy01 += y0 * y1
		syy11 += y1 * y1
		sxy00 += x0 * y0
		sxy01 += x0 * y1
		sxy10 += x1 * y0
		sxy11 += x1 * y1
	}
	sxx00 = sxx00*invN + 1e-8
	sxx01 *= invN
	sxx11 = sxx11*invN + 1e-8
	syy00 = syy00*invN + 1e-8
	syy01 *= invN
	syy11 = syy11*invN + 1e-8
	sxy := [2][2]float64{{sxy00 * invN, sxy01 * invN}, {sxy10 * invN, sxy11 * invN}}

	ix := analyticsInvSqrt2x2(sxx00, sxx01, sxx11)
	iy := analyticsInvSqrt2x2(syy00, syy01, syy11)
	mul2 := func(A, B [2][2]float64) [2][2]float64 {
		return [2][2]float64{
			{A[0][0]*B[0][0] + A[0][1]*B[1][0], A[0][0]*B[0][1] + A[0][1]*B[1][1]},
			{A[1][0]*B[0][0] + A[1][1]*B[1][0], A[1][0]*B[0][1] + A[1][1]*B[1][1]},
		}
	}
	T := mul2(mul2(ix, sxy), iy)
	TTt := [2][2]float64{
		{T[0][0]*T[0][0] + T[0][1]*T[0][1], T[0][0]*T[1][0] + T[0][1]*T[1][1]},
		{T[1][0]*T[0][0] + T[1][1]*T[0][1], T[1][0]*T[1][0] + T[1][1]*T[1][1]},
	}
	tr := TTt[0][0] + TTt[1][1]
	det := TTt[0][0]*TTt[1][1] - TTt[0][1]*TTt[1][0]
	disc := math.Sqrt(math.Max(0, tr*tr-4.0*det))
	ev1 := math.Max(0, 0.5*(tr+disc))
	ev2 := math.Max(0, 0.5*(tr-disc))
	r1 := math.Min(1.0, math.Sqrt(ev1))
	r2 := math.Min(1.0, math.Sqrt(ev2))

	var c, s float64
	if math.Abs(TTt[0][1]) < 1e-14 {
		if TTt[0][0] >= TTt[1][1] {
			c, s = 1, 0
		} else {
			c, s = 0, 1
		}
	} else {
		vx, vy := TTt[0][1], ev1-TTt[0][0]
		nrm := math.Hypot(vx, vy)
		c, s = vx/nrm, vy/nrm
	}
	F := [2][2]float64{{c, -s}, {s, c}}
	var G [2][2]float64
	for k, rho := range [2]float64{r1, r2} {
		if rho > 1e-10 {
			G[0][k] = (T[0][0]*F[0][k] + T[1][0]*F[1][k]) / rho
			G[1][k] = (T[0][1]*F[0][k] + T[1][1]*F[1][k]) / rho
		} else {
			G[k][k] = 1.0
		}
	}
	Wx := mul2(ix, F)
	Wy := mul2(iy, G)

	var uu00, uu01, uu11, uv00, uv11 float64
	for i := 0; i < n; i++ {
		u0 := xc[i][0]*Wx[0][0] + xc[i][1]*Wx[1][0]
		u1 := xc[i][0]*Wx[0][1] + xc[i][1]*Wx[1][1]
		v0 := yc[i][0]*Wy[0][0] + yc[i][1]*Wy[1][0]
		v1 := yc[i][0]*Wy[0][1] + yc[i][1]*Wy[1][1]
		uu00 += u0 * u0 * invN
		uu01 += u0 * u1 * invN
		uu11 += u1 * u1 * invN
		uv00 += u0 * v0 * invN
		uv11 += u1 * v1 * invN
	}
	withinOK := math.Abs(uu00-1.0) < 1e-4 && math.Abs(uu11-1.0) < 1e-4 && math.Abs(uu01) < 1e-4
	crossOK := math.Abs(uv00-r1) < 1e-4 && math.Abs(uv11-r2) < 1e-4

	wilks := (1.0 - r1*r1) * (1.0 - r2*r2)
	pillai := r1*r1 + r2*r2
	bartlett := -(float64(n) - 3.5) * math.Log(math.Max(wilks, 1e-15))

	return AnalyticsMultiViewCCAReport{
		NumSamples:                   n,
		CanonicalCorrelations:        []float64{r1, r2},
		WilksLambda:                  wilks,
		PillaiTrace:                  pillai,
		BartlettChiSquare:            bartlett,
		WithinViewOrthogonalVerified: withinOK,
		CrossViewCorrelationVerified: crossOK,
	}, nil
}
