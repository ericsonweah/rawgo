package sinkhorn

import (
	"fmt"
	"math"
)

// JKOFlowRequest configures a discrete Jordan-Kinderlehrer-Otto (JKO, 1998) variational
// Wasserstein-2 proximal gradient flow on the probability simplex Delta_N:
//
//	rho_{k+1} = argmin_{rho in Delta_N} { (1 / (2*tau)) * W_{2,eps}^2(rho, rho_k) + F(rho) }
//
// where the free-energy functional F(rho) combines linear confinement, Boltzmann entropy
// relative to reference measure w, and nonlocal McKean-Vlasov interaction:
//
//	F(rho) = sum_i V_i rho_i + D * sum_i rho_i log(rho_i / w_i) + 0.5 * sum_{i,j} rho_i W_{ij} rho_j.
//
// Using Feydy-Sejourne debiased Sinkhorn divergence S_eps(rho, rho_k) inside Peyre's (2015)
// log-domain proximal Sinkhorn scaling eliminates O(eps/tau) entropic temperature bias and
// small-eps mass freezing, guaranteeing both strict step-by-step free-energy dissipation
// F(rho_{k+1}) <= F(rho_k) and convergence to the exact discrete Gibbs-Boltzmann / McKean-Vlasov
// equilibrium rho_inf(x_i) proportional to w_i * exp(-(V_i + (W*rho_inf)_i) / D).
type JKOFlowRequest struct {
	Points             [][]float64 `json:"points,omitempty"`              // N x d support coordinates x_i (used when CostMatrix is empty)
	CostMatrix         [][]float64 `json:"cost_matrix,omitempty"`         // Optional explicit N x N squared-distance matrix C_{ij} = ||x_i - x_j||_2^2
	InitialDensity     []float64   `json:"initial_density"`               // Initial histogram rho_0 in Delta_N (sum_i rho_{0,i} = 1, rho_{0,i} > 0)
	ReferenceMeasure   []float64   `json:"reference_measure,omitempty"`   // Optional positive reference weights w_i (defaults to uniform 1/N)
	Potential          []float64   `json:"potential,omitempty"`           // Optional external potential V_i = V(x_i)
	DiffusionD         float64     `json:"diffusion_d"`                   // Thermal diffusion coefficient D = beta^{-1} >= 0
	InteractionKernel  [][]float64 `json:"interaction_kernel,omitempty"`  // Optional symmetric N x N McKean-Vlasov kernel W_{ij} = W(x_i - x_j)
	Tau                float64     `json:"tau"`                           // JKO proximal time-step tau > 0
	NumSteps           int         `json:"num_steps"`                     // Number of JKO steps K >= 1
	Epsilon            float64     `json:"epsilon"`                       // Entropic regularization parameter eps > 0
	MaxInnerIterations int         `json:"max_inner_iterations,omitempty"`// Max proximal Sinkhorn iterations per outer Picard step (default 200)
	MaxOuterIterations int         `json:"max_outer_iterations,omitempty"`// Max outer Picard/debiasing iterations per JKO step (default 35)
	Tolerance          float64     `json:"tolerance,omitempty"`           // Convergence tolerance (default 1e-10)
}

// JKOFlowResult reports the discrete Wasserstein gradient-flow trajectory, monotone free-energy
// dissipation trace, step-wise W_{2,eps}^2 distances, mass-conservation error, and L1 distance
// to the exact Gibbs-Boltzmann / McKean-Vlasov equilibrium.
type JKOFlowResult struct {
	SupportSize             int         `json:"support_size"`
	NumSteps                int         `json:"num_steps"`
	Tau                     float64     `json:"tau"`
	Epsilon                 float64     `json:"epsilon"`
	Snapshots               [][]float64 `json:"snapshots"`
	FinalDensity            []float64   `json:"final_density"`
	StationaryGibbsDensity  []float64   `json:"stationary_gibbs_density,omitempty"`
	FreeEnergyTrace         []float64   `json:"free_energy_trace"`
	StepW2Squared           []float64   `json:"step_w2_squared"`
	MassConservationMaxErr  float64     `json:"mass_conservation_max_err"`
	FreeEnergyMonotone      bool        `json:"free_energy_monotone"`
	StationaryGibbsL1Error  float64     `json:"stationary_gibbs_l1_error"`
	TotalSinkhornIterations int         `json:"total_sinkhorn_iterations"`
}

func buildJKOCostMatrix(req JKOFlowRequest, n int) ([][]float64, error) {
	if len(req.CostMatrix) > 0 {
		if len(req.CostMatrix) != n {
			return nil, fmt.Errorf("sinkhorn: jko cost_matrix row count %d != %d", len(req.CostMatrix), n)
		}
		c := make([][]float64, n)
		for i := 0; i < n; i++ {
			if len(req.CostMatrix[i]) != n {
				return nil, fmt.Errorf("sinkhorn: jko cost_matrix row %d length %d != %d", i, len(req.CostMatrix[i]), n)
			}
			c[i] = make([]float64, n)
			for j := 0; j < n; j++ {
				v := req.CostMatrix[i][j]
				if v < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
					return nil, fmt.Errorf("sinkhorn: invalid jko cost C[%d][%d]=%v", i, j, v)
				}
				c[i][j] = v
			}
		}
		for i := 0; i < n; i++ {
			if math.Abs(c[i][i]) > 1e-12 {
				return nil, fmt.Errorf("sinkhorn: jko cost_matrix diagonal C[%d][%d]=%v must be 0", i, i, c[i][i])
			}
			for j := i + 1; j < n; j++ {
				sym := 0.5 * (c[i][j] + c[j][i])
				c[i][j] = sym
				c[j][i] = sym
			}
		}
		return c, nil
	}

	if len(req.Points) != n {
		return nil, fmt.Errorf("sinkhorn: jko requires either cost_matrix or points of length %d (got %d)", n, len(req.Points))
	}
	dim := len(req.Points[0])
	if dim == 0 {
		return nil, fmt.Errorf("sinkhorn: jko points have zero dimension")
	}
	for i := 0; i < n; i++ {
		if len(req.Points[i]) != dim {
			return nil, fmt.Errorf("sinkhorn: jko point %d dimension %d != %d", i, len(req.Points[i]), dim)
		}
		for d := 0; d < dim; d++ {
			if math.IsNaN(req.Points[i][d]) || math.IsInf(req.Points[i][d], 0) {
				return nil, fmt.Errorf("sinkhorn: invalid coordinate at point %d", i)
			}
		}
	}
	c := make([][]float64, n)
	for i := 0; i < n; i++ {
		c[i] = make([]float64, n)
	}
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			distSq := 0.0
			for d := 0; d < dim; d++ {
				diff := req.Points[i][d] - req.Points[j][d]
				distSq += diff * diff
			}
			c[i][j] = distSq
			c[j][i] = distSq
		}
	}
	return c, nil
}

func evalJKOFreeEnergy(rho, logW, pot []float64, diffD float64, interW [][]float64) float64 {
	n := len(rho)
	energy := 0.0
	for i := 0; i < n; i++ {
		ri := rho[i]
		if ri <= 0 {
			continue
		}
		energy += pot[i] * ri
		if diffD > 0 {
			energy += diffD * ri * (math.Log(ri) - logW[i])
		}
	}
	if len(interW) == n {
		inter := 0.0
		for i := 0; i < n; i++ {
			wi := interW[i]
			acc := 0.0
			for j := 0; j < n; j++ {
				acc += wi[j] * rho[j]
			}
			inter += rho[i] * acc
		}
		energy += 0.5 * inter
	}
	return energy
}

func jkoLogSumExp(vals []float64) float64 {
	if len(vals) == 0 {
		return math.Inf(-1)
	}
	maxV := vals[0]
	for i := 1; i < len(vals); i++ {
		if vals[i] > maxV {
			maxV = vals[i]
		}
	}
	if math.IsInf(maxV, -1) {
		return math.Inf(-1)
	}
	sum := 0.0
	for i := 0; i < len(vals); i++ {
		if d := vals[i] - maxV; d >= -38.0 {
			sum += math.Exp(d)
		}
	}
	return maxV + math.Log(sum)
}

func solveJKOSymmetricSelfOT(rho, negCostOverEps []float64, eps float64, warmF, logRho, buf []float64, maxIter int, tol float64) (float64, int) {
	n := len(rho)
	for i := 0; i < n; i++ {
		logRho[i] = math.Log(math.Max(rho[i], 1e-300))
	}
	iters := 0
	for it := 1; it <= maxIter; it++ {
		iters = it
		maxDiff := 0.0
		for i := 0; i < n; i++ {
			rowOff := i * n
			for j := 0; j < n; j++ {
				buf[j] = logRho[j] + warmF[j]/eps + negCostOverEps[rowOff+j]
			}
			target := -eps * jkoLogSumExp(buf)
			next := 0.5 * (warmF[i] + target)
			if d := math.Abs(next - warmF[i]); d > maxDiff {
				maxDiff = d
			}
			warmF[i] = next
		}
		if maxDiff <= tol {
			break
		}
	}
	dual := 0.0
	for i := 0; i < n; i++ {
		dual += 2.0 * warmF[i] * rho[i]
	}
	return dual, iters
}

func solveJKOCrossOT(rho, logRhoK, negCostOverEps []float64, eps float64, f, g, logRho, buf []float64, maxIter int, tol float64) (float64, int) {
	n := len(rho)
	for i := 0; i < n; i++ {
		logRho[i] = math.Log(math.Max(rho[i], 1e-300))
	}
	iters := 0
	for it := 1; it <= maxIter; it++ {
		iters = it
		maxDiff := 0.0
		for i := 0; i < n; i++ {
			rowOff := i * n
			for j := 0; j < n; j++ {
				buf[j] = logRhoK[j] + g[j]/eps + negCostOverEps[rowOff+j]
			}
			nfi := -eps * jkoLogSumExp(buf)
			if d := math.Abs(nfi - f[i]); d > maxDiff {
				maxDiff = d
			}
			f[i] = nfi
		}
		for j := 0; j < n; j++ {
			for i := 0; i < n; i++ {
				buf[i] = logRho[i] + f[i]/eps + negCostOverEps[i*n+j]
			}
			ngj := -eps * jkoLogSumExp(buf)
			if d := math.Abs(ngj - g[j]); d > maxDiff {
				maxDiff = d
			}
			g[j] = ngj
		}
		if maxDiff <= tol {
			break
		}
	}
	otVal := 0.0
	for i := 0; i < n; i++ {
		otVal += f[i] * rho[i]
	}
	for j := 0; j < n; j++ {
		otVal += g[j] * math.Exp(logRhoK[j])
	}
	return otVal, iters
}

func computeStationaryGibbs(logW, pot []float64, diffD float64, interW [][]float64, initRho []float64) []float64 {
	n := len(logW)
	if diffD <= 0 {
		return nil
	}
	logits := make([]float64, n)
	out := make([]float64, n)
	if len(interW) == 0 {
		for i := 0; i < n; i++ {
			logits[i] = logW[i] - pot[i]/diffD
		}
		z := logSumExp(logits)
		for i := 0; i < n; i++ {
			out[i] = math.Exp(logits[i] - z)
		}
		return out
	}

	copy(out, initRho)
	next := make([]float64, n)
	for it := 0; it < 300; it++ {
		for i := 0; i < n; i++ {
			wRho := 0.0
			wi := interW[i]
			for j := 0; j < n; j++ {
				wRho += wi[j] * out[j]
			}
			logits[i] = logW[i] - (pot[i]+wRho)/diffD
		}
		z := logSumExp(logits)
		diff := 0.0
		for i := 0; i < n; i++ {
			next[i] = math.Exp(logits[i] - z)
			updated := 0.5*out[i] + 0.5*next[i]
			diff += math.Abs(updated - out[i])
			out[i] = updated
		}
		if diff <= 1e-13 {
			break
		}
	}
	sum := 0.0
	for _, v := range out {
		sum += v
	}
	for i := range out {
		out[i] /= sum
	}
	return out
}

// SolveJKOWassersteinFlow integrates a discrete Wasserstein-2 gradient flow over NumSteps JKO
// variational steps using Peyre's closed-form log-domain proximal Sinkhorn scaling coupled with
// Feydy-Sejourne Sinkhorn-divergence debiasing and Picard interaction linearization.
func SolveJKOWassersteinFlow(req JKOFlowRequest) (JKOFlowResult, error) {
	rho0, err := normalizeSimplex(req.InitialDensity)
	if err != nil {
		return JKOFlowResult{}, fmt.Errorf("sinkhorn: invalid initial_density: %w", err)
	}
	n := len(rho0)
	if req.Tau <= 0 || math.IsNaN(req.Tau) || math.IsInf(req.Tau, 0) {
		return JKOFlowResult{}, fmt.Errorf("sinkhorn: jko tau must be > 0 (got %v)", req.Tau)
	}
	if req.NumSteps <= 0 {
		return JKOFlowResult{}, fmt.Errorf("sinkhorn: jko num_steps must be >= 1 (got %d)", req.NumSteps)
	}
	if req.DiffusionD < 0 || math.IsNaN(req.DiffusionD) || math.IsInf(req.DiffusionD, 0) {
		return JKOFlowResult{}, fmt.Errorf("sinkhorn: jko diffusion_d must be >= 0 (got %v)", req.DiffusionD)
	}
	eps := req.Epsilon
	if eps <= 0 || math.IsNaN(eps) || math.IsInf(eps, 0) {
		return JKOFlowResult{}, fmt.Errorf("sinkhorn: jko epsilon must be > 0 (got %v)", req.Epsilon)
	}

	cost, err := buildJKOCostMatrix(req, n)
	if err != nil {
		return JKOFlowResult{}, err
	}

	w := make([]float64, n)
	if len(req.ReferenceMeasure) > 0 {
		if len(req.ReferenceMeasure) != n {
			return JKOFlowResult{}, fmt.Errorf("sinkhorn: reference_measure length %d != %d", len(req.ReferenceMeasure), n)
		}
		nw, wErr := normalizeSimplex(req.ReferenceMeasure)
		if wErr != nil {
			return JKOFlowResult{}, fmt.Errorf("sinkhorn: invalid reference_measure: %w", wErr)
		}
		w = nw
	} else {
		invN := 1.0 / float64(n)
		for i := 0; i < n; i++ {
			w[i] = invN
		}
	}
	logW := make([]float64, n)
	for i := 0; i < n; i++ {
		logW[i] = math.Log(w[i])
	}

	pot := make([]float64, n)
	if len(req.Potential) > 0 {
		if len(req.Potential) != n {
			return JKOFlowResult{}, fmt.Errorf("sinkhorn: potential length %d != %d", len(req.Potential), n)
		}
		for i, v := range req.Potential {
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return JKOFlowResult{}, fmt.Errorf("sinkhorn: invalid potential V[%d]=%v", i, v)
			}
			pot[i] = v
		}
	}

	var interW [][]float64
	if len(req.InteractionKernel) > 0 {
		if len(req.InteractionKernel) != n {
			return JKOFlowResult{}, fmt.Errorf("sinkhorn: interaction_kernel row count %d != %d", len(req.InteractionKernel), n)
		}
		interW = make([][]float64, n)
		for i := 0; i < n; i++ {
			if len(req.InteractionKernel[i]) != n {
				return JKOFlowResult{}, fmt.Errorf("sinkhorn: interaction_kernel row %d length %d != %d", i, len(req.InteractionKernel[i]), n)
			}
			interW[i] = make([]float64, n)
			copy(interW[i], req.InteractionKernel[i])
		}
		for i := 0; i < n; i++ {
			for j := i + 1; j < n; j++ {
				for _, v := range [2]float64{interW[i][j], interW[j][i]} {
					if math.IsNaN(v) || math.IsInf(v, 0) {
						return JKOFlowResult{}, fmt.Errorf("sinkhorn: invalid interaction_kernel entry")
					}
				}
				sym := 0.5 * (interW[i][j] + interW[j][i])
				interW[i][j] = sym
				interW[j][i] = sym
			}
		}
	}

	maxInner := req.MaxInnerIterations
	if maxInner <= 0 {
		maxInner = 200
	}
	maxOuter := req.MaxOuterIterations
	if maxOuter <= 0 {
		maxOuter = 35
	}
	tol := req.Tolerance
	if tol <= 0 {
		tol = 1e-10
	}
	innerTol := math.Min(tol*0.1, 1e-12)

	negCostOverEps := make([]float64, n*n)
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			negCostOverEps[i*n+j] = -cost[i][j] / eps
		}
	}

	tau := req.Tau
	diffD := req.DiffusionD
	eta := eps / (2.0 * tau)
	etaPlusD := eta + diffD
	// Peyre (2015) exact log-domain proximal Sinkhorn power/damping exponent:
	//   gamma = (eps / (2*tau)) / (eps / (2*tau) + D) in (0, 1].
	gamma := eta / etaPlusD
	oneMinusGamma := diffD / etaPlusD

	snapshots := make([][]float64, req.NumSteps+1)
	freeEnergy := make([]float64, req.NumSteps+1)
	stepW2Sq := make([]float64, req.NumSteps)

	rhoK := make([]float64, n)
	copy(rhoK, rho0)
	snapshots[0] = append([]float64(nil), rhoK...)
	freeEnergy[0] = evalJKOFreeEnergy(rhoK, logW, pot, diffD, interW)

	massSum0 := 0.0
	for _, v := range rhoK {
		massSum0 += v
	}
	maxMassErr := math.Abs(massSum0 - 1.0)
	monotoneOK := true
	totalSinkhornIters := 0

	// Preallocated work buffers across all JKO steps.
	logRhoK := make([]float64, n)
	logRhoScratch := make([]float64, n)
	fSymK := make([]float64, n)
	fSymCurr := make([]float64, n)
	fSymCand := make([]float64, n)
	vEff := make([]float64, n)
	alphaOverEta := make([]float64, n)
	psiOverEta := make([]float64, n)
	logS := make([]float64, n)
	zGauge := make([]float64, n)
	buf := make([]float64, n)
	rhoCurr := make([]float64, n)
	rhoTilde := make([]float64, n)
	rhoCand := make([]float64, n)
	fCross := make([]float64, n)
	gCross := make([]float64, n)

	for step := 0; step < req.NumSteps; step++ {
		for i := 0; i < n; i++ {
			logRhoK[i] = math.Log(math.Max(rhoK[i], 1e-300))
		}
		otKK, symIt := solveJKOSymmetricSelfOT(rhoK, negCostOverEps, eps, fSymK, logRhoScratch, buf, maxInner, innerTol)
		totalSinkhornIters += symIt

		copy(rhoCurr, rhoK)
		copy(fSymCurr, fSymK)
		jObjCurr := freeEnergy[step] // Since S_eps(rho_k, rho_k) == 0 identically.
		stepDivCurr := 0.0

		// Warm-start inner dual psiOverEta from symmetric potential of rho_k.
		for j := 0; j < n; j++ {
			psiOverEta[j] = fSymK[j] / eps
		}

		prevMove := 1.0
		for outer := 0; outer < maxOuter; outer++ {
			curInnerTol := math.Max(innerTol, math.Min(1e-9, prevMove*1e-5))
			// Linearize nonlocal interaction + debiased entropic self-terms around rhoCurr:
			//   vEff_i = V_i + (W*rhoCurr)_i - eta*log(rhoCurr_i / w_i) - (1/(2*tau)) * f^{sym}_i(rhoCurr).
			for i := 0; i < n; i++ {
				wRho := 0.0
				if len(interW) == n {
					wi := interW[i]
					for j := 0; j < n; j++ {
						wRho += wi[j] * rhoCurr[j]
					}
				}
				logRatio := math.Log(math.Max(rhoCurr[i], 1e-300)) - logW[i]
				vEff[i] = pot[i] + wRho - eta*logRatio - fSymCurr[i]/(2.0*tau)
			}

			// Solve Peyre's closed-form log-domain proximal Sinkhorn scaling with gauge projection:
			//   Step A: logS_i = LSE_j(log rho_{k,j} + psi_j/eta - C_{ij}/eps)
			//           alpha_i/eta = -vEff_i/(eta + D) - (1 - gamma) * logS_i
			//   Step B: psi_j/eta   = -LSE_i(log w_i + alpha_i/eta - C_{ij}/eps)
			innerIters := 0
			for it := 1; it <= maxInner; it++ {
				innerIters = it
				for i := 0; i < n; i++ {
					rowOff := i * n
					for j := 0; j < n; j++ {
						buf[j] = logRhoK[j] + psiOverEta[j] + negCostOverEps[rowOff+j]
					}
					logS[i] = jkoLogSumExp(buf)
					zGauge[i] = logW[i] + gamma*logS[i] - vEff[i]/etaPlusD
				}
				// Exact constant-mode gauge projection ensuring sum_i exp(zGauge_i - Z) == 1 in 1 step.
				zNorm := jkoLogSumExp(zGauge)
				shift := zNorm / gamma
				for j := 0; j < n; j++ {
					psiOverEta[j] -= shift
				}
				for i := 0; i < n; i++ {
					logS[i] -= shift
					alphaOverEta[i] = -vEff[i]/etaPlusD - oneMinusGamma*logS[i]
				}

				maxPsiDiff := 0.0
				for j := 0; j < n; j++ {
					for i := 0; i < n; i++ {
						buf[i] = logW[i] + alphaOverEta[i] + negCostOverEps[i*n+j]
					}
					newPsi := -jkoLogSumExp(buf)
					if d := math.Abs(newPsi - psiOverEta[j]); d > maxPsiDiff {
						maxPsiDiff = d
					}
					psiOverEta[j] = newPsi
				}
				if maxPsiDiff <= curInnerTol {
					break
				}
			}
			totalSinkhornIters += innerIters

			// Extract rhoTilde_i = sum_j pi_{ij}; since Step B enforces sum_i pi_{ij} = rho_{k,j},
			// total mass sum_i rhoTilde_i == sum_j rho_{k,j} == 1 to machine precision!
			for i := 0; i < n; i++ {
				rowOff := i * n
				for j := 0; j < n; j++ {
					buf[j] = logW[i] + alphaOverEta[i] + psiOverEta[j] + negCostOverEps[rowOff+j] + logRhoK[j]
				}
				rhoTilde[i] = math.Exp(jkoLogSumExp(buf))
			}

			// At theta = 1, pi is already the unique optimal coupling of OT_eps(rhoTilde, rho_k)!
			otTildeK := 0.0
			for i := 0; i < n; i++ {
				logRT := math.Log(math.Max(rhoTilde[i], 1e-300))
				fi := eps * (logW[i] + alphaOverEta[i] - logRT)
				otTildeK += fi * rhoTilde[i]
			}
			for j := 0; j < n; j++ {
				gj := eps * psiOverEta[j]
				otTildeK += gj * rhoK[j]
			}

			copy(fSymCand, fSymCurr)
			otTildeSelf, symIt2 := solveJKOSymmetricSelfOT(rhoTilde, negCostOverEps, eps, fSymCand, logRhoScratch, buf, maxInner, curInnerTol)
			totalSinkhornIters += symIt2

			divTilde := otTildeK - 0.5*otTildeSelf - 0.5*otKK
			if divTilde < 0 && divTilde > -1e-11 {
				divTilde = 0
			}
			feTilde := evalJKOFreeEnergy(rhoTilde, logW, pot, diffD, interW)
			jObjTilde := divTilde/(2.0*tau) + feTilde

			accepted := false
			l1Move := 0.0
			if jObjTilde <= jObjCurr+1e-13 {
				for i := 0; i < n; i++ {
					l1Move += math.Abs(rhoTilde[i] - rhoCurr[i])
				}
				copy(rhoCurr, rhoTilde)
				copy(fSymCurr, fSymCand)
				jObjCurr = jObjTilde
				stepDivCurr = divTilde
				accepted = true
			} else {
				// Convex-combination backtracking line search guarantees monotone J_k descent
				// even under strongly attractive non-convex McKean-Vlasov interactions W.
				theta := 0.5
				for ls := 0; ls < 10; ls++ {
					candSum := 0.0
					for i := 0; i < n; i++ {
						rhoCand[i] = (1.0-theta)*rhoCurr[i] + theta*rhoTilde[i]
						candSum += rhoCand[i]
					}
					for i := 0; i < n; i++ {
						rhoCand[i] /= candSum
					}
					otCK, cIt := solveJKOCrossOT(rhoCand, logRhoK, negCostOverEps, eps, fCross, gCross, logRhoScratch, buf, maxInner, innerTol)
					copy(fSymCand, fSymCurr)
					otCSelf, sIt := solveJKOSymmetricSelfOT(rhoCand, negCostOverEps, eps, fSymCand, logRhoScratch, buf, maxInner, innerTol)
					totalSinkhornIters += cIt + sIt

					divCand := otCK - 0.5*otCSelf - 0.5*otKK
					if divCand < 0 && divCand > -1e-11 {
						divCand = 0
					}
					feCand := evalJKOFreeEnergy(rhoCand, logW, pot, diffD, interW)
					jObjCand := divCand/(2.0*tau) + feCand
					if jObjCand <= jObjCurr+1e-13 {
						for i := 0; i < n; i++ {
							l1Move += math.Abs(rhoCand[i] - rhoCurr[i])
						}
						copy(rhoCurr, rhoCand)
						copy(fSymCurr, fSymCand)
						jObjCurr = jObjCand
						stepDivCurr = divCand
						accepted = true
						break
					}
					theta *= 0.5
				}
			}

			if !accepted || (l1Move <= tol && curInnerTol <= innerTol*1.01) {
				break
			}
			prevMove = l1Move
		}

		copy(rhoK, rhoCurr)
		copy(fSymK, fSymCurr)

		massSum := 0.0
		for _, v := range rhoK {
			massSum += v
		}
		if mErr := math.Abs(massSum - 1.0); mErr > maxMassErr {
			maxMassErr = mErr
		}

		feNext := evalJKOFreeEnergy(rhoK, logW, pot, diffD, interW)
		if feNext > freeEnergy[step]+1e-10 {
			monotoneOK = false
		}
		snapshots[step+1] = append([]float64(nil), rhoK...)
		freeEnergy[step+1] = feNext
		stepW2Sq[step] = math.Max(stepDivCurr, 0)
	}

	gibbs := computeStationaryGibbs(logW, pot, diffD, interW, rhoK)
	gibbsL1Err := 0.0
	if len(gibbs) == n {
		for i := 0; i < n; i++ {
			gibbsL1Err += math.Abs(rhoK[i] - gibbs[i])
		}
	}

	return JKOFlowResult{
		SupportSize:             n,
		NumSteps:                req.NumSteps,
		Tau:                     tau,
		Epsilon:                 eps,
		Snapshots:               snapshots,
		FinalDensity:            append([]float64(nil), rhoK...),
		StationaryGibbsDensity:  gibbs,
		FreeEnergyTrace:         freeEnergy,
		StepW2Squared:           stepW2Sq,
		MassConservationMaxErr:  maxMassErr,
		FreeEnergyMonotone:      monotoneOK,
		StationaryGibbsL1Error:  gibbsL1Err,
		TotalSinkhornIterations: totalSinkhornIters,
	}, nil
}
