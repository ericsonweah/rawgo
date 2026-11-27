# `primitives/kargermincut` (`v0.1.0`)

Package kargermincut implements Stoer-Wagner deterministic O(V^3) maximum-adjacency
global minimum cut certification cross-checked against seeded Karger-Stein weighted
random edge contractions across multi-POP peering meshes.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/kargermincut` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/kargermincut"
)

func main() {
	spec := kargermincut.PresetKargerMinCutSpec("", "standalone-showcase")
	report, err := kargermincut.CertifyGlobalMinCut(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type KargerMinCutReport`** — KargerMinCutReport contains the machine-checkable Stoer-Wagner + Karger-Stein global min-cut certificate.
  - `func CertifyGlobalMinCut(spec KargerMinCutSpec) (*KargerMinCutReport, error)` — CertifyGlobalMinCut executes Stoer-Wagner deterministic global min-cut alongside seeded Karger-Stein weighted random edge contractions and verifies cut-partition equality.
- **`type KargerMinCutSpec`** — KargerMinCutSpec defines a multi-POP backbone mesh and minimum global cut SLA floor.
  - `func PresetKargerMinCutSpec(preset, meshName string) KargerMinCutSpec` — PresetKargerMinCutSpec returns deterministic 6-POP backbone peering topologies.
- **`type MinCutPOPDegreeItem`** — MinCutPOPDegreeItem captures per-POP weighted degree and partition membership in the global min-cut.
- **`type MinCutPeeringLink`** — MinCutPeeringLink represents a weighted undirected peering trunk in Gbps.

## Isolated Verification

```sh
cd primitives/kargermincut && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
