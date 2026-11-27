# `primitives/levinvtrans` (`v0.1.0`)

Package levinvtrans implements David Levin's (Int. J. Comput. Math. Section B 3:371-380,
1973, "Development of non-linear transformations for improving convergence of sequences")
Nonlinear v-Transformation (`omega_n^(v) = Delta S_n * Delta S_{n+1} / (Delta S_n - Delta S_{n+1})`)
Rational Sequence & Cloud FinOps Equilibrium Accelerator.

PrimitiveOrdinal = 608. Zero external or sibling RawGo dependencies.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/levinvtrans` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/levinvtrans"
)

func main() {
	spec := levinvtrans.PresetLevinVSpec("", "standalone-showcase")
	report, err := levinvtrans.SolveLevinV(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type LevinVReport`** — LevinVReport summarizes convergence acceleration, geometric kernel annihilation, and budget gate status.
  - `func SolveLevinV(spec LevinVSpec) (*LevinVReport, error)` — SolveLevinV runs Levin's (1973) nonlinear v-transformation and certifies budget compliance.
- **`type LevinVSpec`** — LevinVSpec configures a Levin (1973) v-transformation FinOps series acceleration.
  - `func PresetLevinVSpec(preset, plannerName string) LevinVSpec` — PresetLevinVSpec returns canonical cloud FinOps commitment presets for Levin v-transformation acceleration.

## Exported Functions

- `func AccelerateLevinV(partialSums []float64, beta float64) (bestEst float64, bestOrder int, estErr float64, err error)` — AccelerateLevinV evaluates Levin's (1973) v-transformation table across partialSums with shift parameter beta > 0, returning the highest stable rational approximant v_k^(n) and estimated truncation error |v_k^(n) - v_{k-1}^(n+1)|.

## Isolated Verification

```sh
cd primitives/levinvtrans && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
