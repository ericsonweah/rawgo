package tensor

import (
	"fmt"
	"math"
	"sort"
)

// ============================================================================
// NIST DLMF Special Functions (Gamma/Beta, Error/Normal, Bessel, Elliptic)
// ============================================================================

const (
	eulerMascheroni = 0.5772156649015328606065120900824024
	halfLog2Pi      = 0.9189385332046727417803297364056176 // 0.5 * ln(2*pi)
	lentzTiny       = 1e-30
)

func checkFiniteScalar(x float64) error {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return ErrNonFiniteInput
	}
	return nil
}

// stirlingLogGammaRem evaluates Stirling's asymptotic remainder Delta(z) = ln(Gamma(z)) - [0.5*ln(2*pi) + (z-0.5)*ln(z) - z]
// for z >= 10 using Bernoulli numbers B_2..B_16 (DLMF 5.11.1, accurate to < 1e-16 for z >= 10).
func stirlingLogGammaRem(z float64) float64 {
	invZ := 1.0 / z
	invZ2 := invZ * invZ
	return invZ * (1.0/12.0 +
		invZ2*(-1.0/360.0+
			invZ2*(1.0/1260.0+
				invZ2*(-1.0/1680.0+
					invZ2*(1.0/1188.0+
						invZ2*(-691.0/360360.0+
							invZ2*(1.0/156.0-3617.0/122400.0*invZ2)))))))
}

// Digamma evaluates psi(x) = d/dx ln(Gamma(x)) (NIST DLMF §5.15) via Euler reflection,
// upward recurrence shift to x >= 10, and 8-term Bernoulli asymptotic expansion.
func Digamma(x float64) (float64, error) {
	if err := checkFiniteScalar(x); err != nil {
		return 0, err
	}
	var acc float64
	if x <= 0.0 {
		if x == math.Floor(x) {
			return 0, fmt.Errorf("%w: Digamma pole at non-positive integer %v", ErrDomain, x)
		}
		// Reflection: psi(x) = psi(1 - x) - pi / tan(pi * x)
		// Reduce x modulo 1 to preserve full trigonometric precision for large negative x.
		frac := x - math.Floor(x) // in (0, 1)
		acc -= math.Pi * (math.Cos(math.Pi*frac) / math.Sin(math.Pi*frac))
		x = 1.0 - x
	}
	for x < 10.0 {
		acc -= 1.0 / x
		x += 1.0
	}
	invX := 1.0 / x
	invX2 := invX * invX
	// DLMF 5.11.2: psi(x) ~ ln(x) - 1/(2x) - sum_{k=1}^8 B_{2k}/(2k * x^{2k})
	asymp := math.Log(x) - 0.5*invX - invX2*(1.0/12.0+
		invX2*(-1.0/120.0+
			invX2*(1.0/252.0+
				invX2*(-1.0/240.0+
					invX2*(1.0/132.0+
						invX2*(-691.0/32760.0+
							invX2*(1.0/12.0-3617.0/8160.0*invX2)))))))
	return acc + asymp, nil
}

// LogBeta evaluates ln(B(a, b)) = ln(Gamma(a)) + ln(Gamma(b)) - ln(Gamma(a+b)) (NIST DLMF §5.12)
// without large-argument subtraction cancellation using DiDonato & Morris Stirling remainders.
func LogBeta(a, b float64) (float64, error) {
	if err := checkFiniteScalar(a); err != nil {
		return 0, err
	}
	if err := checkFiniteScalar(b); err != nil {
		return 0, err
	}
	if a <= 0.0 || b <= 0.0 {
		return 0, fmt.Errorf("%w: LogBeta requires a > 0 and b > 0", ErrDomain)
	}
	p, q := a, b
	if p > q {
		p, q = q, p
	}
	if q < 10.0 {
		lgP, _ := math.Lgamma(p)
		lgQ, _ := math.Lgamma(q)
		lgPQ, _ := math.Lgamma(p + q)
		return (lgP + lgQ) - lgPQ, nil
	}
	if p < 10.0 {
		// q >= 10, p < 10: compute lgamma(p) + [lgamma(q) - lgamma(p+q)] without cancellation
		lgP, _ := math.Lgamma(p)
		u := p / q
		diffQ := stirlingLogGammaRem(q) - stirlingLogGammaRem(p+q) + p - (q-0.5)*math.Log1p(u) - p*math.Log(p+q)
		return lgP + diffQ, nil
	}
	// Both p >= 10 and q >= 10
	u := p / q
	rem := stirlingLogGammaRem(p) + stirlingLogGammaRem(q) - stirlingLogGammaRem(p+q)
	return halfLog2Pi - 0.5*math.Log(p) + p*math.Log(p/(p+q)) - (q-0.5)*math.Log1p(u) + rem, nil
}

// logGammaTerm evaluates a*ln(x) - x - ln(Gamma(a)) without catastrophic cancellation for large a ~ x.
func logGammaTerm(a, x float64) float64 {
	if a < 10.0 {
		lgA, _ := math.Lgamma(a)
		return a*math.Log(x) - x - lgA
	}
	// a*ln(x) - x - [0.5*ln(2*pi) + (a-0.5)*ln(a) - a + Delta(a)]
	// = -0.5*ln(2*pi) + 0.5*ln(a) - Delta(a) + a*(ln(x/a) - (x - a)/a)
	d := (x - a) / a
	return -halfLog2Pi + 0.5*math.Log(a) - stirlingLogGammaRem(a) + a*(math.Log1p(d)-d)
}

func regIncGammaBoth(a, x float64) (p, q float64, err error) {
	if err := checkFiniteScalar(a); err != nil {
		return 0, 0, err
	}
	if err := checkFiniteScalar(x); err != nil {
		return 0, 0, err
	}
	if a <= 0.0 || x < 0.0 {
		return 0, 0, fmt.Errorf("%w: regularized incomplete gamma requires a > 0 and x >= 0", ErrDomain)
	}
	if x == 0.0 {
		return 0.0, 1.0, nil
	}

	logPref := logGammaTerm(a, x)
	if x < a+1.0 {
		// Power series for P(a, x) (DLMF 8.7.1)
		ap := a
		term := 1.0 / a
		sum := term
		for n := 1; n <= 1000; n++ {
			ap += 1.0
			term *= x / ap
			sum += term
			if math.Abs(term) <= math.Abs(sum)*1e-16 {
				break
			}
		}
		if logPref < -745.0 {
			return 0.0, 1.0, nil
		}
		pVal := math.Exp(logPref) * sum
		if pVal > 1.0 {
			pVal = 1.0
		}
		return pVal, 1.0 - pVal, nil
	}

	// Legendre continued fraction for Q(a, x) via Modified Lentz's method (DLMF 8.9.2)
	b0 := x + 1.0 - a
	f := b0
	if math.Abs(f) < lentzTiny {
		f = lentzTiny
	}
	C := f
	D := 0.0
	for k := 1; k <= 1000; k++ {
		fk := float64(k)
		an := -fk * (fk - a)
		bn := x + 2.0*fk + 1.0 - a
		D = bn + an*D
		if math.Abs(D) < lentzTiny {
			D = lentzTiny
		}
		C = bn + an/C
		if math.Abs(C) < lentzTiny {
			C = lentzTiny
		}
		D = 1.0 / D
		delta := C * D
		f *= delta
		if math.Abs(delta-1.0) <= 1e-16 {
			break
		}
	}
	if logPref < -745.0 {
		return 1.0, 0.0, nil
	}
	qVal := math.Exp(logPref) / f
	if qVal > 1.0 {
		qVal = 1.0
	} else if qVal < 0.0 {
		qVal = 0.0
	}
	return 1.0 - qVal, qVal, nil
}

// RegIncGammaP evaluates the lower regularized incomplete gamma function P(a, x) = gamma(a, x) / Gamma(a) (NIST DLMF §8.2).
func RegIncGammaP(a, x float64) (float64, error) {
	p, _, err := regIncGammaBoth(a, x)
	return p, err
}

// RegIncGammaQ evaluates the upper regularized incomplete gamma function Q(a, x) = Gamma(a, x) / Gamma(a) (NIST DLMF §8.2).
func RegIncGammaQ(a, x float64) (float64, error) {
	_, q, err := regIncGammaBoth(a, x)
	return q, err
}

// RegIncBeta evaluates the regularized incomplete beta function I_x(a, b) (NIST DLMF §8.17)
// using DLMF 8.17.22 continued fraction with Modified Lentz and symmetry I_x(a,b) = 1 - I_{1-x}(b,a).
func RegIncBeta(x, a, b float64) (float64, error) {
	if err := checkFiniteScalar(x); err != nil {
		return 0, err
	}
	if err := checkFiniteScalar(a); err != nil {
		return 0, err
	}
	if err := checkFiniteScalar(b); err != nil {
		return 0, err
	}
	if x < 0.0 || x > 1.0 || a <= 0.0 || b <= 0.0 {
		return 0, fmt.Errorf("%w: RegIncBeta requires x in [0,1] and a, b > 0", ErrDomain)
	}
	if x == 0.0 {
		return 0.0, nil
	}
	if x == 1.0 {
		return 1.0, nil
	}
	lb, err := LogBeta(a, b)
	if err != nil {
		return 0, err
	}
	if x > (a+1.0)/(a+b+2.0) {
		val, err := ibetaLentzCF(1.0-x, b, a, lb)
		if err != nil {
			return 0, err
		}
		return 1.0 - val, nil
	}
	return ibetaLentzCF(x, a, b, lb)
}

func ibetaLentzCF(x, a, b, logBetaAB float64) (float64, error) {
	logFront := a*math.Log(x) + b*math.Log1p(-x) - logBetaAB - math.Log(a)
	if logFront < -745.0 {
		return 0.0, nil
	}

	// Evaluate 1 / (1 + d_1 / (1 + d_2 / ...)) via Modified Lentz
	qab := a + b
	qap := a + 1.0
	qam := a - 1.0

	C := 1.0
	D := 1.0 - qab*x/qap
	if math.Abs(D) < lentzTiny {
		D = lentzTiny
	}
	D = 1.0 / D
	h := D

	converged := false
	for m := 1; m <= 1000; m++ {
		fm := float64(m)
		m2 := 2.0 * fm
		// Even step d_{2m}
		aa := fm * (b - fm) * x / ((qam + m2) * (a + m2))
		D = 1.0 + aa*D
		if math.Abs(D) < lentzTiny {
			D = lentzTiny
		}
		C = 1.0 + aa/C
		if math.Abs(C) < lentzTiny {
			C = lentzTiny
		}
		D = 1.0 / D
		h *= D * C

		// Odd step d_{2m+1}
		aa = -(a + fm) * (qab + fm) * x / ((a + m2) * (qap + m2))
		D = 1.0 + aa*D
		if math.Abs(D) < lentzTiny {
			D = lentzTiny
		}
		C = 1.0 + aa/C
		if math.Abs(C) < lentzTiny {
			C = lentzTiny
		}
		D = 1.0 / D
		del := D * C
		h *= del
		if math.Abs(del-1.0) <= 1e-16 {
			converged = true
			break
		}
	}
	if !converged {
		return 0, ErrNonConvergence
	}
	res := math.Exp(logFront) * h
	if res > 1.0 {
		res = 1.0
	} else if res < 0.0 {
		res = 0.0
	}
	return res, nil
}

// NormalCDF evaluates the standard normal cumulative distribution Phi(x) = 0.5 * erfc(-x / sqrt(2)) (NIST DLMF §7.2).
func NormalCDF(x float64) (float64, error) {
	if err := checkFiniteScalar(x); err != nil {
		return 0, err
	}
	return 0.5 * math.Erfc(-x/math.Sqrt2), nil
}

// NormalQuantile evaluates the standard normal inverse CDF Phi^{-1}(p) for p in (0, 1)
// using Peter J. Acklam's rational approximation polished with two third-order Halley iterations to full IEEE-754 precision.
func NormalQuantile(p float64) (float64, error) {
	if err := checkFiniteScalar(p); err != nil {
		return 0, err
	}
	if p <= 0.0 || p >= 1.0 {
		return 0, fmt.Errorf("%w: NormalQuantile requires p in (0, 1), got %v", ErrDomain, p)
	}
	return normalQuantileRaw(p, 1.0-p), nil
}

// normalQuantileRaw takes both p and q = 1 - p to preserve tail accuracy when q is known directly.
func normalQuantileRaw(p, q float64) float64 {
	var (
		a1 = -3.969683028665376e+01
		a2 = 2.209460984245205e+02
		a3 = -2.759285104469687e+02
		a4 = 1.383577518672690e+02
		a5 = -3.066479806614716e+01
		a6 = 2.506628277459239e+00

		b1 = -5.447609879822406e+01
		b2 = 1.615858368580409e+02
		b3 = -1.556989798598866e+02
		b4 = 6.680131188771972e+01
		b5 = -1.328068155288572e+01

		c1 = -7.784894002430293e-03
		c2 = -3.223964580411365e-01
		c3 = -2.400758277161838e+00
		c4 = -2.549732539343734e+00
		c5 = 4.374664141464968e+00
		c6 = 2.938163982698783e+00

		d1 = 7.784695709041462e-03
		d2 = 3.224671290700398e-01
		d3 = 2.445134137142996e+00
		d4 = 3.754408661907416e+00
	)

	const pLow = 0.02425
	var z float64
	if p < pLow {
		t := math.Sqrt(-2.0 * math.Log(p))
		z = (((((c1*t+c2)*t+c3)*t+c4)*t+c5)*t + c6) / ((((d1*t+d2)*t+d3)*t+d4)*t + 1.0)
	} else if q < pLow {
		t := math.Sqrt(-2.0 * math.Log(q))
		z = -(((((c1*t+c2)*t+c3)*t+c4)*t+c5)*t + c6) / ((((d1*t+d2)*t+d3)*t+d4)*t + 1.0)
	} else {
		u := p - 0.5
		r := u * u
		z = (((((a1*r+a2)*r+a3)*r+a4)*r+a5)*r + a6) * u / (((((b1*r+b2)*r+b3)*r+b4)*r+b5)*r + 1.0)
	}

	// Two third-order Halley polish steps to full 53-bit IEEE-754 accuracy
	sqrt2Pi := math.Sqrt(2.0 * math.Pi)
	for step := 0; step < 2; step++ {
		var errPhi float64
		if p <= 0.5 {
			errPhi = 0.5*math.Erfc(-z/math.Sqrt2) - p
		} else {
			// Phi(z) - p = (1 - 0.5*erfc(z/sqrt2)) - (1 - q) = q - 0.5*erfc(z/sqrt2)
			errPhi = q - 0.5*math.Erfc(z/math.Sqrt2)
		}
		u := errPhi * sqrt2Pi * math.Exp(0.5*z*z)
		if math.IsInf(u, 0) || math.IsNaN(u) {
			break
		}
		z -= u / (1.0 + 0.5*z*u)
	}
	return z
}

// ErfInv evaluates the inverse error function erf^{-1}(x) for x in (-1, 1) (NIST DLMF §7.17)
// polished via Halley's method to full IEEE-754 precision.
func ErfInv(x float64) (float64, error) {
	if err := checkFiniteScalar(x); err != nil {
		return 0, err
	}
	if x <= -1.0 || x >= 1.0 {
		return 0, fmt.Errorf("%w: ErfInv requires x in (-1, 1), got %v", ErrDomain, x)
	}
	if x == 0.0 {
		return 0.0, nil
	}
	ax := math.Abs(x)
	halfSqrtPi := 0.5 * math.Sqrt(math.Pi)
	var w float64
	if ax <= 0.5 {
		p := 0.5 + 0.5*ax
		w = normalQuantileRaw(p, 0.5-0.5*ax) / math.Sqrt2
		for step := 0; step < 2; step++ {
			errErf := math.Erf(w) - ax
			u := halfSqrtPi * errErf * math.Exp(w*w)
			w -= u / (1.0 - w*u)
		}
	} else {
		q := 1.0 - ax // exact by Sterbenz's lemma for 0.5 < ax < 1
		w = -normalQuantileRaw(0.5*q, 1.0-0.5*q) / math.Sqrt2
		for step := 0; step < 2; step++ {
			errErfc := math.Erfc(w) - q
			u := -halfSqrtPi * errErfc * math.Exp(w*w)
			w -= u / (1.0 - w*u)
		}
	}
	return math.Copysign(w, x), nil
}

// besselJSeries evaluates J_n(x) for x >= 0 and n >= 0 via the ascending DLMF 10.2.2 power series.
func besselJSeries(n int, x float64) float64 {
	if x == 0.0 {
		if n == 0 {
			return 1.0
		}
		return 0.0
	}
	halfX := 0.5 * x
	pref := 1.0
	for k := 1; k <= n; k++ {
		pref *= halfX / float64(k)
	}
	if pref == 0.0 {
		return 0.0
	}
	negQ := -halfX * halfX
	term := 1.0
	sum := 1.0
	var comp float64 // Neumaier compensation
	for k := 1; k <= 200; k++ {
		term *= negQ / (float64(k) * float64(n+k))
		t := sum + term
		if math.Abs(sum) >= math.Abs(term) {
			comp += (sum - t) + term
		} else {
			comp += (term - t) + sum
		}
		sum = t
		if math.Abs(term) <= math.Abs(sum+comp)*1e-17 {
			break
		}
	}
	return pref * (sum + comp)
}

// besselJIntegralMidpoint evaluates J_n(x) = (1/pi) * int_0^pi cos(n*theta - x*sin(theta)) dtheta
// using an M-point composite midpoint rule on [0, pi]. By Jacobi-Anger periodicity, aliasing error
// is bounded by 2*|J_{2M-n}(x)| < 10^-25 for |x| <= 25 and n <= 16 when M = 48.
func besselJIntegralMidpoint(n int, x float64) float64 {
	const M = 48
	fn := float64(n)
	step := math.Pi / float64(M)
	var sum float64
	for j := 0; j < M; j++ {
		theta := (float64(j) + 0.5) * step
		sum += math.Cos(fn*theta - x*math.Sin(theta))
	}
	return sum / float64(M)
}

// besselJHankelAsymptotic evaluates J_nu(x) for x > 25 (nu = 0 or 1) via Hankel's expansion (DLMF §10.17.3).
func besselJHankelAsymptotic(nu int, x float64) float64 {
	mu := 4.0 * float64(nu*nu)
	eightX := 8.0 * x
	P := 1.0
	Q := 0.0
	term := 1.0
	prevAbs := 1.0
	for k := 1; k <= 30; k++ {
		odd := float64(2*k - 1)
		term *= (mu - odd*odd) / (float64(k) * eightX)
		at := math.Abs(term)
		if at > prevAbs {
			break
		}
		prevAbs = at
		if k%2 == 1 {
			if ((k-1)/2)%2 == 0 {
				Q += term
			} else {
				Q -= term
			}
		} else {
			if (k/2)%2 == 0 {
				P += term
			} else {
				P -= term
			}
		}
		if at < 1e-17 {
			break
		}
	}
	// Argument reduction for chi = x - (nu/2 + 1/4)*pi using math.Remainder(x, 2*pi)
	rem := math.Remainder(x, 2.0*math.Pi)
	chi := rem - (0.5*float64(nu)+0.25)*math.Pi
	amp := math.Sqrt(2.0 / (math.Pi * x))
	return amp * (P*math.Cos(chi) - Q*math.Sin(chi))
}

// BesselJ0 evaluates the Bessel function of the first kind J_0(x) (NIST DLMF §10.2).
func BesselJ0(x float64) (float64, error) {
	if err := checkFiniteScalar(x); err != nil {
		return 0, err
	}
	ax := math.Abs(x)
	if ax <= 4.0 {
		return besselJSeries(0, ax), nil
	}
	if ax <= 25.0 {
		return besselJIntegralMidpoint(0, ax), nil
	}
	return besselJHankelAsymptotic(0, ax), nil
}

// BesselJ1 evaluates the Bessel function of the first kind J_1(x) (NIST DLMF §10.2).
func BesselJ1(x float64) (float64, error) {
	if err := checkFiniteScalar(x); err != nil {
		return 0, err
	}
	ax := math.Abs(x)
	var val float64
	if ax <= 4.0 {
		val = besselJSeries(1, ax)
	} else if ax <= 25.0 {
		val = besselJIntegralMidpoint(1, ax)
	} else {
		val = besselJHankelAsymptotic(1, ax)
	}
	if x < 0.0 {
		return -val, nil
	}
	return val, nil
}

// BesselJn evaluates the integer-order Bessel function of the first kind J_n(x) (NIST DLMF §10.2, §10.74).
func BesselJn(n int, x float64) (float64, error) {
	if err := checkFiniteScalar(x); err != nil {
		return 0, err
	}
	sign := 1.0
	if n < 0 {
		n = -n
		if n%2 == 1 {
			sign = -sign
		}
	}
	if x < 0.0 {
		x = -x
		if n%2 == 1 {
			sign = -sign
		}
	}
	if n == 0 {
		v, err := BesselJ0(x)
		return sign * v, err
	}
	if n == 1 {
		v, err := BesselJ1(x)
		return sign * v, err
	}
	if x == 0.0 {
		return 0.0, nil
	}

	// Forward recurrence is numerically stable when x > n
	if x > float64(n) {
		j0, _ := BesselJ0(x)
		j1, _ := BesselJ1(x)
		twoOverX := 2.0 / x
		jm1, jm := j0, j1
		for k := 1; k < n; k++ {
			jp1 := float64(k)*twoOverX*jm - jm1
			jm1, jm = jm, jp1
		}
		return sign * jm, nil
	}

	// Small-x power series when x <= 2*sqrt(n+1) has negligible cancellation
	if x <= 2.0*math.Sqrt(float64(n+1)) {
		return sign * besselJSeries(n, x), nil
	}

	// Miller's backward recurrence with Neumann even-order normalization: J_0(x) + 2*sum_{m>=1} J_{2m}(x) == 1
	mStart := n + int(45.0+math.Sqrt(40.0*float64(n)))
	if mStart%2 == 1 {
		mStart++
	}
	twoOverX := 2.0 / x
	next := 0.0
	curr := 1.0
	var targetVal, evenSum float64
	const rescaleLimit = 1e100

	for k := mStart; k >= 1; k-- {
		prev := float64(k)*twoOverX*curr - next
		next = curr
		curr = prev
		if math.Abs(curr) > rescaleLimit {
			curr *= 1e-100
			next *= 1e-100
			targetVal *= 1e-100
			evenSum *= 1e-100
		}
		idx := k - 1
		if idx == n {
			targetVal = curr
		}
		if idx == 0 {
			evenSum += curr
		} else if idx%2 == 0 {
			evenSum += 2.0 * curr
		}
	}
	return sign * (targetVal / evenSum), nil
}

// BesselI0 evaluates the modified Bessel function of the first kind I_0(x) (NIST DLMF §10.25, §10.40).
func BesselI0(x float64) (float64, error) {
	if err := checkFiniteScalar(x); err != nil {
		return 0, err
	}
	ax := math.Abs(x)
	if ax <= 30.0 {
		q := 0.25 * ax * ax
		term := 1.0
		sum := 1.0
		for k := 1; k <= 150; k++ {
			fk := float64(k)
			term *= q / (fk * fk)
			sum += term
			if term <= sum*1e-17 {
				break
			}
		}
		return sum, nil
	}
	return math.Exp(ax) * besselIScaledAsymptotic(0, ax), nil
}

// BesselI1 evaluates the modified Bessel function of the first kind I_1(x) (NIST DLMF §10.25, §10.40).
func BesselI1(x float64) (float64, error) {
	if err := checkFiniteScalar(x); err != nil {
		return 0, err
	}
	if x == 0.0 {
		return 0.0, nil
	}
	ax := math.Abs(x)
	var val float64
	if ax <= 30.0 {
		q := 0.25 * ax * ax
		term := 0.5 * ax
		sum := term
		for k := 1; k <= 150; k++ {
			fk := float64(k)
			term *= q / (fk * (fk + 1.0))
			sum += term
			if term <= sum*1e-17 {
				break
			}
		}
		val = sum
	} else {
		val = math.Exp(ax) * besselIScaledAsymptotic(1, ax)
	}
	if x < 0.0 {
		return -val, nil
	}
	return val, nil
}

// besselIScaledAsymptotic evaluates exp(-x) * I_nu(x) for x > 30 via DLMF 10.40.1.
func besselIScaledAsymptotic(nu int, x float64) float64 {
	mu := 4.0 * float64(nu*nu)
	eightX := 8.0 * x
	term := 1.0
	sum := 1.0
	prevAbs := 1.0
	for k := 1; k <= 30; k++ {
		odd := float64(2*k - 1)
		term *= -(mu - odd*odd) / (float64(k) * eightX)
		at := math.Abs(term)
		if at > prevAbs {
			break
		}
		prevAbs = at
		sum += term
		if at < 1e-17 {
			break
		}
	}
	return sum / math.Sqrt(2.0*math.Pi*x)
}

// besselK0K1Pair computes both K_0(x) and K_1(x) for x > 0 to full IEEE-754 precision.
func besselK0K1Pair(x float64) (k0, k1 float64) {
	if x <= 2.0 {
		// Ascending power series (DLMF 10.31.2) — zero catastrophic cancellation on (0, 2]
		i0, _ := BesselI0(x)
		i1, _ := BesselI1(x)
		lnHalfX := math.Log(0.5 * x)
		q := 0.25 * x * x

		psi := -eulerMascheroni
		term0 := 1.0
		sum0 := psi

		term1 := 1.0
		sum1 := 2.0*psi + 1.0 // psi(1) + psi(2)

		for k := 1; k <= 60; k++ {
			fk := float64(k)
			psi += 1.0 / fk
			term0 *= q / (fk * fk)
			add0 := psi * term0
			sum0 += add0

			term1 *= q / (fk * (fk + 1.0))
			add1 := (2.0*psi + 1.0/(fk+1.0)) * term1
			sum1 += add1
			if math.Abs(add0) <= 1e-17 && math.Abs(add1) <= 1e-17 {
				break
			}
		}
		k0 = -lnHalfX*i0 + sum0
		k1 = 1.0/x + lnHalfX*i1 - 0.25*x*sum1
		return k0, k1
	}

	if x <= 30.0 {
		// Exact Stieltjes continued fraction for K_1(x)/K_0(x) + exact Wronskian I_0*K_1 + I_1*K_0 = 1/x
		// K_1(x)/K_0(x) = 1 + z / (1 + c_1*z / (1 + c_2*z / ...)), z = 1/(2x), c_k = floor(k/2) + 0.5
		z := 0.5 / x
		f := 1.0
		C := 1.0
		D := 0.0
		for k := 1; k <= 200; k++ {
			ck := float64(k/2) + 0.5
			an := ck * z
			D = 1.0 + an*D
			if math.Abs(D) < lentzTiny {
				D = lentzTiny
			}
			C = 1.0 + an/C
			if math.Abs(C) < lentzTiny {
				C = lentzTiny
			}
			D = 1.0 / D
			del := C * D
			f *= del
			if math.Abs(del-1.0) <= 1e-16 {
				break
			}
		}
		rho := 1.0 + z/f // K_1(x) / K_0(x) > 1
		i0, _ := BesselI0(x)
		i1, _ := BesselI1(x)
		k0 = 1.0 / (x * (i0*rho + i1))
		k1 = rho * k0
		return k0, k1
	}

	// Asymptotic expansion for x > 30 (DLMF 10.40.2)
	if x > 710.0 {
		return 0.0, 0.0
	}
	pref := math.Sqrt(math.Pi/(2.0*x)) * math.Exp(-x)
	eightX := 8.0 * x

	// DLMF 10.40.2: K_nu(x) ~ sqrt(pi/(2x)) e^{-x} sum_{k>=0} a_k(nu) / x^k
	// where a_k(nu) = prod_{j=1}^k (4*nu^2 - (2j-1)^2) / (k! * 8^k).
	sum0, term0 := 1.0, 1.0
	sum1, term1 := 1.0, 1.0
	for k := 1; k <= 30; k++ {
		oddSq := float64((2*k - 1) * (2*k - 1))
		denom := float64(k) * eightX
		term0 *= (-oddSq) / denom
		term1 *= (4.0 - oddSq) / denom
		sum0 += term0
		sum1 += term1
		if math.Abs(term0) < 1e-17 && math.Abs(term1) < 1e-17 {
			break
		}
	}
	return pref * sum0, pref * sum1
}

// BesselK0 evaluates the modified Bessel function of the second kind K_0(x) for x > 0 (NIST DLMF §10.25).
func BesselK0(x float64) (float64, error) {
	if err := checkFiniteScalar(x); err != nil {
		return 0, err
	}
	if x <= 0.0 {
		return 0, fmt.Errorf("%w: BesselK0 requires x > 0, got %v", ErrDomain, x)
	}
	k0, _ := besselK0K1Pair(x)
	return k0, nil
}

// BesselK1 evaluates the modified Bessel function of the second kind K_1(x) for x > 0 (NIST DLMF §10.25).
func BesselK1(x float64) (float64, error) {
	if err := checkFiniteScalar(x); err != nil {
		return 0, err
	}
	if x <= 0.0 {
		return 0, fmt.Errorf("%w: BesselK1 requires x > 0, got %v", ErrDomain, x)
	}
	_, k1 := besselK0K1Pair(x)
	return k1, nil
}

// CarlsonRF evaluates Carlson's symmetric elliptic integral of the first kind R_F(x, y, z)
// using Carlson's duplication theorem and 7th-order Taylor polynomial (NIST DLMF §19.36.1).
func CarlsonRF(x, y, z float64) (float64, error) {
	if err := checkFiniteScalar(x); err != nil {
		return 0, err
	}
	if err := checkFiniteScalar(y); err != nil {
		return 0, err
	}
	if err := checkFiniteScalar(z); err != nil {
		return 0, err
	}
	if x < 0.0 || y < 0.0 || z < 0.0 {
		return 0, fmt.Errorf("%w: CarlsonRF requires non-negative arguments", ErrDomain)
	}
	zeros := 0
	if x == 0.0 {
		zeros++
	}
	if y == 0.0 {
		zeros++
	}
	if z == 0.0 {
		zeros++
	}
	if zeros >= 2 {
		return 0, fmt.Errorf("%w: CarlsonRF allows at most one zero argument", ErrDomain)
	}

	xt, yt, zt := x, y, z
	for iter := 0; iter < 64; iter++ {
		ave := (xt + yt + zt) / 3.0
		dx := math.Abs(ave-xt) / ave
		dy := math.Abs(ave-yt) / ave
		dz := math.Abs(ave-zt) / ave
		if math.Max(dx, math.Max(dy, dz)) < 1.5e-3 {
			X := (ave - xt) / ave
			Y := (ave - yt) / ave
			Z := -X - Y
			E2 := X*Y - Z*Z
			E3 := X * Y * Z
			poly := 1.0 -
				(1.0/10.0)*E2 +
				(1.0/14.0)*E3 +
				(1.0/24.0)*E2*E2 -
				(3.0/44.0)*E2*E3 -
				(5.0/208.0)*E2*E2*E2 +
				(3.0/104.0)*E3*E3 +
				(1.0/16.0)*E2*E2*E3
			return poly / math.Sqrt(ave), nil
		}
		rx := math.Sqrt(xt)
		ry := math.Sqrt(yt)
		rz := math.Sqrt(zt)
		lam := rx*(ry+rz) + ry*rz
		xt = 0.25 * (xt + lam)
		yt = 0.25 * (yt + lam)
		zt = 0.25 * (zt + lam)
	}
	return 0, ErrNonConvergence
}

// EllipticK evaluates the complete elliptic integral of the first kind K(m) = int_0^{pi/2} (1 - m*sin^2(t))^{-1/2} dt
// in parameter convention m = k^2 < 1 (NIST DLMF §19.2.8, §19.25.1).
func EllipticK(m float64) (float64, error) {
	if err := checkFiniteScalar(m); err != nil {
		return 0, err
	}
	if m >= 1.0 {
		return 0, fmt.Errorf("%w: EllipticK requires parameter m < 1, got %v", ErrDomain, m)
	}
	return CarlsonRF(0.0, 1.0-m, 1.0)
}

// EllipticE evaluates the complete elliptic integral of the second kind E(m) = int_0^{pi/2} sqrt(1 - m*sin^2(t)) dt
// in parameter convention m = k^2 <= 1 via Gauss-Legendre AGM (NIST DLMF §19.8.5).
func EllipticE(m float64) (float64, error) {
	if err := checkFiniteScalar(m); err != nil {
		return 0, err
	}
	if m > 1.0 {
		return 0, fmt.Errorf("%w: EllipticE requires parameter m <= 1, got %v", ErrDomain, m)
	}
	if m == 1.0 {
		return 1.0, nil
	}
	if m == 0.0 {
		return 0.5 * math.Pi, nil
	}
	if m < 0.0 {
		// Imaginary-modulus transformation: E(m) = sqrt(1 - m) * E(-m / (1 - m))
		oneMinusM := 1.0 - m
		val, err := ellipticEPositive( -m / oneMinusM )
		if err != nil {
			return 0, err
		}
		return math.Sqrt(oneMinusM) * val, nil
	}
	return ellipticEPositive(m)
}

func ellipticEPositive(m float64) (float64, error) {
	a := 1.0
	g := math.Sqrt(1.0 - m)
	sum := 0.5 * m
	pow2 := 0.5
	for iter := 0; iter < 40; iter++ {
		c := 0.5 * (a - g)
		aNext := 0.5 * (a + g)
		gNext := math.Sqrt(a * g)
		pow2 *= 2.0
		term := pow2 * c * c
		sum += term
		a, g = aNext, gNext
		if math.Abs(a-g) <= scicompMachEps*a {
			break
		}
	}
	return (0.5 * math.Pi / a) * (1.0 - sum), nil
}

// ============================================================================
// Scientific Statistics, Exact Distributions, OLS/Ridge & Hypothesis Tests
// ============================================================================

// SummaryStats holds compensated descriptive statistics and exact empirical quantiles.
type SummaryStats struct {
	Count          int     `json:"count"`
	Mean           float64 `json:"mean"`
	SampleVariance float64 `json:"sample_variance"`
	StdDev         float64 `json:"std_dev"`
	Skewness       float64 `json:"skewness"`
	ExcessKurtosis float64 `json:"excess_kurtosis"`
	Min            float64 `json:"min"`
	Q25            float64 `json:"q25"`
	Median         float64 `json:"median"`
	Q75            float64 `json:"q75"`
	Max            float64 `json:"max"`
	IQR            float64 `json:"iqr"`
}

func neumaierAdd(sum, comp, x float64) (float64, float64) {
	t := sum + x
	if math.Abs(sum) >= math.Abs(x) {
		comp += (sum - t) + x
	} else {
		comp += (x - t) + sum
	}
	return t, comp
}

// SummarizeSample computes Neumaier-compensated descriptive moments and exact sorted quantiles.
func SummarizeSample(data []float64) (SummaryStats, error) {
	if err := validateVector(data, 0); err != nil {
		// Allow vectors > MaxMatrixDim in 1D statistical samples, only enforce len >= 1 and finite values
		if len(data) < 1 {
			return SummaryStats{}, ErrInvalidDimensions
		}
		for i, v := range data {
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return SummaryStats{}, fmt.Errorf("%w at [%d]", ErrNonFiniteInput, i)
			}
		}
	}

	n := len(data)
	fn := float64(n)
	var sum, comp float64
	for _, x := range data {
		sum, comp = neumaierAdd(sum, comp, x)
	}
	mean := (sum + comp) / fn

	var (
		s1, c1 float64
		s2, c2 float64
		s3, c3 float64
		s4, c4 float64
	)
	for _, x := range data {
		d := x - mean
		d2 := d * d
		s1, c1 = neumaierAdd(s1, c1, d)
		s2, c2 = neumaierAdd(s2, c2, d2)
		s3, c3 = neumaierAdd(s3, c3, d2*d)
		s4, c4 = neumaierAdd(s4, c4, d2*d2)
	}
	corr := (s1 + c1) / fn
	m2 := (s2 + c2) - fn*corr*corr
	if m2 < 0.0 {
		m2 = 0.0
	}
	m3 := s3 + c3
	m4 := s4 + c4

	var sampVar, stdDev, skew, excKurt float64
	if n >= 2 {
		sampVar = m2 / float64(n-1)
		stdDev = math.Sqrt(sampVar)
	}
	popVar := m2 / fn
	if popVar > 0 {
		popSD := math.Sqrt(popVar)
		g1 := (m3 / fn) / (popVar * popSD)
		g2 := (m4 / fn) / (popVar * popVar) - 3.0
		if n >= 3 {
			skew = math.Sqrt(fn*float64(n-1)) / float64(n-2) * g1
		} else {
			skew = g1
		}
		if n >= 4 {
			excKurt = (float64(n-1) / (float64(n-2) * float64(n-3))) * ((fn+1.0)*g2 + 6.0)
		} else {
			excKurt = g2
		}
	}

	sorted := append([]float64(nil), data...)
	sort.Float64s(sorted)
	q25 := sortedQuantileType7(sorted, 0.25)
	med := sortedQuantileType7(sorted, 0.50)
	q75 := sortedQuantileType7(sorted, 0.75)

	return SummaryStats{
		Count:          n,
		Mean:           mean,
		SampleVariance: sampVar,
		StdDev:         stdDev,
		Skewness:       skew,
		ExcessKurtosis: excKurt,
		Min:            sorted[0],
		Q25:            q25,
		Median:         med,
		Q75:            q75,
		Max:            sorted[n-1],
		IQR:            q75 - q25,
	}, nil
}

func sortedQuantileType7(sorted []float64, p float64) float64 {
	n := len(sorted)
	if n == 1 {
		return sorted[0]
	}
	if p <= 0 {
		return sorted[0]
	}
	if p >= 1 {
		return sorted[n-1]
	}
	idx := p * float64(n-1)
	lo := int(math.Floor(idx))
	hi := lo + 1
	if hi >= n {
		return sorted[n-1]
	}
	frac := idx - float64(lo)
	return sorted[lo]*(1.0-frac) + sorted[hi]*frac
}

// Mean computes the Neumaier-compensated arithmetic mean of data.
func Mean(data []float64) (float64, error) {
	st, err := SummarizeSample(data)
	return st.Mean, err
}

// SampleVariance computes the compensated unbiased sample variance s^2 (denominator n-1) of data.
func SampleVariance(data []float64) (float64, error) {
	if len(data) < 2 {
		return 0, ErrInvalidDimensions
	}
	st, err := SummarizeSample(data)
	return st.SampleVariance, err
}

// StdDev computes the compensated sample standard deviation s of data.
func StdDev(data []float64) (float64, error) {
	if len(data) < 2 {
		return 0, ErrInvalidDimensions
	}
	st, err := SummarizeSample(data)
	return st.StdDev, err
}

// Skewness computes the bias-corrected Fisher-Pearson sample skewness of data (n >= 3).
func Skewness(data []float64) (float64, error) {
	if len(data) < 3 {
		return 0, ErrInvalidDimensions
	}
	st, err := SummarizeSample(data)
	return st.Skewness, err
}

// ExcessKurtosis computes the bias-corrected Fisher sample excess kurtosis of data (n >= 4).
func ExcessKurtosis(data []float64) (float64, error) {
	if len(data) < 4 {
		return 0, ErrInvalidDimensions
	}
	st, err := SummarizeSample(data)
	return st.ExcessKurtosis, err
}

// Quantile computes the exact Hyndman-Fan Type 7 empirical quantile at p in [0, 1].
func Quantile(data []float64, p float64) (float64, error) {
	if err := checkFiniteScalar(p); err != nil {
		return 0, err
	}
	if p < 0.0 || p > 1.0 {
		return 0, ErrDomain
	}
	if len(data) < 1 {
		return 0, ErrInvalidDimensions
	}
	for i, v := range data {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, fmt.Errorf("%w at [%d]", ErrNonFiniteInput, i)
		}
	}
	sorted := append([]float64(nil), data...)
	sort.Float64s(sorted)
	return sortedQuantileType7(sorted, p), nil
}

// Median computes the exact median of data.
func Median(data []float64) (float64, error) { return Quantile(data, 0.5) }

// IQR computes the exact interquartile range Q75 - Q25 of data.
func IQR(data []float64) (float64, error) {
	st, err := SummarizeSample(data)
	return st.IQR, err
}

// StudentTCDF evaluates P(T <= t) for Student's t-distribution with df > 0 degrees of freedom via RegIncBeta.
func StudentTCDF(t, df float64) (float64, error) {
	if err := checkFiniteScalar(t); err != nil {
		return 0, err
	}
	if err := checkFiniteScalar(df); err != nil {
		return 0, err
	}
	if df <= 0.0 {
		return 0, ErrDomain
	}
	if t == 0.0 {
		return 0.5, nil
	}
	x := df / (df + t*t)
	ib, err := RegIncBeta(x, 0.5*df, 0.5)
	if err != nil {
		return 0, err
	}
	if t > 0.0 {
		return 1.0 - 0.5*ib, nil
	}
	return 0.5 * ib, nil
}

// StudentTSurvival evaluates the upper-tail survival P(T > t) for Student's t-distribution without 1-CDF cancellation.
func StudentTSurvival(t, df float64) (float64, error) {
	if err := checkFiniteScalar(t); err != nil {
		return 0, err
	}
	if err := checkFiniteScalar(df); err != nil {
		return 0, err
	}
	if df <= 0.0 {
		return 0, ErrDomain
	}
	if t == 0.0 {
		return 0.5, nil
	}
	x := df / (df + t*t)
	ib, err := RegIncBeta(x, 0.5*df, 0.5)
	if err != nil {
		return 0, err
	}
	if t > 0.0 {
		return 0.5 * ib, nil
	}
	return 1.0 - 0.5*ib, nil
}

// ChiSquareCDF evaluates P(X <= x) for Chi-square distribution with df > 0 via RegIncGammaP.
func ChiSquareCDF(x, df float64) (float64, error) {
	if err := checkFiniteScalar(x); err != nil {
		return 0, err
	}
	if err := checkFiniteScalar(df); err != nil {
		return 0, err
	}
	if df <= 0.0 {
		return 0, ErrDomain
	}
	if x <= 0.0 {
		return 0.0, nil
	}
	return RegIncGammaP(0.5*df, 0.5*x)
}

// ChiSquareSurvival evaluates P(X > x) for Chi-square distribution with df > 0 via RegIncGammaQ.
func ChiSquareSurvival(x, df float64) (float64, error) {
	if err := checkFiniteScalar(x); err != nil {
		return 0, err
	}
	if err := checkFiniteScalar(df); err != nil {
		return 0, err
	}
	if df <= 0.0 {
		return 0, ErrDomain
	}
	if x <= 0.0 {
		return 1.0, nil
	}
	return RegIncGammaQ(0.5*df, 0.5*x)
}

// FDistCDF evaluates P(F <= f) for Snedecor's F-distribution with (d1, d2) > 0 via RegIncBeta.
func FDistCDF(f, d1, d2 float64) (float64, error) {
	if err := checkFiniteScalar(f); err != nil {
		return 0, err
	}
	if err := checkFiniteScalar(d1); err != nil {
		return 0, err
	}
	if err := checkFiniteScalar(d2); err != nil {
		return 0, err
	}
	if d1 <= 0.0 || d2 <= 0.0 {
		return 0, ErrDomain
	}
	if f <= 0.0 {
		return 0.0, nil
	}
	x := (d1 * f) / (d1*f + d2)
	return RegIncBeta(x, 0.5*d1, 0.5*d2)
}

// FDistSurvival evaluates P(F > f) for Snedecor's F-distribution without 1-CDF subtraction loss.
func FDistSurvival(f, d1, d2 float64) (float64, error) {
	if err := checkFiniteScalar(f); err != nil {
		return 0, err
	}
	if err := checkFiniteScalar(d1); err != nil {
		return 0, err
	}
	if err := checkFiniteScalar(d2); err != nil {
		return 0, err
	}
	if d1 <= 0.0 || d2 <= 0.0 {
		return 0, ErrDomain
	}
	if f <= 0.0 {
		return 1.0, nil
	}
	x := d2 / (d1*f + d2)
	return RegIncBeta(x, 0.5*d2, 0.5*d1)
}

// ============================================================================
// QR/SVD-Backed Ordinary Least Squares (FitOLS) & Ridge Regression (FitRidge)
// ============================================================================

// RegressionResult reports coefficients, standard errors, Student-t inference, R^2, and conditioning.
type RegressionResult struct {
	Coefficients    []float64 `json:"coefficients"`
	StdErrors       []float64 `json:"std_errors"`
	TStats          []float64 `json:"t_stats"`
	PValues         []float64 `json:"p_values"`
	R2              float64   `json:"r2"`
	AdjustedR2      float64   `json:"adjusted_r2"`
	ConditionNumber float64   `json:"condition_number"`
	IllConditioned  bool      `json:"ill_conditioned"`
	ResidualNorm    float64   `json:"residual_norm"`
	DegreesFreedom  float64   `json:"degrees_freedom"`
	EffectiveRank   int       `json:"effective_rank"`
	HasIntercept    bool      `json:"has_intercept"`
}

func buildDesignMatrix(X [][]float64, addIntercept bool) ([][]float64, error) {
	m, n, err := validateDenseMatrix(X)
	if err != nil {
		return nil, err
	}
	if !addIntercept {
		return cloneMatrix(X), nil
	}
	if n+1 > MaxMatrixDim {
		return nil, ErrDimensionExceedsMax
	}
	D := make([][]float64, m)
	for i := 0; i < m; i++ {
		row := make([]float64, n+1)
		row[0] = 1.0
		copy(row[1:], X[i])
		D[i] = row
	}
	return D, nil
}

// FitOLS fits an Ordinary Least Squares model via SVD/QR (optionally prepending an intercept column at index 0)
// and computes standard errors, Student-t statistics, two-sided p-values, R^2, Adjusted R^2, and 2-norm condition number.
func FitOLS(X [][]float64, y []float64, addIntercept bool) (*RegressionResult, error) {
	D, err := buildDesignMatrix(X, addIntercept)
	if err != nil {
		return nil, err
	}
	nObs, nParams := len(D), len(D[0])
	if err := validateVector(y, nObs); err != nil {
		return nil, err
	}

	svd, err := DecomposeSVD(D)
	if err != nil {
		return nil, err
	}
	beta, resNorm, effRank, err := svd.PseudoInverseSolve(y, 0)
	if err != nil {
		return nil, err
	}

	// Verify QR agreement when full-rank overdetermined
	if nObs >= nParams && effRank == nParams {
		if qr, errQR := DecomposeQR(D, true); errQR == nil && qr.Rank == nParams {
			if betaQR, resQR, errLS := qr.SolveLeastSquares(y); errLS == nil && resQR < resNorm {
				beta = betaQR
				resNorm = resQR
			}
		}
	}

	yMean, _ := Mean(y)
	var tss float64
	if addIntercept {
		for _, yi := range y {
			d := yi - yMean
			tss += d * d
		}
	} else {
		for _, yi := range y {
			tss += yi * yi
		}
	}
	rss := resNorm * resNorm
	r2 := 1.0
	if tss > 0 {
		r2 = 1.0 - rss/tss
	}

	dfRes := float64(nObs - effRank)
	adjR2 := r2
	dfTot := float64(nObs)
	if addIntercept {
		dfTot = float64(nObs - 1)
	}
	if dfRes > 0 && dfTot > 0 && tss > 0 {
		adjR2 = 1.0 - (rss/dfRes)/(tss/dfTot)
	}

	stdErrs := make([]float64, nParams)
	tStats := make([]float64, nParams)
	pVals := make([]float64, nParams)
	dimMax := nObs
	if nParams > dimMax {
		dimMax = nParams
	}
	cutoff := 0.0
	if len(svd.S) > 0 {
		cutoff = float64(dimMax) * scicompMachEps * svd.S[0]
	}

	if dfRes > 0 {
		sigma2 := rss / dfRes
		for j := 0; j < nParams; j++ {
			var vSum float64
			for k, sig := range svd.S {
				if sig <= cutoff {
					continue
				}
				vkj := svd.Vt[k][j]
				vSum += (vkj * vkj) / (sig * sig)
			}
			se := math.Sqrt(sigma2 * vSum)
			stdErrs[j] = se
			if se > 0 {
				tVal := beta[j] / se
				tStats[j] = tVal
				surv, _ := StudentTSurvival(math.Abs(tVal), dfRes)
				pVals[j] = math.Min(1.0, 2.0*surv)
			}
		}
	}

	return &RegressionResult{
		Coefficients:    beta,
		StdErrors:       stdErrs,
		TStats:          tStats,
		PValues:         pVals,
		R2:              r2,
		AdjustedR2:      adjR2,
		ConditionNumber: svd.ConditionNumber2(),
		IllConditioned:  svd.IllConditioned,
		ResidualNorm:    resNorm,
		DegreesFreedom:  dfRes,
		EffectiveRank:   effRank,
		HasIntercept:    addIntercept,
	}, nil
}

// FitRidge fits an L2-regularized Ridge regression min ||y - X*beta||_2^2 + lambda*||beta_slope||_2^2
// via SVD (leaving the intercept unpenalized when addIntercept is true).
func FitRidge(X [][]float64, y []float64, lambda float64, addIntercept bool) (*RegressionResult, error) {
	if err := checkFiniteScalar(lambda); err != nil {
		return nil, err
	}
	if lambda < 0.0 {
		return nil, ErrDomain
	}
	if lambda == 0.0 {
		return FitOLS(X, y, addIntercept)
	}
	m, p, err := validateDenseMatrix(X)
	if err != nil {
		return nil, err
	}
	if err := validateVector(y, m); err != nil {
		return nil, err
	}

	if addIntercept {
		if p+1 > MaxMatrixDim {
			return nil, ErrDimensionExceedsMax
		}
		xMeans := make([]float64, p)
		for j := 0; j < p; j++ {
			col := make([]float64, m)
			for i := 0; i < m; i++ {
				col[i] = X[i][j]
			}
			xMeans[j], _ = Mean(col)
		}
		yMean, _ := Mean(y)

		Xc := make([][]float64, m)
		for i := 0; i < m; i++ {
			Xc[i] = make([]float64, p)
			for j := 0; j < p; j++ {
				Xc[i][j] = X[i][j] - xMeans[j]
			}
		}
		yc := make([]float64, m)
		var tss float64
		for i := 0; i < m; i++ {
			yc[i] = y[i] - yMean
			tss += yc[i] * yc[i]
		}

		svd, err := DecomposeSVD(Xc)
		if err != nil {
			return nil, err
		}
		slopes := make([]float64, p)
		effDFModel := 1.0 // intercept degree of freedom
		for k, sig := range svd.S {
			sig2 := sig * sig
			denom := sig2 + lambda
			if denom <= 0 {
				continue
			}
			effDFModel += sig2 / denom
			var uty float64
			for i := 0; i < m; i++ {
				uty += svd.U[i][k] * yc[i]
			}
			factor := (sig / denom) * uty
			for j := 0; j < p; j++ {
				slopes[j] += factor * svd.Vt[k][j]
			}
		}
		intercept := yMean
		for j := 0; j < p; j++ {
			intercept -= xMeans[j] * slopes[j]
		}
		coeffs := make([]float64, p+1)
		coeffs[0] = intercept
		copy(coeffs[1:], slopes)

		var rss float64
		for i := 0; i < m; i++ {
			pred := intercept
			for j := 0; j < p; j++ {
				pred += X[i][j] * slopes[j]
			}
			r := y[i] - pred
			rss += r * r
		}
		resNorm := math.Sqrt(rss)
		r2 := 1.0
		if tss > 0 {
			r2 = 1.0 - rss/tss
		}
		dfRes := float64(m) - effDFModel
		adjR2 := r2
		if dfRes > 0 && m > 1 && tss > 0 {
			adjR2 = 1.0 - (rss/dfRes)/(tss/float64(m-1))
		}

		stdErrs := make([]float64, p+1)
		tStats := make([]float64, p+1)
		pVals := make([]float64, p+1)
		if dfRes > 0 {
			sigma2 := rss / dfRes
			// Sandwich covariance Cov(slopes) = sigma^2 * V * diag(sig^2 / (sig^2 + lambda)^2) * V^T
			covSlopes := make([][]float64, p)
			for j := 0; j < p; j++ {
				covSlopes[j] = make([]float64, p)
			}
			for k, sig := range svd.S {
				sig2 := sig * sig
				w := sigma2 * sig2 / ((sig2 + lambda) * (sig2 + lambda))
				for j1 := 0; j1 < p; j1++ {
					for j2 := 0; j2 < p; j2++ {
						covSlopes[j1][j2] += w * svd.Vt[k][j1] * svd.Vt[k][j2]
					}
				}
			}
			var interceptVar = sigma2 / float64(m)
			for j1 := 0; j1 < p; j1++ {
				for j2 := 0; j2 < p; j2++ {
					interceptVar += xMeans[j1] * covSlopes[j1][j2] * xMeans[j2]
				}
			}
			stdErrs[0] = math.Sqrt(math.Max(0, interceptVar))
			for j := 0; j < p; j++ {
				stdErrs[j+1] = math.Sqrt(math.Max(0, covSlopes[j][j]))
			}
			for j := 0; j <= p; j++ {
				if stdErrs[j] > 0 {
					tStats[j] = coeffs[j] / stdErrs[j]
					surv, _ := StudentTSurvival(math.Abs(tStats[j]), dfRes)
					pVals[j] = math.Min(1.0, 2.0*surv)
				}
			}
		}

		cond := 1.0
		if len(svd.S) > 0 {
			sMax := svd.S[0]
			sMin := svd.S[len(svd.S)-1]
			cond = math.Sqrt((sMax*sMax + lambda) / (sMin*sMin + lambda))
		}
		return &RegressionResult{
			Coefficients:    coeffs,
			StdErrors:       stdErrs,
			TStats:          tStats,
			PValues:         pVals,
			R2:              r2,
			AdjustedR2:      adjR2,
			ConditionNumber: cond,
			IllConditioned:  cond > 1.0/IllConditionedRCondThreshold,
			ResidualNorm:    resNorm,
			DegreesFreedom:  dfRes,
			EffectiveRank:   len(svd.S),
			HasIntercept:    true,
		}, nil
	}

	// Uncentered / no-intercept Ridge regression
	svd, err := DecomposeSVD(X)
	if err != nil {
		return nil, err
	}
	coeffs := make([]float64, p)
	var effDFModel float64
	for k, sig := range svd.S {
		sig2 := sig * sig
		denom := sig2 + lambda
		effDFModel += sig2 / denom
		var uty float64
		for i := 0; i < m; i++ {
			uty += svd.U[i][k] * y[i]
		}
		factor := (sig / denom) * uty
		for j := 0; j < p; j++ {
			coeffs[j] += factor * svd.Vt[k][j]
		}
	}
	resNorm, _ := denseRelativeResidual2(X, coeffs, y)
	rss := resNorm * resNorm
	var tss float64
	for _, yi := range y {
		tss += yi * yi
	}
	r2 := 1.0
	if tss > 0 {
		r2 = 1.0 - rss/tss
	}
	dfRes := float64(m) - effDFModel
	adjR2 := r2
	if dfRes > 0 && tss > 0 {
		adjR2 = 1.0 - (rss/dfRes)/(tss/float64(m))
	}

	stdErrs := make([]float64, p)
	tStats := make([]float64, p)
	pVals := make([]float64, p)
	if dfRes > 0 {
		sigma2 := rss / dfRes
		for j := 0; j < p; j++ {
			var vSum float64
			for k, sig := range svd.S {
				sig2 := sig * sig
				vkj := svd.Vt[k][j]
				vSum += (sig2 * vkj * vkj) / ((sig2 + lambda) * (sig2 + lambda))
			}
			se := math.Sqrt(sigma2 * vSum)
			stdErrs[j] = se
			if se > 0 {
				tStats[j] = coeffs[j] / se
				surv, _ := StudentTSurvival(math.Abs(tStats[j]), dfRes)
				pVals[j] = math.Min(1.0, 2.0*surv)
			}
		}
	}
	cond := 1.0
	if len(svd.S) > 0 {
		sMax := svd.S[0]
		sMin := svd.S[len(svd.S)-1]
		cond = math.Sqrt((sMax*sMax + lambda) / (sMin*sMin + lambda))
	}

	return &RegressionResult{
		Coefficients:    coeffs,
		StdErrors:       stdErrs,
		TStats:          tStats,
		PValues:         pVals,
		R2:              r2,
		AdjustedR2:      adjR2,
		ConditionNumber: cond,
		IllConditioned:  cond > 1.0/IllConditionedRCondThreshold,
		ResidualNorm:    resNorm,
		DegreesFreedom:  dfRes,
		EffectiveRank:   len(svd.S),
		HasIntercept:    false,
	}, nil
}

// ============================================================================
// Two-Sample Hypothesis Tests (Welch t-Test & Kolmogorov-Smirnov Test)
// ============================================================================

// WelchTestResult reports Welch's unequal-variance two-sample t-test.
type WelchTestResult struct {
	Mean1          float64 `json:"mean_1"`
	Mean2          float64 `json:"mean_2"`
	MeanDiff       float64 `json:"mean_diff"`
	TStatistic     float64 `json:"t_statistic"`
	DegreesFreedom float64 `json:"degrees_freedom"`
	PValue         float64 `json:"p_value"`
	StdErrorDiff   float64 `json:"std_error_diff"`
}

// WelchTTest performs Welch's two-sided unequal-variance two-sample t-test using Satterthwaite degrees of freedom.
func WelchTTest(sample1, sample2 []float64) (*WelchTestResult, error) {
	if len(sample1) < 2 || len(sample2) < 2 {
		return nil, ErrInvalidDimensions
	}
	st1, err := SummarizeSample(sample1)
	if err != nil {
		return nil, err
	}
	st2, err := SummarizeSample(sample2)
	if err != nil {
		return nil, err
	}

	n1 := float64(st1.Count)
	n2 := float64(st2.Count)
	v1 := st1.SampleVariance / n1
	v2 := st2.SampleVariance / n2
	vSum := v1 + v2
	if vSum <= 0 {
		return nil, ErrDomain
	}
	se := math.Sqrt(vSum)
	diff := st1.Mean - st2.Mean
	tStat := diff / se
	df := (vSum * vSum) / ((v1*v1)/(n1-1.0) + (v2*v2)/(n2-1.0))
	surv, err := StudentTSurvival(math.Abs(tStat), df)
	if err != nil {
		return nil, err
	}
	return &WelchTestResult{
		Mean1:          st1.Mean,
		Mean2:          st2.Mean,
		MeanDiff:       diff,
		TStatistic:     tStat,
		DegreesFreedom: df,
		PValue:         math.Min(1.0, 2.0*surv),
		StdErrorDiff:   se,
	}, nil
}

// KSTestResult reports the two-sample Kolmogorov-Smirnov empirical distribution test.
type KSTestResult struct {
	N1         int     `json:"n1"`
	N2         int     `json:"n2"`
	DStatistic float64 `json:"d_statistic"`
	PValue     float64 `json:"p_value"`
}

// KolmogorovSmirnov2Sample computes the exact supremum distance D = sup_x |F_1(x) - F_2(x)|
// and asymptotic Kolmogorov-Stephens two-sided p-value for two empirical samples.
func KolmogorovSmirnov2Sample(sample1, sample2 []float64) (*KSTestResult, error) {
	if len(sample1) < 1 || len(sample2) < 1 {
		return nil, ErrInvalidDimensions
	}
	for i, v := range sample1 {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, fmt.Errorf("%w: sample1[%d]", ErrNonFiniteInput, i)
		}
	}
	for i, v := range sample2 {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, fmt.Errorf("%w: sample2[%d]", ErrNonFiniteInput, i)
		}
	}

	s1 := append([]float64(nil), sample1...)
	s2 := append([]float64(nil), sample2...)
	sort.Float64s(s1)
	sort.Float64s(s2)

	n1, n2 := len(s1), len(s2)
	fn1, fn2 := float64(n1), float64(n2)
	i, j := 0, 0
	dMax := 0.0
	for i < n1 && j < n2 {
		v1, v2 := s1[i], s2[j]
		x := math.Min(v1, v2)
		for i < n1 && s1[i] <= x {
			i++
		}
		for j < n2 && s2[j] <= x {
			j++
		}
		diff := math.Abs(float64(i)/fn1 - float64(j)/fn2)
		if diff > dMax {
			dMax = diff
		}
	}

	if dMax == 0.0 {
		return &KSTestResult{N1: n1, N2: n2, DStatistic: 0.0, PValue: 1.0}, nil
	}

	en := math.Sqrt((fn1 * fn2) / (fn1 + fn2))
	lam := (en + 0.12 + 0.11/en) * dMax
	lam2 := -2.0 * lam * lam
	var pSum float64
	sign := 2.0
	for k := 1; k <= 100; k++ {
		fk := float64(k)
		term := sign * math.Exp(lam2*fk*fk)
		pSum += term
		if math.Abs(term) <= 1e-16*math.Abs(pSum) {
			break
		}
		sign = -sign
	}
	if pSum > 1.0 {
		pSum = 1.0
	} else if pSum < 0.0 {
		pSum = 0.0
	}

	return &KSTestResult{
		N1:         n1,
		N2:         n2,
		DStatistic: dMax,
		PValue:     pSum,
	}, nil
}
