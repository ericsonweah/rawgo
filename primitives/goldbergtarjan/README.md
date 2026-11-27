# `primitives/goldbergtarjan` (`v0.1.0`)

Package goldbergtarjan implements Andrew V. Goldberg & Robert E. Tarjan's (1988)
highest-label Push-Relabel maximum s-t flow algorithm ("A New Approach to the
Maximum-Flow Problem", Journal of the ACM 35(4):921-940) enhanced with gap
relabeling and periodic reverse-BFS global relabeling, cross-certified against
an independent Edmonds-Karp oracle with zero external dependencies.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/goldbergtarjan` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/goldbergtarjan"
)

func main() {
	spec := goldbergtarjan.PresetGoldbergTarjanSpec("", "standalone-showcase")
	report, err := goldbergtarjan.CertifyGoldbergTarjan(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type GoldbergTarjanArc`** — GoldbergTarjanArc defines a directed or bidirectional capacitated backbone arc.
- **`type GoldbergTarjanCutArcAudit`** — GoldbergTarjanCutArcAudit records one saturated forward arc crossing the certified min-cut (S, T).
- **`type GoldbergTarjanReport`** — GoldbergTarjanReport summarizes Goldberg-Tarjan (1988) highest-label Push-Relabel certification.
  - `func CertifyGoldbergTarjan(spec GoldbergTarjanSpec) (*GoldbergTarjanReport, error)` — CertifyGoldbergTarjan runs Goldberg-Tarjan (1988) Highest-Label Push-Relabel and verifies flow conservation, strong max-flow/min-cut duality, and Edmonds-Karp oracle parity.
- **`type GoldbergTarjanSpec`** — GoldbergTarjanSpec configures a Goldberg-Tarjan (1988) highest-label Push-Relabel certification run.
  - `func PresetGoldbergTarjanSpec(preset, topologyName string) GoldbergTarjanSpec` — PresetGoldbergTarjanSpec returns deterministic backbone presets for Goldberg-Tarjan (1988) Push-Relabel.
- **`type HLPPMetrics`** — HLPPMetrics captures internal push/relabel/gap telemetry from Highest-Label Push-Relabel.
  - `func SolveHighestLabelPushRelabel(n int, capMat []int, s, t int) HLPPMetrics` — SolveHighestLabelPushRelabel executes Goldberg-Tarjan's Two-Phase Highest-Label Push-Relabel with gap relabeling (Phase I) and excess drain back to s (Phase II), returning an exact feasible flow.

## Isolated Verification

```sh
cd primitives/goldbergtarjan && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
