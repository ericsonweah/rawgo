# `primitives/kellycriterion` (`v0.1.0`)

Package kellycriterion implements John L. Kelly's (1956) Log-Optimal Compound
Growth Portfolio Allocator with Busseti-Ryu-Boyd (2016) Doob Supermartingale
Drawdown Risk Constraints, certifying infinite-horizon drawdown probabilities
P(inf_{t>=1} W_t <= alpha * W_0) <= alpha^lambda for multi-cloud spot commitments.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/kellycriterion` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/kellycriterion"
)

func main() {
	spec := kellycriterion.PresetKellyCriterionSpec("", "standalone-showcase")
	report, err := kellycriterion.OptimizeKellyPortfolio(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type KellyAssetAllocationItem`** — KellyAssetAllocationItem records the optimal fractional Kelly weight on one cloud pool.
- **`type KellyCriterionReport`** — KellyCriterionReport contains optimal log-growth rate, Doob supermartingale ruin bound, and KKT proof.
  - `func OptimizeKellyPortfolio(spec KellyCriterionSpec) (*KellyCriterionReport, error)` — OptimizeKellyPortfolio solves the Busseti-Ryu-Boyd risk-constrained Kelly problem and verifies Doob's supermartingale maximal inequality P(inf W_t <= alpha*W_0) <= alpha^lambda.
- **`type KellyCriterionSpec`** — KellyCriterionSpec configures a drawdown-constrained log-optimal spot allocation solve.
  - `func PresetKellyCriterionSpec(preset, portfolioName string) KellyCriterionSpec` — PresetKellyCriterionSpec returns one of three canonical multi-cloud spot commitment portfolios.
- **`type ReturnScenario`** — ReturnScenario defines one discrete market/preemption state with probability Prob and net fractional return per cloud commitment instrument (> -1.0).

## Isolated Verification

```sh
cd primitives/kellycriterion && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
