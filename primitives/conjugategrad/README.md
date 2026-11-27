# `primitives/conjugategrad` (`v0.1.0`)

Package conjugategrad implements Hestenes-Stiefel Jacobi-Preconditioned
Conjugate Gradient (PCG) Krylov subspace solvers for symmetric positive-definite
microservice backpressure Laplacian systems Ax = b, with A-conjugacy checks,
cyclic-Jacobi spectral condition number kappa(M^-1 A) analysis, and
negative-curvature non-SPD refutation using only the Go standard library.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/conjugategrad` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/conjugategrad"
)

func main() {
	spec := conjugategrad.PresetConjugateGradSpec("", "standalone-showcase")
	report, err := conjugategrad.SolveConjugateGradKrylov(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ConjugateGradReport`** — ConjugateGradReport holds the Krylov PCG trajectory, spectral condition number, and SPD proof.
  - `func SolveConjugateGradKrylov(spec ConjugateGradSpec) (*ConjugateGradReport, error)` — SolveConjugateGradKrylov runs Jacobi-Preconditioned Conjugate Gradient and certifies SPD/Krylov invariants.
- **`type ConjugateGradSpec`** — ConjugateGradSpec configures a Preconditioned Conjugate Gradient Krylov pressure solve.
  - `func PresetConjugateGradSpec(preset, solverName string) ConjugateGradSpec` — PresetConjugateGradSpec returns one of three canonical 6-service Krylov Laplacian presets.
- **`type KrylovServiceNodeItem`** — KrylovServiceNodeItem summarizes one service's solved equilibrium queue potential x*_i.

## Isolated Verification

```sh
cd primitives/conjugategrad && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
