package dsp

import (
	"errors"
	"math"
	"math/bits"
	"math/cmplx"
	"sort"
)

var (
	ErrNotPowerOfTwo = errors.New("dsp: FFT input length must be a positive power of two")
	ErrEmptySignal   = errors.New("dsp: signal cannot be empty")
	ErrInvalidRate   = errors.New("dsp: sample rate and cutoff frequency must be positive")
)

// ============================================================================
// 1. Cooley-Tukey Radix-2 Fast Fourier Transform (FFT / IFFT / Convolution)
// ============================================================================

// NextPowerOfTwo returns the smallest power of two >= n.
func NextPowerOfTwo(n int) int {
	if n <= 1 {
		return 1
	}
	return 1 << bits.Len(uint(n-1))
}

// PadPowerOfTwo converts a real signal into a complex128 slice zero-padded to the next power of two.
func PadPowerOfTwo(realSignal []float64) []complex128 {
	n := NextPowerOfTwo(len(realSignal))
	out := make([]complex128, n)
	for i, v := range realSignal {
		out[i] = complex(v, 0)
	}
	return out
}

// FFT computes the forward discrete Fourier transform of x using the iterative Cooley-Tukey Radix-2 algorithm.
// len(x) must be a positive power of two.
func FFT(x []complex128) ([]complex128, error) {
	n := len(x)
	if n == 0 || (n&(n-1)) != 0 {
		return nil, ErrNotPowerOfTwo
	}
	a := make([]complex128, n)
	copy(a, x)
	fftInPlace(a, false)
	return a, nil
}

// IFFT computes the inverse discrete Fourier transform of X using Cooley-Tukey Radix-2.
func IFFT(X []complex128) ([]complex128, error) {
	n := len(X)
	if n == 0 || (n&(n-1)) != 0 {
		return nil, ErrNotPowerOfTwo
	}
	a := make([]complex128, n)
	copy(a, X)
	fftInPlace(a, true)
	return a, nil
}

func fftInPlace(a []complex128, inverse bool) {
	n := len(a)
	// Bit-reversal permutation
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j ^= bit
		if i < j {
			a[i], a[j] = a[j], a[i]
		}
	}

	sign := -1.0
	if inverse {
		sign = 1.0
	}

	for length := 2; length <= n; length <<= 1 {
		half := length >> 1
		angle := sign * 2.0 * math.Pi / float64(length)
		wLen := cmplx.Rect(1.0, angle)
		for i := 0; i < n; i += length {
			w := complex(1.0, 0.0)
			for j := 0; j < half; j++ {
				u := a[i+j]
				v := a[i+j+half] * w
				a[i+j] = u + v
				a[i+j+half] = u - v
				w *= wLen
			}
		}
	}

	if inverse {
		scale := complex(1.0/float64(n), 0)
		for i := range a {
			a[i] *= scale
		}
	}
}

// ConvolveFFT computes the exact linear convolution of real signals a and b in O(N log N) time.
func ConvolveFFT(a, b []float64) ([]float64, error) {
	if len(a) == 0 || len(b) == 0 {
		return nil, ErrEmptySignal
	}
	outLen := len(a) + len(b) - 1
	n := NextPowerOfTwo(outLen)
	ca := make([]complex128, n)
	cb := make([]complex128, n)
	for i, v := range a {
		ca[i] = complex(v, 0)
	}
	for i, v := range b {
		cb[i] = complex(v, 0)
	}
	fftInPlace(ca, false)
	fftInPlace(cb, false)
	for i := 0; i < n; i++ {
		ca[i] *= cb[i]
	}
	fftInPlace(ca, true)
	res := make([]float64, outLen)
	for i := 0; i < outLen; i++ {
		res[i] = real(ca[i])
	}
	return res, nil
}

// ============================================================================
// 2. Spectral Windowing & Periodogram Dominant Frequency Extraction
// ============================================================================

// ApplyHannWindow applies a raised-cosine Hann window to signal in-place (or returns a new slice).
func ApplyHannWindow(signal []float64) []float64 {
	n := len(signal)
	out := make([]float64, n)
	if n <= 1 {
		copy(out, signal)
		return out
	}
	for i, v := range signal {
		w := 0.5 * (1.0 - math.Cos(2.0*math.Pi*float64(i)/float64(n-1)))
		out[i] = v * w
	}
	return out
}

// ApplyHammingWindow applies a Hamming window to signal.
func ApplyHammingWindow(signal []float64) []float64 {
	n := len(signal)
	out := make([]float64, n)
	if n <= 1 {
		copy(out, signal)
		return out
	}
	for i, v := range signal {
		w := 0.54 - 0.46*math.Cos(2.0*math.Pi*float64(i)/float64(n-1))
		out[i] = v * w
	}
	return out
}

// SpectralBin represents a frequency bin in a one-sided Power Spectral Density periodogram.
type SpectralBin struct {
	BinIndex    int     `json:"bin_index"`
	FrequencyHz float64 `json:"frequency_hz"`
	Magnitude   float64 `json:"magnitude"`
	Power       float64 `json:"power"`
}

// PeriodogramResult summarizes spectral analysis of a real-valued time series.
type PeriodogramResult struct {
	FFTSize       int           `json:"fft_size"`
	SampleRateHz  float64       `json:"sample_rate_hz"`
	Bins          []SpectralBin `json:"bins"`
	DominantPeaks []SpectralBin `json:"dominant_peaks"`
	TotalPower    float64       `json:"total_power"`
}

// ComputePeriodogram windows (optional Hann) and zero-pads signal, computes the one-sided PSD,
// and returns the topK dominant positive-frequency peaks.
func ComputePeriodogram(signal []float64, sampleRateHz float64, useHann bool, topK int) (PeriodogramResult, error) {
	if len(signal) == 0 {
		return PeriodogramResult{}, ErrEmptySignal
	}
	if sampleRateHz <= 0 {
		return PeriodogramResult{}, ErrInvalidRate
	}
	proc := signal
	if useHann {
		proc = ApplyHannWindow(signal)
	}
	padded := PadPowerOfTwo(proc)
	spec, err := FFT(padded)
	if err != nil {
		return PeriodogramResult{}, err
	}
	n := len(spec)
	half := n / 2
	bins := make([]SpectralBin, half+1)
	totalPower := 0.0
	for k := 0; k <= half; k++ {
		mag := cmplx.Abs(spec[k]) / float64(len(signal))
		if k > 0 && k < half {
			mag *= 2.0 // one-sided amplitude spectrum
		}
		pwr := mag * mag
		totalPower += pwr
		bins[k] = SpectralBin{
			BinIndex:    k,
			FrequencyHz: float64(k) * sampleRateHz / float64(n),
			Magnitude:   mag,
			Power:       pwr,
		}
	}

	// Rank positive non-DC bins by power
	candidates := make([]SpectralBin, 0, half)
	for k := 1; k <= half; k++ {
		candidates = append(candidates, bins[k])
	}
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].Power > candidates[j].Power
	})
	if topK <= 0 || topK > len(candidates) {
		topK = len(candidates)
	}
	return PeriodogramResult{
		FFTSize:       n,
		SampleRateHz:  sampleRateHz,
		Bins:          bins,
		DominantPeaks: candidates[:topK],
		TotalPower:    totalPower,
	}, nil
}

// ============================================================================
// 3. Second-Order Butterworth Biquad IIR Filter (Direct Form II Transposed)
// ============================================================================

// BiquadFilter implements H(z) = (b0 + b1*z^-1 + b2*z^-2) / (1 + a1*z^-1 + a2*z^-2).
type BiquadFilter struct {
	b0, b1, b2 float64
	a1, a2     float64
	z1, z2     float64
}

// NewLowPassBiquad constructs a 2nd-order Butterworth low-pass biquad filter.
func NewLowPassBiquad(sampleRateHz, cutoffHz float64) (*BiquadFilter, error) {
	if sampleRateHz <= 0 || cutoffHz <= 0 || cutoffHz >= sampleRateHz/2.0 {
		return nil, ErrInvalidRate
	}
	w0 := 2.0 * math.Pi * cutoffHz / sampleRateHz
	cosW0 := math.Cos(w0)
	sinW0 := math.Sin(w0)
	q := math.Sqrt2 / 2.0 // Butterworth maximally flat Q = 1/sqrt(2)
	alpha := sinW0 / (2.0 * q)

	b0 := (1.0 - cosW0) / 2.0
	b1 := 1.0 - cosW0
	b2 := (1.0 - cosW0) / 2.0
	a0 := 1.0 + alpha
	a1 := -2.0 * cosW0
	a2 := 1.0 - alpha

	return &BiquadFilter{
		b0: b0 / a0,
		b1: b1 / a0,
		b2: b2 / a0,
		a1: a1 / a0,
		a2: a2 / a0,
	}, nil
}

// NewHighPassBiquad constructs a 2nd-order Butterworth high-pass biquad filter.
func NewHighPassBiquad(sampleRateHz, cutoffHz float64) (*BiquadFilter, error) {
	if sampleRateHz <= 0 || cutoffHz <= 0 || cutoffHz >= sampleRateHz/2.0 {
		return nil, ErrInvalidRate
	}
	w0 := 2.0 * math.Pi * cutoffHz / sampleRateHz
	cosW0 := math.Cos(w0)
	sinW0 := math.Sin(w0)
	q := math.Sqrt2 / 2.0
	alpha := sinW0 / (2.0 * q)

	b0 := (1.0 + cosW0) / 2.0
	b1 := -(1.0 + cosW0)
	b2 := (1.0 + cosW0) / 2.0
	a0 := 1.0 + alpha
	a1 := -2.0 * cosW0
	a2 := 1.0 - alpha

	return &BiquadFilter{
		b0: b0 / a0,
		b1: b1 / a0,
		b2: b2 / a0,
		a1: a1 / a0,
		a2: a2 / a0,
	}, nil
}

// ProcessSample filters a single sample using Direct Form II Transposed.
func (f *BiquadFilter) ProcessSample(x float64) float64 {
	y := f.b0*x + f.z1
	f.z1 = f.b1*x - f.a1*y + f.z2
	f.z2 = f.b2*x - f.a2*y
	return y
}

// ProcessSignal filters an entire slice of samples.
func (f *BiquadFilter) ProcessSignal(signal []float64) []float64 {
	out := make([]float64, len(signal))
	for i, x := range signal {
		out[i] = f.ProcessSample(x)
	}
	return out
}

// ============================================================================
// 4. 2-State Position-Velocity Linear Kalman Filter
// ============================================================================

// KalmanEstimate captures the posterior state and uncertainty after a Predict+Update cycle.
type KalmanEstimate struct {
	Position   float64 `json:"position"`
	Velocity   float64 `json:"velocity"`
	Innovation float64 `json:"innovation"`
	KalmanGain float64 `json:"kalman_gain"`
	VarianceP  float64 `json:"variance_p"`
}

// KalmanFilter implements a 2D constant-velocity state-space Kalman filter:
// State x = [pos, vel]^T, Transition F = [[1, dt], [0, 1]], Observation H = [1, 0].
type KalmanFilter struct {
	pos, vel             float64
	p00, p01, p10, p11   float64
	processNoiseQ        float64
	measurementNoiseR    float64
}

// NewKalmanFilter initializes a constant-velocity Kalman filter.
func NewKalmanFilter(initialPos, initialVel, processNoiseQ, measurementNoiseR float64) *KalmanFilter {
	if processNoiseQ <= 0 {
		processNoiseQ = 1e-3
	}
	if measurementNoiseR <= 0 {
		measurementNoiseR = 1.0
	}
	return &KalmanFilter{
		pos:               initialPos,
		vel:               initialVel,
		p00:               1.0,
		p01:               0.0,
		p10:               0.0,
		p11:               1.0,
		processNoiseQ:     processNoiseQ,
		measurementNoiseR: measurementNoiseR,
	}
}

// Step performs a time-step prediction (dt) followed by a measurement update (z).
func (kf *KalmanFilter) Step(z, dt float64) KalmanEstimate {
	if dt <= 0 {
		dt = 1.0
	}
	// 1. Predict: x_{k|k-1} = F x_{k-1|k-1}
	kf.pos = kf.pos + dt*kf.vel
	// P_{k|k-1} = F P F^T + Q*I
	np00 := kf.p00 + dt*(kf.p10+kf.p01) + dt*dt*kf.p11 + kf.processNoiseQ
	np01 := kf.p01 + dt*kf.p11
	np10 := kf.p10 + dt*kf.p11
	np11 := kf.p11 + kf.processNoiseQ
	kf.p00, kf.p01, kf.p10, kf.p11 = np00, np01, np10, np11

	// 2. Update with measurement z (H = [1, 0])
	innovation := z - kf.pos
	s := kf.p00 + kf.measurementNoiseR
	k0 := kf.p00 / s
	k1 := kf.p10 / s

	kf.pos += k0 * innovation
	kf.vel += k1 * innovation

	// P_{k|k} = (I - K H) P_{k|k-1}
	up00 := (1.0 - k0) * kf.p00
	up01 := (1.0 - k0) * kf.p01
	up10 := kf.p10 - k1*kf.p00
	up11 := kf.p11 - k1*kf.p01
	kf.p00, kf.p01, kf.p10, kf.p11 = up00, up01, up10, up11

	return KalmanEstimate{
		Position:   kf.pos,
		Velocity:   kf.vel,
		Innovation: innovation,
		KalmanGain: k0,
		VarianceP:  kf.p00,
	}
}

// FilterSeries runs the Kalman filter across a noisy 1D measurement series with uniform time step dt.
func (kf *KalmanFilter) FilterSeries(measurements []float64, dt float64) []KalmanEstimate {
	out := make([]KalmanEstimate, len(measurements))
	for i, z := range measurements {
		out[i] = kf.Step(z, dt)
	}
	return out
}
