# `primitives/floydwarshall` (`v0.1.0`)

Package floydwarshall implements Floyd-Warshall-Kleene O(V^3) all-pairs
transitive latency closure over the min-plus tropical semiring, canonical
next-hop routing table reconstruction, triangle-inequality metric auditing,
and negative diagonal cycle-trace witness extraction using only the Go stdlib.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/floydwarshall` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/floydwarshall"
)

func main() {
	spec := floydwarshall.PresetFloydWarshallSpec("", "standalone-showcase")
	report, err := floydwarshall.ComputeFloydWarshallClosure(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type DirectedLatencyEdge`** — DirectedLatencyEdge models a directed inter-region link (u -> v) with signed latency/drift weight (ms).
- **`type FloydRegionEccentricity`** — FloydRegionEccentricity summarizes one region's out/in eccentricity and tropical diagonal trace.
- **`type FloydWarshallReport`** — FloydWarshallReport holds the certified tropical closure, diameter path, and negative-trace witness.
  - `func ComputeFloydWarshallClosure(spec FloydWarshallSpec) (*FloydWarshallReport, error)` — ComputeFloydWarshallClosure computes the O(V^3) tropical min-plus transitive closure and certifies metric properties.
- **`type FloydWarshallSpec`** — FloydWarshallSpec configures an all-pairs tropical transitive closure run.
  - `func PresetFloydWarshallSpec(preset, closureName string) FloydWarshallSpec` — PresetFloydWarshallSpec returns one of three canonical inter-region tropical closure presets.

## Isolated Verification

```sh
cd primitives/floydwarshall && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
