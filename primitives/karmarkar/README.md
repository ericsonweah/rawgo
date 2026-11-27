# `primitives/karmarkar` (`v0.1.0`)

Package karmarkar implements Karmarkar-Nesterov self-concordant logarithmic
barrier interior-point linear optimization min c^T x s.t. Ax <= b via Phase-I
strict interior centering, damped Newton central-path steps, exact dual
certificate recovery y_i = 1/(t s_i), and complementary-slackness duality gap
verification y^T s = m/t -> 0 using only the Go standard library.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/karmarkar` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/karmarkar"
)

func main() {
	spec := karmarkar.PresetKarmarkarSpec("", "standalone-showcase")
	report, err := karmarkar.AllocateKarmarkarBarrier(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type BarrierHalfspace`** — BarrierHalfspace models one linear inequality a_i^T x <= b_i in the spend polytope.
- **`type KarmarkarPoolItem`** — KarmarkarPoolItem summarizes one cloud commitment pool's central-path primal/slack state.
- **`type KarmarkarReport`** — KarmarkarReport holds the central-path primal/dual optima, barrier stages, and complementarity proof.
  - `func AllocateKarmarkarBarrier(spec KarmarkarSpec) (*KarmarkarReport, error)` — AllocateKarmarkarBarrier runs Phase-I + Phase-II self-concordant logarithmic barrier optimization.
- **`type KarmarkarSpec`** — KarmarkarSpec configures a central-path logarithmic-barrier interior-point allocation.
  - `func PresetKarmarkarSpec(preset, allocatorName string) KarmarkarSpec` — PresetKarmarkarSpec returns one of three canonical multi-cloud barrier allocation presets.

## Isolated Verification

```sh
cd primitives/karmarkar && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
