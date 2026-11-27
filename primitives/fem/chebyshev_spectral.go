package fem

import (
	"errors"
	"math"
)

// ChebyshevSpectral2DSolution summarizes a 2D Tensor-Product Chebyshev-Gauss-Lobatto
// Pseudospectral Helmholtz/Poisson solve on [0, 1]^2 inside primitives/fem.
type ChebyshevSpectral2DSolution struct {
	DegreeN                     int         `json:"degree_n"`
	InteriorDOFs                int         `json:"interior_dofs"`
	CenterApproximate           float64     `json:"center_approximate"`
	LInfError                   float64     `json:"linf_error"`
	PDEResidualLInf             float64     `json:"pde_residual_linf"`
	DiffMatrixRowSumMaxAbs      float64     `json:"diff_matrix_row_sum_max_abs"`
	GridValues                  [][]float64 `json:"grid_values"`
	NullspaceZeroRowSumVerified bool        `json:"nullspace_zero_row_sum_verified"`
	SpectralAccuracyVerified    bool        `json:"spectral_accuracy_verified"`
}

// SolveHelmholtzChebyshevSpectral2D solves -Alpha * Laplacian(u) + Kappa * u = f(x,y) on [0, 1]^2
// with homogeneous Dirichlet boundary conditions for manufactured eigenmode u*(x,y) = sin(pi*x)*sin(pi*y)
// using a 2D Kronecker-sum Trefethen Chebyshev-Gauss-Lobatto collocation operator inside primitives/fem.
func SolveHelmholtzChebyshevSpectral2D(degreeN int, alpha, kappa float64) (ChebyshevSpectral2DSolution, error) {
	if degreeN < 4 || degreeN > 24 {
		return ChebyshevSpectral2DSolution{}, errors.New("fem: Chebyshev degreeN must be in [4, 24]")
	}
	if alpha <= 0 || math.IsNaN(alpha) {
		alpha = 1.0
	}
	if kappa < 0 || math.IsNaN(kappa) {
		return ChebyshevSpectral2DSolution{}, errors.New("fem: kappa must be >= 0")
	}

	m := degreeN + 1
	nodes := make([]float64, m)
	for j := 0; j <= degreeN; j++ {
		nodes[j] = 0.5 + 0.5*math.Cos(float64(j)*math.Pi/float64(degreeN))
	}

	d1 := make([][]float64, m)
	for i := 0; i < m; i++ {
		d1[i] = make([]float64, m)
	}
	cw := func(idx int) float64 {
		if idx == 0 || idx == degreeN {
			return 2.0
		}
		return 1.0
	}
	for i := 0; i <= degreeN; i++ {
		var rs float64
		ci := cw(i)
		for j := 0; j <= degreeN; j++ {
			if i == j {
				continue
			}
			sgn := 1.0
			if (i+j)%2 != 0 {
				sgn = -1.0
			}
			dx := -2.0 * math.Sin(float64(i+j)*math.Pi/(2.0*float64(degreeN))) * math.Sin(float64(i-j)*math.Pi/(2.0*float64(degreeN)))
			val := (ci / cw(j)) * sgn / dx * 2.0 // chain rule d/dx = 2 * d/dx_ref on [0, 1]
			d1[i][j] = val
			rs += val
		}
		d1[i][i] = -rs
	}

	d2 := make([][]float64, m)
	var rowSumMax float64
	for i := 0; i <= degreeN; i++ {
		d2[i] = make([]float64, m)
		var off float64
		for j := 0; j <= degreeN; j++ {
			if i == j {
				continue
			}
			var s float64
			for k := 0; k <= degreeN; k++ {
				s += d1[i][k] * d1[k][j]
			}
			d2[i][j] = s
			off += s
		}
		d2[i][i] = -off

		var rs1, rs2, l1a, l1b float64
		for j := 0; j <= degreeN; j++ {
			rs1 += d1[i][j]
			l1a += math.Abs(d1[i][j])
			rs2 += d2[i][j]
			l1b += math.Abs(d2[i][j])
		}
		rowSumMax = math.Max(rowSumMax, math.Max(math.Abs(rs1)/(1.0+l1a), math.Abs(rs2)/(1.0+l1b)))
	}

	m1 := degreeN - 1
	nDOF := m1 * m1
	op := make([][]float64, nDOF)
	for r := 0; r < nDOF; r++ {
		op[r] = make([]float64, nDOF)
	}
	rhs := make([]float64, nDOF)
	scaleF := 2.0*math.Pi*math.Pi*alpha + kappa

	for iy := 1; iy < degreeN; iy++ {
		y := nodes[iy]
		for ix := 1; ix < degreeN; ix++ {
			x := nodes[ix]
			row := (iy-1)*m1 + (ix - 1)
			rhs[row] = scaleF * math.Sin(math.Pi*x) * math.Sin(math.Pi*y)
			op[row][row] += kappa
			for jx := 1; jx < degreeN; jx++ {
				op[row][(iy-1)*m1+(jx-1)] += -alpha * d2[ix][jx]
			}
			for jy := 1; jy < degreeN; jy++ {
				op[row][(jy-1)*m1+(ix-1)] += -alpha * d2[iy][jy]
			}
		}
	}

	sol := solveDenseFEM(op, rhs)

	grid := make([][]float64, m)
	for j := 0; j < m; j++ {
		grid[j] = make([]float64, m)
	}
	maxErr, maxRes := 0.0, 0.0
	for iy := 1; iy < degreeN; iy++ {
		y := nodes[iy]
		for ix := 1; ix < degreeN; ix++ {
			x := nodes[ix]
			row := (iy-1)*m1 + (ix - 1)
			grid[iy][ix] = sol[row]
			ex := math.Sin(math.Pi*x) * math.Sin(math.Pi*y)
			if e := math.Abs(sol[row] - ex); e > maxErr {
				maxErr = e
			}
			var lv float64
			for c := 0; c < nDOF; c++ {
				lv += op[row][c] * sol[c]
			}
			if r := math.Abs(lv - rhs[row]); r > maxRes {
				maxRes = r
			}
		}
	}

	centerVal := 0.0
	if degreeN%2 == 0 {
		centerVal = grid[degreeN/2][degreeN/2]
	}

	return ChebyshevSpectral2DSolution{
		DegreeN:                     degreeN,
		InteriorDOFs:                nDOF,
		CenterApproximate:           centerVal,
		LInfError:                   maxErr,
		PDEResidualLInf:             maxRes,
		DiffMatrixRowSumMaxAbs:      rowSumMax,
		GridValues:                  grid,
		NullspaceZeroRowSumVerified: rowSumMax <= 1e-14,
		SpectralAccuracyVerified:    maxErr <= 1e-10,
	}, nil
}
