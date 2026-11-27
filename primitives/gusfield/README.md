# `primitives/gusfield` (`v0.1.0`)

Package gusfield implements Dan Gusfield's (1990) contraction-free algorithm
("Very Simple Methods for All Pairs Network Flow Analysis", SIAM Journal on
Computing 19(1):142-153) for constructing an exact Gomory-Hu all-pairs minimum
s-t cut tree in n - 1 max-flow calls on the original unmodified graph,
cross-certified against all C(n,2) independent Edmonds-Karp s-t max-flows.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/gusfield` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/gusfield"
)

func main() {
	spec := gusfield.PresetGusfieldSpec("", "standalone-showcase")
	report, err := gusfield.CertifyGusfield(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type GusfieldEdge`** — GusfieldEdge defines an undirected weighted peering link.
- **`type GusfieldReport`** — GusfieldReport summarizes Gusfield (1990) contraction-free all-pairs min-cut tree certification.
  - `func CertifyGusfield(spec GusfieldSpec) (*GusfieldReport, error)` — CertifyGusfield constructs the n-1 edge Gusfield all-pairs minimum s-t cut tree and verifies both all-pairs flow equivalence and cut equivalence across all C(n,2) pairs.
- **`type GusfieldSpec`** — GusfieldSpec configures a Gusfield (1990) n-1 max-flow all-pairs cut-tree certification run.
  - `func PresetGusfieldSpec(preset, topologyName string) GusfieldSpec` — PresetGusfieldSpec returns deterministic mesh presets for Gusfield (1990) all-pairs cut-tree certification.
- **`type GusfieldTreeEdgeAudit`** — GusfieldTreeEdgeAudit records one edge of the constructed n-1 edge Gusfield cut-tree.

## Exported Functions

- `func BuildGusfieldCutTree(n int, capMat []int) ([]int, []int)` — BuildGusfieldCutTree runs Gusfield's (1990) Algorithm GUSFIELD in exactly n - 1 max-flow calls without any vertex contractions, returning parent[1..n-1] and treeEdgeWeight[1..n-1].

## Isolated Verification

```sh
cd primitives/gusfield && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
