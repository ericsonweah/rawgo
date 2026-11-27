# `primitives/rhmpc` (`v0.1.0`)

Package rhmpc implements a Receding-Horizon Model Predictive Control (MPC) optimizer
combining a Finite-Horizon Discrete Algebraic Riccati backward recursion with a
condensed Alternating Direction Method of Multipliers (ADMM) quadratic-program solver
under hard actuator box constraints and slew-rate limits |u_k - u_{k-1}| <= du_max.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/rhmpc` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/rhmpc"
)

func main() {
	report, err := rhmpc.OptimizeRecedingHorizonMPC(rhmpc.HostMPCSpec{})
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type HostMPCReport`** — HostMPCReport summarizes the Riccati + ADMM receding-horizon MPC trajectory proof.
  - `func OptimizeRecedingHorizonMPC(spec HostMPCSpec) (*HostMPCReport, error)` — OptimizeRecedingHorizonMPC solves the N-step constrained LQR/MPC problem via Riccati + condensed ADMM.
- **`type HostMPCSpec`** — HostMPCSpec configures a receding-horizon MPC host trajectory optimization.
- **`type MPCHorizonStepItem`** — MPCHorizonStepItem captures one receding-horizon control/state trajectory step k in [1..N].

## Isolated Verification

```sh
cd primitives/rhmpc && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
