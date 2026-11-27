# `primitives/dijkstra` (`v0.1.0`)

Package dijkstra implements single-source non-negative shortest-path
arborescence synthesis via a Fredman-Sedgewick-Sleator-Tarjan Pairing Heap
(O(1) FindMin/Meld/DecreaseKey amortized, O(log V) DeleteMin via two-pass
pairing), LP dual node-potential feasibility pi(v) - pi(u) <= w(u, v),
tree-edge complementary slackness, and out-eccentricity SLA certification
using only the Go standard library.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/dijkstra` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/dijkstra"
)

func main() {
	spec := dijkstra.PresetDijkstraSpec("", "standalone-showcase")
	report, err := dijkstra.CertifyDijkstraArborescence(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type DijkstraDirectedEdge`** — DijkstraDirectedEdge models a directed inter-region link (u -> v) with latency w(u, v).
- **`type DijkstraNodePotentialItem`** — DijkstraNodePotentialItem summarizes one vertex's settled distance, LP dual potential, and parent hop.
- **`type DijkstraReport`** — DijkstraReport holds the Pairing-Heap arborescence, LP dual ball-packing certificate, and SLA verdict.
  - `func CertifyDijkstraArborescence(spec DijkstraSpec) (*DijkstraReport, error)` — CertifyDijkstraArborescence computes the single-source shortest-path tree and LP dual certificate.
- **`type DijkstraSpec`** — DijkstraSpec configures a Pairing-Heap Dijkstra shortest-path arborescence & LP dual audit.
  - `func PresetDijkstraSpec(preset, treeName string) DijkstraSpec` — PresetDijkstraSpec returns one of three canonical multi-region Dijkstra arborescence presets.

## Isolated Verification

```sh
cd primitives/dijkstra && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
