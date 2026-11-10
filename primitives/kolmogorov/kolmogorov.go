package kolmogorov

import (
	"bytes"
	"compress/flate"
	"errors"
	"math"
)

var (
	// ErrEmptyInput indicates an empty byte slice or empty regression sample.
	ErrEmptyInput = errors.New("kolmogorov: input data must not be empty")
)

// LZComplexityReport holds the Lempel-Ziv (LZ76/LZ78) phrase count, dictionary tokens, and normalized complexity rate.
type LZComplexityReport struct {
	Length               int      `json:"length"`
	PhraseCount          int      `json:"phrase_count"`
	NormalizedComplexity float64  `json:"normalized_complexity"`
	CodeLengthBits       float64  `json:"code_length_bits"`
	Phrases              []string `json:"phrases"`
}

// NCDReport holds Cilibrasi-Vitányi Normalized Compression Distance metrics between two byte sequences.
type NCDReport struct {
	LenX      int     `json:"len_x"`
	LenY      int     `json:"len_y"`
	CompressedX float64 `json:"compressed_x"`
	CompressedY float64 `json:"compressed_y"`
	CompressedXY float64 `json:"compressed_xy"`
	NCD       float64 `json:"ncd"`
}

// MDLCandidate describes a candidate polynomial model of degree Degree evaluated under Rissanen's MDL criterion.
type MDLCandidate struct {
	Degree          int       `json:"degree"`
	Coefficients    []float64 `json:"coefficients"`
	ResidualSumSq   float64   `json:"residual_sum_sq"`
	DataBits        float64   `json:"data_bits"`
	ModelParamBits  float64   `json:"model_param_bits"`
	TotalMDLBits    float64   `json:"total_mdl_bits"`
}

// MDLSelectionReport holds the optimal polynomial degree selected by Rissanen's Minimum Description Length.
type MDLSelectionReport struct {
	OptimalDegree int            `json:"optimal_degree"`
	OptimalMDL    float64        `json:"optimal_mdl"`
	Candidates    []MDLCandidate `json:"candidates"`
}

// ComputeLZ76Complexity computes the Lempel-Ziv (LZ76/LZ78 incremental parsing) phrase dictionary
// and normalized complexity rate c(n) * log2(n) / n.
func ComputeLZ76Complexity(data []byte) (LZComplexityReport, error) {
	n := len(data)
	if n == 0 {
		return LZComplexityReport{}, ErrEmptyInput
	}
	seen := make(map[string]bool)
	var phrases []string
	i := 0
	for i < n {
		j := i + 1
		for j <= n {
			sub := string(data[i:j])
			if !seen[sub] || j == n {
				seen[sub] = true
				phrases = append(phrases, sub)
				break
			}
			j++
		}
		i = j
	}
	c := len(phrases)
	var norm float64
	if n > 1 {
		norm = float64(c) * math.Log2(float64(n)) / float64(n)
	} else {
		norm = 1.0
	}
	// Each LZ78 phrase encodes (dictionary pointer + 1 symbol) = c * (log2(c+1) + 8) bits
	codeBits := float64(c) * (math.Log2(float64(c+1)) + 8.0)

	return LZComplexityReport{
		Length:               n,
		PhraseCount:          c,
		NormalizedComplexity: norm,
		CodeLengthBits:       codeBits,
		Phrases:              phrases,
	}, nil
}

func compressedProxyBits(data []byte) float64 {
	if len(data) == 0 {
		return 0
	}
	lz, _ := ComputeLZ76Complexity(data)
	var buf bytes.Buffer
	zw, err := flate.NewWriter(&buf, flate.BestCompression)
	if err == nil {
		_, _ = zw.Write(data)
		_ = zw.Close()
	}
	flateBits := float64(buf.Len() * 8)
	// Combine LZ78 dictionary code length and DEFLATE stream length for crisp short- and long-string sensitivity
	return 0.7*lz.CodeLengthBits + 0.3*flateBits
}

// ComputeNormalizedCompressionDistance computes Cilibrasi & Vitányi's Normalized Compression Distance:
// NCD(x, y) = (Z(xy) - min(Z(x), Z(y))) / max(Z(x), Z(y)).
func ComputeNormalizedCompressionDistance(x, y []byte) (NCDReport, error) {
	if len(x) == 0 || len(y) == 0 {
		return NCDReport{}, ErrEmptyInput
	}
	zx := compressedProxyBits(x)
	zy := compressedProxyBits(y)
	xy := make([]byte, 0, len(x)+len(y))
	xy = append(xy, x...)
	xy = append(xy, y...)
	zxy := compressedProxyBits(xy)

	minZ := math.Min(zx, zy)
	maxZ := math.Max(zx, zy)
	ncd := 0.0
	if maxZ > 0 {
		ncd = (zxy - minZ) / maxZ
	}
	if ncd < 0 {
		ncd = 0
	}
	return NCDReport{
		LenX:         len(x),
		LenY:         len(y),
		CompressedX:  zx,
		CompressedY:  zy,
		CompressedXY: zxy,
		NCD:          ncd,
	}, nil
}

func fitPolynomialLeastSquares(x, y []float64, degree int) ([]float64, float64) {
	m := degree + 1
	aug := make([][]float64, m)
	for r := 0; r < m; r++ {
		aug[r] = make([]float64, m+1)
		for c := 0; c < m; c++ {
			var s float64
			for i := range x {
				s += math.Pow(x[i], float64(r+c))
			}
			if r == c {
				s += 1e-10
			}
			aug[r][c] = s
		}
		var rhs float64
		for i := range x {
			rhs += y[i] * math.Pow(x[i], float64(r))
		}
		aug[r][m] = rhs
	}

	for col := 0; col < m; col++ {
		piv := col
		for r := col + 1; r < m; r++ {
			if math.Abs(aug[r][col]) > math.Abs(aug[piv][col]) {
				piv = r
			}
		}
		aug[col], aug[piv] = aug[piv], aug[col]
		div := aug[col][col]
		if math.Abs(div) < 1e-15 {
			div = 1e-15
		}
		for j := col; j <= m; j++ {
			aug[col][j] /= div
		}
		for r := 0; r < m; r++ {
			if r != col {
				f := aug[r][col]
				for j := col; j <= m; j++ {
					aug[r][j] -= f * aug[col][j]
				}
			}
		}
	}

	coeffs := make([]float64, m)
	for i := 0; i < m; i++ {
		coeffs[i] = aug[i][m]
	}
	var rss float64
	for i := range x {
		var pred float64
		for d := 0; d < m; d++ {
			pred += coeffs[d] * math.Pow(x[i], float64(d))
		}
		diff := y[i] - pred
		rss += diff * diff
	}
	return coeffs, rss
}

// SelectPolynomialOrderMDL evaluates polynomial models of degree 0 .. maxDegree on (x, y)
// and selects the degree minimizing Rissanen's two-part Minimum Description Length (MDL) criterion.
func SelectPolynomialOrderMDL(x, y []float64, maxDegree int) (MDLSelectionReport, error) {
	n := len(x)
	if n < 3 || len(y) != n {
		return MDLSelectionReport{}, ErrEmptyInput
	}
	if maxDegree < 0 {
		maxDegree = 0
	}
	if maxDegree >= n-1 {
		maxDegree = n - 2
	}

	candidates := make([]MDLCandidate, 0, maxDegree+1)
	bestDeg := 0
	bestMDL := 1e18

	for deg := 0; deg <= maxDegree; deg++ {
		coeffs, rss := fitPolynomialLeastSquares(x, y, deg)
		mse := math.Max(1e-6, rss/float64(n))
		dataBits := 0.5 * float64(n) * math.Log2(mse)
		paramBits := 0.5 * float64(deg+1) * math.Log2(float64(n))
		totalMDL := dataBits + paramBits

		cand := MDLCandidate{
			Degree:         deg,
			Coefficients:   coeffs,
			ResidualSumSq:  rss,
			DataBits:       dataBits,
			ModelParamBits: paramBits,
			TotalMDLBits:   totalMDL,
		}
		candidates = append(candidates, cand)
		if totalMDL < bestMDL {
			bestMDL = totalMDL
			bestDeg = deg
		}
	}

	return MDLSelectionReport{
		OptimalDegree: bestDeg,
		OptimalMDL:    bestMDL,
		Candidates:    candidates,
	}, nil
}
