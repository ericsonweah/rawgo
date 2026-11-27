# `primitives/thompsonsamp` (`v0.1.0`)

Package thompsonsamp implements William R. Thompson's (1933) Conjugate-Posterior
Probability Matching & Russo-Van Roy's (2016) Information-Ratio Regret Engine
for multi-cloud spot instance fleet allocation under uncertain preemption risk.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/thompsonsamp` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/thompsonsamp"
)

func main() {
	spec := thompsonsamp.PresetThompsonSampSpec("", "standalone-showcase")
	report, err := thompsonsamp.AllocateThompsonSpotBandit(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type PoolPosteriorAllocation`** — PoolPosteriorAllocation summarizes one pool's conjugate Beta posterior and Thompson matching share.
- **`type SpotPoolArm`** — SpotPoolArm defines one cloud spot/reserved pool's Beta(alpha, beta) survival posterior and pricing.
- **`type ThompsonSampReport`** — ThompsonSampReport contains posterior matching weights, Russo-Van Roy information ratio, and FinOps budget certificate.
  - `func AllocateThompsonSpotBandit(spec ThompsonSampSpec) (*ThompsonSampReport, error)` — AllocateThompsonSpotBandit executes deterministic Quasi-Monte-Carlo conjugate Beta posterior matching.
- **`type ThompsonSampSpec`** — ThompsonSampSpec configures a deterministic Quasi-Monte-Carlo Thompson Sampling fleet allocation.
  - `func PresetThompsonSampSpec(preset, allocatorName string) ThompsonSampSpec` — PresetThompsonSampSpec returns one of three canonical multi-cloud spot posterior regimes.

## Isolated Verification

```sh
cd primitives/thompsonsamp && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
