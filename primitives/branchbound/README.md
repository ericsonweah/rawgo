# `primitives/branchbound` (`v0.1.0`)

Package branchbound implements Land & Doig's (1960) LP-Relaxation Branch-and-Bound
Mixed-Integer Linear Programming (0-1 MILP) solver with minimal knapsack cover cuts,
Two-Phase Primal Simplex node relaxations, and pseudocost variable branching.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/branchbound` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/branchbound"
)

func main() {
	spec := branchbound.PresetBranchBoundSpec("", "standalone-showcase")
	report, err := branchbound.SolveBranchBoundMILP(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type AntiAffinityPair`** — AntiAffinityPair forbids placing WorkloadA and WorkloadB on the same host (x_{A,h} + x_{B,h} <= 1).
- **`type AssignmentItem`** — AssignmentItem records the proven optimal binary host assignment for one workload.
- **`type BranchBoundReport`** — BranchBoundReport contains exact B&B tree metrics, cover cuts, LP/MIP bounds, and zero-gap optimality proof.
  - `func SolveBranchBoundMILP(spec BranchBoundSpec) (*BranchBoundReport, error)` — SolveBranchBoundMILP executes cover-cut tightening + Land-Doig LP-relaxation Branch-and-Bound with pseudocosts.
- **`type BranchBoundSpec`** — BranchBoundSpec configures a 0-1 MILP anti-affinity & multi-resource placement solve.
  - `func PresetBranchBoundSpec(preset, clusterName string) BranchBoundSpec` — PresetBranchBoundSpec returns one of three canonical 0-1 MILP placement regimes.
- **`type HostLoadSummary`** — HostLoadSummary records power and NUMA utilization on each host under the incumbent MILP solution.
- **`type HostRackCapacity`** — HostRackCapacity defines one target host's power and NUMA memory budget.
- **`type WorkloadDemand`** — WorkloadDemand defines one binary-assignable workload with power/NUMA memory footprint and per-host placement costs.

## Isolated Verification

```sh
cd primitives/branchbound && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
