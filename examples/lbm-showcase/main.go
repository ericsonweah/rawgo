package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/lbm"
)

func runSummary() (lbm.FieldSummary, error) {
	obs := make([][]bool, 10)
	for y := 0; y < 10; y++ {
		obs[y] = make([]bool, 20)
		if y == 0 || y == 9 {
			for x := 0; x < 20; x++ {
				obs[y][x] = true
			}
		}
	}
	obs[4][5] = true
	obs[5][5] = true
	return lbm.SimulateD2Q9(lbm.Config{
		Width:      20,
		Height:     10,
		Tau:        0.8,
		ForceX:     1e-4,
		Steps:      60,
		Obstacles:  obs,
		InitialRho: 1.0,
	})
}

func main() {
	res, err := runSummary()
	if err != nil {
		panic(err)
	}
	fmt.Printf("LBM D2Q9: meanUx=%.6f maxVort=%.6f darcyK=%.4f drift=%.2e\n",
		res.MeanUx, res.MaxAbsVorticity, res.DarcyPermeability, res.MassDrift)
}
