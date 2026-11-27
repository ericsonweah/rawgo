# `primitives/koopman` (`v0.1.0`)

Package koopman implements Extended Dynamic Mode Decomposition (EDMD) with
nonlinear Hermite & radial-basis observable dictionary lifting, Householder-Hessenberg
reduction, and Francis double-shift Real Schur QR eigenvalue decomposition.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/koopman` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/koopman"
)

func main() {
	report, err := koopman.ForecastTelemetryKoopmanSpectrum(koopman.KoopmanSpectralSpec{})
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type KoopmanEigenmodeItem`** — KoopmanEigenmodeItem summarizes one discrete/continuous Koopman eigenvalue mode.
- **`type KoopmanForecastStep`** — KoopmanForecastStep records multi-step Koopman linear-lifted predictions ahead of saturation.
- **`type KoopmanSpectralReport`** — KoopmanSpectralReport summarizes EDMD dictionary lifting, Koopman spectrum, and saturation forecast.
  - `func ForecastTelemetryKoopmanSpectrum(spec KoopmanSpectralSpec) (*KoopmanSpectralReport, error)` — ForecastTelemetryKoopmanSpectrum lifts nonlinear (load, queue_latency) snapshots via Hermite EDMD, solves for the Koopman operator K, extracts its Real Schur eigenvalues, and forecasts instability.
- **`type KoopmanSpectralSpec`** — KoopmanSpectralSpec configures EDMD Koopman operator spectral analysis & multi-step prediction.

## Exported Functions

- `func ComputeRealSchurEigenvalues(M [][]float64) []complex128` — ComputeRealSchurEigenvalues computes all complex eigenvalues of a real square matrix M via Householder Hessenberg reduction + shifted QR iteration with 2x2 block deflation.
- `func LiftDictionary(x0, x1 float64) [DictDim]float64`

## Isolated Verification

```sh
cd primitives/koopman && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
