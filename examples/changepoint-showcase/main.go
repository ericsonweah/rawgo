package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/changepoint"
)

func runSummary() (changepoint.Analysis, error) {
	sig := make([]float64, 24)
	for i := 0; i < 8; i++ {
		sig[i] = 1.0
	}
	for i := 8; i < 16; i++ {
		sig[i] = 5.5
	}
	for i := 16; i < 24; i++ {
		sig[i] = 2.0
	}
	return changepoint.DetectChangepoints(changepoint.Config{
		Signal:      sig,
		PenaltyBeta: 3.5,
		MinSegLen:   2,
	})
}

func main() {
	res, err := runSummary()
	if err != nil {
		panic(err)
	}
	fmt.Printf("Changepoint PELT: cps=%v segments=%d pruned=%d\n",
		res.Changepoints, len(res.Segments), res.CandidatesPrunedByPELT)
}
