package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/fmm"
)

func runSummary() (map[string]any, error) {
	plume, err := fmm.Solve(fmm.BuildClusteredDipolePlumeFMMBenchmark())
	if err != nil {
		return nil, err
	}
	conv, err := fmm.BuildOrderPConvergenceFMMBenchmark()
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"primitive": "github.com/ericsonweah/rawgo/primitives/fmm",
		"clustered_dipole_plume": map[string]any{
			"num_particles":                               plume.NumParticles,
			"order_p":                                     plume.OrderP,
			"far_field_compression_ratio":                 plume.FarFieldCompressionRatio,
			"potential_rel_l2_error":                      plume.PotentialRelL2Error,
			"field_rel_l2_error":                          plume.FieldRelL2Error,
			"well_separated_criterion_verified":           plume.WellSeparatedCriterionVerified,
			"spectral_exponential_truncation_decay_verified": plume.SpectralExponentialTruncationDecayVerified,
			"direct_nbody_relative_error_verified":        plume.DirectNBodyRelativeErrorVerified,
			"zero_net_force_newton_third_law_verified":    plume.ZeroNetForceNewtonThirdLawVerified,
		},
		"order_p_convergence": map[string]any{
			"orders":                                      conv.Orders,
			"empirical_geometric_decay_base":              conv.EmpiricalGeometricDecayBase,
			"spectral_exponential_truncation_decay_verified": conv.SpectralExponentialTruncationDecayVerified,
		},
	}, nil
}

func main() {
	summary, err := runSummary()
	if err != nil {
		fmt.Fprintf(os.Stderr, "fmm-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(summary)
}
