package ldpc

import (
	"errors"
	"fmt"
	"math"
)

var (
	// ErrInvalidParityMatrix indicates malformed dimensions or non-binary entries in H.
	ErrInvalidParityMatrix = errors.New("ldpc: invalid binary parity-check matrix H (require 1 <= m < n and entries in {0,1})")
	// ErrInvalidChannelInput indicates invalid message bits, channel observations, or algorithm name.
	ErrInvalidChannelInput = errors.New("ldpc: invalid message vector, channel LLRs, or decoder algorithm")
)

// DecodeRequest configures Robert Gallager Low-Density Parity-Check (LDPC) GF(2) systematic
// encoding, Tanner bipartite girth auditing, and iterative soft-decision Sum-Product / Min-Sum decoding.
type DecodeRequest struct {
	ParityMatrixH     [][]int   `json:"parity_matrix_h"`               // m x n binary parity-check matrix
	MessageBits       []int     `json:"message_bits,omitempty"`        // k = n - rank_2(H) systematic message bits
	ChannelLLRs       []float64 `json:"channel_llrs,omitempty"`        // optional explicit n-vector log(P(c=0|y)/P(c=1|y))
	ReceivedBPSK      []float64 `json:"received_bpsk,omitempty"`       // optional y_j = (1 - 2 c_j) + noise_j
	NoiseSigma        float64   `json:"noise_sigma,omitempty"`         // AWGN std dev sigma > 0 for ReceivedBPSK (default 0.65)
	Algorithm         string    `json:"algorithm,omitempty"`           // "sum_product" (default) or "min_sum"
	MinSumScale       float64   `json:"min_sum_scale,omitempty"`       // normalization alpha in (0,1] for min_sum (default 0.75)
	MaxIterations     int       `json:"max_iterations,omitempty"`      // default 50
}

// DecodeResult summarizes the GF(2) systematic generator, Tanner graph girth, soft-decision
// Belief Propagation convergence, syndrome check, and Maximum-Likelihood coset cross-verification.
type DecodeResult struct {
	CodeLengthN                    int       `json:"code_length_n"`
	NumChecksM                     int       `json:"num_checks_m"`
	GF2Rank                        int       `json:"gf2_rank"`
	DimensionK                     int       `json:"dimension_k"`
	CodeRate                       float64   `json:"code_rate"`
	Algorithm                      string    `json:"algorithm"`
	TannerGirth                    int       `json:"tanner_girth"`
	InformationColumns             []int     `json:"information_columns"`
	PivotColumns                   []int     `json:"pivot_columns"`
	GeneratorMatrixG               [][]int   `json:"generator_matrix_g"`
	TransmittedCodeword            []int     `json:"transmitted_codeword,omitempty"`
	InitialHardBits                []int     `json:"initial_hard_bits"`
	InitialBitErrors               int       `json:"initial_bit_errors"`
	DecodedCodeword                []int     `json:"decoded_codeword"`
	DecodedMessageBits             []int     `json:"decoded_message_bits"`
	PosteriorLLRs                  []float64 `json:"posterior_llrs"`
	SyndromeWeight                 int       `json:"syndrome_weight"`
	FinalBitErrors                 int       `json:"final_bit_errors"`
	IterationsExecuted             int       `json:"iterations_executed"`
	ConvergedZeroSyndrome          bool      `json:"converged_zero_syndrome"`
	MLCodeword                     []int     `json:"ml_codeword,omitempty"`
	Cycle4FreeVerified             bool      `json:"cycle_4_free_verified"`
	GeneratorOrthogonalityVerified bool      `json:"generator_orthogonality_verified"`
	ZeroSyndromeVerified           bool      `json:"zero_syndrome_verified"`
	CodewordRecoveredVerified      bool      `json:"codeword_recovered_verified"`
	MLCosetAgreementVerified       bool      `json:"ml_coset_agreement_verified"`
}

// SynthesizeSystematicGenerator computes the GF(2) reduced row-echelon form of H (m x n) and
// constructs a k x n systematic generator G (k = n - rank_2(H)) satisfying G * H^T = 0 (mod 2)
// without permuting columns of H.
func SynthesizeSystematicGenerator(h [][]int) (g [][]int, rank int, pivCols []int, infoCols []int, err error) {
	m := len(h)
	if m == 0 {
		return nil, 0, nil, nil, ErrInvalidParityMatrix
	}
	n := len(h[0])
	if n <= m {
		return nil, 0, nil, nil, ErrInvalidParityMatrix
	}
	rref := make([][]int, m)
	for i := 0; i < m; i++ {
		if len(h[i]) != n {
			return nil, 0, nil, nil, ErrInvalidParityMatrix
		}
		rref[i] = make([]int, n)
		for j, v := range h[i] {
			if v != 0 && v != 1 {
				return nil, 0, nil, nil, ErrInvalidParityMatrix
			}
			rref[i][j] = v
		}
	}

	isPivot := make([]bool, n)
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
		pivCols = append(pivCols, col)
		isPivot[col] = true
		r++
	}
	for col := 0; col < n; col++ {
		if !isPivot[col] {
			infoCols = append(infoCols, col)
		}
	}
	k := len(infoCols)
	if k == 0 {
		return nil, r, pivCols, infoCols, ErrInvalidParityMatrix
	}

	g = make([][]int, k)
	for a, fCol := range infoCols {
		row := make([]int, n)
		row[fCol] = 1
		for i, pCol := range pivCols {
			row[pCol] = rref[i][fCol]
		}
		g[a] = row
	}
	return g, r, pivCols, infoCols, nil
}

// ComputeTannerGirth computes the exact shortest cycle length in the (n + m)-vertex bipartite
// Tanner graph of H via all-sources BFS (returns 0 if the Tanner graph is a forest).
func ComputeTannerGirth(h [][]int) int {
	m := len(h)
	n := len(h[0])
	tot := n + m
	adj := make([][]int, tot)
	for c := 0; c < m; c++ {
		for v := 0; v < n; v++ {
			if h[c][v] == 1 {
				adj[v] = append(adj[v], n+c)
				adj[n+c] = append(adj[n+c], v)
			}
		}
	}
	best := tot + 1
	dist := make([]int, tot)
	parent := make([]int, tot)
	for src := 0; src < tot; src++ {
		for i := range dist {
			dist[i] = -1
			parent[i] = -1
		}
		dist[src] = 0
		q := []int{src}
		for len(q) > 0 {
			u := q[0]
			q = q[1:]
			if 2*dist[u] >= best {
				break
			}
			for _, w := range adj[u] {
				if dist[w] == -1 {
					dist[w] = dist[u] + 1
					parent[w] = u
					q = append(q, w)
				} else if parent[u] != w {
					cyc := dist[u] + dist[w] + 1
					if cyc < best {
						best = cyc
					}
				}
			}
		}
	}
	if best > tot {
		return 0
	}
	return best
}

func computeSyndromeWeight(h [][]int, cw []int) int {
	wt := 0
	for i := range h {
		s := 0
		for j, hij := range h[i] {
			if hij == 1 {
				s ^= cw[j]
			}
		}
		wt += s
	}
	return wt
}

func verifyGeneratorOrthogonality(g, h [][]int) bool {
	for a := range g {
		for c := range h {
			dot := 0
			for j := range g[a] {
				dot ^= (g[a][j] & h[c][j])
			}
			if dot != 0 {
				return false
			}
		}
	}
	return true
}

func clampLLR(x float64) float64 {
	const lim = 36.0
	if x > lim {
		return lim
	}
	if x < -lim {
		return -lim
	}
	return x
}

// Decode executes GF(2) systematic generator synthesis, Tanner girth analysis, and iterative
// Gallager Sum-Product or Normalized Min-Sum soft-decision belief propagation.
func Decode(req DecodeRequest) (DecodeResult, error) {
	g, rank, pivCols, infoCols, err := SynthesizeSystematicGenerator(req.ParityMatrixH)
	if err != nil {
		return DecodeResult{}, err
	}
	h := req.ParityMatrixH
	m := len(h)
	n := len(h[0])
	k := len(infoCols)

	alg := req.Algorithm
	if alg == "" {
		alg = "sum_product"
	}
	if alg != "sum_product" && alg != "min_sum" {
		return DecodeResult{}, fmt.Errorf("%w: unsupported algorithm %q", ErrInvalidChannelInput, alg)
	}
	alpha := req.MinSumScale
	if alpha <= 0 || alpha > 1.0 {
		alpha = 0.75
	}
	maxIter := req.MaxIterations
	if maxIter <= 0 {
		maxIter = 50
	}

	var txCodeword []int
	if len(req.MessageBits) > 0 {
		if len(req.MessageBits) != k {
			return DecodeResult{}, fmt.Errorf("%w: expected %d message bits, got %d", ErrInvalidChannelInput, k, len(req.MessageBits))
		}
		txCodeword = make([]int, n)
		for a, bit := range req.MessageBits {
			if bit != 0 && bit != 1 {
				return DecodeResult{}, ErrInvalidChannelInput
			}
			if bit == 1 {
				for j := 0; j < n; j++ {
					txCodeword[j] ^= g[a][j]
				}
			}
		}
	}

	l0 := make([]float64, n)
	switch {
	case len(req.ChannelLLRs) > 0:
		if len(req.ChannelLLRs) != n {
			return DecodeResult{}, ErrInvalidChannelInput
		}
		for j, v := range req.ChannelLLRs {
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return DecodeResult{}, ErrInvalidChannelInput
			}
			l0[j] = clampLLR(v)
		}
	case len(req.ReceivedBPSK) > 0:
		if len(req.ReceivedBPSK) != n {
			return DecodeResult{}, ErrInvalidChannelInput
		}
		sigma := req.NoiseSigma
		if sigma <= 0 {
			sigma = 0.65
		}
		scale := 2.0 / (sigma * sigma)
		for j, y := range req.ReceivedBPSK {
			if math.IsNaN(y) || math.IsInf(y, 0) {
				return DecodeResult{}, ErrInvalidChannelInput
			}
			l0[j] = clampLLR(scale * y)
		}
	default:
		return DecodeResult{}, fmt.Errorf("%w: supply channel_llrs or received_bpsk", ErrInvalidChannelInput)
	}

	initHard := make([]int, n)
	initErrs := 0
	for j := 0; j < n; j++ {
		if l0[j] < 0 {
			initHard[j] = 1
		}
		if len(txCodeword) == n && initHard[j] != txCodeword[j] {
			initErrs++
		}
	}

	// Build sparse check/variable adjacency lists
	checkVars := make([][]int, m)
	varChecks := make([][]int, n)
	for c := 0; c < m; c++ {
		for v := 0; v < n; v++ {
			if h[c][v] == 1 {
				checkVars[c] = append(checkVars[c], v)
				varChecks[v] = append(varChecks[v], c)
			}
		}
	}

	// Messages mVtoC[c][v] and mCtoV[c][v]
	mVtoC := make([][]float64, m)
	mCtoV := make([][]float64, m)
	for c := 0; c < m; c++ {
		mVtoC[c] = make([]float64, n)
		mCtoV[c] = make([]float64, n)
		for _, v := range checkVars[c] {
			mVtoC[c][v] = l0[v]
		}
	}

	posterior := make([]float64, n)
	copy(posterior, l0)
	decoded := make([]int, n)
	copy(decoded, initHard)

	synWt := computeSyndromeWeight(h, decoded)
	iters := 0

	for synWt > 0 && iters < maxIter {
		iters++
		// 1. Check-to-Variable step
		for c := 0; c < m; c++ {
			nbrs := checkVars[c]
			for _, vTarget := range nbrs {
				if alg == "sum_product" {
					prod := 1.0
					for _, vOther := range nbrs {
						if vOther == vTarget {
							continue
						}
						t := math.Tanh(0.5 * mVtoC[c][vOther])
						if t > 1.0-1e-15 {
							t = 1.0 - 1e-15
						} else if t < -1.0+1e-15 {
							t = -1.0 + 1e-15
						}
						prod *= t
					}
					if prod > 1.0-1e-15 {
						prod = 1.0 - 1e-15
					} else if prod < -1.0+1e-15 {
						prod = -1.0 + 1e-15
					}
					mCtoV[c][vTarget] = clampLLR(2.0 * math.Atanh(prod))
				} else {
					sgn := 1.0
					minMag := math.Inf(1)
					for _, vOther := range nbrs {
						if vOther == vTarget {
							continue
						}
						val := mVtoC[c][vOther]
						if val < 0 {
							sgn = -sgn
							val = -val
						}
						if val < minMag {
							minMag = val
						}
					}
					if math.IsInf(minMag, 1) {
						minMag = 0
					}
					mCtoV[c][vTarget] = clampLLR(alpha * sgn * minMag)
				}
			}
		}

		// 2. Variable-to-Check & Posterior LLR step
		for v := 0; v < n; v++ {
			tot := l0[v]
			for _, c := range varChecks[v] {
				tot += mCtoV[c][v]
			}
			posterior[v] = clampLLR(tot)
			if posterior[v] < 0 {
				decoded[v] = 1
			} else {
				decoded[v] = 0
			}
			for _, c := range varChecks[v] {
				mVtoC[c][v] = clampLLR(tot - mCtoV[c][v])
			}
		}

		synWt = computeSyndromeWeight(h, decoded)
	}

	decMsg := make([]int, k)
	for a, fCol := range infoCols {
		decMsg[a] = decoded[fCol]
	}

	finalErrs := 0
	codewordRecOK := true
	if len(txCodeword) == n {
		for j := 0; j < n; j++ {
			if decoded[j] != txCodeword[j] {
				finalErrs++
			}
		}
		codewordRecOK = finalErrs == 0
	}

	// Exact Maximum-Likelihood soft-decision codeword search when k <= 14:
	// Maximize log P(y | c') <=> minimize sum_{j: c'_j == 1} L_j^(0) (since L_j^(0) = log(P(0)/P(1))).
	var mlCW []int
	mlAgreeOK := true
	if k <= 14 {
		bestCost := math.Inf(1)
		mlCW = make([]int, n)
		cw := make([]int, n)
		totalCodewords := 1 << uint(k)
		for mask := 0; mask < totalCodewords; mask++ {
			for j := 0; j < n; j++ {
				cw[j] = 0
			}
			for a := 0; a < k; a++ {
				if (mask & (1 << uint(a))) != 0 {
					for j := 0; j < n; j++ {
						cw[j] ^= g[a][j]
					}
				}
			}
			var cost float64
			for j := 0; j < n; j++ {
				if cw[j] == 1 {
					cost += l0[j]
				}
			}
			if cost < bestCost {
				bestCost = cost
				copy(mlCW, cw)
			}
		}
		for j := 0; j < n; j++ {
			if decoded[j] != mlCW[j] {
				mlAgreeOK = false
				break
			}
		}
	}

	girth := ComputeTannerGirth(h)
	orthOK := verifyGeneratorOrthogonality(g, h)

	return DecodeResult{
		CodeLengthN:                    n,
		NumChecksM:                     m,
		GF2Rank:                        rank,
		DimensionK:                     k,
		CodeRate:                       float64(k) / float64(n),
		Algorithm:                      alg,
		TannerGirth:                    girth,
		InformationColumns:             infoCols,
		PivotColumns:                   pivCols,
		GeneratorMatrixG:               g,
		TransmittedCodeword:            txCodeword,
		InitialHardBits:                initHard,
		InitialBitErrors:               initErrs,
		DecodedCodeword:                decoded,
		DecodedMessageBits:             decMsg,
		PosteriorLLRs:                  posterior,
		SyndromeWeight:                 synWt,
		FinalBitErrors:                 finalErrs,
		IterationsExecuted:             iters,
		ConvergedZeroSyndrome:          synWt == 0,
		MLCodeword:                     mlCW,
		Cycle4FreeVerified:             girth == 0 || girth >= 6,
		GeneratorOrthogonalityVerified: orthOK,
		ZeroSyndromeVerified:           synWt == 0,
		CodewordRecoveredVerified:      codewordRecOK,
		MLCosetAgreementVerified:       mlAgreeOK,
	}, nil
}

// BuildGirth6GallagerLDPCBenchmark constructs a rate-1/2 (n=12, k=6) cycle-4-free (Tanner girth 6)
// LDPC parity-check matrix and a noisy BPSK AWGN observation containing 2 initial hard-decision bit
// reversals that iterative Gallager Sum-Product corrects to zero syndrome and exact ML agreement.
func BuildGirth6GallagerLDPCBenchmark() DecodeRequest {
	h := [][]int{
		// 0  1  2  3  4  5  6  7  8  9 10 11
		{1, 1, 1, 0, 0, 0, 1, 0, 0, 0, 0, 0}, // R0: {0,1,2,6}
		{0, 0, 0, 1, 1, 1, 1, 0, 0, 0, 0, 0}, // R1: {3,4,5,6}
		{1, 0, 0, 1, 0, 0, 0, 1, 1, 0, 0, 1}, // R2: {0,3,7,8,11}
		{0, 1, 0, 0, 1, 0, 0, 1, 0, 1, 0, 0}, // R3: {1,4,7,9}
		{0, 0, 1, 0, 0, 1, 0, 0, 1, 0, 1, 0}, // R4: {2,5,8,10}
		{0, 0, 0, 0, 0, 0, 1, 0, 0, 1, 1, 1}, // R5: {6,9,10,11}
	}
	msg := []int{1, 0, 1, 1, 0, 1}
	g, _, _, _, _ := SynthesizeSystematicGenerator(h)
	cw := make([]int, 12)
	for a, bit := range msg {
		if bit == 1 {
			for j := 0; j < 12; j++ {
				cw[j] ^= g[a][j]
			}
		}
	}
	// Transmit BPSK x_j = 1 - 2*c_j (+1 for 0, -1 for 1) and inject 2 hard-sign corruptions
	y := make([]float64, 12)
	for j, b := range cw {
		if b == 0 {
			y[j] = 1.15
		} else {
			y[j] = -1.15
		}
	}
	// Flip sign at bit 2 and bit 9 with moderate soft reliability so initial hard decision has 2 errors
	y[2] = -0.35 * y[2]
	y[9] = -0.30 * y[9]

	return DecodeRequest{
		ParityMatrixH: h,
		MessageBits:   msg,
		ReceivedBPSK:  y,
		NoiseSigma:    0.65,
		Algorithm:     "sum_product",
		MaxIterations: 40,
	}
}
