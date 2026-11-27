# `primitives/gmres` (`v0.1.0`)

Package gmres implements Saad-Schultz Restarted GMRES(m) over orthonormal
Arnoldi subspaces via Modified Gram-Schmidt re-orthogonalization and
progressive plane Givens rotations on upper-Hessenberg least-squares
problems, solving non-symmetric microservice request-routing and Markov
drift systems Ax = b using only the Go standard library.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/gmres` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/gmres"
)

func main() {
	spec := gmres.PresetGMRESSpec("", "standalone-showcase")
	report, err := gmres.SolveGMRESArnoldi(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type GMRESReport`** — GMRESReport holds the Restarted GMRES(m) solution, Arnoldi orthonormality proof, and field-of-values audit.
  - `func SolveGMRESArnoldi(spec GMRESSpec) (*GMRESReport, error)` — SolveGMRESArnoldi executes Jacobi-preconditioned Restarted GMRES(m) with Modified Gram-Schmidt + Givens rotations.
- **`type GMRESServiceFlowItem`** — GMRESServiceFlowItem summarizes one directed service node's solved steady-state flow & skew.
- **`type GMRESSpec`** — GMRESSpec configures a Restarted GMRES(m) Arnoldi-Givens non-symmetric solve.
  - `func PresetGMRESSpec(preset, solverName string) GMRESSpec` — PresetGMRESSpec returns one of three canonical non-symmetric GMRES(m) drift presets.

## Isolated Verification

```sh
cd primitives/gmres && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
