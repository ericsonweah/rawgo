# `primitives/bicg` (`v0.1.0`)

Package `bicg` provides a standalone, 100% zero-third-party-dependency RawGo primitive (`github.com/ericsonweah/rawgo/primitives/bicg`).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/bicg` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/bicg"
)

func main() {
	spec := bicg.PresetBiCGSpec("", "standalone-showcase")
	report, err := bicg.ScanBiCG(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type BiCGReport`** — BiCGReport summarizes Fletcher's coupled two-term Biconjugate Gradient solving.
  - `func ScanBiCG(spec BiCGSpec) (*BiCGReport, error)` — ScanBiCG executes Fletcher's coupled two-term Biconjugate Gradient solver on A x = b and A^T x_tilde = b_tilde.
- **`type BiCGSpec`** — BiCGSpec configures Fletcher's Dual-Tridiagonal Biconjugate Gradient (BiCG) solver.
  - `func PresetBiCGSpec(preset, name string) BiCGSpec` — PresetBiCGSpec returns deterministic 6x6 non-Hermitian conservation operators for Fletcher BiCG solving.
- **`type BiCGVariableItem`** — BiCGVariableItem records one coupled primal and adjoint solved state under Fletcher BiCG.

## Isolated Verification

```sh
cd primitives/bicg && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
