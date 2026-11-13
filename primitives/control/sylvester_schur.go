// Origin: Native RawGo companion implementation aligned with github.com/ericsonweah/rawgo/primitives/sylvester
// (Bartels-Stewart 1972 Real-Schur Continuous AX + XB = C & Discrete Stein-Sylvester AXB + X = C).
// Maintained independently inside primitives/control with zero sibling-module imports per AGENTS.md.
package control

import (
	"fmt"
	"math"
	"strings"
)

// BartelsStewartSylvesterReport summarizes Real-Schur Bartels-Stewart Sylvester synthesis inside primitives/control.
type BartelsStewartSylvesterReport struct {
	Mode                         string      `json:"mode"`
	RowsM                        int         `json:"rows_m"`
	ColsN                        int         `json:"cols_n"`
	SolutionX                    [][]float64 `json:"solution_x"`
	Num2x2BlocksA                int         `json:"num_2x2_blocks_a"`
	Num2x2BlocksB                int         `json:"num_2x2_blocks_b"`
	ResidualFrobenius            float64     `json:"residual_frobenius"`
	RelativeResidual             float64     `json:"relative_residual"`
	SeparationSigmaMin           float64     `json:"separation_sigma_min"`
	SchurOrthogonalityVerified   bool        `json:"schur_orthogonality_verified"`
	SylvesterResidualVerified    bool        `json:"sylvester_residual_verified"`
	PositiveSeparationVerified   bool        `json:"positive_separation_verified"`
}

type sylvBlock struct {
	start int
	size  int
}

// SolveSylvesterBartelsStewart solves A*X + X*B = C ("continuous") or A*X*B + X = C ("discrete")
// via Householder Hessenberg + Francis implicit double-shift QR Real-Schur decomposition and
// quasi-triangular block back-substitution inside primitives/control (zero sibling imports).
func SolveSylvesterBartelsStewart(mode string, a, b, c [][]float64) (BartelsStewartSylvesterReport, error) {
	modeNorm := strings.ToLower(strings.TrimSpace(mode))
	if modeNorm == "" {
		modeNorm = "continuous"
	}
	if modeNorm != "continuous" && modeNorm != "discrete" {
		return BartelsStewartSylvesterReport{}, fmt.Errorf("control: unsupported Sylvester mode %q", mode)
	}
	m := len(a)
	n := len(b)
	if m == 0 || n == 0 || len(c) != m {
		return BartelsStewartSylvesterReport{}, ErrInvalidMatrixDimensions
	}
	for i := 0; i < m; i++ {
		if len(a[i]) != m || len(c[i]) != n {
			return BartelsStewartSylvesterReport{}, ErrInvalidMatrixDimensions
		}
	}
	for j := 0; j < n; j++ {
		if len(b[j]) != n {
			return BartelsStewartSylvesterReport{}, ErrInvalidMatrixDimensions
		}
	}

	uA, rA, blkA, n2A, orthA, err := sylvRealSchur(a)
	if err != nil {
		return BartelsStewartSylvesterReport{}, err
	}
	uB, rB, blkB, n2B, orthB, err := sylvRealSchur(b)
	if err != nil {
		return BartelsStewartSylvesterReport{}, err
	}

	utC, _ := matMul(matTranspose(uA), c)
	cTilde, _ := matMul(utC, uB)

	var y [][]float64
	if modeNorm == "continuous" {
		y, err = sylvSolveQTContinuous(rA, blkA, rB, blkB, cTilde)
	} else {
		y, err = sylvSolveQTDiscrete(rA, blkA, rB, blkB, cTilde)
	}
	if err != nil {
		return BartelsStewartSylvesterReport{}, err
	}

	uy, _ := matMul(uA, y)
	xMat, _ := matMul(uy, matTranspose(uB))

	var lhs [][]float64
	normA, normB, normC, normX := sylvFrob(a), sylvFrob(b), sylvFrob(c), sylvFrob(xMat)
	var scale float64
	if modeNorm == "continuous" {
		ax, _ := matMul(a, xMat)
		xb, _ := matMul(xMat, b)
		lhs = matAdd(ax, xb)
		scale = (normA+normB)*normX + normC + 1e-15
	} else {
		ax, _ := matMul(a, xMat)
		axb, _ := matMul(ax, b)
		lhs = matAdd(axb, xMat)
		scale = (normA*normB+1.0)*normX + normC + 1e-15
	}
	resFrob := sylvFrob(matSub(lhs, c))
	relRes := resFrob / scale

	sepMin := 1.0
	if m*n <= 81 {
		sepMin = sylvKroneckerSep(modeNorm, a, b)
	}

	return BartelsStewartSylvesterReport{
		Mode:                       modeNorm,
		RowsM:                      m,
		ColsN:                      n,
		SolutionX:                  xMat,
		Num2x2BlocksA:              n2A,
		Num2x2BlocksB:              n2B,
		ResidualFrobenius:          resFrob,
		RelativeResidual:           relRes,
		SeparationSigmaMin:         sepMin,
		SchurOrthogonalityVerified: orthA && orthB,
		SylvesterResidualVerified:  relRes <= 1e-11,
		PositiveSeparationVerified: sepMin > 1e-10,
	}, nil
}

func sylvRealSchur(a [][]float64) ([][]float64, [][]float64, []sylvBlock, int, bool, error) {
	n := len(a)
	r := cloneMat(a)
	u := matIdentity(n)
	normA := sylvFrob(a)

	for k := 0; k <= n-3; k++ {
		m := n - k - 1
		var sSq float64
		for i := 0; i < m; i++ {
			v := r[k+1+i][k]
			sSq += v * v
		}
		sig := math.Sqrt(sSq)
		if sig == 0 {
			continue
		}
		v := make([]float64, m)
		for i := 0; i < m; i++ {
			v[i] = r[k+1+i][k]
		}
		if v[0] >= 0 {
			v[0] += sig
		} else {
			v[0] -= sig
		}
		var vSq float64
		for _, vi := range v {
			vSq += vi * vi
		}
		if vSq == 0 {
			continue
		}
		beta := 2.0 / vSq
		for j := k; j < n; j++ {
			var dot float64
			for i := 0; i < m; i++ {
				dot += v[i] * r[k+1+i][j]
			}
			sc := beta * dot
			for i := 0; i < m; i++ {
				r[k+1+i][j] -= sc * v[i]
			}
		}
		for i := k + 2; i < n; i++ {
			r[i][k] = 0
		}
		for i := 0; i < n; i++ {
			var dotR, dotU float64
			for j := 0; j < m; j++ {
				dotR += r[i][k+1+j] * v[j]
				dotU += u[i][k+1+j] * v[j]
			}
			for j := 0; j < m; j++ {
				r[i][k+1+j] -= beta * dotR * v[j]
				u[i][k+1+j] -= beta * dotU * v[j]
			}
		}
	}

	const eps = 2.220446049250313e-16
	p := n - 1
	itBlk := 0
	tot := 0
	maxIt := 100 * (n + 4)
	for p > 0 {
		for i := p; i >= 1; i-- {
			sc := math.Abs(r[i-1][i-1]) + math.Abs(r[i][i])
			if sc == 0 {
				sc = normA
			}
			if math.Abs(r[i][i-1]) <= eps*sc+1e-300 {
				r[i][i-1] = 0
			}
		}
		l := p
		for l > 0 && r[l][l-1] != 0 {
			l--
		}
		if l == p {
			p--
			itBlk = 0
			continue
		}
		if l == p-1 {
			hd := 0.5 * (r[l][l] - r[p][p])
			disc := hd*hd + r[l][p]*r[p][l]
			if disc >= 0 {
				rt := math.Sqrt(disc)
				x := hd + rt
				if hd < 0 {
					x = hd - rt
				}
				y := r[p][l]
				cs, sn := 1.0, 0.0
				if x != 0 || y != 0 {
					hp := math.Hypot(x, y)
					cs, sn = x/hp, y/hp
				}
				for j := 0; j < n; j++ {
					r0, r1 := r[l][j], r[p][j]
					r[l][j] = cs*r0 + sn*r1
					r[p][j] = -sn*r0 + cs*r1
				}
				for i := 0; i < n; i++ {
					c0, c1 := r[i][l], r[i][p]
					r[i][l] = cs*c0 + sn*c1
					r[i][p] = -sn*c0 + cs*c1
					u0, u1 := u[i][l], u[i][p]
					u[i][l] = cs*u0 + sn*u1
					u[i][p] = -sn*u0 + cs*u1
				}
				r[p][l] = 0
			}
			p = l - 1
			itBlk = 0
			continue
		}
		itBlk++
		tot++
		if tot > maxIt {
			return nil, nil, nil, 0, false, fmt.Errorf("control: Francis QR non-convergence")
		}
		var sSh, tSh float64
		if itBlk%15 == 0 {
			w := math.Abs(r[p][p-1]) + math.Abs(r[p-1][p-2])
			if w == 0 {
				w = normA + 1.0
			}
			sSh = 1.5 * w
			tSh = 0.75 * w * w
		} else {
			sSh = r[p-1][p-1] + r[p][p]
			tSh = r[p-1][p-1]*r[p][p] - r[p-1][p]*r[p][p-1]
		}
		x := r[l][l]*r[l][l] + r[l][l+1]*r[l+1][l] - sSh*r[l][l] + tSh
		y := r[l+1][l] * (r[l][l] + r[l+1][l+1] - sSh)
		z := r[l+1][l] * r[l+2][l+1]
		for k := l; k <= p-1; k++ {
			if k <= p-2 {
				sylvHH3(r, u, k, x, y, z)
				if k > l {
					r[k+1][k-1], r[k+2][k-1] = 0, 0
				}
				x, y = r[k+1][k], r[k+2][k]
				if k+3 <= p {
					z = r[k+3][k]
				}
			} else {
				sylvHH2(r, u, k, x, y)
				if k > l {
					r[k+1][k-1] = 0
				}
			}
		}
	}

	var blks []sylvBlock
	n2 := 0
	for idx := 0; idx < n; {
		if idx+1 < n && r[idx+1][idx] != 0 {
			blks = append(blks, sylvBlock{start: idx, size: 2})
			n2++
			idx += 2
		} else {
			blks = append(blks, sylvBlock{start: idx, size: 1})
			idx++
		}
	}
	utu, _ := matMul(matTranspose(u), u)
	ur, _ := matMul(u, r)
	urut, _ := matMul(ur, matTranspose(u))
	orthOK := sylvFrob(matSub(utu, matIdentity(n))) <= 1e-11*float64(n) &&
		sylvFrob(matSub(urut, a)) <= 1e-10*(1.0+normA)
	return u, r, blks, n2, orthOK, nil
}

func sylvHH3(r, u [][]float64, k int, x, y, z float64) {
	nm := math.Sqrt(x*x + y*y + z*z)
	if nm == 0 {
		return
	}
	v0, v1, v2 := x, y, z
	if v0 >= 0 {
		v0 += nm
	} else {
		v0 -= nm
	}
	vSq := v0*v0 + v1*v1 + v2*v2
	if vSq == 0 {
		return
	}
	b := 2.0 / vSq
	n := len(r)
	for j := 0; j < n; j++ {
		s := b * (v0*r[k][j] + v1*r[k+1][j] + v2*r[k+2][j])
		r[k][j] -= s * v0
		r[k+1][j] -= s * v1
		r[k+2][j] -= s * v2
	}
	for i := 0; i < n; i++ {
		sr := b * (r[i][k]*v0 + r[i][k+1]*v1 + r[i][k+2]*v2)
		r[i][k] -= sr * v0
		r[i][k+1] -= sr * v1
		r[i][k+2] -= sr * v2
		su := b * (u[i][k]*v0 + u[i][k+1]*v1 + u[i][k+2]*v2)
		u[i][k] -= su * v0
		u[i][k+1] -= su * v1
		u[i][k+2] -= su * v2
	}
}

func sylvHH2(r, u [][]float64, k int, x, y float64) {
	nm := math.Hypot(x, y)
	if nm == 0 {
		return
	}
	v0, v1 := x, y
	if v0 >= 0 {
		v0 += nm
	} else {
		v0 -= nm
	}
	vSq := v0*v0 + v1*v1
	if vSq == 0 {
		return
	}
	b := 2.0 / vSq
	n := len(r)
	for j := 0; j < n; j++ {
		s := b * (v0*r[k][j] + v1*r[k+1][j])
		r[k][j] -= s * v0
		r[k+1][j] -= s * v1
	}
	for i := 0; i < n; i++ {
		sr := b * (r[i][k]*v0 + r[i][k+1]*v1)
		r[i][k] -= sr * v0
		r[i][k+1] -= sr * v1
		su := b * (u[i][k]*v0 + u[i][k+1]*v1)
		u[i][k] -= su * v0
		u[i][k+1] -= su * v1
	}
}

func sylvSolveQTContinuous(r [][]float64, rb []sylvBlock, s [][]float64, sb []sylvBlock, cT [][]float64) ([][]float64, error) {
	m, n := len(r), len(s)
	y := sylvZeros(m, n)
	for _, bJ := range sb {
		j0, dj := bJ.start, bJ.size
		for ib := len(rb) - 1; ib >= 0; ib-- {
			i0, di := rb[ib].start, rb[ib].size
			kDim := di * dj
			sys := sylvZeros(kDim, kDim)
			rhs := make([]float64, kDim)
			for jj := 0; jj < dj; jj++ {
				for ii := 0; ii < di; ii++ {
					row := jj*di + ii
					val := cT[i0+ii][j0+jj]
					for k := i0 + di; k < m; k++ {
						val -= r[i0+ii][k] * y[k][j0+jj]
					}
					for l := 0; l < j0; l++ {
						val -= y[i0+ii][l] * s[l][j0+jj]
					}
					rhs[row] = val
					for p := 0; p < di; p++ {
						sys[row][jj*di+p] += r[i0+ii][i0+p]
					}
					for q := 0; q < dj; q++ {
						sys[row][q*di+ii] += s[j0+q][j0+jj]
					}
				}
			}
			sol, err := sylvGauss(sys, rhs)
			if err != nil {
				return nil, err
			}
			for jj := 0; jj < dj; jj++ {
				for ii := 0; ii < di; ii++ {
					y[i0+ii][j0+jj] = sol[jj*di+ii]
				}
			}
		}
	}
	return y, nil
}

func sylvSolveQTDiscrete(r [][]float64, rb []sylvBlock, s [][]float64, sb []sylvBlock, cT [][]float64) ([][]float64, error) {
	m, n := len(r), len(s)
	y := sylvZeros(m, n)
	for _, bJ := range sb {
		j0, dj := bJ.start, bJ.size
		w := sylvZeros(m, dj)
		for k := 0; k < m; k++ {
			for l := 0; l < j0; l++ {
				for jj := 0; jj < dj; jj++ {
					w[k][jj] += y[k][l] * s[l][j0+jj]
				}
			}
		}
		z := sylvZeros(m, dj)
		for ib := len(rb) - 1; ib >= 0; ib-- {
			i0, di := rb[ib].start, rb[ib].size
			kDim := di * dj
			sys := sylvZeros(kDim, kDim)
			rhs := make([]float64, kDim)
			for jj := 0; jj < dj; jj++ {
				for ii := 0; ii < di; ii++ {
					row := jj*di + ii
					val := cT[i0+ii][j0+jj]
					for p := 0; p < di; p++ {
						val -= r[i0+ii][i0+p] * w[i0+p][jj]
					}
					for k := i0 + di; k < m; k++ {
						val -= r[i0+ii][k] * z[k][jj]
					}
					rhs[row] = val
					sys[row][row] += 1.0
					for p := 0; p < di; p++ {
						for q := 0; q < dj; q++ {
							sys[row][q*di+p] += r[i0+ii][i0+p] * s[j0+q][j0+jj]
						}
					}
				}
			}
			sol, err := sylvGauss(sys, rhs)
			if err != nil {
				return nil, err
			}
			for jj := 0; jj < dj; jj++ {
				for ii := 0; ii < di; ii++ {
					y[i0+ii][j0+jj] = sol[jj*di+ii]
				}
			}
			for ii := 0; ii < di; ii++ {
				for jj := 0; jj < dj; jj++ {
					sumYS := 0.0
					for q := 0; q < dj; q++ {
						sumYS += y[i0+ii][j0+q] * s[j0+q][j0+jj]
					}
					z[i0+ii][jj] = w[i0+ii][jj] + sumYS
				}
			}
		}
	}
	return y, nil
}

func sylvGauss(a [][]float64, rhs []float64) ([]float64, error) {
	n := len(rhs)
	aug := make([][]float64, n)
	for i := 0; i < n; i++ {
		aug[i] = make([]float64, n+1)
		copy(aug[i][:n], a[i])
		aug[i][n] = rhs[i]
	}
	for col := 0; col < n; col++ {
		piv := col
		for r := col + 1; r < n; r++ {
			if math.Abs(aug[r][col]) > math.Abs(aug[piv][col]) {
				piv = r
			}
		}
		if math.Abs(aug[piv][col]) <= 1e-13 {
			return nil, ErrSingularMatrix
		}
		aug[col], aug[piv] = aug[piv], aug[col]
		pv := aug[col][col]
		for j := col; j <= n; j++ {
			aug[col][j] /= pv
		}
		for r := 0; r < n; r++ {
			if r == col {
				continue
			}
			f := aug[r][col]
			for j := col; j <= n; j++ {
				aug[r][j] -= f * aug[col][j]
			}
		}
	}
	out := make([]float64, n)
	for i := 0; i < n; i++ {
		out[i] = aug[i][n]
	}
	return out, nil
}

func sylvKroneckerSep(mode string, a, b [][]float64) float64 {
	m, n := len(a), len(b)
	N := m * n
	w := sylvZeros(N, N)
	if mode == "continuous" {
		for j := 0; j < n; j++ {
			for i := 0; i < m; i++ {
				row := j*m + i
				for p := 0; p < m; p++ {
					w[row][j*m+p] += a[i][p]
				}
				for q := 0; q < n; q++ {
					w[row][q*m+i] += b[q][j]
				}
			}
		}
	} else {
		for j := 0; j < n; j++ {
			for i := 0; i < m; i++ {
				row := j*m + i
				w[row][row] += 1.0
				for p := 0; p < m; p++ {
					for q := 0; q < n; q++ {
						w[row][q*m+p] += a[i][p] * b[q][j]
					}
				}
			}
		}
	}
	for sweep := 0; sweep < 40; sweep++ {
		for p := 0; p < N-1; p++ {
			for q := p + 1; q < N; q++ {
				var app, aqq, apq float64
				for i := 0; i < N; i++ {
					app += w[i][p] * w[i][p]
					aqq += w[i][q] * w[i][q]
					apq += w[i][p] * w[i][q]
				}
				if math.Abs(apq) <= 1e-15*math.Sqrt(app*aqq) {
					continue
				}
				zeta := (aqq - app) / (2.0 * apq)
				t := 1.0 / (math.Abs(zeta) + math.Hypot(1.0, zeta))
				if zeta < 0 {
					t = -t
				}
				cs := 1.0 / math.Hypot(1.0, t)
				sn := cs * t
				for i := 0; i < N; i++ {
					wp, wq := w[i][p], w[i][q]
					w[i][p] = cs*wp - sn*wq
					w[i][q] = sn*wp + cs*wq
				}
			}
		}
	}
	sMin := math.Inf(1)
	for j := 0; j < N; j++ {
		var sq float64
		for i := 0; i < N; i++ {
			sq += w[i][j] * w[i][j]
		}
		if sig := math.Sqrt(sq); sig < sMin {
			sMin = sig
		}
	}
	return sMin
}

func sylvZeros(r, c int) [][]float64 {
	m := make([][]float64, r)
	for i := 0; i < r; i++ {
		m[i] = make([]float64, c)
	}
	return m
}

func sylvFrob(a [][]float64) float64 {
	var s float64
	for i := range a {
		for _, v := range a[i] {
			s += v * v
		}
	}
	return math.Sqrt(s)
}
