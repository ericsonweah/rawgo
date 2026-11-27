# `primitives/tfqmr` (`v0.1.0`)

Package tfqmr implements Roland Freund's (1993) Transpose-Free Quasi-Minimal
Residual (TFQMR) Krylov solver for general non-symmetric linear conservation
systems A x = b without A^T matrix-vector products, certifying monotone tau_m
descent and Freund's quasi-minimal upper bound ||b - A x_m||_2 <= tau_m * sqrt(m+1).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/tfqmr` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/tfqmr"
)

func main() {
	spec := tfqmr.PresetTFQMRSpec("", "standalone-showcase")
	report, err := tfqmr.ScanTFQMR(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type TFQMRReport`** — TFQMRReport contains the machine-checkable Freund TFQMR convergence certificate.
  - `func ScanTFQMR(spec TFQMRSpec) (*TFQMRReport, error)` — ScanTFQMR executes Freund's Transpose-Free Quasi-Minimal Residual solver on A x = b and certifies monotone tau_m contraction and Freund's sqrt(m+1) residual upper bound.
- **`type TFQMRSpec`** — TFQMRSpec defines a general non-symmetric advection-diffusion / queueing-drift system A x = b.
  - `func PresetTFQMRSpec(preset, scannerName string) TFQMRSpec` — PresetTFQMRSpec returns deterministic 6x6 non-symmetric advection-diffusion drift systems.
- **`type TFQMRVariableItem`** — TFQMRVariableItem captures one solved conservation state, residual, and row skew asymmetry.

## Isolated Verification

```sh
cd primitives/tfqmr && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
