package tucker

import (
	"errors"
	"fmt"
	"math"
	"sort"
)

// Version identifies the release version of the tucker primitive.
const Version = "v0.2.0"

var (
	// ErrInvalidTT indicates malformed Tensor-Train dimensions, ranks, or core lengths.
	ErrInvalidTT = errors.New("tucker: invalid tensor-train dimensions, ranks, or cores")
	// ErrInvalidTTOperator indicates malformed Matrix-Product Operator (TT-Matrix) dimensions or cores.
	ErrInvalidTTOperator = errors.New("tucker: invalid tensor-train operator dimensions or cores")
	// ErrSingularLocalALS indicates a singular local linear system during TT-ALS optimization.
	ErrSingularLocalALS = errors.New("tucker: singular local linear system in TT-ALS")
)

// TTTensor represents an order-d tensor X in R^{n_1 x ... x n_d} in Oseledets (2011)
// Tensor-Train (Matrix-Product State) format:
//
//	X(i_1, ..., i_d) = G_1(:, i_1, :) * G_2(:, i_2, :) * ... * G_d(:, i_d, :)
//
// where Cores[k] stores G_{k+1} in R^{Ranks[k] x Dims[k] x Ranks[k+1]} in flat row-major order
// idx(alpha, i, beta) = (alpha*Dims[k] + i)*Ranks[k+1] + beta, with Ranks[0] = Ranks[d] = 1.
type TTTensor struct {
	Dims  []int       `json:"dims"`
	Ranks []int       `json:"ranks"`
	Cores [][]float64 `json:"cores"`
}

// Validate checks structural invariants of the Tensor-Train representation.
func (t *TTTensor) Validate() error {
	if t == nil || len(t.Dims) == 0 || len(t.Ranks) != len(t.Dims)+1 || len(t.Cores) != len(t.Dims) {
		return ErrInvalidTT
	}
	d := len(t.Dims)
	if t.Ranks[0] != 1 || t.Ranks[d] != 1 {
		return ErrInvalidTT
	}
	for k := 0; k < d; k++ {
		if t.Dims[k] <= 0 || t.Ranks[k] <= 0 || t.Ranks[k+1] <= 0 {
			return ErrInvalidTT
		}
		if len(t.Cores[k]) != t.Ranks[k]*t.Dims[k]*t.Ranks[k+1] {
			return ErrInvalidTT
		}
	}
	return nil
}

// Clone returns a deep copy of the TTTensor.
func (t *TTTensor) Clone() *TTTensor {
	if t == nil {
		return nil
	}
	cores := make([][]float64, len(t.Cores))
	for k, c := range t.Cores {
		cores[k] = append([]float64(nil), c...)
	}
	return &TTTensor{
		Dims:  append([]int(nil), t.Dims...),
		Ranks: append([]int(nil), t.Ranks...),
		Cores: cores,
	}
}

// Order returns the tensor order d.
func (t *TTTensor) Order() int {
	if t == nil {
		return 0
	}
	return len(t.Dims)
}

// MaxRank returns max_k Ranks[k].
func (t *TTTensor) MaxRank() int {
	m := 0
	for _, r := range t.Ranks {
		if r > m {
			m = r
		}
	}
	return m
}

// StorageElements returns the total number of float64 parameters stored across all TT cores.
func (t *TTTensor) StorageElements() int {
	total := 0
	for _, c := range t.Cores {
		total += len(c)
	}
	return total
}

// DenseElements returns prod_{k=1}^d n_k as float64 (safe against int64 overflow in high d).
func (t *TTTensor) DenseElements() float64 {
	if t == nil || len(t.Dims) == 0 {
		return 0
	}
	prod := 1.0
	for _, n := range t.Dims {
		prod *= float64(n)
	}
	return prod
}

// CompressionRatio returns DenseElements() / StorageElements().
func (t *TTTensor) CompressionRatio() float64 {
	s := t.StorageElements()
	if s == 0 {
		return 0
	}
	return t.DenseElements() / float64(s)
}

// EvalEntry evaluates X(indices[0], ..., indices[d-1]) in O(d * r^2) operations without forming the dense tensor.
func (t *TTTensor) EvalEntry(indices []int) float64 {
	if err := t.Validate(); err != nil || len(indices) != len(t.Dims) {
		return math.NaN()
	}
	d := len(t.Dims)
	vec := []float64{1.0}
	for k := 0; k < d; k++ {
		ik := indices[k]
		nk := t.Dims[k]
		if ik < 0 || ik >= nk {
			return math.NaN()
		}
		rk := t.Ranks[k]
		rk1 := t.Ranks[k+1]
		core := t.Cores[k]
		next := make([]float64, rk1)
		for a := 0; a < rk; a++ {
			va := vec[a]
			if va == 0 {
				continue
			}
			row := core[(a*nk+ik)*rk1 : (a*nk+ik+1)*rk1]
			for b := 0; b < rk1; b++ {
				next[b] += va * row[b]
			}
		}
		vec = next
	}
	return vec[0]
}

// ToDense materializes the full prod_k n_k row-major dense tensor (intended for moderate dimensions in tests).
func (t *TTTensor) ToDense() ([]float64, error) {
	if err := t.Validate(); err != nil {
		return nil, err
	}
	cur := []float64{1.0} // shape 1 x 1
	leftProd := 1
	for k := 0; k < len(t.Dims); k++ {
		rk := t.Ranks[k]
		nk := t.Dims[k]
		rk1 := t.Ranks[k+1]
		// cur has shape leftProd x rk; Cores[k] viewed as rk x (nk * rk1)
		next := make([]float64, leftProd*nk*rk1)
		cols := nk * rk1
		core := t.Cores[k]
		for i := 0; i < leftProd; i++ {
			outRow := next[i*cols : (i+1)*cols]
			curRow := cur[i*rk : (i+1)*rk]
			for a := 0; a < rk; a++ {
				va := curRow[a]
				if va == 0 {
					continue
				}
				cRow := core[a*cols : (a+1)*cols]
				for j := 0; j < cols; j++ {
					outRow[j] += va * cRow[j]
				}
			}
		}
		cur = next
		leftProd *= nk
	}
	return cur, nil
}

// ---------------------------------------------------------------------------
// Machine-Precision Householder Thin QR & One-Sided Hestenes-Jacobi Thin SVD
// ---------------------------------------------------------------------------

// thinQR factorizes row-major A (m x n) into Q (m x k, Q^T Q = I_k) and R (k x n) where k = min(m, n)
// in O(m * n * k) flops and O(m * k) memory via backward Householder accumulation (never forming m x m Qfull).
func thinQR(A []float64, m, n int) (Q, R []float64, k int) {
	k = m
	if n < k {
		k = n
	}
	W := append([]float64(nil), A...)
	uVecs := make([][]float64, k)

	for j := 0; j < k; j++ {
		var normSq float64
		for i := j; i < m; i++ {
			v := W[i*n+j]
			normSq += v * v
		}
		normX := math.Sqrt(normSq)
		if normX <= 1e-300 {
			continue
		}
		x0 := W[j*n+j]
		alpha := -math.Copysign(normX, x0)
		uj := make([]float64, m-j)
		uj[0] = x0 - alpha
		vSq := uj[0] * uj[0]
		for i := j + 1; i < m; i++ {
			vi := W[i*n+j]
			uj[i-j] = vi
			vSq += vi * vi
		}
		if vSq <= 1e-300 {
			continue
		}
		invV := 1.0 / math.Sqrt(vSq)
		for idx := range uj {
			uj[idx] *= invV
		}
		uVecs[j] = uj

		// W[j:m, j:n] -= 2 * uj * (uj^T * W[j:m, j:n])
		for c := j; c < n; c++ {
			var dot float64
			for i := j; i < m; i++ {
				dot += uj[i-j] * W[i*n+c]
			}
			twoDot := 2.0 * dot
			for i := j; i < m; i++ {
				W[i*n+c] -= twoDot * uj[i-j]
			}
		}
	}

	Q = make([]float64, m*k)
	for i := 0; i < k; i++ {
		Q[i*k+i] = 1.0
	}
	for j := k - 1; j >= 0; j-- {
		uj := uVecs[j]
		if uj == nil {
			continue
		}
		for c := j; c < k; c++ {
			var dot float64
			for i := j; i < m; i++ {
				dot += uj[i-j] * Q[i*k+c]
			}
			twoDot := 2.0 * dot
			for i := j; i < m; i++ {
				Q[i*k+c] -= twoDot * uj[i-j]
			}
		}
	}

	R = make([]float64, k*n)
	for i := 0; i < k; i++ {
		copy(R[i*n:(i+1)*n], W[i*n:(i+1)*n])
	}
	return Q, R, k
}

func transposeFlat(A []float64, m, n int) []float64 {
	out := make([]float64, n*m)
	for i := 0; i < m; i++ {
		row := A[i*n : (i+1)*n]
		for j := 0; j < n; j++ {
			out[j*m+i] = row[j]
		}
	}
	return out
}

func matMulFlat(A []float64, m, k int, B []float64, n int) []float64 {
	C := make([]float64, m*n)
	for i := 0; i < m; i++ {
		aRow := A[i*k : (i+1)*k]
		cRow := C[i*n : (i+1)*n]
		for p := 0; p < k; p++ {
			ap := aRow[p]
			if ap == 0 {
				continue
			}
			bRow := B[p*n : (p+1)*n]
			for j := 0; j < n; j++ {
				cRow[j] += ap * bRow[j]
			}
		}
	}
	return C
}

// thinSVD computes the thin Singular Value Decomposition A = U * diag(S) * Vt of row-major A (m x n),
// where k = min(m, n), U is m x k, S has length k (descending >= 0), and Vt is k x n.
// Uses Householder QR reduction + One-Sided Hestenes-Jacobi column orthogonalization (never forming A^T*A)
// to preserve full 15-digit accuracy down to tiny singular values.
func thinSVD(A []float64, m, n int) (U, S, Vt []float64, k int) {
	if m < n {
		AT := transposeFlat(A, m, n)
		uT, s, vtT, kk := thinSVD(AT, n, m)
		// A^T = uT * diag(s) * vtT  =>  A = vtT^T * diag(s) * uT^T
		return transposeFlat(vtT, kk, m), s, transposeFlat(uT, n, kk), kk
	}

	k = n
	var Q0, R0 []float64
	if m > n {
		Q0, R0, _ = thinQR(A, m, n)
	} else {
		R0 = append([]float64(nil), A...)
	}

	// Store R0 (n x n) and V (n x n) in column-major slices for fast Jacobi column rotations.
	colW := make([][]float64, n)
	colV := make([][]float64, n)
	for j := 0; j < n; j++ {
		cw := make([]float64, n)
		cv := make([]float64, n)
		for i := 0; i < n; i++ {
			cw[i] = R0[i*n+j]
		}
		cv[j] = 1.0
		colW[j] = cw
		colV[j] = cv
	}

	for sweep := 0; sweep < 80; sweep++ {
		converged := true
		for p := 0; p < n-1; p++ {
			wp := colW[p]
			vp := colV[p]
			for q := p + 1; q < n; q++ {
				wq := colW[q]
				vq := colV[q]
				var app, aqq, apq float64
				for i := 0; i < n; i++ {
					app += wp[i] * wp[i]
					aqq += wq[i] * wq[i]
					apq += wp[i] * wq[i]
				}
				if math.Abs(apq) <= 1e-15*math.Sqrt(app*aqq) {
					continue
				}
				converged = false
				tau := (aqq - app) / (2.0 * apq)
				var t float64
				if tau >= 0 {
					t = 1.0 / (tau + math.Hypot(1.0, tau))
				} else {
					t = -1.0 / (-tau + math.Hypot(1.0, tau))
				}
				c := 1.0 / math.Hypot(1.0, t)
				s := t * c
				for i := 0; i < n; i++ {
					wpi, wqi := wp[i], wq[i]
					wp[i] = c*wpi - s*wqi
					wq[i] = s*wpi + c*wqi

					vpi, vqi := vp[i], vq[i]
					vp[i] = c*vpi - s*vqi
					vq[i] = s*vpi + c*vqi
				}
			}
		}
		if converged {
			break
		}
	}

	rawSig := make([]float64, n)
	order := make([]int, n)
	for j := 0; j < n; j++ {
		var sq float64
		for i := 0; i < n; i++ {
			sq += colW[j][i] * colW[j][i]
		}
		rawSig[j] = math.Sqrt(sq)
		order[j] = j
	}
	sort.Slice(order, func(i, j int) bool {
		return rawSig[order[i]] > rawSig[order[j]]
	})

	S = make([]float64, n)
	uSmall := make([]float64, n*n) // n x n row-major
	Vt = make([]float64, n*n)     // n x n row-major

	uCols := make([][]float64, n)
	for j, src := range order {
		sig := rawSig[src]
		S[j] = sig
		copy(Vt[j*n:(j+1)*n], colV[src])

		uc := make([]float64, n)
		if sig > 1e-300 {
			inv := 1.0 / sig
			for i := 0; i < n; i++ {
				uc[i] = colW[src][i] * inv
			}
		} else {
			// Complete an orthonormal basis column via modified Gram-Schmidt if singular value is zero.
			for cand := 0; cand < n; cand++ {
				for i := range uc {
					uc[i] = 0
				}
				uc[cand] = 1.0
				for prev := 0; prev < j; prev++ {
					var dot float64
					for i := 0; i < n; i++ {
						dot += uc[i] * uCols[prev][i]
					}
					for i := 0; i < n; i++ {
						uc[i] -= dot * uCols[prev][i]
					}
				}
				var nrm float64
				for i := 0; i < n; i++ {
					nrm += uc[i] * uc[i]
				}
				if nrm > 1e-12 {
					inv := 1.0 / math.Sqrt(nrm)
					for i := 0; i < n; i++ {
						uc[i] *= inv
					}
					break
				}
			}
		}
		uCols[j] = uc
		for i := 0; i < n; i++ {
			uSmall[i*n+j] = uc[i]
		}
	}

	if m > n {
		U = matMulFlat(Q0, m, n, uSmall, n)
	} else {
		U = uSmall
	}
	return U, S, Vt, n
}

func chooseTruncatedRank(sig []float64, delta float64, maxRank int) int {
	k := len(sig)
	if k <= 1 {
		return 1
	}
	r := k
	if delta > 0 {
		deltaSq := delta * delta
		var tailSq float64
		for j := k - 1; j >= 1; j-- {
			nextTail := tailSq + sig[j]*sig[j]
			if nextTail <= deltaSq {
				tailSq = nextTail
				r = j
			} else {
				break
			}
		}
	} else {
		// Drop exact numerical zeros even when eps == 0
		thresh := 0.0
		if sig[0] > 0 {
			thresh = sig[0] * 1e-15
		}
		for r > 1 && sig[r-1] <= thresh {
			r--
		}
	}
	if maxRank > 0 && r > maxRank {
		r = maxRank
	}
	if r < 1 {
		r = 1
	}
	return r
}

// ---------------------------------------------------------------------------
// Oseledets Tensor-Train Algorithms: TTSVD, Orthogonalization, TTRound & Algebra
// ---------------------------------------------------------------------------

// TTSVD compresses a row-major d-dimensional dense array into Oseledets Tensor-Train format,
// guaranteeing the Theorem 2.2 quasi-optimal Frobenius bound ||X - ~X||_F <= eps * ||X||_F
// whenever maxRank <= 0 (unconstrained maxRank).
func TTSVD(dense []float64, dims []int, eps float64, maxRank int) (*TTTensor, error) {
	if len(dims) == 0 || eps < 0 {
		return nil, ErrInvalidTT
	}
	total := 1
	for _, n := range dims {
		if n <= 0 {
			return nil, ErrInvalidTT
		}
		total *= n
	}
	if len(dense) != total {
		return nil, ErrInvalidTT
	}
	d := len(dims)
	if d == 1 {
		return &TTTensor{
			Dims:  []int{dims[0]},
			Ranks: []int{1, 1},
			Cores: [][]float64{append([]float64(nil), dense...)},
		}, nil
	}

	var normSq float64
	for _, v := range dense {
		normSq += v * v
	}
	frobNorm := math.Sqrt(normSq)
	delta := 0.0
	if eps > 0 && frobNorm > 0 {
		delta = (eps / math.Sqrt(float64(d-1))) * frobNorm
	}

	ranks := make([]int, d+1)
	ranks[0] = 1
	ranks[d] = 1
	cores := make([][]float64, d)

	cur := append([]float64(nil), dense...)
	remProd := total
	for k := 0; k < d-1; k++ {
		nk := dims[k]
		remProd /= nk
		rows := ranks[k] * nk
		cols := remProd

		U, S, Vt, fullK := thinSVD(cur, rows, cols)
		rk1 := chooseTruncatedRank(S[:fullK], delta, maxRank)
		ranks[k+1] = rk1

		// Extract first rk1 columns of U (rows x fullK) -> rows x rk1
		coreK := make([]float64, rows*rk1)
		for i := 0; i < rows; i++ {
			copy(coreK[i*rk1:(i+1)*rk1], U[i*fullK:i*fullK+rk1])
		}
		cores[k] = coreK

		// Next unfolding C = diag(S[:rk1]) * Vt[:rk1, :] (rk1 x cols)
		next := make([]float64, rk1*cols)
		for r := 0; r < rk1; r++ {
			sr := S[r]
			vtRow := Vt[r*cols : (r+1)*cols]
			nxRow := next[r*cols : (r+1)*cols]
			for j := 0; j < cols; j++ {
				nxRow[j] = sr * vtRow[j]
			}
		}
		cur = next
	}
	cores[d-1] = cur

	return &TTTensor{
		Dims:  append([]int(nil), dims...),
		Ranks: ranks,
		Cores: cores,
	}, nil
}

// LeftOrthogonalize performs a left-to-right Householder QR sweep so cores 0..d-2 satisfy L(G_k)^T L(G_k) = I.
func (t *TTTensor) LeftOrthogonalize() error {
	if err := t.Validate(); err != nil {
		return err
	}
	d := len(t.Dims)
	for k := 0; k < d-1; k++ {
		rows := t.Ranks[k] * t.Dims[k]
		cols := t.Ranks[k+1]
		Q, R, rNew := thinQR(t.Cores[k], rows, cols)
		t.Cores[k] = Q
		t.Ranks[k+1] = rNew
		// Absorb R (rNew x cols) into R(G_{k+1}) (cols x (Dims[k+1]*Ranks[k+2]))
		nextCols := t.Dims[k+1] * t.Ranks[k+2]
		t.Cores[k+1] = matMulFlat(R, rNew, cols, t.Cores[k+1], nextCols)
	}
	return nil
}

// LeftOrthogonalize left-orthogonalizes tt in place.
func LeftOrthogonalize(tt *TTTensor) error {
	if tt == nil {
		return ErrInvalidTT
	}
	return tt.LeftOrthogonalize()
}

// RightOrthogonalize performs a right-to-left Householder QR sweep so cores 1..d-1 satisfy R(G_k) R(G_k)^T = I.
func (t *TTTensor) RightOrthogonalize() error {
	if err := t.Validate(); err != nil {
		return err
	}
	d := len(t.Dims)
	for k := d - 1; k >= 1; k-- {
		rk := t.Ranks[k]
		cols := t.Dims[k] * t.Ranks[k+1]
		// R(G_k) is rk x cols; QR on R(G_k)^T (cols x rk) = Q * Rup => R(G_k) = Rup^T * Q^T
		gkT := transposeFlat(t.Cores[k], rk, cols)
		Q, Rup, rNew := thinQR(gkT, cols, rk)
		t.Cores[k] = transposeFlat(Q, cols, rNew)
		t.Ranks[k] = rNew
		// Absorb Rup^T (rk x rNew) into L(G_{k-1}) ((Ranks[k-1]*Dims[k-1]) x rk) from the right
		prevRows := t.Ranks[k-1] * t.Dims[k-1]
		rupT := transposeFlat(Rup, rNew, rk)
		t.Cores[k-1] = matMulFlat(t.Cores[k-1], prevRows, rk, rupT, rNew)
	}
	return nil
}

// RightOrthogonalize right-orthogonalizes tt in place.
func RightOrthogonalize(tt *TTTensor) error {
	if tt == nil {
		return ErrInvalidTT
	}
	return tt.RightOrthogonalize()
}

// TTRound compresses the TTTensor in O(d * n * r^3) operations without ever materializing O(n^d) dense storage,
// satisfying ||X - ~X||_F <= eps * ||X||_F (when maxRank <= 0).
func (t *TTTensor) TTRound(eps float64, maxRank int) (*TTTensor, error) {
	if err := t.Validate(); err != nil {
		return nil, err
	}
	if eps < 0 {
		return nil, ErrInvalidTT
	}
	out := t.Clone()
	d := len(out.Dims)
	if d == 1 {
		return out, nil
	}
	if err := out.RightOrthogonalize(); err != nil {
		return nil, err
	}
	// Since cores 1..d-1 are right-orthogonal, ||out||_F == ||Cores[0]||_F!
	var normSq float64
	for _, v := range out.Cores[0] {
		normSq += v * v
	}
	frobNorm := math.Sqrt(normSq)
	delta := 0.0
	if eps > 0 && frobNorm > 0 {
		delta = (eps / math.Sqrt(float64(d-1))) * frobNorm
	}

	for k := 0; k < d-1; k++ {
		rows := out.Ranks[k] * out.Dims[k]
		cols := out.Ranks[k+1]
		U, S, Vt, fullK := thinSVD(out.Cores[k], rows, cols)
		rNew := chooseTruncatedRank(S[:fullK], delta, maxRank)

		coreK := make([]float64, rows*rNew)
		for i := 0; i < rows; i++ {
			copy(coreK[i*rNew:(i+1)*rNew], U[i*fullK:i*fullK+rNew])
		}
		out.Cores[k] = coreK
		out.Ranks[k+1] = rNew

		// SVt = diag(S[:rNew]) * Vt[:rNew, :] (rNew x cols), multiply into Cores[k+1] (cols x nextCols)
		svt := make([]float64, rNew*cols)
		for r := 0; r < rNew; r++ {
			sr := S[r]
			vtRow := Vt[r*cols : (r+1)*cols]
			sRow := svt[r*cols : (r+1)*cols]
			for j := 0; j < cols; j++ {
				sRow[j] = sr * vtRow[j]
			}
		}
		nextCols := out.Dims[k+1] * out.Ranks[k+2]
		out.Cores[k+1] = matMulFlat(svt, rNew, cols, out.Cores[k+1], nextCols)
	}
	return out, nil
}

// TTRound compresses tt via Oseledets right-to-left QR + left-to-right truncated SVD in O(d * n * r^3).
func TTRound(tt *TTTensor, eps float64, maxRank int) (*TTTensor, error) {
	if tt == nil {
		return nil, ErrInvalidTT
	}
	return tt.TTRound(eps, maxRank)
}

// NewRank1TT constructs an exact rank-1 TTTensor from d 1D vectors v_1 (x) v_2 (x) ... (x) v_d.
func NewRank1TT(vectors [][]float64) (*TTTensor, error) {
	d := len(vectors)
	if d == 0 {
		return nil, ErrInvalidTT
	}
	dims := make([]int, d)
	ranks := make([]int, d+1)
	ranks[0] = 1
	cores := make([][]float64, d)
	for k, v := range vectors {
		if len(v) == 0 {
			return nil, ErrInvalidTT
		}
		dims[k] = len(v)
		ranks[k+1] = 1
		cores[k] = append([]float64(nil), v...)
	}
	return &TTTensor{Dims: dims, Ranks: ranks, Cores: cores}, nil
}

// TTScale returns alpha * a in TT format without increasing TT ranks.
func TTScale(a *TTTensor, alpha float64) (*TTTensor, error) {
	if err := a.Validate(); err != nil {
		return nil, err
	}
	if alpha == 0 {
		vecs := make([][]float64, len(a.Dims))
		for k, nk := range a.Dims {
			vecs[k] = make([]float64, nk)
		}
		return NewRank1TT(vecs)
	}
	out := a.Clone()
	for i := range out.Cores[0] {
		out.Cores[0][i] *= alpha
	}
	return out, nil
}

// TTAdd computes the exact sum a + b by block-diagonal core concatenation (ranks r_k^A + r_k^B).
func TTAdd(a, b *TTTensor) (*TTTensor, error) {
	if err := a.Validate(); err != nil {
		return nil, err
	}
	if err := b.Validate(); err != nil {
		return nil, err
	}
	d := len(a.Dims)
	if len(b.Dims) != d {
		return nil, ErrInvalidTT
	}
	for k := 0; k < d; k++ {
		if a.Dims[k] != b.Dims[k] {
			return nil, ErrInvalidTT
		}
	}
	if d == 1 {
		c := make([]float64, a.Dims[0])
		for i := range c {
			c[i] = a.Cores[0][i] + b.Cores[0][i]
		}
		return &TTTensor{Dims: []int{a.Dims[0]}, Ranks: []int{1, 1}, Cores: [][]float64{c}}, nil
	}

	ranks := make([]int, d+1)
	ranks[0] = 1
	ranks[d] = 1
	for k := 1; k < d; k++ {
		ranks[k] = a.Ranks[k] + b.Ranks[k]
	}

	cores := make([][]float64, d)
	for k := 0; k < d; k++ {
		nk := a.Dims[k]
		rL := ranks[k]
		rR := ranks[k+1]
		ck := make([]float64, rL*nk*rR)
		ra0, ra1 := a.Ranks[k], a.Ranks[k+1]
		rb0, rb1 := b.Ranks[k], b.Ranks[k+1]

		if k == 0 {
			for i := 0; i < nk; i++ {
				copy(ck[i*rR:i*rR+ra1], a.Cores[0][i*ra1:(i+1)*ra1])
				copy(ck[i*rR+ra1:i*rR+ra1+rb1], b.Cores[0][i*rb1:(i+1)*rb1])
			}
		} else if k == d-1 {
			for alpha := 0; alpha < ra0; alpha++ {
				for i := 0; i < nk; i++ {
					ck[alpha*nk+i] = a.Cores[k][alpha*nk+i]
				}
			}
			for alpha := 0; alpha < rb0; alpha++ {
				for i := 0; i < nk; i++ {
					ck[(ra0+alpha)*nk+i] = b.Cores[k][alpha*nk+i]
				}
			}
		} else {
			for alpha := 0; alpha < ra0; alpha++ {
				for i := 0; i < nk; i++ {
					dst := (alpha*nk + i) * rR
					src := (alpha*nk + i) * ra1
					copy(ck[dst:dst+ra1], a.Cores[k][src:src+ra1])
				}
			}
			for alpha := 0; alpha < rb0; alpha++ {
				for i := 0; i < nk; i++ {
					dst := ((ra0+alpha)*nk + i)*rR + ra1
					src := (alpha*nk + i) * rb1
					copy(ck[dst:dst+rb1], b.Cores[k][src:src+rb1])
				}
			}
		}
		cores[k] = ck
	}

	return &TTTensor{
		Dims:  append([]int(nil), a.Dims...),
		Ranks: ranks,
		Cores: cores,
	}, nil
}

// TTHadamard computes the elementwise Hadamard product (a o b) via mode-wise slice Kronecker products.
func TTHadamard(a, b *TTTensor) (*TTTensor, error) {
	if err := a.Validate(); err != nil {
		return nil, err
	}
	if err := b.Validate(); err != nil {
		return nil, err
	}
	d := len(a.Dims)
	if len(b.Dims) != d {
		return nil, ErrInvalidTT
	}
	ranks := make([]int, d+1)
	ranks[0] = 1
	for k := 0; k < d; k++ {
		if a.Dims[k] != b.Dims[k] {
			return nil, ErrInvalidTT
		}
		ranks[k+1] = a.Ranks[k+1] * b.Ranks[k+1]
	}

	cores := make([][]float64, d)
	for k := 0; k < d; k++ {
		nk := a.Dims[k]
		ra0, ra1 := a.Ranks[k], a.Ranks[k+1]
		rb0, rb1 := b.Ranks[k], b.Ranks[k+1]
		rL, rR := ranks[k], ranks[k+1]
		ck := make([]float64, rL*nk*rR)
		ca, cb := a.Cores[k], b.Cores[k]
		for i := 0; i < nk; i++ {
			for a0 := 0; a0 < ra0; a0++ {
				rowA := ca[(a0*nk+i)*ra1 : (a0*nk+i+1)*ra1]
				for b0 := 0; b0 < rb0; b0++ {
					rowB := cb[(b0*nk+i)*rb1 : (b0*nk+i+1)*rb1]
					dstRow := ck[((a0*rb0+b0)*nk+i)*rR:]
					for a1 := 0; a1 < ra1; a1++ {
						va := rowA[a1]
						base := a1 * rb1
						for b1 := 0; b1 < rb1; b1++ {
							dstRow[base+b1] = va * rowB[b1]
						}
					}
				}
			}
		}
		cores[k] = ck
	}

	return &TTTensor{
		Dims:  append([]int(nil), a.Dims...),
		Ranks: ranks,
		Cores: cores,
	}, nil
}

// TTDot computes the inner product <a, b> in O(d * n * r^3) via sequential Gram contraction.
func TTDot(a, b *TTTensor) (float64, error) {
	if err := a.Validate(); err != nil {
		return 0, err
	}
	if err := b.Validate(); err != nil {
		return 0, err
	}
	d := len(a.Dims)
	if len(b.Dims) != d {
		return 0, ErrInvalidTT
	}
	for k := 0; k < d; k++ {
		if a.Dims[k] != b.Dims[k] {
			return 0, ErrInvalidTT
		}
	}

	gram := []float64{1.0} // ra0 x rb0
	for k := 0; k < d; k++ {
		nk := a.Dims[k]
		ra0, ra1 := a.Ranks[k], a.Ranks[k+1]
		rb0, rb1 := b.Ranks[k], b.Ranks[k+1]
		ca, cb := a.Cores[k], b.Cores[k]

		// Step 1: tmp[b0, i, a1] = sum_{a0} gram[a0, b0] * ca[a0, i, a1]
		tmp := make([]float64, rb0*nk*ra1)
		for a0 := 0; a0 < ra0; a0++ {
			for b0 := 0; b0 < rb0; b0++ {
				g := gram[a0*rb0+b0]
				if g == 0 {
					continue
				}
				for i := 0; i < nk; i++ {
					src := ca[(a0*nk+i)*ra1 : (a0*nk+i+1)*ra1]
					dst := tmp[(b0*nk+i)*ra1 : (b0*nk+i+1)*ra1]
					for a1 := 0; a1 < ra1; a1++ {
						dst[a1] += g * src[a1]
					}
				}
			}
		}

		// Step 2: nextGram[a1, b1] = sum_{b0, i} tmp[b0, i, a1] * cb[b0, i, b1]
		nextGram := make([]float64, ra1*rb1)
		for bi := 0; bi < rb0*nk; bi++ {
			tRow := tmp[bi*ra1 : (bi+1)*ra1]
			bRow := cb[bi*rb1 : (bi+1)*rb1]
			for a1 := 0; a1 < ra1; a1++ {
				tv := tRow[a1]
				if tv == 0 {
					continue
				}
				dst := nextGram[a1*rb1 : (a1+1)*rb1]
				for b1 := 0; b1 < rb1; b1++ {
					dst[b1] += tv * bRow[b1]
				}
			}
		}
		gram = nextGram
	}
	return gram[0], nil
}

// TTNorm computes the exact Frobenius norm ||a||_F in O(d * n * r^3) via right-orthogonalization
// (eliminating the sqrt(<a,a>) cancellation floor near 1e-8 so ||x - y||_F is accurate to 1e-15).
func TTNorm(a *TTTensor) float64 {
	if a == nil || a.Validate() != nil {
		return math.NaN()
	}
	cp := a.Clone()
	if err := cp.RightOrthogonalize(); err != nil {
		return math.NaN()
	}
	var sq float64
	for _, v := range cp.Cores[0] {
		sq += v * v
	}
	return math.Sqrt(sq)
}

// ---------------------------------------------------------------------------
// Matrix-Product Operator (TTOperator / TT-Matrix) & TT-ALS High-Dim PDE Solver
// ---------------------------------------------------------------------------

// TTOperator represents a linear operator A : R^{n_1 x ... x n_d} -> R^{m_1 x ... x m_d}
// in TT-Matrix (Matrix-Product Operator / MPO) format, where Cores[k] has shape
// Ranks[k] x RowDims[k] x ColDims[k] x Ranks[k+1] in row-major order:
//
//	idx(gamma, i, j, delta) = ((gamma*RowDims[k] + i)*ColDims[k] + j)*Ranks[k+1] + delta
type TTOperator struct {
	RowDims []int       `json:"row_dims"`
	ColDims []int       `json:"col_dims"`
	Ranks   []int       `json:"ranks"`
	Cores   [][]float64 `json:"cores"`
}

// Validate checks structural invariants of the TTOperator.
func (op *TTOperator) Validate() error {
	if op == nil || len(op.RowDims) == 0 || len(op.ColDims) != len(op.RowDims) ||
		len(op.Ranks) != len(op.RowDims)+1 || len(op.Cores) != len(op.RowDims) {
		return ErrInvalidTTOperator
	}
	d := len(op.RowDims)
	if op.Ranks[0] != 1 || op.Ranks[d] != 1 {
		return ErrInvalidTTOperator
	}
	for k := 0; k < d; k++ {
		if op.RowDims[k] <= 0 || op.ColDims[k] <= 0 || op.Ranks[k] <= 0 || op.Ranks[k+1] <= 0 {
			return ErrInvalidTTOperator
		}
		if len(op.Cores[k]) != op.Ranks[k]*op.RowDims[k]*op.ColDims[k]*op.Ranks[k+1] {
			return ErrInvalidTTOperator
		}
	}
	return nil
}

// NewRank1TTOperator constructs a Kronecker-product operator M_1 (x) M_2 (x) ... (x) M_d.
func NewRank1TTOperator(factors [][][]float64) (*TTOperator, error) {
	d := len(factors)
	if d == 0 {
		return nil, ErrInvalidTTOperator
	}
	rowDims := make([]int, d)
	colDims := make([]int, d)
	ranks := make([]int, d+1)
	ranks[0] = 1
	cores := make([][]float64, d)
	for k, mat := range factors {
		m := len(mat)
		if m == 0 || len(mat[0]) == 0 {
			return nil, ErrInvalidTTOperator
		}
		n := len(mat[0])
		rowDims[k] = m
		colDims[k] = n
		ranks[k+1] = 1
		ck := make([]float64, m*n)
		for i := 0; i < m; i++ {
			if len(mat[i]) != n {
				return nil, ErrInvalidTTOperator
			}
			copy(ck[i*n:(i+1)*n], mat[i])
		}
		cores[k] = ck
	}
	return &TTOperator{RowDims: rowDims, ColDims: colDims, Ranks: ranks, Cores: cores}, nil
}

// NewKroneckerSumTTOperator constructs the exact rank-2 Matrix-Product Operator for the
// d-dimensional Kronecker sum:
//
//	A = sum_{k=0}^{d-1} I_0 (x) ... (x) localOps[k] (x) ... (x) I_{d-1}
//
// representing d-dimensional Laplace, Convection-Diffusion, or separable Black-Scholes operators.
func NewKroneckerSumTTOperator(localOps [][][]float64) (*TTOperator, error) {
	d := len(localOps)
	if d < 2 {
		return nil, ErrInvalidTTOperator
	}
	rowDims := make([]int, d)
	colDims := make([]int, d)
	ranks := make([]int, d+1)
	ranks[0] = 1
	ranks[d] = 1
	for k := 1; k < d; k++ {
		ranks[k] = 2
	}

	cores := make([][]float64, d)
	for k := 0; k < d; k++ {
		L := localOps[k]
		n := len(L)
		if n == 0 {
			return nil, ErrInvalidTTOperator
		}
		for i := 0; i < n; i++ {
			if len(L[i]) != n {
				return nil, ErrInvalidTTOperator
			}
		}
		rowDims[k] = n
		colDims[k] = n
		rL, rR := ranks[k], ranks[k+1]
		ck := make([]float64, rL*n*n*rR)
		setBlock := func(gL, gR int, isIdent bool, mat [][]float64) {
			for i := 0; i < n; i++ {
				for j := 0; j < n; j++ {
					var v float64
					if isIdent {
						if i == j {
							v = 1.0
						}
					} else {
						v = mat[i][j]
					}
					ck[((gL*n+i)*n+j)*rR+gR] = v
				}
			}
		}
		if k == 0 {
			// [ L_0 , I_0 ]
			setBlock(0, 0, false, L)
			setBlock(0, 1, true, nil)
		} else if k == d-1 {
			// [ I_{d-1} ; L_{d-1} ]
			setBlock(0, 0, true, nil)
			setBlock(1, 0, false, L)
		} else {
			// [ I_k , 0 ; L_k , I_k ]
			setBlock(0, 0, true, nil)
			setBlock(1, 0, false, L)
			setBlock(1, 1, true, nil)
		}
		cores[k] = ck
	}
	return &TTOperator{RowDims: rowDims, ColDims: colDims, Ranks: ranks, Cores: cores}, nil
}

// TTOperatorAdd sums two TTOperators on identical dimensions via block-diagonal MPO core concatenation.
func TTOperatorAdd(a, b *TTOperator) (*TTOperator, error) {
	if err := a.Validate(); err != nil {
		return nil, err
	}
	if err := b.Validate(); err != nil {
		return nil, err
	}
	d := len(a.RowDims)
	if len(b.RowDims) != d {
		return nil, ErrInvalidTTOperator
	}
	for k := 0; k < d; k++ {
		if a.RowDims[k] != b.RowDims[k] || a.ColDims[k] != b.ColDims[k] {
			return nil, ErrInvalidTTOperator
		}
	}
	if d == 1 {
		ck := make([]float64, len(a.Cores[0]))
		for i := range ck {
			ck[i] = a.Cores[0][i] + b.Cores[0][i]
		}
		return &TTOperator{
			RowDims: []int{a.RowDims[0]},
			ColDims: []int{a.ColDims[0]},
			Ranks:   []int{1, 1},
			Cores:   [][]float64{ck},
		}, nil
	}

	ranks := make([]int, d+1)
	ranks[0], ranks[d] = 1, 1
	for k := 1; k < d; k++ {
		ranks[k] = a.Ranks[k] + b.Ranks[k]
	}

	cores := make([][]float64, d)
	for k := 0; k < d; k++ {
		mk, nk := a.RowDims[k], a.ColDims[k]
		mn := mk * nk
		rL, rR := ranks[k], ranks[k+1]
		ra0, ra1 := a.Ranks[k], a.Ranks[k+1]
		rb0, rb1 := b.Ranks[k], b.Ranks[k+1]
		ck := make([]float64, rL*mn*rR)

		if k == 0 {
			for ij := 0; ij < mn; ij++ {
				copy(ck[ij*rR:ij*rR+ra1], a.Cores[0][ij*ra1:(ij+1)*ra1])
				copy(ck[ij*rR+ra1:ij*rR+ra1+rb1], b.Cores[0][ij*rb1:(ij+1)*rb1])
			}
		} else if k == d-1 {
			for g := 0; g < ra0; g++ {
				copy(ck[g*mn:(g+1)*mn], a.Cores[k][g*mn:(g+1)*mn])
			}
			for g := 0; g < rb0; g++ {
				copy(ck[(ra0+g)*mn:(ra0+g+1)*mn], b.Cores[k][g*mn:(g+1)*mn])
			}
		} else {
			for g := 0; g < ra0; g++ {
				for ij := 0; ij < mn; ij++ {
					dst := (g*mn + ij) * rR
					src := (g*mn + ij) * ra1
					copy(ck[dst:dst+ra1], a.Cores[k][src:src+ra1])
				}
			}
			for g := 0; g < rb0; g++ {
				for ij := 0; ij < mn; ij++ {
					dst := ((ra0+g)*mn+ij)*rR + ra1
					src := (g*mn + ij) * rb1
					copy(ck[dst:dst+rb1], b.Cores[k][src:src+rb1])
				}
			}
		}
		cores[k] = ck
	}
	return &TTOperator{
		RowDims: append([]int(nil), a.RowDims...),
		ColDims: append([]int(nil), a.ColDims...),
		Ranks:   ranks,
		Cores:   cores,
	}, nil
}

// NewCoupledBasketEllipticTTOperator constructs the exact rank-3 (or rank-4 with coupled potential)
// d-dimensional elliptic / multi-asset Black-Scholes basket PDE operator on (0, 1)^d with interior
// grid size n per axis (step h = 1/(n+1), homogeneous Dirichlet boundary conditions):
//
//	A = sum_{k=0}^{d-1} I (x)...(x) L_k (x)...(x) I
//	  - sum_{k=0}^{d-2} corr[k] * (I (x)...(x) D_k (x) D_{k+1} (x)...(x) I)
//	  + potentialWeight * (W_0 (x) W_1 (x) ... (x) W_{d-1})
//
// where L_k = -diff[k]*D_xx + drift[k]*D_x + (reaction/d)*I and W_k = diag(1 + x_j^2).
func NewCoupledBasketEllipticTTOperator(
	d, n int,
	diff, drift, corr []float64,
	reaction, potentialWeight float64,
) (*TTOperator, error) {
	if d < 2 || n < 2 || len(diff) != d || len(drift) != d || len(corr) != d-1 {
		return nil, ErrInvalidTTOperator
	}
	h := 1.0 / float64(n+1)
	invH2 := 1.0 / (h * h)
	inv2H := 0.5 / h

	// Build 1D finite-difference operators L_k (n x n) and centered 1st-derivative D (n x n)
	D := make([][]float64, n)
	for i := 0; i < n; i++ {
		D[i] = make([]float64, n)
		if i > 0 {
			D[i][i-1] = -inv2H
		}
		if i+1 < n {
			D[i][i+1] = inv2H
		}
	}

	localOps := make([][][]float64, d)
	for k := 0; k < d; k++ {
		lk := make([][]float64, n)
		for i := 0; i < n; i++ {
			lk[i] = make([]float64, n)
			lk[i][i] = 2.0*diff[k]*invH2 + reaction/float64(d)
			if i > 0 {
				lk[i][i-1] = -diff[k]*invH2 - drift[k]*inv2H
			}
			if i+1 < n {
				lk[i][i+1] = -diff[k]*invH2 + drift[k]*inv2H
			}
		}
		localOps[k] = lk
	}

	// Exact rank-3 MPO automaton for sum_k L_k + sum_{k=0}^{d-2} (-corr[k]*D) (x) D!
	rowDims := make([]int, d)
	colDims := make([]int, d)
	ranks := make([]int, d+1)
	ranks[0], ranks[d] = 1, 1
	for k := 1; k < d; k++ {
		ranks[k] = 3
	}

	cores := make([][]float64, d)
	for k := 0; k < d; k++ {
		rowDims[k] = n
		colDims[k] = n
		rL, rR := ranks[k], ranks[k+1]
		ck := make([]float64, rL*n*n*rR)
		putMat := func(gL, gR int, scale float64, mat [][]float64, ident bool) {
			for i := 0; i < n; i++ {
				for j := 0; j < n; j++ {
					var v float64
					if ident {
						if i == j {
							v = scale
						}
					} else {
						v = scale * mat[i][j]
					}
					ck[((gL*n+i)*n+j)*rR+gR] = v
				}
			}
		}
		if k == 0 {
			// [ L_0 , -corr[0]*D , I ]
			putMat(0, 0, 1.0, localOps[0], false)
			putMat(0, 1, -corr[0], D, false)
			putMat(0, 2, 1.0, nil, true)
		} else if k == d-1 {
			// [ I ; D ; L_{d-1} ]
			putMat(0, 0, 1.0, nil, true)
			putMat(1, 0, 1.0, D, false)
			putMat(2, 0, 1.0, localOps[k], false)
		} else {
			// [ I , 0 , 0 ;
			//   D , 0 , 0 ;
			//   L_k , -corr[k]*D , I ]
			putMat(0, 0, 1.0, nil, true)
			putMat(1, 0, 1.0, D, false)
			putMat(2, 0, 1.0, localOps[k], false)
			putMat(2, 1, -corr[k], D, false)
			putMat(2, 2, 1.0, nil, true)
		}
		cores[k] = ck
	}

	op := &TTOperator{RowDims: rowDims, ColDims: colDims, Ranks: ranks, Cores: cores}
	if potentialWeight != 0 {
		potFactors := make([][][]float64, d)
		for k := 0; k < d; k++ {
			wk := make([][]float64, n)
			for i := 0; i < n; i++ {
				wk[i] = make([]float64, n)
				xi := float64(i+1) * h
				val := 1.0 + 0.25*xi*xi
				if k == 0 {
					val *= potentialWeight
				}
				wk[i][i] = val
			}
			potFactors[k] = wk
		}
		potOp, err := NewRank1TTOperator(potFactors)
		if err != nil {
			return nil, err
		}
		return TTOperatorAdd(op, potOp)
	}
	return op, nil
}

// ApplyTTOperator computes y = op * x directly in Tensor-Train format (ranks R_k * r_k).
func ApplyTTOperator(op *TTOperator, x *TTTensor) (*TTTensor, error) {
	if err := op.Validate(); err != nil {
		return nil, err
	}
	if err := x.Validate(); err != nil {
		return nil, err
	}
	d := len(op.RowDims)
	if len(x.Dims) != d {
		return nil, ErrInvalidTT
	}
	ranks := make([]int, d+1)
	ranks[0] = 1
	dims := make([]int, d)
	for k := 0; k < d; k++ {
		if op.ColDims[k] != x.Dims[k] {
			return nil, ErrInvalidTT
		}
		dims[k] = op.RowDims[k]
		ranks[k+1] = op.Ranks[k+1] * x.Ranks[k+1]
	}

	cores := make([][]float64, d)
	for k := 0; k < d; k++ {
		mk, nk := op.RowDims[k], op.ColDims[k]
		rg0, rg1 := op.Ranks[k], op.Ranks[k+1]
		rx0, rx1 := x.Ranks[k], x.Ranks[k+1]
		rL, rR := ranks[k], ranks[k+1]
		ck := make([]float64, rL*mk*rR)
		ak, xk := op.Cores[k], x.Cores[k]

		for g0 := 0; g0 < rg0; g0++ {
			for a0 := 0; a0 < rx0; a0++ {
				outAlpha := g0*rx0 + a0
				for i := 0; i < mk; i++ {
					dstRow := ck[(outAlpha*mk+i)*rR:]
					for j := 0; j < nk; j++ {
						aRow := ak[((g0*mk+i)*nk+j)*rg1 : ((g0*mk+i)*nk+j+1)*rg1]
						xRow := xk[(a0*nk+j)*rx1 : (a0*nk+j+1)*rx1]
						for g1 := 0; g1 < rg1; g1++ {
							av := aRow[g1]
							if av == 0 {
								continue
							}
							base := g1 * rx1
							for a1 := 0; a1 < rx1; a1++ {
								dstRow[base+a1] += av * xRow[a1]
							}
						}
					}
				}
			}
		}
		cores[k] = ck
	}
	return &TTTensor{Dims: dims, Ranks: ranks, Cores: cores}, nil
}

// TTALSConfig configures the Alternating Linear Scheme (TT-ALS) solver for A * X = B.
type TTALSConfig struct {
	MaxSweeps    int       `json:"max_sweeps,omitempty"`   // full left-to-right + right-to-left sweeps (default 8)
	SolutionRank int       `json:"solution_rank,omitempty"` // target TT rank r (default 6)
	Tolerance    float64   `json:"tolerance,omitempty"`     // relative residual stopping threshold (default 1e-12)
	InitialGuess *TTTensor `json:"-"`                       // optional starting TTTensor
}

// TTALSResult reports the solved TTTensor and convergence diagnostics.
type TTALSResult struct {
	Solution         *TTTensor `json:"solution"`
	SweepsExecuted   int       `json:"sweeps_executed"`
	RelativeResidual float64   `json:"relative_residual"`
	StorageElements  int       `json:"storage_elements"`
	DenseElements    float64   `json:"dense_elements"`
	CompressionRatio float64   `json:"compression_ratio"`
	Converged        bool      `json:"converged"`
}

func solveLinearDensePartialPivot(H []float64, b []float64, n int) ([]float64, error) {
	aug := make([]float64, n*(n+1))
	for i := 0; i < n; i++ {
		copy(aug[i*(n+1):i*(n+1)+n], H[i*n:(i+1)*n])
		aug[i*(n+1)+n] = b[i]
	}
	stride := n + 1
	for col := 0; col < n; col++ {
		piv := col
		maxVal := math.Abs(aug[col*stride+col])
		for row := col + 1; row < n; row++ {
			if v := math.Abs(aug[row*stride+col]); v > maxVal {
				maxVal = v
				piv = row
			}
		}
		if maxVal <= 1e-18 {
			return nil, fmt.Errorf("%w: zero pivot at col %d/%d", ErrSingularLocalALS, col, n)
		}
		if piv != col {
			for k := col; k <= n; k++ {
				aug[col*stride+k], aug[piv*stride+k] = aug[piv*stride+k], aug[col*stride+k]
			}
		}
		invDiag := 1.0 / aug[col*stride+col]
		for row := col + 1; row < n; row++ {
			f := aug[row*stride+col] * invDiag
			if f == 0 {
				continue
			}
			rRow := aug[row*stride:]
			cRow := aug[col*stride:]
			for k := col; k <= n; k++ {
				rRow[k] -= f * cRow[k]
			}
		}
	}

	x := make([]float64, n)
	for i := n - 1; i >= 0; i-- {
		s := aug[i*stride+n]
		rRow := aug[i*stride:]
		for j := i + 1; j < n; j++ {
			s -= rRow[j] * x[j]
		}
		x[i] = s / rRow[i]
	}
	return x, nil
}

func buildSmoothFullRankInitialTT(dims []int, targetRank int) *TTTensor {
	d := len(dims)
	ranks := make([]int, d+1)
	ranks[0], ranks[d] = 1, 1
	// Cap interior ranks by max representable unfolding dimensions from left and right
	leftCap := 1
	for k := 0; k < d-1; k++ {
		if leftCap < 1<<20 {
			leftCap *= dims[k]
		}
		r := targetRank
		if leftCap < r {
			r = leftCap
		}
		ranks[k+1] = r
	}
	rightCap := 1
	for k := d - 1; k >= 1; k-- {
		if rightCap < 1<<20 {
			rightCap *= dims[k]
		}
		if rightCap < ranks[k] {
			ranks[k] = rightCap
		}
	}

	cores := make([][]float64, d)
	for k := 0; k < d; k++ {
		nk := dims[k]
		rL, rR := ranks[k], ranks[k+1]
		ck := make([]float64, rL*nk*rR)
		for a := 0; a < rL; a++ {
			for i := 0; i < nk; i++ {
				t := float64(i+1) / float64(nk+1)
				for b := 0; b < rR; b++ {
					freq := float64((a+1)*(b+1) + k)
					ck[(a*nk+i)*rR+b] = math.Sin(math.Pi*float64(b+1)*t) + 0.15*math.Cos(freq*t+float64(a)*0.7)
				}
			}
		}
		cores[k] = ck
	}
	return &TTTensor{Dims: append([]int(nil), dims...), Ranks: ranks, Cores: cores}
}

// SolveTTALS solves the high-dimensional linear system A * X = B in Tensor-Train format via
// Holtz-Rohwedder-Schneider (2012) Alternating Linear Scheme (TT-ALS), sweeping left-to-right
// and right-to-left over orthogonalized TT cores and solving the projected r_{k-1}*n_k*r_k local
// Galerkin equations to machine precision without ever allocating O(n^d) memory.
func SolveTTALS(op *TTOperator, rhs *TTTensor, cfg TTALSConfig) (*TTALSResult, error) {
	if err := op.Validate(); err != nil {
		return nil, err
	}
	if err := rhs.Validate(); err != nil {
		return nil, err
	}
	d := len(op.ColDims)
	if len(rhs.Dims) != d {
		return nil, ErrInvalidTT
	}
	for k := 0; k < d; k++ {
		if op.RowDims[k] != op.ColDims[k] || op.RowDims[k] != rhs.Dims[k] {
			return nil, ErrInvalidTTOperator
		}
	}

	maxSweeps := cfg.MaxSweeps
	if maxSweeps <= 0 {
		maxSweeps = 8
	}
	solRank := cfg.SolutionRank
	if solRank <= 0 {
		solRank = 6
	}
	tol := cfg.Tolerance
	if tol <= 0 {
		tol = 1e-12
	}

	var X *TTTensor
	if cfg.InitialGuess != nil {
		if err := cfg.InitialGuess.Validate(); err != nil {
			return nil, err
		}
		X = cfg.InitialGuess.Clone()
	} else {
		X = buildSmoothFullRankInitialTT(op.ColDims, solRank)
	}
	if err := X.RightOrthogonalize(); err != nil {
		return nil, err
	}

	// Environment tensors:
	//   psiL[k] has shape rX[k] * rOp[k] * rX[k]   (index: (alpha * rOp[k] + gamma) * rX[k] + alphaPrime)
	//   psiR[k] has shape rX[k] * rOp[k] * rX[k]   (index: (beta  * rOp[k] + delta) * rX[k] + betaPrime)
	//   phiL[k] has shape rX[k] * rB[k]
	//   phiR[k] has shape rX[k] * rB[k]
	psiL := make([][]float64, d+1)
	psiR := make([][]float64, d+1)
	phiL := make([][]float64, d+1)
	phiR := make([][]float64, d+1)
	psiL[0] = []float64{1.0}
	psiR[d] = []float64{1.0}
	phiL[0] = []float64{1.0}
	phiR[d] = []float64{1.0}

	updateLeftEnv := func(k int) {
		nk := X.Dims[k]
		rx0, rx1 := X.Ranks[k], X.Ranks[k+1]
		ro0, ro1 := op.Ranks[k], op.Ranks[k+1]
		rb0, rb1 := rhs.Ranks[k], rhs.Ranks[k+1]
		gk := X.Cores[k]
		ak := op.Cores[k]
		bk := rhs.Cores[k]

		// Operator left env:
		// Step 1: t1[g0, a0', i, b0] = sum_{a0} psiL[k][a0, g0, a0'] * gk[a0, i, b0]
		t1 := make([]float64, ro0*rx0*nk*rx1)
		pL := psiL[k]
		for a0 := 0; a0 < rx0; a0++ {
			for g0 := 0; g0 < ro0; g0++ {
				for ap := 0; ap < rx0; ap++ {
					v := pL[(a0*ro0+g0)*rx0+ap]
					if v == 0 {
						continue
					}
					dstBase := ((g0*rx0 + ap) * nk) * rx1
					srcBase := (a0 * nk) * rx1
					for ib := 0; ib < nk*rx1; ib++ {
						t1[dstBase+ib] += v * gk[srcBase+ib]
					}
				}
			}
		}
		// Step 2: t2[ap, j, g1, b0] = sum_{g0, i} t1[g0, ap, i, b0] * ak[g0, i, j, g1]
		t2 := make([]float64, rx0*nk*ro1*rx1)
		for g0 := 0; g0 < ro0; g0++ {
			for i := 0; i < nk; i++ {
				for j := 0; j < nk; j++ {
					aRow := ak[((g0*nk+i)*nk+j)*ro1 : ((g0*nk+i)*nk+j+1)*ro1]
					for ap := 0; ap < rx0; ap++ {
						t1Row := t1[((g0*rx0+ap)*nk+i)*rx1 : ((g0*rx0+ap)*nk+i+1)*rx1]
						for g1 := 0; g1 < ro1; g1++ {
							av := aRow[g1]
							if av == 0 {
								continue
							}
							dst := t2[((ap*nk+j)*ro1+g1)*rx1:]
							for b0 := 0; b0 < rx1; b0++ {
								dst[b0] += av * t1Row[b0]
							}
						}
					}
				}
			}
		}
		// Step 3: psiL[k+1][b0, g1, bp] = sum_{ap, j} t2[ap, j, g1, b0] * gk[ap, j, bp]
		nextPsi := make([]float64, rx1*ro1*rx1)
		for ap := 0; ap < rx0; ap++ {
			for j := 0; j < nk; j++ {
				gRow := gk[(ap*nk+j)*rx1 : (ap*nk+j+1)*rx1]
				for g1 := 0; g1 < ro1; g1++ {
					t2Row := t2[((ap*nk+j)*ro1+g1)*rx1 : ((ap*nk+j)*ro1+g1+1)*rx1]
					for b0 := 0; b0 < rx1; b0++ {
						tv := t2Row[b0]
						if tv == 0 {
							continue
						}
						dst := nextPsi[(b0*ro1+g1)*rx1:]
						for bp := 0; bp < rx1; bp++ {
							dst[bp] += tv * gRow[bp]
						}
					}
				}
			}
		}
		psiL[k+1] = nextPsi

		// RHS left env: phiL[k+1][b0, nu] = sum_{a0, mu, i} phiL[k][a0, mu] * gk[a0, i, b0] * bk[mu, i, nu]
		tmpR := make([]float64, rb0*nk*rx1)
		fL := phiL[k]
		for a0 := 0; a0 < rx0; a0++ {
			for mu := 0; mu < rb0; mu++ {
				v := fL[a0*rb0+mu]
				if v == 0 {
					continue
				}
				dst := tmpR[(mu*nk)*rx1:]
				src := gk[(a0*nk)*rx1:]
				for ib := 0; ib < nk*rx1; ib++ {
					dst[ib] += v * src[ib]
				}
			}
		}
		nextPhi := make([]float64, rx1*rb1)
		for mi := 0; mi < rb0*nk; mi++ {
			tRow := tmpR[mi*rx1 : (mi+1)*rx1]
			bRow := bk[mi*rb1 : (mi+1)*rb1]
			for b0 := 0; b0 < rx1; b0++ {
				tv := tRow[b0]
				if tv == 0 {
					continue
				}
				dst := nextPhi[b0*rb1:]
				for nu := 0; nu < rb1; nu++ {
					dst[nu] += tv * bRow[nu]
				}
			}
		}
		phiL[k+1] = nextPhi
	}

	updateRightEnv := func(k int) {
		nk := X.Dims[k]
		rx0, rx1 := X.Ranks[k], X.Ranks[k+1]
		ro0, ro1 := op.Ranks[k], op.Ranks[k+1]
		rb0, rb1 := rhs.Ranks[k], rhs.Ranks[k+1]
		gk := X.Cores[k]
		ak := op.Cores[k]
		bk := rhs.Cores[k]

		// Step 1: t1[a0, i, g1, bp] = sum_{b0} gk[a0, i, b0] * psiR[k+1][b0, g1, bp]
		t1 := make([]float64, rx0*nk*ro1*rx1)
		pR := psiR[k+1]
		for a0 := 0; a0 < rx0; a0++ {
			for i := 0; i < nk; i++ {
				gRow := gk[(a0*nk+i)*rx1 : (a0*nk+i+1)*rx1]
				dstBase := ((a0*nk + i) * ro1) * rx1
				for b0 := 0; b0 < rx1; b0++ {
					gv := gRow[b0]
					if gv == 0 {
						continue
					}
					pSlice := pR[(b0*ro1)*rx1 : ((b0+1)*ro1)*rx1]
					for gp := 0; gp < ro1*rx1; gp++ {
						t1[dstBase+gp] += gv * pSlice[gp]
					}
				}
			}
		}
		// Step 2: t2[a0, g0, j, bp] = sum_{i, g1} ak[g0, i, j, g1] * t1[a0, i, g1, bp]
		t2 := make([]float64, rx0*ro0*nk*rx1)
		for g0 := 0; g0 < ro0; g0++ {
			for i := 0; i < nk; i++ {
				for j := 0; j < nk; j++ {
					aRow := ak[((g0*nk+i)*nk+j)*ro1 : ((g0*nk+i)*nk+j+1)*ro1]
					for a0 := 0; a0 < rx0; a0++ {
						dst := t2[((a0*ro0+g0)*nk+j)*rx1:]
						for g1 := 0; g1 < ro1; g1++ {
							av := aRow[g1]
							if av == 0 {
								continue
							}
							t1Row := t1[((a0*nk+i)*ro1+g1)*rx1 : ((a0*nk+i)*ro1+g1+1)*rx1]
							for bp := 0; bp < rx1; bp++ {
								dst[bp] += av * t1Row[bp]
							}
						}
					}
				}
			}
		}
		// Step 3: psiR[k][a0, g0, ap] = sum_{j, bp} t2[a0, g0, j, bp] * gk[ap, j, bp]
		prevPsi := make([]float64, rx0*ro0*rx0)
		for a0 := 0; a0 < rx0; a0++ {
			for g0 := 0; g0 < ro0; g0++ {
				tSlice := t2[((a0*ro0+g0)*nk)*rx1 : ((a0*ro0+g0+1)*nk)*rx1]
				for ap := 0; ap < rx0; ap++ {
					gSlice := gk[(ap*nk)*rx1 : ((ap+1)*nk)*rx1]
					var acc float64
					for jb := 0; jb < nk*rx1; jb++ {
						acc += tSlice[jb] * gSlice[jb]
					}
					prevPsi[(a0*ro0+g0)*rx0+ap] = acc
				}
			}
		}
		psiR[k] = prevPsi

		// RHS right env: phiR[k][a0, mu] = sum_{b0, nu, i} gk[a0, i, b0] * bk[mu, i, nu] * phiR[k+1][b0, nu]
		tmpB := make([]float64, rb0*nk*rx1)
		fR := phiR[k+1]
		for mu := 0; mu < rb0; mu++ {
			for i := 0; i < nk; i++ {
				bRow := bk[(mu*nk+i)*rb1 : (mu*nk+i+1)*rb1]
				dst := tmpB[(mu*nk+i)*rx1:]
				for b0 := 0; b0 < rx1; b0++ {
					fRow := fR[b0*rb1 : (b0+1)*rb1]
					var acc float64
					for nu := 0; nu < rb1; nu++ {
						acc += bRow[nu] * fRow[nu]
					}
					dst[b0] = acc
				}
			}
		}
		prevPhi := make([]float64, rx0*rb0)
		for a0 := 0; a0 < rx0; a0++ {
			gSlice := gk[(a0*nk)*rx1 : ((a0+1)*nk)*rx1]
			for mu := 0; mu < rb0; mu++ {
				tSlice := tmpB[(mu*nk)*rx1 : ((mu+1)*nk)*rx1]
				var acc float64
				for ib := 0; ib < nk*rx1; ib++ {
					acc += gSlice[ib] * tSlice[ib]
				}
				prevPhi[a0*rb0+mu] = acc
			}
		}
		phiR[k] = prevPhi
	}

	solveLocalSite := func(k int) ([]float64, error) {
		nk := X.Dims[k]
		rx0, rx1 := X.Ranks[k], X.Ranks[k+1]
		ro0, ro1 := op.Ranks[k], op.Ranks[k+1]
		rb0, rb1 := rhs.Ranks[k], rhs.Ranks[k+1]
		mLoc := rx0 * nk * rx1

		ak := op.Cores[k]
		bk := rhs.Cores[k]
		pL := psiL[k]
		pR := psiR[k+1]
		fL := phiL[k]
		fR := phiR[k+1]

		// Assemble H_loc[ (a0, i, b0), (ap, j, bp) ] via intermediate W[g0, i, j, b0, bp] = sum_{g1} ak[g0,i,j,g1]*pR[b0,g1,bp]
		wMid := make([]float64, ro0*nk*nk*rx1*rx1)
		for g0 := 0; g0 < ro0; g0++ {
			for i := 0; i < nk; i++ {
				for j := 0; j < nk; j++ {
					aRow := ak[((g0*nk+i)*nk+j)*ro1 : ((g0*nk+i)*nk+j+1)*ro1]
					wBase := (((g0*nk+i)*nk + j) * rx1) * rx1
					for g1 := 0; g1 < ro1; g1++ {
						av := aRow[g1]
						if av == 0 {
							continue
						}
						for b0 := 0; b0 < rx1; b0++ {
							pRow := pR[(b0*ro1+g1)*rx1 : (b0*ro1+g1+1)*rx1]
							dst := wMid[wBase+b0*rx1:]
							for bp := 0; bp < rx1; bp++ {
								dst[bp] += av * pRow[bp]
							}
						}
					}
				}
			}
		}

		H := make([]float64, mLoc*mLoc)
		for a0 := 0; a0 < rx0; a0++ {
			for ap := 0; ap < rx0; ap++ {
				for g0 := 0; g0 < ro0; g0++ {
					lv := pL[(a0*ro0+g0)*rx0+ap]
					if lv == 0 {
						continue
					}
					for i := 0; i < nk; i++ {
						for j := 0; j < nk; j++ {
							wSlice := wMid[(((g0*nk+i)*nk+j)*rx1)*rx1:]
							for b0 := 0; b0 < rx1; b0++ {
								rowIdx := (a0*nk+i)*rx1 + b0
								hRow := H[rowIdx*mLoc+(ap*nk+j)*rx1:]
								wRow := wSlice[b0*rx1 : (b0+1)*rx1]
								for bp := 0; bp < rx1; bp++ {
									hRow[bp] += lv * wRow[bp]
								}
							}
						}
					}
				}
			}
		}

		// Assemble local RHS f_loc[(a0, i, b0)] = sum_{mu, nu} fL[a0, mu] * bk[mu, i, nu] * fR[b0, nu]
		fLoc := make([]float64, mLoc)
		for mu := 0; mu < rb0; mu++ {
			for i := 0; i < nk; i++ {
				bRow := bk[(mu*nk+i)*rb1 : (mu*nk+i+1)*rb1]
				for b0 := 0; b0 < rx1; b0++ {
					rRow := fR[b0*rb1 : (b0+1)*rb1]
					var br float64
					for nu := 0; nu < rb1; nu++ {
						br += bRow[nu] * rRow[nu]
					}
					if br == 0 {
						continue
					}
					for a0 := 0; a0 < rx0; a0++ {
						fLoc[(a0*nk+i)*rx1+b0] += fL[a0*rb0+mu] * br
					}
				}
			}
		}

		return solveLinearDensePartialPivot(H, fLoc, mLoc)
	}

	// Precompute all initial Right Environments from right-orthogonal cores d-1 .. 1
	for k := d - 1; k >= 1; k-- {
		updateRightEnv(k)
	}

	rhsNorm := TTNorm(rhs)
	if rhsNorm <= 0 {
		rhsNorm = 1.0
	}

	computeRelResidual := func() (float64, error) {
		ax, err := ApplyTTOperator(op, X)
		if err != nil {
			return 0, err
		}
		negB, err := TTScale(rhs, -1.0)
		if err != nil {
			return 0, err
		}
		diff, err := TTAdd(ax, negB)
		if err != nil {
			return 0, err
		}
		return TTNorm(diff) / rhsNorm, nil
	}

	var relRes float64
	sweepsDone := 0
	for sweep := 0; sweep < maxSweeps; sweep++ {
		// Left-to-right half-sweep: k = 0 .. d-2
		for k := 0; k < d-1; k++ {
			gkSol, err := solveLocalSite(k)
			if err != nil {
				return nil, err
			}
			rows := X.Ranks[k] * X.Dims[k]
			cols := X.Ranks[k+1]
			Q, R, rNew := thinQR(gkSol, rows, cols)
			X.Cores[k] = Q
			X.Ranks[k+1] = rNew
			nextCols := X.Dims[k+1] * X.Ranks[k+2]
			X.Cores[k+1] = matMulFlat(R, rNew, cols, X.Cores[k+1], nextCols)
			updateLeftEnv(k)
		}

		// Right-to-left half-sweep: k = d-1 .. 1
		for k := d - 1; k >= 1; k-- {
			gkSol, err := solveLocalSite(k)
			if err != nil {
				return nil, err
			}
			rk := X.Ranks[k]
			cols := X.Dims[k] * X.Ranks[k+1]
			gkT := transposeFlat(gkSol, rk, cols)
			Q, Rup, rNew := thinQR(gkT, cols, rk)
			X.Cores[k] = transposeFlat(Q, cols, rNew)
			X.Ranks[k] = rNew
			prevRows := X.Ranks[k-1] * X.Dims[k-1]
			rupT := transposeFlat(Rup, rNew, rk)
			X.Cores[k-1] = matMulFlat(X.Cores[k-1], prevRows, rk, rupT, rNew)
			updateRightEnv(k)
		}

		// Finalize site 0 at completion of sweep
		g0Sol, err := solveLocalSite(0)
		if err != nil {
			return nil, err
		}
		X.Cores[0] = g0Sol
		sweepsDone = sweep + 1

		relRes, err = computeRelResidual()
		if err != nil {
			return nil, err
		}
		if relRes <= tol {
			break
		}
	}

	return &TTALSResult{
		Solution:         X,
		SweepsExecuted:   sweepsDone,
		RelativeResidual: relRes,
		StorageElements:  X.StorageElements(),
		DenseElements:    X.DenseElements(),
		CompressionRatio: X.CompressionRatio(),
		Converged:        relRes <= tol,
	}, nil
}
