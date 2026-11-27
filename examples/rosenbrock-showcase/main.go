package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/rosenbrock"
)

func main() {
	daeRes, err := rosenbrock.Integrate(rosenbrock.BuildRobertsonRosenbrockDAEBenchmark())
	if err != nil {
		fmt.Fprintf(os.Stderr, "rosenbrock DAE benchmark failed: %v\n", err)
		os.Exit(1)
	}
	vdpReq, prReq := rosenbrock.BuildVanDerPolAndProtheroBenchmarks()
	vdpRes, err := rosenbrock.Integrate(vdpReq)
	if err != nil {
		fmt.Fprintf(os.Stderr, "rosenbrock Van der Pol failed: %v\n", err)
		os.Exit(1)
	}
	prRes, err := rosenbrock.Integrate(prReq)
	if err != nil {
		fmt.Fprintf(os.Stderr, "rosenbrock Prothero-Robinson failed: %v\n", err)
		os.Exit(1)
	}
	out, _ := json.MarshalIndent(map[string]any{
		"robertson_index1_dae": daeRes,
		"stiff_vanderpol":      vdpRes,
		"prothero_robinson":    prRes,
	}, "", "  ")
	fmt.Println(string(out))
}
