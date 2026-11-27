# `primitives/prismmdp` (`v0.1.0`)

Package `prismmdp` provides a standalone, 100% zero-third-party-dependency RawGo primitive (`github.com/ericsonweah/rawgo/primitives/prismmdp`).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/prismmdp` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/prismmdp"
)

func main() {
	spec := prismmdp.PresetMDPSpec("", "standalone-showcase")
	report, err := prismmdp.VerifyPCTLMarkovDecisionProcess(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type HorizonStepBound`** — HorizonStepBound records Pmax and Pmin failure reachability at horizon step k.
- **`type MDPActionChoice`** — MDPActionChoice defines one nondeterministic action available at FromState.
- **`type MDPBranch`** — MDPBranch represents one probabilistic outcome s' with probability Prob under action Act from state FromState.
- **`type MDPReport`** — MDPReport captures the Bellman minimax/minimin PCTL model-checking result and synthesized adversary.
  - `func VerifyPCTLMarkovDecisionProcess(spec MDPSpec) (*MDPReport, error)` — VerifyPCTLMarkovDecisionProcess runs exact Bellman minimax & minimin value iteration for bounded PCTL reachability P_{<= bound}[F^{<= K} Fail] across all nondeterministic schedulers.
- **`type MDPSpec`** — MDPSpec configures a finite Markov Decision Process and bounded PCTL safety threshold P_{<= MaxFailProb}[F^{<= K} Fail].
  - `func PresetMDPSpec(preset, policyName string) MDPSpec` — PresetMDPSpec returns deterministic multi-AZ canary failover MDPs for Wave 28.
- **`type SchedulerPolicyEntry`** — SchedulerPolicyEntry records the synthesized worst-case (Pmax) and best-case (Pmin) actions at each state.

## Isolated Verification

```sh
cd primitives/prismmdp && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
