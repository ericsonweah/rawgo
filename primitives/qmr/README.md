# `primitives/qmr` (`v0.1.0`)

Package qmr implements Roland Freund & Noel Nachtigal's (1991) two-sided
Bi-Lanczos Quasi-Minimal Residual (QMR) solver for non-Hermitian linear
conservation systems A x = b, constructing dual unit-norm bi-orthogonal
Lanczos bases (V_k, W_k) via A and A^T and minimizing the tridiagonal
quasi-residual ||rho_1 e_1 - T_tilde_k y_k||_2 via Givens QR rotations.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/qmr` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/qmr"
)

func main() {
	spec := qmr.PresetQMRSpec("", "standalone-showcase")
	report, err := qmr.ScanQMR(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type QMRReport`** — QMRReport contains the machine-checkable Freund-Nachtigal two-sided QMR certificate.
  - `func ScanQMR(spec QMRSpec) (*QMRReport, error)` — ScanQMR executes Freund & Nachtigal's two-sided Bi-Lanczos QMR solver using forward A and adjoint A^T products and Givens QR quasi-minimization.
- **`type QMRSpec`** — QMRSpec defines a non-Hermitian linear conservation system A x = b.
  - `func PresetQMRSpec(preset, scannerName string) QMRSpec` — PresetQMRSpec returns deterministic 6x6 non-Hermitian conservation operators.
- **`type QMRVariableItem`** — QMRVariableItem captures one solved conservation state, residual, and bi-Lanczos delta.

## Isolated Verification

```sh
cd primitives/qmr && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
