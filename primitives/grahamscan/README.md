# `primitives/grahamscan` (`v0.1.0`)

Package grahamscan implements O(n log n) Graham Scan polar-angle monotone-stack
2D convex hull certification and lower-left latency-loss Pareto frontier extraction
across multi-POP transit peering telemetry.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/grahamscan` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/grahamscan"
)

func main() {
	spec := grahamscan.PresetGrahamScanSpec("", "standalone-showcase")
	report, err := grahamscan.CertifyGrahamScanHull(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type GrahamHullVertexItem`** — GrahamHullVertexItem captures an extreme vertex on the CCW Graham convex hull or Pareto frontier.
- **`type GrahamLinkPoint`** — GrahamLinkPoint represents one candidate transit peering link in (LatencyMS, LossBps) space.
- **`type GrahamScanReport`** — GrahamScanReport contains the machine-checkable Graham Scan CCW hull and Pareto envelope certificate.
  - `func CertifyGrahamScanHull(spec GrahamScanSpec) (*GrahamScanReport, error)` — CertifyGrahamScanHull executes O(n log n) Graham Scan convex hull construction, verifies CCW half-plane containment, and extracts the lower-left Pareto frontier.
- **`type GrahamScanSpec`** — GrahamScanSpec defines a multi-POP peering link geometry and SLA envelope.
  - `func PresetGrahamScanSpec(preset, envelopeName string) GrahamScanSpec` — PresetGrahamScanSpec returns deterministic multi-POP peering link clouds.

## Isolated Verification

```sh
cd primitives/grahamscan && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
