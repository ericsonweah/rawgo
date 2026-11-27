# `primitives/dialshortest` (`v0.1.0`)

Package dialshortest implements Robert B. Dial's (1969, CACM Algorithm 360)
O(V + E + d_max) circular (C + 1)-modulo-bucket shortest-path router for
integer-quantized 100us peering ticks without priority-queue log factors.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/dialshortest` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/dialshortest"
)

func main() {
	spec := dialshortest.PresetDialShortestSpec("", "standalone-showcase")
	report, err := dialshortest.CertifyDialShortest(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type DialRouteItem`** — DialRouteItem summarizes one POP's exact shortest route computed via Dial's circular buckets.
- **`type DialShortestReport`** — DialShortestReport summarizes a Dial O(V + E + C) modulo-bucket peering proof.
  - `func CertifyDialShortest(spec DialShortestSpec) (*DialShortestReport, error)` — CertifyDialShortest executes Dial's circular (C+1)-modulo-bucket shortest-path algorithm and cross-checks Dijkstra.
- **`type DialShortestSpec`** — DialShortestSpec configures a Dial modulo-bucket peering shortest-path certification.
  - `func PresetDialShortestSpec(preset, fabricName string) DialShortestSpec` — PresetDialShortestSpec returns one of three deterministic 8-POP quantized-tick peering fabrics.
- **`type TickArc`** — TickArc defines a directed inter-POP peering link with non-negative integer 100us ticks.

## Isolated Verification

```sh
cd primitives/dialshortest && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
