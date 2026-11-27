# `primitives/boruvka` (`v0.1.0`)

Package boruvka implements Boruvka-Sollin O(E log V) parallel component-hook
minimum-spanning broadcast forest synthesis, fundamental red-blue cut
optimality verification, cycle-property duality checking, and N-1 bridge
reconnection slack analysis using only the Go standard library.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/boruvka` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/boruvka"
)

func main() {
	spec := boruvka.PresetBoruvkaSpec("", "standalone-showcase")
	report, err := boruvka.SynthesizeBoruvkaForest(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type BoruvkaReport`** — BoruvkaReport holds the certified Boruvka MST forest and red-blue cut-optimality proofs.
  - `func SynthesizeBoruvkaForest(spec BoruvkaSpec) (*BoruvkaReport, error)` — SynthesizeBoruvkaForest runs parallel Boruvka-Sollin rounds and certifies cut & cycle optimality.
- **`type BoruvkaSpec`** — BoruvkaSpec configures a Boruvka-Sollin parallel MST broadcast forest synthesis.
  - `func PresetBoruvkaSpec(preset, forestName string) BoruvkaSpec` — PresetBoruvkaSpec returns one of three canonical bare-metal broadcast fabric presets.
- **`type BoruvkaTreeEdgeItem`** — BoruvkaTreeEdgeItem describes one selected MST edge, its hook round, and its N-1 cut replacement margin.
- **`type UndirectedFabricLink`** — UndirectedFabricLink models a candidate bare-metal PXE/RDMA control link.

## Isolated Verification

```sh
cd primitives/boruvka && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
