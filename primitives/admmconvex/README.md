# `primitives/admmconvex` (`v0.1.0`)

Package admmconvex implements the Alternating Direction Method of Multipliers (ADMM)
with over-relaxation and Boyd-Parikh-Chu-Peleato-Eckstein adaptive penalty scaling
for separable multi-tenant host GPU power, thermal, and NVMe IOPS consensus allocation.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/admmconvex` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/admmconvex"
)

func main() {
	spec := admmconvex.PresetADMMConvexSpec("", "standalone-showcase")
	report, err := admmconvex.SolveADMMConvex(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ADMMConvexReport`** — ADMMConvexReport certifies primal/dual residual convergence, Boyd adaptive rho scaling, and coupled sharing envelope solvency.
  - `func SolveADMMConvex(spec ADMMConvexSpec) (*ADMMConvexReport, error)` — SolveADMMConvex executes scaled ADMM with over-relaxation and Boyd adaptive penalty rho.
- **`type ADMMConvexSpec`** — ADMMConvexSpec configures a coupled consensus sharing ADMM solve: min_{x, z} sum_i f_i(x_i) s.t. x_i - z_i = 0, l_i <= x_i <= u_i, sum_i z_i <= SharingEnvelopeW, z_i >= 0.
  - `func PresetADMMConvexSpec(preset, clusterName string) ADMMConvexSpec` — PresetADMMConvexSpec returns deterministic multi-tenant GPU power/IOPS sharing presets.
- **`type TenantAllocation`** — TenantAllocation summarizes the converged primal-dual consensus state for one tenant.
- **`type TenantBlock`** — TenantBlock defines one separable quadratic-cost tenant workload i: f_i(x_i) = 0.5 * QuadCurvatureQ * (x_i - DesiredPowerW)^2 + LinearTariffC * x_i subject to SLAFloorW <= x_i <= SLACeilingW.

## Isolated Verification

```sh
cd primitives/admmconvex && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
