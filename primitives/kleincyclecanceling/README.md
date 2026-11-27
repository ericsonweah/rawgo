# `primitives/kleincyclecanceling` (`v0.1.0`)

Package kleincyclecanceling implements Morton Klein's (Management Science 14(3):205-210,
1967) Primal Negative-Cycle Canceling & Dual Complementary-Slackness Minimum-Cost Flow
Solver and Certifier.

PrimitiveOrdinal = 606 (Wave 96). Zero external or sibling RawGo dependencies.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/kleincyclecanceling` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/kleincyclecanceling"
)

func main() {
	spec := kleincyclecanceling.PresetKleinCycleCancelingSpec("", "standalone-showcase")
	report, err := kleincyclecanceling.CertifyKleinCycleCanceling(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ArcFlowSolution`** — ArcFlowSolution records optimal primal flow and reduced cost on one arc.
- **`type ArcSpec`** — ArcSpec defines a directed capacitated arc with signed unit cost.
- **`type KleinCycleCancelingReport`** — KleinCycleCancelingReport certifies primal feasibility, monotone cycle-canceling descent, and exact dual complementary slackness.
  - `func CertifyKleinCycleCanceling(spec KleinCycleCancelingSpec) (*KleinCycleCancelingReport, error)` — CertifyKleinCycleCanceling solves the minimum-cost flow via Edmonds-Karp Phase I + Klein (1967) primal negative-cycle canceling Phase II + Bellman-Ford dual potential slackness certification.
- **`type KleinCycleCancelingSpec`** — KleinCycleCancelingSpec configures a minimum-cost s-t flow problem & budget gate.
  - `func PresetKleinCycleCancelingSpec(preset, topologyName string) KleinCycleCancelingSpec` — PresetKleinCycleCancelingSpec returns canonical backbone transit presets for Wave 96.

## Isolated Verification

```sh
cd primitives/kleincyclecanceling && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
