package scicomp

import (
	"context"
	"fmt"
	"math"

	"github.com/ericsonweah/rawgo/primitives/fem"
	"github.com/ericsonweah/rawgo/primitives/sde"
)

// DEC3DRoughSDERequest configures the Wave 5 3D Tetrahedral Discrete Exterior Calculus
// (hollow cavity shell beta_2 == 1 harmonic 2-form decomposition) + Lyons Rough Differential
// Equations pure Levy-area convergence + exact Cholesky Fractional Brownian Motion & Rough Bergomi pipeline.
type DEC3DRoughSDERequest struct {
	ShellSubdivisions int     `json:"shell_subdivisions,omitempty"`
	Hurst             float64 `json:"hurst,omitempty"`
	Horizon           float64 `json:"horizon,omitempty"`
	FBMSteps          int     `json:"fbm_steps,omitempty"`
	FBMPaths          int     `json:"fbm_paths,omitempty"`
	BergomiSteps      int     `json:"bergomi_steps,omitempty"`
	BergomiPairs      int     `json:"bergomi_pairs,omitempty"`
	Seed              uint64  `json:"seed,omitempty"`
}

// DEC3DRoughSDEResult reports the verified 3D DEC harmonic cavity 2-form invariants,
// Lyons pure Levy-area RDE convergence, and fBM / Rough Bergomi volatility skew diagnostics.
type DEC3DRoughSDEResult struct {
	Betti0                      int                               `json:"betti0"`
	Betti1                      int                               `json:"betti1"`
	Betti2                      int                               `json:"betti2"`
	Betti3                      int                               `json:"betti3"`
	NumVertices                 int                               `json:"num_vertices"`
	NumTetrahedra               int                               `json:"num_tetrahedra"`
	Hodge2FormCertified         bool                              `json:"hodge_2form_certified"`
	Harmonic2FormEnergySq       float64                           `json:"harmonic_2form_energy_sq"`
	InnerCavityHarmonicFlux     float64                           `json:"inner_cavity_harmonic_flux"`
	Hodge2FormReconstructMaxErr float64                           `json:"hodge_2form_reconstruct_max_err"`
	RDEPureLevyArea             sde.PureLevyAreaConvergenceReport `json:"rde_pure_levy_area"`
	FBMEmpiricalHurst           float64                           `json:"fbm_empirical_hurst"`
	FBMTerminalVarEmpirical     float64                           `json:"fbm_terminal_var_empirical"`
	FBMTerminalVarExact         float64                           `json:"fbm_terminal_var_exact"`
	RoughBergomi                sde.RoughBergomiResult            `json:"rough_bergomi"`
	AllCertified                bool                              `json:"all_certified"`
}

// RunDEC3DRoughSDEPipeline executes under p.CPUBudget composing:
//  1. fem.BuildHollowCavityShellComplex3D + fem.SolidAngle2Form3D + fem.Decompose3D2Form (beta_2 == 1 harmonic cavity 2-form),
//  2. sde.VerifyPureLevyAreaRDEConvergence (Davie + Log-ODE on Heisenberg & nonlinear pure Levy-area flows), and
//  3. sde.SimulateFractionalBrownianMotion & sde.PriceRoughBergomiCall.
func (p *Pack) RunDEC3DRoughSDEPipeline(ctx context.Context, req DEC3DRoughSDERequest) (*DEC3DRoughSDEResult, error) {
	subdiv := req.ShellSubdivisions
	if subdiv < 3 {
		subdiv = 3
	}
	hurst := req.Hurst
	if hurst < 0.05 || hurst > 0.95 {
		hurst = 0.14
	}
	horizon := req.Horizon
	if horizon <= 0 {
		horizon = 0.25
	}
	fbmSteps := req.FBMSteps
	if fbmSteps < 8 {
		fbmSteps = 32
	}
	fbmPaths := req.FBMPaths
	if fbmPaths < 64 {
		fbmPaths = 512
	}
	bergSteps := req.BergomiSteps
	if bergSteps < 8 {
		bergSteps = 24
	}
	bergPairs := req.BergomiPairs
	if bergPairs < 64 {
		bergPairs = 256
	}
	seed := req.Seed
	if seed == 0 {
		seed = 20261115
	}

	var out *DEC3DRoughSDEResult
	err := p.CPUBudget.Execute(ctx, func(runCtx context.Context) error {
		if err := runCtx.Err(); err != nil {
			return err
		}

		// 1. 3D Hollow Cavity Shell (beta_0=1, beta_1=0, beta_2=1, beta_3=0) & Hodge 2-form decomposition.
		shell, err := fem.BuildHollowCavityShellComplex3D(subdiv)
		if err != nil {
			return fmt.Errorf("scicomp/dec3d: BuildHollowCavityShellComplex3D(%d): %w", subdiv, err)
		}
		b0, b1, b2, b3 := shell.Betti0, shell.Betti1, shell.Betti2, shell.Betti3
		solidAngle, err := fem.SolidAngle2Form3D(shell, [3]float64{0, 0, 0})
		if err != nil {
			return fmt.Errorf("scicomp/dec3d: SolidAngle2Form3D: %w", err)
		}
		// Perturb with an exact d_1(omega) + coexact delta_3(rho) signal so Decompose3D2Form isolates all 3 subspaces.
		omegaPerturb := make([]float64, len(shell.Edges))
		for i := range omegaPerturb {
			omegaPerturb[i] = 0.05 * math.Sin(float64(i+1)*0.37)
		}
		d1Perturb, err := shell.ApplyD1(omegaPerturb)
		if err != nil {
			return err
		}
		flux := make([]float64, len(solidAngle))
		for i := range flux {
			flux[i] = solidAngle[i] + d1Perturb[i]
		}
		decomp2, err := fem.Decompose3D2Form(shell, flux)
		if err != nil {
			return fmt.Errorf("scicomp/dec3d: Decompose3D2Form: %w", err)
		}
		var maxExtent float64
		for _, v := range shell.Vertices {
			for d := 0; d < 3; d++ {
				if a := math.Abs(v[d]); a > maxExtent {
					maxExtent = a
				}
			}
		}
		cavityFlux, err := fem.InnerCavitySurfaceFlux3D(shell, decomp2.Harmonic, maxExtent)
		if err != nil {
			return fmt.Errorf("scicomp/dec3d: InnerCavitySurfaceFlux3D: %w", err)
		}

		if err := runCtx.Err(); err != nil {
			return err
		}

		// 2. Lyons Rough Differential Equations pure Levy-area convergence.
		rdeRep, err := sde.VerifyPureLevyAreaRDEConvergence()
		if err != nil {
			return fmt.Errorf("scicomp/rde: VerifyPureLevyAreaRDEConvergence: %w", err)
		}

		// 3. Exact Cholesky Fractional Brownian Motion + Bayer-Friz-Gatheral Rough Bergomi.
		fbmRes, err := sde.SimulateFractionalBrownianMotion(hurst, horizon, fbmSteps, fbmPaths, seed)
		if err != nil {
			return fmt.Errorf("scicomp/fbm: SimulateFractionalBrownianMotion: %w", err)
		}
		rbRes, err := sde.PriceRoughBergomiCall(sde.RoughBergomiParams{
			Spot:     100.0,
			Strike:   100.0,
			Rate:     0.02,
			Maturity: horizon,
			V0:       0.04,
			Eta:      1.8,
			Rho:      -0.7,
			Hurst:    hurst,
		}, bergSteps, bergPairs, seed)
		if err != nil {
			return fmt.Errorf("scicomp/rbergomi: PriceRoughBergomiCall: %w", err)
		}

		allOK := b0 == 1 && b1 == 0 && b2 == 1 && b3 == 0 &&
			decomp2.CertifiedOrthogonal &&
			decomp2.EnergyHarmonicSq > 0 &&
			math.Abs(math.Abs(cavityFlux)-4.0*math.Pi) < 0.25 &&
			rdeRep.Certified &&
			rbRes.CallPrice > 0 &&
			rbRes.ATMSkew < 0

		out = &DEC3DRoughSDEResult{
			Betti0:                      b0,
			Betti1:                      b1,
			Betti2:                      b2,
			Betti3:                      b3,
			NumVertices:                 len(shell.Vertices),
			NumTetrahedra:               len(shell.Tetrahedra),
			Hodge2FormCertified:         decomp2.CertifiedOrthogonal,
			Harmonic2FormEnergySq:       decomp2.EnergyHarmonicSq,
			InnerCavityHarmonicFlux:     cavityFlux,
			Hodge2FormReconstructMaxErr: decomp2.ReconstructionMaxErr,
			RDEPureLevyArea:             rdeRep,
			FBMEmpiricalHurst:           fbmRes.EmpiricalHurstExponent,
			FBMTerminalVarEmpirical:     fbmRes.TerminalVarianceEmpirical,
			FBMTerminalVarExact:         fbmRes.TerminalVarianceExact,
			RoughBergomi:                rbRes,
			AllCertified:                allOK,
		}
		return nil
	})
	return out, err
}
