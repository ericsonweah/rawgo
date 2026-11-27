# `primitives/edmondsblossom` (`v0.1.0`)

Package `edmondsblossom` provides a standalone, 100% zero-third-party-dependency RawGo primitive (`github.com/ericsonweah/rawgo/primitives/edmondsblossom`).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/edmondsblossom` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/edmondsblossom"
)

func main() {
	spec := edmondsblossom.PresetEdmondsBlossomSpec("", "standalone-showcase")
	report, err := edmondsblossom.CertifyEdmondsBlossomMatching(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type BlossomPairItem`** — BlossomPairItem reports one matched active-standby host pair or exposed host status.
- **`type EdmondsBlossomReport`** — EdmondsBlossomReport captures Edmonds blossom contractions and Gallai-Edmonds / Tutte-Berge optimality certificates.
  - `func CertifyEdmondsBlossomMatching(spec EdmondsBlossomSpec) (*EdmondsBlossomReport, error)` — CertifyEdmondsBlossomMatching computes a maximum-cardinality matching via Edmonds shrinking-blossom BFS and certifies Tutte-Berge optimality.
- **`type EdmondsBlossomSpec`** — EdmondsBlossomSpec configures Edmonds shrinking-blossom general-graph maximum matching & Tutte-Berge certification.
  - `func PresetEdmondsBlossomSpec(preset, clusterName string) EdmondsBlossomSpec` — PresetEdmondsBlossomSpec returns deterministic non-bipartite bare-metal failover matching presets.
- **`type FailoverPeerLink`** — FailoverPeerLink defines an undirected active-standby RDMA/NVMe failover cable between two hosts.

## Isolated Verification

```sh
cd primitives/edmondsblossom && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
