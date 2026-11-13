# github.com/ericsonweah/rawgo/primitives/dsp

Zero-dependency digital signal processing, Cooley-Tukey Radix-2 Fast Fourier Transform (`FFT`/`IFFT`), windowed spectral periodogram, biquad IIR filtering, and linear Kalman state estimation.

## Capabilities
- Bit-reversal Cooley-Tukey Radix-2 `FFT`, `IFFT`, and `ConvolveFFT`
- Hann, Hamming, and Blackman windowing (`ApplyHannWindow`, `ApplyHammingWindow`) and `ComputePeriodogram` dominant frequency extraction
- Second-order Butterworth `BiquadFilter` (`NewLowPassBiquad`, `NewHighPassBiquad`)
- Position-velocity 2-state `KalmanFilter` (`Predict`, `Update`, `FilterSeries`)
