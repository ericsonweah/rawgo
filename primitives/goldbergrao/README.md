# `primitives/goldbergrao` (`v0.1.0`)

Package goldbergrao implements Andrew V. Goldberg & Satish Rao's (1998, Journal of
the ACM 45(5):783-797, "Beyond the Flow Decomposition Barrier") binary-length
blocking-flow maximum s-t flow and minimum s-t cut certifier as RawGo's 530th
standalone zero-dependency primitive (530-Primitive Milestone!).

By assigning binary residual edge lengths l(e) in {0, 1} relative to threshold
Delta = ceil(F / (2 * Lambda)) with Lambda = min(sqrt(m), n^(2/3)), computing exact
0-1 BFS distances via a two-ended deque, contracting zero-length SCCs, and routing
Delta-capped blocking flows, Goldberg-Rao breaks the O(mn) flow-decomposition barrier
and certifies exact s-t trunk bottleneck cuts cross-checked against Edmonds-Karp.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/goldbergrao` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/goldbergrao"
)

func main() {
	spec := goldbergrao.PresetGoldbergRaoSpec("", "standalone-showcase")
	report, err := goldbergrao.CertifyGoldbergRao(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CrossingArcItem`** — CrossingArcItem describes one saturated physical trunk arc crossing the minimum s-t cut.
- **`type DirectedTrunkLink`** — DirectedTrunkLink defines a directed capacitated backbone arc u -> v.
- **`type GoldbergRaoReport`** — GoldbergRaoReport summarizes a complete Goldberg-Rao (1998) 530th-primitive certification.
  - `func CertifyGoldbergRao(spec GoldbergRaoSpec) (*GoldbergRaoReport, error)` — CertifyGoldbergRao executes Goldberg & Rao (1998) binary-length max-flow & min-cut certification.
- **`type GoldbergRaoSpec`** — GoldbergRaoSpec configures a Goldberg-Rao (1998) binary-length max-flow / min-cut run.
  - `func PresetGoldbergRaoSpec(preset, topologyName string) GoldbergRaoSpec` — PresetGoldbergRaoSpec returns deterministic Goldberg-Rao (1998) backbone presets.
- **`type ScalingPhaseAudit`** — ScalingPhaseAudit records one Goldberg-Rao binary-length scaling iteration.

## Isolated Verification

```sh
cd primitives/goldbergrao && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
