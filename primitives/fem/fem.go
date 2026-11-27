// Package fem implements a zero-dependency 2D Courant P1 Galerkin Finite Element Method
// solver for elliptic Poisson/Helmholtz PDEs (-div(alpha grad u) + kappa u = f) on
// triangular meshes with Dirichlet boundaries, energy norms, and exact manufactured error analysis.
package fem

import (
	"errors"
	"math"
)

// Config parameterizes a 2D P1 Galerkin Finite Element solver on [0,1]^2.
// PDE: -Alpha * Laplacian(u) + Kappa * u = f(x,y) on (0,1)^2, u = 0 on boundary.
// When ManufacturedEigenmode is true, f(x,y) = (2*pi^2*Alpha + Kappa)*sin(pi*x)*sin(pi*y)
// so the exact analytical solution is u*(x,y) = sin(pi*x)*sin(pi*y).
type Config struct {
	GridNx                int     `json:"gridNx"`                // number of intervals along X (>= 2)
	GridNy                int     `json:"gridNy"`                // number of intervals along Y (>= 2)
	Alpha                 float64 `json:"alpha"`                 // diffusivity (> 0)
	Kappa                 float64 `json:"kappa"`                 // Helmholtz reaction coefficient (>= 0)
	UniformSource         float64 `json:"uniformSource"`         // constant source if !ManufacturedEigenmode
	ManufacturedEigenmode bool    `json:"manufacturedEigenmode"` // use sin(pi x)sin(pi y) benchmark
}

// Solution summarizes the 2D P1 Finite Element mesh, linear system, and error norms.
type Solution struct {
	NumVertices   int         `json:"numVertices"`
	NumTriangles  int         `json:"numTriangles"`
	InteriorDOFs  int         `json:"interiorDOFs"`
	MaxSolution   float64     `json:"maxSolution"`
	CenterValue   float64     `json:"centerValue"`
	EnergyNorm    float64     `json:"energyNorm"`
	L2Error       float64     `json:"l2Error"`
	LInfError     float64     `json:"lInfError"`
	GridValues    [][]float64 `json:"gridValues"` // [ny+1][nx+1] nodal solution values
}

// SolveEllipticP12D assembles and solves the P1 Galerkin Finite Element system on [0,1]^2.
func SolveEllipticP12D(cfg Config) (Solution, error) {
	nx, ny := cfg.GridNx, cfg.GridNy
	if nx < 2 || ny < 2 || nx > 40 || ny > 40 {
		return Solution{}, errors.New("fem: gridNx and gridNy must be in [2, 40]")
	}
	alpha := cfg.Alpha
	if alpha <= 0 || math.IsNaN(alpha) {
		alpha = 1.0
	}
	if cfg.Kappa < 0 || math.IsNaN(cfg.Kappa) {
		return Solution{}, errors.New("fem: kappa must be >= 0")
	}

	numV := (nx + 1) * (ny + 1)
	vx := make([]float64, numV)
	vy := make([]float64, numV)
	isBoundary := make([]bool, numV)
	dofMap := make([]int, numV)
	nDOF := 0

	for j := 0; j <= ny; j++ {
		y := float64(j) / float64(ny)
		for i := 0; i <= nx; i++ {
			x := float64(i) / float64(nx)
			vid := j*(nx+1) + i
			vx[vid] = x
			vy[vid] = y
			if i == 0 || i == nx || j == 0 || j == ny {
				isBoundary[vid] = true
				dofMap[vid] = -1
			} else {
				dofMap[vid] = nDOF
				nDOF++
			}
		}
	}

	// Triangulate each grid cell into 2 counter-clockwise P1 triangles
	type tri [3]int
	tris := make([]tri, 0, 2*nx*ny)
	for j := 0; j < ny; j++ {
		for i := 0; i < nx; i++ {
			v00 := j*(nx+1) + i
			v10 := j*(nx+1) + (i + 1)
			v01 := (j+1)*(nx+1) + i
			v11 := (j+1)*(nx+1) + (i + 1)
			tris = append(tris, tri{v00, v10, v11}, tri{v00, v11, v01})
		}
	}

	K := make([][]float64, nDOF)
	for i := 0; i < nDOF; i++ {
		K[i] = make([]float64, nDOF)
	}
	F := make([]float64, nDOF)

	sourceFn := func(x, y float64) float64 {
		if cfg.ManufacturedEigenmode {
			return (2.0*math.Pi*math.Pi*alpha + cfg.Kappa) * math.Sin(math.Pi*x) * math.Sin(math.Pi*y)
		}
		if cfg.UniformSource != 0 {
			return cfg.UniformSource
		}
		return 1.0
	}

	// Assemble element stiffness, mass, and 3-midpoint quadrature load vector
	for _, t := range tris {
		i0, i1, i2 := t[0], t[1], t[2]
		x0, y0 := vx[i0], vy[i0]
		x1, y1 := vx[i1], vy[i1]
		x2, y2 := vx[i2], vy[i2]

		detJ := (x1-x0)*(y2-y0) - (x2-x0)*(y1-y0)
		area := 0.5 * math.Abs(detJ)
		if area <= 1e-16 {
			continue
		}

		// Gradients of barycentric basis functions: grad(phi_m) = [b_m, c_m] / (2*area)
		b := [3]float64{y1 - y2, y2 - y0, y0 - y1}
		c := [3]float64{x2 - x1, x0 - x2, x1 - x0}

		// 3 edge midpoints for exact degree-2 quadrature on triangle
		mx := [3]float64{0.5 * (x0 + x1), 0.5 * (x1 + x2), 0.5 * (x2 + x0)}
		my := [3]float64{0.5 * (y0 + y1), 0.5 * (y1 + y2), 0.5 * (y2 + y0)}
		// Barycentric coordinates of the 3 edge midpoints
		midPhi := [3][3]float64{
			{0.5, 0.5, 0.0},
			{0.0, 0.5, 0.5},
			{0.5, 0.0, 0.5},
		}
		fMid := [3]float64{
			sourceFn(mx[0], my[0]),
			sourceFn(mx[1], my[1]),
			sourceFn(mx[2], my[2]),
		}

		for m := 0; m < 3; m++ {
			dm := dofMap[t[m]]
			if dm < 0 {
				continue
			}
			// Load integral via 3-midpoint rule
			load := 0.0
			for q := 0; q < 3; q++ {
				load += fMid[q] * midPhi[q][m]
			}
			F[dm] += (area / 3.0) * load

			for n := 0; n < 3; n++ {
				dn := dofMap[t[n]]
				if dn < 0 {
					continue
				}
				stiff := alpha * (b[m]*b[n] + c[m]*c[n]) / (4.0 * area)
				mass := cfg.Kappa * area / 12.0
				if m == n {
					mass *= 2.0
				}
				K[dm][dn] += stiff + mass
			}
		}
	}

	// Solve K * u = F via Gaussian elimination with partial pivoting
	uDOF := solveDenseFEM(K, F)

	// Compute energy norm sqrt(u^T K u)
	energySq := 0.0
	for i := 0; i < nDOF; i++ {
		rowDot := 0.0
		for j := 0; j < nDOF; j++ {
			rowDot += K[i][j] * uDOF[j]
		}
		energySq += uDOF[i] * rowDot
	}

	grid := make([][]float64, ny+1)
	maxU := 0.0
	var l2Sq, lInf float64
	cellArea := 1.0 / float64(nx*ny)

	for j := 0; j <= ny; j++ {
		grid[j] = make([]float64, nx+1)
		for i := 0; i <= nx; i++ {
			vid := j*(nx+1) + i
			uVal := 0.0
			if d := dofMap[vid]; d >= 0 {
				uVal = uDOF[d]
			}
			grid[j][i] = uVal
			if uVal > maxU {
				maxU = uVal
			}
			if cfg.ManufacturedEigenmode {
				exact := math.Sin(math.Pi*vx[vid]) * math.Sin(math.Pi*vy[vid])
				errVal := math.Abs(uVal - exact)
				if errVal > lInf {
					lInf = errVal
				}
				l2Sq += errVal * errVal * cellArea
			}
		}
	}

	centerVal := grid[ny/2][nx/2]

	return Solution{
		NumVertices:  numV,
		NumTriangles: len(tris),
		InteriorDOFs: nDOF,
		MaxSolution:  maxU,
		CenterValue:  centerVal,
		EnergyNorm:   math.Sqrt(math.Max(0, energySq)),
		L2Error:      math.Sqrt(l2Sq),
		LInfError:    lInf,
		GridValues:   grid,
	}, nil
}

func solveDenseFEM(A [][]float64, b []float64) []float64 {
	n := len(b)
	M := make([][]float64, n)
	for i := 0; i < n; i++ {
		M[i] = make([]float64, n+1)
		copy(M[i], A[i])
		M[i][n] = b[i]
	}
	for k := 0; k < n; k++ {
		piv := k
		maxAbs := math.Abs(M[k][k])
		for i := k + 1; i < n; i++ {
			if v := math.Abs(M[i][k]); v > maxAbs {
				maxAbs = v
				piv = i
			}
		}
		M[k], M[piv] = M[piv], M[k]
		diag := M[k][k]
		if math.Abs(diag) < 1e-15 {
			continue
		}
		for j := k; j <= n; j++ {
			M[k][j] /= diag
		}
		for i := 0; i < n; i++ {
			if i == k {
				continue
			}
			f := M[i][k]
			if f == 0 {
				continue
			}
			for j := k; j <= n; j++ {
				M[i][j] -= f * M[k][j]
			}
		}
	}
	x := make([]float64, n)
	for i := 0; i < n; i++ {
		x[i] = M[i][n]
	}
	return x
}
