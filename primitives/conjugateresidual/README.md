# `primitives/conjugateresidual` (`v0.1.0`)

Package conjugateresidual implements the Stiefel-Hestenes Conjugate Residual (CR)
short-recurrence Krylov solver for Hermitian/symmetric indefinite linear conservation
systems A x = b, monotonically minimizing ||b - A x_k||_2 via A^2-orthogonal directions
without squaring the condition number via normal equations A^T A.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/conjugateresidual` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/conjugateresidual"
)

func main() {
	spec := conjugateresidual.PresetConjugateResidualSpec("", "standalone-showcase")
	report, err := conjugateresidual.ScanConjugateResidual(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CRStateVariableItem`** — CRStateVariableItem captures one solved conservation state, its component residual, and eigenvalue.
- **`type ConjugateResidualReport`** — ConjugateResidualReport contains the machine-checkable Stiefel-Hestenes CR convergence certificate.
  - `func ScanConjugateResidual(spec ConjugateResidualSpec) (*ConjugateResidualReport, error)` — ScanConjugateResidual executes Stiefel-Hestenes Conjugate Residual (CR) on A x = b and certifies monotonic 2-norm residual descent and A^2-search-direction orthogonality.
- **`type ConjugateResidualSpec`** — ConjugateResidualSpec defines a symmetric (possibly indefinite) conservation system A x = b.
  - `func PresetConjugateResidualSpec(preset, scannerName string) ConjugateResidualSpec` — PresetConjugateResidualSpec returns deterministic symmetric indefinite conservation systems.

## Isolated Verification

```sh
cd primitives/conjugateresidual && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
