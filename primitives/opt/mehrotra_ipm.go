// Package opt includes self-contained Sanjay Mehrotra Predictor-Corrector Primal-Dual
// Path-Following Interior-Point LP solving incorporated from github.com/ericsonweah/rawgo/primitives/mehrotra
// per RawGo's zero-dependency policy.
package opt

import (
	"errors"
	"math"
)

// MehrotraIPMReport summarizes Sanjay Mehrotra's Predictor-Corrector Primal-Dual Interior-Point
// solution for min c^T x s.t. A_ineq x <= b_ineq, x >= 0 inside primitives/opt.
type MehrotraIPMReport struct {
	Iterations                     int       `json:"iterations"`
	PrimalX                        []float64 `json:"primal_x"`
	DualY                          []float64 `json:"dual_y"`
	PrimalObjective                float64   `json:"primal_objective"`
	DualObjective                  float64   `json:"dual_objective"`
	DualityGapAbs                  float64   `json:"duality_gap_abs"`
	ComplementarityMu              float64   `json:"complementarity_mu"`
	ComplementarySlacknessVerified bool      `json:"complementary_slackness_verified"`
	StrongDualityZeroGapVerified   bool      `json:"strong_duality_zero_gap_verified"`
}

func ipmCholFactor(m [][]float64, reg float64) ([][]float64, bool) {
	k := len(m)
	l := make([][]float64, k)
	for i := 0; i < k; i++ {
		l[i] = make([]float64, k)
	}
	for i := 0; i < k; i++ {
		for j := 0; j <= i; j++ {
			s := m[i][j]
			if i == j {
				s += reg
			}
			for p := 0; p < j; p++ {
				s -= l[i][p] * l[j][p]
			}
			if i == j {
				if s <= 1e-30 || math.IsNaN(s) {
					return nil, false
				}
				l[i][j] = math.Sqrt(s)
			} else {
				l[i][j] = s / l[j][j]
			}
		}
	}
	return l, true
}

func ipmCholSolve(l [][]float64, rhs []float64) []float64 {
	k := len(l)
	z := make([]float64, k)
	for i := 0; i < k; i++ {
		s := rhs[i]
		for p := 0; p < i; p++ {
			s -= l[i][p] * z[p]
		}
		z[i] = s / l[i][i]
	}
	x := make([]float64, k)
	for i := k - 1; i >= 0; i-- {
		s := z[i]
		for p := i + 1; p < k; p++ {
			s -= l[p][i] * x[p]
		}
		x[i] = s / l[i][i]
	}
	return x
}

func ipmMaxStep(v, dv []float64) float64 {
	a := 1.0
	for i := range v {
		if dv[i] < 0 {
			if c := -v[i] / dv[i]; c < a {
				a = c
			}
		}
	}
	return math.Max(0, a)
}

// SolveLinearProgramMehrotraIPM solves min c^T x subject to aIneq x <= bIneq, x >= 0
// via Sanjay Mehrotra's Predictor-Corrector Primal-Dual Path-Following Interior-Point algorithm
// inside primitives/opt (zero sibling imports).
func SolveLinearProgramMehrotraIPM(c []float64, aIneq [][]float64, bIneq []float64) (MehrotraIPMReport, error) {
	nOrig := len(c)
	m := len(aIneq)
	if nOrig == 0 || m == 0 || len(bIneq) != m {
		return MehrotraIPMReport{}, ErrInvalidDimensions
	}
	n := nOrig + m
	a := make([][]float64, m)
	b := make([]float64, m)
	cFull := make([]float64, n)
	copy(cFull, c)
	for i := 0; i < m; i++ {
		if len(aIneq[i]) != nOrig {
			return MehrotraIPMReport{}, ErrInvalidDimensions
		}
		row := make([]float64, n)
		copy(row, aIneq[i])
		row[nOrig+i] = 1.0
		a[i] = row
		b[i] = bIneq[i]
	}

	x := make([]float64, n)
	s := make([]float64, n)
	y := make([]float64, m)
	for j := 0; j < n; j++ {
		x[j] = 1.0
		s[j] = math.Max(1.0, math.Abs(cFull[j])+1.0)
	}
	for i := 0; i < m; i++ {
		if b[i] > 1.0 {
			x[nOrig+i] = b[i]
		}
	}

	var iter int
	converged := false
	for iter = 0; iter < 80; iter++ {
		rb := make([]float64, m)
		var pInf float64
		for i := 0; i < m; i++ {
			var ax float64
			for j := 0; j < n; j++ {
				ax += a[i][j] * x[j]
			}
			rb[i] = b[i] - ax
			if math.Abs(rb[i]) > pInf {
				pInf = math.Abs(rb[i])
			}
		}
		rc := make([]float64, n)
		var dInf, xsDot float64
		for j := 0; j < n; j++ {
			var aty float64
			for i := 0; i < m; i++ {
				aty += a[i][j] * y[i]
			}
			rc[j] = cFull[j] - aty - s[j]
			if math.Abs(rc[j]) > dInf {
				dInf = math.Abs(rc[j])
			}
			xsDot += x[j] * s[j]
		}
		mu := xsDot / float64(n)
		if pInf <= 1e-10 && dInf <= 1e-10 && mu <= 1e-10 {
			converged = true
			break
		}

		theta := make([]float64, n)
		for j := 0; j < n; j++ {
			theta[j] = x[j] / math.Max(s[j], 1e-30)
		}
		mMat := make([][]float64, m)
		for i := 0; i < m; i++ {
			mMat[i] = make([]float64, m)
			for k := 0; k <= i; k++ {
				var acc float64
				for j := 0; j < n; j++ {
					acc += a[i][j] * theta[j] * a[k][j]
				}
				mMat[i][k] = acc
				mMat[k][i] = acc
			}
		}
		var chol [][]float64
		var ok bool
		for _, reg := range []float64{1e-13, 1e-11, 1e-9, 1e-7} {
			if chol, ok = ipmCholFactor(mMat, reg); ok {
				break
			}
		}
		if !ok {
			return MehrotraIPMReport{}, errors.New("opt: Mehrotra normal matrix singular")
		}
		solveStep := func(rxs []float64) ([]float64, []float64, []float64) {
			rhsY := make([]float64, m)
			tmp := make([]float64, n)
			for j := 0; j < n; j++ {
				tmp[j] = rc[j] - rxs[j]/x[j]
			}
			for i := 0; i < m; i++ {
				acc := rb[i]
				for j := 0; j < n; j++ {
					acc += a[i][j] * theta[j] * tmp[j]
				}
				rhsY[i] = acc
			}
			dy := ipmCholSolve(chol, rhsY)
			dx := make([]float64, n)
			ds := make([]float64, n)
			for j := 0; j < n; j++ {
				var atdy float64
				for i := 0; i < m; i++ {
					atdy += a[i][j] * dy[i]
				}
				dx[j] = theta[j] * (atdy - tmp[j])
				ds[j] = (rxs[j] - s[j]*dx[j]) / x[j]
			}
			return dx, dy, ds
		}

		rxsAff := make([]float64, n)
		for j := 0; j < n; j++ {
			rxsAff[j] = -x[j] * s[j]
		}
		dxAff, _, dsAff := solveStep(rxsAff)
		apAff := ipmMaxStep(x, dxAff)
		adAff := ipmMaxStep(s, dsAff)
		var muAffDot float64
		for j := 0; j < n; j++ {
			muAffDot += (x[j] + apAff*dxAff[j]) * (s[j] + adAff*dsAff[j])
		}
		ratio := math.Min(1.0, math.Max(0.0, (muAffDot/float64(n))/math.Max(mu, 1e-30)))
		sigma := ratio * ratio * ratio

		rxsCC := make([]float64, n)
		for j := 0; j < n; j++ {
			rxsCC[j] = -x[j]*s[j] - dxAff[j]*dsAff[j] + sigma*mu
		}
		dx, dy, ds := solveStep(rxsCC)
		ap := math.Min(1.0, 0.995*ipmMaxStep(x, dx))
		ad := math.Min(1.0, 0.995*ipmMaxStep(s, ds))
		for j := 0; j < n; j++ {
			x[j] += ap * dx[j]
			s[j] += ad * ds[j]
		}
		for i := 0; i < m; i++ {
			y[i] += ad * dy[i]
		}
	}
	if !converged {
		return MehrotraIPMReport{}, errors.New("opt: Mehrotra predictor-corrector did not converge")
	}

	var pObj, dObj, xsDot, maxXS float64
	for j := 0; j < n; j++ {
		pObj += cFull[j] * x[j]
		xs := math.Abs(x[j] * s[j])
		xsDot += xs
		if xs > maxXS {
			maxXS = xs
		}
	}
	for i := 0; i < m; i++ {
		dObj += b[i] * y[i]
	}
	gap := math.Abs(pObj - dObj)
	return MehrotraIPMReport{
		Iterations:                     iter,
		PrimalX:                        x[:nOrig],
		DualY:                          y,
		PrimalObjective:                pObj,
		DualObjective:                  dObj,
		DualityGapAbs:                  gap,
		ComplementarityMu:              xsDot / float64(n),
		ComplementarySlacknessVerified: maxXS <= 1e-8,
		StrongDualityZeroGapVerified:   gap <= 1e-8,
	}, nil
}
