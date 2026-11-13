# github.com/ericsonweah/rawgo/primitives/wavelet

Zero-dependency Wavelet Multiresolution Transform (`Haar` & `Daubechies D4`), VisuShrink soft-thresholding denoiser, orthonormal 1D/2D Discrete Cosine Transform (`DCT-II`/`IDCT-III`), and 64-bit Perceptual Hash (`pHash`).

## Capabilities
- Multi-level orthonormal `HaarDWT1D`, `HaarIDWT1D`, `DenoiseHaarSoftThreshold`
- 4-tap Ingrid Daubechies `DaubechiesD4DWT` & `DaubechiesD4IDWT`
- Orthonormal `DCT1D`, `IDCT1D`, `DCT2D`, `IDCT2D`
- 64-bit DCT Perceptual Hash (`ComputePerceptualHash64`, `PHashHammingDistance`)
