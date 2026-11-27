package scicomp

import (
	"context"
	"fmt"
	"math"

	"github.com/ericsonweah/rawgo/primitives/fvm"
	"github.com/ericsonweah/rawgo/primitives/pdhg"
	"github.com/ericsonweah/rawgo/primitives/sdp"
)

// SDPPDHGFVM2DReport summarizes end-to-end verification of SciComp Pack Wave 9:
//   - sdp v0.2.0 (Primal-Dual NT/HKM/AHO Interior-Point SDP, Nearest PSD Correlation Repair, and Polynomial SOS Gram Certificate)
//   - pdhg v0.2.0 (Applegate-Hinder-Lu-Lubin Restarted PDHG / PDLP for Sparse LP & Box-QP, and 2D ROF TV Denoising)
//   - fvm v0.2.0 (2D Compressible Euler MUSCL-HLLC Cylindrical Blast Wave and Well-Balanced 2D Shallow-Water HLLC Dam-Break / Lake-at-Rest)
type SDPPDHGFVM2DReport struct {
	SDPVersion                      string  `json:"sdp_version"`
	PDHGVersion                     string  `json:"pdhg_version"`
	FVMVersion                      string  `json:"fvm_version"`
	SDPPrimalObjective              float64 `json:"sdp_primal_objective"`
	SDPDualityGap                   float64 `json:"sdp_duality_gap"`
	SDPKKTVerified                  bool    `json:"sdp_kkt_verified"`
	CorrInputMinEigenvalue          float64 `json:"corr_input_min_eigenvalue"`
	CorrOutputMinEigenvalue         float64 `json:"corr_output_min_eigenvalue"`
	CorrValidCorrelation            bool    `json:"corr_valid_correlation"`
	SOSCertified                    bool    `json:"sos_certified"`
	SOSMaxCoeffDefect               float64 `json:"sos_max_coeff_defect"`
	PDHGLPPrimalObjective           float64 `json:"pdhg_lp_primal_objective"`
	PDHGLPConverged                 bool    `json:"pdhg_lp_converged"`
	PDHGBoxQPConverged              bool    `json:"pdhg_box_qp_converged"`
	PDHGTV2DOutputPSNR              float64 `json:"pdhg_tv2d_output_psnr"`
	PDHGTV2DPSNRGain                float64 `json:"pdhg_tv2d_psnr_gain"`
	Euler2DSteps                    int     `json:"euler2d_steps"`
	Euler2DPositivityVerified       bool    `json:"euler2d_positivity_verified"`
	Euler2DConservationVerified     bool    `json:"euler2d_conservation_verified"`
	Euler2DD4SymmetryDefect         float64 `json:"euler2d_d4_symmetry_defect"`
	SWE2DLakeAtRestCPropertyOK      bool    `json:"swe2d_lake_at_rest_c_property_ok"`
	SWE2DDamBreakVolumeDefect       float64 `json:"swe2d_dam_break_volume_defect"`
	AllCertified                    bool    `json:"all_certified"`
}

// RunSDPPDHGAndFVM2DPipeline executes the SciComp Wave 9 pipeline inside the pack's CPUExecutionBudget.
func (p *Pack) RunSDPPDHGAndFVM2DPipeline(ctx context.Context) (*SDPPDHGFVM2DReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var out *SDPPDHGFVM2DReport
	err := p.CPUBudget.Execute(ctx, func(runCtx context.Context) error {
		var rErr error
		out, rErr = ExecuteSDPPDHGAndFVM2DSuite(runCtx)
		return rErr
	})
	return out, err
}

// ExecuteSDPPDHGAndFVM2DSuite runs the standalone SciComp Wave 9 conic optimization, first-order rPDHG, and 2D FVM suite.
func ExecuteSDPPDHGAndFVM2DSuite(ctx context.Context) (*SDPPDHGFVM2DReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// 1. SDP v0.2.0: Primal-Dual Interior-Point SDP + Nearest PSD Correlation Matrix + Polynomial SOS Gram Certificate.
	sdpSol, err := sdp.SolveSDPPrimalDual(sdp.SDPProblem{
		Dimension: 2,
		C:         [][]float64{{0.0, 1.0}, {1.0, 0.0}},
		Constraints: []sdp.Constraint{
			{A: [][]float64{{1.0, 0.0}, {0.0, 0.0}}, B: 1.0},
			{A: [][]float64{{0.0, 0.0}, {0.0, 1.0}}, B: 1.0},
		},
		Direction: "NT",
		Tolerance: 1e-10,
	})
	if err != nil || !sdpSol.Converged || !sdpSol.KKTVerified || math.Abs(sdpSol.PrimalObjective - -2.0) > 1e-6 {
		return nil, fmt.Errorf("scicomp/wave9: SolveSDPPrimalDual failed: sol=%+v err=%v", sdpSol, err)
	}

	corrRep, err := sdp.RepairCorrelationMatrixSDP(sdp.CorrelationRepairRequest{
		Matrix: [][]float64{
			{1.0, 0.9, 0.9},
			{0.9, 1.0, -0.9},
			{0.9, -0.9, 1.0},
		},
		MinEigenFloor: 1e-4,
		Direction:     "NT",
	})
	if err != nil || !corrRep.ValidCorrelation || corrRep.InputMinEigenvalue >= 0 || corrRep.OutputMinEigenvalue < 0 {
		return nil, fmt.Errorf("scicomp/wave9: RepairCorrelationMatrixSDP failed: rep=%+v err=%v", corrRep, err)
	}

	// Certify p(x) = (x^2 - 2x + 1)^2 + 1 = x^4 - 4x^3 + 6x^2 - 4x + 2 >= 0 via SOS SDP.
	sosCert, err := sdp.CertifyPolynomialSOS(sdp.SOSPolynomialRequest{
		UnivariateCoeffs: []float64{2.0, -4.0, 6.0, -4.0, 1.0},
		Direction:        "NT",
	})
	if err != nil || !sosCert.Certified || sosCert.MaxCoeffDefect > 1e-6 {
		return nil, fmt.Errorf("scicomp/wave9: CertifyPolynomialSOS failed: cert=%+v err=%v", sosCert, err)
	}

	// 2. PDHG v0.2.0: Restarted PDHG / PDLP Sparse LP + Box-QP + 2D Isotropic TV Denoising.
	lpRes, err := pdhg.SolveLPRestartedPDHG(pdhg.LPProblem{
		DenseA: [][]float64{
			{1.0, 2.0, 1.0, 0.0},
			{3.0, 1.0, 0.0, 1.0},
		},
		B: []float64{10.0, 12.0},
		C: []float64{-3.0, -5.0, 0.0, 0.0},
		Config: pdhg.RestartedPDHGConfig{
			Tolerance:     1e-7,
			MaxIterations: 4000,
		},
	})
	if err != nil || !lpRes.Converged || math.Abs(lpRes.PrimalObjective - -26.4) > 1e-4 {
		return nil, fmt.Errorf("scicomp/wave9: SolveLPRestartedPDHG failed: res=%+v err=%v", lpRes, err)
	}

	qpRes, err := pdhg.SolveBoxQPRestartedPDHG(pdhg.BoxQPProblem{
		DenseQ:   [][]float64{{2.0, 0.4}, {0.4, 4.0}},
		C:        []float64{-3.0, -6.0},
		VarLower: []float64{0.0, 0.0},
		VarUpper: []float64{1.5, 1.5},
		DenseA:   [][]float64{{1.0, 1.0}},
		RowLower: []float64{0.0},
		RowUpper: []float64{2.2},
		Config: pdhg.RestartedPDHGConfig{
			Tolerance:     1e-7,
			MaxIterations: 4000,
		},
	})
	if err != nil || !qpRes.Converged {
		return nil, fmt.Errorf("scicomp/wave9: SolveBoxQPRestartedPDHG failed: res=%+v err=%v", qpRes, err)
	}

	const hImg, wImg = 12, 12
	clean := make([][]float64, hImg)
	noisy := make([][]float64, hImg)
	for r := 0; r < hImg; r++ {
		clean[r] = make([]float64, wImg)
		noisy[r] = make([]float64, wImg)
		for c := 0; c < wImg; c++ {
			v := 0.2
			if r >= 3 && r < 9 && c >= 3 && c < 9 {
				v = 0.85
			}
			clean[r][c] = v
			noisy[r][c] = v + 0.14*math.Sin(float64(r*7+c*13+1))
		}
	}
	tvRes, err := pdhg.Denoise2DTVPDHG(pdhg.TV2DDenoiseConfig{
		NoisyImage:    noisy,
		CleanImage:    clean,
		Lambda:        0.10,
		MaxIterations: 600,
		Tolerance:     1e-5,
	})
	if err != nil || !tvRes.Converged || tvRes.FinalTV >= tvRes.InitialTV || tvRes.OutputPSNR <= tvRes.InputPSNR {
		return nil, fmt.Errorf("scicomp/wave9: Denoise2DTVPDHG failed: res=%+v err=%v", tvRes, err)
	}

	// 3. FVM v0.2.0: 2D Compressible Euler MUSCL-HLLC Cylindrical Blast + 2D Shallow-Water HLLC Lake-at-Rest & Dam-Break.
	blastCfg, err := fvm.BuildCylindricalBlastEuler2D(20, 20, 0.03)
	if err != nil {
		return nil, fmt.Errorf("scicomp/wave9: BuildCylindricalBlastEuler2D: %w", err)
	}
	eulerRes, err := fvm.Solve2DEulerMUSCLHLLC(blastCfg)
	if err != nil || !eulerRes.PositivityVerified || !eulerRes.ConservationVerified || eulerRes.D4TransposeSymmetryDefect > 1e-11 {
		return nil, fmt.Errorf("scicomp/wave9: Solve2DEulerMUSCLHLLC failed: res=%+v err=%v", eulerRes, err)
	}

	lakeCfg, err := fvm.BuildCircularDamBreakSWE2D(16, 16, 0.0, 0.02)
	if err != nil {
		return nil, fmt.Errorf("scicomp/wave9: BuildCircularDamBreakSWE2D lake: %w", err)
	}
	lakeRes, err := fvm.Solve2DShallowWaterHLLC(lakeCfg)
	if err != nil || !lakeRes.LakeAtRestCPropertyOK {
		return nil, fmt.Errorf("scicomp/wave9: Solve2DShallowWaterHLLC lake-at-rest failed: res=%+v err=%v", lakeRes, err)
	}

	damCfg, err := fvm.BuildCircularDamBreakSWE2D(20, 20, 0.45, 0.03)
	if err != nil {
		return nil, fmt.Errorf("scicomp/wave9: BuildCircularDamBreakSWE2D dam-break: %w", err)
	}
	damRes, err := fvm.Solve2DShallowWaterHLLC(damCfg)
	if err != nil || damRes.MinDepth <= 0 || damRes.VolumeConservationDefect > 1e-11 {
		return nil, fmt.Errorf("scicomp/wave9: Solve2DShallowWaterHLLC dam-break failed: res=%+v err=%v", damRes, err)
	}

	fvmVer := fvm.Version
	if len(fvmVer) > 0 && fvmVer[0] != 'v' {
		fvmVer = "v" + fvmVer
	}

	allOK := sdpSol.KKTVerified && corrRep.ValidCorrelation && sosCert.Certified &&
		lpRes.Converged && qpRes.Converged && tvRes.OutputPSNR > tvRes.InputPSNR &&
		eulerRes.PositivityVerified && eulerRes.ConservationVerified &&
		lakeRes.LakeAtRestCPropertyOK && damRes.VolumeConservationDefect <= 1e-11

	return &SDPPDHGFVM2DReport{
		SDPVersion:                  "v0.2.0",
		PDHGVersion:                 "v0.2.0",
		FVMVersion:                  fvmVer,
		SDPPrimalObjective:          sdpSol.PrimalObjective,
		SDPDualityGap:               sdpSol.DualityGap,
		SDPKKTVerified:              sdpSol.KKTVerified,
		CorrInputMinEigenvalue:      corrRep.InputMinEigenvalue,
		CorrOutputMinEigenvalue:     corrRep.OutputMinEigenvalue,
		CorrValidCorrelation:        corrRep.ValidCorrelation,
		SOSCertified:                sosCert.Certified,
		SOSMaxCoeffDefect:           sosCert.MaxCoeffDefect,
		PDHGLPPrimalObjective:       lpRes.PrimalObjective,
		PDHGLPConverged:             lpRes.Converged,
		PDHGBoxQPConverged:          qpRes.Converged,
		PDHGTV2DOutputPSNR:          tvRes.OutputPSNR,
		PDHGTV2DPSNRGain:            tvRes.OutputPSNR - tvRes.InputPSNR,
		Euler2DSteps:                eulerRes.Steps,
		Euler2DPositivityVerified:   eulerRes.PositivityVerified,
		Euler2DConservationVerified: eulerRes.ConservationVerified,
		Euler2DD4SymmetryDefect:     eulerRes.D4TransposeSymmetryDefect,
		SWE2DLakeAtRestCPropertyOK:  lakeRes.LakeAtRestCPropertyOK,
		SWE2DDamBreakVolumeDefect:   damRes.VolumeConservationDefect,
		AllCertified:                allOK,
	}, nil
}
