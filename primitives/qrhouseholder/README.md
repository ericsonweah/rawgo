# `primitives/qrhouseholder` (`v0.1.0`)

Package `qrhouseholder` provides a standalone, 100% zero-third-party-dependency RawGo primitive (`github.com/ericsonweah/rawgo/primitives/qrhouseholder`).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/qrhouseholder` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/qrhouseholder"
)

func main() {
	spec := qrhouseholder.PresetQRHouseholderSpec("", "standalone-showcase")
	report, err := qrhouseholder.FactorizeAndSolveRRQR(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type QRHouseholderReport`** — QRHouseholderReport captures Rank-Revealing Householder QR factorization & orthogonal least-squares certificates.
  - `func FactorizeAndSolveRRQR(spec QRHouseholderSpec) (*QRHouseholderReport, error)` — FactorizeAndSolveRRQR runs Businger-Golub Column-Pivoted Householder QR without forming A^T A.
- **`type QRHouseholderSpec`** — QRHouseholderSpec configures Businger-Golub Column-Pivoted Rank-Revealing Householder QR regression.
  - `func PresetQRHouseholderSpec(preset, analyzerName string) QRHouseholderSpec` — PresetQRHouseholderSpec returns deterministic observability sensor RRQR regression presets.
- **`type QRSensorCoefficientItem`** — QRSensorCoefficientItem reports pivot rank order, |R_kk| diagonal leverage, and fitted weight for one sensor.

## Isolated Verification

```sh
cd primitives/qrhouseholder && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
