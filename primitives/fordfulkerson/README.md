# `primitives/fordfulkerson` (`v0.1.0`)

Package `fordfulkerson` provides a standalone, 100% zero-third-party-dependency RawGo primitive (`github.com/ericsonweah/rawgo/primitives/fordfulkerson`).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/fordfulkerson` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/fordfulkerson"
)

func main() {
	spec := fordfulkerson.PresetFordFulkersonSpec("", "standalone-showcase")
	report, err := fordfulkerson.CertifyFordFulkersonScaling(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CapacityPipe`** — CapacityPipe defines one directed WAN backbone link with capacity CapacityGbps >= 0.
- **`type FordFulkersonReport`** — FordFulkersonReport captures Gabow Delta-scaling max-flow and minimum s-t cut certificates.
  - `func CertifyFordFulkersonScaling(spec FordFulkersonSpec) (*FordFulkersonReport, error)` — CertifyFordFulkersonScaling solves max-flow via Gabow Delta-capacity-scaling and certifies the minimum s-t cut.
- **`type FordFulkersonSpec`** — FordFulkersonSpec configures Gabow Delta-Capacity-Scaling Ford-Fulkerson max-flow & min-cut certification.
  - `func PresetFordFulkersonSpec(preset, networkName string) FordFulkersonSpec` — PresetFordFulkersonSpec returns deterministic Gabow capacity-scaling WAN max-flow presets (including large-capacity anti-pathology).
- **`type PipeFlowItem`** — PipeFlowItem reports shipped flow, residual slack, and min-cut saturation for one directed pipe.

## Isolated Verification

```sh
cd primitives/fordfulkerson && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
