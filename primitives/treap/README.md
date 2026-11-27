# `primitives/treap` (`v0.1.0`)

Package treap implements Seidel & Aragon's (1996, Algorithmica 16(4-5):464-497)
Randomized Search Tree (Treap) using functional split/merge primitives and
unique Cartesian heap-BST canonicality verification for inter-POP flow tables.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/treap` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/treap"
)

func main() {
	spec := treap.PresetTreapSpec("", "standalone-showcase")
	report, err := treap.CertifyTreap(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type TreapFlowEntry`** — TreapFlowEntry defines one flow key and optional explicit 64-bit heap priority.
- **`type TreapNodeSnapshot`** — TreapNodeSnapshot summarizes a shallow high-priority Cartesian root/near-root flow.
- **`type TreapReport`** — TreapReport summarizes a Seidel-Aragon Treap heap-BST & canonicality proof.
  - `func CertifyTreap(spec TreapSpec) (*TreapReport, error)` — CertifyTreap builds the Seidel-Aragon Treap via split/merge and certifies heap-BST & order-canonical invariants.
- **`type TreapSpec`** — TreapSpec configures a Seidel-Aragon Treap split/merge certification run.
  - `func PresetTreapSpec(preset, tableName string) TreapSpec` — PresetTreapSpec returns one of three deterministic Seidel-Aragon Treap flow tables.

## Isolated Verification

```sh
cd primitives/treap && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
