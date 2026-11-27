// Package opt includes self-contained HKM Primal-Dual Semidefinite Programming (SDP) and
// Goemans-Williamson 0.87856 MAX-CUT hyperplane rounding incorporated from
// github.com/ericsonweah/rawgo/primitives/sdp per RawGo's zero-dependency policy.
package opt

import (
	"errors"
	"math"
)

// SDPMaxCutEdge represents an undirected weighted graph edge inside primitives/opt.
type SDPMaxCutEdge struct {
	U int     `json:"u"`
	V int     `json:"v"`
	W float64 `json:"w"`
}

// SDPMaxCutReport summarizes HKM Semidefinite Programming relaxation and Goemans-Williamson
// Gaussian hyperplane rounding inside primitives/opt.
type SDPMaxCutReport struct {
	Iterations             int       `json:"iterations"`
	SDPRelaxationBound     float64   `json:"sdp_relaxation_bound"`
	DualObjective          float64   `json:"dual_objective"`
	DualityGap             float64   `json:"duality_gap"`
	RoundedCutValue        float64   `json:"rounded_cut_value"`
	RoundedPartition       []int     `json:"rounded_partition"`
	ApproximationRatio     float64   `json:"approximation_ratio"`
	PSDConeVerified        bool      `json:"psd_cone_verified"`
	ZeroDualityGapVerified bool      `json:"zero_duality_gap_verified"`
	GWBoundVerified        bool      `json:"gw_bound_verified"`
}

// SolveMaxCutSDP solves the Goemans-Williamson MAX-CUT Semidefinite Program
// max 1/4 sum_{(u,v)} w_{uv}(1 - X_{uv}) s.t. diag(X) = 1, X >= 0 via symmetrized HKM
// primal-dual path-following and Gaussian hyperplane rounding inside primitives/opt.
func SolveMaxCutSDP(numVertices int, edges []SDPMaxCutEdge, trials int, seed uint64) (SDPMaxCutReport, error) {
	n := numVertices
	if n < 2 {
		return SDPMaxCutReport{}, errors.New("opt: SolveMaxCutSDP requires numVertices >= 2")
	}
	C := sdpHKMZero(n)
	for _, e := range edges {
		if e.U < 0 || e.U >= n || e.V < 0 || e.V >= n || e.U == e.V {
			return SDPMaxCutReport{}, errors.New("opt: invalid edge in SolveMaxCutSDP")
		}
		w4 := 0.25 * e.W
		C[e.U][e.U] -= w4
		C[e.V][e.V] -= w4
		C[e.U][e.V] += w4
		C[e.V][e.U] += w4
	}

	// Standard MAX-CUT constraints: X_{ii} = 1 for i = 0..n-1.
	X := sdpHKMEye(n, 2.0)
	normC := math.Max(1.0, math.Sqrt(sdpHKMInner(C, C)))
	Z := sdpHKMEye(n, math.Max(2.0, normC))
	y := make([]float64, n)
	tol := 1e-9
	iters := 0

	for iter := 1; iter <= 80; iter++ {
		iters = iter
		rpNormSq := 0.0
		for i := 0; i < n; i++ {
			rp := 1.0 - X[i][i]
			rpNormSq += rp * rp
		}
		rpNorm := math.Sqrt(rpNormSq)

		Rd := sdpHKMClone(C)
		for r := 0; r < n; r++ {
			for c := 0; c < n; c++ {
				Rd[r][c] -= Z[r][c]
			}
			Rd[r][r] -= y[r]
		}
		rdNorm := math.Sqrt(sdpHKMInner(Rd, Rd))
		mu := sdpHKMInner(X, Z) / float64(n)
		pObj := sdpHKMInner(C, X)
		dObj := 0.0
		for _, yi := range y {
			dObj += yi
		}
		gap := math.Abs(pObj - dObj)
		scaleRef := 1.0 + math.Abs(pObj) + math.Abs(dObj)
		if rpNorm <= tol*scaleRef && rdNorm <= tol*scaleRef && math.Max(gap, math.Abs(mu)*float64(n)) <= tol*scaleRef {
			break
		}

		Zinv, ok := sdpHKMInvertSPD(Z)
		if !ok {
			break
		}

		// For A_i = E_{ii}, M_{ij} = tr(E_{ii} X E_{jj} Z^{-1}) = X_{ij} * Zinv_{ji} = X_{ij} * Zinv_{ij}
		M := sdpHKMZero(n)
		for i := 0; i < n; i++ {
			for j := 0; j < n; j++ {
				M[i][j] = X[i][j] * Zinv[i][j]
			}
		}
		XRdZinv := sdpHKMMul(sdpHKMMul(X, Rd), Zinv)

		rhsAff := make([]float64, n)
		for i := 0; i < n; i++ {
			rhsAff[i] = 1.0 + XRdZinv[i][i]
		}
		sigma := 0.25
		if dyAff, okA := sdpHKMSolveSPD(M, rhsAff); okA {
			dZAff := sdpHKMClone(Rd)
			for i := 0; i < n; i++ {
				dZAff[i][i] -= dyAff[i]
			}
			dXAff := sdpHKMScale(X, -1.0)
			sdpHKMAddInPlace(dXAff, XRdZinv, -1.0)
			// sum_j dy_j * X * E_{jj} * Zinv -> (r,c) += sum_j dy_j X_{rj} Zinv_{jc}
			for r := 0; r < n; r++ {
				for j := 0; j < n; j++ {
					s := dyAff[j] * X[r][j]
					for c := 0; c < n; c++ {
						dXAff[r][c] += s * Zinv[j][c]
					}
				}
			}
			dXAff = sdpHKMSym(dXAff)
			apA := sdpHKMMaxStep(X, dXAff, 1.0)
			adA := sdpHKMMaxStep(Z, dZAff, 1.0)
			Xt := sdpHKMAdd(X, dXAff, apA)
			Zt := sdpHKMAdd(Z, dZAff, adA)
			muAff := sdpHKMInner(Xt, Zt) / float64(n)
			if mu > 0 && muAff > 0 {
				sigma = math.Pow(math.Min(1.0, muAff/mu), 2.0)
				if rpNorm+rdNorm > 1e-3 {
					sigma = math.Max(sigma, 0.2)
				}
				sigma = math.Max(0.02, math.Min(0.85, sigma))
			}
		}

		rhs := make([]float64, n)
		for i := 0; i < n; i++ {
			rhs[i] = 1.0 - sigma*mu*Zinv[i][i] + XRdZinv[i][i]
		}
		dy, okC := sdpHKMSolveSPD(M, rhs)
		if !okC {
			break
		}
		dZ := sdpHKMClone(Rd)
		for i := 0; i < n; i++ {
			dZ[i][i] -= dy[i]
		}
		dXRaw := sdpHKMAdd(sdpHKMScale(Zinv, sigma*mu), X, -1.0)
		sdpHKMAddInPlace(dXRaw, XRdZinv, -1.0)
		for r := 0; r < n; r++ {
			for j := 0; j < n; j++ {
				s := dy[j] * X[r][j]
				for c := 0; c < n; c++ {
					dXRaw[r][c] += s * Zinv[j][c]
				}
			}
		}
		dX := sdpHKMSym(dXRaw)

		ap := sdpHKMMaxStep(X, dX, 0.98)
		ad := sdpHKMMaxStep(Z, dZ, 0.98)
		X = sdpHKMSym(sdpHKMAdd(X, dX, ap))
		for i := 0; i < n; i++ {
			y[i] += ad * dy[i]
		}
		Z = sdpHKMSym(sdpHKMAdd(Z, dZ, ad))
	}

	pObj := sdpHKMInner(C, X)
	dObj := 0.0
	for _, yi := range y {
		dObj += yi
	}
	sdpBound := -pObj
	dualCutBound := -dObj
	gap := math.Abs(pObj - dObj)
	eigX := sdpHKMJacobiEigs(X)
	eigZ := sdpHKMJacobiEigs(Z)
	minEX, minEZ := eigX[0], eigZ[0]
	for _, v := range eigX {
		if v < minEX {
			minEX = v
		}
	}
	for _, v := range eigZ {
		if v < minEZ {
			minEZ = v
		}
	}

	L := sdpHKMEye(n, 1.0)
	for _, reg := range []float64{0, 1e-12, 1e-9, 1e-6} {
		if lf, ok := sdpHKMCholesky(X, reg); ok {
			L = lf
			break
		}
	}
	if trials <= 0 {
		trials = 64
	}
	if seed == 0 {
		seed = 0x9E3779B97F4A7C15
	}
	bestCut := -1.0
	bestPart := make([]int, n)
	rv := make([]float64, n)
	cand := make([]int, n)
	for t := 0; t < trials; t++ {
		for j := 0; j < n; j++ {
			u1 := sdpHKMUniform(&seed)
			u2 := sdpHKMUniform(&seed)
			rv[j] = math.Sqrt(-2.0*math.Log(u1)) * math.Cos(2.0*math.Pi*u2)
		}
		for i := 0; i < n; i++ {
			dot := 0.0
			for j := 0; j <= i; j++ {
				dot += L[i][j] * rv[j]
			}
			if dot >= 0 {
				cand[i] = 1
			} else {
				cand[i] = -1
			}
		}
		val := 0.0
		for _, e := range edges {
			if cand[e.U] != cand[e.V] {
				val += e.W
			}
		}
		if val > bestCut {
			bestCut = val
			copy(bestPart, cand)
		}
	}

	ratio := 1.0
	if sdpBound > 1e-12 {
		ratio = bestCut / sdpBound
	}
	return SDPMaxCutReport{
		Iterations:             iters,
		SDPRelaxationBound:     sdpBound,
		DualObjective:          dualCutBound,
		DualityGap:             gap,
		RoundedCutValue:        bestCut,
		RoundedPartition:       bestPart,
		ApproximationRatio:     ratio,
		PSDConeVerified:        minEX >= -1e-7 && minEZ >= -1e-7,
		ZeroDualityGapVerified: gap <= 1e-6*(1.0+math.Abs(pObj)),
		GWBoundVerified:        ratio >= 0.87856-1e-4 && bestCut <= sdpBound+1e-6,
	}, nil
}

func sdpHKMZero(n int) [][]float64 {
	m := make([][]float64, n)
	for i := range m {
		m[i] = make([]float64, n)
	}
	return m
}

func sdpHKMEye(n int, s float64) [][]float64 {
	m := sdpHKMZero(n)
	for i := 0; i < n; i++ {
		m[i][i] = s
	}
	return m
}

func sdpHKMClone(a [][]float64) [][]float64 {
	out := make([][]float64, len(a))
	for i := range a {
		out[i] = append([]float64(nil), a[i]...)
	}
	return out
}

func sdpHKMSym(a [][]float64) [][]float64 {
	n := len(a)
	out := sdpHKMZero(n)
	for i := 0; i < n; i++ {
		out[i][i] = a[i][i]
		for j := i + 1; j < n; j++ {
			v := 0.5 * (a[i][j] + a[j][i])
			out[i][j] = v
			out[j][i] = v
		}
	}
	return out
}

func sdpHKMScale(a [][]float64, s float64) [][]float64 {
	n := len(a)
	out := sdpHKMZero(n)
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			out[i][j] = a[i][j] * s
		}
	}
	return out
}

func sdpHKMAdd(a, b [][]float64, s float64) [][]float64 {
	n := len(a)
	out := sdpHKMZero(n)
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			out[i][j] = a[i][j] + s*b[i][j]
		}
	}
	return out
}

func sdpHKMAddInPlace(dst, b [][]float64, s float64) {
	for i := range dst {
		for j := range dst[i] {
			dst[i][j] += s * b[i][j]
		}
	}
}

func sdpHKMInner(a, b [][]float64) float64 {
	s := 0.0
	for i := range a {
		for j := range a[i] {
			s += a[i][j] * b[i][j]
		}
	}
	return s
}

func sdpHKMMul(a, b [][]float64) [][]float64 {
	n := len(a)
	out := sdpHKMZero(n)
	for i := 0; i < n; i++ {
		for k := 0; k < n; k++ {
			aik := a[i][k]
			if aik == 0 {
				continue
			}
			for j := 0; j < n; j++ {
				out[i][j] += aik * b[k][j]
			}
		}
	}
	return out
}

func sdpHKMCholesky(a [][]float64, reg float64) ([][]float64, bool) {
	n := len(a)
	l := sdpHKMZero(n)
	for i := 0; i < n; i++ {
		for j := 0; j <= i; j++ {
			s := a[i][j]
			if i == j {
				s += reg
			}
			for k := 0; k < j; k++ {
				s -= l[i][k] * l[j][k]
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

func sdpHKMCholSolve(l [][]float64, rhs []float64) []float64 {
	n := len(l)
	z := make([]float64, n)
	for i := 0; i < n; i++ {
		s := rhs[i]
		for k := 0; k < i; k++ {
			s -= l[i][k] * z[k]
		}
		z[i] = s / l[i][i]
	}
	x := make([]float64, n)
	for i := n - 1; i >= 0; i-- {
		s := z[i]
		for k := i + 1; k < n; k++ {
			s -= l[k][i] * x[k]
		}
		x[i] = s / l[i][i]
	}
	return x
}

func sdpHKMSolveSPD(m [][]float64, rhs []float64) ([]float64, bool) {
	for _, reg := range []float64{0, 1e-13, 1e-10, 1e-7} {
		if l, ok := sdpHKMCholesky(m, reg); ok {
			return sdpHKMCholSolve(l, rhs), true
		}
	}
	return nil, false
}

func sdpHKMInvertSPD(a [][]float64) ([][]float64, bool) {
	l, ok := sdpHKMCholesky(a, 0)
	if !ok {
		l, ok = sdpHKMCholesky(a, 1e-13)
		if !ok {
			return nil, false
		}
	}
	n := len(a)
	inv := sdpHKMZero(n)
	e := make([]float64, n)
	for col := 0; col < n; col++ {
		e[col] = 1.0
		sol := sdpHKMCholSolve(l, e)
		e[col] = 0.0
		for row := 0; row < n; row++ {
			inv[row][col] = sol[row]
		}
	}
	return sdpHKMSym(inv), true
}

func sdpHKMMaxStep(W, dW [][]float64, tau float64) float64 {
	L, ok := sdpHKMCholesky(W, 0)
	if !ok {
		return 0.0
	}
	n := len(W)
	Linv := sdpHKMZero(n)
	for j := 0; j < n; j++ {
		for i := j; i < n; i++ {
			s := 0.0
			if i == j {
				s = 1.0
			}
			for k := j; k < i; k++ {
				s -= L[i][k] * Linv[k][j]
			}
			Linv[i][j] = s / L[i][i]
		}
	}
	LinvT := sdpHKMZero(n)
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			LinvT[i][j] = Linv[j][i]
		}
	}
	S := sdpHKMSym(sdpHKMMul(sdpHKMMul(Linv, dW), LinvT))
	eigs := sdpHKMJacobiEigs(S)
	minEig := 0.0
	for _, ev := range eigs {
		if ev < minEig {
			minEig = ev
		}
	}
	if minEig >= -1e-15 {
		return 1.0
	}
	aMax := -1.0 / minEig
	if tau*aMax < 1.0 {
		return tau * aMax
	}
	return 1.0
}

func sdpHKMJacobiEigs(a [][]float64) []float64 {
	n := len(a)
	d := sdpHKMClone(a)
	for sweep := 0; sweep < 60; sweep++ {
		maxOff := 0.0
		for p := 0; p < n; p++ {
			for q := p + 1; q < n; q++ {
				if math.Abs(d[p][q]) > maxOff {
					maxOff = math.Abs(d[p][q])
				}
			}
		}
		if maxOff < 1e-14 {
			break
		}
		for p := 0; p < n; p++ {
			for q := p + 1; q < n; q++ {
				apq := d[p][q]
				if math.Abs(apq) < 1e-15 {
					continue
				}
				tau := (d[q][q] - d[p][p]) / (2.0 * apq)
				var t float64
				if tau >= 0 {
					t = 1.0 / (tau + math.Sqrt(1.0+tau*tau))
				} else {
					t = -1.0 / (-tau + math.Sqrt(1.0+tau*tau))
				}
				c := 1.0 / math.Sqrt(1.0+t*t)
				s := t * c
				dpp, dqq := d[p][p], d[q][q]
				d[p][p] = dpp - t*apq
				d[q][q] = dqq + t*apq
				d[p][q], d[q][p] = 0, 0
				for r := 0; r < n; r++ {
					if r == p || r == q {
						continue
					}
					drp, drq := d[r][p], d[r][q]
					d[r][p] = c*drp - s*drq
					d[p][r] = d[r][p]
					d[r][q] = s*drp + c*drq
					d[q][r] = d[r][q]
				}
			}
		}
	}
	eigs := make([]float64, n)
	for i := 0; i < n; i++ {
		eigs[i] = d[i][i]
	}
	return eigs
}

func sdpHKMUniform(state *uint64) float64 {
	*state += 0x9E3779B97F4A7C15
	z := *state
	z = (z ^ (z >> 30)) * 0xBF58476D1CE4E5B9
	z = (z ^ (z >> 27)) * 0x94D049BB133111EB
	z = z ^ (z >> 31)
	return (float64(z>>11) + 0.5) / float64(uint64(1)<<53)
}
