# `primitives/scapegoattree` (`v0.1.0`)

Package scapegoattree implements Galperin & Rivest's (SODA 1993) alpha-weight-balanced
Scapegoat Tree using zero per-node balance metadata (no color, height, or level fields)
and O(log N) amortized partial subtree flattening/rebuilding via 100% Go stdlib.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/scapegoattree` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/scapegoattree"
)

func main() {
	spec := scapegoattree.PresetScapegoatSpec("", "standalone-showcase")
	report, err := scapegoattree.CertifyScapegoatTree(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ScapegoatNodeSummary`** — ScapegoatNodeSummary captures near-root subtree balance ratios without storing metadata in nodes.
- **`type ScapegoatReport`** — ScapegoatReport certifies Galperin-Rivest alpha-height bounds, zero per-node metadata, and rebuild budget.
  - `func CertifyScapegoatTree(spec ScapegoatSpec) (*ScapegoatReport, error)` — CertifyScapegoatTree builds the Scapegoat Tree and verifies Galperin-Rivest height and balance invariants.
- **`type ScapegoatRouteItem`** — ScapegoatRouteItem defines one route entry inserted into the Scapegoat Tree.
- **`type ScapegoatSpec`** — ScapegoatSpec configures an alpha-weight-balanced Scapegoat Tree certification run.
  - `func PresetScapegoatSpec(preset, tableName string) ScapegoatSpec` — PresetScapegoatSpec returns deterministic Galperin-Rivest Scapegoat Tree routing scenarios.
- **`type Tree`** — Tree implements Galperin & Rivest's alpha-weight-balanced Scapegoat Tree.
  - `func NewTree(alpha float64) *Tree` — NewTree constructs an empty Scapegoat Tree with alpha clamped to [0.55, 0.85].
  - `func (t *Tree) Insert(key int, label string, weight int)` — Insert inserts or updates (key, label, weight) and triggers a Scapegoat partial rebuild whenever insertion depth exceeds floor(log_{1/alpha}(size)) + 1.
  - `func (t *Tree) Search(key int) (string, bool, int)` — Search looks up key and returns (label, found, comparisons).

## Isolated Verification

```sh
cd primitives/scapegoattree && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
