package privacy

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"math"
	"math/big"
	"sort"
	"sync"
)

// Version identifies the primitives/privacy release version.
const Version = "v0.2.0"

var (
	ErrInvalidRDPParameters      = errors.New("privacy: invalid RDP mechanism or conversion parameters")
	ErrInvalidDiscreteScale      = errors.New("privacy: discrete noise rational numerator and denominator must be positive")
	ErrInvalidQuantileParameters = errors.New("privacy: invalid bounds, quantile, epsilon, or empty dataset")
)

// DefaultRDPOrders is the standard Rényi divergence order grid used by RDPAccountant.
var DefaultRDPOrders = []float64{1.25, 1.5, 2, 3, 4, 5, 8, 16, 32, 64, 128, 256}

// ============================================================================
// 1. Mironov Rényi Differential Privacy (RDPAccountant) & Tight BBG/CKS Conversion
// ============================================================================

// RDPAccountant tracks cumulative Rényi divergence epsilon(alpha) across an order grid
// under adaptive composition and converts tightly to (epsilon, delta)-DP.
type RDPAccountant struct {
	mu          sync.Mutex
	orders      []float64
	epsilons    []float64
	compositions int
}

// NewRDPAccountant creates an RDPAccountant over orders (defaulting to DefaultRDPOrders when empty).
func NewRDPAccountant(orders ...float64) *RDPAccountant {
	var grid []float64
	for _, o := range orders {
		if o > 1.0 && !math.IsNaN(o) && !math.IsInf(o, 0) {
			grid = append(grid, o)
		}
	}
	if len(grid) == 0 {
		grid = append([]float64(nil), DefaultRDPOrders...)
	} else {
		sort.Float64s(grid)
	}
	return &RDPAccountant{
		orders:   grid,
		epsilons: make([]float64, len(grid)),
	}
}

// Orders returns a copy of the tracked Rényi divergence orders alpha > 1.
func (a *RDPAccountant) Orders() []float64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]float64, len(a.orders))
	copy(out, a.orders)
	return out
}

// RDPCurve returns a snapshot map from order alpha to cumulative RDP epsilon(alpha).
func (a *RDPAccountant) RDPCurve() map[float64]float64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	m := make(map[float64]float64, len(a.orders))
	for i, ord := range a.orders {
		m[ord] = a.epsilons[i]
	}
	return m
}

// Compositions returns the total number of mechanism steps recorded on this accountant.
func (a *RDPAccountant) Compositions() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.compositions
}

// RecordGaussianMechanism records an adaptive Gaussian mechanism step N(0, sigma^2) with L2 sensitivity l2Sensitivity.
// By Mironov (2017, Proposition 7), D_alpha(N(0, sigma^2) || N(Delta_2, sigma^2)) = alpha * Delta_2^2 / (2 * sigma^2).
func (a *RDPAccountant) RecordGaussianMechanism(sigma, l2Sensitivity float64) error {
	if sigma <= 0 || l2Sensitivity <= 0 || math.IsNaN(sigma) || math.IsNaN(l2Sensitivity) {
		return ErrInvalidRDPParameters
	}
	ratioSq := (l2Sensitivity * l2Sensitivity) / (2.0 * sigma * sigma)

	a.mu.Lock()
	defer a.mu.Unlock()
	for i, alpha := range a.orders {
		a.epsilons[i] += alpha * ratioSq
	}
	a.compositions++
	return nil
}

func logBinom(n, k int) float64 {
	if k <= 0 || k >= n {
		return 0
	}
	lgN, _ := math.Lgamma(float64(n + 1))
	lgK, _ := math.Lgamma(float64(k + 1))
	lgNK, _ := math.Lgamma(float64(n - k + 1))
	return lgN - lgK - lgNK
}

func logSumExpSlice(terms []float64) float64 {
	maxVal := terms[0]
	for _, v := range terms[1:] {
		if v > maxVal {
			maxVal = v
		}
	}
	var sum float64
	for _, v := range terms {
		sum += math.Exp(v - maxVal)
	}
	return maxVal + math.Log(sum)
}

// subsampledGaussianIntegerRDP computes exact D_alpha((1-q)N(0,sigma^2)+qN(1,sigma^2) || N(0,sigma^2))
// for integer alpha >= 2 per Mironov-Talwar-Zhang (2019).
func subsampledGaussianIntegerRDP(q, sigma float64, alpha int) float64 {
	terms := make([]float64, alpha+1)
	log1MinusQ := math.Log1p(-q)
	logQ := math.Log(q)
	inv2SigmaSq := 1.0 / (2.0 * sigma * sigma)

	for k := 0; k <= alpha; k++ {
		terms[k] = logBinom(alpha, k) +
			float64(alpha-k)*log1MinusQ +
			float64(k)*logQ +
			float64(k*(k-1))*inv2SigmaSq
	}
	return logSumExpSlice(terms) / float64(alpha-1)
}

func subsampledGaussianOrderRDP(q, sigma, alpha float64) float64 {
	if q >= 1.0 {
		return alpha / (2.0 * sigma * sigma)
	}
	ceilAlpha := int(math.Ceil(alpha))
	if ceilAlpha < 2 {
		ceilAlpha = 2
	}
	intBound := subsampledGaussianIntegerRDP(q, sigma, ceilAlpha)
	unsubsampled := alpha / (2.0 * sigma * sigma)
	if unsubsampled < intBound {
		return unsubsampled
	}
	return intBound
}

// RecordSubsampledGaussian records `steps` adaptive iterations of the Poisson-subsampled Gaussian mechanism
// (e.g., DP-SGD) with subsampling rate q in (0, 1] and noise multiplier sigma > 0.
func (a *RDPAccountant) RecordSubsampledGaussian(samplingRateQ, sigma float64, steps int) error {
	if samplingRateQ <= 0 || samplingRateQ > 1 || sigma <= 0 || steps <= 0 || math.IsNaN(samplingRateQ) || math.IsNaN(sigma) {
		return ErrInvalidRDPParameters
	}
	perStep := make([]float64, len(a.orders))
	for i, alpha := range a.orders {
		perStep[i] = subsampledGaussianOrderRDP(samplingRateQ, sigma, alpha)
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	fSteps := float64(steps)
	for i := range a.orders {
		a.epsilons[i] += fSteps * perStep[i]
	}
	a.compositions += steps
	return nil
}

// ConvertToApproxDP converts cumulative RDP guarantees tightly to (epsilon, delta)-DP via
// Balle-Barthe-Gaboardi (AISTATS 2020, Theorem 21) / Canonne-Kamath-Steinke (NeurIPS 2020, Proposition 12),
// returning the minimum epsilon and the optimal Rényi order optimalAlpha.
func (a *RDPAccountant) ConvertToApproxDP(delta float64) (epsilon float64, optimalAlpha float64) {
	if delta <= 0 || delta >= 1 || math.IsNaN(delta) {
		return math.Inf(1), 0
	}
	a.mu.Lock()
	defer a.mu.Unlock()

	logInvDelta := -math.Log(delta)
	bestEps := math.Inf(1)
	bestAlpha := a.orders[0]

	for i, alpha := range a.orders {
		// BBG / CKS tight conversion:
		// eps(delta) = eps_RDP(alpha) + (ln(1/delta) + (alpha - 1)*ln(1 - 1/alpha) - ln(alpha)) / (alpha - 1)
		numerator := logInvDelta + (alpha-1.0)*math.Log1p(-1.0/alpha) - math.Log(alpha)
		cand := a.epsilons[i] + numerator/(alpha-1.0)
		if cand < 0 {
			cand = 0
		}
		if cand < bestEps {
			bestEps = cand
			bestAlpha = alpha
		}
	}
	return bestEps, bestAlpha
}

// ============================================================================
// 2. Canonne-Kamath-Steinke Exact Cryptographic Discrete Laplace & Gaussian
//    (100% integer / math/big + crypto/rand — ZERO floating-point operations!)
// ============================================================================

var (
	bigOne = big.NewInt(1)
)

// sampleBernoulliRational returns true with exact probability num / den (0 <= num <= den, den > 0) using crypto/rand.
func sampleBernoulliRational(num, den *big.Int) (bool, error) {
	if num.Sign() <= 0 {
		return false, nil
	}
	if num.Cmp(den) >= 0 {
		return true, nil
	}
	r, err := rand.Int(rand.Reader, den)
	if err != nil {
		return false, err
	}
	return r.Cmp(num) < 0, nil
}

// sampleBernoulliExpUnit samples Bernoulli(exp(-num/den)) for 0 <= num <= den (CKS 2020 Algorithm 1, Case 1).
func sampleBernoulliExpUnit(num, den *big.Int) (bool, error) {
	if num.Sign() == 0 {
		return true, nil
	}
	k := int64(1)
	kDen := new(big.Int)
	kBig := new(big.Int)
	for {
		kBig.SetInt64(k)
		kDen.Mul(kBig, den)
		ok, err := sampleBernoulliRational(num, kDen)
		if err != nil {
			return false, err
		}
		if !ok {
			break
		}
		k++
	}
	return (k & 1) == 1, nil
}

// sampleBernoulliExp samples Bernoulli(exp(-num/den)) for arbitrary exact rational num/den >= 0
// with zero floating-point arithmetic (CKS 2020 Algorithm 1).
func sampleBernoulliExp(num, den *big.Int) (bool, error) {
	if num.Sign() == 0 {
		return true, nil
	}
	if num.Cmp(den) <= 0 {
		return sampleBernoulliExpUnit(num, den)
	}
	quo := new(big.Int)
	rem := new(big.Int)
	quo.QuoRem(num, den, rem)

	// Perform `quo` independent Bernoulli(exp(-1)) trials; short-circuits in O(1) expected steps!
	i := new(big.Int)
	for i.Cmp(quo) < 0 {
		ok, err := sampleBernoulliExpUnit(bigOne, bigOne)
		if err != nil {
			return false, err
		}
		if !ok {
			return false, nil
		}
		i.Add(i, bigOne)
	}
	return sampleBernoulliExpUnit(rem, den)
}

func sampleRandomBit() (uint8, error) {
	var b [1]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 0, err
	}
	return b[0] & 1, nil
}

// SampleDiscreteLaplace samples an exact integer from Lap_Z(scaleNum / scaleDen) where
// Pr[Z = z] = ((exp(scaleDen/scaleNum) - 1) / (exp(scaleDen/scaleNum) + 1)) * exp(-|z| * scaleDen / scaleNum),
// using Canonne-Kamath-Steinke (2020, Algorithm 2) with zero floating-point side channels.
func SampleDiscreteLaplace(scaleNum, scaleDen int64) (int64, error) {
	if scaleNum <= 0 || scaleDen <= 0 {
		return 0, ErrInvalidDiscreteScale
	}
	sBig := big.NewInt(scaleNum)
	rBig := big.NewInt(scaleDen)
	uBig := new(big.Int)
	vBig := new(big.Int)
	xBig := new(big.Int)
	yBig := new(big.Int)

	for {
		signBit, err := sampleRandomBit()
		if err != nil {
			return 0, err
		}

		// Step A: sample U in {0, ..., s-1} with weight exp(-U/s)
		for {
			uRand, err := rand.Int(rand.Reader, sBig)
			if err != nil {
				return 0, err
			}
			acc, err := sampleBernoulliExpUnit(uRand, sBig)
			if err != nil {
				return 0, err
			}
			if acc {
				uBig.Set(uRand)
				break
			}
		}

		// Step B: sample V ~ Geometric(1 - exp(-1))
		vBig.SetInt64(0)
		for {
			acc, err := sampleBernoulliExpUnit(bigOne, bigOne)
			if err != nil {
				return 0, err
			}
			if !acc {
				break
			}
			vBig.Add(vBig, bigOne)
		}

		// Step C: X = U + s * V ~ Geometric(1 - exp(-1/s)); Y = floor(X / r) ~ Geometric(1 - exp(-r/s))
		xBig.Mul(sBig, vBig)
		xBig.Add(xBig, uBig)
		yBig.Quo(xBig, rBig)

		if signBit == 1 && yBig.Sign() == 0 {
			continue
		}
		if !yBig.IsInt64() {
			continue
		}
		mag := yBig.Int64()
		if signBit == 1 {
			return -mag, nil
		}
		return mag, nil
	}
}

// SampleDiscreteGaussian samples an exact integer from N_Z(0, (sigmaNum/sigmaDen)^2) where
// Pr[X = x] is proportional to exp(-x^2 / (2 * (sigmaNum/sigmaDen)^2)),
// using Canonne-Kamath-Steinke (2020, Algorithm 3) with zero floating-point side channels.
func SampleDiscreteGaussian(sigmaNum, sigmaDen int64) (int64, error) {
	if sigmaNum <= 0 || sigmaDen <= 0 {
		return 0, ErrInvalidDiscreteScale
	}
	// t = floor(sigmaNum / sigmaDen) + 1
	t := (sigmaNum / sigmaDen) + 1

	a := big.NewInt(sigmaNum)
	b := big.NewInt(sigmaDen)
	tBig := big.NewInt(t)

	aSq := new(big.Int).Mul(a, a)
	bSq := new(big.Int).Mul(b, b)
	bSqT := new(big.Int).Mul(bSq, tBig)

	// den = 2 * a^2 * b^2 * t^2
	tSq := new(big.Int).Mul(tBig, tBig)
	den := new(big.Int).Mul(big.NewInt(2), aSq)
	den.Mul(den, bSq)
	den.Mul(den, tSq)

	num := new(big.Int)
	absYBig := new(big.Int)

	for {
		y, err := SampleDiscreteLaplace(t, 1)
		if err != nil {
			return 0, err
		}
		absY := y
		if absY < 0 {
			absY = -absY
		}
		absYBig.SetInt64(absY)

		// num = (|Y| * b^2 * t - a^2)^2
		num.Mul(absYBig, bSqT)
		num.Sub(num, aSq)
		num.Mul(num, num)

		accept, err := sampleBernoulliExp(num, den)
		if err != nil {
			return 0, err
		}
		if accept {
			return y, nil
		}
	}
}

// ============================================================================
// 3. Exact Integer DP Sum & Exponential-Mechanism Quantile Release
// ============================================================================

// ReleaseDPInt64Sum clamps each integer in values to [lowerBound, upperBound] (sensitivity = upperBound - lowerBound),
// adds exact cryptographic Discrete Gaussian noise N_Z(0, (sigmaNum/sigmaDen)^2), and optionally records the
// exact Rényi DP expenditure on accountant (if non-nil).
func ReleaseDPInt64Sum(values []int64, lowerBound, upperBound, sigmaNum, sigmaDen int64, accountant *RDPAccountant) (int64, error) {
	if lowerBound >= upperBound {
		return 0, ErrInvalidParameters
	}
	if sigmaNum <= 0 || sigmaDen <= 0 {
		return 0, ErrInvalidDiscreteScale
	}
	noise, err := SampleDiscreteGaussian(sigmaNum, sigmaDen)
	if err != nil {
		return 0, err
	}
	if accountant != nil {
		sigma := float64(sigmaNum) / float64(sigmaDen)
		sens := float64(upperBound - lowerBound)
		if err := accountant.RecordGaussianMechanism(sigma, sens); err != nil {
			return 0, err
		}
	}

	sum := new(big.Int)
	tmp := new(big.Int)
	for _, v := range values {
		clamped := v
		if clamped < lowerBound {
			clamped = lowerBound
		} else if clamped > upperBound {
			clamped = upperBound
		}
		sum.Add(sum, tmp.SetInt64(clamped))
	}
	sum.Add(sum, tmp.SetInt64(noise))

	if sum.Cmp(big.NewInt(math.MaxInt64)) > 0 {
		return math.MaxInt64, nil
	}
	if sum.Cmp(big.NewInt(math.MinInt64)) < 0 {
		return math.MinInt64, nil
	}
	return sum.Int64(), nil
}

type quantileInterval struct {
	lo      int64
	hi      int64
	width   int64
	countLE int
}

func cryptoUniformFloat01() (float64, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 0, err
	}
	v := binary.BigEndian.Uint64(b[:]) >> 11
	return (float64(v) + 0.5) / float64(uint64(1)<<53), nil
}

// ReleaseDPQuantileExponential releases an epsilon-differentially private integer quantile in [lowerBound, upperBound]
// via the McSherry-Talwar / Smith interval Exponential Mechanism sampled with crypto/rand.
func ReleaseDPQuantileExponential(values []int64, lowerBound, upperBound int64, quantile, epsilon float64) (int64, error) {
	if len(values) == 0 || lowerBound > upperBound || quantile < 0 || quantile > 1 || epsilon <= 0 || math.IsNaN(quantile) || math.IsNaN(epsilon) {
		return 0, ErrInvalidQuantileParameters
	}
	if lowerBound == upperBound {
		return lowerBound, nil
	}

	clamped := make([]int64, len(values))
	for i, v := range values {
		if v < lowerBound {
			clamped[i] = lowerBound
		} else if v > upperBound {
			clamped[i] = upperBound
		} else {
			clamped[i] = v
		}
	}
	sort.Slice(clamped, func(i, j int) bool { return clamped[i] < clamped[j] })

	// Partition [lowerBound, upperBound] into disjoint integer intervals with constant empirical rank.
	intervals := make([]quantileInterval, 0, 2*len(clamped)+1)
	cur := lowerBound
	idx := 0
	n := len(clamped)
	for idx < n {
		v := clamped[idx]
		if cur < v {
			intervals = append(intervals, quantileInterval{
				lo:      cur,
				hi:      v - 1,
				width:   v - cur,
				countLE: idx,
			})
		}
		endIdx := idx
		for endIdx < n && clamped[endIdx] == v {
			endIdx++
		}
		intervals = append(intervals, quantileInterval{
			lo:      v,
			hi:      v,
			width:   1,
			countLE: endIdx,
		})
		if v == math.MaxInt64 {
			cur = v
			idx = endIdx
			break
		}
		cur = v + 1
		idx = endIdx
	}
	if cur <= upperBound && (len(intervals) == 0 || intervals[len(intervals)-1].hi < upperBound) {
		intervals = append(intervals, quantileInterval{
			lo:      cur,
			hi:      upperBound,
			width:   upperBound - cur + 1,
			countLE: n,
		})
	}

	targetRank := quantile * float64(n)
	logWeights := make([]float64, len(intervals))
	maxLogW := math.Inf(-1)
	for i, iv := range intervals {
		utility := -math.Abs(float64(iv.countLE) - targetRank)
		// Sensitivity of rank utility under single-record change is 1 => factor epsilon / 2.
		lw := math.Log(float64(iv.width)) + 0.5*epsilon*utility
		logWeights[i] = lw
		if lw > maxLogW {
			maxLogW = lw
		}
	}

	weights := make([]float64, len(intervals))
	var totalWeight float64
	for i, lw := range logWeights {
		w := math.Exp(lw - maxLogW)
		weights[i] = w
		totalWeight += w
	}

	u, err := cryptoUniformFloat01()
	if err != nil {
		return 0, err
	}
	threshold := u * totalWeight
	chosen := intervals[len(intervals)-1]
	var cum float64
	for i, w := range weights {
		cum += w
		if threshold <= cum {
			chosen = intervals[i]
			break
		}
	}

	if chosen.width <= 1 {
		return chosen.lo, nil
	}
	offset, err := rand.Int(rand.Reader, big.NewInt(chosen.width))
	if err != nil {
		return 0, err
	}
	return chosen.lo + offset.Int64(), nil
}
