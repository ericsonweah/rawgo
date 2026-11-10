package tensor

import (
	"fmt"
	"math"
)

// TensorMultigridPoissonReport summarizes a 2D tensor-grid Geometric Multigrid V-Cycle solve.
type TensorMultigridPoissonReport struct {
	Levels                   int     `json:"levels"`
	FinestGridSize           int     `json:"finest_grid_size"`
	Cycles                   int     `json:"cycles"`
	InitialResidualL2        float64 `json:"initial_residual_l2"`
	FinalResidualL2          float64 `json:"final_residual_l2"`
	AverageConvergenceFactor float64 `json:"average_convergence_factor"`
	ManufacturedL2Error      float64 `json:"manufactured_l2_error"`
	CenterValue              float64 `json:"center_value"`
}

// SolveTensorPoissonMultigridVCycle solves the 2D Poisson equation -Laplacian(U) = F on a dyadic
// tensor grid of size (2^levels + 1) x (2^levels + 1) using Geometric Multigrid V-Cycles.
// Self-contained inside primitives/tensor (zero sibling imports).
func SolveTensorPoissonMultigridVCycle(levels, vCycles int) (TensorMultigridPoissonReport, error) {
	if levels < 2 || levels > 7 || vCycles < 1 || vCycles > 50 {
		return TensorMultigridPoissonReport{}, fmt.Errorf("tensor: invalid multigrid levels or vCycles")
	}

	u := make([][]float64, levels)
	f := make([][]float64, levels)
	r := make([][]float64, levels)
	nG := make([]int, levels)
	hG := make([]float64, levels)
	for l := 0; l < levels; l++ {
		nl := (1 << uint(l+1)) + 1
		nG[l] = nl
		hG[l] = 1.0 / float64(nl-1)
		u[l] = make([]float64, nl*nl)
		f[l] = make([]float64, nl*nl)
		r[l] = make([]float64, nl*nl)
	}

	top := levels - 1
	nf := nG[top]
	hf := hG[top]
	scaleF := 2.0 * math.Pi * math.Pi
	for j := 1; j < nf-1; j++ {
		sy := math.Sin(math.Pi * float64(j) * hf)
		for i := 1; i < nf-1; i++ {
			sx := math.Sin(math.Pi * float64(i) * hf)
			f[top][j*nf+i] = scaleF * sx * sy
		}
	}

	smooth := func(l, sweeps int) {
		nl := nG[l]
		h2 := hG[l] * hG[l]
		ul, fl := u[l], f[l]
		for sw := 0; sw < sweeps; sw++ {
			for color := 0; color < 2; color++ {
				for j := 1; j < nl-1; j++ {
					for i := 1; i < nl-1; i++ {
						if (i+j)&1 != color {
							continue
						}
						idx := j*nl + i
						ul[idx] = 0.25 * (h2*fl[idx] + ul[idx-1] + ul[idx+1] + ul[idx-nl] + ul[idx+nl])
					}
				}
			}
		}
	}

	residual := func(l int) float64 {
		nl := nG[l]
		hl := hG[l]
		invH2 := 1.0 / (hl * hl)
		ul, fl, rl := u[l], f[l], r[l]
		sum := 0.0
		for j := 1; j < nl-1; j++ {
			for i := 1; i < nl-1; i++ {
				idx := j*nl + i
				au := (4.0*ul[idx] - ul[idx-1] - ul[idx+1] - ul[idx-nl] - ul[idx+nl]) * invH2
				res := fl[idx] - au
				rl[idx] = res
				sum += res * res
			}
		}
		return math.Sqrt(sum * hl * hl)
	}

	var vCycle func(l int)
	vCycle = func(l int) {
		if l == 0 {
			h2 := hG[0] * hG[0]
			u[0][4] = 0.25 * h2 * f[0][4]
			return
		}
		smooth(l, 2)
		_ = residual(l)
		nF, nC := nG[l], nG[l-1]
		rf, fc, uc := r[l], f[l-1], u[l-1]
		for i := range uc {
			uc[i] = 0
			fc[i] = 0
		}
		for jc := 1; jc < nC-1; jc++ {
			jf := 2 * jc
			for ic := 1; ic < nC-1; ic++ {
				ifine := 2 * ic
				c := jf*nF + ifine
				fc[jc*nC+ic] = (4.0*rf[c] + 2.0*(rf[c-1]+rf[c+1]+rf[c-nF]+rf[c+nF]) + rf[c-nF-1] + rf[c-nF+1] + rf[c+nF-1] + rf[c+nF+1]) / 16.0
			}
		}
		vCycle(l - 1)
		uf := u[l]
		for jc := 0; jc < nC-1; jc++ {
			jf := 2 * jc
			for ic := 0; ic < nC-1; ic++ {
				ifine := 2 * ic
				c00 := uc[jc*nC+ic]
				c10 := uc[jc*nC+ic+1]
				c01 := uc[(jc+1)*nC+ic]
				c11 := uc[(jc+1)*nC+ic+1]
				if jf > 0 && ifine > 0 {
					uf[jf*nF+ifine] += c00
				}
				if jf > 0 && ifine+1 < nF-1 {
					uf[jf*nF+ifine+1] += 0.5 * (c00 + c10)
				}
				if jf+1 < nF-1 && ifine > 0 {
					uf[(jf+1)*nF+ifine] += 0.5 * (c00 + c01)
				}
				if jf+1 < nF-1 && ifine+1 < nF-1 {
					uf[(jf+1)*nF+ifine+1] += 0.25 * (c00 + c10 + c01 + c11)
				}
			}
		}
		smooth(l, 2)
	}

	initRes := residual(top)
	for c := 0; c < vCycles; c++ {
		vCycle(top)
	}
	finalRes := residual(top)
	avgFactor := math.Pow(finalRes/initRes, 1.0/float64(vCycles))

	errSq := 0.0
	for j := 0; j < nf; j++ {
		sy := math.Sin(math.Pi * float64(j) * hf)
		for i := 0; i < nf; i++ {
			exact := math.Sin(math.Pi*float64(i)*hf) * sy
			d := u[top][j*nf+i] - exact
			errSq += d * d
		}
	}
	mid := nf / 2
	return TensorMultigridPoissonReport{
		Levels:                   levels,
		FinestGridSize:           nf,
		Cycles:                   vCycles,
		InitialResidualL2:        initRes,
		FinalResidualL2:          finalRes,
		AverageConvergenceFactor: avgFactor,
		ManufacturedL2Error:      math.Sqrt(errSq * hf * hf),
		CenterValue:              u[top][mid*nf+mid],
	}, nil
}
