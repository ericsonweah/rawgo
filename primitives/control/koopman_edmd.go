package control

import (
	"fmt"
	"math"
	"math/cmplx"
	"sort"
)

// KoopmanDictionary maps nonlinear state vectors x in R^d into a lifted observable
// space psi(x) in R^M whose leading coordinates preserve exact linear state reconstruction
// C_state * psi(x) = x.
type KoopmanDictionary interface {
	StateDim() int
	LiftedDim() int
	Lift(x []float64) ([]float64, error)
	ProjectState(psi []float64) []float64
	StateProjectionMatrix() [][]float64
}

// PolynomialDictionary evaluates multivariate monomials up to total degree MaxDegree.
// Ordering convention:
//   - Indices 0 .. StateDim-1: degree-1 state coordinates [x_0, ..., x_{d-1}]
//   - Index StateDim: degree-0 constant observable 1.0
//   - Indices StateDim+1 .. M-1: total-degree 2 .. MaxDegree monomials in graded lexicographic order
//
// Because indices 0 .. d-1 are the exact state coordinates, C_state = [I_d, 0] satisfies
// ProjectState(Lift(x)) == x identically.
type PolynomialDictionary struct {
	stateDim  int
	maxDegree int
	exponents [][]int
}

func generateHomogeneousExponents(dim, degree int) [][]int {
	if dim == 1 {
		return [][]int{{degree}}
	}
	var out [][]int
	for first := degree; first >= 0; first-- {
		sub := generateHomogeneousExponents(dim-1, degree-first)
		for _, tail := range sub {
			row := make([]int, dim)
			row[0] = first
			copy(row[1:], tail)
			out = append(out, row)
		}
	}
	return out
}

// NewPolynomialDictionary constructs a multivariate monomial dictionary up to total degree maxDegree >= 1.
func NewPolynomialDictionary(stateDim int, maxDegree int) (*PolynomialDictionary, error) {
	if stateDim <= 0 || maxDegree < 1 {
		return nil, fmt.Errorf("control: invalid polynomial dictionary stateDim=%d maxDegree=%d", stateDim, maxDegree)
	}
	var exps [][]int
	// 1. Degree-1 state coordinates [x_0, ..., x_{d-1}] in indices 0 .. d-1.
	for i := 0; i < stateDim; i++ {
		e := make([]int, stateDim)
		e[i] = 1
		exps = append(exps, e)
	}
	// 2. Degree-0 constant monomial 1 at index d.
	exps = append(exps, make([]int, stateDim))
	// 3. Higher-order monomials of total degree 2 .. maxDegree.
	for deg := 2; deg <= maxDegree; deg++ {
		exps = append(exps, generateHomogeneousExponents(stateDim, deg)...)
	}
	return &PolynomialDictionary{
		stateDim:  stateDim,
		maxDegree: maxDegree,
		exponents: exps,
	}, nil
}

// StateDim returns the physical state space dimension d.
func (p *PolynomialDictionary) StateDim() int { return p.stateDim }

// LiftedDim returns the lifted observable dimension M.
func (p *PolynomialDictionary) LiftedDim() int { return len(p.exponents) }

// Exponents returns a deep copy of the M x d monomial multi-index table.
func (p *PolynomialDictionary) Exponents() [][]int {
	out := make([][]int, len(p.exponents))
	for i, e := range p.exponents {
		out[i] = append([]int(nil), e...)
	}
	return out
}

// Lift evaluates psi(x) in R^M.
func (p *PolynomialDictionary) Lift(x []float64) ([]float64, error) {
	if len(x) != p.stateDim {
		return nil, ErrInvalidMatrixDimensions
	}
	psi := make([]float64, len(p.exponents))
	for i := 0; i < p.stateDim; i++ {
		if math.IsNaN(x[i]) || math.IsInf(x[i], 0) {
			return nil, fmt.Errorf("control: NaN/Inf state entry at %d", i)
		}
		psi[i] = x[i]
	}
	psi[p.stateDim] = 1.0
	for m := p.stateDim + 1; m < len(p.exponents); m++ {
		prod := 1.0
		expRow := p.exponents[m]
		for d := 0; d < p.stateDim; d++ {
			switch expRow[d] {
			case 0:
			case 1:
				prod *= x[d]
			case 2:
				prod *= x[d] * x[d]
			default:
				prod *= math.Pow(x[d], float64(expRow[d]))
			}
		}
		psi[m] = prod
	}
	return psi, nil
}

// ProjectState extracts x = C_state * psi from the leading d state coordinates.
func (p *PolynomialDictionary) ProjectState(psi []float64) []float64 {
	out := make([]float64, p.stateDim)
	copy(out, psi[:min(len(psi), p.stateDim)])
	return out
}

// StateProjectionMatrix returns the exact d x M matrix C_state = [I_d, 0].
func (p *PolynomialDictionary) StateProjectionMatrix() [][]float64 {
	c := sylvZeros(p.stateDim, len(p.exponents))
	for i := 0; i < p.stateDim; i++ {
		c[i][i] = 1.0
	}
	return c
}

// RBFDictionary concatenates exact state coordinates [x_0, ..., x_{d-1}] with K Gaussian
// radial basis functions exp(-gamma * ||x - c_k||_2^2), guaranteeing exact linear state
// projection C_state * psi(x) = x alongside localized nonlinear kernel features.
type RBFDictionary struct {
	stateDim int
	centers  [][]float64
	gamma    float64
}

// NewRBFDictionary constructs a state-inclusive Gaussian RBF observable dictionary.
func NewRBFDictionary(stateDim int, centers [][]float64, gamma float64) (*RBFDictionary, error) {
	if stateDim <= 0 || gamma <= 0 || math.IsNaN(gamma) || math.IsInf(gamma, 0) {
		return nil, fmt.Errorf("control: invalid RBF dictionary stateDim=%d gamma=%v", stateDim, gamma)
	}
	clonedCenters := make([][]float64, len(centers))
	for k, c := range centers {
		if len(c) != stateDim {
			return nil, ErrInvalidMatrixDimensions
		}
		clonedCenters[k] = append([]float64(nil), c...)
	}
	return &RBFDictionary{
		stateDim: stateDim,
		centers:  clonedCenters,
		gamma:    gamma,
	}, nil
}

// StateDim returns the physical state space dimension d.
func (r *RBFDictionary) StateDim() int { return r.stateDim }

// LiftedDim returns the lifted observable dimension M = d + len(centers).
func (r *RBFDictionary) LiftedDim() int { return r.stateDim + len(r.centers) }

// Lift evaluates psi(x) = [x_0, ..., x_{d-1}, exp(-gamma*||x - c_0||^2), ...]^T.
func (r *RBFDictionary) Lift(x []float64) ([]float64, error) {
	if len(x) != r.stateDim {
		return nil, ErrInvalidMatrixDimensions
	}
	psi := make([]float64, r.stateDim+len(r.centers))
	for i := 0; i < r.stateDim; i++ {
		if math.IsNaN(x[i]) || math.IsInf(x[i], 0) {
			return nil, fmt.Errorf("control: NaN/Inf state entry at %d", i)
		}
		psi[i] = x[i]
	}
	for k, c := range r.centers {
		distSq := 0.0
		for d := 0; d < r.stateDim; d++ {
			diff := x[d] - c[d]
			distSq += diff * diff
		}
		psi[r.stateDim+k] = math.Exp(-r.gamma * distSq)
	}
	return psi, nil
}

// ProjectState extracts x = C_state * psi from the leading d state coordinates.
func (r *RBFDictionary) ProjectState(psi []float64) []float64 {
	out := make([]float64, r.stateDim)
	copy(out, psi[:min(len(psi), r.stateDim)])
	return out
}

// StateProjectionMatrix returns the exact d x M matrix C_state = [I_d, 0].
func (r *RBFDictionary) StateProjectionMatrix() [][]float64 {
	m := r.stateDim + len(r.centers)
	c := sylvZeros(r.stateDim, m)
	for i := 0; i < r.stateDim; i++ {
		c[i][i] = 1.0
	}
	return c
}

// KoopmanEDMDRequest configures Extended Dynamic Mode Decomposition (Williams, Kevrekidis & Rowley, 2015)
// over snapshot pairs (X_s, Y_s)_{s=1}^S where Y_s = f(X_s) in R^d.
type KoopmanEDMDRequest struct {
	SnapshotsX  [][]float64       `json:"snapshots_x"`
	SnapshotsY  [][]float64       `json:"snapshots_y"`
	Dictionary  KoopmanDictionary `json:"-"`
	RidgeLambda float64           `json:"ridge_lambda"`
}

// KoopmanEDMDModel stores the finite-dimensional Koopman operator approximation and spectrum.
//
// Matrix convention:
//   - GramMatrixG:       G = (1/S) sum_s psi(X_s) psi(X_s)^T + lambda * I_M   (M x M)
//   - CrossMatrixA:      A = (1/S) sum_s psi(X_s) psi(Y_s)^T                  (M x M)
//   - KoopmanMatrixK:    K = G^{-1} A                                         (M x M), acting on observables via (K g)(x) = (K c)^T psi(x), so E[psi(Y) | X=x] = K^T psi(x)
//   - LiftedTransitionA: A_lift = K^T                                         (M x M), evolving column lifted state vectors linearly as z_{t+1} = A_lift * z_t
type KoopmanEDMDModel struct {
	StateDim               int               `json:"state_dim"`
	LiftedDim              int               `json:"lifted_dim"`
	NumSnapshots           int               `json:"num_snapshots"`
	RidgeLambda            float64           `json:"ridge_lambda"`
	Dictionary             KoopmanDictionary `json:"-"`
	GramMatrixG            [][]float64       `json:"gram_matrix_g"`
	CrossMatrixA           [][]float64       `json:"cross_matrix_a"`
	KoopmanMatrixK         [][]float64       `json:"koopman_matrix_k"`
	LiftedTransitionA      [][]float64       `json:"lifted_transition_a"`
	StateProjectionC       [][]float64       `json:"state_projection_c"`
	Eigenvalues            []complex128      `json:"-"`
	SpectralRadius         float64           `json:"spectral_radius"`
	LiftedRelativeResidual float64           `json:"lifted_relative_residual"`
}

// solveRidgeLeastSquaresQR solves min_W (1/S)||Phi * W - PsiY||_F^2 + lambda * ||W||_F^2
// directly via Householder QR factorization on the stacked matrix [Phi / sqrt(S); sqrt(lambda) * I_p]
// so the condition number kappa(Phi) is NOT squared when lambda -> 0.
func solveRidgeLeastSquaresQR(phi [][]float64, psiY [][]float64, lambda float64) ([][]float64, error) {
	sCount := len(phi)
	p := len(phi[0])
	q := len(psiY[0])

	rows := sCount
	if lambda > 0 {
		rows += p
	}
	if rows < p {
		return nil, ErrSingularMatrix
	}

	rMat := sylvZeros(rows, p)
	rhs := sylvZeros(rows, q)
	invSqrtS := 1.0 / math.Sqrt(float64(sCount))
	for s := 0; s < sCount; s++ {
		for j := 0; j < p; j++ {
			rMat[s][j] = phi[s][j] * invSqrtS
		}
		for j := 0; j < q; j++ {
			rhs[s][j] = psiY[s][j] * invSqrtS
		}
	}
	if lambda > 0 {
		sqrtLam := math.Sqrt(lambda)
		for i := 0; i < p; i++ {
			rMat[sCount+i][i] = sqrtLam
		}
	}

	// Householder QR factorization in-place on rMat (rows x p), applying Q^T to rhs (rows x q).
	for k := 0; k < p; k++ {
		normSq := 0.0
		for i := k; i < rows; i++ {
			v := rMat[i][k]
			normSq += v * v
		}
		norm := math.Sqrt(normSq)
		if norm <= 1e-15 {
			continue
		}
		alpha := -norm
		if rMat[k][k] < 0 {
			alpha = norm
		}
		v0 := rMat[k][k] - alpha
		vNormSq := v0 * v0
		for i := k + 1; i < rows; i++ {
			vNormSq += rMat[i][k] * rMat[i][k]
		}
		if vNormSq <= 1e-30 {
			continue
		}
		beta := 2.0 / vNormSq

		// Store Householder tail in rMat[k+1:, k] temporarily while updating k..p-1 and rhs.
		rMat[k][k] = alpha
		for j := k + 1; j < p; j++ {
			dot := v0 * rMat[k][j]
			for i := k + 1; i < rows; i++ {
				dot += rMat[i][k] * rMat[i][j]
			}
			scale := beta * dot
			rMat[k][j] -= scale * v0
			for i := k + 1; i < rows; i++ {
				rMat[i][j] -= scale * rMat[i][k]
			}
		}
		for j := 0; j < q; j++ {
			dot := v0 * rhs[k][j]
			for i := k + 1; i < rows; i++ {
				dot += rMat[i][k] * rhs[i][j]
			}
			scale := beta * dot
			rhs[k][j] -= scale * v0
			for i := k + 1; i < rows; i++ {
				rhs[i][j] -= scale * rMat[i][k]
			}
		}
	}

	// Upper-triangular back-substitution R[0:p, 0:p] * W = rhs[0:p, 0:q]
	// (with graceful minimum-norm zeroing if an exact polynomial column is rank-deficient at lambda == 0).
	maxDiag := 0.0
	for i := 0; i < p; i++ {
		if d := math.Abs(rMat[i][i]); d > maxDiag {
			maxDiag = d
		}
	}
	if maxDiag <= 1e-15 {
		return nil, ErrSingularMatrix
	}
	w := sylvZeros(p, q)
	for i := p - 1; i >= 0; i-- {
		diag := rMat[i][i]
		if math.Abs(diag) <= 1e-13*maxDiag {
			continue
		}
		for col := 0; col < q; col++ {
			acc := rhs[i][col]
			for j := i + 1; j < p; j++ {
				acc -= rMat[i][j] * w[j][col]
			}
			w[i][col] = acc / diag
		}
	}
	return w, nil
}

func extractKoopmanEigenvaluesFromSchur(a [][]float64) ([]complex128, float64, error) {
	_, rSchur, blks, _, _, err := sylvRealSchur(a)
	if err != nil {
		return nil, 0, err
	}
	eigs := make([]complex128, 0, len(a))
	for _, b := range blks {
		idx := b.start
		if b.size == 1 {
			eigs = append(eigs, complex(rSchur[idx][idx], 0))
		} else {
			r00, r01 := rSchur[idx][idx], rSchur[idx][idx+1]
			r10, r11 := rSchur[idx+1][idx], rSchur[idx+1][idx+1]
			mean := 0.5 * (r00 + r11)
			halfDiff := 0.5 * (r00 - r11)
			disc := halfDiff*halfDiff + r01*r10
			if disc >= 0 {
				rt := math.Sqrt(disc)
				eigs = append(eigs, complex(mean+rt, 0), complex(mean-rt, 0))
			} else {
				im := math.Sqrt(-disc)
				eigs = append(eigs, complex(mean, im), complex(mean, -im))
			}
		}
	}
	sort.Slice(eigs, func(i, j int) bool {
		ai, aj := cmplx.Abs(eigs[i]), cmplx.Abs(eigs[j])
		if math.Abs(ai-aj) > 1e-12 {
			return ai > aj
		}
		if math.Abs(real(eigs[i])-real(eigs[j])) > 1e-12 {
			return real(eigs[i]) > real(eigs[j])
		}
		return imag(eigs[i]) > imag(eigs[j])
	})
	specRad := 0.0
	for _, ev := range eigs {
		if mag := cmplx.Abs(ev); mag > specRad {
			specRad = mag
		}
	}
	return eigs, specRad, nil
}

// FitKoopmanEDMD estimates the finite-dimensional Koopman matrix K and lifted linear transition
// matrix A_lift = K^T from state snapshot pairs (X_s, Y_s)_{s=1}^S, extracting the complex
// Koopman spectrum via Francis implicit double-shift Real-Schur decomposition.
func FitKoopmanEDMD(req KoopmanEDMDRequest) (KoopmanEDMDModel, error) {
	if req.Dictionary == nil {
		return KoopmanEDMDModel{}, fmt.Errorf("control: nil KoopmanDictionary")
	}
	sCount := len(req.SnapshotsX)
	if sCount == 0 || len(req.SnapshotsY) != sCount {
		return KoopmanEDMDModel{}, ErrInvalidMatrixDimensions
	}
	if req.RidgeLambda < 0 || math.IsNaN(req.RidgeLambda) || math.IsInf(req.RidgeLambda, 0) {
		return KoopmanEDMDModel{}, fmt.Errorf("control: invalid ridge_lambda=%v", req.RidgeLambda)
	}

	d := req.Dictionary.StateDim()
	m := req.Dictionary.LiftedDim()
	psiX := make([][]float64, sCount)
	psiY := make([][]float64, sCount)
	for s := 0; s < sCount; s++ {
		if len(req.SnapshotsX[s]) != d || len(req.SnapshotsY[s]) != d {
			return KoopmanEDMDModel{}, ErrInvalidMatrixDimensions
		}
		lx, err := req.Dictionary.Lift(req.SnapshotsX[s])
		if err != nil {
			return KoopmanEDMDModel{}, err
		}
		ly, err := req.Dictionary.Lift(req.SnapshotsY[s])
		if err != nil {
			return KoopmanEDMDModel{}, err
		}
		psiX[s] = lx
		psiY[s] = ly
	}

	invS := 1.0 / float64(sCount)
	gMat := sylvZeros(m, m)
	aMat := sylvZeros(m, m)
	for s := 0; s < sCount; s++ {
		px := psiX[s]
		py := psiY[s]
		for i := 0; i < m; i++ {
			pxi := px[i] * invS
			for j := 0; j < m; j++ {
				gMat[i][j] += pxi * px[j]
				aMat[i][j] += pxi * py[j]
			}
		}
	}
	for i := 0; i < m; i++ {
		gMat[i][i] += req.RidgeLambda
	}

	kMat, err := solveRidgeLeastSquaresQR(psiX, psiY, req.RidgeLambda)
	if err != nil {
		return KoopmanEDMDModel{}, err
	}
	aLift := matTranspose(kMat)

	// One-step lifted relative residual ||Psi_Y - Psi_X * K||_F / (||Psi_Y||_F + 1e-15).
	resSq := 0.0
	normYSq := 0.0
	for s := 0; s < sCount; s++ {
		pred := matVecMulLocal(aLift, psiX[s])
		for j := 0; j < m; j++ {
			diff := psiY[s][j] - pred[j]
			resSq += diff * diff
			normYSq += psiY[s][j] * psiY[s][j]
		}
	}
	relRes := math.Sqrt(resSq) / (math.Sqrt(normYSq) + 1e-15)

	eigs, specRad, err := extractKoopmanEigenvaluesFromSchur(aLift)
	if err != nil {
		return KoopmanEDMDModel{}, err
	}

	return KoopmanEDMDModel{
		StateDim:               d,
		LiftedDim:              m,
		NumSnapshots:           sCount,
		RidgeLambda:            req.RidgeLambda,
		Dictionary:             req.Dictionary,
		GramMatrixG:            gMat,
		CrossMatrixA:           aMat,
		KoopmanMatrixK:         kMat,
		LiftedTransitionA:      aLift,
		StateProjectionC:       req.Dictionary.StateProjectionMatrix(),
		Eigenvalues:            eigs,
		SpectralRadius:         specRad,
		LiftedRelativeResidual: relRes,
	}, nil
}

// PredictTrajectory lifts x0 into observable space z_0 = psi(x0), evolves the lifted state
// purely linearly via z_{t+1} = A_lift * z_t for steps steps, and projects x_t = C_state * z_t.
func (m KoopmanEDMDModel) PredictTrajectory(x0 []float64, steps int) ([][]float64, error) {
	if m.Dictionary == nil || len(x0) != m.StateDim || steps < 0 {
		return nil, ErrInvalidMatrixDimensions
	}
	z, err := m.Dictionary.Lift(x0)
	if err != nil {
		return nil, err
	}
	traj := make([][]float64, steps+1)
	traj[0] = append([]float64(nil), x0...)
	for t := 1; t <= steps; t++ {
		z = matVecMulLocal(m.LiftedTransitionA, z)
		traj[t] = m.Dictionary.ProjectState(z)
	}
	return traj, nil
}

// --- Koopman With Control (EDMDc) & Lifted Discrete LQR Synthesis ---

// KoopmanControlRequest configures EDMD with Control (Proctor, Brunton & Kutz, 2016; Korda & Mezic, 2018)
// fitting z_{t+1} = A_lift * z_t + B_lift * u_t from snapshot triples (x_t, u_t, x_{t+1}).
type KoopmanControlRequest struct {
	SnapshotsX  [][]float64       `json:"snapshots_x"`
	SnapshotsU  [][]float64       `json:"snapshots_u"`
	SnapshotsY  [][]float64       `json:"snapshots_y"`
	Dictionary  KoopmanDictionary `json:"-"`
	RidgeLambda float64           `json:"ridge_lambda"`
}

// KoopmanControlModel stores the lifted linear control dynamics z_{t+1} = A_lift z_t + B_lift u_t.
type KoopmanControlModel struct {
	StateDim               int               `json:"state_dim"`
	InputDim               int               `json:"input_dim"`
	LiftedDim              int               `json:"lifted_dim"`
	NumSnapshots           int               `json:"num_snapshots"`
	RidgeLambda            float64           `json:"ridge_lambda"`
	Dictionary             KoopmanDictionary `json:"-"`
	LiftedA                [][]float64       `json:"lifted_a"`
	LiftedB                [][]float64       `json:"lifted_b"`
	StateProjectionC       [][]float64       `json:"state_projection_c"`
	LiftedOriginPsi0       []float64         `json:"lifted_origin_psi0"`
	LiftedRelativeResidual float64           `json:"lifted_relative_residual"`
}

// FitKoopmanWithControl fits the lifted linear predictor z_{t+1} = A_lift * z_t + B_lift * u_t
// from controlled nonlinear snapshot triples (x_t, u_t, x_{t+1}).
func FitKoopmanWithControl(req KoopmanControlRequest) (KoopmanControlModel, error) {
	if req.Dictionary == nil {
		return KoopmanControlModel{}, fmt.Errorf("control: nil KoopmanDictionary")
	}
	sCount := len(req.SnapshotsX)
	if sCount == 0 || len(req.SnapshotsU) != sCount || len(req.SnapshotsY) != sCount {
		return KoopmanControlModel{}, ErrInvalidMatrixDimensions
	}
	if req.RidgeLambda < 0 || math.IsNaN(req.RidgeLambda) || math.IsInf(req.RidgeLambda, 0) {
		return KoopmanControlModel{}, fmt.Errorf("control: invalid ridge_lambda=%v", req.RidgeLambda)
	}
	d := req.Dictionary.StateDim()
	mLift := req.Dictionary.LiftedDim()
	uDim := len(req.SnapshotsU[0])
	if uDim == 0 {
		return KoopmanControlModel{}, ErrInvalidMatrixDimensions
	}

	omega := make([][]float64, sCount)
	psiY := make([][]float64, sCount)
	for s := 0; s < sCount; s++ {
		if len(req.SnapshotsX[s]) != d || len(req.SnapshotsY[s]) != d || len(req.SnapshotsU[s]) != uDim {
			return KoopmanControlModel{}, ErrInvalidMatrixDimensions
		}
		lx, err := req.Dictionary.Lift(req.SnapshotsX[s])
		if err != nil {
			return KoopmanControlModel{}, err
		}
		ly, err := req.Dictionary.Lift(req.SnapshotsY[s])
		if err != nil {
			return KoopmanControlModel{}, err
		}
		row := make([]float64, mLift+uDim)
		copy(row[:mLift], lx)
		copy(row[mLift:], req.SnapshotsU[s])
		omega[s] = row
		psiY[s] = ly
	}

	wAug, err := solveRidgeLeastSquaresQR(omega, psiY, req.RidgeLambda)
	if err != nil {
		return KoopmanControlModel{}, err
	}
	// [A_lift, B_lift] = W_aug^T in R^{M x (M + m_u)}.
	aLift := sylvZeros(mLift, mLift)
	bLift := sylvZeros(mLift, uDim)
	for i := 0; i < mLift; i++ {
		for j := 0; j < mLift; j++ {
			aLift[i][j] = wAug[j][i]
		}
		for j := 0; j < uDim; j++ {
			bLift[i][j] = wAug[mLift+j][i]
		}
	}

	resSq := 0.0
	normYSq := 0.0
	for s := 0; s < sCount; s++ {
		az := matVecMulLocal(aLift, omega[s][:mLift])
		bu := matVecMulLocal(bLift, omega[s][mLift:])
		for i := 0; i < mLift; i++ {
			diff := psiY[s][i] - (az[i] + bu[i])
			resSq += diff * diff
			normYSq += psiY[s][i] * psiY[s][i]
		}
	}
	relRes := math.Sqrt(resSq) / (math.Sqrt(normYSq) + 1e-15)

	psi0, err := req.Dictionary.Lift(make([]float64, d))
	if err != nil {
		return KoopmanControlModel{}, err
	}

	return KoopmanControlModel{
		StateDim:               d,
		InputDim:               uDim,
		LiftedDim:              mLift,
		NumSnapshots:           sCount,
		RidgeLambda:            req.RidgeLambda,
		Dictionary:             req.Dictionary,
		LiftedA:                aLift,
		LiftedB:                bLift,
		StateProjectionC:       req.Dictionary.StateProjectionMatrix(),
		LiftedOriginPsi0:       psi0,
		LiftedRelativeResidual: relRes,
	}, nil
}

// KoopmanLQRController executes state-feedback control in lifted Koopman coordinates:
//
//	u(x) = -K_lqr * (psi(x) - psi(0)).
type KoopmanLQRController struct {
	StateDim          int               `json:"state_dim"`
	InputDim          int               `json:"input_dim"`
	LiftedDim         int               `json:"lifted_dim"`
	ActiveSubspaceDim int               `json:"active_subspace_dim"`
	Dictionary        KoopmanDictionary `json:"-"`
	LiftedWeightQ     [][]float64       `json:"lifted_weight_q"`
	InputWeightR      [][]float64       `json:"input_weight_r"`
	LiftedGainK       [][]float64       `json:"lifted_gain_k"`
	RiccatiCostP      [][]float64       `json:"riccati_cost_p"`
	OriginPsi0        []float64         `json:"origin_psi0"`
	RiccatiIterations int               `json:"riccati_iterations"`
	RiccatiResidual   float64           `json:"riccati_residual"`
}

// buildObservableNonConstantBasis constructs an orthonormal basis V_obs in R^{M x r} for the
// (C_state, A_lift)-observable subspace restricted to non-constant observables (excluding any
// coordinate j with psi_j(x) == psi_j(0) identically, such as the degree-0 polynomial constant 1).
// By Cayley-Hamilton, colspan(V_obs) is A_lift^T-invariant on the active lifted dynamics,
// preventing unobservable higher-degree unstable monomials (e.g. x_2^2 when x_2 is open-loop unstable)
// or constant features from corrupting the Discrete Algebraic Riccati Equation when liftedReg > 0.
func buildObservableNonConstantBasis(dict KoopmanDictionary, aLift, cState [][]float64, psi0 []float64) [][]float64 {
	d := dict.StateDim()
	m := dict.LiftedDim()

	// Detect non-constant observable coordinates via basis probes around the origin.
	nonConst := make([]bool, m)
	for i := 0; i < d && i < m; i++ {
		nonConst[i] = true
	}
	probe := make([]float64, d)
	for axis := 0; axis < d; axis++ {
		probe[axis] = 0.73
		if pVec, err := dict.Lift(probe); err == nil {
			for j := 0; j < m; j++ {
				if math.Abs(pVec[j]-psi0[j]) > 1e-12 {
					nonConst[j] = true
				}
			}
		}
		probe[axis] = -0.41
		if pVec, err := dict.Lift(probe); err == nil {
			for j := 0; j < m; j++ {
				if math.Abs(pVec[j]-psi0[j]) > 1e-12 {
					nonConst[j] = true
				}
			}
		}
		probe[axis] = 0
	}

	// Project A_lift onto non-constant coordinates (since psi_const(x) - psi_const(0) == 0 identically).
	aAct := cloneMat(aLift)
	for i := 0; i < m; i++ {
		if !nonConst[i] {
			for j := 0; j < m; j++ {
				aAct[i][j] = 0
				aAct[j][i] = 0
			}
		}
	}

	// Build orthonormal Krylov basis of colspan([C_state^T, A_act^T C_state^T, ..., (A_act^T)^{M-1} C_state^T]).
	var basis [][]float64
	appendOrthonormal := func(vec []float64, tol float64) bool {
		v := make([]float64, m)
		for i := 0; i < m; i++ {
			if nonConst[i] {
				v[i] = vec[i]
			}
		}
		origNorm := 0.0
		for _, x := range v {
			origNorm += x * x
		}
		origNorm = math.Sqrt(origNorm)
		if origNorm <= 1e-12 {
			return false
		}
		// Two passes of Modified Gram-Schmidt for full numerical orthogonality.
		for pass := 0; pass < 2; pass++ {
			for _, q := range basis {
				dot := 0.0
				for i := 0; i < m; i++ {
					dot += q[i] * v[i]
				}
				for i := 0; i < m; i++ {
					v[i] -= dot * q[i]
				}
			}
		}
		remNorm := 0.0
		for _, x := range v {
			remNorm += x * x
		}
		remNorm = math.Sqrt(remNorm)
		if remNorm <= tol*(1.0+origNorm) {
			return false
		}
		for i := 0; i < m; i++ {
			v[i] /= remNorm
		}
		basis = append(basis, v)
		return true
	}

	for row := 0; row < len(cState); row++ {
		appendOrthonormal(cState[row], 1e-11)
	}
	aActT := matTranspose(aAct)
	startIdx := 0
	for deg := 0; deg < m && startIdx < len(basis); deg++ {
		endIdx := len(basis)
		for idx := startIdx; idx < endIdx; idx++ {
			nextVec := matVecMulLocal(aActT, basis[idx])
			appendOrthonormal(nextVec, 1e-6)
		}
		startIdx = endIdx
	}

	// Return M x r column-orthonormal matrix V_obs.
	r := len(basis)
	vObs := sylvZeros(m, r)
	for col := 0; col < r; col++ {
		for row := 0; row < m; row++ {
			vObs[row][col] = basis[col][row]
		}
	}
	return vObs
}

// SynthesizeKoopmanLQR constructs the lifted PSD state penalty
//
//	Q_lift = C_state^T * Q_state * C_state + eps_reg * P_obs
//
// (where P_obs = V_obs * V_obs^T is the identity on the active observable lifted subspace, reducing
// to I_M when fully observable), solves the infinite-horizon Discrete Algebraic Riccati Equation
// via SolveDiscreteLQR, and returns a KoopmanLQRController implementing u = -K_lqr * (psi(x) - psi(0)).
func SynthesizeKoopmanLQR(
	model KoopmanControlModel,
	qState [][]float64,
	rInput [][]float64,
	liftedReg float64,
) (KoopmanLQRController, error) {
	if model.Dictionary == nil {
		return KoopmanLQRController{}, fmt.Errorf("control: nil KoopmanDictionary in KoopmanControlModel")
	}
	d := model.StateDim
	uDim := model.InputDim
	m := model.LiftedDim
	if len(qState) != d || len(rInput) != uDim {
		return KoopmanLQRController{}, ErrInvalidMatrixDimensions
	}
	for i := 0; i < d; i++ {
		if len(qState[i]) != d {
			return KoopmanLQRController{}, ErrInvalidMatrixDimensions
		}
	}
	for i := 0; i < uDim; i++ {
		if len(rInput[i]) != uDim {
			return KoopmanLQRController{}, ErrInvalidMatrixDimensions
		}
	}
	if liftedReg < 0 || math.IsNaN(liftedReg) || math.IsInf(liftedReg, 0) {
		return KoopmanLQRController{}, fmt.Errorf("control: invalid liftedReg=%v", liftedReg)
	}

	qSym := riccatiSymmetrize(qState)
	rSym := riccatiSymmetrize(rInput)
	if !isSymmetricPSD(qSym, 1e-11) || !isSymmetricPSD(rSym, -1e-12) {
		return KoopmanLQRController{}, fmt.Errorf("control: qState must be PSD and rInput must be SPD")
	}

	cState := model.StateProjectionC
	ct := matTranspose(cState)
	ctQ, err := matMul(ct, qSym)
	if err != nil {
		return KoopmanLQRController{}, err
	}
	qBase, err := matMul(ctQ, cState)
	if err != nil {
		return KoopmanLQRController{}, err
	}

	vObs := buildObservableNonConstantBasis(model.Dictionary, model.LiftedA, cState, model.LiftedOriginPsi0)
	rDim := 0
	if len(vObs) > 0 {
		rDim = len(vObs[0])
	}
	if rDim == 0 {
		return KoopmanLQRController{}, ErrSingularMatrix
	}
	vObsT := matTranspose(vObs)

	// Reduced observable lifted matrices: A_r = V_obs^T A_lift V_obs, B_r = V_obs^T B_lift.
	vtA, _ := matMul(vObsT, model.LiftedA)
	aRed, _ := matMul(vtA, vObs)
	bRed, _ := matMul(vObsT, model.LiftedB)

	vtQ, _ := matMul(vObsT, qBase)
	qRed, _ := matMul(vtQ, vObs)
	qRed = riccatiSymmetrize(qRed)
	for i := 0; i < rDim; i++ {
		qRed[i][i] += liftedReg
	}

	lqrRes, err := SolveDiscreteLQR(aRed, bRed, qRed, rSym, 1500, 1e-11)
	if err != nil {
		return KoopmanLQRController{}, err
	}

	// Lift gain K_lqr = K_red * V_obs^T and cost P_lift = V_obs * P_red * V_obs^T back to R^M.
	kLift, err := matMul(lqrRes.GainK, vObsT)
	if err != nil {
		return KoopmanLQRController{}, err
	}
	vp, _ := matMul(vObs, lqrRes.CostP)
	pLift, _ := matMul(vp, vObsT)
	pLift = riccatiSymmetrize(pLift)

	pObs, _ := matMul(vObs, vObsT)
	qLift := cloneMat(qBase)
	for i := 0; i < m; i++ {
		for j := 0; j < m; j++ {
			qLift[i][j] += liftedReg * pObs[i][j]
		}
	}
	qLift = riccatiSymmetrize(qLift)

	return KoopmanLQRController{
		StateDim:          d,
		InputDim:          uDim,
		LiftedDim:         m,
		ActiveSubspaceDim: rDim,
		Dictionary:        model.Dictionary,
		LiftedWeightQ:     qLift,
		InputWeightR:      rSym,
		LiftedGainK:       kLift,
		RiccatiCostP:      pLift,
		OriginPsi0:        append([]float64(nil), model.LiftedOriginPsi0...),
		RiccatiIterations: lqrRes.Iterations,
		RiccatiResidual:   lqrRes.Residual,
	}, nil
}

// ControlAction evaluates the nonlinear Koopman-LQR feedback law u(x) = -K_lqr * (psi(x) - psi(0)).
func (c KoopmanLQRController) ControlAction(x []float64) []float64 {
	psi, err := c.Dictionary.Lift(x)
	if err != nil {
		return make([]float64, c.InputDim)
	}
	delta := make([]float64, c.LiftedDim)
	for i := 0; i < c.LiftedDim; i++ {
		delta[i] = psi[i] - c.OriginPsi0[i]
	}
	u := make([]float64, c.InputDim)
	for i := 0; i < c.InputDim; i++ {
		acc := 0.0
		row := c.LiftedGainK[i]
		for j := 0; j < c.LiftedDim; j++ {
			acc += row[j] * delta[j]
		}
		u[i] = -acc
	}
	return u
}
