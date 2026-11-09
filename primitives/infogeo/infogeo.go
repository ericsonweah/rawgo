package infogeo

import (
	"errors"
	"math"
)

// GaussianManifoldPoint represents a univariate normal distribution N(mu, sigma^2) with sigma > 0.
type GaussianManifoldPoint struct {
	Mu    float64 `json:"mu"`
	Sigma float64 `json:"sigma"`
}

// FisherMatrixGaussian returns the 2x2 Fisher Information Matrix diag(1/sigma^2, 2/sigma^2) at (mu, sigma).
func FisherMatrixGaussian(p GaussianManifoldPoint) ([2][2]float64, error) {
	if p.Sigma <= 0 {
		return [2][2]float64{}, errors.New("infogeo: sigma must be positive")
	}
	invVar := 1.0 / (p.Sigma * p.Sigma)
	return [2][2]float64{
		{invVar, 0},
		{0, 2.0 * invVar},
	}, nil
}

// FisherRaoDistanceGaussian computes the exact hyperbolic Poincaré upper-half-plane Fisher-Rao geodesic distance
// between N(mu1, sigma1^2) and N(mu2, sigma2^2).
func FisherRaoDistanceGaussian(p, q GaussianManifoldPoint) (float64, error) {
	if p.Sigma <= 0 || q.Sigma <= 0 {
		return 0, errors.New("infogeo: sigma must be positive")
	}
	dMu := p.Mu - q.Mu
	dSigma := p.Sigma - q.Sigma
	arg := 1.0 + (dMu*dMu+2.0*dSigma*dSigma)/(4.0*p.Sigma*q.Sigma)
	if arg < 1.0 {
		arg = 1.0
	}
	return math.Sqrt2 * math.Acosh(arg), nil
}

// NaturalGradientStepGaussian performs one Amari Natural Gradient step on (mu, sigma):
// theta_{t+1} = theta_t - lr * (F(theta_t) + damping*I)^{-1} grad(theta_t).
func NaturalGradientStepGaussian(p GaussianManifoldPoint, gradMu, gradSigma, lr, damping float64) (GaussianManifoldPoint, [2]float64, error) {
	fim, err := FisherMatrixGaussian(p)
	if err != nil {
		return GaussianManifoldPoint{}, [2]float64{}, err
	}
	if damping < 0 {
		damping = 0
	}
	natMu := gradMu / (fim[0][0] + damping)
	natSigma := gradSigma / (fim[1][1] + damping)
	nextSigma := p.Sigma - lr*natSigma
	if nextSigma < 1e-6 {
		nextSigma = 1e-6
	}
	return GaussianManifoldPoint{
		Mu:    p.Mu - lr*natMu,
		Sigma: nextSigma,
	}, [2]float64{natMu, natSigma}, nil
}

func validateSimplex(p []float64) error {
	if len(p) < 2 {
		return errors.New("infogeo: simplex distribution must have at least 2 categories")
	}
	var sum float64
	for _, v := range p {
		if v < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
			return errors.New("infogeo: simplex probabilities must be non-negative and finite")
		}
		sum += v
	}
	if math.Abs(sum-1.0) > 1e-5 {
		return errors.New("infogeo: simplex probabilities must sum to 1")
	}
	return nil
}

// FisherRaoDistanceSimplex computes the exact Fisher-Rao (Bhattacharyya angle) geodesic arc length
// d_FR(p, q) = 2 * arccos( sum_i sqrt(p_i * q_i) ) on the categorical simplex Delta^{K-1}.
func FisherRaoDistanceSimplex(p, q []float64) (float64, error) {
	if len(p) != len(q) {
		return 0, errors.New("infogeo: simplex dimension mismatch")
	}
	if err := validateSimplex(p); err != nil {
		return 0, err
	}
	if err := validateSimplex(q); err != nil {
		return 0, err
	}
	var bc float64
	for i := range p {
		bc += math.Sqrt(p[i] * q[i])
	}
	if bc > 1.0 {
		bc = 1.0
	} else if bc < -1.0 {
		bc = -1.0
	}
	return 2.0 * math.Acos(bc), nil
}

// GeodesicInterpolateSimplex computes the Riemannian Fisher-Rao (spherical Hellinger alpha=0) geodesic
// midpoint/interpolation at t in [0, 1] between categorical distributions p and q.
func GeodesicInterpolateSimplex(p, q []float64, t float64) ([]float64, error) {
	if len(p) != len(q) {
		return nil, errors.New("infogeo: simplex dimension mismatch")
	}
	if err := validateSimplex(p); err != nil {
		return nil, err
	}
	if err := validateSimplex(q); err != nil {
		return nil, err
	}
	u := make([]float64, len(p))
	v := make([]float64, len(q))
	var dot float64
	for i := range p {
		u[i] = math.Sqrt(p[i])
		v[i] = math.Sqrt(q[i])
		dot += u[i] * v[i]
	}
	if dot > 1.0 {
		dot = 1.0
	}
	omega := math.Acos(dot)
	out := make([]float64, len(p))
	var sum float64
	if omega < 1e-9 {
		for i := range p {
			w := (1.0-t)*u[i] + t*v[i]
			out[i] = w * w
			sum += out[i]
		}
	} else {
		sinOmega := math.Sin(omega)
		w0 := math.Sin((1.0-t)*omega) / sinOmega
		w1 := math.Sin(t*omega) / sinOmega
		for i := range p {
			s := w0*u[i] + w1*v[i]
			out[i] = s * s
			sum += out[i]
		}
	}
	if sum > 0 {
		for i := range out {
			out[i] /= sum
		}
	}
	return out, nil
}

// AlphaDivergence computes Amari's alpha-divergence D^{(alpha)}(p || q).
// Special cases: alpha -> 1 yields KL(p || q); alpha -> -1 yields KL(q || p); alpha = 0 yields 4*(1 - sum sqrt(p_i q_i)).
func AlphaDivergence(p, q []float64, alpha float64) (float64, error) {
	if len(p) != len(q) {
		return 0, errors.New("infogeo: simplex dimension mismatch")
	}
	if err := validateSimplex(p); err != nil {
		return 0, err
	}
	if err := validateSimplex(q); err != nil {
		return 0, err
	}
	const eps = 1e-12
	if math.Abs(alpha-1.0) < 1e-7 {
		// KL(p || q)
		var kl float64
		for i := range p {
			if p[i] > eps {
				kl += p[i] * math.Log(p[i]/math.Max(q[i], eps))
			}
		}
		return kl, nil
	}
	if math.Abs(alpha+1.0) < 1e-7 {
		// KL(q || p)
		var kl float64
		for i := range q {
			if q[i] > eps {
				kl += q[i] * math.Log(q[i]/math.Max(p[i], eps))
			}
		}
		return kl, nil
	}
	var integral float64
	e := (1.0 - alpha) / 2.0
	for i := range p {
		pi := math.Max(p[i], eps)
		qi := math.Max(q[i], eps)
		integral += math.Pow(pi, e) * math.Pow(qi, 1.0-e)
	}
	return (4.0 / (1.0 - alpha*alpha)) * (1.0 - integral), nil
}

// NaturalGradientStepSimplex applies the inverse Fisher metric G^{-1}_{ij}(p) = p_i * delta_{ij} - p_i * p_j
// on the tangent space of the probability simplex (theshahshahani / replicator natural gradient) and projects back to Delta^{K-1}.
func NaturalGradientStepSimplex(p, grad []float64, lr float64) ([]float64, []float64, error) {
	if len(p) != len(grad) {
		return nil, nil, errors.New("infogeo: gradient dimension mismatch")
	}
	if err := validateSimplex(p); err != nil {
		return nil, nil, err
	}
	var expectedGrad float64
	for i := range p {
		expectedGrad += p[i] * grad[i]
	}
	natGrad := make([]float64, len(p))
	next := make([]float64, len(p))
	var sum float64
	for i := range p {
		// (G^{-1} g)_i = p_i * (g_i - <p, g>)
		natGrad[i] = p[i] * (grad[i] - expectedGrad)
		// Mirror/Exponentiated natural step p_i * exp(-lr * (g_i - <p, g>)) preserves positivity on the manifold
		next[i] = p[i] * math.Exp(-lr*(grad[i]-expectedGrad))
		sum += next[i]
	}
	for i := range next {
		next[i] /= sum
	}
	return next, natGrad, nil
}
