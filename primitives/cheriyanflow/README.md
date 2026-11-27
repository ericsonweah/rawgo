# `primitives/cheriyanflow` (`v0.1.0`)

Package cheriyanflow implements Cheriyan & Maheshwari's O(|V|^2 * sqrt(|E|))
Highest-Label Preflow-Push & Gap-Relabeling Max-Flow / Min-Cut Certifier
(558th standalone RawGo primitive, zero external/sibling dependencies),
grounded in J. Cheriyan & S. N. Maheshwari (SIAM Journal on Computing
18(6):1057-1086, 1989 — "Analysis of Preflow Push Algorithms for Maximum
Network Flow").

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/cheriyanflow` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/cheriyanflow"
)

func main() {
	spec := cheriyanflow.PresetCheriyanFlowSpec("", "standalone-showcase")
	report, err := cheriyanflow.CertifyCheriyanFlow(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CheriyanFlowReport`** — CheriyanFlowReport is the immutable SHA-256 certificate returned by CertifyCheriyanFlow.
  - `func CertifyCheriyanFlow(spec CheriyanFlowSpec) (*CheriyanFlowReport, error)` — CertifyCheriyanFlow executes Cheriyan & Maheshwari's O(|V|^2*sqrt(|E|)) highest-label preflow-push + gap-relabeling algorithm and converts the terminal preflow into a verified (s, t)-flow and minimum cut.
- **`type CheriyanFlowSpec`** — CheriyanFlowSpec configures a Cheriyan-Maheshwari (1989) highest-label preflow-push run.
  - `func PresetCheriyanFlowSpec(preset, topologyName string) CheriyanFlowSpec` — PresetCheriyanFlowSpec returns deterministic Wave 84 network topologies for Cheriyan-Maheshwari (558th).
- **`type CrossingArc`** — CrossingArc describes a saturated crossing arc in the certified minimum cut.
- **`type DirectedArc`** — DirectedArc defines a directed capacitated network link in Gbps.

## Isolated Verification

```sh
cd primitives/cheriyanflow && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
