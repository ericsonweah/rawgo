# `primitives/redblack` (`v0.1.0`)

Package redblack implements a Guibas-Sedgewick / CLRS Red-Black Balanced Binary
Search Tree with strict 5-axiom invariant verification (root-black, red-parent
exclusion, uniform black-height across all root-to-NIL paths, and h <= 2*floor(log2(n+1))).
Zero third-party dependencies; zero sibling RawGo imports.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/redblack` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/redblack"
)

func main() {
	spec := redblack.PresetRedBlackSpec("", "standalone-showcase")
	report, err := redblack.CertifyRedBlack(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type Color`** — Color represents a Red-Black node 2-coloring.
- **`type RBNodeSummary`** — RBNodeSummary captures near-root Red-Black node structural telemetry.
- **`type RedBlackReport`** — RedBlackReport summarizes a certified Red-Black tree invariant & performance proof.
  - `func CertifyRedBlack(spec RedBlackSpec) (*RedBlackReport, error)` — CertifyRedBlack builds a Red-Black tree from spec and verifies all 5 CLRS invariants.
- **`type RedBlackSpec`** — RedBlackSpec configures a Red-Black balanced routing table certification run.
  - `func PresetRedBlackSpec(preset, tableName string) RedBlackSpec` — PresetRedBlackSpec returns one of three deterministic Red-Black routing table scenarios.
- **`type RouteEntry`** — RouteEntry defines an edge routing entry inserted into the Red-Black tree.
- **`type Tree`** — Tree is a CLRS sentinel-NIL Red-Black Binary Search Tree.
  - `func NewTree() *Tree` — NewTree initializes an empty Red-Black tree with a canonical black NIL sentinel.
  - `func (t *Tree) Insert(key int, label string)` — Insert inserts or updates key->label while maintaining all 5 CLRS Red-Black axioms.
  - `func (t *Tree) Search(key int) (string, bool, int)` — Search looks up key and returns (label, found, comparisons).

## Isolated Verification

```sh
cd primitives/redblack && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
