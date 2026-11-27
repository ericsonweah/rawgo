# `primitives/waveletrg` (`v0.1.0`)

Package waveletrg implements an Orthonormal Daubechies-D4 Discrete Wavelet Transform
(with exact Parseval energy conservation verification), Wavelet Leader structure
functions, Abry-Veitch Hurst exponent estimation, and Renormalization-Group
Multifractal Singularity Spectra for multi-scale microburst cascade detection.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/waveletrg` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/waveletrg"
)

func main() {
	report, err := waveletrg.AnalyzeWaveletRGCascade(waveletrg.WaveletRGSpec{})
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type DyadicScaleBandItem`** — DyadicScaleBandItem summarizes wavelet energy, leader suprema, and RG variance ratio at scale j.
- **`type WaveletRGReport`** — WaveletRGReport summarizes the Renormalization-Group & Wavelet Leader multifractal analysis.
  - `func AnalyzeWaveletRGCascade(spec WaveletRGSpec) (*WaveletRGReport, error)` — AnalyzeWaveletRGCascade runs Daubechies-D4 DWT, Wavelet Leaders, Abry-Veitch Hurst, and RG coarse-graining.
- **`type WaveletRGSpec`** — WaveletRGSpec configures multi-scale Daubechies-D4 Hurst & multifractal cascade analysis.

## Exported Functions

- `func ForwardD4DWT(x []float64, maxLevel int) ([][]float64, []float64)` — ForwardD4DWT computes multi-level periodic Daubechies-D4 DWT on a power-of-2 signal x (N = 2^J). Returns detail bands details[j] (for j=1..maxLevel, finest j=1 has length N/2) and coarsest approx.

## Isolated Verification

```sh
cd primitives/waveletrg && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
