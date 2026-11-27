# `primitives/hinfinity` (`v0.1.0`)

Package hinfinity implements an H-infinity (H_inf) Robust Minimax Disturbance-Attenuation
Controller via bisection gamma-iteration on the Game-Theoretic Algebraic Riccati Equation
(GARE) and frequency-response singular-value supremum ||T_zw(jw)||_inf verification.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/hinfinity` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/hinfinity"
)

func main() {
	report, err := hinfinity.SynthesizeHostHInfinityController(hinfinity.HostHInfinitySpec{})
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type BodeSingularPoint`** — BodeSingularPoint captures ||T_zw(jw)||_2 at one frequency omega (rad/s).
- **`type HostHInfinityReport`** — HostHInfinityReport contains the optimal H-infinity gamma*, Riccati solution, and frequency peak.
  - `func SynthesizeHostHInfinityController(spec HostHInfinitySpec) (*HostHInfinityReport, error)` — SynthesizeHostHInfinityController solves the two-player minimax H-infinity GARE via gamma-bisection.
- **`type HostHInfinitySpec`** — HostHInfinitySpec configures H-infinity minimax disturbance-attenuation synthesis.

## Isolated Verification

```sh
cd primitives/hinfinity && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
