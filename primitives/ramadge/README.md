# `primitives/ramadge` (`v0.1.0`)

Package `ramadge` provides a standalone, 100% zero-third-party-dependency RawGo primitive (`github.com/ericsonweah/rawgo/primitives/ramadge`).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/ramadge` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/ramadge"
)

func main() {
	spec := ramadge.PresetPlantSpec("", "standalone-showcase")
	report, err := ramadge.SynthesizeSupremalSupervisor(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type DisabledTransitionAudit`** — DisabledTransitionAudit records a controllable rollout action disabled by supervisor S or an uncontrollable hazard edge discovered during fixed-point pruning.
- **`type PlantSpec`** — PlantSpec specifies a discrete-event plant DFA G = (Q, Sigma_c U Sigma_uc, delta, q0, Qm, Qbad).
  - `func PresetPlantSpec(preset, workflowName string) PlantSpec` — PresetPlantSpec returns deterministic canary rollout discrete-event plants for Wave 27.
- **`type PlantTransition`** — PlantTransition defines one discrete-event transition delta(FromState, Event) = ToState.
- **`type StateDisposition`** — StateDisposition records how each plant state behaved in sup C(K, G).
- **`type SupervisorReport`** — SupervisorReport captures the synthesized supremal controllable & nonblocking sublanguage sup C(K, G).
  - `func SynthesizeSupremalSupervisor(spec PlantSpec) (*SupervisorReport, error)` — SynthesizeSupremalSupervisor computes the Ramadge-Wonham supremal controllable & nonblocking sublanguage sup C(K, G) via greatest fixed-point iteration.

## Isolated Verification

```sh
cd primitives/ramadge && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
