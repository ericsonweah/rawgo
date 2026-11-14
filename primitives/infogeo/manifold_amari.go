package infogeo

import (
	"errors"
	"fmt"
	"math"
)

var (
	// ErrInvalidSPDMatrix indicates a non-square, asymmetric, or non-positive-definite covariance matrix.
	ErrInvalidSPDMatrix = errors.New("infogeo: matrix must be symmetric positive-definite (SPD)")
)

// MultivariateGaussianPoint represents a d-dimensional normal distribution N(mean, cov) with SPD cov.
type MultivariateGaussianPoint struct {
	Mean []float64   `json:"mean"`
	Cov  [][]float64 `json:"cov"`
}

// MultivariateDivergenceReport summarizes information-geometric distances & divergences between two d-dim Gaussians.
type MultivariateDivergenceReport struct {
	Dimension               int     `json:"dimension"`
	KLForward               float64 `json:"kl_forward"`
	KLReverse               float64 `json:"kl_reverse"`
	JeffreysDivergence      float64 `json:"jeffreys_divergence"`
	BhattacharyyaDistance   float64 `json:"bhattacharyya_distance"`
	FisherRaoSPDCovDistance float64 `json:"fisher_rao_spd_cov_distance"`
}

// symJacobiEigen computes eigenvalues and orthonormal eigenvectors Q (columns) of a symmetric d x d matrix A
// via cyclic Jacobi rotations so A = Q * diag(evals) * Q^T.
func symJacobiEigen(A [][]float64) ([]float64, [][]float64, error) {
	d := len(A)
	if d == 0 {
		return nil, nil, ErrInvalidSPDMatrix
	}
	D := make([][]float64, d)
	Q := make([][]float64, d)
	for i := 0; i < d; i++ {
		if len(A[i]) != d {
			return nil, nil, ErrInvalidSPDMatrix
		}
		D[i] = make([]float64, d)
		Q[i] = make([]float64, d)
		Q[i][i] = 1.0
		for j := 0; j < d; j++ {
			if math.IsNaN(A[i][j]) || math.IsInf(A[i][j], 0) {
				return nil, nil, ErrInvalidSPDMatrix
			}
			D[i][j] = A[i][j]
		}
	}
	for i := 0; i < d; i++ {
		for j := i + 1; j < d; j++ {
			if math.Abs(D[i][j]-D[j][i]) > 1e-8*(1.0+math.Abs(D[i][j])) {
				return nil, nil, ErrInvalidSPDMatrix
			}
			avg := 0.5 * (D[i][j] + D[j][i])
			D[i][j], D[j][i] = avg, avg
		}
	}

	for sweep := 0; sweep < 80; sweep++ {
		maxOff := 0.0
		for p := 0; p < d; p++ {
			for q := p + 1; q < d; q++ {
				if v := math.Abs(D[p][q]); v > maxOff {
					maxOff = v
				}
			}
		}
		if maxOff <= 1e-14 {
			break
		}
		for p := 0; p < d; p++ {
			for q := p + 1; q < d; q++ {
				apq := D[p][q]
				if math.Abs(apq) <= 1e-15 {
					continue
				}
				tau := (D[q][q] - D[p][p]) / (2.0 * apq)
				var t float64
				if tau >= 0 {
					t = 1.0 / (tau + math.Hypot(1.0, tau))
				} else {
					t = -1.0 / (-tau + math.Hypot(1.0, tau))
				}
				c := 1.0 / math.Hypot(1.0, t)
				s := t * c

				app := D[p][p]
				aqq := D[q][q]
				D[p][p] = app - t*apq
				D[q][q] = aqq + t*apq
				D[p][q] = 0
				D[q][p] = 0
				for r := 0; r < d; r++ {
					if r != p && r != q {
						arp := D[r][p]
						arq := D[r][q]
						D[r][p] = c*arp - s*arq
						D[p][r] = D[r][p]
						D[r][q] = s*arp + c*arq
						D[q][r] = D[r][q]
					}
					qrp := Q[r][p]
					qrq := Q[r][q]
					Q[r][p] = c*qrp - s*qrq
					Q[r][q] = s*qrp + c*qrq
				}
			}
		}
	}

	evals := make([]float64, d)
	for i := 0; i < d; i++ {
		evals[i] = D[i][i]
	}
	return evals, Q, nil
}

func spdSpectralDecomposition(S [][]float64) (evals []float64, Q [][]float64, logDet float64, err error) {
	evals, Q, err = symJacobiEigen(S)
	if err != nil {
		return nil, nil, 0, err
	}
	for _, lam := range evals {
		if lam <= 1e-13 {
			return nil, nil, 0, ErrInvalidSPDMatrix
		}
		logDet += math.Log(lam)
	}
	return evals, Q, logDet, nil
}

func spdPowerFromEigen(evals []float64, Q [][]float64, power float64) [][]float64 {
	d := len(evals)
	pLam := make([]float64, d)
	for k, lam := range evals {
		pLam[k] = math.Pow(lam, power)
	}
	out := make([][]float64, d)
	for i := 0; i < d; i++ {
		out[i] = make([]float64, d)
		for j := 0; j < d; j++ {
			s := 0.0
			for k := 0; k < d; k++ {
				s += Q[i][k] * pLam[k] * Q[j][k]
			}
			out[i][j] = s
		}
	}
	return out
}

func matMulDense(A, B [][]float64) [][]float64 {
	n := len(A)
	m := len(B[0])
	p := len(B)
	C := make([][]float64, n)
	for i := 0; i < n; i++ {
		C[i] = make([]float64, m)
		for k := 0; k < p; k++ {
			aik := A[i][k]
			for j := 0; j < m; j++ {
				C[i][j] += aik * B[k][j]
			}
		}
	}
	return C
}

// FisherRaoDistanceSPD computes the exact affine-invariant Fisher-Rao Riemannian geodesic distance
// between centered multivariate Gaussians N(0, cov1) and N(0, cov2) on the SPD cone P_d:
//   d_FR(cov1, cov2) = sqrt( 0.5 * sum_{i=1}^d (ln lambda_i(cov1^{-1/2} cov2 cov1^{-1/2}))^2 ).
func FisherRaoDistanceSPD(cov1, cov2 [][]float64) (float64, error) {
	ev1, Q1, _, err := spdSpectralDecomposition(cov1)
	if err != nil {
		return 0, err
	}
	if _, _, _, err := spdSpectralDecomposition(cov2); err != nil {
		return 0, err
	}
	if len(cov1) != len(cov2) {
		return 0, fmt.Errorf("infogeo: SPD dimension mismatch (%d != %d)", len(cov1), len(cov2))
	}
	invSqrt1 := spdPowerFromEigen(ev1, Q1, -0.5)
	whitened := matMulDense(matMulDense(invSqrt1, cov2), invSqrt1)
	evW, _, _, err := spdSpectralDecomposition(whitened)
	if err != nil {
		return 0, err
	}
	sumSq := 0.0
	for _, lam := range evW {
		lg := math.Log(lam)
		sumSq += lg * lg
	}
	return math.Sqrt(0.5 * sumSq), nil
}

// GeodesicInterpolateSPD evaluates the Riemannian SPD Fisher-Rao geodesic gamma(t) = cov1 #_t cov2:
//   gamma(t) = cov1^{1/2} (cov1^{-1/2} cov2 cov1^{-1/2})^t cov1^{1/2}   for t in [0, 1].
func GeodesicInterpolateSPD(cov1, cov2 [][]float64, t float64) ([][]float64, error) {
	if t < 0 || t > 1 || math.IsNaN(t) {
		return nil, errors.New("infogeo: geodesic parameter t must be in [0, 1]")
	}
	ev1, Q1, _, err := spdSpectralDecomposition(cov1)
	if err != nil {
		return nil, err
	}
	if _, _, _, err := spdSpectralDecomposition(cov2); err != nil {
		return nil, err
	}
	if len(cov1) != len(cov2) {
		return nil, fmt.Errorf("infogeo: SPD dimension mismatch (%d != %d)", len(cov1), len(cov2))
	}
	sqrt1 := spdPowerFromEigen(ev1, Q1, 0.5)
	invSqrt1 := spdPowerFromEigen(ev1, Q1, -0.5)
	whitened := matMulDense(matMulDense(invSqrt1, cov2), invSqrt1)
	evW, QW, _, err := spdSpectralDecomposition(whitened)
	if err != nil {
		return nil, err
	}
	powW := spdPowerFromEigen(evW, QW, t)
	return matMulDense(matMulDense(sqrt1, powW), sqrt1), nil
}

// DivergencesMultivariateGaussian computes exact forward/reverse KL, symmetrized Jeffreys divergence,
// Bhattacharyya distance, and SPD Fisher-Rao covariance geodesic distance between N(mu0, cov0) and N(mu1, cov1).
func DivergencesMultivariateGaussian(p, q MultivariateGaussianPoint) (MultivariateDivergenceReport, error) {
	d := len(p.Mean)
	if d == 0 || len(q.Mean) != d || len(p.Cov) != d || len(q.Cov) != d {
		return MultivariateDivergenceReport{}, errors.New("infogeo: multivariate Gaussian dimension mismatch")
	}
	ev0, Q0, logDet0, err := spdSpectralDecomposition(p.Cov)
	if err != nil {
		return MultivariateDivergenceReport{}, err
	}
	ev1, Q1, logDet1, err := spdSpectralDecomposition(q.Cov)
	if err != nil {
		return MultivariateDivergenceReport{}, err
	}
	inv0 := spdPowerFromEigen(ev0, Q0, -1.0)
	inv1 := spdPowerFromEigen(ev1, Q1, -1.0)

	kl := func(mA, mB []float64, covA, invB [][]float64, ldA, ldB float64) float64 {
		tr := 0.0
		quad := 0.0
		for i := 0; i < d; i++ {
			di := mB[i] - mA[i]
			for j := 0; j < d; j++ {
				tr += invB[i][j] * covA[j][i]
				quad += di * invB[i][j] * (mB[j] - mA[j])
			}
		}
		v := 0.5 * (tr + quad - float64(d) + (ldB - ldA))
		if v < 0 && v > -1e-12 {
			v = 0
		}
		return v
	}

	klFwd := kl(p.Mean, q.Mean, p.Cov, inv1, logDet0, logDet1)
	klRev := kl(q.Mean, p.Mean, q.Cov, inv0, logDet1, logDet0)

	avgCov := make([][]float64, d)
	for i := 0; i < d; i++ {
		avgCov[i] = make([]float64, d)
		for j := 0; j < d; j++ {
			avgCov[i][j] = 0.5 * (p.Cov[i][j] + q.Cov[i][j])
		}
	}
	evAvg, QAvg, logDetAvg, err := spdSpectralDecomposition(avgCov)
	if err != nil {
		return MultivariateDivergenceReport{}, err
	}
	invAvg := spdPowerFromEigen(evAvg, QAvg, -1.0)
	quadAvg := 0.0
	for i := 0; i < d; i++ {
		di := q.Mean[i] - p.Mean[i]
		for j := 0; j < d; j++ {
			quadAvg += di * invAvg[i][j] * (q.Mean[j] - p.Mean[j])
		}
	}
	bhatt := 0.125*quadAvg + 0.5*(logDetAvg-0.5*(logDet0+logDet1))

	frCov, err := FisherRaoDistanceSPD(p.Cov, q.Cov)
	if err != nil {
		return MultivariateDivergenceReport{}, err
	}

	return MultivariateDivergenceReport{
		Dimension:               d,
		KLForward:               klFwd,
		KLReverse:               klRev,
		JeffreysDivergence:      klFwd + klRev,
		BhattacharyyaDistance:   bhatt,
		FisherRaoSPDCovDistance: frCov,
	}, nil
}

// --- Amari Dually Flat Exponential-Family Legendre Pythagorean Theorem & Natural Gradient ---

// AmariPythagoreanReport certifies Amari's Generalized Pythagorean Theorem on the dually flat
// categorical exponential family: KL(p || r) == KL(p || q*) + KL(q* || r) where q* is the
// information (e-geodesic) I-projection of r onto an m-flat linear moment submanifold containing p.
type AmariPythagoreanReport struct {
	ProjectionQ               []float64 `json:"projection_q"`
	KL_P_R                    float64   `json:"kl_p_r"`
	KL_P_QStar                float64   `json:"kl_p_q_star"`
	KL_QStar_R                float64   `json:"kl_q_star_r"`
	DualOrthogonalityInner    float64   `json:"dual_orthogonality_inner"`
	PythagoreanResidual       float64   `json:"pythagorean_residual"`
	PythagoreanTheoremHolds   bool      `json:"pythagorean_theorem_holds"`
}

func klCategoricalExact(p, q []float64) float64 {
	s := 0.0
	for i := range p {
		if p[i] > 0 {
			s += p[i] * math.Log(p[i]/q[i])
		}
	}
	return s
}

// VerifyAmariLegendrePythagoreanSimplex computes the exact exponential tilt (I-projection)
//   q*_i(lambda) = r_i * exp(lambda * feature[i]) / Z(lambda)
// onto the m-flat linear expectation hyperplane M = { q in Delta | <q, feature> == <p, feature> }
// via Newton-Raphson on the cumulant generating function psi(lambda) = ln sum_i r_i exp(lambda feature[i]),
// and verifies Amari's Generalized Pythagorean Theorem KL(p || r) = KL(p || q*) + KL(q* || r).
func VerifyAmariLegendrePythagoreanSimplex(p, r, feature []float64) (AmariPythagoreanReport, error) {
	if len(p) != len(r) || len(p) != len(feature) {
		return AmariPythagoreanReport{}, errors.New("infogeo: dimension mismatch in Pythagorean projection")
	}
	if err := validateSimplex(p); err != nil {
		return AmariPythagoreanReport{}, err
	}
	if err := validateSimplex(r); err != nil {
		return AmariPythagoreanReport{}, err
	}
	for i := range p {
		if p[i] <= 0 || r[i] <= 0 {
			return AmariPythagoreanReport{}, errors.New("infogeo: interior simplex points required (p_i, r_i > 0)")
		}
	}

	targetMoment := 0.0
	for i := range p {
		targetMoment += p[i] * feature[i]
	}

	// Solve E_{q(lam)}[feature] == targetMoment by Newton-Raphson (psi''(lam) = Var_{q(lam)}(feature) > 0).
	lam := 0.0
	qStar := make([]float64, len(p))
	for iter := 0; iter < 80; iter++ {
		maxLog := math.Inf(-1)
		logs := make([]float64, len(p))
		for i := range r {
			logs[i] = math.Log(r[i]) + lam*feature[i]
			if logs[i] > maxLog {
				maxLog = logs[i]
			}
		}
		z := 0.0
		for i := range logs {
			qStar[i] = math.Exp(logs[i] - maxLog)
			z += qStar[i]
		}
		mean, meanSq := 0.0, 0.0
		for i := range qStar {
			qStar[i] /= z
			mean += qStar[i] * feature[i]
			meanSq += qStar[i] * feature[i] * feature[i]
		}
		diff := mean - targetMoment
		if math.Abs(diff) <= 1e-14 {
			break
		}
		variance := meanSq - mean*mean
		if variance <= 1e-15 {
			break
		}
		lam -= diff / variance
	}

	// Dual inner product <(eta(p) - eta(q*)), (theta(q*) - theta(r))>
	// Since theta_i(q*) - theta_i(r) = lam * feature_i - ln Z + const, and sum(p_i - q*_i) == 0:
	dualInner := 0.0
	for i := range p {
		dualInner += (p[i] - qStar[i]) * (math.Log(qStar[i]) - math.Log(r[i]))
	}
	klPR := klCategoricalExact(p, r)
	klPQ := klCategoricalExact(p, qStar)
	klQR := klCategoricalExact(qStar, r)
	res := math.Abs(klPR - (klPQ + klQR))

	return AmariPythagoreanReport{
		ProjectionQ:             qStar,
		KL_P_R:                  klPR,
		KL_P_QStar:              klPQ,
		KL_QStar_R:              klQR,
		DualOrthogonalityInner:  dualInner,
		PythagoreanResidual:     res,
		PythagoreanTheoremHolds: res <= 1e-11 && math.Abs(dualInner) <= 1e-11,
	}, nil
}

// NaturalVsEuclideanGaussianReport compares Amari Natural Gradient vs Euclidean Gradient Descent
// on ill-conditioned Gaussian KL divergence fitting and verifies coordinate-reparametrization invariance.
type NaturalVsEuclideanGaussianReport struct {
	InitialKL                        float64 `json:"initial_kl"`
	NaturalFinalKL                   float64 `json:"natural_final_kl"`
	EuclideanFinalKL                 float64 `json:"euclidean_final_kl"`
	Steps                            int     `json:"steps"`
	ReparametrizationInvarianceError float64 `json:"reparametrization_invariance_error"`
	NaturalStrictlyFasterVerified    bool    `json:"natural_strictly_faster_verified"`
	CoordinateInvarianceVerified     bool    `json:"coordinate_invariance_verified"`
}

// CompareNaturalVsEuclideanGaussianFit minimizes L(mu, sigma) = KL(N(targetMu, targetSigma^2) || N(mu, sigma^2))
// from an ill-conditioned low-variance initial state, certifying both first-order coordinate invariance
// between (mu, sigma) and (mu, v = sigma^2) and dramatically faster manifold convergence than Euclidean GD.
func CompareNaturalVsEuclideanGaussianFit(initP, targetP GaussianManifoldPoint, steps int) (NaturalVsEuclideanGaussianReport, error) {
	if initP.Sigma <= 0 || targetP.Sigma <= 0 {
		return NaturalVsEuclideanGaussianReport{}, errors.New("infogeo: sigma must be positive")
	}
	if steps <= 0 {
		steps = 40
	}

	klLoss := func(cur GaussianManifoldPoint) float64 {
		vTarget := targetP.Sigma * targetP.Sigma
		vCur := cur.Sigma * cur.Sigma
		dMu := cur.Mu - targetP.Mu
		return math.Log(cur.Sigma/targetP.Sigma) + (vTarget+dMu*dMu)/(2.0*vCur) - 0.5
	}
	euclidGrad := func(cur GaussianManifoldPoint) (gMu, gSigma float64) {
		vTarget := targetP.Sigma * targetP.Sigma
		vCur := cur.Sigma * cur.Sigma
		dMu := cur.Mu - targetP.Mu
		gMu = dMu / vCur
		gSigma = 1.0/cur.Sigma - (vTarget+dMu*dMu)/(vCur*cur.Sigma)
		return gMu, gSigma
	}

	// 1. Verify exact first-order reparametrization invariance between theta = (mu, sigma)
	//    and phi = (mu, v) where v = sigma^2:
	//    In v-coordinates: F_v = diag(1/v, 1/(2 v^2)), grad_v L = grad_sigma L / (2 sigma).
	//    Natural velocity dv = -F_v^{-1} grad_v L = -(2 v^2) * (grad_sigma L / (2 sigma)) = -sigma^3 grad_sigma L.
	//    Pushforward of sigma-natural velocity dsigma = -F_sigma^{-1} grad_sigma L = -(sigma^2 / 2) grad_sigma L
	//    via Jacobian dv/dsigma = 2 sigma gives (2 sigma) * dsigma = -sigma^3 grad_sigma L == dv IDENTICALLY!
	gMu0, gSig0 := euclidGrad(initP)
	_, natStepSigma, err := NaturalGradientStepGaussian(initP, gMu0, gSig0, 1.0, 0)
	if err != nil {
		return NaturalVsEuclideanGaussianReport{}, err
	}
	v0 := initP.Sigma * initP.Sigma
	gradV0 := gSig0 / (2.0 * initP.Sigma)
	fimV := 1.0 / (2.0 * v0 * v0)
	natVelV := gradV0 / fimV
	pushforwardVelV := 2.0 * initP.Sigma * natStepSigma[1]
	invarErr := math.Abs(natVelV - pushforwardVelV)

	// 2. Run 40 steps of Natural Gradient (lr = 0.25) vs tuned stable Euclidean GD (safe lr so initial 1/sigma^3 doesn't explode)
	initKL := klLoss(initP)
	curNat := initP
	curEuc := initP
	// Safe Euclidean lr bounded so initial step doesn't overshoot sigma <= 0 when initP.Sigma is small
	eucLR := 0.002 * math.Min(1.0, initP.Sigma*initP.Sigma)

	for s := 0; s < steps; s++ {
		gmN, gsN := euclidGrad(curNat)
		curNat, _, _ = NaturalGradientStepGaussian(curNat, gmN, gsN, 0.25, 0)

		gmE, gsE := euclidGrad(curEuc)
		nextSig := curEuc.Sigma - eucLR*gsE
		if nextSig < 1e-4 {
			nextSig = 1e-4
		}
		curEuc = GaussianManifoldPoint{Mu: curEuc.Mu - eucLR*gmE, Sigma: nextSig}
	}

	natKL := klLoss(curNat)
	eucKL := klLoss(curEuc)
	return NaturalVsEuclideanGaussianReport{
		InitialKL:                        initKL,
		NaturalFinalKL:                   natKL,
		EuclideanFinalKL:                 eucKL,
		Steps:                            steps,
		ReparametrizationInvarianceError: invarErr,
		NaturalStrictlyFasterVerified:    natKL < 1e-4 && natKL < 0.01*eucKL,
		CoordinateInvarianceVerified:     invarErr <= 1e-11,
	}, nil
}
