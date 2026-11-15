package control

import (
	"errors"
	"fmt"
	"math"
)

// ErrInfeasibleHInfinityGamma indicates gamma violates the Bounded Real Lemma existence conditions
// (Hamiltonian imaginary-axis eigenvalues, non-PSD Riccati solution, or unstable worst-case loop).
var ErrInfeasibleHInfinityGamma = errors.New("control: infeasible H-infinity attenuation gamma (violates Bounded Real Lemma)")

// HInfinityGameAREReport summarizes continuous-time zero-sum differential game / H_infinity
// Generalized Algebraic Riccati Equation (GARE) synthesis and RK4 minimax saddle verification.
type HInfinityGameAREReport struct {
	StateDim                      int         `json:"state_dim"`
	ControlDim                    int         `json:"control_dim"`
	DisturbanceDim                int         `json:"disturbance_dim"`
	Gamma                         float64     `json:"gamma"`
	Iterations                    int         `json:"iterations"`
	SolutionX                     [][]float64 `json:"solution_x"`
	ControllerGainKu              [][]float64 `json:"controller_gain_ku"`
	DisturbanceGainKw             [][]float64 `json:"disturbance_gain_kw"`
	NominalClosedLoop             [][]float64 `json:"nominal_closed_loop"`
	WorstCaseClosedLoop           [][]float64 `json:"worst_case_closed_loop"`
	GAREResidualFrobenius         float64     `json:"gare_residual_frobenius"`
	SignIdempotenceResidual       float64     `json:"sign_idempotence_residual"`
	GAREResidualVerified          bool        `json:"gare_residual_verified"`
	PositiveSemiDefiniteVerified  bool        `json:"positive_semi_definite_verified"`
	NominalHurwitzVerified        bool        `json:"nominal_hurwitz_verified"`
	WorstCaseHurwitzVerified      bool        `json:"worst_case_hurwitz_verified"`
	TheoreticalSaddleValue        float64     `json:"theoretical_saddle_value"`
	SaddleCostJStar               float64     `json:"saddle_cost_j_star"`
	SuboptimalDisturbanceCost     float64     `json:"suboptimal_disturbance_cost"`
	SuboptimalControlCost         float64     `json:"suboptimal_control_cost"`
	SaddlePointInequalityVerified bool        `json:"saddle_point_inequality_verified"`
}

// OptimalHInfinitySynthesisReport summarizes Bounded Real Lemma gamma* bisection synthesis.
type OptimalHInfinitySynthesisReport struct {
	GammaStar                    float64                `json:"gamma_star"`
	InfeasibleLowerBound         float64                `json:"infeasible_lower_bound"`
	BracketWidth                 float64                `json:"bracket_width"`
	BisectionIterations          int                    `json:"bisection_iterations"`
	BoundedRealThresholdVerified bool                   `json:"bounded_real_threshold_verified"`
	OptimalGameReport            HInfinityGameAREReport `json:"optimal_game_report"`
}

func isSymmetricPSD(m [][]float64, jitter float64) bool {
	n := len(m)
	if n == 0 {
		return false
	}
	l := make([][]float64, n)
	for i := 0; i < n; i++ {
		l[i] = make([]float64, n)
		if m[i][i] < -jitter {
			return false
		}
	}
	for i := 0; i < n; i++ {
		for j := 0; j <= i; j++ {
			sum := 0.5 * (m[i][j] + m[j][i])
			if i == j {
				sum += jitter
			}
			for k := 0; k < j; k++ {
				sum -= l[i][k] * l[j][k]
			}
			if i == j {
				if sum <= 0 || math.IsNaN(sum) {
					return false
				}
				l[i][i] = math.Sqrt(sum)
			} else {
				l[i][j] = sum / l[j][j]
			}
		}
	}
	return true
}

// SolveHInfinityGameARE solves the continuous-time zero-sum differential game / H_infinity
// Generalized Algebraic Riccati Equation (GARE):
//
//	A^T X + X A + Q - X (B1 R^-1 B1^T - gamma^-2 B2 B2^T) X = 0
//
// via Roberts' scaled Hamiltonian matrix sign iteration, certifies PSD X >= 0 and Hurwitz stability
// of both nominal (A - B1 Ku) and worst-case (A - B1 Ku + B2 Kw) closed-loop systems, and verifies
// the closed-loop minimax saddle inequality J(u*, w_sub) < J(u*, w*) < J(u_sub, w*) via RK4 rollout.
func SolveHInfinityGameARE(a, b1, b2, q, r [][]float64, gamma float64) (HInfinityGameAREReport, error) {
	n := len(a)
	if n == 0 || len(b1) != n || len(b2) != n || len(q) != n || len(r) == 0 {
		return HInfinityGameAREReport{}, ErrInvalidMatrixDimensions
	}
	if !(gamma > 0) || math.IsNaN(gamma) || math.IsInf(gamma, 0) {
		return HInfinityGameAREReport{}, fmt.Errorf("control: invalid gamma=%v", gamma)
	}
	m1 := len(b1[0])
	m2 := len(b2[0])
	if m1 == 0 || m2 == 0 || len(r) != m1 {
		return HInfinityGameAREReport{}, ErrInvalidMatrixDimensions
	}
	for i := 0; i < n; i++ {
		if len(a[i]) != n || len(b1[i]) != m1 || len(b2[i]) != m2 || len(q[i]) != n {
			return HInfinityGameAREReport{}, ErrInvalidMatrixDimensions
		}
	}
	for i := 0; i < m1; i++ {
		if len(r[i]) != m1 {
			return HInfinityGameAREReport{}, ErrInvalidMatrixDimensions
		}
	}

	qSym := riccatiSymmetrize(q)
	rSym := riccatiSymmetrize(r)
	if !isSymmetricPSD(qSym, 1e-11) || !isSymmetricPSD(rSym, -1e-12) {
		return HInfinityGameAREReport{}, fmt.Errorf("control: Q must be PSD and R must be SPD")
	}
	rInv, err := matInvert(rSym)
	if err != nil {
		return HInfinityGameAREReport{}, err
	}

	b1t := matTranspose(b1)
	b2t := matTranspose(b2)
	at := matTranspose(a)

	b1rInv, err := matMul(b1, rInv)
	if err != nil {
		return HInfinityGameAREReport{}, err
	}
	gCtrl, err := matMul(b1rInv, b1t)
	if err != nil {
		return HInfinityGameAREReport{}, err
	}
	gDist, err := matMul(b2, b2t)
	if err != nil {
		return HInfinityGameAREReport{}, err
	}

	invGammaSq := 1.0 / (gamma * gamma)
	sGamma := make([][]float64, n)
	for i := 0; i < n; i++ {
		sGamma[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			sGamma[i][j] = 0.5*((gCtrl[i][j]+gCtrl[j][i])-invGammaSq*(gDist[i][j]+gDist[j][i]))
		}
	}

	// Build 2n x 2n Hamiltonian matrix H_gamma = [A, -S_gamma; -Q, -A^T].
	z := make([][]float64, 2*n)
	for i := 0; i < 2*n; i++ {
		z[i] = make([]float64, 2*n)
	}
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			z[i][j] = a[i][j]
			z[i][n+j] = -sGamma[i][j]
			z[n+i][j] = -qSym[i][j]
			z[n+i][n+j] = -at[i][j]
		}
	}

	iters := 0
	for it := 0; it < 60; it++ {
		iters++
		zInv, invErr := matInvert(z)
		if invErr != nil {
			return HInfinityGameAREReport{}, ErrInfeasibleHInfinityGamma
		}
		nz := riccatiFrobNorm(z)
		nzi := riccatiFrobNorm(zInv)
		if math.IsNaN(nz) || math.IsNaN(nzi) || math.IsInf(nz, 0) || math.IsInf(nzi, 0) {
			return HInfinityGameAREReport{}, ErrInfeasibleHInfinityGamma
		}
		scale := 1.0
		if nz > 0 && nzi > 0 && math.Abs(nz-nzi)/(1.0+nz) > 1e-2 {
			scale = math.Sqrt(nzi / nz)
		}
		nextZ := make([][]float64, 2*n)
		diffSq := 0.0
		for i := 0; i < 2*n; i++ {
			nextZ[i] = make([]float64, 2*n)
			for j := 0; j < 2*n; j++ {
				v := 0.5 * (scale*z[i][j] + zInv[i][j]/scale)
				d := v - z[i][j]
				diffSq += d * d
				nextZ[i][j] = v
			}
		}
		z = nextZ
		if math.Sqrt(diffSq)/(1.0+riccatiFrobNorm(z)) <= 1e-12 {
			break
		}
	}

	// Check Hamiltonian sign idempotence Z^2 == I_{2n} (rules out imaginary-axis eigenvalues).
	zSq, err := matMul(z, z)
	if err != nil {
		return HInfinityGameAREReport{}, ErrInfeasibleHInfinityGamma
	}
	idempSq := 0.0
	for i := 0; i < 2*n; i++ {
		for j := 0; j < 2*n; j++ {
			target := 0.0
			if i == j {
				target = 1.0
			}
			d := zSq[i][j] - target
			idempSq += d * d
		}
	}
	signIdempRes := math.Sqrt(idempSq)
	if signIdempRes > 1e-6 || math.IsNaN(signIdempRes) {
		return HInfinityGameAREReport{}, ErrInfeasibleHInfinityGamma
	}

	// Solve stable invariant subspace (Z + I_{2n}) [I_n; X] = 0.
	mStack := make([][]float64, 2*n)
	rhsStack := make([][]float64, 2*n)
	for i := 0; i < 2*n; i++ {
		mStack[i] = make([]float64, n)
		rhsStack[i] = make([]float64, n)
	}
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			mStack[i][j] = z[i][n+j]
			mStack[n+i][j] = z[n+i][n+j]
			rhsStack[i][j] = -z[i][j]
			rhsStack[n+i][j] = -z[n+i][j]
		}
		mStack[n+i][i] += 1.0
		rhsStack[i][i] -= 1.0
	}
	mt := matTranspose(mStack)
	mtm, _ := matMul(mt, mStack)
	mtr, _ := matMul(mt, rhsStack)
	mtmInv, err := matInvert(mtm)
	if err != nil {
		return HInfinityGameAREReport{}, ErrInfeasibleHInfinityGamma
	}
	xRaw, _ := matMul(mtmInv, mtr)
	xSol := riccatiSymmetrize(xRaw)

	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			if math.IsNaN(xSol[i][j]) || math.IsInf(xSol[i][j], 0) {
				return HInfinityGameAREReport{}, ErrInfeasibleHInfinityGamma
			}
		}
	}

	atx, _ := matMul(at, xSol)
	xa, _ := matMul(xSol, a)
	xs, _ := matMul(xSol, sGamma)
	xsx, _ := matMul(xs, xSol)
	resMat := matSub(matAdd(matAdd(atx, xa), qSym), xsx)
	resNorm := riccatiFrobNorm(resMat)
	relScale := 1.0 + (2.0*riccatiFrobNorm(a)+riccatiFrobNorm(sGamma)*riccatiFrobNorm(xSol))*riccatiFrobNorm(xSol) + riccatiFrobNorm(qSym)
	gareOK := resNorm <= 1e-8*relScale

	psdOK := isSymmetricPSD(xSol, 1e-9)

	// Optimal feedback gains: u* = -Ku x, w* = +Kw x.
	rInvB1t, _ := matMul(rInv, b1t)
	ku, _ := matMul(rInvB1t, xSol)

	b2tX, _ := matMul(b2t, xSol)
	kw := make([][]float64, m2)
	for i := 0; i < m2; i++ {
		kw[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			kw[i][j] = invGammaSq * b2tX[i][j]
		}
	}

	b1Ku, _ := matMul(b1, ku)
	b2Kw, _ := matMul(b2, kw)
	aNom := matSub(a, b1Ku)
	aWc := matAdd(aNom, b2Kw)

	nomCert, errNom := CertifyContinuousLyapunovStability(aNom)
	nomHurwitz := errNom == nil && nomCert.HurwitzStable
	wcCert, errWc := CertifyContinuousLyapunovStability(aWc)
	wcHurwitz := errWc == nil && wcCert.HurwitzStable

	if !gareOK || !psdOK || !wcHurwitz {
		return HInfinityGameAREReport{}, ErrInfeasibleHInfinityGamma
	}

	theoVal, jStar, jSubW, jSubU, saddleOK := verifyMinimaxSaddleRK4(
		a, b1, b2, qSym, rSym, xSol, ku, kw, gamma,
	)

	return HInfinityGameAREReport{
		StateDim:                      n,
		ControlDim:                    m1,
		DisturbanceDim:                m2,
		Gamma:                         gamma,
		Iterations:                    iters,
		SolutionX:                     xSol,
		ControllerGainKu:              ku,
		DisturbanceGainKw:             kw,
		NominalClosedLoop:             aNom,
		WorstCaseClosedLoop:           aWc,
		GAREResidualFrobenius:         resNorm,
		SignIdempotenceResidual:       signIdempRes,
		GAREResidualVerified:          gareOK,
		PositiveSemiDefiniteVerified:  psdOK,
		NominalHurwitzVerified:        nomHurwitz,
		WorstCaseHurwitzVerified:      wcHurwitz,
		TheoreticalSaddleValue:        theoVal,
		SaddleCostJStar:               jStar,
		SuboptimalDisturbanceCost:     jSubW,
		SuboptimalControlCost:         jSubU,
		SaddlePointInequalityVerified: saddleOK,
	}, nil
}

func quadFormVec(x []float64, m [][]float64) float64 {
	var sum float64
	for i := range x {
		var row float64
		for j := range x {
			row += m[i][j] * x[j]
		}
		sum += x[i] * row
	}
	return sum
}

func matVecMulLocal(m [][]float64, x []float64) []float64 {
	out := make([]float64, len(m))
	for i := range m {
		var s float64
		for j, v := range m[i] {
			s += v * x[j]
		}
		out[i] = s
	}
	return out
}

// verifyMinimaxSaddleRK4 integrates the augmented state-and-cost ODE via 4th-order Runge-Kutta
// under (u*, w*), (u*, w_sub), and (u_sub, w*), adding the exact terminal Lyapunov remainder
// x(T)^T X x(T) so completion-of-squares holds even near the critical Bounded Real threshold gamma*.
func verifyMinimaxSaddleRK4(
	a, b1, b2, q, r, xSol, ku, kw [][]float64,
	gamma float64,
) (theoVal, jStar, jSubW, jSubU float64, verified bool) {
	n := len(a)
	m1 := len(b1[0])
	m2 := len(b2[0])
	x0 := make([]float64, n)
	for i := 0; i < n; i++ {
		if i%2 == 0 {
			x0[i] = 1.0 / float64(i+1)
		} else {
			x0[i] = -0.75 / float64(i+1)
		}
	}
	theoVal = quadFormVec(x0, xSol)

	simulate := func(deltaU, deltaW float64) float64 {
		x := append([]float64(nil), x0...)
		cost := 0.0
		const dt = 0.01
		const steps = 1200 // T = 12.0s + exact terminal x(T)^T X x(T) completion

		evalDeriv := func(t float64, st []float64) ([]float64, float64) {
			decay := math.Exp(-t)
			kux := matVecMulLocal(ku, st)
			u := make([]float64, m1)
			for i := 0; i < m1; i++ {
				u[i] = -kux[i] + deltaU*decay
			}
			kwx := matVecMulLocal(kw, st)
			w := make([]float64, m2)
			wSq := 0.0
			for i := 0; i < m2; i++ {
				w[i] = kwx[i] + deltaW*decay
				wSq += w[i] * w[i]
			}
			ax := matVecMulLocal(a, st)
			b1u := matVecMulLocal(b1, u)
			b2w := matVecMulLocal(b2, w)
			dx := make([]float64, n)
			for i := 0; i < n; i++ {
				dx[i] = ax[i] + b1u[i] + b2w[i]
			}
			dj := quadFormVec(st, q) + quadFormVec(u, r) - gamma*gamma*wSq
			return dx, dj
		}

		stTmp := make([]float64, n)
		t := 0.0
		for step := 0; step < steps; step++ {
			k1x, k1j := evalDeriv(t, x)
			for i := 0; i < n; i++ {
				stTmp[i] = x[i] + 0.5*dt*k1x[i]
			}
			k2x, k2j := evalDeriv(t+0.5*dt, stTmp)
			for i := 0; i < n; i++ {
				stTmp[i] = x[i] + 0.5*dt*k2x[i]
			}
			k3x, k3j := evalDeriv(t+0.5*dt, stTmp)
			for i := 0; i < n; i++ {
				stTmp[i] = x[i] + dt*k3x[i]
			}
			k4x, k4j := evalDeriv(t+dt, stTmp)
			for i := 0; i < n; i++ {
				x[i] += (dt / 6.0) * (k1x[i] + 2*k2x[i] + 2*k3x[i] + k4x[i])
			}
			cost += (dt / 6.0) * (k1j + 2*k2j + 2*k3j + k4j)
			t += dt
		}
		// Add infinite-horizon tail under homogeneous saddle continuation from x(T).
		cost += quadFormVec(x, xSol)
		return cost
	}

	jStar = simulate(0.0, 0.0)
	jSubW = simulate(0.0, -0.5)
	jSubU = simulate(0.5, 0.0)

	verified = jSubW+1e-4 < jStar &&
		jStar+1e-4 < jSubU &&
		math.Abs(jStar-theoVal) <= 1e-4*(1.0+math.Abs(theoVal))
	return theoVal, jStar, jSubW, jSubU, verified
}

// SynthesizeOptimalHInfinityGamma computes the minimal stabilizing H_infinity L2-gain attenuation
// threshold gamma* via Bounded Real Lemma Hamiltonian bisection over [gammaMin, gammaMax].
func SynthesizeOptimalHInfinityGamma(
	a, b1, b2, q, r [][]float64,
	gammaMin, gammaMax float64,
	bisectionSteps int,
) (OptimalHInfinitySynthesisReport, error) {
	if !(gammaMin >= 0) || !(gammaMax > gammaMin) || math.IsNaN(gammaMin) || math.IsNaN(gammaMax) {
		return OptimalHInfinitySynthesisReport{}, fmt.Errorf("control: invalid gamma bracket [%v, %v]", gammaMin, gammaMax)
	}
	if bisectionSteps <= 0 {
		bisectionSteps = 32
	}

	hi := gammaMax
	var bestRep HInfinityGameAREReport
	feasibleFound := false
	for expand := 0; expand < 6; expand++ {
		rep, err := SolveHInfinityGameARE(a, b1, b2, q, r, hi)
		if err == nil {
			bestRep = rep
			feasibleFound = true
			break
		}
		hi *= 2.0
	}
	if !feasibleFound {
		return OptimalHInfinitySynthesisReport{}, ErrInfeasibleHInfinityGamma
	}

	lo := gammaMin
	infeasibleConfirmed := false
	if lo <= 0 {
		lo = 1e-4
	}
	if _, err := SolveHInfinityGameARE(a, b1, b2, q, r, lo); err != nil {
		infeasibleConfirmed = true
	} else {
		// Shrink lo downward until infeasible or near zero.
		for shrink := 0; shrink < 16; shrink++ {
			lo *= 0.5
			if _, err := SolveHInfinityGameARE(a, b1, b2, q, r, lo); err != nil {
				infeasibleConfirmed = true
				break
			}
		}
	}

	iters := 0
	for it := 0; it < bisectionSteps; it++ {
		iters++
		mid := 0.5 * (lo + hi)
		rep, err := SolveHInfinityGameARE(a, b1, b2, q, r, mid)
		if err == nil {
			hi = mid
			bestRep = rep
		} else {
			lo = mid
			infeasibleConfirmed = true
		}
		if (hi - lo) <= 1e-6*(1.0+hi) {
			break
		}
	}

	return OptimalHInfinitySynthesisReport{
		GammaStar:                    hi,
		InfeasibleLowerBound:         lo,
		BracketWidth:                 hi - lo,
		BisectionIterations:          iters,
		BoundedRealThresholdVerified: infeasibleConfirmed && bestRep.GAREResidualVerified && bestRep.WorstCaseHurwitzVerified && bestRep.SaddlePointInequalityVerified,
		OptimalGameReport:            bestRep,
	}, nil
}
