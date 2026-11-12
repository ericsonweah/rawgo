package ode

import (
	"math"
	"testing"
)

func TestIntegratePararealParallelInTimeCompanion(t *testing.T) {
	const (
		M  = 15
		nu = 0.20
	)
	dx := math.Pi / float64(M+1)
	invDx2 := nu / (dx * dx)
	y0 := make([]float64, M)
	for j := 0; j < M; j++ {
		xj := float64(j+1) * dx
		y0[j] = math.Sin(xj) + 0.5*math.Sin(2.0*xj)
	}
	f := func(_ float64, u []float64) []float64 {
		du := make([]float64, M)
		for j := 0; j < M; j++ {
			var uL, uR float64
			if j > 0 {
				uL = u[j-1]
			}
			if j+1 < M {
				uR = u[j+1]
			}
			du[j] = invDx2 * (uL - 2.0*u[j] + uR)
		}
		return du
	}

	rep, err := IntegratePararealParallelInTime(f, 0.0, 1.2, y0, PararealOptions{
		NumSlicesP:     12,
		CoarseMethod:   "backward_euler",
		CoarseSubsteps: 1,
		FineSubsteps:   40,
		DefectTol:      1e-10,
	})
	if err != nil {
		t.Fatalf("IntegratePararealParallelInTime failed: %v", err)
	}
	if !rep.SuperlinearDefectContractionVerified ||
		!rep.ExactFiniteStepTerminationAtKeqPVerified ||
		!rep.ParallelFineSliceDeterminismVerified {
		t.Fatalf("unexpected Parareal companion report: %+v", rep)
	}
}
