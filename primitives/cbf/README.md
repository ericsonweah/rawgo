# `primitives/cbf` (`v0.1.0`)

Package cbf implements Zeroing Control Barrier Functions (ZCBF) and Control Lyapunov
Functions coupled via an exact KKT Active-Set Quadratic Program (CBF-CLF-QP)
for real-time minimally invasive safety filtering over control-affine host dynamics.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/cbf` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/cbf"
)

func main() {
	report, err := cbf.EvaluateHostCBFSafetyFilter(cbf.HostCBFSafetySpec{})
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type BarrierMarginItem`** — BarrierMarginItem summarizes one Zeroing Control Barrier Function h_k(x) >= 0 and its Lie derivative condition.
- **`type HostCBFSafetyReport`** — HostCBFSafetyReport summarizes CBF-CLF-QP projection, KKT optimality, and forward-invariance margins.
  - `func EvaluateHostCBFSafetyFilter(spec HostCBFSafetySpec) (*HostCBFSafetyReport, error)` — EvaluateHostCBFSafetyFilter evaluates a 3-barrier CBF-CLF-QP over control-affine host state x = (cpu, mem, io): dx_cpu/dt = -0.25*(x_cpu - 30) + 28*u_admit + 12*u_compact dx_mem/dt = -0.12*(x_mem - 35) + 24*u_admit - 18*u_compact (GC/compaction u_compact frees RAM at CPU/IO cost!) dx_io/dt = -0.30*(x_io - 20) + 14*u_admit + 22*u_compact
- **`type HostCBFSafetySpec`** — HostCBFSafetySpec configures real-time CBF-CLF-QP actuation filtering over (CPU, Memory, IOPS) state.
- **`type LinearConstraint`** — LinearConstraint represents a0*u1 + a1*u2 + a2*delta <= b.
- **`type QPSolution`** — QPSolution holds the exact KKT-verified solution to a 3-variable strictly convex CBF-CLF-QP.
  - `func SolveCBFCLFQP(u1Nom, u2Nom, pSlack float64, constraints []LinearConstraint) QPSolution` — SolveCBFCLFQP solves: min_{u1, u2, delta} 0.5*(u1 - u1Nom)^2 + 0.5*(u2 - u2Nom)^2 + 0.5*pSlack*delta^2 subject to A_i * [u1, u2, delta]^T <= b_i for all i via exact combinatorial KKT active-set enumeration with primal/dual/stationarity verification.

## Isolated Verification

```sh
cd primitives/cbf && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
