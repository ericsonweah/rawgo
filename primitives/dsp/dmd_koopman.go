package dsp

import (
	"errors"
	"math"
)

// CompanionDMDKoopmanReport summarizes an embedded Dynamic Mode Decomposition (DMD) analysis inside primitives/dsp.
type CompanionDMDKoopmanReport struct {
	TruncationRank           int       `json:"truncation_rank"`
	SingularValues           []float64 `json:"singular_values"`
	DominantModulus          float64   `json:"dominant_modulus"`
	DominantGrowthRate       float64   `json:"dominant_growth_rate"`
	DominantFrequencyHz      float64   `json:"dominant_frequency_hz"`
	RelativeReconstructionL2 float64   `json:"relative_reconstruction_l2"`
	SpectralInvariantsValid  bool      `json:"spectral_invariants_valid"`
}

// AnalyzeSignalKoopmanDMD runs an embedded rank-2 Peter Schmid Dynamic Mode Decomposition (DMD) on a spatiotemporal
// snapshot matrix inside primitives/dsp.
// Origin: Adapted from RawGo's primitives/dmd (self-contained copy per RawGo standalone primitive policy).
func AnalyzeSignalKoopmanDMD(snapshots [][]float64, dt float64) (CompanionDMDKoopmanReport, error) {
	n := len(snapshots)
	if n < 2 || len(snapshots[0]) < 3 {
		return CompanionDMDKoopmanReport{}, errors.New("dsp: snapshots require at least 2 states and 3 time steps")
	}
	if dt <= 0 {
		dt = 1.0
	}
	m := len(snapshots[0]) - 1
	X := make([][]float64, n)
	Xp := make([][]float64, n)
	for i := 0; i < n; i++ {
		X[i] = snapshots[i][:m]
		Xp[i] = snapshots[i][1 : m+1]
	}

	// Compute Gram matrix H = X X^T (n x n) and extract top-2 POD modes via 2D/Jacobi
	H := make([][]float64, n)
	for i := 0; i < n; i++ {
		H[i] = make([]float64, n)
		for j := 0; j < n; j++ {
			sum := 0.0
			for t := 0; t < m; t++ {
				sum += X[i][t] * X[j][t]
			}
			H[i][j] = sum
		}
	}

	// Symmetric Jacobi on H (n x n)
	U := make([][]float64, n)
	for i := 0; i < n; i++ {
		U[i] = make([]float64, n)
		U[i][i] = 1.0
	}
	for sweep := 0; sweep < 60; sweep++ {
		maxOff := 0.0
		p, q := 0, 1
		for i := 0; i < n; i++ {
			for j := i + 1; j < n; j++ {
				if math.Abs(H[i][j]) > maxOff {
					maxOff = math.Abs(H[i][j])
					p, q = i, j
				}
			}
		}
		if maxOff < 1e-14 {
			break
		}
		tau := (H[q][q] - H[p][p]) / (2.0 * H[p][q])
		var t float64
		if tau >= 0 {
			t = 1.0 / (tau + math.Sqrt(1.0+tau*tau))
		} else {
			t = -1.0 / (-tau + math.Sqrt(1.0+tau*tau))
		}
		c := 1.0 / math.Sqrt(1.0+t*t)
		s := t * c
		app, aqq, apq := H[p][p], H[q][q], H[p][q]
		H[p][p] = app - t*apq
		H[q][q] = aqq + t*apq
		H[p][q], H[q][p] = 0, 0
		for k := 0; k < n; k++ {
			if k != p && k != q {
				hkp, hkq := H[k][p], H[k][q]
				H[k][p] = c*hkp - s*hkq
				H[p][k] = H[k][p]
				H[k][q] = s*hkp + c*hkq
				H[q][k] = H[k][q]
			}
			ukp, ukq := U[k][p], U[k][q]
			U[k][p] = c*ukp - s*ukq
			U[k][q] = s*ukp + c*ukq
		}
	}

	// Pick top-2 eigenvectors of H
	idx0, idx1 := 0, 1
	if H[idx1][idx1] > H[idx0][idx0] {
		idx0, idx1 = idx1, idx0
	}
	for i := 2; i < n; i++ {
		if H[i][i] > H[idx0][idx0] {
			idx1 = idx0
			idx0 = i
		} else if H[i][i] > H[idx1][idx1] {
			idx1 = i
		}
	}
	topIdx := [2]int{idx0, idx1}
	sigmas := make([]float64, 2)
	Ur := make([][]float64, n)
	for i := 0; i < n; i++ {
		Ur[i] = []float64{U[i][topIdx[0]], U[i][topIdx[1]]}
	}
	for k := 0; k < 2; k++ {
		ev := H[topIdx[k]][topIdx[k]]
		if ev < 0 {
			ev = 0
		}
		sigmas[k] = math.Sqrt(ev)
	}

	// Project Z = Ur^T X (2 x m) and Zp = Ur^T Xp (2 x m)
	// Reduced operator Atilde = Zp * Z^T * (Z * Z^T)^{-1} = Zp * Vr * Sigma_r^{-1}
	var Z, Zp [2][]float64
	for k := 0; k < 2; k++ {
		Z[k] = make([]float64, m)
		Zp[k] = make([]float64, m)
		for t := 0; t < m; t++ {
			s1, s2 := 0.0, 0.0
			for i := 0; i < n; i++ {
				s1 += Ur[i][k] * X[i][t]
				s2 += Ur[i][k] * Xp[i][t]
			}
			Z[k][t] = s1
			Zp[k][t] = s2
		}
	}

	var Atilde [2][2]float64
	for i := 0; i < 2; i++ {
		for j := 0; j < 2; j++ {
			sum := 0.0
			for t := 0; t < m; t++ {
				sum += Zp[i][t] * Z[j][t]
			}
			Atilde[i][j] = sum / (sigmas[j] * sigmas[j])
		}
	}

	tr := Atilde[0][0] + Atilde[1][1]
	det := Atilde[0][0]*Atilde[1][1] - Atilde[0][1]*Atilde[1][0]
	disc := tr*tr - 4.0*det
	var re, im float64
	if disc >= 0 {
		re = 0.5 * (tr + math.Sqrt(disc))
		im = 0
	} else {
		re = 0.5 * tr
		im = 0.5 * math.Sqrt(-disc)
	}
	mod := math.Hypot(re, im)
	growth := math.Log(mod) / dt
	freqHz := math.Atan2(im, re) / (2.0 * math.Pi * dt)

	// Reconstruction error
	errSq, normSq := 0.0, 0.0
	for t := 0; t < m; t++ {
		n0 := Atilde[0][0]*Z[0][t] + Atilde[0][1]*Z[1][t]
		n1 := Atilde[1][0]*Z[0][t] + Atilde[1][1]*Z[1][t]
		for i := 0; i < n; i++ {
			pred := Ur[i][0]*n0 + Ur[i][1]*n1
			diff := pred - Xp[i][t]
			errSq += diff * diff
			normSq += Xp[i][t] * Xp[i][t]
		}
	}
	relErr := math.Sqrt(errSq / normSq)

	return CompanionDMDKoopmanReport{
		TruncationRank:           2,
		SingularValues:           sigmas,
		DominantModulus:          mod,
		DominantGrowthRate:       growth,
		DominantFrequencyHz:      math.Abs(freqHz),
		RelativeReconstructionL2: relErr,
		SpectralInvariantsValid:  relErr < 1e-9,
	}, nil
}
