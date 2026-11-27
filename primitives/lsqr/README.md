# `primitives/lsqr` (`v0.1.0`)

Package lsqr implements Paige & Saunders' Golub-Kahan Lanczos bidiagonalization
LSQR solver (ACM TOMS Algorithm 583) for overdetermined and damped least-squares
telemetry tomography min ||A x - b||_2^2 + lambda^2 ||x||_2^2 without forming A^T A.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/lsqr` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/lsqr"
)

func main() {
	spec := lsqr.PresetLSQRSpec("", "standalone-showcase")
	report, err := lsqr.ScanLSQR(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type LSQRReport`** — LSQRReport summarizes a Paige-Saunders Golub-Kahan bidiagonalization LSQR scan.
  - `func ScanLSQR(spec LSQRSpec) (*LSQRReport, error)` — ScanLSQR executes Paige & Saunders' Golub-Kahan bidiagonalization LSQR solver.
- **`type LSQRSpec`** — LSQRSpec configures a Paige-Saunders Golub-Kahan bidiagonalization LSQR scan.
  - `func PresetLSQRSpec(preset, scannerName string) LSQRSpec` — PresetLSQRSpec returns one of three deterministic 10x6 telemetry tomography operators.
- **`type LSQRVariableItem`** — LSQRVariableItem summarizes one reconstructed tomography variable x_j.

## Isolated Verification

```sh
cd primitives/lsqr && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
