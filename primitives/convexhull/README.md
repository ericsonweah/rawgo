# `primitives/convexhull` (`v0.1.0`)

Package convexhull implements Barber-Dobkin-Huhdanpaa 3D Quickhull with
horizon-ridge polytope expansion, Euler characteristic V - E + F = 2 verification,
exact volume/surface-area integration, and signed halfspace support-margin evaluation
to detect correlated multi-metric telemetry excursions missed by 1D marginal thresholds.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/convexhull` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/convexhull"
)

func main() {
	spec := convexhull.PresetConvexHullSpec("", "standalone-showcase")
	report, err := convexhull.AnalyzeConvexHull(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ConvexHullReport`** — ConvexHullReport contains Quickhull polytope invariants, Euler characteristic proof, and probe audits.
  - `func AnalyzeConvexHull(spec ConvexHullSpec) (*ConvexHullReport, error)` — AnalyzeConvexHull constructs the exact 3D Quickhull polytope, verifies V - E + F = 2, and audits live telemetry probes against all facet hyperplanes.
- **`type ConvexHullSpec`** — ConvexHullSpec configures a 3D Quickhull performance-envelope analysis.
  - `func PresetConvexHullSpec(preset, envelopeName string) ConvexHullSpec` — PresetConvexHullSpec returns one of three canonical 3D telemetry convex-hull regimes. Note how healthy load exhibits positive correlation between CPU%, P99 latency, and IOPS, forming a tilted 3D convex tube inside the 1D bounding box [15..82% CPU, 8..44ms P99, 10..75k IOPS]!
- **`type HullFacetItem`** — HullFacetItem summarizes one outward-oriented triangular facet {x : <Normal, x> <= Offset}.
- **`type Point3D`** — Point3D represents one 3D operating-regime telemetry vector (e.g., CPU%, P99ms, IOPSk).
- **`type ProbeMarginAudit`** — ProbeMarginAudit records one live telemetry window's signed Euclidean distance to the hull boundary.

## Isolated Verification

```sh
cd primitives/convexhull && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
