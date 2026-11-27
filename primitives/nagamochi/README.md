# `primitives/nagamochi` (`v0.1.0`)

Package nagamochi implements Nagamochi & Ibaraki (Algorithmica, 1992) linear-time Maximum
Adjacency (MA) sparse k-edge-connectivity forest certificates (G_k = F_1 U ... U F_k with
<= k(|V|-1) edges) and Stoer-Wagner/Nagamochi-Ibaraki flowless global minimum-cut verification.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/nagamochi` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/nagamochi"
)

func main() {
	spec := nagamochi.PresetNagamochiSpec("", "standalone-showcase")
	report, err := nagamochi.CertifyNagamochi(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type EdgeLink`** — EdgeLink defines an undirected capacity-bearing link in a network mesh.
- **`type ForestSummary`** — ForestSummary summarizes one Nagamochi-Ibaraki spanning forest F_i in the sparse certificate.
- **`type NagamochiReport`** — NagamochiReport captures the certified Nagamochi-Ibaraki sparse k-connectivity & min-cut proof.
  - `func CertifyNagamochi(spec NagamochiSpec) (*NagamochiReport, error)` — CertifyNagamochi builds the Nagamochi-Ibaraki k-forest sparsifier G_k, computes the exact MA global minimum cut, and cross-checks both against an Edmonds-Karp max-flow/min-cut oracle.
- **`type NagamochiSpec`** — NagamochiSpec configures a Nagamochi-Ibaraki k-edge-connectivity & sparse forest audit.
  - `func PresetNagamochiSpec(preset, topologyName string) NagamochiSpec` — PresetNagamochiSpec returns deterministic clean, diameter-graze warn, or min-cut deficit Nagamochi presets.
- **`type PairCutAudit`** — PairCutAudit records verified s-t min-cut preservation between G and its k-forest sparsifier G_k.

## Exported Functions

- `func DecomposeKForests(n int, edges []EdgeLink, k int) ([]ForestSummary, []EdgeLink, int, bool)` — DecomposeKForests runs a single O(|V| + |E|) Maximum Adjacency sweep over unit multi-edges, assigning each edge e=(x,y) to forest F_{r(y)} and returning G_k = U_{i=1..k} F_i.
- `func GlobalMinCutMA(n int, edges []EdgeLink) (int, []int)` — GlobalMinCutMA computes the exact global minimum cut weight and one side of the cut partition using deterministic Nagamochi-Ibaraki / Stoer-Wagner Maximum Adjacency (MA) contractions.

## Isolated Verification

```sh
cd primitives/nagamochi && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
