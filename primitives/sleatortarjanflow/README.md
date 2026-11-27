# `primitives/sleatortarjanflow` (`v0.1.0`)

Package sleatortarjanflow implements D. D. Sleator & R. E. Tarjan's
(J. Comput. System Sci. 26(3):362-391, 1983, "A Data Structure for Dynamic Trees")
O(|V||E| log |V|) Dynamic-Tree Path-Aggregation Blocking-Flow & Minimum-Cut Certifier
(570th standalone RawGo primitive — 570-Primitive Milestone!).

Zero external or sibling RawGo dependencies.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/sleatortarjanflow` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/sleatortarjanflow"
)

func main() {
	spec := sleatortarjanflow.PresetSleatorTarjanFlowSpec("", "standalone-showcase")
	report, err := sleatortarjanflow.CertifySleatorTarjanFlow(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CrossingCutArc`** — CrossingCutArc describes a saturated forward arc crossing the certified minimum (S, T) cut.
- **`type DirectedArc`** — DirectedArc specifies a directed capacitated link in Gbps.
- **`type SleatorTarjanFlowReport`** — SleatorTarjanFlowReport summarizes a Sleator-Tarjan (570th Milestone) dynamic-tree flow & min-cut proof.
  - `func CertifyIngressDynamicTree(preset string) (*SleatorTarjanFlowReport, error)` — CertifyIngressDynamicTree certifies a preset topology using Sleator-Tarjan (570th) dynamic trees.
  - `func CertifySleatorTarjanFlow(spec SleatorTarjanFlowSpec) (*SleatorTarjanFlowReport, error)` — CertifySleatorTarjanFlow executes Sleator & Tarjan's (1983) O(|V||E| log |V|) dynamic-tree blocking-flow algorithm and certifies exact max-flow / min-cut duality.
- **`type SleatorTarjanFlowSpec`** — SleatorTarjanFlowSpec configures a Sleator-Tarjan (570th) dynamic-tree flow certification.
  - `func PresetSleatorTarjanFlowSpec(preset, topologyName string) SleatorTarjanFlowSpec` — PresetSleatorTarjanFlowSpec returns canonical deterministic presets for Wave 87 (570th Milestone).

## Isolated Verification

```sh
cd primitives/sleatortarjanflow && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
