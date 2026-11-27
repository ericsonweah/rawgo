package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/etdrk4"
)

func main() {
	biharmonic, err := etdrk4.Integrate(etdrk4.BuildManufacturedFourthOrderBiharmonicBenchmark())
	if err != nil {
		fmt.Fprintf(os.Stderr, "etdrk4 biharmonic failed: %v\n", err)
		os.Exit(1)
	}
	ks, err := etdrk4.Integrate(etdrk4.BuildKuramotoSivashinskyETDRK4Benchmark())
	if err != nil {
		fmt.Fprintf(os.Stderr, "etdrk4 kuramoto-sivashinsky failed: %v\n", err)
		os.Exit(1)
	}
	summary := map[string]any{
		"primitive":                           "github.com/ericsonweah/rawgo/primitives/etdrk4",
		"contour_max_abs_error":               biharmonic.ContourReport.MaxAbsCoefficientError,
		"naive_cancellation_error_at_1e_8":    biharmonic.ContourReport.NaiveDirectErrorAt1eMinus8,
		"biharmonic_l_inf_error":              biharmonic.ExactOrFineReferenceErrorLInf,
		"biharmonic_empirical_order":          biharmonic.EmpiricalConvergenceOrder,
		"biharmonic_super_cfl_ratio":          biharmonic.StepToExplicitRK4CFLRatio,
		"ks_fine_grid_l_inf_agreement":        ks.ExactOrFineReferenceErrorLInf,
		"ks_spatial_mean_drift":               ks.SpatialMeanDrift,
		"ks_super_cfl_ratio":                  ks.StepToExplicitRK4CFLRatio,
		"cancellation_free_contour_verified":  biharmonic.CancellationFreeContourOK && ks.CancellationFreeContourOK,
		"fourth_order_convergence_verified":   biharmonic.FourthOrderConvergenceVerified && ks.FourthOrderConvergenceVerified,
		"zero_matrix_factorizations_verified": biharmonic.ZeroMatrixFactorizationsOK && ks.ZeroMatrixFactorizationsOK,
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(summary)
}
