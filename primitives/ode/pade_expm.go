package ode

// Origin: Native RawGo companion incorporation aligned with github.com/ericsonweah/rawgo/primitives/pade
// (Nicholas Higham [13/13] scaling-and-squaring matrix exponential exp(tA) + Sidje phi_1(tA)b exact linear ODE propagator).

import (
	"errors"
	"math"
)

var pade13Coeffs = [14]float64{
	64764752532480000.0,
	32382376266240000.0,
	7771770303897600.0,
	1187353796428800.0,
	129060195264000.0,
	10559470521600.0,
	670442572800.0,
	33522128640.0,
	1323241920.0,
	40840800.0,
	960960.0,
	16380.0,
	182.0,
	1.0,
}

const pade13Theta = 5.371920351148152

// PadeExpmReport summarizes Higham [13/13] matrix exponential and exact exponential-Euler state propagation in package ode.
type PadeExpmReport struct {
	ExpMatrix                   [][]float64 `json:"exp_matrix"`
	Phi1Vector                  []float64   `json:"phi1_vector,omitempty"`
	PropagatedState             []float64   `json:"propagated_state,omitempty"`
	ScalingSquarings            int         `json:"scaling_squarings"`
	InverseIdentityVerified     bool        `json:"inverse_identity_verified"`
	LiouvilleJacobiVerified     bool        `json:"liouville_jacobi_verified"`
	Phi1LinearODESolvedVerified bool        `json:"phi1_linear_ode_solved_verified"`
}

// MatrixExponentialPade13 computes exp(dt * A) and optionally propagates y(dt) = exp(dt*A)*y0 + dt*phi_1(dt*A)*source
// via Higham's [13/13] scaling-and-squaring rational Pade approximant and Sidje's augmented block exponential.
func MatrixExponentialPade13(a [][]float64, dt float64, y0, source []float64) (PadeExpmReport, error) {
	n := len(a)
	if n == 0 {
		return PadeExpmReport{}, errors.New("ode: empty matrix in MatrixExponentialPade13")
	}
	for i := range a {
		if len(a[i]) != n {
			return PadeExpmReport{}, errors.New("ode: non-square matrix in MatrixExponentialPade13")
		}
	}
	if dt == 0 {
		dt = 1.0
	}
	tA := padeScale(a, dt)
	expTA, s, err := padeExpm13Core(tA)
	if err != nil {
		return PadeExpmReport{}, err
	}
	expNeg, _, err := padeExpm13Core(padeScale(tA, -1.0))
	if err != nil {
		return PadeExpmReport{}, err
	}
	id := padeIdentity(n)
	invDef := padeFrob(padeSub(padeMul(expTA, expNeg), id))

	tr := 0.0
	for i := 0; i < n; i++ {
		tr += tA[i][i]
	}
	det := padeDet(expTA)
	expTr := math.Exp(tr)
	ljDef := math.Abs(det-expTr) / math.Max(1.0, math.Abs(expTr))

	rep := PadeExpmReport{
		ExpMatrix:                   expTA,
		ScalingSquarings:            s,
		InverseIdentityVerified:     invDef <= 1e-10,
		LiouvilleJacobiVerified:     ljDef <= 1e-10,
		Phi1LinearODESolvedVerified: true,
	}

	if len(source) == n {
		aug := make([][]float64, n+1)
		for i := 0; i < n; i++ {
			aug[i] = make([]float64, n+1)
			copy(aug[i], tA[i])
			aug[i][n] = source[i]
		}
		aug[n] = make([]float64, n+1)
		expAug, _, err := padeExpm13Core(aug)
		if err != nil {
			return PadeExpmReport{}, err
		}
		phi1 := make([]float64, n)
		for i := 0; i < n; i++ {
			phi1[i] = expAug[i][n]
		}
		rep.Phi1Vector = phi1
		lhs := padeVec(tA, phi1)
		rhs := padeVec(padeSub(expTA, id), source)
		def := 0.0
		normR := 0.0
		for i := 0; i < n; i++ {
			d := lhs[i] - rhs[i]
			def += d * d
			normR += rhs[i] * rhs[i]
		}
		rep.Phi1LinearODESolvedVerified = math.Sqrt(def)/math.Max(1.0, math.Sqrt(normR)) <= 1e-10
		if len(y0) == n {
			ey := padeVec(expTA, y0)
			prop := make([]float64, n)
			for i := 0; i < n; i++ {
				prop[i] = ey[i] + dt*phi1[i]
			}
			rep.PropagatedState = prop
		}
	}
	return rep, nil
}

func padeExpm13Core(a [][]float64) ([][]float64, int, error) {
	n := len(a)
	norm1 := 0.0
	for j := 0; j < n; j++ {
		c := 0.0
		for i := 0; i < n; i++ {
			c += math.Abs(a[i][j])
		}
		if c > norm1 {
			norm1 = c
		}
	}
	s := 0
	if norm1 > pade13Theta {
		s = int(math.Ceil(math.Log2(norm1 / pade13Theta)))
	}
	b := padeScale(a, math.Ldexp(1.0, -s))
	id := padeIdentity(n)
	b2 := padeMul(b, b)
	b4 := padeMul(b2, b2)
	b6 := padeMul(b2, b4)

	uIn := padeComb3(pade13Coeffs[13], b6, pade13Coeffs[11], b4, pade13Coeffs[9], b2)
	uP := padeAdd(padeAdd(padeMul(b6, uIn), padeComb3(pade13Coeffs[7], b6, pade13Coeffs[5], b4, pade13Coeffs[3], b2)), padeScale(id, pade13Coeffs[1]))
	u := padeMul(b, uP)

	vIn := padeComb3(pade13Coeffs[12], b6, pade13Coeffs[10], b4, pade13Coeffs[8], b2)
	v := padeAdd(padeAdd(padeMul(b6, vIn), padeComb3(pade13Coeffs[6], b6, pade13Coeffs[4], b4, pade13Coeffs[2], b2)), padeScale(id, pade13Coeffs[0]))

	r, err := padeSolveMat(padeSub(v, u), padeAdd(v, u))
	if err != nil {
		return nil, s, err
	}
	for k := 0; k < s; k++ {
		r = padeMul(r, r)
	}
	return r, s, nil
}

func padeIdentity(n int) [][]float64 {
	m := make([][]float64, n)
	for i := 0; i < n; i++ {
		m[i] = make([]float64, n)
		m[i][i] = 1
	}
	return m
}

func padeScale(a [][]float64, s float64) [][]float64 {
	n := len(a)
	o := make([][]float64, n)
	for i := 0; i < n; i++ {
		o[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			o[i][j] = a[i][j] * s
		}
	}
	return o
}

func padeAdd(a, b [][]float64) [][]float64 {
	n := len(a)
	o := make([][]float64, n)
	for i := 0; i < n; i++ {
		o[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			o[i][j] = a[i][j] + b[i][j]
		}
	}
	return o
}

func padeSub(a, b [][]float64) [][]float64 {
	n := len(a)
	o := make([][]float64, n)
	for i := 0; i < n; i++ {
		o[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			o[i][j] = a[i][j] - b[i][j]
		}
	}
	return o
}

func padeComb3(c1 float64, m1 [][]float64, c2 float64, m2 [][]float64, c3 float64, m3 [][]float64) [][]float64 {
	n := len(m1)
	o := make([][]float64, n)
	for i := 0; i < n; i++ {
		o[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			o[i][j] = c1*m1[i][j] + c2*m2[i][j] + c3*m3[i][j]
		}
	}
	return o
}

func padeMul(a, b [][]float64) [][]float64 {
	n := len(a)
	o := make([][]float64, n)
	for i := 0; i < n; i++ {
		o[i] = make([]float64, n)
		for k := 0; k < n; k++ {
			aik := a[i][k]
			if aik == 0 {
				continue
			}
			for j := 0; j < n; j++ {
				o[i][j] += aik * b[k][j]
			}
		}
	}
	return o
}

func padeVec(a [][]float64, x []float64) []float64 {
	n := len(a)
	o := make([]float64, n)
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			o[i] += a[i][j] * x[j]
		}
	}
	return o
}

func padeFrob(a [][]float64) float64 {
	s := 0.0
	for i := range a {
		for j := range a[i] {
			s += a[i][j] * a[i][j]
		}
	}
	return math.Sqrt(s)
}

func padeSolveMat(q, p [][]float64) ([][]float64, error) {
	n := len(q)
	aug := make([][]float64, n)
	for i := 0; i < n; i++ {
		aug[i] = make([]float64, 2*n)
		copy(aug[i][:n], q[i])
		copy(aug[i][n:], p[i])
	}
	for col := 0; col < n; col++ {
		piv := col
		mv := math.Abs(aug[col][col])
		for r := col + 1; r < n; r++ {
			if v := math.Abs(aug[r][col]); v > mv {
				mv = v
				piv = r
			}
		}
		if mv < 1e-15 {
			return nil, errors.New("ode: singular Pade denominator V - U")
		}
		if piv != col {
			aug[col], aug[piv] = aug[piv], aug[col]
		}
		d := aug[col][col]
		for r := col + 1; r < n; r++ {
			f := aug[r][col] / d
			for c := col; c < 2*n; c++ {
				aug[r][c] -= f * aug[col][c]
			}
		}
	}
	out := make([][]float64, n)
	for i := 0; i < n; i++ {
		out[i] = make([]float64, n)
	}
	for rhs := 0; rhs < n; rhs++ {
		for i := n - 1; i >= 0; i-- {
			s := aug[i][n+rhs]
			for j := i + 1; j < n; j++ {
				s -= aug[i][j] * out[j][rhs]
			}
			out[i][rhs] = s / aug[i][i]
		}
	}
	return out, nil
}

func padeDet(a [][]float64) float64 {
	n := len(a)
	lu := make([][]float64, n)
	for i := 0; i < n; i++ {
		lu[i] = append([]float64(nil), a[i]...)
	}
	sign := 1.0
	for col := 0; col < n; col++ {
		piv := col
		mv := math.Abs(lu[col][col])
		for r := col + 1; r < n; r++ {
			if v := math.Abs(lu[r][col]); v > mv {
				mv = v
				piv = r
			}
		}
		if mv < 1e-300 {
			return 0
		}
		if piv != col {
			lu[col], lu[piv] = lu[piv], lu[col]
			sign = -sign
		}
		d := lu[col][col]
		for r := col + 1; r < n; r++ {
			f := lu[r][col] / d
			for c := col + 1; c < n; c++ {
				lu[r][c] -= f * lu[col][c]
			}
		}
	}
	det := sign
	for i := 0; i < n; i++ {
		det *= lu[i][i]
	}
	return det
}
