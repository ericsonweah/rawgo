package tensor

import (
	"fmt"
	"math"
)

// ============================================================================
// 4. Forward-Mode Dual & Exact Truncation-Free Second-Order HyperDual Numbers
// ============================================================================

// Dual represents a first-order dual number Real + Eps*epsilon with epsilon^2 = 0.
type Dual struct {
	Real float64 `json:"real"`
	Eps  float64 `json:"eps"`
}

// NewDual constructs a Dual number Real + Eps*epsilon.
func NewDual(realVal, epsVal float64) Dual {
	return Dual{Real: realVal, Eps: epsVal}
}

// ConstDual embeds a constant scalar into the Dual ring (Eps = 0).
func ConstDual(v float64) Dual {
	return Dual{Real: v, Eps: 0}
}

// VarDual seeds an independent scalar variable into the Dual ring (Eps = 1).
func VarDual(v float64) Dual {
	return Dual{Real: v, Eps: 1}
}

func (d Dual) Add(o Dual) Dual      { return Dual{Real: d.Real + o.Real, Eps: d.Eps + o.Eps} }
func (d Dual) Sub(o Dual) Dual      { return Dual{Real: d.Real - o.Real, Eps: d.Eps - o.Eps} }
func (d Dual) Neg() Dual            { return Dual{Real: -d.Real, Eps: -d.Eps} }
func (d Dual) Scale(s float64) Dual { return Dual{Real: d.Real * s, Eps: d.Eps * s} }

func (d Dual) Mul(o Dual) Dual {
	return Dual{
		Real: d.Real * o.Real,
		Eps:  d.Eps*o.Real + d.Real*o.Eps,
	}
}

func (d Dual) Div(o Dual) Dual {
	inv := 1.0 / o.Real
	return Dual{
		Real: d.Real * inv,
		Eps:  (d.Eps*o.Real - d.Real*o.Eps) * inv * inv,
	}
}

func (d Dual) Sin() Dual {
	s, c := math.Sincos(d.Real)
	return Dual{Real: s, Eps: c * d.Eps}
}

func (d Dual) Cos() Dual {
	s, c := math.Sincos(d.Real)
	return Dual{Real: c, Eps: -s * d.Eps}
}

func (d Dual) Exp() Dual {
	e := math.Exp(d.Real)
	return Dual{Real: e, Eps: e * d.Eps}
}

func (d Dual) Log() Dual {
	return Dual{Real: math.Log(d.Real), Eps: d.Eps / d.Real}
}

func (d Dual) Sqrt() Dual {
	s := math.Sqrt(d.Real)
	return Dual{Real: s, Eps: d.Eps / (2.0 * s)}
}

func (d Dual) Tanh() Dual {
	t := math.Tanh(d.Real)
	return Dual{Real: t, Eps: (1.0 - t*t) * d.Eps}
}

func (d Dual) Pow(p float64) Dual {
	if p == 0 {
		return Dual{Real: 1.0, Eps: 0}
	}
	return Dual{
		Real: math.Pow(d.Real, p),
		Eps:  p * math.Pow(d.Real, p-1.0) * d.Eps,
	}
}

func (d Dual) Softplus() Dual {
	val := stableSoftplusScalar(d.Real)
	sig := stableSigmoidScalar(d.Real)
	return Dual{Real: val, Eps: sig * d.Eps}
}

func (d Dual) Sigmoid() Dual {
	sig := stableSigmoidScalar(d.Real)
	return Dual{Real: sig, Eps: sig * (1.0 - sig) * d.Eps}
}

// ForwardGrad computes the exact value and gradient of fn at x using n forward-mode Dual passes.
func ForwardGrad(fn func([]Dual) Dual, x []float64) (float64, []float64, error) {
	if fn == nil {
		return 0, nil, fmt.Errorf("%w: nil Dual objective function", ErrInvalidDimensions)
	}
	if err := validateVector(x, 0); err != nil {
		return 0, nil, err
	}
	n := len(x)
	in := make([]Dual, n)
	for i, v := range x {
		in[i] = Dual{Real: v, Eps: 0}
	}
	grad := make([]float64, n)
	var val float64
	for j := 0; j < n; j++ {
		in[j].Eps = 1.0
		out := fn(in)
		in[j].Eps = 0.0
		if math.IsNaN(out.Real) || math.IsInf(out.Real, 0) || math.IsNaN(out.Eps) || math.IsInf(out.Eps, 0) {
			return 0, nil, ErrNonFiniteInput
		}
		if j == 0 {
			val = out.Real
		}
		grad[j] = out.Eps
	}
	return val, grad, nil
}

// ForwardJacobian computes the exact output vector and m x n Jacobian matrix J[i][j] = df_i/dx_j at x.
func ForwardJacobian(fn func([]Dual) []Dual, x []float64) ([]float64, [][]float64, error) {
	if fn == nil {
		return nil, nil, fmt.Errorf("%w: nil Dual vector function", ErrInvalidDimensions)
	}
	if err := validateVector(x, 0); err != nil {
		return nil, nil, err
	}
	n := len(x)
	in := make([]Dual, n)
	for i, v := range x {
		in[i] = Dual{Real: v, Eps: 0}
	}
	var vals []float64
	var jac [][]float64
	for j := 0; j < n; j++ {
		in[j].Eps = 1.0
		out := fn(in)
		in[j].Eps = 0.0
		if len(out) == 0 {
			return nil, nil, ErrEmptyTensor
		}
		if j == 0 {
			m := len(out)
			vals = make([]float64, m)
			jac = make([][]float64, m)
			for i := 0; i < m; i++ {
				vals[i] = out[i].Real
				jac[i] = make([]float64, n)
			}
		} else if len(out) != len(vals) {
			return nil, nil, ErrShapeMismatch
		}
		for i, o := range out {
			if math.IsNaN(o.Real) || math.IsInf(o.Real, 0) || math.IsNaN(o.Eps) || math.IsInf(o.Eps, 0) {
				return nil, nil, ErrNonFiniteInput
			}
			jac[i][j] = o.Eps
		}
	}
	return vals, jac, nil
}

// HyperDual implements Fike & Alonso (2011) second-order hyper-dual numbers:
//
//	F0 + F1*e1 + F2*e2 + F12*e1*e2   (with e1^2 = e2^2 = 0, e1*e2 != 0).
//
// Because F12 propagates mixed partials algebraically without finite-difference step sizes,
// HyperDualHessian is simultaneously free of truncation error AND subtractive cancellation error.
type HyperDual struct {
	F0  float64 `json:"f0"`
	F1  float64 `json:"f1"`
	F2  float64 `json:"f2"`
	F12 float64 `json:"f12"`
}

// ConstHyperDual embeds a constant scalar into the HyperDual algebra.
func ConstHyperDual(v float64) HyperDual {
	return HyperDual{F0: v}
}

func (h HyperDual) Add(o HyperDual) HyperDual {
	return HyperDual{F0: h.F0 + o.F0, F1: h.F1 + o.F1, F2: h.F2 + o.F2, F12: h.F12 + o.F12}
}

func (h HyperDual) Sub(o HyperDual) HyperDual {
	return HyperDual{F0: h.F0 - o.F0, F1: h.F1 - o.F1, F2: h.F2 - o.F2, F12: h.F12 - o.F12}
}

func (h HyperDual) Neg() HyperDual {
	return HyperDual{F0: -h.F0, F1: -h.F1, F2: -h.F2, F12: -h.F12}
}

func (h HyperDual) Scale(s float64) HyperDual {
	return HyperDual{F0: h.F0 * s, F1: h.F1 * s, F2: h.F2 * s, F12: h.F12 * s}
}

func (h HyperDual) Mul(o HyperDual) HyperDual {
	return HyperDual{
		F0:  h.F0 * o.F0,
		F1:  h.F1*o.F0 + h.F0*o.F1,
		F2:  h.F2*o.F0 + h.F0*o.F2,
		F12: h.F12*o.F0 + h.F1*o.F2 + h.F2*o.F1 + h.F0*o.F12,
	}
}

func applyHyperUnivariate(u HyperDual, g0, gp, gpp float64) HyperDual {
	return HyperDual{
		F0:  g0,
		F1:  gp * u.F1,
		F2:  gp * u.F2,
		F12: gp*u.F12 + gpp*u.F1*u.F2,
	}
}

func (h HyperDual) Recip() HyperDual {
	inv := 1.0 / h.F0
	inv2 := inv * inv
	return applyHyperUnivariate(h, inv, -inv2, 2.0*inv2*inv)
}

func (h HyperDual) Div(o HyperDual) HyperDual {
	return h.Mul(o.Recip())
}

func (h HyperDual) Exp() HyperDual {
	e := math.Exp(h.F0)
	return applyHyperUnivariate(h, e, e, e)
}

func (h HyperDual) Log() HyperDual {
	inv := 1.0 / h.F0
	return applyHyperUnivariate(h, math.Log(h.F0), inv, -inv*inv)
}

func (h HyperDual) Sin() HyperDual {
	s, c := math.Sincos(h.F0)
	return applyHyperUnivariate(h, s, c, -s)
}

func (h HyperDual) Cos() HyperDual {
	s, c := math.Sincos(h.F0)
	return applyHyperUnivariate(h, c, -s, -c)
}

func (h HyperDual) Sqrt() HyperDual {
	s := math.Sqrt(h.F0)
	gp := 1.0 / (2.0 * s)
	gpp := -1.0 / (4.0 * h.F0 * s)
	return applyHyperUnivariate(h, s, gp, gpp)
}

func (h HyperDual) Tanh() HyperDual {
	t := math.Tanh(h.F0)
	sec2 := 1.0 - t*t
	return applyHyperUnivariate(h, t, sec2, -2.0*t*sec2)
}

func (h HyperDual) Pow(p float64) HyperDual {
	if p == 0 {
		return HyperDual{F0: 1.0}
	}
	if p == 1 {
		return h
	}
	g0 := math.Pow(h.F0, p)
	gp := p * math.Pow(h.F0, p-1.0)
	gpp := p * (p - 1.0) * math.Pow(h.F0, p-2.0)
	return applyHyperUnivariate(h, g0, gp, gpp)
}

func (h HyperDual) Softplus() HyperDual {
	val := stableSoftplusScalar(h.F0)
	sig := stableSigmoidScalar(h.F0)
	return applyHyperUnivariate(h, val, sig, sig*(1.0-sig))
}

// HyperDualHessian computes the exact scalar value, gradient vector, and symmetric n x n Hessian
// matrix of fn at x using n*(n+1)/2 truncation-free HyperDual evaluations.
func HyperDualHessian(fn func([]HyperDual) HyperDual, x []float64) (float64, []float64, [][]float64, error) {
	if fn == nil {
		return 0, nil, nil, fmt.Errorf("%w: nil HyperDual objective function", ErrInvalidDimensions)
	}
	if err := validateVector(x, 0); err != nil {
		return 0, nil, nil, err
	}
	n := len(x)
	in := make([]HyperDual, n)
	for i, v := range x {
		in[i] = HyperDual{F0: v}
	}
	grad := make([]float64, n)
	hess := make([][]float64, n)
	for i := 0; i < n; i++ {
		hess[i] = make([]float64, n)
	}

	var val float64
	for i := 0; i < n; i++ {
		// Diagonal entry (i, i): e1 = 1, e2 = 1 on index i
		in[i].F1 = 1.0
		in[i].F2 = 1.0
		diagOut := fn(in)
		in[i].F1 = 0.0
		in[i].F2 = 0.0
		if math.IsNaN(diagOut.F0) || math.IsInf(diagOut.F0, 0) ||
			math.IsNaN(diagOut.F1) || math.IsInf(diagOut.F1, 0) ||
			math.IsNaN(diagOut.F12) || math.IsInf(diagOut.F12, 0) {
			return 0, nil, nil, ErrNonFiniteInput
		}
		if i == 0 {
			val = diagOut.F0
		}
		grad[i] = diagOut.F1
		hess[i][i] = diagOut.F12

		// Strict upper triangle (i < j): e1 = 1 on i, e2 = 1 on j
		for j := i + 1; j < n; j++ {
			in[i].F1 = 1.0
			in[j].F2 = 1.0
			offOut := fn(in)
			in[i].F1 = 0.0
			in[j].F2 = 0.0
			if math.IsNaN(offOut.F12) || math.IsInf(offOut.F12, 0) {
				return 0, nil, nil, ErrNonFiniteInput
			}
			hess[i][j] = offOut.F12
			hess[j][i] = offOut.F12
		}
	}
	return val, grad, hess, nil
}

// ============================================================================
// 5. Reverse-Mode Wengert Tape Extensions & Differentiable Linear Algebra
// ============================================================================

func stableSoftplusScalar(x float64) float64 {
	return math.Max(x, 0) + math.Log1p(math.Exp(-math.Abs(x)))
}

func stableSigmoidScalar(x float64) float64 {
	if x >= 0 {
		z := math.Exp(-x)
		return 1.0 / (1.0 + z)
	}
	z := math.Exp(x)
	return z / (1.0 + z)
}

// Sub performs elementwise subtraction C = A - B (including 2D [rows, cols] - 1D [cols] row broadcasting).
func Sub(a, b *Tensor) (*Tensor, error) {
	if a == nil || b == nil {
		return nil, ErrEmptyTensor
	}
	if sameShape(a.Shape, b.Shape) {
		reqGrad := a.RequiresGrad || b.RequiresGrad
		outData := make([]float64, len(a.Data))
		for i := range a.Data {
			outData[i] = a.Data[i] - b.Data[i]
		}
		out, _ := New(a.Shape, outData, reqGrad)
		out.opName = "Sub"
		if reqGrad {
			out.parents = []*Tensor{a, b}
			out.backwardFn = func(gradOut []float64) {
				if a.RequiresGrad {
					for i, g := range gradOut {
						a.Grad[i] += g
					}
				}
				if b.RequiresGrad {
					for i, g := range gradOut {
						b.Grad[i] -= g
					}
				}
			}
		}
		return out, nil
	}

	if len(a.Shape) == 2 && len(b.Shape) == 1 && a.Shape[1] == b.Shape[0] {
		rows, cols := a.Shape[0], a.Shape[1]
		reqGrad := a.RequiresGrad || b.RequiresGrad
		outData := make([]float64, len(a.Data))
		for r := 0; r < rows; r++ {
			for c := 0; c < cols; c++ {
				outData[r*cols+c] = a.Data[r*cols+c] - b.Data[c]
			}
		}
		out, _ := New(a.Shape, outData, reqGrad)
		out.opName = "SubBias"
		if reqGrad {
			out.parents = []*Tensor{a, b}
			out.backwardFn = func(gradOut []float64) {
				if a.RequiresGrad {
					for i, g := range gradOut {
						a.Grad[i] += g
					}
				}
				if b.RequiresGrad {
					for r := 0; r < rows; r++ {
						for c := 0; c < cols; c++ {
							b.Grad[c] -= gradOut[r*cols+c]
						}
					}
				}
			}
		}
		return out, nil
	}
	return nil, ErrShapeMismatch
}

// Neg computes elementwise negation -X on the reverse-mode Wengert tape.
func Neg(x *Tensor) *Tensor {
	outData := make([]float64, len(x.Data))
	for i, v := range x.Data {
		outData[i] = -v
	}
	out, _ := New(x.Shape, outData, x.RequiresGrad)
	out.opName = "Neg"
	if x.RequiresGrad {
		out.parents = []*Tensor{x}
		out.backwardFn = func(gradOut []float64) {
			for i, g := range gradOut {
				x.Grad[i] -= g
			}
		}
	}
	return out
}

// Scale multiplies X elementwise by scalar alpha on the reverse-mode Wengert tape.
func Scale(x *Tensor, alpha float64) *Tensor {
	outData := make([]float64, len(x.Data))
	for i, v := range x.Data {
		outData[i] = v * alpha
	}
	out, _ := New(x.Shape, outData, x.RequiresGrad)
	out.opName = "Scale"
	if x.RequiresGrad {
		out.parents = []*Tensor{x}
		out.backwardFn = func(gradOut []float64) {
			for i, g := range gradOut {
				x.Grad[i] += g * alpha
			}
		}
	}
	return out
}

// Div computes elementwise division A / B on the reverse-mode Wengert tape.
func Div(a, b *Tensor) (*Tensor, error) {
	if a == nil || b == nil {
		return nil, ErrEmptyTensor
	}
	if !sameShape(a.Shape, b.Shape) {
		return nil, ErrShapeMismatch
	}
	outData := make([]float64, len(a.Data))
	for i := range a.Data {
		if b.Data[i] == 0 {
			return nil, ErrDomain
		}
		outData[i] = a.Data[i] / b.Data[i]
	}
	reqGrad := a.RequiresGrad || b.RequiresGrad
	out, _ := New(a.Shape, outData, reqGrad)
	out.opName = "Div"
	if reqGrad {
		out.parents = []*Tensor{a, b}
		out.backwardFn = func(gradOut []float64) {
			if a.RequiresGrad {
				for i, g := range gradOut {
					a.Grad[i] += g / b.Data[i]
				}
			}
			if b.RequiresGrad {
				for i, g := range gradOut {
					b.Grad[i] -= g * a.Data[i] / (b.Data[i] * b.Data[i])
				}
			}
		}
	}
	return out, nil
}

// Sum reduces X to a [1]-shaped scalar Tensor summing all elements.
func Sum(x *Tensor) *Tensor {
	s := 0.0
	for _, v := range x.Data {
		s += v
	}
	out, _ := New([]int{1}, []float64{s}, x.RequiresGrad)
	out.opName = "Sum"
	if x.RequiresGrad {
		out.parents = []*Tensor{x}
		out.backwardFn = func(gradOut []float64) {
			g := gradOut[0]
			for i := range x.Grad {
				x.Grad[i] += g
			}
		}
	}
	return out
}

// TensorMean reduces X to a [1]-shaped scalar Tensor equal to the arithmetic mean of X.
func TensorMean(x *Tensor) *Tensor {
	n := float64(len(x.Data))
	s := 0.0
	for _, v := range x.Data {
		s += v
	}
	out, _ := New([]int{1}, []float64{s / n}, x.RequiresGrad)
	out.opName = "Mean"
	if x.RequiresGrad {
		out.parents = []*Tensor{x}
		out.backwardFn = func(gradOut []float64) {
			g := gradOut[0] / n
			for i := range x.Grad {
				x.Grad[i] += g
			}
		}
	}
	return out
}

// Mean reduces t to a [1]-shaped scalar Tensor equal to the arithmetic mean of t.
func (t *Tensor) Mean() *Tensor {
	return TensorMean(t)
}

// Transpose transposes a 2D [M, N] Tensor into [N, M] on the reverse-mode Wengert tape.
func Transpose(x *Tensor) (*Tensor, error) {
	if x == nil || len(x.Shape) != 2 {
		return nil, fmt.Errorf("%w: Transpose requires 2D tensor", ErrShapeMismatch)
	}
	M, N := x.Shape[0], x.Shape[1]
	outData := make([]float64, M*N)
	for i := 0; i < M; i++ {
		for j := 0; j < N; j++ {
			outData[j*M+i] = x.Data[i*N+j]
		}
	}
	out, _ := New([]int{N, M}, outData, x.RequiresGrad)
	out.opName = "Transpose"
	if x.RequiresGrad {
		out.parents = []*Tensor{x}
		out.backwardFn = func(gradOut []float64) {
			for i := 0; i < M; i++ {
				for j := 0; j < N; j++ {
					x.Grad[i*N+j] += gradOut[j*M+i]
				}
			}
		}
	}
	return out, nil
}

// Exp computes elementwise exp(X) on the reverse-mode Wengert tape.
func Exp(x *Tensor) *Tensor {
	outData := make([]float64, len(x.Data))
	for i, v := range x.Data {
		outData[i] = math.Exp(v)
	}
	out, _ := New(x.Shape, outData, x.RequiresGrad)
	out.opName = "Exp"
	if x.RequiresGrad {
		out.parents = []*Tensor{x}
		out.backwardFn = func(gradOut []float64) {
			for i, g := range gradOut {
				x.Grad[i] += g * outData[i]
			}
		}
	}
	return out
}

// Log computes elementwise natural logarithm ln(X) on the reverse-mode Wengert tape.
func Log(x *Tensor) (*Tensor, error) {
	if x == nil {
		return nil, ErrEmptyTensor
	}
	outData := make([]float64, len(x.Data))
	for i, v := range x.Data {
		if v <= 0 || math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, ErrDomain
		}
		outData[i] = math.Log(v)
	}
	out, _ := New(x.Shape, outData, x.RequiresGrad)
	out.opName = "Log"
	if x.RequiresGrad {
		out.parents = []*Tensor{x}
		out.backwardFn = func(gradOut []float64) {
			for i, g := range gradOut {
				x.Grad[i] += g / x.Data[i]
			}
		}
	}
	return out, nil
}

// Tanh computes elementwise hyperbolic tangent tanh(X) on the reverse-mode Wengert tape.
func Tanh(x *Tensor) *Tensor {
	outData := make([]float64, len(x.Data))
	for i, v := range x.Data {
		outData[i] = math.Tanh(v)
	}
	out, _ := New(x.Shape, outData, x.RequiresGrad)
	out.opName = "Tanh"
	if x.RequiresGrad {
		out.parents = []*Tensor{x}
		out.backwardFn = func(gradOut []float64) {
			for i, g := range gradOut {
				t := outData[i]
				x.Grad[i] += g * (1.0 - t*t)
			}
		}
	}
	return out
}

// Softplus computes numerically stable elementwise ln(1 + exp(X)) on the reverse-mode Wengert tape.
func Softplus(x *Tensor) *Tensor {
	outData := make([]float64, len(x.Data))
	for i, v := range x.Data {
		outData[i] = stableSoftplusScalar(v)
	}
	out, _ := New(x.Shape, outData, x.RequiresGrad)
	out.opName = "Softplus"
	if x.RequiresGrad {
		out.parents = []*Tensor{x}
		out.backwardFn = func(gradOut []float64) {
			for i, g := range gradOut {
				x.Grad[i] += g * stableSigmoidScalar(x.Data[i])
			}
		}
	}
	return out
}

// LogSumExp computes numerically stable [1]-shaped scalar ln(sum_i exp(X_i)) with exact Softmax pullback.
func LogSumExp(x *Tensor) *Tensor {
	maxVal := -math.MaxFloat64
	for _, v := range x.Data {
		if v > maxVal {
			maxVal = v
		}
	}
	sumExp := 0.0
	exps := make([]float64, len(x.Data))
	for i, v := range x.Data {
		e := math.Exp(v - maxVal)
		exps[i] = e
		sumExp += e
	}
	lse := maxVal + math.Log(sumExp)
	out, _ := New([]int{1}, []float64{lse}, x.RequiresGrad)
	out.opName = "LogSumExp"
	if x.RequiresGrad {
		out.parents = []*Tensor{x}
		out.backwardFn = func(gradOut []float64) {
			scale := gradOut[0] / sumExp
			for i, e := range exps {
				x.Grad[i] += scale * e
			}
		}
	}
	return out
}

// LinearSolve solves A X = B on the reverse-mode Wengert tape using PA = LU partial-pivoting
// factorization and implicit adjoint differentiation:
//
//	v = A^{-T} grad_X,   grad_B += v,   grad_A -= v X^T
//
// This avoids recording O(N^3) scalar pivot/elimination operations on the tape and reuses the
// factored LU decomposition directly during Backward(). Supports A of shape [N, N] and B of shape
// [N] (1D vector) or [N, K] (2D multi-RHS matrix).
func LinearSolve(A, b *Tensor) (*Tensor, error) {
	if A == nil || b == nil {
		return nil, ErrEmptyTensor
	}
	if len(A.Shape) != 2 || A.Shape[0] != A.Shape[1] {
		return nil, fmt.Errorf("%w: LinearSolve requires square 2D matrix A, got %v", ErrShapeMismatch, A.Shape)
	}
	n := A.Shape[0]
	if n > MaxMatrixDim {
		return nil, ErrDimensionExceedsMax
	}

	isVec := false
	kCols := 1
	switch len(b.Shape) {
	case 1:
		if b.Shape[0] != n {
			return nil, fmt.Errorf("%w: LinearSolve RHS length %d != %d", ErrShapeMismatch, b.Shape[0], n)
		}
		isVec = true
	case 2:
		if b.Shape[0] != n {
			return nil, fmt.Errorf("%w: LinearSolve RHS rows %d != %d", ErrShapeMismatch, b.Shape[0], n)
		}
		kCols = b.Shape[1]
	default:
		return nil, fmt.Errorf("%w: LinearSolve RHS must be 1D or 2D, got %v", ErrShapeMismatch, b.Shape)
	}

	matA := make([][]float64, n)
	for i := 0; i < n; i++ {
		matA[i] = make([]float64, n)
		copy(matA[i], A.Data[i*n:(i+1)*n])
	}
	lu, err := DecomposeLU(matA)
	if err != nil {
		return nil, err
	}

	outData := make([]float64, n*kCols)
	if isVec {
		sol, _, sErr := lu.Solve(b.Data)
		if sErr != nil {
			return nil, sErr
		}
		copy(outData, sol)
	} else {
		colBuf := make([]float64, n)
		for col := 0; col < kCols; col++ {
			for i := 0; i < n; i++ {
				colBuf[i] = b.Data[i*kCols+col]
			}
			sol, _, sErr := lu.Solve(colBuf)
			if sErr != nil {
				return nil, sErr
			}
			for i := 0; i < n; i++ {
				outData[i*kCols+col] = sol[i]
			}
		}
	}

	reqGrad := A.RequiresGrad || b.RequiresGrad
	outShape := []int{n, kCols}
	if isVec {
		outShape = []int{n}
	}
	out, _ := New(outShape, outData, reqGrad)
	out.opName = "LinearSolve"
	if reqGrad {
		xSaved := make([]float64, len(outData))
		copy(xSaved, outData)
		out.parents = []*Tensor{A, b}
		out.backwardFn = func(gradOut []float64) {
			if isVec {
				v := lu.solveTransposeRaw(gradOut)
				if b.RequiresGrad {
					for i := 0; i < n; i++ {
						b.Grad[i] += v[i]
					}
				}
				if A.RequiresGrad {
					for i := 0; i < n; i++ {
						vi := v[i]
						rowOff := i * n
						for j := 0; j < n; j++ {
							A.Grad[rowOff+j] -= vi * xSaved[j]
						}
					}
				}
				return
			}

			gCol := make([]float64, n)
			for col := 0; col < kCols; col++ {
				for i := 0; i < n; i++ {
					gCol[i] = gradOut[i*kCols+col]
				}
				v := lu.solveTransposeRaw(gCol)
				if b.RequiresGrad {
					for i := 0; i < n; i++ {
						b.Grad[i*kCols+col] += v[i]
					}
				}
				if A.RequiresGrad {
					for i := 0; i < n; i++ {
						vi := v[i]
						rowOff := i * n
						for j := 0; j < n; j++ {
							A.Grad[rowOff+j] -= vi * xSaved[j*kCols+col]
						}
					}
				}
			}
		}
	}
	return out, nil
}

// CholeskyLogDet computes the [1]-shaped scalar ln(det(S)) of symmetric positive-definite [N, N]
// matrix S via Cholesky factorization S = L L^T, with exact implicit pullback grad_S += gradOut * S^{-1}.
func CholeskyLogDet(S *Tensor) (*Tensor, error) {
	if S == nil {
		return nil, ErrEmptyTensor
	}
	if len(S.Shape) != 2 || S.Shape[0] != S.Shape[1] {
		return nil, fmt.Errorf("%w: CholeskyLogDet requires square 2D SPD tensor, got %v", ErrShapeMismatch, S.Shape)
	}
	n := S.Shape[0]
	matS := make([][]float64, n)
	for i := 0; i < n; i++ {
		matS[i] = make([]float64, n)
		copy(matS[i], S.Data[i*n:(i+1)*n])
	}
	chol, err := DecomposeCholesky(matS)
	if err != nil {
		return nil, err
	}
	logDet := chol.LogAbsDet()
	out, _ := New([]int{1}, []float64{logDet}, S.RequiresGrad)
	out.opName = "CholeskyLogDet"
	if S.RequiresGrad {
		out.parents = []*Tensor{S}
		out.backwardFn = func(gradOut []float64) {
			g := gradOut[0]
			if g == 0 {
				return
			}
			unit := make([]float64, n)
			for col := 0; col < n; col++ {
				unit[col] = 1.0
				invCol := chol.solveRaw(unit)
				unit[col] = 0.0
				for row := 0; row < n; row++ {
					S.Grad[row*n+col] += g * invCol[row]
				}
			}
		}
	}
	return out, nil
}

// QuadraticForm computes the [1]-shaped scalar x^T A x = sum_{i,j} x_i A_{ij} x_j for 1D [N] vector x
// and 2D [N, N] matrix A with exact gradients grad_x = (A + A^T) x and grad_A = x x^T.
func QuadraticForm(x, A *Tensor) (*Tensor, error) {
	if x == nil || A == nil {
		return nil, ErrEmptyTensor
	}
	if len(x.Shape) != 1 || len(A.Shape) != 2 || A.Shape[0] != A.Shape[1] || A.Shape[0] != x.Shape[0] {
		return nil, fmt.Errorf("%w: QuadraticForm expects x [N] and A [N, N], got %v and %v", ErrShapeMismatch, x.Shape, A.Shape)
	}
	n := x.Shape[0]
	val := 0.0
	for i := 0; i < n; i++ {
		xi := x.Data[i]
		rowOff := i * n
		rowDot := 0.0
		for j := 0; j < n; j++ {
			rowDot += A.Data[rowOff+j] * x.Data[j]
		}
		val += xi * rowDot
	}
	reqGrad := x.RequiresGrad || A.RequiresGrad
	out, _ := New([]int{1}, []float64{val}, reqGrad)
	out.opName = "QuadraticForm"
	if reqGrad {
		out.parents = []*Tensor{x, A}
		out.backwardFn = func(gradOut []float64) {
			g := gradOut[0]
			if x.RequiresGrad {
				for i := 0; i < n; i++ {
					acc := 0.0
					for j := 0; j < n; j++ {
						acc += (A.Data[i*n+j] + A.Data[j*n+i]) * x.Data[j]
					}
					x.Grad[i] += g * acc
				}
			}
			if A.RequiresGrad {
				for i := 0; i < n; i++ {
					gxi := g * x.Data[i]
					rowOff := i * n
					for j := 0; j < n; j++ {
						A.Grad[rowOff+j] += gxi * x.Data[j]
					}
				}
			}
		}
	}
	return out, nil
}
