package tsdb

import (
	"math"
	"math/bits"
	"math/cmplx"
	"sort"
)

// SpectralPeak represents a dominant frequency component extracted from a TSDB series.
type SpectralPeak struct {
	FrequencyHz float64 `json:"frequency_hz"`
	Magnitude   float64 `json:"magnitude"`
	Power       float64 `json:"power"`
}

// SeriesSpectrumReport summarizes Cooley-Tukey FFT spectral analysis and Kalman smoothing over TSDB samples.
type SeriesSpectrumReport struct {
	FFTSize        int            `json:"fft_size"`
	SampleRateHz   float64        `json:"sample_rate_hz"`
	DominantPeaks  []SpectralPeak `json:"dominant_peaks"`
	SmoothedValues []float64      `json:"smoothed_values"`
	FinalVelocity  float64        `json:"final_velocity"`
}

// AnalyzeSeriesSpectrumAndKalman computes the Cooley-Tukey Radix-2 FFT periodogram and 2-state Kalman smoothed series.
func AnalyzeSeriesSpectrumAndKalman(samples []Sample, sampleRateHz float64, topK int) SeriesSpectrumReport {
	if len(samples) == 0 {
		return SeriesSpectrumReport{}
	}
	if sampleRateHz <= 0 {
		sampleRateHz = 1.0
	}
	nPow2 := 1
	if len(samples) > 1 {
		nPow2 = 1 << bits.Len(uint(len(samples)-1))
	}
	a := make([]complex128, nPow2)
	for i, s := range samples {
		a[i] = complex(s.Value, 0)
	}
	// Iterative Cooley-Tukey Radix-2 FFT
	for i, j := 1, 0; i < nPow2; i++ {
		bit := nPow2 >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j ^= bit
		if i < j {
			a[i], a[j] = a[j], a[i]
		}
	}
	for length := 2; length <= nPow2; length <<= 1 {
		half := length >> 1
		wLen := cmplx.Rect(1.0, -2.0*math.Pi/float64(length))
		for i := 0; i < nPow2; i += length {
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

	half := nPow2 / 2
	peaks := make([]SpectralPeak, 0, half)
	for k := 1; k <= half; k++ {
		mag := cmplx.Abs(a[k]) / float64(len(samples))
		if k < half {
			mag *= 2.0
		}
		peaks = append(peaks, SpectralPeak{
			FrequencyHz: float64(k) * sampleRateHz / float64(nPow2),
			Magnitude:   mag,
			Power:       mag * mag,
		})
	}
	sort.Slice(peaks, func(i, j int) bool {
		return peaks[i].Power > peaks[j].Power
	})
	if topK <= 0 || topK > len(peaks) {
		topK = len(peaks)
	}

	// 2-state Position-Velocity Kalman smoothing
	pos := samples[0].Value
	vel := 0.0
	p00, p01, p10, p11 := 1.0, 0.0, 0.0, 1.0
	q, r := 0.01, 0.25
	dt := 1.0 / sampleRateHz
	smoothed := make([]float64, len(samples))
	for i, s := range samples {
		pos += dt * vel
		np00 := p00 + dt*(p10+p01) + dt*dt*p11 + q
		np01 := p01 + dt*p11
		np10 := p10 + dt*p11
		np11 := p11 + q
		p00, p01, p10, p11 = np00, np01, np10, np11

		innov := s.Value - pos
		denom := p00 + r
		k0 := p00 / denom
		k1 := p10 / denom
		pos += k0 * innov
		vel += k1 * innov
		p00, p01, p10, p11 = (1.0-k0)*p00, (1.0-k0)*p01, p10-k1*p00, p11-k1*p01
		smoothed[i] = pos
	}

	return SeriesSpectrumReport{
		FFTSize:        nPow2,
		SampleRateHz:   sampleRateHz,
		DominantPeaks:  peaks[:topK],
		SmoothedValues: smoothed,
		FinalVelocity:  vel,
	}
}
