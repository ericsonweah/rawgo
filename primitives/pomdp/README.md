# `primitives/pomdp` (`v0.1.0`)

Package `pomdp` provides a standalone, 100% zero-third-party-dependency RawGo primitive (`github.com/ericsonweah/rawgo/primitives/pomdp`).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/pomdp` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/pomdp"
)

func main() {
	spec := pomdp.PresetPOMDPSpec("", "standalone-showcase")
	report, err := pomdp.SolvePOMDPBeliefPlan(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ActionQSummary`** — ActionQSummary reports the PBVI value Q(b_final, a) for each candidate rollout action.
- **`type BeliefUpdateStep`** — BeliefUpdateStep records Bayesian belief filtering b_t -> b_{t+1} along observed probe telemetry.
- **`type POMDPReport`** — POMDPReport summarizes PBVI alpha-vector planning, Bayesian belief trajectory, and optimal canary gate action.
  - `func SolvePOMDPBeliefPlan(spec POMDPSpec) (*POMDPReport, error)` — SolvePOMDPBeliefPlan runs Pineau Point-Based Value Iteration (PBVI) over a simplex belief set and filters the observed telemetry trace via Bayes' rule to select the optimal rollout action.
- **`type POMDPSpec`** — POMDPSpec configures a 4-state, 3-action, 3-observation Partially Observable MDP canary controller.
  - `func PresetPOMDPSpec(preset, rolloutName string) POMDPSpec` — PresetPOMDPSpec returns deterministic 4-state canary rollout POMDP regimes for Wave 30.

## Isolated Verification

```sh
cd primitives/pomdp && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
