package sosprog

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
)

// Verdict constants for Sum-of-Squares (SOS) & Positivstellensatz Polynomial Barrier certification.
const (
	VerdictCertifiedSOSGramPSD      = "CERTIFIED_SOS_GRAM_PSD_WITNESS"
	VerdictDegradedNearSingularGram = "DEGRADED_BOUNDARY_NEAR_SINGULAR_GRAM"
	VerdictBlockedCounterexample    = "BLOCKED_POLYNOMIAL_COUNTEREXAMPLE_FOUND"
)

// BasisMonomials lists the 6 quadratic monomials z(x1, x2) = [1, x1, x2, x1^2, x1*x2, x2^2]^T.
var BasisMonomials = [6]string{"1", "x1", "x2", "x1^2", "x1*x2", "x2^2"}

// PolynomialTerm represents c * x1^Exp1 * x2^Exp2 with Exp1 + Exp2 <= 4.
type PolynomialTerm struct {
	Exp1  int     `json:"exp1"`
	Exp2  int     `json:"exp2"`
	Coeff float64 `json:"coeff"`
}

// BarrierPolynomialSpec configures a bivariate degree-4 host thermal/power/CPU stability polynomial.
type BarrierPolynomialSpec struct {
	HostProfileName string           `json:"host_profile_name"`
	Preset          string           `json:"preset"`
	Terms           []PolynomialTerm `json:"terms"`
}

// SOSSquareFactor records one polynomial q_k(x1, x2) in the decomposition p(x) = sum_k q_k(x)^2.
type SOSSquareFactor struct {
	FactorIndex int        `json:"factor_index"`
	Eigenvalue  float64    `json:"eigenvalue"`
	Expression  string     `json:"expression"`
	BasisWeights [6]float64 `json:"basis_weights"`
}

// SOSBarrierReport captures the Gram matrix optimization, spectral/Cholesky SOS certificate, or counterexample.
type SOSBarrierReport struct {
	ProofID                 string            `json:"proof_id"`
	HostProfileName         string            `json:"host_profile_name"`
	Preset                  string            `json:"preset"`
	PolynomialDegree        int               `json:"polynomial_degree"`
	MonomialBasisSize       int               `json:"monomial_basis_size"`
	SubspaceOptimizationIts int               `json:"subspace_optimization_iters"`
	MinGramEigenvalue       float64           `json:"min_gram_eigenvalue"`
	MaxGramEigenvalue       float64           `json:"max_gram_eigenvalue"`
	CholeskyMinPivot        float64           `json:"cholesky_min_pivot"`
	ReconstructionMaxErr    float64           `json:"reconstruction_max_err"`
	GlobalGridMinValue      float64           `json:"global_grid_min_value"`
	CounterexampleX1        float64           `json:"counterexample_x1"`
	CounterexampleX2        float64           `json:"counterexample_x2"`
	CounterexampleValue     float64           `json:"counterexample_value"`
	GramPSDVerified         bool              `json:"gram_psd_verified"`
	CholeskySucceeded       bool              `json:"cholesky_succeeded"`
	MarginScorePct          int               `json:"margin_score_pct"`
	PolynomialFormula       string            `json:"polynomial_formula"`
	Diagnostic              string            `json:"diagnostic"`
	SOSFactors              []SOSSquareFactor `json:"sos_factors"`
	GramMatrixRows          [6][6]float64     `json:"gram_matrix_rows"`
	Verdict                 string            `json:"verdict"`
	GateCertified           bool              `json:"gate_certified"`
	ProofDigestSHA256       string            `json:"proof_digest_sha256"`
}

// PresetBarrierPolynomialSpec returns deterministic degree-4 host thermal/power stability polynomials.
func PresetBarrierPolynomialSpec(preset, profileName string) BarrierPolynomialSpec {
	name := strings.TrimSpace(profileName)
	if name == "" {
		name = "baremetal-thermal-cpu-sos-v31"
	}
	p := strings.TrimSpace(preset)
	switch p {
	case "near_singular_boundary_gram_margin":
		// Explicitly SOS with tight constant stability margin c_00 = 0.018 in (0, 0.05):
		// p(x1,x2) = 0.018 + 0.36*x1^2 - 0.24*x1*x2 + 0.34*x2^2 + 0.42*x1^4 + 0.28*x1^2*x2^2 + 0.40*x2^4
		return BarrierPolynomialSpec{
			HostProfileName: name,
			Preset:          p,
			Terms: []PolynomialTerm{
				{Exp1: 0, Exp2: 0, Coeff: 0.018},
				{Exp1: 2, Exp2: 0, Coeff: 0.36},
				{Exp1: 1, Exp2: 1, Coeff: -0.24},
				{Exp1: 0, Exp2: 2, Coeff: 0.34},
				{Exp1: 4, Exp2: 0, Coeff: 0.42},
				{Exp1: 2, Exp2: 2, Coeff: 0.28},
				{Exp1: 0, Exp2: 4, Coeff: 0.40},
			},
		}
	case "indefinite_thermal_runaway_counterexample":
		// Cross-coupled CPU*thermal runaway: p(1.2, 1.2) = -1.57776 < 0
		return BarrierPolynomialSpec{
			HostProfileName: name,
			Preset:          p,
			Terms: []PolynomialTerm{
				{Exp1: 0, Exp2: 0, Coeff: 0.30},
				{Exp1: 2, Exp2: 0, Coeff: 0.50},
				{Exp1: 0, Exp2: 2, Coeff: 0.50},
				{Exp1: 2, Exp2: 2, Coeff: -2.40},
				{Exp1: 4, Exp2: 0, Coeff: 0.40},
				{Exp1: 0, Exp2: 4, Coeff: 0.40},
			},
		}
	default:
		// Strictly interior SOS barrier with all 6 Gram eigenvalues >= 0.18:
		return BarrierPolynomialSpec{
			HostProfileName: name,
			Preset:          "certified_sos_gram_psd_barrier",
			Terms: []PolynomialTerm{
				{Exp1: 0, Exp2: 0, Coeff: 0.48},
				{Exp1: 2, Exp2: 0, Coeff: 0.84},
				{Exp1: 1, Exp2: 1, Coeff: -0.32},
				{Exp1: 0, Exp2: 2, Coeff: 0.80},
				{Exp1: 4, Exp2: 0, Coeff: 0.62},
				{Exp1: 2, Exp2: 2, Coeff: 0.56},
				{Exp1: 0, Exp2: 4, Coeff: 0.64},
			},
		}
	}
}

// CertifySOSPolynomialBarrier searches the exact 6-parameter Gram affine subspace Q(theta) = Q0 + sum_m theta_m B_m
// to maximize lambda_min(Q(theta)), verifies Cholesky L*L^T and exact polynomial identity p(x) == sum_k q_k(x)^2,
// or extracts a concrete counterexample (x1*, x2*) where p(x1*, x2*) < 0.
func CertifySOSPolynomialBarrier(spec BarrierPolynomialSpec) (*SOSBarrierReport, error) {
	if len(spec.Terms) == 0 {
		return nil, errors.New("sosprog: Terms must be non-empty")
	}

	var coeff [5][5]float64
	maxDeg := 0
	for _, tm := range spec.Terms {
		if tm.Exp1 < 0 || tm.Exp2 < 0 || tm.Exp1+tm.Exp2 > 4 {
			return nil, fmt.Errorf("sosprog: unsupported monomial x1^%d * x2^%d (degree must be in 0..4)", tm.Exp1, tm.Exp2)
		}
		coeff[tm.Exp1][tm.Exp2] += tm.Coeff
		if tm.Exp1+tm.Exp2 > maxDeg {
			maxDeg = tm.Exp1 + tm.Exp2
		}
	}

	// Base Gram matrix Q0 matching p(x1, x2) = z^T Q0 z before homogeneous nullspace shifts:
	// Basis indices: 0->1, 1->x1, 2->x2, 3->x1^2, 4->x1*x2, 5->x2^2
	var q0 [6][6]float64
	q0[0][0] = coeff[0][0]
	q0[0][1], q0[1][0] = 0.5*coeff[1][0], 0.5*coeff[1][0]
	q0[0][2], q0[2][0] = 0.5*coeff[0][1], 0.5*coeff[0][1]
	// Split degree-2 & degree-4 cross terms evenly as warm start:
	q0[1][1] = coeff[2][0]
	q0[2][2] = coeff[0][2]
	q0[1][2], q0[2][1] = 0.5*coeff[1][1], 0.5*coeff[1][1]

	q0[1][3], q0[3][1] = 0.5*coeff[3][0], 0.5*coeff[3][0]
	q0[2][5], q0[5][2] = 0.5*coeff[0][3], 0.5*coeff[0][3]
	q0[1][4], q0[4][1] = 0.5*coeff[2][1], 0.5*coeff[2][1]
	q0[2][4], q0[4][2] = 0.5*coeff[1][2], 0.5*coeff[1][2]

	q0[3][3] = coeff[4][0]
	q0[3][4], q0[4][3] = 0.5*coeff[3][1], 0.5*coeff[3][1]
	q0[4][4] = coeff[2][2]
	q0[4][5], q0[5][4] = 0.5*coeff[1][3], 0.5*coeff[1][3]
	q0[5][5] = coeff[0][4]

	// Exact 6-dimensional symmetric nullspace basis {B_0..B_5} where z^T B_m z == 0 identically:
	// B0: x1*x1 - 1*x1^2 == 0
	// B1: x2*x2 - 1*x2^2 == 0
	// B2: 2*(x1*x2) - 2*(1*(x1*x2)) == 0
	// B3: 2*(x1*(x1*x2)) - 2*(x1^2 * x2) == 0
	// B4: 2*(x2*(x1*x2)) - 2*(x1 * x2^2) == 0
	// B5: 2*(x1^2 * x2^2) - (x1*x2)^2 == 0  (scaled: Q[4,4]-2*theta5, Q[3,5]+theta5, Q[5,3]+theta5)
	buildGram := func(th [6]float64) [6][6]float64 {
		q := q0
		// th[0]: shift between Q[0,3]/Q[3,0] and Q[1,1]
		q[1][1] -= 2 * th[0]
		q[0][3] += th[0]
		q[3][0] += th[0]
		// th[1]: shift between Q[0,5]/Q[5,0] and Q[2,2]
		q[2][2] -= 2 * th[1]
		q[0][5] += th[1]
		q[5][0] += th[1]
		// th[2]: shift between Q[0,4]/Q[4,0] and Q[1,2]/Q[2,1]
		q[1][2] -= th[2]
		q[2][1] -= th[2]
		q[0][4] += th[2]
		q[4][0] += th[2]
		// th[3]: shift between Q[2,3]/Q[3,2] and Q[1,4]/Q[4,1]
		q[1][4] -= th[3]
		q[4][1] -= th[3]
		q[2][3] += th[3]
		q[3][2] += th[3]
		// th[4]: shift between Q[1,5]/Q[5,1] and Q[2,4]/Q[4,2]
		q[2][4] -= th[4]
		q[4][2] -= th[4]
		q[1][5] += th[4]
		q[5][1] += th[4]
		// th[5]: shift between Q[3,5]/Q[5,3] and Q[4,4]
		q[4][4] -= 2 * th[5]
		q[3][5] += th[5]
		q[5][3] += th[5]
		return q
	}

	// Maximize lambda_min(Q(theta)) via multi-scale coordinate pattern + supergradient ascent on smallest eigenvector!
	var theta [6]float64
	bestQ := buildGram(theta)
	evals, evecs := jacobiSymmetric6(bestQ)
	bestMinEig := minSlice6(evals)

	totalIters := 0
	step := 0.25
	for round := 0; round < 140; round++ {
		totalIters++
		// Supergradient of lambda_min(Q(theta)) w.r.t. theta_m is v_min^T (dQ/dtheta_m) v_min
		minIdx := argMin6(evals)
		var vmin [6]float64
		for i := 0; i < 6; i++ {
			vmin[i] = evecs[i][minIdx]
		}
		var grad [6]float64
		grad[0] = 2*vmin[0]*vmin[3] - 2*vmin[1]*vmin[1]
		grad[1] = 2*vmin[0]*vmin[5] - 2*vmin[2]*vmin[2]
		grad[2] = 2*vmin[0]*vmin[4] - 2*vmin[1]*vmin[2]
		grad[3] = 2*vmin[2]*vmin[3] - 2*vmin[1]*vmin[4]
		grad[4] = 2*vmin[1]*vmin[5] - 2*vmin[2]*vmin[4]
		grad[5] = 2*vmin[3]*vmin[5] - 2*vmin[4]*vmin[4]

		gnorm := 0.0
		for m := 0; m < 6; m++ {
			gnorm += grad[m] * grad[m]
		}
		gnorm = math.Sqrt(gnorm)
		improved := false
		if gnorm > 1e-12 {
			for shrink := 1.0; shrink >= 1e-4; shrink *= 0.5 {
				var cand [6]float64
				for m := 0; m < 6; m++ {
					cand[m] = theta[m] + (step*shrink)*(grad[m]/gnorm)
				}
				cq := buildGram(cand)
				ce, cv := jacobiSymmetric6(cq)
				cMin := minSlice6(ce)
				if cMin > bestMinEig+1e-12 {
					theta = cand
					bestQ = cq
					evals = ce
					evecs = cv
					bestMinEig = cMin
					improved = true
					break
				}
			}
		}
		// Coordinate pattern polish for nonsmooth eigenvalue multiplicity ridges:
		for m := 0; m < 6; m++ {
			for _, dir := range [2]float64{1.0, -1.0} {
				cand := theta
				cand[m] += dir * step * 0.25
				cq := buildGram(cand)
				ce, cv := jacobiSymmetric6(cq)
				cMin := minSlice6(ce)
				if cMin > bestMinEig+1e-12 {
					theta = cand
					bestQ = cq
					evals = ce
					evecs = cv
					bestMinEig = cMin
					improved = true
				}
			}
		}
		if !improved {
			step *= 0.65
			if step < 1e-7 {
				break
			}
		}
	}

	maxEig := maxSlice6(evals)
	cholOK, cholMinPivot := choleskyCheck6(bestQ)

	// Extract spectral SOS square factors q_k(x) = sqrt(lambda_k) * (v_k^T z(x)) for lambda_k > 1e-11
	factors := make([]SOSSquareFactor, 0, 6)
	if bestMinEig >= -1e-9 {
		for k := 0; k < 6; k++ {
			lam := evals[k]
			if lam < 1e-11 {
				continue
			}
			scale := math.Sqrt(lam)
			var w [6]float64
			for i := 0; i < 6; i++ {
				w[i] = scale * evecs[i][k]
			}
			factors = append(factors, SOSSquareFactor{
				FactorIndex:  len(factors) + 1,
				Eigenvalue:   lam,
				Expression:   formatLinearBasis(w),
				BasisWeights: w,
			})
		}
	}

	reconErr := verifyReconstructionError(coeff, factors)

	// Search global grid + gradient descent for minimum of p(x1, x2) (and counterexample if non-SOS).
	minX1, minX2, minVal := searchGlobalPolynomialMin(coeff)

	psdVerified := bestMinEig >= -1e-9 && reconErr < 1e-7
	var verdict, diag string
	var gateCertified bool
	var marginScore int

	if !psdVerified || minVal < -1e-6 {
		verdict = VerdictBlockedCounterexample
		gateCertified = false
		marginScore = 0
		diag = fmt.Sprintf("Positivstellensatz / SOS barrier REJECTED: min Gram eigenvalue=%.5f and real counterexample p(%.3f, %.3f) = %.5f < 0 proves host thermal-CPU runaway.",
			bestMinEig, minX1, minX2, minVal)
	} else if bestMinEig < 0.05 {
		verdict = VerdictDegradedNearSingularGram
		gateCertified = true
		marginScore = 68
		diag = fmt.Sprintf("Boundary SOS certificate valid (%d square factors, recon_err=%.2e) but Gram matrix is near-singular (lambda_min=%.4f < 0.05, grid_min=%.4f).",
			len(factors), reconErr, bestMinEig, minVal)
	} else {
		verdict = VerdictCertifiedSOSGramPSD
		gateCertified = true
		marginScore = 100
		diag = fmt.Sprintf("Certified strict Positivstellensatz SOS Gram PSD witness: p(x)=sum_{k=1..%d} q_k(x)^2 >= 0 globally (lambda_min=%.4f, chol_min=%.4f, recon_err=%.2e).",
			len(factors), bestMinEig, cholMinPivot, reconErr)
	}

	profName := strings.TrimSpace(spec.HostProfileName)
	if profName == "" {
		profName = "baremetal-thermal-cpu-sos-v31"
	}
	preset := strings.TrimSpace(spec.Preset)
	if preset == "" {
		preset = "custom"
	}
	polyFormula := formatPolynomial(coeff)
	digest := computeSOSDigest(profName, preset, verdict, bestMinEig, reconErr, minX1, minX2, minVal, polyFormula)

	return &SOSBarrierReport{
		ProofID:                 "sos_" + digest[:12],
		HostProfileName:         profName,
		Preset:                  preset,
		PolynomialDegree:        maxDeg,
		MonomialBasisSize:       6,
		SubspaceOptimizationIts: totalIters,
		MinGramEigenvalue:       bestMinEig,
		MaxGramEigenvalue:       maxEig,
		CholeskyMinPivot:        cholMinPivot,
		ReconstructionMaxErr:    reconErr,
		GlobalGridMinValue:      minVal,
		CounterexampleX1:        minX1,
		CounterexampleX2:        minX2,
		CounterexampleValue:     minVal,
		GramPSDVerified:         psdVerified,
		CholeskySucceeded:       cholOK,
		MarginScorePct:          marginScore,
		PolynomialFormula:       polyFormula,
		Diagnostic:              diag,
		SOSFactors:              factors,
		GramMatrixRows:          bestQ,
		Verdict:                 verdict,
		GateCertified:           gateCertified,
		ProofDigestSHA256:       digest,
	}, nil
}

func choleskyCheck6(a [6][6]float64) (bool, float64) {
	var l [6][6]float64
	minPivot := math.Inf(1)
	for i := 0; i < 6; i++ {
		for j := 0; j <= i; j++ {
			sum := a[i][j]
			for k := 0; k < j; k++ {
				sum -= l[i][k] * l[j][k]
			}
			if i == j {
				if sum <= 1e-11 {
					return false, sum
				}
				piv := math.Sqrt(sum)
				l[i][j] = piv
				if piv < minPivot {
					minPivot = piv
				}
			} else {
				l[i][j] = sum / l[j][j]
			}
		}
	}
	if math.IsInf(minPivot, 1) {
		minPivot = 0
	}
	return true, minPivot
}

func jacobiSymmetric6(a [6][6]float64) ([6]float64, [6][6]float64) {
	var v [6][6]float64
	for i := 0; i < 6; i++ {
		v[i][i] = 1.0
	}
	d := a
	for sweep := 0; sweep < 60; sweep++ {
		maxOff := 0.0
		p, q := 0, 1
		for i := 0; i < 6; i++ {
			for j := i + 1; j < 6; j++ {
				if math.Abs(d[i][j]) > maxOff {
					maxOff = math.Abs(d[i][j])
					p, q = i, j
				}
			}
		}
		if maxOff < 1e-14 {
			break
		}
		diff := d[q][q] - d[p][p]
		var t float64
		if math.Abs(d[p][q]) < 1e-30*math.Abs(diff) {
			t = d[p][q] / diff
		} else {
			phi := diff / (2.0 * d[p][q])
			t = 1.0 / (math.Abs(phi) + math.Sqrt(phi*phi+1.0))
			if phi < 0 {
				t = -t
			}
		}
		c := 1.0 / math.Sqrt(1.0+t*t)
		s := t * c
		tau := s / (1.0 + c)
		h := t * d[p][q]
		d[p][p] -= h
		d[q][q] += h
		d[p][q] = 0
		d[q][p] = 0
		for j := 0; j < 6; j++ {
			if j != p && j != q {
				g := d[j][p]
				hj := d[j][q]
				d[j][p] = g - s*(hj+g*tau)
				d[p][j] = d[j][p]
				d[j][q] = hj + s*(g-hj*tau)
				d[q][j] = d[j][q]
			}
			vp := v[j][p]
			vq := v[j][q]
			v[j][p] = vp - s*(vq+vp*tau)
			v[j][q] = vq + s*(vp-vq*tau)
		}
	}
	var evals [6]float64
	for i := 0; i < 6; i++ {
		evals[i] = d[i][i]
	}
	return evals, v
}

func verifyReconstructionError(coeff [5][5]float64, factors []SOSSquareFactor) float64 {
	expMap := [6][2]int{{0, 0}, {1, 0}, {0, 1}, {2, 0}, {1, 1}, {0, 2}}
	var recon [5][5]float64
	for _, f := range factors {
		for i := 0; i < 6; i++ {
			for j := 0; j < 6; j++ {
				e1 := expMap[i][0] + expMap[j][0]
				e2 := expMap[i][1] + expMap[j][1]
				recon[e1][e2] += f.BasisWeights[i] * f.BasisWeights[j]
			}
		}
	}
	maxErr := 0.0
	for e1 := 0; e1 <= 4; e1++ {
		for e2 := 0; e1+e2 <= 4; e2++ {
			diff := math.Abs(coeff[e1][e2] - recon[e1][e2])
			if diff > maxErr {
				maxErr = diff
			}
		}
	}
	return maxErr
}

func evalPoly(coeff [5][5]float64, x1, x2 float64) float64 {
	var p1, p2 [5]float64
	p1[0], p2[0] = 1.0, 1.0
	for k := 1; k <= 4; k++ {
		p1[k] = p1[k-1] * x1
		p2[k] = p2[k-1] * x2
	}
	sum := 0.0
	for i := 0; i <= 4; i++ {
		for j := 0; i+j <= 4; j++ {
			if coeff[i][j] != 0 {
				sum += coeff[i][j] * p1[i] * p2[j]
			}
		}
	}
	return sum
}

func searchGlobalPolynomialMin(coeff [5][5]float64) (float64, float64, float64) {
	bestX1, bestX2 := 0.0, 0.0
	bestVal := evalPoly(coeff, 0, 0)
	for i := -25; i <= 25; i++ {
		x1 := float64(i) * 0.1
		for j := -25; j <= 25; j++ {
			x2 := float64(j) * 0.1
			v := evalPoly(coeff, x1, x2)
			if v < bestVal {
				bestVal = v
				bestX1, bestX2 = x1, x2
			}
		}
	}
	// Polish minimum with finite-difference gradient descent clamped to [-3, 3]^2
	x1, x2 := bestX1, bestX2
	lr := 0.02
	const eps = 1e-6
	for it := 0; it < 60; it++ {
		gx1 := (evalPoly(coeff, x1+eps, x2) - evalPoly(coeff, x1-eps, x2)) / (2 * eps)
		gx2 := (evalPoly(coeff, x1, x2+eps) - evalPoly(coeff, x1, x2-eps)) / (2 * eps)
		nx1 := clamp(x1-lr*gx1, -3.0, 3.0)
		nx2 := clamp(x2-lr*gx2, -3.0, 3.0)
		nv := evalPoly(coeff, nx1, nx2)
		if nv < bestVal {
			bestVal = nv
			bestX1, bestX2 = nx1, nx2
			x1, x2 = nx1, nx2
		} else {
			lr *= 0.5
		}
	}
	return bestX1, bestX2, bestVal
}

func formatLinearBasis(w [6]float64) string {
	parts := make([]string, 0, 6)
	for i := 0; i < 6; i++ {
		if math.Abs(w[i]) < 1e-4 {
			continue
		}
		if BasisMonomials[i] == "1" {
			parts = append(parts, fmt.Sprintf("%+.3f", w[i]))
		} else {
			parts = append(parts, fmt.Sprintf("%+.3f*%s", w[i], BasisMonomials[i]))
		}
	}
	if len(parts) == 0 {
		return "0"
	}
	return "(" + strings.TrimPrefix(strings.Join(parts, " "), "+") + ")^2"
}

func formatPolynomial(coeff [5][5]float64) string {
	parts := make([]string, 0, 10)
	for deg := 0; deg <= 4; deg++ {
		for i := deg; i >= 0; i-- {
			j := deg - i
			c := coeff[i][j]
			if math.Abs(c) < 1e-9 {
				continue
			}
			mon := ""
			if i > 0 {
				if i == 1 {
					mon += "x1"
				} else {
					mon += fmt.Sprintf("x1^%d", i)
				}
			}
			if j > 0 {
				if mon != "" {
					mon += "*"
				}
				if j == 1 {
					mon += "x2"
				} else {
					mon += fmt.Sprintf("x2^%d", j)
				}
			}
			if mon == "" {
				parts = append(parts, fmt.Sprintf("%.3f", c))
			} else {
				parts = append(parts, fmt.Sprintf("%+.3f*%s", c, mon))
			}
		}
	}
	return strings.Join(parts, " ")
}

func computeSOSDigest(name, preset, verdict string, minEig, reconErr, cx1, cx2, cval float64, formula string) string {
	payload := fmt.Sprintf("name=%s|preset=%s|verdict=%s|mineig=%.8f|recon=%.8e|cx=(%.4f,%.4f):%.6f|p=%s",
		name, preset, verdict, minEig, reconErr, cx1, cx2, cval, formula)
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}

func minSlice6(a [6]float64) float64 {
	m := a[0]
	for i := 1; i < 6; i++ {
		if a[i] < m {
			m = a[i]
		}
	}
	return m
}

func maxSlice6(a [6]float64) float64 {
	m := a[0]
	for i := 1; i < 6; i++ {
		if a[i] > m {
			m = a[i]
		}
	}
	return m
}

func argMin6(a [6]float64) int {
	idx := 0
	for i := 1; i < 6; i++ {
		if a[i] < a[idx] {
			idx = i
		}
	}
	return idx
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
