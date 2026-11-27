# `primitives/ellipsoid` (`v0.1.0`)

Package ellipsoid implements the Khachiyan-Shor-Nemirovski-Yudin Deep-Cut
Ellipsoid Algorithm for coupled bare-metal host polytope feasibility,
Chebyshev maximum-inscribed safety-ball centering, and empty-polytope
deep-cut refutation with verified exponential volume contraction.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/ellipsoid` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/ellipsoid"
)

func main() {
	spec := ellipsoid.PresetEllipsoidSpec("", "standalone-showcase")
	report, err := ellipsoid.CertifyEllipsoidFeasibility(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type AxisCoordinateItem`** — AxisCoordinateItem summarizes one dimension of the certified Chebyshev interior point.
- **`type EllipsoidReport`** — EllipsoidReport certifies polytope interior feasibility, Chebyshev safety radius, or an algebraic deep-cut empty-polytope proof.
  - `func CertifyEllipsoidFeasibility(spec EllipsoidSpec) (*EllipsoidReport, error)` — CertifyEllipsoidFeasibility runs Khachiyan-Shor deep-cut ellipsoid feasibility and Chebyshev centering.
- **`type EllipsoidSpec`** — EllipsoidSpec configures a Khachiyan-Shor deep-cut ellipsoid feasibility & Chebyshev run.
  - `func PresetEllipsoidSpec(preset, envelopeName string) EllipsoidSpec` — PresetEllipsoidSpec returns deterministic 4D bare-metal CPU/RAM/PCIe/VRM polytope presets.
- **`type HalfspaceConstraint`** — HalfspaceConstraint represents one linear host safety inequality <NormalA, x> <= BoundB.

## Isolated Verification

```sh
cd primitives/ellipsoid && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
