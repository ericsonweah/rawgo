package multigrid

import (
	"fmt"
	"math"
	"strings"
)

// MultigridRequest configures a 2D Geometric Multigrid elliptic PDE solve on [0,1]^2.
type MultigridRequest struct {
	Levels        int     `json:"levels"`          // Dyadic hierarchy levels L in [2, 8], finest grid (2^L + 1) x (2^L + 1)
	CycleType     string  `json:"cycle_type"`      // "V" (default) or "W"
	MaxCycles     int     `json:"max_cycles"`      // Default 12
	PreSmooth     int     `json:"pre_smooth"`      // Red-Black Gauss-Seidel pre-smoothing sweeps (default 2)
	PostSmooth    int     `json:"post_smooth"`     // Red-Black Gauss-Seidel post-smoothing sweeps (default 2)
	HelmholtzKappa float64 `json:"helmholtz_kappa"` // >= 0 for -Laplacian(u) + kappa*u = f
	ModeX         int     `json:"mode_x"`          // Manufactured solution sin(mode_x*pi*x)*sin(mode_y*pi*y)
	ModeY         int     `json:"mode_y"`
	Tolerance     float64 `json:"tolerance"`
}

// MultigridResult reports the multigrid hierarchy convergence, residual decay, and manufactured L2/Linf errors.
type MultigridResult struct {
	Levels                   int       `json:"levels"`
	FinestGridSize           int       `json:"finest_grid_size"`
	CycleType                string    `json:"cycle_type"`
	CyclesExecuted           int       `json:"cycles_executed"`
	Converged                bool      `json:"converged"`
	InitialResidualL2        float64   `json:"initial_residual_l2"`
	FinalResidualL2          float64   `json:"final_residual_l2"`
	ResidualReductionRatio   float64   `json:"residual_reduction_ratio"`
	AverageConvergenceFactor float64   `json:"average_convergence_factor"`
	ResidualHistory          []float64 `json:"residual_history"`
	ManufacturedL2Error      float64   `json:"manufactured_l2_error"`
	ManufacturedLInfError    float64   `json:"manufactured_linf_error"`
	CenterValue              float64   `json:"center_value"`
	CenterlineSlice          []float64 `json:"centerline_slice"`
}

// SolveEllipticMultigrid2D solves -Laplacian(u) + kappa*u = f on [0,1]^2 with homogeneous Dirichlet
// boundary conditions using a dyadic Geometric Multigrid hierarchy (Red-Black Gauss-Seidel smoother,
// 9-point full-weighting restriction I_h^{2h}, and bilinear prolongation I_{2h}^h).
func SolveEllipticMultigrid2D(req MultigridRequest) (MultigridResult, error) {
	L := req.Levels
	if L == 0 {
		L = 5 // 33x33 grid by default
	}
	if L < 2 || L > 8 {
		return MultigridResult{}, fmt.Errorf("multigrid: levels must be in [2, 8]")
	}
	cycleType := strings.ToUpper(strings.TrimSpace(req.CycleType))
	if cycleType == "" {
		cycleType = "V"
	}
	if cycleType != "V" && cycleType != "W" {
		return MultigridResult{}, fmt.Errorf("multigrid: unsupported cycle_type %q (use V or W)", req.CycleType)
	}
	maxCycles := req.MaxCycles
	if maxCycles <= 0 {
		maxCycles = 12
	}
	if maxCycles > 200 {
		maxCycles = 200
	}
	nu1 := req.PreSmooth
	if nu1 <= 0 {
		nu1 = 2
	}
	nu2 := req.PostSmooth
	if nu2 <= 0 {
		nu2 = 2
	}
	kappa := req.HelmholtzKappa
	if kappa < 0 {
		return MultigridResult{}, fmt.Errorf("multigrid: helmholtz_kappa must be non-negative")
	}
	mx := req.ModeX
	if mx <= 0 {
		mx = 1
	}
	my := req.ModeY
	if my <= 0 {
		my = 1
	}
	tol := req.Tolerance
	if tol <= 0 {
		tol = 1e-10
	}

	// Level l in [0..L-1]: grid has N_l = 2^{l+1} + 1 points per dimension (l=0 is 3x3 with 1 interior node)
	u := make([][]float64, L)
	f := make([][]float64, L)
	r := make([][]float64, L)
	nGrid := make([]int, L)
	hGrid := make([]float64, L)

	for l := 0; l < L; l++ {
		nl := (1 << uint(l+1)) + 1
		nGrid[l] = nl
		hGrid[l] = 1.0 / float64(nl-1)
		u[l] = make([]float64, nl*nl)
		f[l] = make([]float64, nl*nl)
		r[l] = make([]float64, nl*nl)
	}

	finest := L - 1
	nf := nGrid[finest]
	hf := hGrid[finest]
	eigVal := float64(mx*mx+my*my)*math.Pi*math.Pi + kappa

	for j := 1; j < nf-1; j++ {
		y := float64(j) * hf
		sy := math.Sin(float64(my) * math.Pi * y)
		for i := 1; i < nf-1; i++ {
			x := float64(i) * hf
			sx := math.Sin(float64(mx) * math.Pi * x)
			f[finest][j*nf+i] = eigVal * sx * sy
		}
	}

	// Red-Black Gauss-Seidel smoother on level l
	smoothRBGS := func(l, sweeps int) {
		nl := nGrid[l]
		hl := hGrid[l]
		h2 := hl * hl
		diag := 4.0 + kappa*h2
		ul := u[l]
		fl := f[l]
		for sw := 0; sw < sweeps; sw++ {
			for color := 0; color < 2; color++ {
				for j := 1; j < nl-1; j++ {
					row := j * nl
					for i := 1; i < nl-1; i++ {
						if (i+j)&1 != color {
							continue
						}
						idx := row + i
						sumN := ul[idx-1] + ul[idx+1] + ul[idx-nl] + ul[idx+nl]
						ul[idx] = (h2*fl[idx] + sumN) / diag
					}
				}
			}
		}
	}

	// Compute residual r[l] = f[l] - A_l u[l] and return its discrete L2 norm
	computeResidual := func(l int) float64 {
		nl := nGrid[l]
		hl := hGrid[l]
		invH2 := 1.0 / (hl * hl)
		ul := u[l]
		fl := f[l]
		rl := r[l]
		sumSq := 0.0
		for j := 1; j < nl-1; j++ {
			row := j * nl
			for i := 1; i < nl-1; i++ {
				idx := row + i
				au := (4.0*ul[idx]-ul[idx-1]-ul[idx+1]-ul[idx-nl]-ul[idx+nl])*invH2 + kappa*ul[idx]
				res := fl[idx] - au
				rl[idx] = res
				sumSq += res * res
			}
		}
		return math.Sqrt(sumSq * hl * hl)
	}

	// 9-point Full-Weighting Restriction: f[l-1] = I_h^{2h} r[l]
	restrictFullWeighting := func(l int) {
		nfine := nGrid[l]
		ncoarse := nGrid[l-1]
		rf := r[l]
		fc := f[l-1]
		uc := u[l-1]
		for i := range uc {
			uc[i] = 0
			fc[i] = 0
		}
		for jc := 1; jc < ncoarse-1; jc++ {
			jf := 2 * jc
			for ic := 1; ic < ncoarse-1; ic++ {
				ifine := 2 * ic
				center := jf*nfine + ifine
				val := 4.0 * rf[center]
				val += 2.0 * (rf[center-1] + rf[center+1] + rf[center-nfine] + rf[center+nfine])
				val += rf[center-nfine-1] + rf[center-nfine+1] + rf[center+nfine-1] + rf[center+nfine+1]
				fc[jc*ncoarse+ic] = val / 16.0
			}
		}
	}

	// Bilinear Prolongation: u[l] += I_{2h}^h u[l-1]
	prolongateBilinear := func(l int) {
		nfine := nGrid[l]
		ncoarse := nGrid[l-1]
		uf := u[l]
		uc := u[l-1]
		for jc := 0; jc < ncoarse-1; jc++ {
			jf := 2 * jc
			for ic := 0; ic < ncoarse-1; ic++ {
				ifine := 2 * ic
				c00 := uc[jc*ncoarse+ic]
				c10 := uc[jc*ncoarse+ic+1]
				c01 := uc[(jc+1)*ncoarse+ic]
				c11 := uc[(jc+1)*ncoarse+ic+1]

				if jf > 0 && jf < nfine-1 && ifine > 0 && ifine < nfine-1 {
					uf[jf*nfine+ifine] += c00
				}
				if jf > 0 && jf < nfine-1 && ifine+1 < nfine-1 {
					uf[jf*nfine+ifine+1] += 0.5 * (c00 + c10)
				}
				if jf+1 < nfine-1 && ifine > 0 && ifine < nfine-1 {
					uf[(jf+1)*nfine+ifine] += 0.5 * (c00 + c01)
				}
				if jf+1 < nfine-1 && ifine+1 < nfine-1 {
					uf[(jf+1)*nfine+ifine+1] += 0.25 * (c00 + c10 + c01 + c11)
				}
			}
		}
	}

	var mgCycle func(l int)
	mgCycle = func(l int) {
		if l == 0 {
			// Exact solve on coarsest 3x3 grid (1 interior unknown at (1,1))
			h0 := hGrid[0]
			h2 := h0 * h0
			u[0][1*3+1] = (h2 * f[0][1*3+1]) / (4.0 + kappa*h2)
			return
		}
		smoothRBGS(l, nu1)
		_ = computeResidual(l)
		restrictFullWeighting(l)
		mgCycle(l - 1)
		if cycleType == "W" && l-1 > 0 {
			mgCycle(l - 1)
		}
		prolongateBilinear(l)
		smoothRBGS(l, nu2)
	}

	resHist := make([]float64, 0, maxCycles+1)
	initRes := computeResidual(finest)
	resHist = append(resHist, initRes)

	converged := false
	cycles := 0
	for c := 1; c <= maxCycles; c++ {
		cycles = c
		mgCycle(finest)
		curRes := computeResidual(finest)
		resHist = append(resHist, curRes)
		if curRes <= tol || (initRes > 0 && curRes/initRes <= tol) {
			converged = true
			break
		}
	}

	finalRes := resHist[len(resHist)-1]
	ratio := 0.0
	avgFactor := 0.0
	if initRes > 0 {
		ratio = finalRes / initRes
		if cycles > 0 && ratio > 0 {
			avgFactor = math.Pow(ratio, 1.0/float64(cycles))
		}
	}

	// Compute manufactured L2 and LInf error against exact u(x,y) = sin(mx*pi*x)*sin(my*pi*y)
	errSq := 0.0
	errInf := 0.0
	uf := u[finest]
	for j := 0; j < nf; j++ {
		y := float64(j) * hf
		sy := math.Sin(float64(my) * math.Pi * y)
		for i := 0; i < nf; i++ {
			x := float64(i) * hf
			exact := math.Sin(float64(mx)*math.Pi*x) * sy
			diff := math.Abs(uf[j*nf+i] - exact)
			errSq += diff * diff
			if diff > errInf {
				errInf = diff
			}
		}
	}
	errL2 := math.Sqrt(errSq * hf * hf)

	mid := nf / 2
	centerVal := uf[mid*nf+mid]
	centerSlice := make([]float64, nf)
	for i := 0; i < nf; i++ {
		centerSlice[i] = uf[mid*nf+i]
	}

	return MultigridResult{
		Levels:                   L,
		FinestGridSize:           nf,
		CycleType:                cycleType,
		CyclesExecuted:           cycles,
		Converged:                converged,
		InitialResidualL2:        initRes,
		FinalResidualL2:          finalRes,
		ResidualReductionRatio:   ratio,
		AverageConvergenceFactor: avgFactor,
		ResidualHistory:          resHist,
		ManufacturedL2Error:      errL2,
		ManufacturedLInfError:    errInf,
		CenterValue:              centerVal,
		CenterlineSlice:          centerSlice,
	}, nil
}
