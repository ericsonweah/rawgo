# `primitives/wbtree` (`v0.1.0`)

Package wbtree implements Nievergelt-Reingold / Adams / Hirai-Yamamoto (JFP 2011)
Weight-Balanced Trees (Delta=3, Gamma=2) with exact O(log N) Rank/Select order
statistics and formal Coq-proven weight-ratio preservation in 100% Go stdlib.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/wbtree` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/wbtree"
)

func main() {
	spec := wbtree.PresetWBTreeSpec("", "standalone-showcase")
	report, err := wbtree.CertifyWBTree(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type Tree`** — Tree implements the (Delta=3, Gamma=2) Weight-Balanced Order-Statistic Tree.
  - `func (t *Tree) Insert(key int, label string, weight int)` — Insert inserts or updates (key, label, weight) maintaining (Delta=3, Gamma=2) weight balance.
  - `func (t *Tree) Rank(key int) (int, bool)` — Rank returns the number of keys strictly less than key and whether key is present in O(log N).
  - `func (t *Tree) Select(k int) (int, string, bool)` — Select returns the 0-indexed k-th smallest key and label in O(log N).
- **`type WBNodeSummary`** — WBNodeSummary captures near-root subtree weights and Rank/Select order-statistic indices.
- **`type WBRouteItem`** — WBRouteItem defines one weighted route entry inserted into the Weight-Balanced Tree.
- **`type WBTreeReport`** — WBTreeReport certifies (Delta=3, Gamma=2) weight invariants, Rank/Select bijection, and rotation budget.
  - `func CertifyWBTree(spec WBTreeSpec) (*WBTreeReport, error)` — CertifyWBTree builds the Weight-Balanced Tree and certifies (Delta=3, Gamma=2) and Rank/Select bijection.
- **`type WBTreeSpec`** — WBTreeSpec configures a (Delta=3, Gamma=2) Weight-Balanced Tree certification run.
  - `func PresetWBTreeSpec(preset, tableName string) WBTreeSpec` — PresetWBTreeSpec returns deterministic (Delta=3, Gamma=2) Weight-Balanced Tree scenarios.

## Isolated Verification

```sh
cd primitives/wbtree && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
