package dsp

import (
	"math"
	"math/cmplx"
	"testing"
)

func TestCooleyTukeyFFTPeriodogramBiquadAndKalmanFilter(t *testing.T) {
	// 1. Generate a 256-sample composite signal sampled at 256 Hz:
	//    x(t) = 3.0*sin(2*pi*16*t) + 1.2*cos(2*pi*64*t)
	const n = 256
	const fs = 256.0
	sig := make([]float64, n)
	for i := 0; i < n; i++ {
		tm := float64(i) / fs
		sig[i] = 3.0*math.Sin(2.0*math.Pi*16.0*tm) + 1.2*math.Cos(2.0*math.Pi*64.0*tm)
	}

	// Verify FFT -> IFFT exact reconstruction
	cSig := PadPowerOfTwo(sig)
	spec, err := FFT(cSig)
	if err != nil {
		t.Fatalf("FFT: %v", err)
	}
	inv, err := IFFT(spec)
	if err != nil {
		t.Fatalf("IFFT: %v", err)
	}
	for i := 0; i < n; i++ {
		if math.Abs(real(inv[i])-sig[i]) > 1e-11 || math.Abs(imag(inv[i])) > 1e-11 {
			t.Fatalf("IFFT mismatch at %d: got %v, want %v", i, inv[i], sig[i])
		}
	}

	// Verify Parseval's Theorem: sum |x[n]|^2 == (1/N) sum |X[k]|^2
	timeEnergy := 0.0
	freqEnergy := 0.0
	for i := 0; i < n; i++ {
		timeEnergy += sig[i] * sig[i]
		mag := cmplx.Abs(spec[i])
		freqEnergy += (mag * mag) / float64(n)
	}
	if math.Abs(timeEnergy-freqEnergy) > 1e-9 {
		t.Fatalf("Parseval energy mismatch: time=%f freq=%f", timeEnergy, freqEnergy)
	}

	// 2. Periodogram dominant frequency extraction (without windowing, exact bin centers 16 Hz and 64 Hz)
	psd, err := ComputePeriodogram(sig, fs, false, 2)
	if err != nil {
		t.Fatalf("ComputePeriodogram: %v", err)
	}
	if len(psd.DominantPeaks) != 2 {
		t.Fatalf("expected 2 dominant peaks, got %d", len(psd.DominantPeaks))
	}
	if math.Abs(psd.DominantPeaks[0].FrequencyHz-16.0) > 1e-6 || math.Abs(psd.DominantPeaks[0].Magnitude-3.0) > 1e-6 {
		t.Fatalf("unexpected primary peak: %+v", psd.DominantPeaks[0])
	}
	if math.Abs(psd.DominantPeaks[1].FrequencyHz-64.0) > 1e-6 || math.Abs(psd.DominantPeaks[1].Magnitude-1.2) > 1e-6 {
		t.Fatalf("unexpected secondary peak: %+v", psd.DominantPeaks[1])
	}

	// 3. Low-pass Butterworth Biquad filter at cutoff 30 Hz should pass 16 Hz and attenuate 64 Hz
	lpf, err := NewLowPassBiquad(fs, 30.0)
	if err != nil {
		t.Fatalf("NewLowPassBiquad: %v", err)
	}
	filtered := lpf.ProcessSignal(sig)
	// Measure steady-state PSD of second half
	steadyPSD, err := ComputePeriodogram(filtered[128:], fs, false, 2)
	if err != nil {
		t.Fatalf("ComputePeriodogram filtered: %v", err)
	}
	if math.Abs(steadyPSD.DominantPeaks[0].FrequencyHz-16.0) > 1e-6 {
		t.Fatalf("expected 16 Hz to remain dominant after 30 Hz LPF, got %+v", steadyPSD.DominantPeaks[0])
	}

	// 4. Kalman filter tracking a constant-velocity ramp x(k) = 2.5 * k under measurement noise
	kf := NewKalmanFilter(0.0, 2.0, 0.01, 0.5)
	noisy := make([]float64, 50)
	rawMSE := 0.0
	kalmanMSE := 0.0
	for k := 0; k < 50; k++ {
		truePos := 2.5 * float64(k)
		noise := 0.6 * math.Sin(float64(k)*1.7)
		noisy[k] = truePos + noise
		rawMSE += noise * noise
	}
	ests := kf.FilterSeries(noisy, 1.0)
	for k := 10; k < 50; k++ {
		truePos := 2.5 * float64(k)
		diff := ests[k].Position - truePos
		kalmanMSE += diff * diff
	}
	if kalmanMSE >= rawMSE {
		t.Fatalf("expected Kalman filter to reduce MSE: kalmanMSE=%f rawMSE=%f", kalmanMSE, rawMSE)
	}
	if math.Abs(ests[49].Velocity-2.5) > 0.15 {
		t.Fatalf("expected Kalman velocity to converge near 2.5, got %f", ests[49].Velocity)
	}
}
