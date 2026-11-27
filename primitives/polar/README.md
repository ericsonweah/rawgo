# `github.com/ericsonweah/rawgo/primitives/polar` (`v0.2.0`)

Zero-dependency **Erdal Arıkan Channel-Polarizing Codes ($G_N = F^{\otimes n}$)** + **Gaussian-Approximation (`GA`) & Bhattacharyya Channel-Reliability Design** + **Systematic Polar Encoding** + **Tal–Vardy `CRC`-Aided Successive-Cancellation List (`CA-SCL`) Decoder (`CASCLPolarCodec`)** with $O(L N \log N)$ Lazy Path Cloning.

## Highlights

- **`CASCLPolarCodec` (`NewCASCLPolarCodec`, `DecodeCASCL`)** (`v0.2.0`):
  - Supports power-of-two blocklengths $N = 2^n$ (e.g. $N \in \{64, 128, 256, 512, 1024\}$), arbitrary payload dimension $K$, and standard outer check polynomials **`CRC8`** (`0xD5`), **`CRC16`** (`0x1021`), and **`CRC24`** (`0xB2B117`, 3GPP TS 38.212 CRC24C).
  - **Channel Reliability Ranking (`DesignFrozenBitsGA`, `DesignFrozenBitsBhattacharyya`)**: Chung–Richardson–Urbanke / Trifonov Density-Evolution Gaussian Approximation on BI-AWGN ($\mu^- = \phi^{-1}(1 - (1 - \phi(\mu))^2)$, $\mu^+ = 2\mu$) and Arıkan BEC Bhattacharyya recursion.
  - **Arıkan $O(N \log N)$ Systematic Polar Encoding (`EncodeSystematic`)**: Two-pass involutory butterfly transform guaranteeing $x_{\mathcal{A}} = [u_{\text{info}} \,\|\, \text{CRC}]$ and $(x G_N)_{\mathcal{F}} = 0$.
  - **Lazy-Cloning LLR `CA-SCL` (`DecodeCASCL(llr, listSize)`)**: Reference-counted stage pointer sharing across $L \in \{1, 2, 4, 8, 16, 32\}$, numerically stable Balatsoukas-Stimming LLR softplus path metrics $\text{PM}_l^{(i)} = \text{PM}_l^{(i-1)} + \ln(1 + e^{-(1-2\hat{u}_i) L_l^{(i)}})$, and minimum-metric CRC-valid codeword selection.
- **Channel Polarization & ML Verification (`Run`, `ComputeBhattacharyyaZ`, `PolarTransform`)**:
  - Exact capacity conservation $\frac{1}{N}\sum_{i=1}^N (1 - Z_N^{(i)}) = 1 - Z_0$ and exhaustive $2^K$ Maximum-Likelihood cross-verification.

## Isolated Verification

```sh
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -count=1 ./...
GOWORK=off GOPROXY=off CGO_ENABLED=1 go test -race -count=1 ./...
GOWORK=off GOPROXY=off CGO_ENABLED=0 go test -run=^$ -bench=. -benchmem -benchtime=50ms -count=3 ./...
```
