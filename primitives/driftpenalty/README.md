# `primitives/driftpenalty` (`v0.1.0`)

Package driftpenalty implements Neely's Stochastic Network Optimization
Lyapunov Drift-Plus-Penalty controller over coupled actual backlog queues Q_i(t)
and virtual inequality-constraint debt queues Z_k(t), certifying [O(1/V), O(V)]
utility-delay tradeoff bounds and mean-rate queue stability.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/driftpenalty` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/driftpenalty"
)

func main() {
	spec := driftpenalty.PresetDriftPenaltySpec("", "standalone-showcase")
	report, err := driftpenalty.EvaluateDriftPenalty(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type BurstScenario`** — BurstScenario defines one exogenous arrival vector A(omega) with stationary probability Prob.
- **`type ControlMode`** — ControlMode defines one server scheduling/frequency control action alpha in A.
- **`type DriftPenaltyReport`** — DriftPenaltyReport contains certified Lyapunov drift-plus-penalty metrics and proof digest.
  - `func EvaluateDriftPenalty(spec DriftPenaltySpec) (*DriftPenaltyReport, error)` — EvaluateDriftPenalty executes Neely's min-drift-plus-penalty online controller and verifies [O(1/V), O(V)] performance-backlog bounds and Slater stability.
- **`type DriftPenaltySpec`** — DriftPenaltySpec configures a Neely Lyapunov Drift-Plus-Penalty evaluation.
  - `func PresetDriftPenaltySpec(preset, controllerName string) DriftPenaltySpec` — PresetDriftPenaltySpec returns one of three canonical stochastic host-queue regimes.
- **`type ModeUsageItem`** — ModeUsageItem summarizes empirical selection frequency of each control mode.
- **`type QueueSpec`** — QueueSpec defines one physical ingress/compute backlog queue Q_i(t).
- **`type QueueStabilityAudit`** — QueueStabilityAudit summarizes one physical or virtual queue's trajectory.
- **`type VirtualQueueSpec`** — VirtualQueueSpec defines one long-term time-average inequality constraint E[C_k] <= BudgetCap enforced via virtual debt queue Z_k(t+1) = max(Z_k(t) - BudgetCap, 0) + C_k(alpha(t)).

## Isolated Verification

```sh
cd primitives/driftpenalty && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
