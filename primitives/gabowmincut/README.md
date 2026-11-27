# `primitives/gabowmincut` (`v0.1.0`)

Package gabowmincut implements Harold N. Gabow's (1991/1995, STOC '91 pp. 112-122 /
JCSS 50(2):259-273) matroid-intersection complete k-intersection / arborescence-packing
global edge-connectivity certifier as RawGo's 522nd standalone zero-dependency primitive.

By Gabow's Theorem 2.1, orienting each undirected edge {u,v} (scaled by capacity quantum g = gcd)
into symmetric directed arcs (u,v) and (v,u) reduces global undirected edge-connectivity lambda(G)
at a single root r = 0 to packing maximum complete k-intersections B in M^k intersect P_r^k, where:
  - M^k is the k-fold matroid union of the graphic forest matroid M(G) (Edmonds 1965 forest-swap clump), and
  - P_r^k is the in-degree partition matroid (indeg_B(r) = 0 and indeg_B(v) <= k for all v != r).
Every complete k-intersection B of size k*(|V|-1) satisfies delta_B^-(S) >= k for all non-empty S subseteq V\{r},
certifying lambda(G) >= k*g; halting at k = lambda_unit + 1 extracts an exact minimum cut partition (SideA, SideB).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/gabowmincut` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/gabowmincut"
)

func main() {
	spec := gabowmincut.PresetGabowMinCutSpec("", "standalone-showcase")
	report, err := gabowmincut.CertifyGabowMinCut(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CutEdgeItem`** — CutEdgeItem describes an undirected link crossing the certified minimum cut.
- **`type GabowMinCutReport`** — GabowMinCutReport summarizes a Gabow (1991) matroid-intersection connectivity proof.
  - `func CertifyGabowMinCut(spec GabowMinCutSpec) (*GabowMinCutReport, error)` — CertifyGabowMinCut runs Gabow's (1991) round-robin complete k-intersection packing and cross-checks cut duality.
- **`type GabowMinCutSpec`** — GabowMinCutSpec configures a Gabow (1991) matroid-intersection edge-connectivity run.
  - `func PresetGabowMinCutSpec(preset, topologyName string) GabowMinCutSpec` — PresetGabowMinCutSpec returns deterministic backbone topologies for Gabow (1991) certification.
- **`type LinkSpec`** — LinkSpec defines an undirected capacitated network link in Gbps.
- **`type RoundRobinPhaseItem`** — RoundRobinPhaseItem records each complete k-intersection packing round k = 1..lambda_unit.

## Exported Functions

- `func GlobalEdmondsKarpMinCut(capMat [][]int) (int, []bool)` — GlobalEdmondsKarpMinCut computes exact global undirected edge-connectivity from root 0 to all v in 1..n-1.

## Isolated Verification

```sh
cd primitives/gabowmincut && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
