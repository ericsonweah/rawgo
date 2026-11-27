# `primitives/avltree` (`v0.1.0`)

Package avltree implements Adelson-Velsky & Landis's (1962, Doklady Akademii
Nauk SSSR 146:263-266) strict height-balanced binary search tree enforcing
|bf(v)| <= 1 via LL, RR, LR, and RL rotations with worst-case 1.44*log2(N+2)
height certification for inter-POP routing tables.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/avltree` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/avltree"
)

func main() {
	spec := avltree.PresetAVLTreeSpec("", "standalone-showcase")
	report, err := avltree.CertifyAVLTree(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type AVLNodeSummary`** — AVLNodeSummary summarizes a root/near-root node in the balanced AVL tree.
- **`type AVLRouteEntry`** — AVLRouteEntry defines one route key inserted into the AVL routing tree.
- **`type AVLTreeReport`** — AVLTreeReport summarizes an AVL strict height-balance & rotation-budget proof.
  - `func CertifyAVLTree(spec AVLTreeSpec) (*AVLTreeReport, error)` — CertifyAVLTree builds an AVL tree and certifies |bf| <= 1, Fibonacci height ceiling, and rotation budget.
- **`type AVLTreeSpec`** — AVLTreeSpec configures an Adelson-Velsky & Landis height-balanced tree run.
  - `func PresetAVLTreeSpec(preset, tableName string) AVLTreeSpec` — PresetAVLTreeSpec returns one of three deterministic AVL routing insertion schedules.

## Isolated Verification

```sh
cd primitives/avltree && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
