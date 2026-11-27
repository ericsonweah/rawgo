# `primitives/ahujaorlinflow` (`v0.1.0`)

Package ahujaorlinflow implements Ahuja & Orlin's O(|V||E| + |V|^2 log U)
Excess-Scaling Preflow-Push & Minimum-Cut Certifier (562nd standalone RawGo
primitive, zero external/sibling dependencies), grounded in R. K. Ahuja &
J. B. Orlin (Mathematical Programming 43:357-375, 1989 — "A Fast and Simple
Algorithm for the Maximum Flow Problem").

Scales excess threshold Delta = 2^floor(log2(U_0)) down to 1; in each scaling
phase, selects an active vertex u != s, t with e(u) >= Delta of MINIMUM
distance label d(u) and pushes delta = min(e(u), r_uw, Delta) (for w != s, t)
along admissible arcs d(u) = d(w) + 1. Because d(w) < d(u), w satisfies
e(w) < Delta before the push and e(w) < 2*Delta afterward, guaranteeing every
non-saturating push moves >= Delta units of flow and bounding total
non-saturating pushes across all O(log U) phases by O(|V|^2 log U).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/ahujaorlinflow` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/ahujaorlinflow"
)

func main() {
	spec := ahujaorlinflow.PresetAhujaOrlinFlowSpec("", "standalone-showcase")
	report, err := ahujaorlinflow.CertifyAhujaOrlinFlow(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type AhujaOrlinFlowReport`** — AhujaOrlinFlowReport is the immutable SHA-256 certificate returned by CertifyAhujaOrlinFlow.
  - `func CertifyAhujaOrlinFlow(spec AhujaOrlinFlowSpec) (*AhujaOrlinFlowReport, error)` — CertifyAhujaOrlinFlow executes Ahuja & Orlin's excess-scaling algorithm on spec and produces a deterministic SHA-256 min-cut proof report.
- **`type AhujaOrlinFlowSpec`** — AhujaOrlinFlowSpec configures an Ahuja-Orlin (1989) excess-scaling max-flow run.
  - `func PresetAhujaOrlinFlowSpec(preset, topologyName string) AhujaOrlinFlowSpec` — PresetAhujaOrlinFlowSpec returns canonical fabric presets for ahujaorlinflow (562nd).
- **`type CrossingArc`** — CrossingArc describes a saturated crossing arc in the certified minimum cut.
- **`type DirectedArc`** — DirectedArc defines a directed capacitated network link in Gbps.
- **`type FlowCertificate`** — FlowCertificate captures low-level Graph.MaxFlow excess-scaling invariants.
- **`type Graph`** — Graph is a standalone directed capacitated graph for Ahuja-Orlin excess scaling.
  - `func NewGraph(n int) *Graph` — NewGraph allocates a graph on n >= 2 vertices.
  - `func (g *Graph) AddEdge(u, v int, cap int64) error` — AddEdge adds a directed arc u -> v with non-negative capacity cap.
  - `func (g *Graph) MaxFlow(s, t int) (*FlowCertificate, error)` — MaxFlow runs Ahuja & Orlin's O(|V||E| + |V|^2 log U) excess-scaling preflow-push algorithm from source s to sink t and cross-verifies against Edmonds-Karp.

## Isolated Verification

```sh
cd primitives/ahujaorlinflow && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
