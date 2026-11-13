package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/voronoi"
)

func runSummary() (map[string]any, error) {
	res, err := voronoi.Tessellate(voronoi.BuildLloydCVTAndSibsonBenchmark())
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"primitive":                              "github.com/ericsonweah/rawgo/primitives/voronoi",
		"num_sites":                              res.NumSites,
		"lloyd_iterations":                       res.LloydIterationsExecuted,
		"initial_gersho_energy":                  res.InitialGershoEnergy,
		"final_gersho_energy":                    res.FinalGershoEnergy,
		"partition_area_conservation_verified":   res.PartitionAreaConservationVerified,
		"lloyd_monotonic_energy_descent_verified": res.LloydMonotonicEnergyDescentVerified,
		"sibson_linear_reproduction_ok":          res.Sibson != nil && res.Sibson.SibsonLinearReproductionOK,
	}, nil
}

func main() {
	summary, err := runSummary()
	if err != nil {
		fmt.Fprintf(os.Stderr, "voronoi-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(summary)
}
