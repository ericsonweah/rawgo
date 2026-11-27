# `primitives/prim` (`v0.1.0`)

Package prim implements Prim-Jarnik priority-cut minimum spanning broadcast
tree synthesis via an indexed binary min-heap with O(log V) DecreaseKey,
certifying fundamental cut optimality across every tree edge and the
all-pairs minimax bottleneck path theorem B_T(u, v) = B*(u, v) using only
the Go standard library.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/prim` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/prim"
)

func main() {
	spec := prim.PresetPrimSpec("", "standalone-showcase")
	report, err := prim.SynthesizePrimBroadcastTree(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type PrimLinkCandidate`** — PrimLinkCandidate models an undirected bare-metal RDMA/NVMe fabric link.
- **`type PrimReport`** — PrimReport holds the synthesized rooted broadcast MST, cut/bottleneck proofs, and SLA verdict.
  - `func SynthesizePrimBroadcastTree(spec PrimSpec) (*PrimReport, error)` — SynthesizePrimBroadcastTree executes rooted Prim-Jarnik priority-cut MST synthesis and audits cut/minimax theorems.
- **`type PrimSpec`** — PrimSpec configures a rooted Prim-Jarnik priority-cut broadcast tree synthesis run.
  - `func PresetPrimSpec(preset, treeName string) PrimSpec` — PresetPrimSpec returns one of three canonical Prim-Jarnik broadcast tree presets.
- **`type PrimTreeEdgeItem`** — PrimTreeEdgeItem summarizes one edge grown by Prim's priority-cut frontier.

## Isolated Verification

```sh
cd primitives/prim && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
