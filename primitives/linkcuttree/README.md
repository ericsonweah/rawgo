# `primitives/linkcuttree` (`v0.1.0`)

Package linkcuttree implements Sleator & Tarjan's (JCSS 1983) Dynamic Link-Cut Trees
(477th RawGo Primitive) with preferred-path auxiliary Splay trees, Evert lazy reversal,
and dynamic Link/Cut/PathQuery routing verification in 100% Go standard library.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/linkcuttree` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/linkcuttree"
)

func main() {
	spec := linkcuttree.PresetLinkCutSpec("", "standalone-showcase")
	report, err := linkcuttree.CertifyLinkCutTree(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type Forest`** — Forest implements Sleator-Tarjan Link-Cut Trees over vertices 0..n-1.
  - `func NewForest(weights []int) *Forest` — NewForest creates an n-vertex Link-Cut forest with initial per-vertex weights.
  - `func (f *Forest) Connected(u, v int) bool` — Connected reports whether u and v lie in the same tree of the dynamic forest.
  - `func (f *Forest) Cut(u, v int) bool` — Cut removes undirected edge (u, v) if directly present.
  - `func (f *Forest) Link(u, v int) bool` — Link adds undirected edge (u, v) if u and v are currently disconnected.
  - `func (f *Forest) QueryPath(u, v int) (bool, int, int)` — QueryPath returns (connected, pathSum, pathMax) along the unique tree path u..v.
  - `func (f *Forest) SetWeight(u, w int)` — SetWeight updates vertex u's weight in O(log N) amortized time.
- **`type LinkCutOp`** — LinkCutOp defines one dynamic Link, Cut, UpdateWeight, or PathQuery operation.
- **`type LinkCutPathAudit`** — LinkCutPathAudit captures one dynamic path query cross-checked against BFS tree-path oracle.
- **`type LinkCutReport`** — LinkCutReport certifies Sleator-Tarjan Link/Cut/Evert correctness, forest acyclicity, and splay rotation budget.
  - `func CertifyLinkCutTree(spec LinkCutSpec) (*LinkCutReport, error)` — CertifyLinkCutTree executes dynamic Link/Cut/Evert/Query operations and cross-certifies against a BFS forest oracle.
- **`type LinkCutSpec`** — LinkCutSpec configures a Sleator-Tarjan Dynamic Link-Cut Forest certification run.
  - `func PresetLinkCutSpec(preset, forestName string) LinkCutSpec` — PresetLinkCutSpec returns deterministic Sleator-Tarjan Dynamic Link-Cut scenarios.

## Isolated Verification

```sh
cd primitives/linkcuttree && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
