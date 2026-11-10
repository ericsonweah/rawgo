package spatial

import (
	"errors"
	"math"
)

// SpatialThermalFEMReport summarizes a 2D P1 Galerkin Finite Element steady-state
// heat conduction / Poisson potential solution across a spatial grid.
type SpatialThermalFEMReport struct {
	NumTriangles int     `json:"numTriangles"`
	InteriorDOFs int     `json:"interiorDOFs"`
	PeakValue    float64 `json:"peakValue"`
	CenterValue  float64 `json:"centerValue"`
	EnergyNorm   float64 `json:"energyNorm"`
}

// SolveSpatialThermalPoissonFEM2D solves -alpha * Laplacian(u) = heatSource on [0,1]^2
// with homogeneous Dirichlet boundary conditions using Courant P1 triangular elements.
func SolveSpatialThermalPoissonFEM2D(gridN int, alpha, heatSource float64) (SpatialThermalFEMReport, error) {
	if gridN < 2 || gridN > 32 {
		return SpatialThermalFEMReport{}, errors.New("spatial: gridN must be in [2, 32]")
	}
	if alpha <= 0 {
		alpha = 1.0
	}
	if heatSource <= 0 {
		heatSource = 10.0
	}
	numV := (gridN + 1) * (gridN + 1)
	vx := make([]float64, numV)
	vy := make([]float64, numV)
	dof := make([]int, numV)
	nDOF := 0
	for j := 0; j <= gridN; j++ {
		for i := 0; i <= gridN; i++ {
			id := j*(gridN+1) + i
			vx[id] = float64(i) / float64(gridN)
			vy[id] = float64(j) / float64(gridN)
			if i == 0 || i == gridN || j == 0 || j == gridN {
				dof[id] = -1
			} else {
				dof[id] = nDOF
				nDOF++
			}
		}
	}
	type tri [3]int
	tris := make([]tri, 0, 2*gridN*gridN)
	for j := 0; j < gridN; j++ {
		for i := 0; i < gridN; i++ {
			v00 := j*(gridN+1) + i
			v10 := v00 + 1
			v01 := (j+1)*(gridN+1) + i
			v11 := v01 + 1
			tris = append(tris, tri{v00, v10, v11}, tri{v00, v11, v01})
		}
	}
	K := make([][]float64, nDOF)
	for i := 0; i < nDOF; i++ {
		K[i] = make([]float64, nDOF)
	}
	F := make([]float64, nDOF)

	for _, t := range tris {
		i0, i1, i2 := t[0], t[1], t[2]
		x0, y0, x1, y1, x2, y2 := vx[i0], vy[i0], vx[i1], vy[i1], vx[i2], vy[i2]
		area := 0.5 * math.Abs((x1-x0)*(y2-y0)-(x2-x0)*(y1-y0))
		b := [3]float64{y1 - y2, y2 - y0, y0 - y1}
		c := [3]float64{x2 - x1, x0 - x2, x1 - x0}
		for m := 0; m < 3; m++ {
			dm := dof[t[m]]
			if dm < 0 {
				continue
			}
			F[dm] += heatSource * area / 3.0
			for n := 0; n < 3; n++ {
				dn := dof[t[n]]
				if dn < 0 {
					continue
				}
				K[dm][dn] += alpha * (b[m]*b[n] + c[m]*c[n]) / (4.0 * area)
			}
		}
	}

	// Gaussian elimination
	M := make([][]float64, nDOF)
	for i := 0; i < nDOF; i++ {
		M[i] = make([]float64, nDOF+1)
		copy(M[i], K[i])
		M[i][nDOF] = F[i]
	}
	for k := 0; k < nDOF; k++ {
		piv := k
		for i := k + 1; i < nDOF; i++ {
			if math.Abs(M[i][k]) > math.Abs(M[piv][k]) {
				piv = i
			}
		}
		M[k], M[piv] = M[piv], M[k]
		d := M[k][k]
		if math.Abs(d) < 1e-15 {
			continue
		}
		for j := k; j <= nDOF; j++ {
			M[k][j] /= d
		}
		for i := 0; i < nDOF; i++ {
			if i == k {
				continue
			}
			f := M[i][k]
			for j := k; j <= nDOF; j++ {
				M[i][j] -= f * M[k][j]
			}
		}
	}
	u := make([]float64, nDOF)
	peak := 0.0
	for i := 0; i < nDOF; i++ {
		u[i] = M[i][nDOF]
		if u[i] > peak {
			peak = u[i]
		}
	}
	energySq := 0.0
	for i := 0; i < nDOF; i++ {
		for j := 0; j < nDOF; j++ {
			energySq += u[i] * K[i][j] * u[j]
		}
	}
	centerID := (gridN/2)*(gridN+1) + (gridN / 2)
	centerVal := 0.0
	if d := dof[centerID]; d >= 0 {
		centerVal = u[d]
	}
	return SpatialThermalFEMReport{
		NumTriangles: len(tris),
		InteriorDOFs: nDOF,
		PeakValue:    peak,
		CenterValue:  centerVal,
		EnergyNorm:   math.Sqrt(math.Max(0, energySq)),
	}, nil
}
