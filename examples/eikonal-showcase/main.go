package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"

	"github.com/ericsonweah/rawgo/primitives/eikonal"
)

func runShowcase() (eikonal.EikonalResult, error) {
	w, h := 13, 13
	speed := make([][]float64, h)
	for y := 0; y < h; y++ {
		speed[y] = make([]float64, w)
		for x := 0; x < w; x++ {
			r2 := float64((x-6)*(x-6)+(y-6)*(y-6)) / 20.0
			speed[y][x] = 1.0 + 0.5*math.Exp(-r2)
		}
	}
	return eikonal.SolveEikonalFMM2D(eikonal.EikonalRequest{
		Width:       w,
		Height:      h,
		GridSpacing: 0.1,
		SpeedField:  speed,
		Seeds:       []eikonal.GridPoint{{X: 1, Y: 1, T: 0}},
		TargetX:     11,
		TargetY:     11,
	})
}

func main() {
	res, err := runShowcase()
	if err != nil {
		fmt.Fprintf(os.Stderr, "eikonal-showcase failed: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
