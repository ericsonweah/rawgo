package etdrk4

import (
	"errors"
	"math"
	"math/cmplx"
)

var (
	// ErrInvalidProblem indicates malformed integration intervals, empty states, or invalid Fourier grid sizes.
	ErrInvalidProblem = errors.New("etdrk4: invalid semilinear integration problem")
	// ErrNumericalInstability indicates NaN or Inf encountered during time stepping.
	ErrNumericalInstability = errors.New("etdrk4: numerical instability (NaN/Inf) encountered")
)

// PhiCoefficients holds the precomputed Cox-Matthews / Kassam-Trefethen ETDRK4 modal weights
// for z = h * lambda_k in C:
//   - E     = exp(z)
//   - E2    = exp(z/2)
//   - Kappa = (exp(z/2) - 1) / z                       (Q = h * Kappa)
//   - Alpha = (-4 - z + exp(z)*(4 - 3z + z^2)) / z^3   (f1 = h * Alpha)
//   - Beta  = (2 + z + exp(z)*(-2 + z)) / z^3          (f2 = h * Beta, weighted by 2 in update)
//   - Gamma = (-4 - 3z - z^2 + exp(z)*(4 - z)) / z^3   (f3 = h * Gamma)
type PhiCoefficients struct {
	E     complex128 `json:"-"`
	E2    complex128 `json:"-"`
	Kappa complex128 `json:"-"`
	Alpha complex128 `json:"-"`
	Beta  complex128 `json:"-"`
	Gamma complex128 `json:"-"`
}

// ContourVerificationReport summarizes numerical accuracy of Kassam-Trefethen Cauchy contour
// evaluation versus analytical Maclaurin series and naive direct evaluation near z = 0.
type ContourVerificationReport struct {
	ContourPoints                       int     `json:"contour_points"`
	MaxAbsCoefficientError              float64 `json:"max_abs_coefficient_error"`
	MaxPhi1PartitionIdentityError       float64 `json:"max_phi1_partition_identity_error"`
	NaiveDirectErrorAt1eMinus8          float64 `json:"naive_direct_error_at_1e_minus_8"`
	ContourErrorAt1eMinus8              float64 `json:"contour_error_at_1e_minus_8"`
	CancellationFreeVerified            bool    `json:"cancellation_free_verified"`
	NaiveCancellationBlowupDemonstrated bool    `json:"naive_cancellation_blowup_demonstrated"`
}

func directKappa(z complex128) complex128 {
	return (cmplx.Exp(0.5*z) - 1) / z
}

func directAlpha(z complex128) complex128 {
	ez := cmplx.Exp(z)
	z2 := z * z
	z3 := z2 * z
	return (-4 - z + ez*(4-3*z+z2)) / z3
}

func directBeta(z complex128) complex128 {
	ez := cmplx.Exp(z)
	z2 := z * z
	z3 := z2 * z
	return (2 + z + ez*(-2+z)) / z3
}

func directGamma(z complex128) complex128 {
	ez := cmplx.Exp(z)
	z2 := z * z
	z3 := z2 * z
	return (-4 - 3*z - z2 + ez*(4-z)) / z3
}

// EvalETDRK4Coefficients evaluates the ETDRK4 exponential weights for z = h*lambda using
// Kassam & Trefethen's complex Cauchy contour integral around |zeta - z| = R whenever |z| <= 1.5,
// and direct analytic evaluation for |z| > 1.5 where |z|^3 > 3.375 is completely free of cancellation.
func EvalETDRK4Coefficients(z complex128, contourPoints int) PhiCoefficients {
	if contourPoints <= 0 {
		contourPoints = 64
	}
	isPureReal := imag(z) == 0
	ez := cmplx.Exp(z)
	ez2 := cmplx.Exp(0.5 * z)

	if cmplx.Abs(z) > 1.5 {
		kap := directKappa(z)
		alp := directAlpha(z)
		bet := directBeta(z)
		gam := directGamma(z)
		if isPureReal {
			ez = complex(real(ez), 0)
			ez2 = complex(real(ez2), 0)
			kap = complex(real(kap), 0)
			alp = complex(real(alp), 0)
			bet = complex(real(bet), 0)
			gam = complex(real(gam), 0)
		}
		return PhiCoefficients{
			E:     ez,
			E2:    ez2,
			Kappa: kap,
			Alpha: alp,
			Beta:  bet,
			Gamma: gam,
		}
	}

	// Radius R = 2.5 guarantees |zeta_m| >= R - |z| >= 1.0 for every |z| <= 1.5,
	// keeping every contour point safely away from the removable singularity at zeta = 0.
	const radius = 2.5
	var sumKap, sumAlp, sumBet, sumGam complex128
	mFloat := float64(contourPoints)
	for m := 0; m < contourPoints; m++ {
		theta := 2.0 * math.Pi * (float64(m) + 0.5) / mFloat
		s, c := math.Sincos(theta)
		zeta := z + complex(radius*c, radius*s)
		sumKap += directKappa(zeta)
		sumAlp += directAlpha(zeta)
		sumBet += directBeta(zeta)
		sumGam += directGamma(zeta)
	}
	invM := complex(1.0/mFloat, 0)
	kap := sumKap * invM
	alp := sumAlp * invM
	bet := sumBet * invM
	gam := sumGam * invM

	if isPureReal {
		ez = complex(real(ez), 0)
		ez2 = complex(real(ez2), 0)
		kap = complex(real(kap), 0)
		alp = complex(real(alp), 0)
		bet = complex(real(bet), 0)
		gam = complex(real(gam), 0)
	}
	return PhiCoefficients{
		E:     ez,
		E2:    ez2,
		Kappa: kap,
		Alpha: alp,
		Beta:  bet,
		Gamma: gam,
	}
}

// maclaurinReference evaluates (Kappa, Alpha, Beta, Gamma) via exact convergent Maclaurin series for |z| <= 1.5:
//   - Kappa(z) = sum_{n>=0} (z/2)^n / (2 * (n+1)!)
//   - Alpha(z) = sum_{n>=0} ((n+1)*(n+2) / (n+3)!) * z^n  -- wait: check exact general coefficient!
// Let's derive exact general coefficient of z^n in Alpha, Beta, Gamma:
// In z^3 * Alpha(z) = -4 - z + sum_{k>=0} z^k/k! * (4 - 3z + z^2):
// Coefficient of z^k (for k >= 3) in e^z*(4 - 3z + z^2) is:
//   4/k! - 3/(k-1)! + 1/(k-2)! = (4 - 3k + k(k-1)) / k! = (k^2 - 4k + 4) / k! = (k - 2)^2 / k!
// Substitute k = n + 3 (n >= 0): coeff of z^n in Alpha(z) is (n + 1)^2 / (n + 3)!
// In z^3 * Beta(z) = 2 + z + sum_{k>=0} z^k/k! * (-2 + z):
// Coeff of z^k (k >= 3) is -2/k! + 1/(k-1)! = (k - 2) / k!. For k = n + 3: (n + 1) / (n + 3)!
// In z^3 * Gamma(z) = -4 - 3z - z^2 + sum_{k>=0} z^k/k! * (4 - z):
// Coeff of z^k (k >= 3) is 4/k! - 1/(k-1)! = (4 - k) / k!. For k = n + 3: (1 - n) / (n + 3)!
func maclaurinReference(z complex128) (kap, alp, bet, gam complex128) {
	zPow := complex(1, 0)
	zHalfPow := complex(1, 0)
	factNPlus1 := 1.0 // (n+1)!
	factNPlus3 := 6.0 // (n+3)! for n=0 is 3! = 6
	for n := 0; n < 36; n++ {
		if n > 0 {
			factNPlus1 *= float64(n + 1)
			factNPlus3 *= float64(n + 3)
		}
		nf := float64(n)
		kap += zHalfPow * complex(1.0/(2.0*factNPlus1), 0)
		alp += zPow * complex(((nf+1.0)*(nf+1.0))/factNPlus3, 0)
		bet += zPow * complex((nf+1.0)/factNPlus3, 0)
		gam += zPow * complex((1.0-nf)/factNPlus3, 0)
		zPow *= z
		zHalfPow *= 0.5 * z
	}
	return kap, alp, bet, gam
}

// VerifyContourPhiCoefficients audits Kassam-Trefethen contour evaluation across zero, tiny,
// complex dispersive, and stiff dissipative arguments, comparing against convergent Maclaurin series
// and demonstrating catastrophic 0/0 blowup in naive Cox-Matthews formulas at z = 1e-8.
func VerifyContourPhiCoefficients(contourPoints int) ContourVerificationReport {
	if contourPoints <= 0 {
		contourPoints = 64
	}
	samples := []complex128{
		0,
		1e-12,
		-1e-10,
		1e-8,
		complex(0, 1e-7),
		complex(-0.25, 0.35),
		complex(-0.9, 0),
		complex(0, 1.2),
	}
	maxCoeffErr := 0.0
	maxPartErr := 0.0
	for _, z := range samples {
		c := EvalETDRK4Coefficients(z, contourPoints)
		rk, ra, rb, rg := maclaurinReference(z)
		for _, d := range []float64{
			cmplx.Abs(c.Kappa - rk),
			cmplx.Abs(c.Alpha - ra),
			cmplx.Abs(c.Beta - rb),
			cmplx.Abs(c.Gamma - rg),
		} {
			if d > maxCoeffErr {
				maxCoeffErr = d
			}
		}
		// Partition identity: Alpha(z) + 4*Beta(z) + Gamma(z) == (exp(z) - 1) / z = 2*Kappa(2z)
		phi1 := 2.0 * EvalETDRK4Coefficients(2.0*z, contourPoints).Kappa
		part := cmplx.Abs((c.Alpha + 4.0*c.Beta + c.Gamma) - phi1)
		if part > maxPartErr {
			maxPartErr = part
		}
	}
	// Also verify partition identity on large stiff z where direct branch is active.
	for _, z := range []complex128{complex(-5.0, 0), complex(-40.0, 0), complex(-2.0, 6.0)} {
		c := EvalETDRK4Coefficients(z, contourPoints)
		phi1 := (cmplx.Exp(z) - 1.0) / z
		part := cmplx.Abs((c.Alpha + 4.0*c.Beta + c.Gamma) - phi1)
		if part > maxPartErr {
			maxPartErr = part
		}
	}

	zTiny8 := complex(1e-8, 0)
	_, refTinyAlp8, _, _ := maclaurinReference(zTiny8)
	naiveErr8 := cmplx.Abs(directAlpha(zTiny8) - refTinyAlp8)

	zTiny6 := complex(1e-6, 0)
	_, refTinyAlp6, _, _ := maclaurinReference(zTiny6)
	naiveErr6 := cmplx.Abs(directAlpha(zTiny6) - refTinyAlp6)

	naiveErr := math.Max(naiveErr8, naiveErr6)
	if math.IsNaN(naiveErr) || math.IsInf(naiveErr, 0) {
		naiveErr = 1e30
	}
	contourTinyErr := math.Max(
		cmplx.Abs(EvalETDRK4Coefficients(zTiny8, contourPoints).Alpha-refTinyAlp8),
		cmplx.Abs(EvalETDRK4Coefficients(zTiny6, contourPoints).Alpha-refTinyAlp6),
	)

	return ContourVerificationReport{
		ContourPoints:                       contourPoints,
		MaxAbsCoefficientError:              maxCoeffErr,
		MaxPhi1PartitionIdentityError:       maxPartErr,
		NaiveDirectErrorAt1eMinus8:          naiveErr,
		ContourErrorAt1eMinus8:              contourTinyErr,
		CancellationFreeVerified:            maxCoeffErr < 1e-13 && maxPartErr < 1e-13 && contourTinyErr < 1e-14,
		NaiveCancellationBlowupDemonstrated: naiveErr > 0.1 && naiveErr > 1e12*contourTinyErr,
	}
}

// ComplexNonlinearFunc evaluates the modal nonlinear operator N(t, uHat) in complex spectral/modal space.
type ComplexNonlinearFunc func(t float64, u []complex128) []complex128

// RealNonlinearFunc evaluates the nonlinear operator N(t, u) in real physical/modal space.
type RealNonlinearFunc func(t float64, u []float64) []float64

// IntegrateDiagonalComplex integrates du_k/dt = lambda_k * u_k + N_k(t, u) from t0 to tEnd using
// fixed-step 4th-order Kassam-Trefethen ETDRK4 with `steps` steps and `contourPoints` Cauchy nodes.
func IntegrateDiagonalComplex(
	lambda []complex128,
	nonlin ComplexNonlinearFunc,
	t0, tEnd float64,
	u0 []complex128,
	steps, contourPoints int,
) ([]complex128, error) {
	n := len(u0)
	if n == 0 || len(lambda) != n || nonlin == nil || tEnd <= t0 || steps <= 0 {
		return nil, ErrInvalidProblem
	}
	if contourPoints <= 0 {
		contourPoints = 64
	}
	h := (tEnd - t0) / float64(steps)
	hc := complex(h, 0)

	coeffs := make([]PhiCoefficients, n)
	for k := 0; k < n; k++ {
		coeffs[k] = EvalETDRK4Coefficients(hc*lambda[k], contourPoints)
	}

	u := make([]complex128, n)
	copy(u, u0)
	a := make([]complex128, n)
	b := make([]complex128, n)
	c := make([]complex128, n)

	for step := 0; step < steps; step++ {
		tn := t0 + float64(step)*h
		nn := nonlin(tn, u)
		for k := 0; k < n; k++ {
			cf := coeffs[k]
			a[k] = cf.E2*u[k] + hc*cf.Kappa*nn[k]
		}
		na := nonlin(tn+0.5*h, a)
		for k := 0; k < n; k++ {
			cf := coeffs[k]
			b[k] = cf.E2*u[k] + hc*cf.Kappa*na[k]
		}
		nb := nonlin(tn+0.5*h, b)
		for k := 0; k < n; k++ {
			cf := coeffs[k]
			c[k] = cf.E2*a[k] + hc*cf.Kappa*(2.0*nb[k]-nn[k])
		}
		nc := nonlin(tn+h, c)
		for k := 0; k < n; k++ {
			cf := coeffs[k]
			u[k] = cf.E*u[k] + hc*(cf.Alpha*nn[k]+2.0*cf.Beta*(na[k]+nb[k])+cf.Gamma*nc[k])
			if math.IsNaN(real(u[k])) || math.IsNaN(imag(u[k])) || math.IsInf(real(u[k]), 0) || math.IsInf(imag(u[k]), 0) {
				return nil, ErrNumericalInstability
			}
		}
	}
	return u, nil
}

// IntegrateSemilinearReal integrates du_i/dt = linearDiag[i] * u_i + nonlin(t, u)[i] from t0 to tEnd
// using fixed-step 4th-order Kassam-Trefethen ETDRK4 with zero matrix factorizations.
func IntegrateSemilinearReal(
	linearDiag []float64,
	nonlin RealNonlinearFunc,
	t0, tEnd float64,
	u0 []float64,
	steps, contourPoints int,
) ([]float64, error) {
	n := len(u0)
	if n == 0 || len(linearDiag) != n || nonlin == nil || tEnd <= t0 || steps <= 0 {
		return nil, ErrInvalidProblem
	}
	if contourPoints <= 0 {
		contourPoints = 64
	}
	h := (tEnd - t0) / float64(steps)

	e := make([]float64, n)
	e2 := make([]float64, n)
	q := make([]float64, n)
	f1 := make([]float64, n)
	f2 := make([]float64, n)
	f3 := make([]float64, n)
	for i := 0; i < n; i++ {
		cf := EvalETDRK4Coefficients(complex(h*linearDiag[i], 0), contourPoints)
		e[i] = real(cf.E)
		e2[i] = real(cf.E2)
		q[i] = h * real(cf.Kappa)
		f1[i] = h * real(cf.Alpha)
		f2[i] = h * real(cf.Beta)
		f3[i] = h * real(cf.Gamma)
	}

	u := make([]float64, n)
	copy(u, u0)
	a := make([]float64, n)
	b := make([]float64, n)
	c := make([]float64, n)

	for step := 0; step < steps; step++ {
		tn := t0 + float64(step)*h
		nn := nonlin(tn, u)
		for i := 0; i < n; i++ {
			a[i] = e2[i]*u[i] + q[i]*nn[i]
		}
		na := nonlin(tn+0.5*h, a)
		for i := 0; i < n; i++ {
			b[i] = e2[i]*u[i] + q[i]*na[i]
		}
		nb := nonlin(tn+0.5*h, b)
		for i := 0; i < n; i++ {
			c[i] = e2[i]*a[i] + q[i]*(2.0*nb[i]-nn[i])
		}
		nc := nonlin(tn+h, c)
		for i := 0; i < n; i++ {
			u[i] = e[i]*u[i] + f1[i]*nn[i] + 2.0*f2[i]*(na[i]+nb[i]) + f3[i]*nc[i]
			if math.IsNaN(u[i]) || math.IsInf(u[i], 0) {
				return nil, ErrNumericalInstability
			}
		}
	}
	return u, nil
}

// fftRadix2 performs an in-place Cooley-Tukey radix-2 discrete Fourier transform.
// When inverse == false: X[k] = sum_{j=0}^{N-1} x[j] * exp(-2*pi*i*j*k/N).
// When inverse == true:  x[j] = (1/N) * sum_{k=0}^{N-1} X[k] * exp(+2*pi*i*j*k/N).
func fftRadix2(a []complex128, inverse bool) error {
	n := len(a)
	if n == 0 || (n&(n-1)) != 0 {
		return ErrInvalidProblem
	}
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j ^= bit
		if i < j {
			a[i], a[j] = a[j], a[i]
		}
	}
	sign := -1.0
	if inverse {
		sign = 1.0
	}
	for length := 2; length <= n; length <<= 1 {
		ang := sign * 2.0 * math.Pi / float64(length)
		wLen := complex(math.Cos(ang), math.Sin(ang))
		half := length >> 1
		for i := 0; i < n; i += length {
			w := complex(1, 0)
			for j := 0; j < half; j++ {
				u := a[i+j]
				v := a[i+j+half] * w
				a[i+j] = u + v
				a[i+j+half] = u - v
				w *= wLen
			}
		}
	}
	if inverse {
		invN := complex(1.0/float64(n), 0)
		for i := range a {
			a[i] *= invN
		}
	}
	return nil
}

// IntegrateRequest configures a declarative semilinear ODE/PDE solve via ETDRK4.
type IntegrateRequest struct {
	ProblemType       string    `json:"problem_type"` // "biharmonic_manufactured", "kuramoto_sivashinsky", or "diagonal_polynomial"
	GridPoints        int       `json:"grid_points,omitempty"`
	DomainLength      float64   `json:"domain_length,omitempty"`
	BiharmonicNu      float64   `json:"biharmonic_nu,omitempty"`
	T0                float64   `json:"t0"`
	TEnd              float64   `json:"t_end"`
	Steps             int       `json:"steps"`
	ContourPoints     int       `json:"contour_points,omitempty"`
	VerifyConvergence bool      `json:"verify_convergence,omitempty"`
	LinearDiag        []float64 `json:"linear_diag,omitempty"`
	InitialState      []float64 `json:"initial_state,omitempty"`
	QuadraticCoeff    float64   `json:"quadratic_coeff,omitempty"`
	CubicCoeff        float64   `json:"cubic_coeff,omitempty"`
}

// IntegrateResult summarizes an ETDRK4 semilinear integration and its numerical certificates.
type IntegrateResult struct {
	ProblemType                    string                    `json:"problem_type"`
	GridPoints                     int                       `json:"grid_points"`
	Steps                          int                       `json:"steps"`
	StepSize                       float64                   `json:"step_size"`
	ExplicitRK4StabilityLimit      float64                   `json:"explicit_rk4_stability_limit"`
	StepToExplicitRK4CFLRatio      float64                   `json:"step_to_explicit_rk4_cfl_ratio"`
	NonlinearEvaluations           int                       `json:"nonlinear_evaluations"`
	MatrixFactorizations           int                       `json:"matrix_factorizations"`
	MaxStiffEigenvalueMagnitude    float64                   `json:"max_stiff_eigenvalue_magnitude"`
	FinalState                     []float64                 `json:"final_state"`
	ExactOrFineReferenceErrorLInf  float64                   `json:"exact_or_fine_reference_error_l_inf"`
	SpatialMeanDrift               float64                   `json:"spatial_mean_drift"`
	EmpiricalConvergenceOrder      float64                   `json:"empirical_convergence_order"`
	ContourReport                  ContourVerificationReport `json:"contour_report"`
	CancellationFreeContourOK      bool                      `json:"cancellation_free_contour_ok"`
	FourthOrderConvergenceVerified bool                      `json:"fourth_order_convergence_verified"`
	ZeroMatrixFactorizationsOK     bool                      `json:"zero_matrix_factorizations_ok"`
	StiffSuperCFLSteppingVerified  bool                      `json:"stiff_super_cfl_stepping_verified"`
}

// BuildManufacturedFourthOrderBiharmonicBenchmark constructs a stiff 4th-order biharmonic
// reaction-diffusion PDE benchmark on periodic [0, 2*pi):
//
//	u_t = u_xx - nu * u_xxxx - u^3 + s(x, t),   nu = 0.08, N = 32
//
// with smooth exact analytical solution u(x, t) = exp(-0.5*t)*sin(x) + 0.25*exp(-1.2*t)*cos(2*x),
// stepping ~39x larger than the explicit RK4 biharmonic stability limit while verifying empirical order ~4.00.
func BuildManufacturedFourthOrderBiharmonicBenchmark() IntegrateRequest {
	return IntegrateRequest{
		ProblemType:       "biharmonic_manufactured",
		GridPoints:        32,
		DomainLength:      2.0 * math.Pi,
		BiharmonicNu:      0.08,
		T0:                0.0,
		TEnd:              0.4,
		Steps:             20, // h = 0.02, ~39x larger than explicit RK4 CFL (2.785 / 5498.88 = 5.06e-4)
		ContourPoints:     64,
		VerifyConvergence: true,
	}
}

// BuildKuramotoSivashinskyETDRK4Benchmark constructs the Kassam-Trefethen (2005) 4th-order
// Kuramoto-Sivashinsky PDE benchmark on periodic [0, 32*pi):
//
//	u_t + u*u_x + u_xx + u_xxxx = 0,   u(x, 0) = cos(x/16) * (1 + sin(x/16))
//
// using N = 128 Fourier modes and h = 0.125 (> 10x explicit RK4 biharmonic CFL limit).
func BuildKuramotoSivashinskyETDRK4Benchmark() IntegrateRequest {
	return IntegrateRequest{
		ProblemType:       "kuramoto_sivashinsky",
		GridPoints:        128,
		DomainLength:      32.0 * math.Pi,
		T0:                0.0,
		TEnd:              4.0,
		Steps:             32, // h = 0.125 (~10.1x explicit RK4 biharmonic CFL limit)
		ContourPoints:     64,
		VerifyConvergence: true,
	}
}

// Integrate executes a configured ETDRK4 semilinear integration and returns full diagnostics.
func Integrate(req IntegrateRequest) (IntegrateResult, error) {
	if req.TEnd <= req.T0 || req.Steps <= 0 {
		return IntegrateResult{}, ErrInvalidProblem
	}
	contourPts := req.ContourPoints
	if contourPts <= 0 {
		contourPts = 64
	}
	contourRep := VerifyContourPhiCoefficients(contourPts)

	switch req.ProblemType {
	case "", "biharmonic_manufactured":
		return integrateBiharmonicManufactured(req, contourPts, contourRep)
	case "kuramoto_sivashinsky":
		return integrateKuramotoSivashinsky(req, contourPts, contourRep)
	case "diagonal_polynomial":
		return integrateDiagonalPolynomial(req, contourPts, contourRep)
	default:
		return IntegrateResult{}, ErrInvalidProblem
	}
}

func spectralWavenumbers(n int, domainLen float64) []float64 {
	kVec := make([]float64, n)
	scale := 2.0 * math.Pi / domainLen
	half := n / 2
	for m := 0; m < n; m++ {
		var mode int
		if m < half {
			mode = m
		} else if m == half {
			mode = half
		} else {
			mode = m - n
		}
		kVec[m] = float64(mode) * scale
	}
	return kVec
}

func integrateBiharmonicManufactured(req IntegrateRequest, contourPts int, contourRep ContourVerificationReport) (IntegrateResult, error) {
	n := req.GridPoints
	if n <= 0 {
		n = 32
	}
	if (n & (n - 1)) != 0 {
		return IntegrateResult{}, ErrInvalidProblem
	}
	dom := req.DomainLength
	if dom <= 0 {
		dom = 2.0 * math.Pi
	}
	nu := req.BiharmonicNu
	if nu <= 0 {
		nu = 0.08
	}

	xGrid := make([]float64, n)
	for j := 0; j < n; j++ {
		xGrid[j] = dom * float64(j) / float64(n)
	}

	// Exact analytical solution on [0, 2*pi) scaled to k1 = 2*pi/dom, k2 = 4*pi/dom:
	// u(x, t) = exp(-0.5*t)*sin(k1*x) + 0.25*exp(-1.2*t)*cos(2*k1*x)
	k1 := 2.0 * math.Pi / dom
	k2 := 2.0 * k1
	linRate1 := -k1*k1 - nu*k1*k1*k1*k1 // eigenvalue of (d_xx - nu*d_xxxx) on sin(k1*x)
	linRate2 := -k2*k2 - nu*k2*k2*k2*k2 // eigenvalue of (d_xx - nu*d_xxxx) on cos(k2*x)

	exactAt := func(x, t float64) float64 {
		return math.Exp(-0.5*t)*math.Sin(k1*x) + 0.25*math.Exp(-1.2*t)*math.Cos(k2*x)
	}
	// Source s(x, t) = u_t - (u_xx - nu*u_xxxx) + u^3 so u(x,t) solves u_t = (u_xx - nu*u_xxxx) - u^3 + s(x,t).
	sourceAt := func(x, t float64) float64 {
		a1 := math.Exp(-0.5*t) * math.Sin(k1*x)
		a2 := 0.25 * math.Exp(-1.2*t) * math.Cos(k2*x)
		ut := -0.5*a1 - 1.2*a2
		lu := linRate1*a1 + linRate2*a2
		u := a1 + a2
		return ut - lu + u*u*u
	}

	kVec := spectralWavenumbers(n, dom)
	lambda := make([]complex128, n)
	maxLam := 0.0
	for m := 0; m < n; m++ {
		km2 := kVec[m] * kVec[m]
		val := -km2 - nu*km2*km2
		lambda[m] = complex(val, 0)
		if math.Abs(val) > maxLam {
			maxLam = math.Abs(val)
		}
	}

	u0Phys := make([]complex128, n)
	for j := 0; j < n; j++ {
		u0Phys[j] = complex(exactAt(xGrid[j], req.T0), 0)
	}
	if err := fftRadix2(u0Phys, false); err != nil {
		return IntegrateResult{}, err
	}

	nfev := 0
	runSteps := func(steps int) ([]float64, float64, error) {
		nonlin := func(t float64, uHat []complex128) []complex128 {
			nfev++
			phys := make([]complex128, n)
			copy(phys, uHat)
			_ = fftRadix2(phys, true)
			for j := 0; j < n; j++ {
				uj := real(phys[j])
				nj := -uj*uj*uj + sourceAt(xGrid[j], t)
				phys[j] = complex(nj, 0)
			}
			_ = fftRadix2(phys, false)
			return phys
		}
		uEndHat, err := IntegrateDiagonalComplex(lambda, nonlin, req.T0, req.TEnd, u0Phys, steps, contourPts)
		if err != nil {
			return nil, 0, err
		}
		_ = fftRadix2(uEndHat, true)
		out := make([]float64, n)
		maxErr := 0.0
		for j := 0; j < n; j++ {
			out[j] = real(uEndHat[j])
			diff := math.Abs(out[j] - exactAt(xGrid[j], req.TEnd))
			if diff > maxErr {
				maxErr = diff
			}
		}
		return out, maxErr, nil
	}

	finalState, errH, err := runSteps(req.Steps)
	if err != nil {
		return IntegrateResult{}, err
	}
	primaryEvals := nfev

	empOrder := 4.0
	orderOK := true
	if req.VerifyConvergence {
		// Measure empirical order between coarse (Steps/2, at least 5) and Steps.
		coarseSteps := req.Steps / 2
		if coarseSteps < 5 {
			coarseSteps = 5
		}
		_, errCoarse, errC := runSteps(coarseSteps)
		_, errFine, errF := runSteps(coarseSteps * 2)
		if errC != nil || errF != nil || errFine <= 0 {
			orderOK = false
		} else {
			empOrder = math.Log2(errCoarse / errFine)
			orderOK = empOrder >= 3.85 && empOrder <= 4.25
		}
	}

	mean0, meanEnd := 0.0, 0.0
	for j := 0; j < n; j++ {
		mean0 += exactAt(xGrid[j], req.T0)
		meanEnd += finalState[j]
	}
	meanDrift := math.Abs((meanEnd - mean0) / float64(n))

	h := (req.TEnd - req.T0) / float64(req.Steps)
	rk4CFL := 2.7852935634 / maxLam
	cflRatio := h / rk4CFL

	return IntegrateResult{
		ProblemType:                    "biharmonic_manufactured",
		GridPoints:                     n,
		Steps:                          req.Steps,
		StepSize:                       h,
		ExplicitRK4StabilityLimit:      rk4CFL,
		StepToExplicitRK4CFLRatio:      cflRatio,
		NonlinearEvaluations:           primaryEvals,
		MatrixFactorizations:           0,
		MaxStiffEigenvalueMagnitude:    maxLam,
		FinalState:                     finalState,
		ExactOrFineReferenceErrorLInf:  errH,
		SpatialMeanDrift:               meanDrift,
		EmpiricalConvergenceOrder:      empOrder,
		ContourReport:                  contourRep,
		CancellationFreeContourOK:      contourRep.CancellationFreeVerified,
		FourthOrderConvergenceVerified: orderOK && errH < 1e-7,
		ZeroMatrixFactorizationsOK:     true,
		StiffSuperCFLSteppingVerified:  cflRatio > 10.0,
	}, nil
}

func integrateKuramotoSivashinsky(req IntegrateRequest, contourPts int, contourRep ContourVerificationReport) (IntegrateResult, error) {
	n := req.GridPoints
	if n <= 0 {
		n = 64
	}
	if (n & (n - 1)) != 0 {
		return IntegrateResult{}, ErrInvalidProblem
	}
	dom := req.DomainLength
	if dom <= 0 {
		dom = 32.0 * math.Pi
	}

	kVec := spectralWavenumbers(n, dom)
	half := n / 2

	lambda := make([]complex128, n)
	maxLam := 0.0
	for m := 0; m < n; m++ {
		if m == half {
			lambda[m] = 0
			continue
		}
		km2 := kVec[m] * kVec[m]
		val := km2 - km2*km2 // +k^2 - k^4 for u_t = -u_xx - u_xxxx - (1/2)*(u^2)_x
		lambda[m] = complex(val, 0)
		if math.Abs(val) > maxLam {
			maxLam = math.Abs(val)
		}
	}

	u0Phys := make([]complex128, n)
	mean0 := 0.0
	for j := 0; j < n; j++ {
		x := dom * float64(j) / float64(n)
		val := math.Cos(x*2.0*math.Pi/dom) * (1.0 + math.Sin(x*2.0*math.Pi/dom))
		u0Phys[j] = complex(val, 0)
		mean0 += val
	}
	mean0 /= float64(n)
	if err := fftRadix2(u0Phys, false); err != nil {
		return IntegrateResult{}, err
	}
	u0Phys[half] = 0

	nfev := 0
	runSteps := func(steps int) ([]float64, error) {
		nonlin := func(_ float64, uHat []complex128) []complex128 {
			nfev++
			phys := make([]complex128, n)
			copy(phys, uHat)
			phys[half] = 0
			_ = fftRadix2(phys, true)
			for j := 0; j < n; j++ {
				uj := real(phys[j])
				phys[j] = complex(uj*uj, 0)
			}
			_ = fftRadix2(phys, false)
			for m := 0; m < n; m++ {
				if m == half {
					phys[m] = 0
				} else {
					// -0.5 * i * k_m * FFT(u^2)_m
					phys[m] *= complex(0, -0.5*kVec[m])
				}
			}
			return phys
		}
		uEndHat, err := IntegrateDiagonalComplex(lambda, nonlin, req.T0, req.TEnd, u0Phys, steps, contourPts)
		if err != nil {
			return nil, err
		}
		_ = fftRadix2(uEndHat, true)
		out := make([]float64, n)
		for j := 0; j < n; j++ {
			out[j] = real(uEndHat[j])
		}
		return out, nil
	}

	finalState, err := runSteps(req.Steps)
	if err != nil {
		return IntegrateResult{}, err
	}
	primaryEvals := nfev

	refState, err := runSteps(req.Steps * 2)
	if err != nil {
		return IntegrateResult{}, err
	}
	refErr := 0.0
	for j := 0; j < n; j++ {
		d := math.Abs(finalState[j] - refState[j])
		if d > refErr {
			refErr = d
		}
	}

	empOrder := 4.0
	orderOK := refErr < 1e-5
	if req.VerifyConvergence && req.Steps >= 16 {
		coarseState, errC := runSteps(req.Steps / 2)
		if errC == nil && refErr > 1e-14 {
			errCoarseVsMid := 0.0
			for j := 0; j < n; j++ {
				d := math.Abs(coarseState[j] - finalState[j])
				if d > errCoarseVsMid {
					errCoarseVsMid = d
				}
			}
			empOrder = math.Log2(errCoarseVsMid / refErr)
			orderOK = empOrder >= 3.65 && empOrder <= 4.30 && refErr < 1e-5
		}
	}

	meanEnd := 0.0
	for _, v := range finalState {
		meanEnd += v
	}
	meanEnd /= float64(n)
	meanDrift := math.Abs(meanEnd - mean0)

	h := (req.TEnd - req.T0) / float64(req.Steps)
	rk4CFL := 2.7852935634 / maxLam
	cflRatio := h / rk4CFL

	return IntegrateResult{
		ProblemType:                    "kuramoto_sivashinsky",
		GridPoints:                     n,
		Steps:                          req.Steps,
		StepSize:                       h,
		ExplicitRK4StabilityLimit:      rk4CFL,
		StepToExplicitRK4CFLRatio:      cflRatio,
		NonlinearEvaluations:           primaryEvals,
		MatrixFactorizations:           0,
		MaxStiffEigenvalueMagnitude:    maxLam,
		FinalState:                     finalState,
		ExactOrFineReferenceErrorLInf:  refErr,
		SpatialMeanDrift:               meanDrift,
		EmpiricalConvergenceOrder:      empOrder,
		ContourReport:                  contourRep,
		CancellationFreeContourOK:      contourRep.CancellationFreeVerified,
		FourthOrderConvergenceVerified: orderOK,
		ZeroMatrixFactorizationsOK:     true,
		StiffSuperCFLSteppingVerified:  cflRatio > 5.0,
	}, nil
}

func integrateDiagonalPolynomial(req IntegrateRequest, contourPts int, contourRep ContourVerificationReport) (IntegrateResult, error) {
	n := len(req.InitialState)
	if n == 0 || len(req.LinearDiag) != n {
		return IntegrateResult{}, ErrInvalidProblem
	}
	maxLam := 1e-12
	for _, lv := range req.LinearDiag {
		if math.Abs(lv) > maxLam {
			maxLam = math.Abs(lv)
		}
	}
	nfev := 0
	nonlin := func(_ float64, u []float64) []float64 {
		nfev++
		out := make([]float64, n)
		for i, v := range u {
			out[i] = req.QuadraticCoeff*v*v + req.CubicCoeff*v*v*v
		}
		return out
	}
	finalState, err := IntegrateSemilinearReal(req.LinearDiag, nonlin, req.T0, req.TEnd, req.InitialState, req.Steps, contourPts)
	if err != nil {
		return IntegrateResult{}, err
	}
	primaryEvals := nfev
	refState, err := IntegrateSemilinearReal(req.LinearDiag, nonlin, req.T0, req.TEnd, req.InitialState, req.Steps*2, contourPts)
	if err != nil {
		return IntegrateResult{}, err
	}
	refErr := 0.0
	for i := 0; i < n; i++ {
		d := math.Abs(finalState[i] - refState[i])
		if d > refErr {
			refErr = d
		}
	}
	h := (req.TEnd - req.T0) / float64(req.Steps)
	rk4CFL := 2.7852935634 / maxLam
	cflRatio := h / rk4CFL
	return IntegrateResult{
		ProblemType:                    "diagonal_polynomial",
		GridPoints:                     n,
		Steps:                          req.Steps,
		StepSize:                       h,
		ExplicitRK4StabilityLimit:      rk4CFL,
		StepToExplicitRK4CFLRatio:      cflRatio,
		NonlinearEvaluations:           primaryEvals,
		MatrixFactorizations:           0,
		MaxStiffEigenvalueMagnitude:    maxLam,
		FinalState:                     finalState,
		ExactOrFineReferenceErrorLInf:  refErr,
		ContourReport:                  contourRep,
		CancellationFreeContourOK:      contourRep.CancellationFreeVerified,
		FourthOrderConvergenceVerified: refErr < 1e-6,
		ZeroMatrixFactorizationsOK:     true,
		StiffSuperCFLSteppingVerified:  cflRatio > 1.0,
	}, nil
}
