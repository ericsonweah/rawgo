package main

import (
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/sde"
)

func main() {
	bs, err := sde.BlackScholesAnalytical(100, 100, 0.05, 0.2, 1.0)
	if err != nil {
		fmt.Fprintf(os.Stderr, "bs error: %v\n", err)
		os.Exit(1)
	}
	mc, err := sde.BlackScholesMonteCarloAntithetic(100, 100, 0.05, 0.2, 1.0, 5000, 42)
	if err != nil {
		fmt.Fprintf(os.Stderr, "mc error: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("BS Call=%.4f (Delta=%.4f, Gamma=%.4f) | Antithetic MC Call=%.4f (SE=%.4f)\n",
		bs.CallPrice, bs.CallDelta, bs.Gamma, mc.CallPrice, mc.StandardError)
}
