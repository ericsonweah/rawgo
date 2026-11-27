# `primitives/karzanovflow` (`v0.1.0`)

Package karzanovflow implements A. V. Karzanov's O(|V|^3) Layered
Wave-Preflow Push-and-Balance Blocking-Flow & Min-Cut Certifier (554th
standalone RawGo primitive, zero external/sibling dependencies), grounded in
A. V. Karzanov (Soviet Math. Dokl. 15:434-437, 1974 — "Determining the
Maximal Flow in a Network by the Method of Preflows").

In each Dinic shortest-path level-DAG phase, Karzanov's wave method alternates:
  1. A topological Forward Push Wave (lv = 1 .. d(t)-1) pushing excess along
     admissible arcs to unblocked vertices, recording incoming pushes on per-
     vertex LIFO stacks and freezing any vertex that still holds excess after
     scanning its outgoing arcs.
  2. A reverse topological Balance Wave (lv = d(t)-1 .. 1) returning trapped
     excess from newly/already blocked vertices along their LIFO incoming
     history stacks until every vertex outside {s, t} returns to zero excess.
Each vertex freezes at most once per phase, yielding a blocking flow in
O(V^2) pushes per phase and O(V^3) total time.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/karzanovflow` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/karzanovflow"
)

func main() {
	spec := karzanovflow.PresetKarzanovFlowSpec("", "standalone-showcase")
	report, err := karzanovflow.CertifyKarzanovFlow(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CrossingArc`** — CrossingArc describes a saturated crossing arc in the certified minimum cut.
- **`type DirectedArc`** — DirectedArc defines a directed capacitated network link in Gbps.
- **`type KarzanovFlowReport`** — KarzanovFlowReport is the immutable SHA-256 certificate returned by CertifyKarzanovFlow.
  - `func CertifyKarzanovFlow(spec KarzanovFlowSpec) (*KarzanovFlowReport, error)` — CertifyKarzanovFlow executes Karzanov's (1974) O(V^3) wave-preflow blocking-flow & min-cut certifier.
- **`type KarzanovFlowSpec`** — KarzanovFlowSpec configures a Karzanov (1974) wave-preflow network certification run.
  - `func PresetKarzanovFlowSpec(preset, topologyName string) KarzanovFlowSpec` — PresetKarzanovFlowSpec returns deterministic spine-leaf / core-edge topologies for Karzanov (554th).

## Isolated Verification

```sh
cd primitives/karzanovflow && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
