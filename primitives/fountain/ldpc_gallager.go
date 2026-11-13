// Package fountain includes self-contained Robert Gallager LDPC Tanner-graph soft-decision
// Sum-Product belief propagation and GF(2) generator verification incorporated from
// github.com/ericsonweah/rawgo/primitives/ldpc per RawGo's zero-dependency policy.
package fountain

import (
	"errors"
	"math"
)

// LDPCGallagerReport summarizes GF(2) systematic LDPC encoding and iterative soft-decision
// Sum-Product Tanner-graph belief propagation inside primitives/fountain.
type LDPCGallagerReport struct {
	CodeLengthN                    int   `json:"code_length_n"`
	DimensionK                     int   `json:"dimension_k"`
	InitialBitErrors               int   `json:"initial_bit_errors"`
	FinalBitErrors                 int   `json:"final_bit_errors"`
	IterationsExecuted             int   `json:"iterations_executed"`
	DecodedCodeword                []int `json:"decoded_codeword"`
	GeneratorOrthogonalityVerified bool  `json:"generator_orthogonality_verified"`
	ZeroSyndromeVerified           bool  `json:"zero_syndrome_verified"`
	CodewordRecoveredVerified      bool  `json:"codeword_recovered_verified"`
}

func ldpcClamp(v float64) float64 {
	if v > 36.0 {
		return 36.0
	}
	if v < -36.0 {
		return -36.0
	}
	return v
}

// DecodeLDPCGallagerSumProduct synthesizes a systematic GF(2) generator for parityMatrixH,
// verifies G * H^T = 0 (mod 2), and executes Gallager's LLR Sum-Product belief propagation
// inside primitives/fountain (zero sibling imports).
func DecodeLDPCGallagerSumProduct(parityMatrixH [][]int, messageBits []int, receivedBPSK []float64, sigma float64, maxIter int) (LDPCGallagerReport, error) {
	m := len(parityMatrixH)
	if m == 0 || len(parityMatrixH[0]) <= m {
		return LDPCGallagerReport{}, errors.New("fountain: invalid LDPC parity matrix")
	}
	n := len(parityMatrixH[0])
	if len(receivedBPSK) != n {
		return LDPCGallagerReport{}, errors.New("fountain: receivedBPSK length mismatch")
	}
	rref := make([][]int, m)
	for i := 0; i < m; i++ {
		if len(parityMatrixH[i]) != n {
			return LDPCGallagerReport{}, errors.New("fountain: ragged parity matrix")
		}
		rref[i] = append([]int(nil), parityMatrixH[i]...)
	}
	isPiv := make([]bool, n)
	var pivCols, infoCols []int
	r := 0
	for col := 0; col < n && r < m; col++ {
		sel := -1
		for row := r; row < m; row++ {
			if rref[row][col] == 1 {
				sel = row
				break
			}
		}
		if sel == -1 {
			continue
		}
		rref[r], rref[sel] = rref[sel], rref[r]
		for row := 0; row < m; row++ {
			if row != r && rref[row][col] == 1 {
				for j := col; j < n; j++ {
					rref[row][j] ^= rref[r][j]
				}
			}
		}
		isPiv[col] = true
		pivCols = append(pivCols, col)
		r++
	}
	for col := 0; col < n; col++ {
		if !isPiv[col] {
			infoCols = append(infoCols, col)
		}
	}
	k := len(infoCols)
	if len(messageBits) != k {
		return LDPCGallagerReport{}, errors.New("fountain: messageBits length mismatch")
	}
	g := make([][]int, k)
	for a, fCol := range infoCols {
		row := make([]int, n)
		row[fCol] = 1
		for i, pCol := range pivCols {
			row[pCol] = rref[i][fCol]
		}
		g[a] = row
	}
	orthOK := true
	for a := 0; a < k && orthOK; a++ {
		for c := 0; c < m; c++ {
			dot := 0
			for j := 0; j < n; j++ {
				dot ^= (g[a][j] & parityMatrixH[c][j])
			}
			if dot != 0 {
				orthOK = false
				break
			}
		}
	}

	tx := make([]int, n)
	for a, b := range messageBits {
		if b == 1 {
			for j := 0; j < n; j++ {
				tx[j] ^= g[a][j]
			}
		}
	}
	if sigma <= 0 {
		sigma = 0.65
	}
	if maxIter <= 0 {
		maxIter = 40
	}
	l0 := make([]float64, n)
	dec := make([]int, n)
	initErrs := 0
	for j, y := range receivedBPSK {
		l0[j] = ldpcClamp(2.0 * y / (sigma * sigma))
		if l0[j] < 0 {
			dec[j] = 1
		}
		if dec[j] != tx[j] {
			initErrs++
		}
	}

	cVars := make([][]int, m)
	vChecks := make([][]int, n)
	mVtoC := make([][]float64, m)
	mCtoV := make([][]float64, m)
	for c := 0; c < m; c++ {
		mVtoC[c] = make([]float64, n)
		mCtoV[c] = make([]float64, n)
		for v := 0; v < n; v++ {
			if parityMatrixH[c][v] == 1 {
				cVars[c] = append(cVars[c], v)
				vChecks[v] = append(vChecks[v], c)
				mVtoC[c][v] = l0[v]
			}
		}
	}
	synWeight := func() int {
		w := 0
		for c := 0; c < m; c++ {
			s := 0
			for _, v := range cVars[c] {
				s ^= dec[v]
			}
			w += s
		}
		return w
	}

	iters := 0
	for synWeight() > 0 && iters < maxIter {
		iters++
		for c := 0; c < m; c++ {
			for _, vt := range cVars[c] {
				prod := 1.0
				for _, vo := range cVars[c] {
					if vo == vt {
						continue
					}
					t := math.Tanh(0.5 * mVtoC[c][vo])
					if t > 1-1e-15 {
						t = 1 - 1e-15
					} else if t < -1+1e-15 {
						t = -1 + 1e-15
					}
					prod *= t
				}
				if prod > 1-1e-15 {
					prod = 1 - 1e-15
				} else if prod < -1+1e-15 {
					prod = -1 + 1e-15
				}
				mCtoV[c][vt] = ldpcClamp(2.0 * math.Atanh(prod))
			}
		}
		for v := 0; v < n; v++ {
			tot := l0[v]
			for _, c := range vChecks[v] {
				tot += mCtoV[c][v]
			}
			if tot < 0 {
				dec[v] = 1
			} else {
				dec[v] = 0
			}
			for _, c := range vChecks[v] {
				mVtoC[c][v] = ldpcClamp(tot - mCtoV[c][v])
			}
		}
	}

	finalErrs := 0
	for j := 0; j < n; j++ {
		if dec[j] != tx[j] {
			finalErrs++
		}
	}
	return LDPCGallagerReport{
		CodeLengthN:                    n,
		DimensionK:                     k,
		InitialBitErrors:               initErrs,
		FinalBitErrors:                 finalErrs,
		IterationsExecuted:             iters,
		DecodedCodeword:                dec,
		GeneratorOrthogonalityVerified: orthOK,
		ZeroSyndromeVerified:           synWeight() == 0,
		CodewordRecoveredVerified:      finalErrs == 0,
	}, nil
}
