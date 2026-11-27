# `primitives/cgs` (`v0.1.0`)

Package cgs implements Peter Sonneveld's (1989) Conjugate Gradient Squared
(CGS) polynomial-squaring Krylov solver for non-symmetric linear conservation
systems A x = b without A^T transpose evaluations, certifying squared degree-2k
contraction and monitoring transient residual amplification spikes.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/cgs` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/cgs"
)

func main() {
	spec := cgs.PresetCGSSpec("", "standalone-showcase")
	report, err := cgs.ScanCGS(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CGSReport`** — CGSReport contains the machine-checkable Sonneveld CGS polynomial-squaring certificate.
  - `func ScanCGS(spec CGSSpec) (*CGSReport, error)` — ScanCGS executes Sonneveld's Conjugate Gradient Squared solver on A x = b without A^T transpose products and certifies squared polynomial convergence.
- **`type CGSSpec`** — CGSSpec defines a non-symmetric conservation system A x = b and spike/skew caps.
  - `func PresetCGSSpec(preset, scannerName string) CGSSpec` — PresetCGSSpec returns deterministic 6x6 non-symmetric conservation operators.
- **`type CGSVariableItem`** — CGSVariableItem captures one solved conservation state, residual, and row asymmetry.

## Isolated Verification

```sh
cd primitives/cgs && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
