# `primitives/kingrao` (`v0.1.0`)

Package kingrao implements a Deterministic Designated-Edge Game-Strategy
Blocking-Flow and Max-Flow / Min-Cut Certifier (542nd standalone RawGo
primitive, zero external/sibling dependencies), grounded in V. King, S. Rao &
R. Tarjan (Journal of Algorithms 17(3):447-474, 1994 — "A Faster
Deterministic Maximum Flow Algorithm").

In each layered residual DAG L_k, every active vertex maintains an ordered
candidate table of admissible outgoing arcs (d(v) = d(u) + 1) and designates
a single active outgoing edge e*(u), forming a dynamic designated-edge forest.
Saturations and dead-end adversary updates advance designated pointers
deterministically without revisiting retired admissible arcs, certified
against an independent Edmonds-Karp shortest-augmenting-path oracle.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/kingrao` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/kingrao"
)

func main() {
	spec := kingrao.PresetKingRaoSpec("", "standalone-showcase")
	report, err := kingrao.CertifyKingRao(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CrossingArc`** — CrossingArc describes a saturated s-t min-cut crossing arc.
- **`type DirectedArc`** — DirectedArc defines a directed capacitated link in Gbps.
- **`type KingRaoReport`** — KingRaoReport is the immutable mathematical certificate returned by CertifyKingRao.
  - `func CertifyKingRao(spec KingRaoSpec) (*KingRaoReport, error)` — CertifyKingRao executes King-Rao-Tarjan designated-edge game blocking-flow phases and cross-checks exact max-flow == min-cut and flow conservation against Edmonds-Karp.
- **`type KingRaoSpec`** — KingRaoSpec configures a King-Rao-Tarjan (1994) max-flow / min-cut certification run.
  - `func PresetKingRaoSpec(preset, topologyName string) KingRaoSpec` — PresetKingRaoSpec returns deterministic East-West / Spine-Leaf network topologies.

## Isolated Verification

```sh
cd primitives/kingrao && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
