package dmd

import (
	"errors"
	"math"
	"math/cmplx"
	"sort"
)

// EigenMode describes a single complex Dynamic Mode Decomposition / Koopman mode.
type EigenMode struct {
	Index              int       `json:"index"`
	DiscreteEigenReal  float64   `json:"discrete_eigen_real"`
	DiscreteEigenImag  float64   `json:"discrete_eigen_imag"`
	Modulus            float64   `json:"modulus"`
	GrowthRate         float64   `json:"growth_rate"`
	AngularFrequency   float64   `json:"angular_frequency"`
	FrequencyHz        float64   `json:"frequency_hz"`
	ModeReal           []float64 `json:"mode_real"`
	ModeImag           []float64 `json:"mode_imag"`
	EigenResidualL2    float64   `json:"eigen_residual_l2"`
}

// DMDRequest configures a Dynamic Mode Decomposition (DMD) analysis.
type DMDRequest struct {
	// Snapshots is an N x M matrix (N spatial states, M time steps, M >= 3).
	Snapshots  [][]float64 `json:"snapshots"`
	Dt         float64     `json:"dt"`
	TargetRank int         `json:"target_rank"`
}

// DMDResult contains the SVD spectrum, reduced Koopman operator A_tilde, complex eigenmodes, and reconstruction metrics.
type DMDResult struct {
	NumSpatialStates        int         `json:"num_spatial_states"`
	NumTimeSteps            int         `json:"num_time_steps"`
	TruncationRank          int         `json:"truncation_rank"`
	SingularValues          []float64   `json:"singular_values"`
	EnergyCapturedRatio     float64     `json:"energy_captured_ratio"`
	ReducedKoopmanOperator  [][]float64 `json:"reduced_koopman_operator"`
	Modes                   []EigenMode `json:"modes"`
	ReconstructedSnapshots  [][]float64 `json:"reconstructed_snapshots"`
	RelativeReconstructionL2 float64    `json:"relative_reconstruction_l2"`
	MaxEigenResidualL2      float64     `json:"max_eigen_residual_l2"`
	OrthonormalityError     float64     `json:"orthonormality_error"`
	SpectralInvariantsValid bool        `json:"spectral_invariants_valid"`
}

// ComputeDMD performs Peter Schmid's Exact Dynamic Mode Decomposition and Koopman spectral extraction.
func ComputeDMD(req DMDRequest) (DMDResult, error) {
	nStates := len(req.Snapshots)
	if nStates == 0 {
		return DMDResult{}, errors.New("dmd: snapshots must have at least one spatial state")
	}
	mSteps := len(req.Snapshots[0])
	if mSteps < 3 {
		return DMDResult{}, errors.New("dmd: snapshots must have at least 3 time steps")
	}
	for i := 0; i < nStates; i++ {
		if len(req.Snapshots[i]) != mSteps {
			return DMDResult{}, errors.New("dmd: inconsistent snapshot row length")
		}
	}
	dt := req.Dt
	if dt <= 0 {
		dt = 1.0
	}

	cols := mSteps - 1
	X := make([][]float64, nStates)
	Xp := make([][]float64, nStates)
	for i := 0; i < nStates; i++ {
		X[i] = make([]float64, cols)
		Xp[i] = make([]float64, cols)
		copy(X[i], req.Snapshots[i][:cols])
		copy(Xp[i], req.Snapshots[i][1:mSteps])
	}

	// Compute thin SVD of X (nStates x cols) via Jacobi eigendecomposition of Gram matrix G = X^T X (cols x cols)
	G := make([][]float64, cols)
	for i := 0; i < cols; i++ {
		G[i] = make([]float64, cols)
	}
	for i := 0; i < cols; i++ {
		for j := i; j < cols; j++ {
			sum := 0.0
			for k := 0; k < nStates; k++ {
				sum += X[k][i] * X[k][j]
			}
			G[i][j] = sum
			G[j][i] = sum
		}
	}

	eigVals, eigVecs := jacobiSymmetricEigen(G)
	type svPair struct {
		sigma float64
		vCol  []float64
	}
	pairs := make([]svPair, cols)
	totalEnergy := 0.0
	for j := 0; j < cols; j++ {
		ev := eigVals[j]
		if ev < 0 {
			ev = 0
		}
		sig := math.Sqrt(ev)
		totalEnergy += ev
		vCol := make([]float64, cols)
		for i := 0; i < cols; i++ {
			vCol[i] = eigVecs[i][j]
		}
		pairs[j] = svPair{sigma: sig, vCol: vCol}
	}
	sort.Slice(pairs, func(i, j int) bool {
		return pairs[i].sigma > pairs[j].sigma
	})

	maxRank := nStates
	if cols < maxRank {
		maxRank = cols
	}
	rank := req.TargetRank
	if rank <= 0 || rank > maxRank {
		rank = 0
		sigMax := pairs[0].sigma
		for i := 0; i < maxRank; i++ {
			if pairs[i].sigma > 1e-10*sigMax {
				rank++
			}
		}
		if rank == 0 {
			rank = 1
		}
	}

	// Construct Ur (nStates x rank), Sigmar (rank), Vr (cols x rank)
	sigmas := make([]float64, rank)
	Ur := make([][]float64, nStates)
	for i := 0; i < nStates; i++ {
		Ur[i] = make([]float64, rank)
	}
	Vr := make([][]float64, cols)
	for i := 0; i < cols; i++ {
		Vr[i] = make([]float64, rank)
	}

	capturedEnergy := 0.0
	for k := 0; k < rank; k++ {
		sig := pairs[k].sigma
		if sig < 1e-14 {
			rank = k
			sigmas = sigmas[:rank]
			break
		}
		sigmas[k] = sig
		capturedEnergy += sig * sig
		for j := 0; j < cols; j++ {
			Vr[j][k] = pairs[k].vCol[j]
		}
		// u_k = (X * v_k) / sigma_k
		for i := 0; i < nStates; i++ {
			sum := 0.0
			for j := 0; j < cols; j++ {
				sum += X[i][j] * Vr[j][k]
			}
			Ur[i][k] = sum / sig
		}
	}

	energyRatio := 1.0
	if totalEnergy > 0 {
		energyRatio = capturedEnergy / totalEnergy
	}

	// Verify orthonormality ||Ur^T Ur - I||_F
	orthoErr := 0.0
	for i := 0; i < rank; i++ {
		for j := 0; j < rank; j++ {
			dot := 0.0
			for k := 0; k < nStates; k++ {
				dot += Ur[k][i] * Ur[k][j]
			}
			target := 0.0
			if i == j {
				target = 1.0
			}
			diff := dot - target
			orthoErr += diff * diff
		}
	}
	orthoErr = math.Sqrt(orthoErr)

	// Compute K = X' * Vr * Sigma_r^{-1} (nStates x rank)
	K := make([][]float64, nStates)
	for i := 0; i < nStates; i++ {
		K[i] = make([]float64, rank)
		for k := 0; k < rank; k++ {
			sum := 0.0
			for j := 0; j < cols; j++ {
				sum += Xp[i][j] * Vr[j][k]
			}
			K[i][k] = sum / sigmas[k]
		}
	}

	// Compute A_tilde = Ur^T * K (rank x rank)
	Atilde := make([][]float64, rank)
	for i := 0; i < rank; i++ {
		Atilde[i] = make([]float64, rank)
		for j := 0; j < rank; j++ {
			sum := 0.0
			for k := 0; k < nStates; k++ {
				sum += Ur[k][i] * K[k][j]
			}
			Atilde[i][j] = sum
		}
	}

	// Compute eigenvalues & right eigenvectors of Atilde (rank x rank)
	eigs, vecs := solveRealMatrixComplexEigen(Atilde)

	modes := make([]EigenMode, len(eigs))
	maxResidual := 0.0
	for mIdx, mu := range eigs {
		w := vecs[mIdx]
		// Residual ||Atilde * w - mu * w||_2
		resSq := 0.0
		for i := 0; i < rank; i++ {
			var aw complex128
			for j := 0; j < rank; j++ {
				aw += complex(Atilde[i][j], 0) * w[j]
			}
			diff := aw - mu*w[i]
			resSq += real(diff)*real(diff) + imag(diff)*imag(diff)
		}
		resNorm := math.Sqrt(resSq)
		if resNorm > maxResidual {
			maxResidual = resNorm
		}

		// Exact DMD Mode phi = K * w (nStates x 1)
		phiReal := make([]float64, nStates)
		phiImag := make([]float64, nStates)
		phiNormSq := 0.0
		for i := 0; i < nStates; i++ {
			var val complex128
			for j := 0; j < rank; j++ {
				val += complex(K[i][j], 0) * w[j]
			}
			phiReal[i] = real(val)
			phiImag[i] = imag(val)
			phiNormSq += phiReal[i]*phiReal[i] + phiImag[i]*phiImag[i]
		}
		phiNorm := math.Sqrt(phiNormSq)
		if phiNorm > 1e-14 {
			for i := 0; i < nStates; i++ {
				phiReal[i] /= phiNorm
				phiImag[i] /= phiNorm
			}
		}

		mod := cmplx.Abs(mu)
		growth := 0.0
		if mod > 1e-15 {
			growth = math.Log(mod) / dt
		}
		omega := cmplx.Phase(mu) / dt

		modes[mIdx] = EigenMode{
			Index:             mIdx,
			DiscreteEigenReal: real(mu),
			DiscreteEigenImag: imag(mu),
			Modulus:           mod,
			GrowthRate:        growth,
			AngularFrequency:  omega,
			FrequencyHz:       omega / (2.0 * math.Pi),
			ModeReal:          phiReal,
			ModeImag:          phiImag,
			EigenResidualL2:   resNorm,
		}
	}

	// Reconstruct snapshots: X_hat[:, 0] = Snapshots[:, 0], and X_hat[:, t+1] = Ur * Atilde * Ur^T * X[:, t]
	recon := make([][]float64, nStates)
	for i := 0; i < nStates; i++ {
		recon[i] = make([]float64, mSteps)
		recon[i][0] = req.Snapshots[i][0]
	}
	errSq := 0.0
	normSq := 0.0
	for i := 0; i < nStates; i++ {
		normSq += req.Snapshots[i][0] * req.Snapshots[i][0]
	}

	for t := 0; t < cols; t++ {
		// z_r = Ur^T * X[:, t]
		zr := make([]float64, rank)
		for k := 0; k < rank; k++ {
			sum := 0.0
			for i := 0; i < nStates; i++ {
				sum += Ur[i][k] * X[i][t]
			}
			zr[k] = sum
		}
		// next_r = Atilde * zr
		nextR := make([]float64, rank)
		for k := 0; k < rank; k++ {
			sum := 0.0
			for j := 0; j < rank; j++ {
				sum += Atilde[k][j] * zr[j]
			}
			nextR[k] = sum
		}
		// x_next = Ur * nextR
		for i := 0; i < nStates; i++ {
			sum := 0.0
			for k := 0; k < rank; k++ {
				sum += Ur[i][k] * nextR[k]
			}
			recon[i][t+1] = sum
			diff := sum - Xp[i][t]
			errSq += diff * diff
			normSq += Xp[i][t] * Xp[i][t]
		}
	}

	relErr := 0.0
	if normSq > 0 {
		relErr = math.Sqrt(errSq / normSq)
	}

	return DMDResult{
		NumSpatialStates:         nStates,
		NumTimeSteps:             mSteps,
		TruncationRank:           rank,
		SingularValues:           sigmas,
		EnergyCapturedRatio:      energyRatio,
		ReducedKoopmanOperator:   Atilde,
		Modes:                    modes,
		ReconstructedSnapshots:   recon,
		RelativeReconstructionL2: relErr,
		MaxEigenResidualL2:       maxResidual,
		OrthonormalityError:      orthoErr,
		SpectralInvariantsValid:  orthoErr < 1e-8 && maxResidual < 1e-7,
	}, nil
}

// jacobiSymmetricEigen computes all eigenvalues and eigenvectors of a real symmetric matrix A.
func jacobiSymmetricEigen(A [][]float64) ([]float64, [][]float64) {
	n := len(A)
	D := make([][]float64, n)
	V := make([][]float64, n)
	for i := 0; i < n; i++ {
		D[i] = make([]float64, n)
		copy(D[i], A[i])
		V[i] = make([]float64, n)
		V[i][i] = 1.0
	}

	for sweep := 0; sweep < 100; sweep++ {
		maxOff := 0.0
		p, q := 0, 1
		for i := 0; i < n; i++ {
			for j := i + 1; j < n; j++ {
				if math.Abs(D[i][j]) > maxOff {
					maxOff = math.Abs(D[i][j])
					p, q = i, j
				}
			}
		}
		if maxOff < 1e-15 {
			break
		}
		app := D[p][p]
		aqq := D[q][q]
		apq := D[p][q]
		tau := (aqq - app) / (2.0 * apq)
		var t float64
		if tau >= 0 {
			t = 1.0 / (tau + math.Sqrt(1.0+tau*tau))
		} else {
			t = -1.0 / (-tau + math.Sqrt(1.0+tau*tau))
		}
		c := 1.0 / math.Sqrt(1.0+t*t)
		s := t * c

		D[p][p] = app - t*apq
		D[q][q] = aqq + t*apq
		D[p][q] = 0.0
		D[q][p] = 0.0
		for k := 0; k < n; k++ {
			if k != p && k != q {
				dkp := D[k][p]
				dkq := D[k][q]
				D[k][p] = c*dkp - s*dkq
				D[p][k] = D[k][p]
				D[k][q] = s*dkp + c*dkq
				D[q][k] = D[k][q]
			}
			vkp := V[k][p]
			vkq := V[k][q]
			V[k][p] = c*vkp - s*vkq
			V[k][q] = s*vkp + c*vkq
		}
	}

	vals := make([]float64, n)
	for i := 0; i < n; i++ {
		vals[i] = D[i][i]
	}
	return vals, V
}

// solveRealMatrixComplexEigen extracts complex eigenvalues and right eigenvectors of an r x r real matrix M.
func solveRealMatrixComplexEigen(M [][]float64) ([]complex128, [][]complex128) {
	r := len(M)
	if r == 1 {
		return []complex128{complex(M[0][0], 0)}, [][]complex128{{1}}
	}
	if r == 2 {
		tr := M[0][0] + M[1][1]
		det := M[0][0]*M[1][1] - M[0][1]*M[1][0]
		disc := tr*tr - 4.0*det
		var eigs []complex128
		if disc >= 0 {
			sq := math.Sqrt(disc)
			eigs = []complex128{
				complex(0.5*(tr+sq), 0),
				complex(0.5*(tr-sq), 0),
			}
		} else {
			sq := math.Sqrt(-disc)
			eigs = []complex128{
				complex(0.5*tr, 0.5*sq),
				complex(0.5*tr, -0.5*sq),
			}
		}
		vecs := make([][]complex128, 2)
		for k, mu := range eigs {
			vecs[k] = computeComplexNullvector(M, mu)
		}
		return eigs, vecs
	}

	// General r x r QR iteration with Wilkinson shift on complex representation
	C := make([][]complex128, r)
	for i := 0; i < r; i++ {
		C[i] = make([]complex128, r)
		for j := 0; j < r; j++ {
			C[i][j] = complex(M[i][j], 0)
		}
	}
	eigs := complexQREigenvalues(C)
	vecs := make([][]complex128, len(eigs))
	for k, mu := range eigs {
		vecs[k] = computeComplexNullvector(M, mu)
	}
	return eigs, vecs
}

func complexQREigenvalues(A [][]complex128) []complex128 {
	n := len(A)
	H := make([][]complex128, n)
	for i := 0; i < n; i++ {
		H[i] = make([]complex128, n)
		copy(H[i], A[i])
	}

	eigs := make([]complex128, 0, n)
	active := n
	for iter := 0; iter < 500 && active > 1; iter++ {
		if cmplx.Abs(H[active-1][active-2]) < 1e-13 {
			eigs = append(eigs, H[active-1][active-1])
			active--
			continue
		}
		// Wilkinson shift from bottom 2x2 block
		a := H[active-2][active-2]
		b := H[active-2][active-1]
		c := H[active-1][active-2]
		d := H[active-1][active-1]
		tr := a + d
		det := a*d - b*c
		disc := cmplx.Sqrt(tr*tr - 4*det)
		mu1 := 0.5 * (tr + disc)
		mu2 := 0.5 * (tr - disc)
		shift := mu1
		if cmplx.Abs(mu2-d) < cmplx.Abs(mu1-d) {
			shift = mu2
		}
		if iter%30 == 29 {
			// Exceptional shift to break symmetry
			shift += complex(0.013, 0.017)
		}

		for i := 0; i < active; i++ {
			H[i][i] -= shift
		}
		Q, R := complexQRDecomp(H, active)
		// H[:active,:active] = R * Q + shift * I
		for i := 0; i < active; i++ {
			for j := 0; j < active; j++ {
				var sum complex128
				for k := 0; k < active; k++ {
					sum += R[i][k] * Q[k][j]
				}
				if i == j {
					sum += shift
				}
				H[i][j] = sum
			}
		}
	}
	for i := active - 1; i >= 0; i-- {
		eigs = append(eigs, H[i][i])
	}
	return eigs
}

func complexQRDecomp(A [][]complex128, m int) ([][]complex128, [][]complex128) {
	Q := make([][]complex128, m)
	R := make([][]complex128, m)
	for i := 0; i < m; i++ {
		Q[i] = make([]complex128, m)
		R[i] = make([]complex128, m)
	}
	for j := 0; j < m; j++ {
		v := make([]complex128, m)
		for i := 0; i < m; i++ {
			v[i] = A[i][j]
		}
		for i := 0; i < j; i++ {
			var dot complex128
			for k := 0; k < m; k++ {
				dot += cmplx.Conj(Q[k][i]) * v[k]
			}
			R[i][j] = dot
			for k := 0; k < m; k++ {
				v[k] -= dot * Q[k][i]
			}
		}
		normSq := 0.0
		for k := 0; k < m; k++ {
			normSq += real(v[k])*real(v[k]) + imag(v[k])*imag(v[k])
		}
		norm := math.Sqrt(normSq)
		R[j][j] = complex(norm, 0)
		if norm > 1e-15 {
			for k := 0; k < m; k++ {
				Q[k][j] = v[k] / complex(norm, 0)
			}
		} else {
			Q[j][j] = 1
		}
	}
	return Q, R
}

func computeComplexNullvector(M [][]float64, mu complex128) []complex128 {
	r := len(M)
	if r == 2 {
		a00 := complex(M[0][0], 0) - mu
		a01 := complex(M[0][1], 0)
		a10 := complex(M[1][0], 0)
		a11 := complex(M[1][1], 0) - mu
		var v0, v1 complex128
		if cmplx.Abs(a00)+cmplx.Abs(a01) >= cmplx.Abs(a10)+cmplx.Abs(a11) {
			if cmplx.Abs(a01) >= cmplx.Abs(a00) {
				v0 = 1
				v1 = -a00 / a01
			} else {
				v1 = 1
				v0 = -a01 / a00
			}
		} else {
			if cmplx.Abs(a11) >= cmplx.Abs(a10) {
				v0 = 1
				v1 = -a10 / a11
			} else {
				v1 = 1
				v0 = -a11 / a10
			}
		}
		norm := math.Hypot(cmplx.Abs(v0), cmplx.Abs(v1))
		return []complex128{v0 / complex(norm, 0), v1 / complex(norm, 0)}
	}

	// Inverse iteration on (M - (mu + eps) I) v = b
	vec := make([]complex128, r)
	for i := 0; i < r; i++ {
		vec[i] = complex(1.0/float64(i+1), 0.1*float64(i+1))
	}
	for iter := 0; iter < 8; iter++ {
		A := make([][]complex128, r)
		b := make([]complex128, r)
		for i := 0; i < r; i++ {
			A[i] = make([]complex128, r)
			for j := 0; j < r; j++ {
				A[i][j] = complex(M[i][j], 0)
				if i == j {
					A[i][j] -= mu + complex(1e-12, -1e-12)
				}
			}
			b[i] = vec[i]
		}
		next := solveComplexLinearSystem(A, b)
		normSq := 0.0
		for i := 0; i < r; i++ {
			normSq += real(next[i])*real(next[i]) + imag(next[i])*imag(next[i])
		}
		norm := math.Sqrt(normSq)
		if norm > 1e-15 {
			for i := 0; i < r; i++ {
				vec[i] = next[i] / complex(norm, 0)
			}
		}
	}
	return vec
}

func solveComplexLinearSystem(A [][]complex128, b []complex128) []complex128 {
	n := len(b)
	for k := 0; k < n; k++ {
		piv := k
		maxAbs := cmplx.Abs(A[k][k])
		for i := k + 1; i < n; i++ {
			if cmplx.Abs(A[i][k]) > maxAbs {
				maxAbs = cmplx.Abs(A[i][k])
				piv = i
			}
		}
		A[k], A[piv] = A[piv], A[k]
		b[k], b[piv] = b[piv], b[k]
		if cmplx.Abs(A[k][k]) < 1e-15 {
			A[k][k] = complex(1e-15, 0)
		}
		for i := k + 1; i < n; i++ {
			factor := A[i][k] / A[k][k]
			for j := k; j < n; j++ {
				A[i][j] -= factor * A[k][j]
			}
			b[i] -= factor * b[k]
		}
	}
	x := make([]complex128, n)
	for i := n - 1; i >= 0; i-- {
		sum := b[i]
		for j := i + 1; j < n; j++ {
			sum -= A[i][j] * x[j]
		}
		x[i] = sum / A[i][i]
	}
	return x
}
