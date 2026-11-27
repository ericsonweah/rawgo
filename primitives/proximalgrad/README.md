# `primitives/proximalgrad` (`v0.1.0`)

Package proximalgrad implements Beck-Teboulle Monotone Accelerated
Proximal-Gradient (MFISTA) composite optimization min_{0<=x<=u} f(x) + lambda ||x||_1
with backtracking quadratic majorization, boxed soft-thresholding shrinkage,
generalized gradient mapping stationarity ||G_L(x*)||_2, and KKT subgradient
certificates for sparse cloud SKU pruning using only the Go standard library.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/proximalgrad` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/proximalgrad"
)

func main() {
	spec := proximalgrad.PresetProximalGradSpec("", "standalone-showcase")
	report, err := proximalgrad.OptimizeProximalGradSparse(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ProximalGradReport`** — ProximalGradReport holds the sparse SKU portfolio, FISTA Lipschitz/KKT proofs, and budget verdict.
  - `func OptimizeProximalGradSparse(spec ProximalGradSpec) (*ProximalGradReport, error)` — OptimizeProximalGradSparse solves the composite l1-regularized SKU pruning problem via Monotone FISTA.
- **`type ProximalGradSpec`** — ProximalGradSpec configures an MFISTA l1-sparse SKU pruning & composite spend optimization run.
  - `func PresetProximalGradSpec(preset, optimizerName string) ProximalGradSpec` — PresetProximalGradSpec returns one of three canonical MFISTA l1-sparse SKU pruning presets.
- **`type ProximalSKUAllocationItem`** — ProximalSKUAllocationItem summarizes one SKU's sparse FISTA allocation and KKT subgradient status.
- **`type ProximalSKUCandidate`** — ProximalSKUCandidate describes one candidate cloud SKU pool in the composite spend optimizer.

## Isolated Verification

```sh
cd primitives/proximalgrad && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
