# `primitives/sinkhornknopp` (`v0.1.0`)

Package sinkhornknopp implements Sinkhorn-Knopp alternating Bregman matrix
scaling for entropically regularized Kantorovich optimal transport,
Hilbert projective oscillation contraction tracking, entropic primal-dual
optimality verification, and Frobenius-Konig / Hall support diagnosis using
only the Go standard library.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/sinkhornknopp` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/sinkhornknopp"
)

func main() {
	spec := sinkhornknopp.PresetSinkhornKnoppSpec("", "standalone-showcase")
	report, err := sinkhornknopp.BalanceSinkhornTransport(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type SinkhornKnoppReport`** — SinkhornKnoppReport holds the Sinkhorn-Knopp coupling, Hilbert oscillation, and entropic dual gap.
  - `func BalanceSinkhornTransport(spec SinkhornKnoppSpec) (*SinkhornKnoppReport, error)` — BalanceSinkhornTransport solves the entropic Kantorovich optimal transport problem via Sinkhorn-Knopp scaling.
- **`type SinkhornKnoppSpec`** — SinkhornKnoppSpec configures an entropic optimal-transport traffic balancing problem.
  - `func PresetSinkhornKnoppSpec(preset, balancerName string) SinkhornKnoppSpec` — PresetSinkhornKnoppSpec returns one of three canonical entropic optimal-transport traffic regimes.
- **`type SinkhornRouteItem`** — SinkhornRouteItem describes one dominant ingress->cell transport corridor in the coupling P.

## Isolated Verification

```sh
cd primitives/sinkhornknopp && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
