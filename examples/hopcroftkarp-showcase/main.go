package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/hopcroftkarp"
)

func main() {
	daeRes, err := hopcroftkarp.Solve(hopcroftkarp.BuildSparseDAEBlockTriangularBenchmark())
	if err != nil {
		fmt.Fprintf(os.Stderr, "hopcroftkarp DAE benchmark failed: %v\n", err)
		os.Exit(1)
	}
	hallRes, err := hopcroftkarp.Solve(hopcroftkarp.BuildOverconstrainedHallDeficiencyBenchmark())
	if err != nil {
		fmt.Fprintf(os.Stderr, "hopcroftkarp Hall benchmark failed: %v\n", err)
		os.Exit(1)
	}
	out, _ := json.MarshalIndent(map[string]any{
		"sparse_dae_block_triangular": daeRes,
		"hall_deficiency_dm":          hallRes,
	}, "", "  ")
	fmt.Println(string(out))
}
