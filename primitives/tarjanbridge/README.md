# `primitives/tarjanbridge` (`v0.1.0`)

Package tarjanbridge implements Tarjan's O(V + E) single-pass DFS lowlink
algorithm for certifying single-point-of-failure articulation hosts, cut-edge
bridges, and 2-edge-connected biconnected failover blocks across bare-metal topologies.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/tarjanbridge` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/tarjanbridge"
)

func main() {
	spec := tarjanbridge.PresetTarjanBridgeSpec("", "standalone-showcase")
	report, err := tarjanbridge.CertifyTarjanBridgeResilience(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type TarjanBridgeReport`** — TarjanBridgeReport contains the machine-checkable Tarjan lowlink SPOF & 2-ECC certificate.
  - `func CertifyTarjanBridgeResilience(spec TarjanBridgeSpec) (*TarjanBridgeReport, error)` — CertifyTarjanBridgeResilience executes O(V + E) Tarjan DFS lowlink analysis and independently cross-checks every bridge and articulation vertex via deletion BFS.
- **`type TarjanBridgeSpec`** — TarjanBridgeSpec defines a bare-metal cluster interconnect graph for SPOF certification.
  - `func PresetTarjanBridgeSpec(preset, fabricName string) TarjanBridgeSpec` — PresetTarjanBridgeSpec returns deterministic 8-host bare-metal RDMA interconnect topologies.
- **`type TarjanFabricEdge`** — TarjanFabricEdge represents an undirected physical/RDMA link between two hosts.
- **`type TarjanHostLowlinkItem`** — TarjanHostLowlinkItem captures per-host DFS discovery, lowlink, 2-ECC block, and SPOF role.

## Isolated Verification

```sh
cd primitives/tarjanbridge && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
