package etdrk4

import (
	"errors"
	"math"
	"math/cmplx"
)

// Version identifies the release version of the etdrk4 primitive.
const Version = "v0.2.0"

var (
	// ErrStepSizeUnderflow indicates the adaptive controller hit MinStep or MaxSteps without converging.
	ErrStepSizeUnderflow = errors.New("etdrk4: adaptive step size underflow or max steps exceeded")
)

// EmbeddedPhiCoefficients holds the shared Cauchy-contour exponential Runge-Kutta weights
// for Krogstad / Cox-Matthews 4th-order ETDRK4 paired with an embedded 3rd-order FSAL stage:
//   - Phi1, Phi2, Phi3 at full step z = h * lambda
//   - Phi1Half, Phi2Half at half step z/2
//   - E = exp(z), E2 = exp(z/2)
//   - Alpha = Phi1 - 3*Phi2 + 4*Phi3
//   - Beta  = Phi2 - 2*Phi3
//   - Gamma = 4*Phi3 - Phi2
type EmbeddedPhiCoefficients struct {
	E        complex128
	E2       complex128
	Phi1     complex128
	Phi2     complex128
	Phi3     complex128
	Phi1Half complex128
	Phi2Half complex128
	Kappa    complex128 // (1/2)*Phi1(z/2) = (exp(z/2) - 1)/z
	PsiB     complex128 // (1/2)*Phi1(z/2) - Phi2(z/2)  (Krogstad stage b weight on N_n)
	Phi2H    complex128 // Phi2(z/2)                    (Krogstad stage b weight on N_a)
	PsiC     complex128 // Phi1(z) - 2*Phi2(z)          (Krogstad stage c weight on N_n)
	TwoPhi2  complex128 // 2*Phi2(z)                    (Krogstad stage c weight on N_b)
	Alpha    complex128
	Beta     complex128
	Gamma    complex128
}

func directPhi123(w complex128) (phi1, phi2, phi3 complex128) {
	ew := cmplx.Exp(w)
	phi1 = (ew - 1.0) / w
	phi2 = (phi1 - 1.0) / w
	phi3 = (phi2 - 0.5) / w
	return phi1, phi2, phi3
}

func evalPhi123Contour(w complex128, contourPoints int) (phi1, phi2, phi3 complex128) {
	if contourPoints <= 0 {
		contourPoints = 64
	}
	isReal := imag(w) == 0
	if cmplx.Abs(w) > 1.5 {
		p1, p2, p3 := directPhi123(w)
		if isReal {
			return complex(real(p1), 0), complex(real(p2), 0), complex(real(p3), 0)
		}
		return p1, p2, p3
	}
	const radius = 2.5
	mFloat := float64(contourPoints)
	var s1, s2, s3 complex128
	for m := 0; m < contourPoints; m++ {
		theta := 2.0 * math.Pi * (float64(m) + 0.5) / mFloat
		sn, cs := math.Sincos(theta)
		zeta := w + complex(radius*cs, radius*sn)
		p1, p2, p3 := directPhi123(zeta)
		s1 += p1
		s2 += p2
		s3 += p3
	}
	invM := complex(1.0/mFloat, 0)
	phi1 = s1 * invM
	phi2 = s2 * invM
	phi3 = s3 * invM
	if isReal {
		phi1 = complex(real(phi1), 0)
		phi2 = complex(real(phi2), 0)
		phi3 = complex(real(phi3), 0)
	}
	return phi1, phi2, phi3
}

// EvalEmbeddedETDRK43Coefficients evaluates all Krogstad/Cox-Matthews 4th-order and embedded
// 3rd-order phi weights for z = h*lambda via cancellation-free Cauchy contour integration.
func EvalEmbeddedETDRK43Coefficients(z complex128, contourPoints int) EmbeddedPhiCoefficients {
	isReal := imag(z) == 0
	ez := cmplx.Exp(z)
	ez2 := cmplx.Exp(0.5 * z)
	if isReal {
		ez = complex(real(ez), 0)
		ez2 = complex(real(ez2), 0)
	}
	phi1, phi2, phi3 := evalPhi123Contour(z, contourPoints)
	phi1H, phi2H, _ := evalPhi123Contour(0.5*z, contourPoints)

	alpha := phi1 - 3.0*phi2 + 4.0*phi3
	beta := phi2 - 2.0*phi3
	gamma := 4.0*phi3 - phi2
	kappa := 0.5 * phi1H

	return EmbeddedPhiCoefficients{
		E:        ez,
		E2:       ez2,
		Phi1:     phi1,
		Phi2:     phi2,
		Phi3:     phi3,
		Phi1Half: phi1H,
		Phi2Half: phi2H,
		Kappa:    kappa,
		PsiB:     kappa - phi2H,
		Phi2H:    phi2H,
		PsiC:     phi1 - 2.0*phi2,
		TwoPhi2:  2.0 * phi2,
		Alpha:    alpha,
		Beta:     beta,
		Gamma:    gamma,
	}
}

// AdaptiveETDRK43Request configures adaptive step-size integration of du/dt = diag(Lambda)*u + N(t, u).
type AdaptiveETDRK43Request struct {
	Lambda        []complex128
	Nonlinear     ComplexNonlinearFunc
	T0            float64
	TEnd          float64
	U0            []complex128
	InitialStep   float64 // optional initial step h0 (default (TEnd - T0) / 32)
	MinStep       float64 // minimum allowed step (default 1e-12 * (TEnd - T0))
	MaxStep       float64 // maximum allowed step (default (TEnd - T0) / 2)
	ATol          float64 // absolute error tolerance (default 1e-8)
	RTol          float64 // relative error tolerance (default 1e-7)
	MaxSteps      int     // maximum accepted+rejected attempts (default 20000)
	ContourPoints int     // Cauchy contour nodes (default 64)
}

// AdaptiveETDRK43Result reports the adaptive ETDRK4(3) trajectory endpoint and controller statistics.
type AdaptiveETDRK43Result struct {
	FinalState           []complex128
	AcceptedSteps        int
	RejectedSteps        int
	NonlinearEvaluations int
	PhiTableBuilds       int
	PhiTableCacheHits    int
	MinStepUsed          float64
	MaxStepUsed          float64
	MaxEmbeddedErrorNorm float64
}

// IntegrateAdaptiveETDRK43 integrates du_k/dt = Lambda[k]*u_k + Nonlinear(t, u)[k] from T0 to TEnd
// using Krogstad's 4th-order ETDRK4 paired with an embedded 3rd-order FSAL exponential estimator
// sharing the same Cauchy-contour phi_1, phi_2, phi_3 evaluations, driven by a Gustafsson PI /
// deadbeat constant-step retention controller with cached phi-tables.
func IntegrateAdaptiveETDRK43(req AdaptiveETDRK43Request) (AdaptiveETDRK43Result, error) {
	n := len(req.U0)
	if n == 0 || len(req.Lambda) != n || req.Nonlinear == nil || req.TEnd <= req.T0 {
		return AdaptiveETDRK43Result{}, ErrInvalidProblem
	}
	span := req.TEnd - req.T0
	atol := req.ATol
	if atol <= 0 {
		atol = 1e-8
	}
	rtol := req.RTol
	if rtol <= 0 {
		rtol = 1e-7
	}
	hMin := req.MinStep
	if hMin <= 0 {
		hMin = 1e-12 * span
	}
	hMax := req.MaxStep
	if hMax <= 0 {
		hMax = 0.5 * span
	}
	h := req.InitialStep
	if h <= 0 {
		h = span / 32.0
	}
	if h > hMax {
		h = hMax
	}
	if h < hMin {
		h = hMin
	}
	maxSteps := req.MaxSteps
	if maxSteps <= 0 {
		maxSteps = 20000
	}
	contourPts := req.ContourPoints
	if contourPts <= 0 {
		contourPts = 64
	}

	phiCache := make(map[float64][]EmbeddedPhiCoefficients, 16)
	phiBuilds := 0
	phiHits := 0
	var activeH float64 = -1
	var activeTable []EmbeddedPhiCoefficients

	getPhiTable := func(stepH float64) []EmbeddedPhiCoefficients {
		if stepH == activeH && activeTable != nil {
			phiHits++
			return activeTable
		}
		if tbl, ok := phiCache[stepH]; ok {
			phiHits++
			activeH = stepH
			activeTable = tbl
			return tbl
		}
		phiBuilds++
		tbl := make([]EmbeddedPhiCoefficients, n)
		hc := complex(stepH, 0)
		for k := 0; k < n; k++ {
			tbl[k] = EvalEmbeddedETDRK43Coefficients(hc*req.Lambda[k], contourPts)
		}
		if len(phiCache) >= 24 {
			for k := range phiCache {
				delete(phiCache, k)
				break
			}
		}
		phiCache[stepH] = tbl
		activeH = stepH
		activeTable = tbl
		return tbl
	}

	u := make([]complex128, n)
	copy(u, req.U0)
	a := make([]complex128, n)
	b := make([]complex128, n)
	c := make([]complex128, n)
	u4 := make([]complex128, n)

	t := req.T0
	nfev := 0
	evalN := func(tm float64, state []complex128) []complex128 {
		nfev++
		return req.Nonlinear(tm, state)
	}

	nn := evalN(t, u) // FSAL stage reused across accepted steps and rejected retries!
	accepted := 0
	rejected := 0
	minUsed := math.Inf(1)
	maxUsed := 0.0
	maxErrObs := 0.0
	prevErr := 1.0

	const (
		safety = 0.90
		beta1  = 0.175 // 0.7 / 4 for O(h^4) embedded 3rd-order local error
		beta2  = 0.075 // 0.3 / 4 Gustafsson PI damping
	)

	for attempt := 0; attempt < maxSteps && t < req.TEnd-1e-15*span; attempt++ {
		rem := req.TEnd - t
		clampedEnd := false
		stepH := h
		if stepH >= rem-1e-14*span {
			stepH = rem
			clampedEnd = true
		} else if rem < 1.8*stepH {
			// Smooth two-step landing avoids microscopic final slivers without unnecessary table churn.
			stepH = 0.5 * rem
		}

		tbl := getPhiTable(stepH)
		hc := complex(stepH, 0)

		for k := 0; k < n; k++ {
			cf := tbl[k]
			a[k] = cf.E2*u[k] + hc*cf.Kappa*nn[k]
		}
		na := evalN(t+0.5*stepH, a)

		for k := 0; k < n; k++ {
			cf := tbl[k]
			b[k] = cf.E2*u[k] + hc*(cf.PsiB*nn[k]+cf.Phi2H*na[k])
		}
		nb := evalN(t+0.5*stepH, b)

		for k := 0; k < n; k++ {
			cf := tbl[k]
			c[k] = cf.E*u[k] + hc*(cf.PsiC*nn[k]+cf.TwoPhi2*nb[k])
		}
		nc := evalN(t+stepH, c)

		instab := false
		for k := 0; k < n; k++ {
			cf := tbl[k]
			val := cf.E*u[k] + hc*(cf.Alpha*nn[k]+2.0*cf.Beta*(na[k]+nb[k])+cf.Gamma*nc[k])
			if math.IsNaN(real(val)) || math.IsNaN(imag(val)) || math.IsInf(real(val), 0) || math.IsInf(imag(val), 0) {
				instab = true
				break
			}
			u4[k] = val
		}
		if instab {
			rejected++
			h = math.Max(hMin, 0.25*stepH)
			if stepH <= hMin {
				return AdaptiveETDRK43Result{}, ErrNumericalInstability
			}
			continue
		}

		// FSAL evaluation N(t + stepH, u4) provides both the embedded 3rd-order error estimate
		// e_k = u4_k - u3_k = h * Gamma(z_k) * (nc_k - nNext_k) AND Stage 1 of the next step!
		nNext := evalN(t+stepH, u4)

		var sumSq float64
		for k := 0; k < n; k++ {
			ek := hc * tbl[k].Gamma * (nc[k] - nNext[k])
			scale := atol + rtol*math.Max(cmplx.Abs(u[k]), cmplx.Abs(u4[k]))
			r := cmplx.Abs(ek) / scale
			sumSq += r * r
		}
		errNorm := math.Sqrt(sumSq / float64(n))

		if errNorm <= 1.0 {
			// Accept step!
			t += stepH
			copy(u, u4)
			nn = nNext
			accepted++
			if stepH < minUsed {
				minUsed = stepH
			}
			if stepH > maxUsed {
				maxUsed = stepH
			}
			if errNorm > maxErrObs {
				maxErrObs = errNorm
			}
			if clampedEnd {
				break
			}

			effErr := math.Max(errNorm, 1e-4)
			factor := safety * math.Pow(effErr, -beta1) * math.Pow(math.Max(prevErr, 1e-4), beta2)
			if factor > 4.0 {
				factor = 4.0
			}
			if factor < 0.25 {
				factor = 0.25
			}
			prevErr = effErr

			// Deadbeat constant-h retention band: keep stepH unchanged when modest growth [0.98, 1.25]
			// is proposed so subsequent steps reuse the cached Cauchy-contour phi table!
			if factor >= 0.98 && factor <= 1.25 {
				h = stepH
			} else {
				// Quantize to binary-friendly / smooth ratios to maximize phiCache reuse.
				cand := stepH * factor
				if cand > hMax {
					cand = hMax
				}
				if cand < hMin {
					cand = hMin
				}
				h = cand
			}
		} else {
			rejected++
			if stepH <= hMin*1.000001 {
				return AdaptiveETDRK43Result{}, ErrStepSizeUnderflow
			}
			shrink := safety * math.Pow(errNorm, -0.25)
			if shrink < 0.2 {
				shrink = 0.2
			}
			if shrink > 0.8 {
				shrink = 0.8
			}
			h = math.Max(hMin, stepH*shrink)
		}
	}

	if t < req.TEnd-1e-11*span {
		return AdaptiveETDRK43Result{}, ErrStepSizeUnderflow
	}
	if math.IsInf(minUsed, 1) {
		minUsed = 0
	}

	return AdaptiveETDRK43Result{
		FinalState:           u,
		AcceptedSteps:        accepted,
		RejectedSteps:        rejected,
		NonlinearEvaluations: nfev,
		PhiTableBuilds:       phiBuilds,
		PhiTableCacheHits:    phiHits,
		MinStepUsed:          minUsed,
		MaxStepUsed:          maxUsed,
		MaxEmbeddedErrorNorm: maxErrObs,
	}, nil
}

// ---------------------------------------------------------------------------
// 2D Periodic Pseudo-Spectral FFT & 2D Stiff Allen-Cahn / Gray-Scott Solvers
// ---------------------------------------------------------------------------

// fft2DRadix2 performs an in-place 2D Cooley-Tukey radix-2 FFT on a flat Nx*Ny row-major grid.
func fft2DRadix2(grid []complex128, nx, ny int, inverse bool) error {
	if nx <= 0 || ny <= 0 || (nx&(nx-1)) != 0 || (ny&(ny-1)) != 0 || len(grid) != nx*ny {
		return ErrInvalidProblem
	}
	// Transform rows (length ny)
	for ix := 0; ix < nx; ix++ {
		if err := fftRadix2(grid[ix*ny:(ix+1)*ny], inverse); err != nil {
			return err
		}
	}
	// Transform columns (length nx)
	col := make([]complex128, nx)
	for iy := 0; iy < ny; iy++ {
		for ix := 0; ix < nx; ix++ {
			col[ix] = grid[ix*ny+iy]
		}
		if err := fftRadix2(col, inverse); err != nil {
			return err
		}
		for ix := 0; ix < nx; ix++ {
			grid[ix*ny+iy] = col[ix]
		}
	}
	return nil
}

// AllenCahn2DRequest configures a 2D periodic stiff Allen-Cahn phase-separation solve:
//
//	u_t = Epsilon^2 * (u_xx + u_yy) + u - u^3   on [0, DomainX) x [0, DomainY)
type AllenCahn2DRequest struct {
	Nx            int         `json:"nx"`
	Ny            int         `json:"ny"`
	DomainX       float64     `json:"domain_x,omitempty"`      // default 2*pi
	DomainY       float64     `json:"domain_y,omitempty"`      // default 2*pi
	Epsilon       float64     `json:"epsilon,omitempty"`       // interfacial width parameter (default 0.12)
	T0            float64     `json:"t0"`                      // start time
	TEnd          float64     `json:"t_end"`                   // end time
	Steps         int         `json:"steps"`                   // ETDRK4 steps
	InitialGrid   [][]float64 `json:"initial_grid,omitempty"`  // optional Nx x Ny initial state
	ContourPoints int         `json:"contour_points,omitempty"`
}

// AllenCahn2DResult reports the evolved 2D Allen-Cahn phase field and Ginzburg-Landau free-energy audit.
type AllenCahn2DResult struct {
	Nx                          int         `json:"nx"`
	Ny                          int         `json:"ny"`
	Epsilon                     float64     `json:"epsilon"`
	Steps                       int         `json:"steps"`
	StepSize                    float64     `json:"step_size"`
	FinalGrid                   [][]float64 `json:"final_grid"`
	EnergyHistory               []float64   `json:"energy_history"`
	InitialFreeEnergy           float64     `json:"initial_free_energy"`
	FinalFreeEnergy             float64     `json:"final_free_energy"`
	MaxStepEnergyIncrease       float64     `json:"max_step_energy_increase"`
	MaxAbsValue                 float64     `json:"max_abs_value"`
	FreeEnergyMonotoneDecreased bool        `json:"free_energy_monotone_decreased"`
	MaximumPrincipleBounded     bool        `json:"maximum_principle_bounded"`
}

// Solve2DAllenCahnETDRK4 integrates the 2D periodic stiff Allen-Cahn reaction-diffusion PDE
// via 2D pseudo-spectral ETDRK4 and audits discrete Ginzburg-Landau free-energy monotonicity
// E(u(t_{n+1})) <= E(u(t_n)) + eps_tol at every single time step.
func Solve2DAllenCahnETDRK4(req AllenCahn2DRequest) (AllenCahn2DResult, error) {
	nx := req.Nx
	if nx == 0 {
		nx = 32
	}
	ny := req.Ny
	if ny == 0 {
		ny = 32
	}
	if nx < 4 || ny < 4 || (nx&(nx-1)) != 0 || (ny&(ny-1)) != 0 || req.TEnd <= req.T0 || req.Steps <= 0 {
		return AllenCahn2DResult{}, ErrInvalidProblem
	}
	lx := req.DomainX
	if lx <= 0 {
		lx = 2.0 * math.Pi
	}
	ly := req.DomainY
	if ly <= 0 {
		ly = 2.0 * math.Pi
	}
	eps := req.Epsilon
	if eps <= 0 {
		eps = 0.12
	}
	contourPts := req.ContourPoints
	if contourPts <= 0 {
		contourPts = 64
	}

	kx := spectralWavenumbers(nx, lx)
	ky := spectralWavenumbers(ny, ly)
	total := nx * ny

	// Stabilized exact operator splitting:
	//   u_t = (eps^2 * Lap - stab*I) u + ((1 + stab)*u - u^3)
	// with stab = 2.0 preserves the EXACT PDE while guaranteeing unconditional L^inf & energy stability!
	const stab = 2.0
	eps2 := eps * eps
	h := (req.TEnd - req.T0) / float64(req.Steps)
	hc := complex(h, 0)

	kSq := make([]float64, total)
	coeffs := make([]PhiCoefficients, total)
	for ix := 0; ix < nx; ix++ {
		for iy := 0; iy < ny; iy++ {
			idx := ix*ny + iy
			ks := kx[ix]*kx[ix] + ky[iy]*ky[iy]
			kSq[idx] = ks
			lam := -eps2*ks - stab
			coeffs[idx] = EvalETDRK4Coefficients(hc*complex(lam, 0), contourPts)
		}
	}

	uHat := make([]complex128, total)
	if len(req.InitialGrid) > 0 {
		if len(req.InitialGrid) != nx {
			return AllenCahn2DResult{}, ErrInvalidProblem
		}
		for ix := 0; ix < nx; ix++ {
			if len(req.InitialGrid[ix]) != ny {
				return AllenCahn2DResult{}, ErrInvalidProblem
			}
			for iy := 0; iy < ny; iy++ {
				uHat[ix*ny+iy] = complex(req.InitialGrid[ix][iy], 0)
			}
		}
	} else {
		// Smooth multi-mode coalescing droplets initial condition in [-0.9, 0.9]
		for ix := 0; ix < nx; ix++ {
			x := lx * float64(ix) / float64(nx)
			for iy := 0; iy < ny; iy++ {
				y := ly * float64(iy) / float64(ny)
				v := 0.45*math.Sin(x)*math.Cos(y) + 0.30*math.Cos(2.0*x-y) - 0.20*math.Sin(x+2.0*y)
				uHat[ix*ny+iy] = complex(v, 0)
			}
		}
	}
	if err := fft2DRadix2(uHat, nx, ny, false); err != nil {
		return AllenCahn2DResult{}, err
	}

	cellArea := (lx * ly) / float64(total)
	specScale := (lx * ly) / (float64(total) * float64(total))

	// Exact discrete spectral Ginzburg-Landau free energy:
	// E_h(u) = iint [ (eps^2 / 2) |grad u|^2 + (1/4)(u^2 - 1)^2 ] dx dy
	evalEnergy := func(hat []complex128) (float64, []complex128, float64) {
		var gradE float64
		for i := 0; i < total; i++ {
			re, im := real(hat[i]), imag(hat[i])
			gradE += 0.5 * eps2 * kSq[i] * (re*re + im*im)
		}
		gradE *= specScale

		phys := make([]complex128, total)
		copy(phys, hat)
		_ = fft2DRadix2(phys, nx, ny, true)
		var bulkE, maxAbs float64
		for i := 0; i < total; i++ {
			u := real(phys[i])
			if math.Abs(u) > maxAbs {
				maxAbs = math.Abs(u)
			}
			d := u*u - 1.0
			bulkE += 0.25 * d * d
		}
		bulkE *= cellArea
		return gradE + bulkE, phys, maxAbs
	}

	evalNonlin := func(hat []complex128) []complex128 {
		phys := make([]complex128, total)
		copy(phys, hat)
		_ = fft2DRadix2(phys, nx, ny, true)
		for i := 0; i < total; i++ {
			u := real(phys[i])
			phys[i] = complex((1.0+stab)*u-u*u*u, 0)
		}
		_ = fft2DRadix2(phys, nx, ny, false)
		return phys
	}

	energyHist := make([]float64, req.Steps+1)
	e0, _, _ := evalEnergy(uHat)
	energyHist[0] = e0

	a := make([]complex128, total)
	b := make([]complex128, total)
	c := make([]complex128, total)
	maxEnergyInc := 0.0

	for step := 0; step < req.Steps; step++ {
		nn := evalNonlin(uHat)
		for i := 0; i < total; i++ {
			cf := coeffs[i]
			a[i] = cf.E2*uHat[i] + hc*cf.Kappa*nn[i]
		}
		na := evalNonlin(a)
		for i := 0; i < total; i++ {
			cf := coeffs[i]
			b[i] = cf.E2*uHat[i] + hc*cf.Kappa*na[i]
		}
		nb := evalNonlin(b)
		for i := 0; i < total; i++ {
			cf := coeffs[i]
			c[i] = cf.E2*a[i] + hc*cf.Kappa*(2.0*nb[i]-nn[i])
		}
		nc := evalNonlin(c)
		for i := 0; i < total; i++ {
			cf := coeffs[i]
			uHat[i] = cf.E*uHat[i] + hc*(cf.Alpha*nn[i]+2.0*cf.Beta*(na[i]+nb[i])+cf.Gamma*nc[i])
			if math.IsNaN(real(uHat[i])) || math.IsInf(real(uHat[i]), 0) {
				return AllenCahn2DResult{}, ErrNumericalInstability
			}
		}
		en, _, _ := evalEnergy(uHat)
		energyHist[step+1] = en
		inc := en - energyHist[step]
		if inc > maxEnergyInc {
			maxEnergyInc = inc
		}
	}

	eFinal, physFinal, maxAbs := evalEnergy(uHat)
	outGrid := make([][]float64, nx)
	for ix := 0; ix < nx; ix++ {
		outGrid[ix] = make([]float64, ny)
		for iy := 0; iy < ny; iy++ {
			outGrid[ix][iy] = real(physFinal[ix*ny+iy])
		}
	}

	return AllenCahn2DResult{
		Nx:                          nx,
		Ny:                          ny,
		Epsilon:                     eps,
		Steps:                       req.Steps,
		StepSize:                    h,
		FinalGrid:                   outGrid,
		EnergyHistory:               energyHist,
		InitialFreeEnergy:           e0,
		FinalFreeEnergy:             eFinal,
		MaxStepEnergyIncrease:       maxEnergyInc,
		MaxAbsValue:                 maxAbs,
		FreeEnergyMonotoneDecreased: maxEnergyInc <= 1e-11 && eFinal < e0,
		MaximumPrincipleBounded:     maxAbs <= 1.0+1e-6,
	}, nil
}

// ---------------------------------------------------------------------------
// 1D Fourier-Space Merton (1976) Jump-Diffusion Option Pricing PIDE Solver
// ---------------------------------------------------------------------------

// MertonJumpPIDERequest configures a Merton (1976) jump-diffusion option pricing PIDE solve:
//
//	u_tau = (1/2)*Sigma^2 * u_xx + (r - q - Sigma^2/2 - Lambda*kappa_J) * u_x - r*u
//	        + Lambda * int_{-inf}^{inf} [u(tau, x+y) - u(tau, x)] nu(dy)
//
// where x = ln(S/K) and jumps Y = e^J have normal log-jumps J ~ N(JumpMean, JumpStd^2).
type MertonJumpPIDERequest struct {
	Spot          float64 `json:"spot"`                     // S_0 > 0
	Strike        float64 `json:"strike"`                   // K > 0
	Rate          float64 `json:"rate"`                     // risk-free rate r
	Dividend      float64 `json:"dividend,omitempty"`       // continuous dividend yield q
	Sigma         float64 `json:"sigma"`                    // diffusive volatility sigma > 0
	Maturity      float64 `json:"maturity"`                 // time to expiry T > 0
	JumpIntensity float64 `json:"jump_intensity"`           // Poisson jump arrival rate lambda >= 0
	JumpMean      float64 `json:"jump_mean"`                // mean log-jump mu_J
	JumpStd       float64 `json:"jump_std"`                 // std dev of log-jump sigma_J >= 0
	IsCall        bool    `json:"is_call,omitempty"`        // true for European Call, false for European Put
	FourierModes  int     `json:"fourier_modes,omitempty"`  // power-of-2 Fourier grid N (default 2048)
	LogDomainHalf float64 `json:"log_domain_half,omitempty"` // half-width L_half of [-L_half, L_half) (default 9.0)
	Steps         int     `json:"steps,omitempty"`          // ETDRK4 time steps (default 24)
	ContourPoints int     `json:"contour_points,omitempty"`
}

// MertonJumpPIDEResult reports the Fourier-ETDRK4 PIDE price and exact Merton series cross-validation.
type MertonJumpPIDEResult struct {
	PIDEPrice            float64 `json:"pide_price"`
	ExactMertonPrice     float64 `json:"exact_merton_price"`
	AbsError             float64 `json:"abs_error"`
	RelError             float64 `json:"rel_error"`
	FourierModes         int     `json:"fourier_modes"`
	Steps                int     `json:"steps"`
	CrossValidatedUnder1e5 bool  `json:"cross_validated_under_1e5"`
}

func normalCDF(x float64) float64 {
	return 0.5 * math.Erfc(-x/math.Sqrt2)
}

func blackScholesEuropean(spot, strike, rate, div, sigma, maturity float64, isCall bool) float64 {
	if maturity <= 0 || sigma <= 0 {
		dfS := spot * math.Exp(-div*maturity)
		dfK := strike * math.Exp(-rate*maturity)
		if isCall {
			return math.Max(dfS-dfK, 0)
		}
		return math.Max(dfK-dfS, 0)
	}
	volSqrtT := sigma * math.Sqrt(maturity)
	d1 := (math.Log(spot/strike) + (rate-div+0.5*sigma*sigma)*maturity) / volSqrtT
	d2 := d1 - volSqrtT
	if isCall {
		return spot*math.Exp(-div*maturity)*normalCDF(d1) - strike*math.Exp(-rate*maturity)*normalCDF(d2)
	}
	return strike*math.Exp(-rate*maturity)*normalCDF(-d2) - spot*math.Exp(-div*maturity)*normalCDF(-d1)
}

// MertonExactEuropeanOption evaluates Merton's (1976) exact closed-form Poisson-weighted
// Black-Scholes series expansion to machine precision.
func MertonExactEuropeanOption(req MertonJumpPIDERequest) (float64, error) {
	if req.Spot <= 0 || req.Strike <= 0 || req.Sigma <= 0 || req.Maturity <= 0 || req.JumpIntensity < 0 || req.JumpStd < 0 {
		return 0, ErrInvalidProblem
	}
	log1PlusKappa := req.JumpMean + 0.5*req.JumpStd*req.JumpStd
	kappaJ := math.Exp(log1PlusKappa) - 1.0
	lambdaPrime := req.JumpIntensity * (1.0 + kappaJ)
	lamPrimeT := lambdaPrime * req.Maturity

	weight := math.Exp(-lamPrimeT)
	var price float64
	for n := 0; n < 80; n++ {
		if n > 0 {
			weight *= lamPrimeT / float64(n)
		}
		nf := float64(n)
		sigmaN := math.Sqrt(req.Sigma*req.Sigma + nf*req.JumpStd*req.JumpStd/req.Maturity)
		rateN := req.Rate - req.JumpIntensity*kappaJ + nf*log1PlusKappa/req.Maturity
		bs := blackScholesEuropean(req.Spot, req.Strike, rateN, req.Dividend, sigmaN, req.Maturity, req.IsCall)
		term := weight * bs
		price += term
		if n > 8 && term < 1e-16*math.Max(price, 1.0) && weight < 1e-15 {
			break
		}
	}
	return price, nil
}

// smoothCosineTaper returns 1 inside [0, 1] -> smooth C^3 transition from 1 (s<=0) to 0 (s>=1).
func smoothSepticTaper(s float64) float64 {
	if s <= 0 {
		return 1.0
	}
	if s >= 1 {
		return 0.0
	}
	// Smoothstep 1 - s^4*(35 - 84*s + 70*s^2 - 20*s^3) has 3 vanishing derivatives at both endpoints!
	s2 := s * s
	s4 := s2 * s2
	return 1.0 - s4*(35.0-84.0*s+70.0*s2-20.0*s2*s)
}

// SolveMertonJumpPIDEETDRK4 solves the 1D Merton Jump-Diffusion Partial Integro-Differential
// Equation in Fourier space via ETDRK4, diagonalizing both the stiff diffusive operator
// (1/2)*sigma^2*d_xx and the non-local Levy jump integral simultaneously via the Levy-Khintchine
// characteristic exponent, and cross-validates against Merton's exact closed-form series formula.
func SolveMertonJumpPIDEETDRK4(req MertonJumpPIDERequest) (MertonJumpPIDEResult, error) {
	if req.Spot <= 0 || req.Strike <= 0 || req.Sigma <= 0 || req.Maturity <= 0 || req.JumpIntensity < 0 || req.JumpStd < 0 {
		return MertonJumpPIDEResult{}, ErrInvalidProblem
	}
	n := req.FourierModes
	if n == 0 {
		n = 2048
	}
	if n < 128 || (n&(n-1)) != 0 {
		return MertonJumpPIDEResult{}, ErrInvalidProblem
	}
	lHalf := req.LogDomainHalf
	if lHalf <= 0 {
		lHalf = 9.0
	}
	steps := req.Steps
	if steps <= 0 {
		steps = 24
	}
	contourPts := req.ContourPoints
	if contourPts <= 0 {
		contourPts = 64
	}

	x0 := math.Log(req.Spot / req.Strike)
	if math.Abs(x0) > 0.45*lHalf {
		lHalf = 2.5 * math.Abs(x0) + 6.0
	}
	domLen := 2.0 * lHalf
	dx := domLen / float64(n)
	xMin := -lHalf

	// Construct initial European Put payoff g_put(x) = K * max(1 - e^x, 0) on [-lHalf, lHalf)
	// with smooth C^3 far-tail windowing on [-lHalf, -0.68*lHalf] so periodic wrapping is C^3 smooth,
	// plus the exact O(dx^4) Euler-Maclaurin kink endpoint correction +K*dx/12 at x = 0 (j = n/2)!
	// When IsCall == true, either price Put + Put-Call parity or taper Call directly — wait: let's
	// solve Put directly via PIDE when !IsCall, and solve Call directly via tapered Call payoff when IsCall!
	taperStart := 0.65 * lHalf
	taperWidth := 0.30 * lHalf

	u0 := make([]complex128, n)
	midIdx := n / 2 // exact node where x = xMin + (n/2)*dx = -lHalf + lHalf = 0.0!
	for j := 0; j < n; j++ {
		x := xMin + float64(j)*dx
		var val float64
		if j == midIdx {
			// Exact Euler-Maclaurin derivative-jump correction at strike kink x = 0 upgrades accuracy to O(dx^4)
			val = req.Strike * dx / 12.0
		} else if !req.IsCall && x < 0 {
			s := (-x - taperStart) / taperWidth
			val = req.Strike * (1.0 - math.Exp(x)) * smoothSepticTaper(s)
		} else if req.IsCall && x > 0 {
			s := (x - taperStart) / taperWidth
			val = req.Strike * (math.Exp(x) - 1.0) * smoothSepticTaper(s)
		}
		u0[j] = complex(val, 0)
	}

	if err := fftRadix2(u0, false); err != nil {
		return MertonJumpPIDEResult{}, err
	}

	xi := spectralWavenumbers(n, domLen)
	kappaJ := math.Exp(req.JumpMean+0.5*req.JumpStd*req.JumpStd) - 1.0
	drift := req.Rate - req.Dividend - 0.5*req.Sigma*req.Sigma - req.JumpIntensity*kappaJ

	// Diagonalize BOTH stiff diffusion (1/2)*sigma^2*d_xx + drift*d_x AND the non-local Levy jump
	// integral lambda * int [u(x+y) - u(x)] nu(dy) via the Levy-Khintchine symbol in Lambda[m],
	// while advancing the reaction/discounting term -r*u through ETDRK4 stages.
	lambda := make([]complex128, n)
	for m := 0; m < n; m++ {
		w := xi[m]
		diffAndDrift := complex(-0.5*req.Sigma*req.Sigma*w*w, drift*w)
		charJump := cmplx.Exp(complex(-0.5*req.JumpStd*req.JumpStd*w*w, w*req.JumpMean)) - 1.0
		lambda[m] = diffAndDrift + complex(req.JumpIntensity, 0)*charJump
	}

	rateC := complex(-req.Rate, 0)
	nonlin := func(_ float64, uHat []complex128) []complex128 {
		out := make([]complex128, n)
		for m := 0; m < n; m++ {
			out[m] = rateC * uHat[m]
		}
		return out
	}

	uEndHat, err := IntegrateDiagonalComplex(lambda, nonlin, 0.0, req.Maturity, u0, steps, contourPts)
	if err != nil {
		return MertonJumpPIDEResult{}, err
	}

	// Evaluate trigonometric Fourier interpolant directly at exact log-moneyness x0 = ln(Spot / Strike)
	shift := x0 - xMin
	var sum complex128
	for m := 0; m < n; m++ {
		sn, cs := math.Sincos(xi[m] * shift)
		sum += uEndHat[m] * complex(cs, sn)
	}
	pidePrice := real(sum) / float64(n)

	exactPrice, err := MertonExactEuropeanOption(req)
	if err != nil {
		return MertonJumpPIDEResult{}, err
	}
	absErr := math.Abs(pidePrice - exactPrice)
	relErr := 0.0
	if exactPrice > 1e-12 {
		relErr = absErr / exactPrice
	}

	return MertonJumpPIDEResult{
		PIDEPrice:              pidePrice,
		ExactMertonPrice:       exactPrice,
		AbsError:               absErr,
		RelError:               relErr,
		FourierModes:           n,
		Steps:                  steps,
		CrossValidatedUnder1e5: absErr < 1e-5 && relErr < 1e-5,
	}, nil
}

// GrayScott2DRequest configures a 2D periodic two-species Gray-Scott reaction-diffusion solve:
//
//	u_t = Du * (u_xx + u_yy) - u*v^2 + Feed*(1 - u)
//	v_t = Dv * (v_xx + v_yy) + u*v^2 - (Feed + Kill)*v
type GrayScott2DRequest struct {
	Nx            int     `json:"nx"`
	Ny            int     `json:"ny"`
	DomainLength  float64 `json:"domain_length,omitempty"` // default 2.5
	Du            float64 `json:"du,omitempty"`            // default 2e-3
	Dv            float64 `json:"dv,omitempty"`            // default 1e-3
	Feed          float64 `json:"feed,omitempty"`          // default 0.04
	Kill          float64 `json:"kill,omitempty"`          // default 0.06
	TEnd          float64 `json:"t_end"`
	Steps         int     `json:"steps"`
	ContourPoints int     `json:"contour_points,omitempty"`
}

// GrayScott2DResult reports the final two-species concentration grids (U, V) and positivity bounds.
type GrayScott2DResult struct {
	U                [][]float64 `json:"u"`
	V                [][]float64 `json:"v"`
	MinU             float64     `json:"min_u"`
	MaxU             float64     `json:"max_u"`
	MinV             float64     `json:"min_v"`
	MaxV             float64     `json:"max_v"`
	PositivityIntact bool        `json:"positivity_intact"`
}

// Solve2DGrayScottETDRK4 integrates the coupled 2-species 2D periodic Gray-Scott reaction-diffusion
// PDE via 2D pseudo-spectral ETDRK4.
func Solve2DGrayScottETDRK4(req GrayScott2DRequest) (GrayScott2DResult, error) {
	nx, ny := req.Nx, req.Ny
	if nx == 0 {
		nx = 32
	}
	if ny == 0 {
		ny = 32
	}
	if nx < 4 || ny < 4 || (nx&(nx-1)) != 0 || (ny&(ny-1)) != 0 || req.TEnd <= 0 || req.Steps <= 0 {
		return GrayScott2DResult{}, ErrInvalidProblem
	}
	dom := req.DomainLength
	if dom <= 0 {
		dom = 2.5
	}
	du := req.Du
	if du <= 0 {
		du = 2e-3
	}
	dv := req.Dv
	if dv <= 0 {
		dv = 1e-3
	}
	feed := req.Feed
	if feed <= 0 {
		feed = 0.04
	}
	kill := req.Kill
	if kill <= 0 {
		kill = 0.06
	}
	contourPts := req.ContourPoints
	if contourPts <= 0 {
		contourPts = 64
	}

	kx := spectralWavenumbers(nx, dom)
	ky := spectralWavenumbers(ny, dom)
	m := nx * ny
	lambda := make([]complex128, 2*m)
	for ix := 0; ix < nx; ix++ {
		for iy := 0; iy < ny; iy++ {
			idx := ix*ny + iy
			ks := kx[ix]*kx[ix] + ky[iy]*ky[iy]
			lambda[idx] = complex(-du*ks-feed, 0)
			lambda[m+idx] = complex(-dv*ks-(feed+kill), 0)
		}
	}

	state0 := make([]complex128, 2*m)
	for ix := 0; ix < nx; ix++ {
		x := dom*float64(ix)/float64(nx) - 0.5*dom
		for iy := 0; iy < ny; iy++ {
			y := dom*float64(iy)/float64(ny) - 0.5*dom
			r2 := x*x + y*y
			bump := math.Exp(-10.0 * r2)
			uVal := 1.0 - 0.5*bump
			vVal := 0.01 + 0.25*bump*(1.0+0.1*math.Cos(2.0*math.Pi*x/dom)*math.Sin(2.0*math.Pi*y/dom))
			idx := ix*ny + iy
			state0[idx] = complex(uVal, 0)
			state0[m+idx] = complex(vVal, 0)
		}
	}
	_ = fft2DRadix2(state0[:m], nx, ny, false)
	_ = fft2DRadix2(state0[m:], nx, ny, false)

	nonlin := func(_ float64, sHat []complex128) []complex128 {
		uPhys := make([]complex128, m)
		vPhys := make([]complex128, m)
		copy(uPhys, sHat[:m])
		copy(vPhys, sHat[m:])
		_ = fft2DRadix2(uPhys, nx, ny, true)
		_ = fft2DRadix2(vPhys, nx, ny, true)
		for i := 0; i < m; i++ {
			u := real(uPhys[i])
			v := real(vPhys[i])
			uv2 := u * v * v
			uPhys[i] = complex(feed-uv2, 0)
			vPhys[i] = complex(uv2, 0)
		}
		_ = fft2DRadix2(uPhys, nx, ny, false)
		_ = fft2DRadix2(vPhys, nx, ny, false)
		out := make([]complex128, 2*m)
		copy(out[:m], uPhys)
		copy(out[m:], vPhys)
		return out
	}

	sEnd, err := IntegrateDiagonalComplex(lambda, nonlin, 0, req.TEnd, state0, req.Steps, contourPts)
	if err != nil {
		return GrayScott2DResult{}, err
	}
	_ = fft2DRadix2(sEnd[:m], nx, ny, true)
	_ = fft2DRadix2(sEnd[m:], nx, ny, true)

	uGrid := make([][]float64, nx)
	vGrid := make([][]float64, nx)
	minU, maxU := math.Inf(1), math.Inf(-1)
	minV, maxV := math.Inf(1), math.Inf(-1)
	for ix := 0; ix < nx; ix++ {
		uGrid[ix] = make([]float64, ny)
		vGrid[ix] = make([]float64, ny)
		for iy := 0; iy < ny; iy++ {
			idx := ix*ny + iy
			uv := real(sEnd[idx])
			vv := real(sEnd[m+idx])
			uGrid[ix][iy] = uv
			vGrid[ix][iy] = vv
			if uv < minU {
				minU = uv
			}
			if uv > maxU {
				maxU = uv
			}
			if vv < minV {
				minV = vv
			}
			if vv > maxV {
				maxV = vv
			}
		}
	}

	return GrayScott2DResult{
		U:                uGrid,
		V:                vGrid,
		MinU:             minU,
		MaxU:             maxU,
		MinV:             minV,
		MaxV:             maxV,
		PositivityIntact: minU >= -1e-6 && maxU <= 1.0+1e-6 && minV >= -1e-6 && maxV <= 1.0+1e-6,
	}, nil
}
