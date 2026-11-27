# `primitives/pontryagin` (`v0.1.0`)

Package pontryagin implements Pontryagin's Maximum Principle (PMP, 1962) and
Two-Point Boundary-Value Problem (TPBVP) Hamiltonian State-Costate Synthesis
for continuous-time pre-warm burst autoscaling without bang-bang chattering.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/pontryagin` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/pontryagin"
)

func main() {
	spec := pontryagin.PresetPontryaginSpec("", "standalone-showcase")
	report, err := pontryagin.SynthesizePontryaginAutoscaler(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type PontryaginReport`** — PontryaginReport contains the converged state/costate TPBVP trajectory, PMP optimality residual, and bang-bang comparison.
  - `func SynthesizePontryaginAutoscaler(spec PontryaginSpec) (*PontryaginReport, error)` — SynthesizePontryaginAutoscaler solves the Hamiltonian state-costate TPBVP via exact discrete-symplectic adjoint + Birgin-Martinez-Raydan SPG.
- **`type PontryaginSpec`** — PontryaginSpec configures a continuous-time Bolza optimal burst autoscaling TPBVP.
  - `func PresetPontryaginSpec(preset, controllerName string) PontryaginSpec` — PresetPontryaginSpec returns one of three canonical continuous-time burst autoscaling TPBVP regimes.
- **`type TrajectorySample`** — TrajectorySample records state, costate, and Hamiltonian-minimizing control along [0, T].

## Isolated Verification

```sh
cd primitives/pontryagin && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
