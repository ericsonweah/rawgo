# `primitives/edmondsbranching` (`v0.1.0`)

Package edmondsbranching implements the Chu-Liu (1965) / Edmonds (1967)
recursive cycle-contraction and entry-arc expansion algorithm for Directed
Minimum Spanning Arborescences (Optimum Branchings) rooted at a control-plane
leader across asymmetric bare-metal host meshes.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/edmondsbranching` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/edmondsbranching"
)

func main() {
	spec := edmondsbranching.PresetEdmondsBranchingSpec("", "standalone-showcase")
	report, err := edmondsbranching.CertifyEdmondsBranching(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ArborescenceHostItem`** — ArborescenceHostItem captures one host's unique parent arc, root hop depth, and cost share.
- **`type DirectedHostArc`** — DirectedHostArc represents an asymmetric directed broadcast link U -> V with latency/cost CostMS.
- **`type EdmondsBranchingReport`** — EdmondsBranchingReport contains the machine-checkable Chu-Liu / Edmonds arborescence certificate.
  - `func CertifyEdmondsBranching(spec EdmondsBranchingSpec) (*EdmondsBranchingReport, error)` — CertifyEdmondsBranching executes Chu-Liu / Edmonds directed cycle-contraction and certifies minimum-cost directed broadcast arborescence optimality.
- **`type EdmondsBranchingSpec`** — EdmondsBranchingSpec defines a rooted asymmetric host digraph and arborescence cost cap.
  - `func PresetEdmondsBranchingSpec(preset, meshName string) EdmondsBranchingSpec` — PresetEdmondsBranchingSpec returns deterministic 6-host asymmetric broadcast digraphs.

## Isolated Verification

```sh
cd primitives/edmondsbranching && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
