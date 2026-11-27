# `primitives/aatree` (`v0.1.0`)

Package aatree implements Arne Andersson's (WADS 1993) level-balanced AA Tree
using skew (right rotation on left horizontal link) and split (left rotation +
level promotion on consecutive right horizontal links) with zero external dependencies.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/aatree` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/aatree"
)

func main() {
	spec := aatree.PresetAATreeSpec("", "standalone-showcase")
	report, err := aatree.CertifyAATree(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type AANodeSummary`** — AANodeSummary captures near-root AA node level, horizontal-link state, and subtree metrics.
- **`type AARouteItem`** — AARouteItem defines one route key inserted into the Arne Andersson AA Tree.
- **`type AATreeReport`** — AATreeReport certifies all Arne Andersson level-balance invariants and rebalance budget.
  - `func CertifyAATree(spec AATreeSpec) (*AATreeReport, error)` — CertifyAATree builds the AA Tree and verifies all Arne Andersson level-balance invariants.
- **`type AATreeSpec`** — AATreeSpec configures an AA Tree level-balance and skew/split certification run.
  - `func PresetAATreeSpec(preset, tableName string) AATreeSpec` — PresetAATreeSpec returns deterministic Arne Andersson AA Tree routing scenarios.
- **`type Tree`** — Tree implements Arne Andersson's AA Tree with sentinel nilNode at level 0.
  - `func NewTree() *Tree` — NewTree returns an empty AA Tree with sentinel level-0 nilNode.
  - `func (t *Tree) Insert(key int, label string, weight int)` — Insert inserts or updates (key, label, weight) maintaining AA level invariants.
  - `func (t *Tree) Search(key int) (string, bool, int)` — Search looks up key and returns (label, found, comparisons).

## Isolated Verification

```sh
cd primitives/aatree && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
