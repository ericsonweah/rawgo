package scicomp

import (
	"context"
	"math"

	"github.com/ericsonweah/rawgo/primitives/fem"
	"github.com/ericsonweah/rawgo/primitives/sde"
)

// DECHodgeAndMFGRequest configures Simplicial Discrete Exterior Calculus (DEC) Hodge-Helmholtz
// decomposition, 1D Lasry-Lions Mean-Field Game (MFG) HJB-FPK equilibrium, and Lyons-Chen
// Rough-Path Signature verification under bounded CPU admission control.
type DECHodgeAndMFGRequest struct {
	AnnulusRadial   int     `json:"annulus_radial,omitempty"`
	AnnulusAngular  int     `json:"annulus_angular,omitempty"`
	MFGGridNx       int     `json:"mfg_grid_nx,omitempty"`
	MFGStepsNt      int     `json:"mfg_steps_nt,omitempty"`
	CrowdAversion   float64 `json:"crowd_aversion,omitempty"`
	SignatureLevel  int     `json:"signature_level,omitempty"`
}

// DECHodgeAndMFGResult reports verified DEC Hodge cohomology, Lasry-Lions MFG Nash equilibrium,
// and Chen/Ree rough-path signature invariants.
type DECHodgeAndMFGResult struct {
	AnnulusBetti0               int                         `json:"annulus_betti0"`
	AnnulusBetti1               int                         `json:"annulus_betti1"`
	CochainComplexD1D0MaxAbs    float64                     `json:"cochain_complex_d1d0_max_abs"`
	HodgeDecomposition          fem.HodgeDecompositionResult `json:"hodge_decomposition"`
	MFGEquilibrium              sde.MeanFieldGameResult     `json:"mfg_equilibrium"`
	PathSignature               sde.PathSignature           `json:"path_signature"`
	ChenIdentityMaxErr          float64                     `json:"chen_identity_max_err"`
	ChenIdentityOK              bool                        `json:"chen_identity_ok"`
	ReversalCancelMaxErr        float64                     `json:"reversal_cancel_max_err"`
	ReversalCancelOK            bool                        `json:"reversal_cancel_ok"`
	ShuffleProductMaxErr        float64                     `json:"shuffle_product_max_err"`
	ShuffleProductOK            bool                        `json:"shuffle_product_ok"`
	LevyLeadLagArea             float64                     `json:"levy_lead_lag_area"`
	AllCertified                bool                        `json:"all_certified"`
}

// RunDECHodgeAndMeanFieldDiagnostics executes Discrete Exterior Calculus Hodge decomposition
// on a punctured annulus (beta_1 = 1), 1D Lasry-Lions coupled HJB-Fokker-Planck Mean-Field Game
// equilibrium, and Lyons-Chen rough-path signature identities under p.CPUBudget.
func (p *Pack) RunDECHodgeAndMeanFieldDiagnostics(ctx context.Context, req DECHodgeAndMFGRequest) (*DECHodgeAndMFGResult, error) {
	var out *DECHodgeAndMFGResult
	err := p.CPUBudget.Execute(ctx, func(_ context.Context) error {
		nRad := req.AnnulusRadial
		if nRad < 2 {
			nRad = 3
		}
		nAng := req.AnnulusAngular
		if nAng < 6 {
			nAng = 12
		}
		sc, err := fem.BuildPuncturedAnnulusComplex2D(nRad, nAng)
		if err != nil {
			return err
		}
		d1d0 := sc.MatrixD1D0MaxAbs()

		// Construct a composite 1-form on the punctured annulus:
		// exact potential gradient + rotational circulation around the hole (-y dx + x dy) / r^2 + local curl perturbation
		omega := make([]float64, len(sc.Edges))
		for eIdx, e := range sc.Edges {
			p0, p1 := sc.Vertices[e[0]], sc.Vertices[e[1]]
			mx, my := 0.5*(p0[0]+p1[0]), 0.5*(p0[1]+p1[1])
			dx, dy := p1[0]-p0[0], p1[1]-p0[1]
			r2 := math.Max(1e-6, mx*mx+my*my)
			rot := (-my*dx + mx*dy) / r2
			pot := (p1[0]*p1[0] + 0.5*p1[1]) - (p0[0]*p0[0] + 0.5*p0[1])
			curlPerturb := 0.25 * math.Sin(math.Pi*mx) * dy
			omega[eIdx] = rot + pot + curlPerturb
		}
		hodge, err := fem.DecomposeHodge1Form(sc, omega)
		if err != nil {
			return err
		}

		nx := req.MFGGridNx
		if nx < 16 {
			nx = 28
		}
		nt := req.MFGStepsNt
		if nt < 10 {
			nt = 24
		}
		crowd := req.CrowdAversion
		if !(crowd > 0) {
			crowd = 0.85
		}
		mfgRes, err := sde.SolveMeanFieldGame1D(sde.MeanFieldGame1DConfig{
			XMin:               -1.0,
			XMax:               1.0,
			Nx:                 nx,
			HorizonT:           0.8,
			Nt:                 nt,
			Sigma:              0.25,
			Kappa:              1.0,
			StateCostWeight:    1.2,
			TerminalCostWeight: 2.0,
			TargetX:            0.25,
			CrowdAversion:      crowd,
			Damping:            0.45,
			Tolerance:          1e-6,
			MaxIterations:      200,
		})
		if err != nil {
			return err
		}

		sigLevel := req.SignatureLevel
		if sigLevel < 2 || sigLevel > 5 {
			sigLevel = 4
		}
		pathA := [][]float64{
			{0.0, 0.0},
			{0.4, 0.1},
			{0.8, 0.5},
			{1.1, 0.9},
		}
		pathB := [][]float64{
			{1.1, 0.9},
			{0.7, 1.3},
			{0.2, 1.0},
		}
		fullPath, err := sde.ConcatenatePaths(pathA, pathB)
		if err != nil {
			return err
		}
		sig, err := sde.ComputePathSignature(fullPath, sigLevel)
		if err != nil {
			return err
		}
		chenErr, chenOK, err := sde.VerifyChenIdentity(pathA, pathB, sigLevel)
		if err != nil {
			return err
		}
		revErr, revOK, err := sde.VerifyTreeLikeReversalCancellation(pathA, sigLevel)
		if err != nil {
			return err
		}
		shufErr, shufOK, err := sde.VerifyShuffleProduct(fullPath, sigLevel)
		if err != nil {
			return err
		}

		levyArea := 0.0
		if len(sig.LevyArea) >= 2 && len(sig.LevyArea[0]) >= 2 {
			levyArea = sig.LevyArea[0][1]
		}

		allOK := sc.Betti0 == 1 &&
			sc.Betti1 == 1 &&
			d1d0 == 0 &&
			hodge.CertifiedOrthogonal &&
			hodge.EnergyHarmonicSq > 1e-4 &&
			mfgRes.Converged &&
			mfgRes.MassConservationMaxErr < 1e-10 &&
			mfgRes.MinDensity >= -1e-12 &&
			mfgRes.NashSingleAgentDeviationSuboptimalOK &&
			chenOK && revOK && shufOK

		out = &DECHodgeAndMFGResult{
			AnnulusBetti0:            sc.Betti0,
			AnnulusBetti1:            sc.Betti1,
			CochainComplexD1D0MaxAbs: d1d0,
			HodgeDecomposition:       hodge,
			MFGEquilibrium:           mfgRes,
			PathSignature:            sig,
			ChenIdentityMaxErr:       chenErr,
			ChenIdentityOK:           chenOK,
			ReversalCancelMaxErr:     revErr,
			ReversalCancelOK:         revOK,
			ShuffleProductMaxErr:     shufErr,
			ShuffleProductOK:         shufOK,
			LevyLeadLagArea:          levyArea,
			AllCertified:             allOK,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
