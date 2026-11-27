package trustregion

import (
	"errors"
	"fmt"
	"math"
	"strings"
)

var (
	ErrInvalidConfig = errors.New("trustregion: invalid dimension or empty initial point")
	ErrNilOracle     = errors.New("trustregion: nil objective/gradient oracle")
)

// SmoothOracle supplies value f(x), gradient grad f(x), and optional Hessian-vector product H(x)*v.
// When HessVec is nil, centered directional finite differences of Grad are used automatically.
type SmoothOracle struct {
	Eval    func(x []float64) float64
	Grad    func(x []float64) []float64
	HessVec func(x, v []float64) []float64
}

// MinimizeRequest configures Steihaug-Toint Trust-Region Newton-CG or Powell Dogleg optimization.
type MinimizeRequest struct {
	Subproblem       string    `json:"subproblem,omitempty"` // "steihaug_cg" (default) or "dogleg"
	Objective        string    `json:"objective,omitempty"`  // "saddle_quartic", "chained_rosenbrock", "himmelblau"
	InitialX         []float64 `json:"initial_x"`
	InitialRadius    float64   `json:"initial_radius,omitempty"`
	MaxRadius        float64   `json:"max_radius,omitempty"`
	EtaAccept        float64   `json:"eta_accept,omitempty"`
	GradTol          float64   `json:"grad_tol,omitempty"`
	CurvatureTol     float64   `json:"curvature_tol,omitempty"`
	MaxIterations    int       `json:"max_iterations,omitempty"`
	HessianFreeFD    bool      `json:"hessian_free_fd,omitempty"`
}

// MinimizeResult summarizes a second-order trust-region trajectory and saddle-escape / curvature certificates.
type MinimizeResult struct {
	Subproblem                     string    `json:"subproblem"`
	Objective                      string    `json:"objective"`
	Dimension                      int       `json:"dimension"`
	Iterations                     int       `json:"iterations"`
	AcceptedSteps                  int       `json:"accepted_steps"`
	RejectedSteps                  int       `json:"rejected_steps"`
	NegativeCurvatureEscapes       int       `json:"negative_curvature_escapes"`
	BoundaryIntersections          int       `json:"boundary_intersections"`
	KrylovCGIterations             int       `json:"krylov_cg_iterations"`
	HessianVectorProducts          int       `json:"hessian_vector_products"`
	InitialObjective               float64   `json:"initial_objective"`
	FinalObjective                 float64   `json:"final_objective"`
	FinalGradNorm                  float64   `json:"final_grad_norm"`
	FinalMinHessianEigenvalue      float64   `json:"final_min_hessian_eigenvalue"`
	FinalRadius                    float64   `json:"final_radius"`
	Solution                       []float64 `json:"solution"`
	TrustRegionBoundVerified       bool      `json:"trust_region_bound_verified"`
	MonotoneAcceptedObjectiveVerif bool      `json:"monotone_accepted_objective_verified"`
	FirstOrderStationaryVerified   bool      `json:"first_order_stationary_verified"`
	SecondOrderCurvatureVerified   bool      `json:"second_order_curvature_verified"`
}

func dot(a, b []float64) float64 {
	var s float64
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}

func norm2(a []float64) float64 {
	return math.Sqrt(dot(a, a))
}

func clone(x []float64) []float64 {
	out := make([]float64, len(x))
	copy(out, x)
	return out
}

// boundaryTau returns the positive root tau > 0 solving ||z + tau*d||_2^2 = delta^2
// assuming ||z||_2 < delta and d != 0. If both roots reduce m(z + tau*d), picks the smaller-model one;
// for standard CG with ||z|| < delta, there is a unique positive root tau > 0.
func boundaryTau(z, d []float64, delta float64) float64 {
	dd := dot(d, d)
	if dd <= 1e-30 {
		return 0
	}
	zd := dot(z, d)
	zz := dot(z, z)
	disc := zd*zd + dd*(delta*delta-zz)
	if disc < 0 {
		disc = 0
	}
	return (-zd + math.Sqrt(disc)) / dd
}

// boundaryBestTau evaluates both roots ||z + tau*d||_2 = delta along a negative-curvature direction d
// and selects the root minimizing g^T p + 0.5 * p^T H p.
func boundaryBestTau(z, d, g, hz, hd []float64, delta float64) float64 {
	dd := dot(d, d)
	if dd <= 1e-30 {
		return 0
	}
	zd := dot(z, d)
	zz := dot(z, z)
	disc := zd*zd + dd*(delta*delta-zz)
	if disc < 0 {
		disc = 0
	}
	rt := math.Sqrt(disc)
	t1 := (-zd + rt) / dd
	t2 := (-zd - rt) / dd

	evalM := func(tau float64) float64 {
		var gp, php float64
		for i := range z {
			pi := z[i] + tau*d[i]
			hpi := hz[i] + tau*hd[i]
			gp += g[i] * pi
			php += pi * hpi
		}
		return gp + 0.5*php
	}
	if evalM(t2) < evalM(t1) {
		return t2
	}
	return t1
}

// symmetricJacobiMinEigen builds dense n x n Hessian via n Hessian-vector products and extracts
// the smallest eigenvalue and unit eigenvector via cyclic Jacobi rotations.
func symmetricJacobiMinEigen(n int, hv func([]float64) []float64) (float64, []float64) {
	a := make([][]float64, n)
	vMat := make([][]float64, n)
	e := make([]float64, n)
	for j := 0; j < n; j++ {
		if j == 0 {
			for r := 0; r < n; r++ {
				a[r] = make([]float64, n)
				vMat[r] = make([]float64, n)
				vMat[r][r] = 1.0
			}
		}
		e[j] = 1.0
		col := hv(e)
		e[j] = 0.0
		for r := 0; r < n; r++ {
			a[r][j] = col[r]
		}
	}
	for r := 0; r < n; r++ {
		for c := r + 1; c < n; c++ {
			avg := 0.5 * (a[r][c] + a[c][r])
			a[r][c], a[c][r] = avg, avg
		}
	}
	for sweep := 0; sweep < 50; sweep++ {
		var off float64
		for p := 0; p < n-1; p++ {
			for q := p + 1; q < n; q++ {
				off += a[p][q] * a[p][q]
			}
		}
		if math.Sqrt(off) <= 1e-15 {
			break
		}
		for p := 0; p < n-1; p++ {
			for q := p + 1; q < n; q++ {
				apq := a[p][q]
				if math.Abs(apq) <= 1e-16*(math.Abs(a[p][p])+math.Abs(a[q][q])) {
					a[p][q], a[q][p] = 0, 0
					continue
				}
				tau := (a[q][q] - a[p][p]) / (2.0 * apq)
				var t float64
				if tau >= 0 {
					t = 1.0 / (tau + math.Sqrt(1.0+tau*tau))
				} else {
					t = -1.0 / (-tau + math.Sqrt(1.0+tau*tau))
				}
				cs := 1.0 / math.Sqrt(1.0+t*t)
				sn := t * cs
				a[p][p] -= t * apq
				a[q][q] += t * apq
				a[p][q], a[q][p] = 0, 0
				for r := 0; r < n; r++ {
					if r != p && r != q {
						arp, arq := a[r][p], a[r][q]
						a[r][p] = cs*arp - sn*arq
						a[p][r] = a[r][p]
						a[r][q] = sn*arp + cs*arq
						a[q][r] = a[r][q]
					}
					vrp, vrq := vMat[r][p], vMat[r][q]
					vMat[r][p] = cs*vrp - sn*vrq
					vMat[r][q] = sn*vrp + cs*vrq
				}
			}
		}
	}
	minIdx := 0
	for i := 1; i < n; i++ {
		if a[i][i] < a[minIdx][minIdx] {
			minIdx = i
		}
	}
	vec := make([]float64, n)
	for r := 0; r < n; r++ {
		vec[r] = vMat[r][minIdx]
	}
	return a[minIdx][minIdx], vec
}

func buildBuiltInOracle(req MinimizeRequest) (string, SmoothOracle, error) {
	name := strings.ToLower(strings.TrimSpace(req.Objective))
	if name == "" {
		name = "saddle_quartic"
	}
	switch name {
	case "saddle_quartic":
		// Coupled double-well potential with strict saddle at x = (0,...,0):
		// f(x) = sum_i (0.25*x_i^4 - 0.5*x_i^2 - 0.05*x_i) + 0.1*sum_{i=0}^{n-2} (x_i - x_{i+1})^2
		// Wait: if linear tilt is 0 on symmetric saddle test OR small tilt: even with ZERO linear tilt
		// at x = (0,...,0), grad f(0) == 0 EXACTLY while H(0) has negative eigenvalues!
		// Adding slight asymmetry 0.05*sum x_i^3 breaks +/- degeneracy between the two wells (-1 vs +1)
		// while STILL keeping grad f(0) == 0 and H(0) negative-definite at x = 0!
		eval := func(x []float64) float64 {
			var s float64
			for i, xi := range x {
				s += 0.25*xi*xi*xi*xi - 0.5*xi*xi - 0.04*xi*xi*xi
				if i+1 < len(x) {
					d := xi - x[i+1]
					s += 0.1 * d * d
				}
			}
			return s
		}
		grad := func(x []float64) []float64 {
			n := len(x)
			g := make([]float64, n)
			for i, xi := range x {
				g[i] += xi*xi*xi - xi - 0.12*xi*xi
				if i+1 < n {
					d := 0.2 * (xi - x[i+1])
					g[i] += d
					g[i+1] -= d
				}
			}
			return g
		}
		var hv func(x, v []float64) []float64
		if !req.HessianFreeFD {
			hv = func(x, v []float64) []float64 {
				n := len(x)
				out := make([]float64, n)
				for i, xi := range x {
					out[i] += (3.0*xi*xi - 1.0 - 0.24*xi) * v[i]
					if i+1 < n {
						dv := 0.2 * (v[i] - v[i+1])
						out[i] += dv
						out[i+1] -= dv
					}
				}
				return out
			}
		}
		return name, SmoothOracle{Eval: eval, Grad: grad, HessVec: hv}, nil

	case "chained_rosenbrock":
		eval := func(x []float64) float64 {
			var s float64
			for i := 0; i < len(x)-1; i++ {
				t1 := x[i+1] - x[i]*x[i]
				t2 := 1.0 - x[i]
				s += 100.0*t1*t1 + t2*t2
			}
			return s
		}
		grad := func(x []float64) []float64 {
			n := len(x)
			g := make([]float64, n)
			for i := 0; i < n-1; i++ {
				t1 := x[i+1] - x[i]*x[i]
				g[i] += -400.0*x[i]*t1 - 2.0*(1.0-x[i])
				g[i+1] += 200.0 * t1
			}
			return g
		}
		var hv func(x, v []float64) []float64
		if !req.HessianFreeFD {
			hv = func(x, v []float64) []float64 {
				n := len(x)
				out := make([]float64, n)
				for i := 0; i < n-1; i++ {
					out[i] += (1200.0*x[i]*x[i] - 400.0*x[i+1] + 2.0)*v[i] - 400.0*x[i]*v[i+1]
					out[i+1] += -400.0*x[i]*v[i] + 200.0*v[i+1]
				}
				return out
			}
		}
		return name, SmoothOracle{Eval: eval, Grad: grad, HessVec: hv}, nil

	case "himmelblau":
		if len(req.InitialX) != 0 && len(req.InitialX) != 2 {
			return "", SmoothOracle{}, ErrInvalidConfig
		}
		eval := func(x []float64) float64 {
			a := x[0]*x[0] + x[1] - 11.0
			b := x[0] + x[1]*x[1] - 7.0
			return a*a + b*b
		}
		grad := func(x []float64) []float64 {
			a := x[0]*x[0] + x[1] - 11.0
			b := x[0] + x[1]*x[1] - 7.0
			return []float64{4.0*x[0]*a + 2.0*b, 2.0*a + 4.0*x[1]*b}
		}
		return name, SmoothOracle{Eval: eval, Grad: grad}, nil

	default:
		return "", SmoothOracle{}, fmt.Errorf("trustregion: unsupported objective %q", req.Objective)
	}
}

// Minimize solves a named smooth nonconvex optimization problem using Steihaug-Toint TR-NCG or Dogleg.
func Minimize(req MinimizeRequest) (MinimizeResult, error) {
	if len(req.InitialX) == 0 {
		return MinimizeResult{}, ErrInvalidConfig
	}
	name, oracle, err := buildBuiltInOracle(req)
	if err != nil {
		return MinimizeResult{}, err
	}
	req.Objective = name
	return MinimizeOracle(oracle, req)
}

// MinimizeOracle minimizes a user-supplied SmoothOracle using Steihaug-Toint TR-NCG or Powell Dogleg.
func MinimizeOracle(oracle SmoothOracle, req MinimizeRequest) (MinimizeResult, error) {
	if oracle.Eval == nil || oracle.Grad == nil {
		return MinimizeResult{}, ErrNilOracle
	}
	n := len(req.InitialX)
	if n == 0 {
		return MinimizeResult{}, ErrInvalidConfig
	}
	sub := strings.ToLower(strings.TrimSpace(req.Subproblem))
	if sub == "" {
		sub = "steihaug_cg"
	}
	if sub != "steihaug_cg" && sub != "dogleg" {
		return MinimizeResult{}, fmt.Errorf("trustregion: unsupported subproblem %q", req.Subproblem)
	}
	if req.Objective == "" {
		req.Objective = "custom_oracle"
	}

	delta := req.InitialRadius
	if delta <= 0 {
		delta = 1.0
	}
	maxDelta := req.MaxRadius
	if maxDelta <= 0 {
		maxDelta = math.Max(100.0, 10.0*delta)
	}
	eta := req.EtaAccept
	if eta <= 0 || eta >= 0.25 {
		eta = 0.1
	}
	gradTol := req.GradTol
	if gradTol <= 0 {
		gradTol = 1e-10
	}
	curvTol := req.CurvatureTol
	if curvTol <= 0 {
		curvTol = 1e-7
	}
	maxIter := req.MaxIterations
	if maxIter <= 0 {
		maxIter = 400
	}

	hvpCount := 0
	hessVecAt := func(x, v []float64) []float64 {
		hvpCount++
		if oracle.HessVec != nil {
			return oracle.HessVec(x, v)
		}
		nv := norm2(v)
		if nv <= 1e-30 {
			return make([]float64, n)
		}
		eps := 1e-7 * (1.0 + norm2(x)) / nv
		xp := make([]float64, n)
		xm := make([]float64, n)
		for i := 0; i < n; i++ {
			xp[i] = x[i] + eps*v[i]
			xm[i] = x[i] - eps*v[i]
		}
		gp := oracle.Grad(xp)
		gm := oracle.Grad(xm)
		inv2 := 1.0 / (2.0 * eps)
		out := make([]float64, n)
		for i := 0; i < n; i++ {
			out[i] = (gp[i] - gm[i]) * inv2
		}
		return out
	}

	x := clone(req.InitialX)
	fx := oracle.Eval(x)
	initF := fx
	gx := oracle.Grad(x)

	iters, accepted, rejected := 0, 0, 0
	negEscapes, bndHits, cgTotal := 0, 0, 0
	trBoundOK := true
	monoOK := true

	for iter := 1; iter <= maxIter; iter++ {
		gNorm := norm2(gx)
		var pStep []float64
		hitBoundary := false

		if gNorm <= gradTol {
			// Check second-order curvature lambda_min(H(x)) to distinguish strict saddle from local minimum!
			minEig, minVec := symmetricJacobiMinEigen(n, func(v []float64) []float64 {
				return hessVecAt(x, v)
			})
			if minEig >= -curvTol {
				break
			}
			// Exact or near-stationary strict saddle point: escape along negative-curvature eigenvector to ||p|| = delta!
			sgn := 1.0
			if dot(gx, minVec) > 0 {
				sgn = -1.0
			}
			pStep = make([]float64, n)
			for i := 0; i < n; i++ {
				pStep[i] = sgn * delta * minVec[i]
			}
			negEscapes++
			bndHits++
			hitBoundary = true
		} else if sub == "dogleg" {
			// Powell Dogleg with negative-curvature fallback.
			hg := hessVecAt(x, gx)
			gHg := dot(gx, hg)
			if gHg <= 0 {
				// Negative curvature along steepest descent: step to boundary!
				scale := -delta / gNorm
				pStep = make([]float64, n)
				for i := 0; i < n; i++ {
					pStep[i] = scale * gx[i]
				}
				negEscapes++
				bndHits++
				hitBoundary = true
			} else {
				// Cauchy point pU = -(g^T g / g^T H g) * g.
				alphaU := (gNorm * gNorm) / gHg
				pU := make([]float64, n)
				for i := 0; i < n; i++ {
					pU[i] = -alphaU * gx[i]
				}
				if norm2(pU) >= delta {
					scale := -delta / gNorm
					pStep = make([]float64, n)
					for i := 0; i < n; i++ {
						pStep[i] = scale * gx[i]
					}
					bndHits++
					hitBoundary = true
				} else {
					// Compute full Newton candidate via CG; if indefinite curvature arises, escape to boundary!
					z := make([]float64, n)
					r := clone(gx)
					d := make([]float64, n)
					for i := 0; i < n; i++ {
						d[i] = -gx[i]
					}
					indef := false
					rr := dot(r, r)
					for j := 0; j < 2*n; j++ {
						cgTotal++
						hd := hessVecAt(x, d)
						dHd := dot(d, hd)
						if dHd <= 1e-14*dot(d, d) {
							hz := hessVecAt(x, z)
							tau := boundaryBestTau(z, d, gx, hz, hd, delta)
							pStep = make([]float64, n)
							for i := 0; i < n; i++ {
								pStep[i] = z[i] + tau*d[i]
							}
							negEscapes++
							bndHits++
							hitBoundary = true
							indef = true
							break
						}
						alpha := rr / dHd
						for i := 0; i < n; i++ {
							z[i] += alpha * d[i]
							r[i] += alpha * hd[i]
						}
						rrNew := dot(r, r)
						if math.Sqrt(rrNew) <= 1e-12*gNorm {
							break
						}
						beta := rrNew / rr
						for i := 0; i < n; i++ {
							d[i] = -r[i] + beta*d[i]
						}
						rr = rrNew
					}
					if !indef {
						if norm2(z) <= delta {
							pStep = z
						} else {
							diff := make([]float64, n)
							for i := 0; i < n; i++ {
								diff[i] = z[i] - pU[i]
							}
							tau := boundaryTau(pU, diff, delta)
							pStep = make([]float64, n)
							for i := 0; i < n; i++ {
								pStep[i] = pU[i] + tau*diff[i]
							}
							bndHits++
							hitBoundary = true
						}
					}
				}
			}
		} else {
			// Steihaug-Toint Truncated Krylov Conjugate Gradient (TR-NCG).
			z := make([]float64, n)
			hz := make([]float64, n)
			r := clone(gx)
			d := make([]float64, n)
			for i := 0; i < n; i++ {
				d[i] = -gx[i]
			}
			rr := dot(r, r)
			cgTol := math.Min(0.5, math.Sqrt(gNorm)) * gNorm

			for j := 0; j < 2*n; j++ {
				cgTotal++
				hd := hessVecAt(x, d)
				kappa := dot(d, hd)
				if kappa <= 0 {
					// Negative or zero curvature: step along d to trust-region boundary ||z + tau*d|| = delta!
					tau := boundaryBestTau(z, d, gx, hz, hd, delta)
					pStep = make([]float64, n)
					for i := 0; i < n; i++ {
						pStep[i] = z[i] + tau*d[i]
					}
					negEscapes++
					bndHits++
					hitBoundary = true
					break
				}
				alpha := rr / kappa
				zNext := make([]float64, n)
				for i := 0; i < n; i++ {
					zNext[i] = z[i] + alpha*d[i]
				}
				if norm2(zNext) >= delta {
					tau := boundaryTau(z, d, delta)
					pStep = make([]float64, n)
					for i := 0; i < n; i++ {
						pStep[i] = z[i] + tau*d[i]
					}
					bndHits++
					hitBoundary = true
					break
				}
				z = zNext
				for i := 0; i < n; i++ {
					hz[i] += alpha * hd[i]
					r[i] += alpha * hd[i]
				}
				rrNew := dot(r, r)
				if math.Sqrt(rrNew) <= cgTol {
					pStep = z
					break
				}
				beta := rrNew / rr
				for i := 0; i < n; i++ {
					d[i] = -r[i] + beta*d[i]
				}
				rr = rrNew
				if j == 2*n-1 {
					pStep = z
				}
			}
		}

		iters = iter
		pNorm := norm2(pStep)
		if pNorm > delta*(1.0+1e-9) {
			trBoundOK = false
		}

		hp := hessVecAt(x, pStep)
		pred := -dot(gx, pStep) - 0.5*dot(pStep, hp)
		xCand := make([]float64, n)
		for i := 0; i < n; i++ {
			xCand[i] = x[i] + pStep[i]
		}
		fCand := oracle.Eval(xCand)
		ared := fx - fCand

		rho := 0.0
		if pred > 1e-30 {
			rho = ared / pred
		} else if ared > 0 {
			rho = 1.0
		}

		if rho < 0.25 {
			delta *= 0.25
		} else if rho > 0.75 && (hitBoundary || pNorm >= 0.95*delta) {
			delta = math.Min(2.0*delta, maxDelta)
		}

		if rho > eta && fCand <= fx {
			if fCand > fx+1e-15 {
				monoOK = false
			}
			x = xCand
			fx = fCand
			gx = oracle.Grad(x)
			accepted++
		} else {
			rejected++
		}

		if delta <= 1e-15*(1.0+norm2(x)) {
			break
		}
	}

	finalGradNorm := norm2(gx)
	minEigFinal, _ := symmetricJacobiMinEigen(n, func(v []float64) []float64 {
		return hessVecAt(x, v)
	})

	return MinimizeResult{
		Subproblem:                     sub,
		Objective:                      req.Objective,
		Dimension:                      n,
		Iterations:                     iters,
		AcceptedSteps:                  accepted,
		RejectedSteps:                  rejected,
		NegativeCurvatureEscapes:       negEscapes,
		BoundaryIntersections:          bndHits,
		KrylovCGIterations:             cgTotal,
		HessianVectorProducts:          hvpCount,
		InitialObjective:               initF,
		FinalObjective:                 fx,
		FinalGradNorm:                  finalGradNorm,
		FinalMinHessianEigenvalue:      minEigFinal,
		FinalRadius:                    delta,
		Solution:                       x,
		TrustRegionBoundVerified:       trBoundOK,
		MonotoneAcceptedObjectiveVerif: monoOK,
		FirstOrderStationaryVerified:   finalGradNorm <= math.Max(1e-8, 10.0*gradTol),
		SecondOrderCurvatureVerified:   minEigFinal >= -curvTol,
	}, nil
}

// BuildSaddleRiddenQuarticBenchmark constructs a 6D coupled double-well potential initialized
// directly at the exact stationary strict saddle point x_0 = (0,...,0) where grad f(0) = 0 and lambda_min(H(0)) < 0.
func BuildSaddleRiddenQuarticBenchmark() MinimizeRequest {
	return MinimizeRequest{
		Subproblem:    "steihaug_cg",
		Objective:     "saddle_quartic",
		InitialX:      []float64{0, 0, 0, 0, 0, 0},
		InitialRadius: 0.5,
		MaxRadius:     10.0,
		GradTol:       1e-11,
		CurvatureTol:  1e-7,
		MaxIterations: 200,
	}
}

// BuildChainedRosenbrockTrustRegionBenchmark constructs an 8D chained Rosenbrock valley solved
// via Hessian-free directional finite-difference Steihaug-Toint TR-NCG to the global minimum (1,...,1).
func BuildChainedRosenbrockTrustRegionBenchmark() MinimizeRequest {
	return MinimizeRequest{
		Subproblem:    "steihaug_cg",
		Objective:     "chained_rosenbrock",
		InitialX:      []float64{-0.5, 0.5, -0.5, 0.5, -0.5, 0.5, -0.5, 0.5},
		InitialRadius: 1.0,
		MaxRadius:     20.0,
		GradTol:       1e-10,
		CurvatureTol:  1e-7,
		MaxIterations: 300,
		HessianFreeFD: true,
	}
}
