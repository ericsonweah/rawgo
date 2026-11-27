# `primitives/orlinmaxflow` (`v0.1.0`)

Package orlinmaxflow implements the 538th standalone RawGo primitive:
J. B. Orlin (Proceedings of the 45th Annual ACM Symposium on Theory of
Computing — STOC 2013, pp. 765-774, "Max Flows in O(nm) Time, or Better")
capacity-scaling abundant-arc supernode contraction and compact-network
maximum-flow / minimum s-t cut certifier with exact tree-flow lifting and
independent Edmonds-Karp oracle cross-verification.

Zero third-party dependencies. Zero sibling RawGo primitive imports.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/orlinmaxflow` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/orlinmaxflow"
)

func main() {
	spec := orlinmaxflow.PresetOrlinMaxFlowSpec("", "standalone-showcase")
	report, err := orlinmaxflow.CertifyOrlinMaxFlow(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CrossingArcAudit`** — CrossingArcAudit records a saturated forward arc crossing the certified minimum s-t cut (S, T).
- **`type DirectedArc`** — DirectedArc defines a capacitated directed trunk link u -> v in Gbps.
- **`type OrlinMaxFlowReport`** — OrlinMaxFlowReport is the auditable mathematical proof artifact for the 538th primitive.
  - `func CertifyOrlinMaxFlow(spec OrlinMaxFlowSpec) (*OrlinMaxFlowReport, error)` — CertifyOrlinMaxFlow executes Orlin (2013) compact-network max-flow / min-cut certification.
- **`type OrlinMaxFlowSpec`** — OrlinMaxFlowSpec configures an Orlin (2013) compact-network max-flow / min-cut run.
  - `func PresetOrlinMaxFlowSpec(preset, topologyName string) OrlinMaxFlowSpec` — PresetOrlinMaxFlowSpec returns deterministic compact-network topologies ("compact_abundant_fabric", "warn_compact_edge_margin", "choke_compact_fabric_cut").

## Exported Functions

- `func SolveEdmondsKarpOracle(n, src, sink int, edges [][3]int64) int64` — SolveEdmondsKarpOracle computes exact max-flow via shortest-augmenting-path BFS.
- `func SolveOrlinCompactScaling(
	n, src, sink int,
	edges [][3]int64,
) (
	maxFlow, minCut int64,
	sideS []bool,
	crossing [][3]int64,
	scalingLevels, abundantDetected, contractions, compactAugs int,
	conservationOK bool,
)` — SolveOrlinCompactScaling executes Orlin (2013) Delta-scaling with bidirectional abundant-arc supernode contraction (arcs where BOTH u->v and v->u have residual capacity >= 2*n*Delta can be contracted into an undirected supernode spanning tree, augmented on the contracted compact network, and lifted back along the spanning tree without violating capacity!).

## Isolated Verification

```sh
cd primitives/orlinmaxflow && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
