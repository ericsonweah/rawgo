# `primitives/galeshapley` (`v0.1.0`)

Package `galeshapley` provides a standalone, 100% zero-third-party-dependency RawGo primitive (`github.com/ericsonweah/rawgo/primitives/galeshapley`).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/galeshapley` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/galeshapley"
)

func main() {
	spec := galeshapley.PresetStableMatchingSpec("", "standalone-showcase")
	report, err := galeshapley.SolveCapacitatedStableMatching(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type BlockingPairWitness`** — BlockingPairWitness records an unstable (workload, host) pair where both prefer each other over current match.
- **`type HostPoolPreference`** — HostPoolPreference defines a bare-metal host pool with slot Capacity and strict ranking over workloads.
- **`type StableMatchingReport`** — StableMatchingReport captures deferred-acceptance proposals, blocking-pair stability, and strategy-proofness.
  - `func SolveCapacitatedStableMatching(spec StableMatchingSpec) (*StableMatchingReport, error)` — SolveCapacitatedStableMatching executes Deferred Acceptance, audits all (workload, host) pairs for blocking instabilities, and verifies proposing-side Dubins-Freedman-Roth strategy-proofness.
- **`type StableMatchingSpec`** — StableMatchingSpec configures a many-to-one Roth-Peranson / Gale-Shapley placement problem.
  - `func PresetStableMatchingSpec(preset, marketName string) StableMatchingSpec` — PresetStableMatchingSpec returns deterministic 6-workload x 3-host-pool placement markets for Wave 28.
- **`type WorkloadPlacementItem`** — WorkloadPlacementItem summarizes the assigned host and preference rank achieved for one workload.
- **`type WorkloadPreference`** — WorkloadPreference defines one proposing tenant workload and its strict preference ranking over host pools.

## Isolated Verification

```sh
cd primitives/galeshapley && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
