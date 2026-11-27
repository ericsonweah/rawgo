# `primitives/kruskal` (`v0.1.0`)

Package kruskal implements Kruskal's O(E log E) graphic-matroid greedy
minimum-weight spanning basis synthesis via path-compressed Union-Find,
verifying the strong matroid basis exchange axiom across every fundamental
circuit and computing Betti-1 cycle-space rank beta_1 = E - V + C using only stdlib.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/kruskal` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/kruskal"
)

func main() {
	spec := kruskal.PresetKruskalSpec("", "standalone-showcase")
	report, err := kruskal.CertifyKruskalMatroid(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type KruskalBasisEdgeItem`** — KruskalBasisEdgeItem summarizes one edge in the greedy graphic-matroid basis B.
- **`type KruskalReport`** — KruskalReport holds the certified graphic-matroid basis, exchange-axiom proof, and Betti-1 rank.
  - `func CertifyKruskalMatroid(spec KruskalSpec) (*KruskalReport, error)` — CertifyKruskalMatroid synthesizes the minimum-weight graphic-matroid basis and audits exchange/Betti-1 invariants.
- **`type KruskalSpec`** — KruskalSpec configures a Kruskal graphic-matroid basis & cycle-space audit.
  - `func PresetKruskalSpec(preset, matroidName string) KruskalSpec` — PresetKruskalSpec returns one of three canonical storage-quorum graphic-matroid presets.
- **`type ReplicationLink`** — ReplicationLink models an undirected bare-metal storage/quorum replication link.

## Isolated Verification

```sh
cd primitives/kruskal && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
