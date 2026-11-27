# `primitives/vcgmech` (`v0.1.0`)

Package vcgmech implements a zero-dependency Vickrey-Clarke-Groves (VCG)
Combinatorial Cloud Capacity Allocation & Clarke Pivot-Tax Mechanism Verifier.

Given discrete multi-tenant burst capacity bids (demand units, valuation in
cents) and a platform reserve marginal cost floor, ClearVCGMechanism solves
exact welfare-maximizing winner determination via 0/1 knapsack dynamic
programming, computes exact Clarke externality pivot taxes by re-solving the
counterfactual economy without each winner, and runs an exhaustive unilateral
bid-deviation audit certifying Dominant-Strategy Incentive Compatibility
(DSIC), Individual Rationality (IR), and Budget Feasibility.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/vcgmech` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/vcgmech"
)

func main() {
	spec := vcgmech.PresetClearingSpec("", "standalone-showcase")
	report, err := vcgmech.ClearVCGMechanism(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type AllocationItem`** — AllocationItem records the exact allocation, Clarke externality, and utility for one tenant.
- **`type ClearingReport`** — ClearingReport is the certified VCG clearing and DSIC audit outcome.
  - `func ClearVCGMechanism(spec ClearingSpec) (*ClearingReport, error)` — ClearVCGMechanism runs exact winner determination, Clarke pivot pricing, and counterfactual DSIC/IR/budget-feasibility verification.
- **`type ClearingSpec`** — ClearingSpec configures a VCG combinatorial burst capacity clearing audit.
  - `func PresetClearingSpec(preset, name string) ClearingSpec` — PresetClearingSpec builds one of three canonical multi-tenant burst capacity auctions.
- **`type TenantBid`** — TenantBid represents one tenant's combinatorial burst capacity bid.

## Isolated Verification

```sh
cd primitives/vcgmech && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
