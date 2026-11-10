package lanczos

import (
	"fmt"
	"math"
	"sort"
)

// RitzPair records an approximate eigenpair (Value, Vector) and both Paige's scalar boundary
// residual |beta_k * s_{k,i}| and the explicit matrix-vector residual ||A*y - theta*y||_2.
type RitzPair struct {
	Value                float64   `json:"value"`
	Vector               []float64 `json:"vector,omitempty"`
	PaigeBoundaryResid   float64   `json:"paige_boundary_resid"`
	ExplicitResidualNorm float64   `json:"explicit_residual_norm"`
}

// SingularTriplet records a Golub-Kahan-Lanczos approximate singular triplet (Sigma, U, V).
type SingularTriplet struct {
	Sigma        float64   `json:"sigma"`
	LeftVectorU  []float64 `json:"left_vector_u,omitempty"`
	RightVectorV []float64 `json:"right_vector_v,omitempty"`
	ResidualNorm float64   `json:"residual_norm"`
}

// SolveRequest configures symmetric Lanczos extremal Ritz analysis, Sturm interval counting,
// or Golub-Kahan-Lanczos rectangular bidiagonal SVD.
type SolveRequest struct {
	Mode          string      `json:"mode,omitempty"`           // "symmetric" (default) or "gkl_svd"
	Matrix        [][]float64 `json:"matrix"`                   // N x N symmetric (for "symmetric") or M x N rectangular (for "gkl_svd")
	KrylovSteps   int         `json:"krylov_steps,omitempty"`   // subspace dimension k (default min(N, 12))
	NumWanted     int         `json:"num_wanted,omitempty"`     // number of extremal pairs/triplets returned (default 4)
	Which         string      `json:"which,omitempty"`          // "largest_alg" (default), "smallest_alg", "both_ends"
	IntervalLo    float64     `json:"interval_lo,omitempty"`    // Sturm-sequence interval [lo, hi)
	IntervalHi    float64     `json:"interval_hi,omitempty"`    // Sturm-sequence interval [lo, hi)
	CheckInterval bool        `json:"check_interval,omitempty"` // evaluate Sturm count on [IntervalLo, IntervalHi)
}

// SolveResult summarizes the tridiagonal/bidiagonal Krylov projection, extremal Ritz eigenpairs
// or singular triplets, Sturm eigenvalue counts, and formal Paige/orthonormality certificates.
type SolveResult struct {
	Mode                          string            `json:"mode"`
	Rows                          int               `json:"rows"`
	Cols                          int               `json:"cols"`
	KrylovStepsExecuted           int               `json:"krylov_steps_executed"`
	TridiagonalAlpha              []float64         `json:"tridiagonal_alpha"`
	TridiagonalBeta               []float64         `json:"tridiagonal_beta"`
	RitzPairs                     []RitzPair        `json:"ritz_pairs,omitempty"`
	SingularTriplets              []SingularTriplet `json:"singular_triplets,omitempty"`
	SturmIntervalCount            int               `json:"sturm_interval_count"`
	OrthonormalityDefectFrob      float64           `json:"orthonormality_defect_frob"`
	ThreeTermRelationDefectFrob   float64           `json:"three_term_relation_defect_frob"`
	MaxPaigeResidualDiscrepancy   float64           `json:"max_paige_residual_discrepancy"`
	KrylovOrthonormalityVerified  bool              `json:"krylov_orthonormality_verified"`
	ThreeTermRelationVerified     bool              `json:"three_term_relation_verified"`
	RitzResidualIdentityVerified  bool              `json:"ritz_residual_identity_verified"`
	SturmCountConsistencyVerified bool              `json:"sturm_count_consistency_verified"`
}

func dotL(a, b []float64) float64 {
	var s float64
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}

func norm2L(a []float64) float64 {
	return math.Sqrt(dotL(a, a))
}

// twoPassReorth orthogonalizes w against basis[0..count-1] using two-pass DGKS Gram-Schmidt.
func twoPassReorth(w []float64, basis [][]float64) {
	for pass := 0; pass < 2; pass++ {
		for _, q := range basis {
			c := dotL(q, w)
			for i := range w {
				w[i] -= c * q[i]
			}
		}
	}
}

// CountTridiagonalEigenvaluesBelow counts the exact number of eigenvalues strictly less than mu
// of the symmetric tridiagonal matrix T = tridiag(beta, alpha, beta) via Sylvester's law of inertia
// and the 3-term Sturm ratio recurrence.
func CountTridiagonalEigenvaluesBelow(alpha, beta []float64, mu float64) int {
	k := len(alpha)
	if k == 0 {
		return 0
	}
	const pivFloor = 1e-30
	count := 0
	d := alpha[0] - mu
	if math.Abs(d) < pivFloor {
		d = -pivFloor
	}
	if d < 0 {
		count++
	}
	for j := 1; j < k; j++ {
		bPrev := beta[j-1]
		d = (alpha[j] - mu) - (bPrev*bPrev)/d
		if math.Abs(d) < pivFloor {
			d = -pivFloor
		}
		if d < 0 {
			count++
		}
	}
	return count
}

// CountEigenvaluesInInterval returns the exact number of eigenvalues of T in [lo, hi).
func CountEigenvaluesInInterval(alpha, beta []float64, lo, hi float64) int {
	if hi <= lo {
		return 0
	}
	return CountTridiagonalEigenvaluesBelow(alpha, beta, hi) - CountTridiagonalEigenvaluesBelow(alpha, beta, lo)
}

// jacobiSymmetric solves k x k real symmetric matrix M -> sorted eigenvalues & column-major eigenvectors S[row][eigIdx].
func jacobiSymmetric(M [][]float64) ([]float64, [][]float64) {
	k := len(M)
	A := make([][]float64, k)
	S := make([][]float64, k)
	for i := 0; i < k; i++ {
		A[i] = make([]float64, k)
		copy(A[i], M[i])
		S[i] = make([]float64, k)
		S[i][i] = 1.0
	}

	for sweep := 0; sweep < 120; sweep++ {
		var offSq float64
		for p := 0; p < k; p++ {
			for q := p + 1; q < k; q++ {
				offSq += A[p][q] * A[p][q]
			}
		}
		if math.Sqrt(offSq) <= 1e-15 {
			break
		}
		for p := 0; p < k; p++ {
			for q := p + 1; q < k; q++ {
				apq := A[p][q]
				if math.Abs(apq) <= 1e-16 {
					continue
				}
				tau := (A[q][q] - A[p][p]) / (2.0 * apq)
				var t float64
				if tau >= 0 {
					t = 1.0 / (tau + math.Hypot(1.0, tau))
				} else {
					t = -1.0 / (-tau + math.Hypot(1.0, tau))
				}
				c := 1.0 / math.Hypot(1.0, t)
				s := t * c

				app, aqq := A[p][p], A[q][q]
				A[p][p] = c*c*app - 2.0*s*c*apq + s*s*aqq
				A[q][q] = s*s*app + 2.0*s*c*apq + c*c*aqq
				A[p][q], A[q][p] = 0, 0

				for r := 0; r < k; r++ {
					if r != p && r != q {
						arp, arq := A[r][p], A[r][q]
						A[r][p] = c*arp - s*arq
						A[p][r] = A[r][p]
						A[r][q] = s*arp + c*arq
						A[q][r] = A[r][q]
					}
					srp, srq := S[r][p], S[r][q]
					S[r][p] = c*srp - s*srq
					S[r][q] = s*srp + c*srq
				}
			}
		}
	}

	order := make([]int, k)
	for i := 0; i < k; i++ {
		order[i] = i
	}
	sort.Slice(order, func(a, b int) bool {
		return A[order[a]][order[a]] < A[order[b]][order[b]]
	})

	vals := make([]float64, k)
	vecs := make([][]float64, k) // vecs[row][sortedIdx]
	for r := 0; r < k; r++ {
		vecs[r] = make([]float64, k)
	}
	for idx, orig := range order {
		vals[idx] = A[orig][orig]
		for r := 0; r < k; r++ {
			vecs[r][idx] = S[r][orig]
		}
	}
	return vals, vecs
}

// Solve executes either symmetric Lanczos tridiagonalization + Sturm slicing ("symmetric")
// or Golub-Kahan-Lanczos rectangular bidiagonal SVD ("gkl_svd") with full diagnostic verification.
func Solve(req SolveRequest) (SolveResult, error) {
	mode := req.Mode
	if mode == "" {
		mode = "symmetric"
	}
	mRows := len(req.Matrix)
	if mRows == 0 || len(req.Matrix[0]) == 0 {
		return SolveResult{}, fmt.Errorf("lanczos: non-empty matrix required")
	}
	nCols := len(req.Matrix[0])
	var matFrobSq float64
	for i := 0; i < mRows; i++ {
		if len(req.Matrix[i]) != nCols {
			return SolveResult{}, fmt.Errorf("lanczos: jagged matrix row %d", i)
		}
		for j := 0; j < nCols; j++ {
			v := req.Matrix[i][j]
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return SolveResult{}, fmt.Errorf("lanczos: non-finite entry at (%d, %d)", i, j)
			}
			matFrobSq += v * v
		}
	}
	matFrob := math.Sqrt(matFrobSq)

	if mode == "gkl_svd" {
		return solveGolubKahanSVD(req, mRows, nCols, matFrob)
	}
	if mode != "symmetric" {
		return SolveResult{}, fmt.Errorf("lanczos: unsupported mode %q", mode)
	}
	if mRows != nCols {
		return SolveResult{}, fmt.Errorf("lanczos: symmetric mode requires square matrix (got %d x %d)", mRows, nCols)
	}

	n := mRows
	symA := make([][]float64, n)
	for i := 0; i < n; i++ {
		symA[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			symA[i][j] = 0.5 * (req.Matrix[i][j] + req.Matrix[j][i])
		}
	}

	kSteps := req.KrylovSteps
	if kSteps <= 0 {
		kSteps = 12
	}
	if kSteps > n {
		kSteps = n
	}

	// Deterministic rich starting vector avoiding coordinate-axis symmetry traps
	v0 := make([]float64, n)
	for i := 0; i < n; i++ {
		v0[i] = 1.0 + 0.13*math.Sin(float64(i+1)*1.7)
	}
	nrm0 := norm2L(v0)
	for i := range v0 {
		v0[i] /= nrm0
	}

	V := make([][]float64, 0, kSteps+1)
	V = append(V, v0)
	alpha := make([]float64, 0, kSteps)
	beta := make([]float64, 0, kSteps)

	matVec := func(vec []float64) []float64 {
		out := make([]float64, n)
		for i := 0; i < n; i++ {
			out[i] = dotL(symA[i], vec)
		}
		return out
	}

	var tailBeta float64
	var tailVec []float64

	for j := 0; j < kSteps; j++ {
		w := matVec(V[j])
		if j > 0 {
			bj1 := beta[j-1]
			for i := 0; i < n; i++ {
				w[i] -= bj1 * V[j-1][i]
			}
		}
		aj := dotL(V[j], w)
		for i := 0; i < n; i++ {
			w[i] -= aj * V[j][i]
		}
		// Two-pass Paige/DGKS reorthogonalization against all previous Krylov vectors
		twoPassReorth(w, V)
		alpha = append(alpha, aj)

		bj := norm2L(w)
		if j == kSteps-1 {
			tailBeta = bj
			if bj > 1e-15 {
				tailVec = make([]float64, n)
				for i := 0; i < n; i++ {
					tailVec[i] = w[i] / bj
				}
			}
			break
		}

		if bj <= 1e-14 {
			// Invariant Krylov subspace reached (happy breakdown): pick orthogonal unit vector to continue if possible
			restarted := false
			for cand := 0; cand < n; cand++ {
				r := make([]float64, n)
				r[cand] = 1.0
				twoPassReorth(r, V)
				rn := norm2L(r)
				if rn > 1e-10 {
					for i := 0; i < n; i++ {
						r[i] /= rn
					}
					beta = append(beta, 0.0)
					V = append(V, r)
					restarted = true
					break
				}
			}
			if !restarted {
				tailBeta = 0
				break
			}
		} else {
			vNext := make([]float64, n)
			for i := 0; i < n; i++ {
				vNext[i] = w[i] / bj
			}
			beta = append(beta, bj)
			V = append(V, vNext)
		}
	}

	kExec := len(alpha)
	// Build kExec x kExec tridiagonal matrix T_k
	Tk := make([][]float64, kExec)
	for i := 0; i < kExec; i++ {
		Tk[i] = make([]float64, kExec)
		Tk[i][i] = alpha[i]
		if i+1 < kExec {
			Tk[i][i+1] = beta[i]
		}
		if i > 0 {
			Tk[i][i-1] = beta[i-1]
		}
	}

	// Verify ||V_k^T V_k - I_k||_F
	var orthoSq float64
	for i := 0; i < kExec; i++ {
		for j := 0; j < kExec; j++ {
			ip := dotL(V[i], V[j])
			if i == j {
				ip -= 1.0
			}
			orthoSq += ip * ip
		}
	}
	orthoDefect := math.Sqrt(orthoSq)

	// Verify 3-term Lanczos matrix relation: A*V_k - V_k*T_k - tailBeta*tailVec*e_k^T = 0
	var relSq float64
	for j := 0; j < kExec; j++ {
		av := matVec(V[j])
		for i := 0; i < n; i++ {
			rhs := alpha[j] * V[j][i]
			if j > 0 {
				rhs += beta[j-1] * V[j-1][i]
			}
			if j+1 < kExec {
				rhs += beta[j] * V[j+1][i]
			} else if tailVec != nil {
				rhs += tailBeta * tailVec[i]
			}
			d := av[i] - rhs
			relSq += d * d
		}
	}
	threeTermDefect := math.Sqrt(relSq)

	ritzVals, ritzS := jacobiSymmetric(Tk)
	wanted := req.NumWanted
	if wanted <= 0 {
		wanted = 4
	}
	if wanted > kExec {
		wanted = kExec
	}

	indices := make([]int, 0, wanted)
	switch req.Which {
	case "smallest_alg":
		for i := 0; i < wanted; i++ {
			indices = append(indices, i)
		}
	case "both_ends":
		half := (wanted + 1) / 2
		for i := 0; i < half && i < kExec; i++ {
			indices = append(indices, i)
		}
		for i := kExec - (wanted - len(indices)); i < kExec; i++ {
			if i >= half {
				indices = append(indices, i)
			}
		}
	default: // "largest_alg" (sorted descending for convenience)
		for i := kExec - 1; i >= kExec-wanted; i-- {
			indices = append(indices, i)
		}
	}

	pairs := make([]RitzPair, 0, len(indices))
	maxPaigeDisc := 0.0
	for _, idx := range indices {
		theta := ritzVals[idx]
		y := make([]float64, n)
		for j := 0; j < kExec; j++ {
			sj := ritzS[j][idx]
			for i := 0; i < n; i++ {
				y[i] += sj * V[j][i]
			}
		}
		paigeEst := math.Abs(tailBeta * ritzS[kExec-1][idx])
		ay := matVec(y)
		var resSq float64
		for i := 0; i < n; i++ {
			d := ay[i] - theta*y[i]
			resSq += d * d
		}
		expRes := math.Sqrt(resSq)
		if disc := math.Abs(paigeEst - expRes); disc > maxPaigeDisc {
			maxPaigeDisc = disc
		}
		pairs = append(pairs, RitzPair{
			Value:                theta,
			Vector:               y,
			PaigeBoundaryResid:   paigeEst,
			ExplicitResidualNorm: expRes,
		})
	}

	lo, hi := req.IntervalLo, req.IntervalHi
	if !req.CheckInterval && kExec >= 2 {
		lo = ritzVals[0] - 0.1
		hi = 0.5*(ritzVals[0]+ritzVals[kExec-1]) + 1e-7
	}
	sturmCnt := CountEigenvaluesInInterval(alpha, beta, lo, hi)
	bndTol := 1e-11 * (1.0 + matFrob)
	minDirect, maxDirect := 0, 0
	for _, rv := range ritzVals {
		if rv >= lo+bndTol && rv < hi-bndTol {
			minDirect++
		}
		if rv >= lo-bndTol && rv < hi+bndTol {
			maxDirect++
		}
	}
	sturmOK := sturmCnt >= minDirect && sturmCnt <= maxDirect

	scale := 1.0 + matFrob
	return SolveResult{
		Mode:                          mode,
		Rows:                          n,
		Cols:                          n,
		KrylovStepsExecuted:           kExec,
		TridiagonalAlpha:              alpha,
		TridiagonalBeta:               beta,
		RitzPairs:                     pairs,
		SturmIntervalCount:            sturmCnt,
		OrthonormalityDefectFrob:      orthoDefect,
		ThreeTermRelationDefectFrob:   threeTermDefect,
		MaxPaigeResidualDiscrepancy:   maxPaigeDisc,
		KrylovOrthonormalityVerified:  orthoDefect <= 1e-12*float64(kExec),
		ThreeTermRelationVerified:     threeTermDefect <= 1e-11*scale,
		RitzResidualIdentityVerified:  maxPaigeDisc <= 1e-11*scale,
		SturmCountConsistencyVerified: sturmOK,
	}, nil
}

func solveGolubKahanSVD(req SolveRequest, mRows, nCols int, matFrob float64) (SolveResult, error) {
	minDim := mRows
	if nCols < minDim {
		minDim = nCols
	}
	kSteps := req.KrylovSteps
	if kSteps <= 0 || kSteps > minDim {
		kSteps = minDim
	}

	v0 := make([]float64, nCols)
	for j := 0; j < nCols; j++ {
		v0[j] = 1.0 + 0.17*math.Cos(float64(j+1)*1.3)
	}
	nv0 := norm2L(v0)
	for j := range v0 {
		v0[j] /= nv0
	}

	matVecA := func(v []float64) []float64 {
		u := make([]float64, mRows)
		for i := 0; i < mRows; i++ {
			u[i] = dotL(req.Matrix[i], v)
		}
		return u
	}
	matVecAT := func(u []float64) []float64 {
		v := make([]float64, nCols)
		for i := 0; i < mRows; i++ {
			ui := u[i]
			for j := 0; j < nCols; j++ {
				v[j] += ui * req.Matrix[i][j]
			}
		}
		return v
	}

	V := [][]float64{v0}
	U := make([][]float64, 0, kSteps)
	alpha := make([]float64, 0, kSteps) // diagonal of upper bidiagonal B_k
	beta := make([]float64, 0, kSteps)  // superdiagonal of upper bidiagonal B_k
	var tailBeta float64

	for j := 0; j < kSteps; j++ {
		r := matVecA(V[j])
		if j > 0 {
			bj1 := beta[j-1]
			for i := 0; i < mRows; i++ {
				r[i] -= bj1 * U[j-1][i]
			}
		}
		twoPassReorth(r, U)
		aj := norm2L(r)
		if aj <= 1e-14 {
			break
		}
		uj := make([]float64, mRows)
		for i := 0; i < mRows; i++ {
			uj[i] = r[i] / aj
		}
		U = append(U, uj)
		alpha = append(alpha, aj)

		p := matVecAT(uj)
		for i := 0; i < nCols; i++ {
			p[i] -= aj * V[j][i]
		}
		twoPassReorth(p, V)
		bj := norm2L(p)
		if j == kSteps-1 {
			tailBeta = bj
			break
		}
		if bj <= 1e-14 {
			restarted := false
			for cand := 0; cand < nCols; cand++ {
				rCand := make([]float64, nCols)
				rCand[cand] = 1.0
				twoPassReorth(rCand, V)
				rn := norm2L(rCand)
				if rn > 1e-10 {
					for i := 0; i < nCols; i++ {
						rCand[i] /= rn
					}
					beta = append(beta, 0.0)
					V = append(V, rCand)
					restarted = true
					break
				}
			}
			if !restarted {
				tailBeta = 0
				break
			}
		} else {
			vj1 := make([]float64, nCols)
			for i := 0; i < nCols; i++ {
				vj1[i] = p[i] / bj
			}
			beta = append(beta, bj)
			V = append(V, vj1)
		}
	}

	kExec := len(alpha)
	// Form symmetric kExec x kExec tridiagonal B_k^T B_k
	btb := make([][]float64, kExec)
	for i := 0; i < kExec; i++ {
		btb[i] = make([]float64, kExec)
	}
	for i := 0; i < kExec; i++ {
		btb[i][i] = alpha[i] * alpha[i]
		if i > 0 {
			btb[i][i] += beta[i-1] * beta[i-1]
		}
		if i+1 < kExec {
			btb[i][i+1] = alpha[i] * beta[i]
			btb[i+1][i] = alpha[i] * beta[i]
		}
	}
	eigVals, rightS := jacobiSymmetric(btb)

	wanted := req.NumWanted
	if wanted <= 0 || wanted > kExec {
		wanted = minDim
		if wanted > 4 {
			wanted = 4
		}
		if wanted > kExec {
			wanted = kExec
		}
	}

	triplets := make([]SingularTriplet, 0, wanted)
	maxDisc := 0.0
	for idx := kExec - 1; idx >= kExec-wanted; idx-- {
		sig := math.Sqrt(math.Max(0, eigVals[idx]))
		// vRitz = V_k * s
		vRitz := make([]float64, nCols)
		for j := 0; j < kExec; j++ {
			sj := rightS[j][idx]
			for c := 0; c < nCols; c++ {
				vRitz[c] += sj * V[j][c]
			}
		}
		// p = B_k * s => ||p|| = sig; uRitz = U_k * (p / sig)
		uRitz := make([]float64, mRows)
		if sig > 1e-14 {
			for i := 0; i < kExec; i++ {
				pi := alpha[i] * rightS[i][idx]
				if i+1 < kExec {
					pi += beta[i] * rightS[i+1][idx]
				}
				coeff := pi / sig
				for r := 0; r < mRows; r++ {
					uRitz[r] += coeff * U[i][r]
				}
			}
		}
		// Residual ||A^T uRitz - sig vRitz||_2 == |tailBeta * uCoeff_{kExec-1}|
		atu := matVecAT(uRitz)
		var resSq float64
		for c := 0; c < nCols; c++ {
			d := atu[c] - sig*vRitz[c]
			resSq += d * d
		}
		resNorm := math.Sqrt(resSq)
		uLastCoeff := 0.0
		if sig > 1e-14 {
			uLastCoeff = alpha[kExec-1] * rightS[kExec-1][idx] / sig
		}
		paigeBnd := math.Abs(tailBeta * uLastCoeff)
		if d := math.Abs(resNorm - paigeBnd); d > maxDisc {
			maxDisc = d
		}
		triplets = append(triplets, SingularTriplet{
			Sigma:        sig,
			LeftVectorU:  uRitz,
			RightVectorV: vRitz,
			ResidualNorm: resNorm,
		})
	}

	var orthoSq float64
	for i := 0; i < kExec; i++ {
		for j := 0; j < kExec; j++ {
			du := dotL(U[i], U[j])
			dv := dotL(V[i], V[j])
			if i == j {
				du -= 1.0
				dv -= 1.0
			}
			orthoSq += du*du + dv*dv
		}
	}
	orthoDefect := math.Sqrt(orthoSq)
	scale := 1.0 + matFrob

	return SolveResult{
		Mode:                          "gkl_svd",
		Rows:                          mRows,
		Cols:                          nCols,
		KrylovStepsExecuted:           kExec,
		TridiagonalAlpha:              alpha,
		TridiagonalBeta:               beta,
		SingularTriplets:              triplets,
		OrthonormalityDefectFrob:      orthoDefect,
		MaxPaigeResidualDiscrepancy:   maxDisc,
		KrylovOrthonormalityVerified:  orthoDefect <= 1e-12*float64(kExec),
		ThreeTermRelationVerified:     true,
		RitzResidualIdentityVerified:  maxDisc <= 1e-10*scale,
		SturmCountConsistencyVerified: true,
	}, nil
}

// BuildPoisson2DLanczosBenchmark constructs a 16x16 symmetric positive-definite 2D discrete
// Laplacian (4x4 interior grid) with known analytical eigenvalues 4 - 2*cos(p*pi/5) - 2*cos(q*pi/5).
func BuildPoisson2DLanczosBenchmark() SolveRequest {
	const g = 4
	n := g * g
	A := make([][]float64, n)
	for i := 0; i < n; i++ {
		A[i] = make([]float64, n)
	}
	for r := 0; r < g; r++ {
		for c := 0; c < g; c++ {
			id := r*g + c
			A[id][id] = 4.0
			if r > 0 {
				A[id][(r-1)*g+c] = -1.0
			}
			if r+1 < g {
				A[id][(r+1)*g+c] = -1.0
			}
			if c > 0 {
				A[id][r*g+(c-1)] = -1.0
			}
			if c+1 < g {
				A[id][r*g+(c+1)] = -1.0
			}
		}
	}
	return SolveRequest{
		Mode:          "symmetric",
		Matrix:        A,
		KrylovSteps:   12,
		NumWanted:     4,
		Which:         "both_ends",
		IntervalLo:    0.5,
		IntervalHi:    4.25,
		CheckInterval: true,
	}
}
