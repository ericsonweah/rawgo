# `primitives/johnsonsapsp` (`v0.1.0`)

Package `johnsonsapsp` provides a standalone, 100% zero-third-party-dependency RawGo primitive (`github.com/ericsonweah/rawgo/primitives/johnsonsapsp`).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/johnsonsapsp` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/johnsonsapsp"
)

func main() {
	spec := johnsonsapsp.PresetJohnsonsAPSPSpec("", "standalone-showcase")
	report, err := johnsonsapsp.CertifyJohnsonsAPSP(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type JohnsonPotentialNodeItem`** — JohnsonPotentialNodeItem reports Bellman-Ford nodal potential h(v) and worst outbound shortest-path eccentricity.
- **`type JohnsonsAPSPReport`** — JohnsonsAPSPReport captures Bellman-Ford nodal potentials, non-negative reweighting w_hat >= 0, and V*Dijkstra all-pairs results.
  - `func CertifyJohnsonsAPSP(spec JohnsonsAPSPSpec) (*JohnsonsAPSPReport, error)` — CertifyJohnsonsAPSP executes Bellman-Ford potential reweighting + V binary-heap Dijkstra sweeps.
- **`type JohnsonsAPSPSpec`** — JohnsonsAPSPSpec configures Johnson's O(V*E + V^2 log V) potential-reweighted all-pairs shortest-path router.
  - `func PresetJohnsonsAPSPSpec(preset, topologyName string) JohnsonsAPSPSpec` — PresetJohnsonsAPSPSpec returns deterministic sparse signed-arc peering & latency topologies.
- **`type SignedPeeringArc`** — SignedPeeringArc defines one directed WAN link with net effective cost WeightMS (latency minus peering-settlement credit; may be negative).

## Isolated Verification

```sh
cd primitives/johnsonsapsp && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
