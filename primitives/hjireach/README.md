# `primitives/hjireach` (`v0.1.0`)

Package hjireach implements a zero-dependency Hamilton-Jacobi-Isaacs (HJI)
Differential-Game Backward Reachability Safety-Tube Verifier solved via an
upwind Local Lax-Friedrichs level-set PDE scheme.

It models a continuous 2D canary rollout state x = (q, e) in [0, 1]^2 where
q is queue saturation pressure and e is canary error-rate pressure. The
defender (autoscaler / traffic shedder) maximizes the signed safety margin
V(t, x) with control u in [0, u_max]^2 while an adversary (traffic burst +
dependency jitter) minimizes V(t, x) with disturbance d in [-d_max, d_max]^2.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/hjireach` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/hjireach"
)

func main() {
	spec := hjireach.PresetHostHJISpec("", "standalone-showcase", 1.0)
	report, err := hjireach.VerifyHostHJIReachability(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type HJISlice`** — HJISlice records the level-set safety value and safe-tube coverage at a time slice.
- **`type HostHJIReport`** — HostHJIReport returns the viscosity solution metrics and minimax control policy.
  - `func VerifyHostHJIReachability(spec HostHJISpec) (*HostHJIReport, error)` — VerifyHostHJIReachability solves the 2D Hamilton-Jacobi-Isaacs variational inequality backward in time on [0, 1]^2 using upwind Local Lax-Friedrichs.
- **`type HostHJISpec`** — HostHJISpec configures an upwind Lax-Friedrichs HJI reachability verification.
  - `func PresetHostHJISpec(preset, policyName string, customDisturbD float64) HostHJISpec` — PresetHostHJISpec builds one of three canonical canary rollout differential-game regimes.

## Isolated Verification

```sh
cd primitives/hjireach && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
