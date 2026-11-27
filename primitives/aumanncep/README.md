# `primitives/aumanncep` (`v0.1.0`)

Package aumanncep implements Robert J. Aumann's (1974) Correlated Equilibrium
and Hart & Mas-Colell's (2000) No-Internal-Regret (Swap-Regret) Multi-Tenant
Traffic Coordinator, synthesizing joint routing recommendations that selfish
tenants obey voluntarily while eliminating Braess / Price-of-Anarchy congestion.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/aumanncep` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/aumanncep"
)

func main() {
	spec := aumanncep.PresetAumannCEPSpec("", "standalone-showcase")
	report, err := aumanncep.CoordinateAumannEquilibrium(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type AumannCEPReport`** — AumannCEPReport contains the welfare-optimal correlated equilibrium, swap-regret convergence, and PoA savings.
  - `func CoordinateAumannEquilibrium(spec AumannCEPSpec) (*AumannCEPReport, error)` — CoordinateAumannEquilibrium computes both the Hart-Mas-Colell no-internal-regret empirical distribution and the welfare-optimal Aumann Correlated Equilibrium LP, verifying zero unilateral deviation incentive.
- **`type AumannCEPSpec`** — AumannCEPSpec configures an N-tenant correlated equilibrium congestion coordination game.
  - `func PresetAumannCEPSpec(preset, fabricName string) AumannCEPSpec` — PresetAumannCEPSpec returns one of three canonical 3-tenant congestion games. Notice the classic Aumann / Braess structure: Express lane is tempting when 1 tenant uses it (Base=14ms), but catastrophic if >=2 collide (Slope=36ms), while ECMP lane is moderate (Base=28ms, Slope=14ms) and Scavenger lane is safe backup (Base=34ms, Slope=6ms). Selfish uncoordinated equilibrium causes collisions, whereas Aumann correlated equilibrium fairly rotates exactly 1 tenant on Express, 1 on ECMP, and 1 on Scavenger — and NO tenant wants to deviate when recommended!
- **`type JointProfileItem`** — JointProfileItem summarizes one active joint routing recommendation in supp(pi*).
- **`type RouteModeCongestion`** — RouteModeCongestion defines shared link latency L(k) = BaseMS + SlopeMS * (k - 1) when k >= 1 tenants simultaneously select this route mode, plus a per-tenant preference offset.
- **`type TenantObedienceAudit`** — TenantObedienceAudit records one tenant's expected latency and maximum unilateral swap temptation.

## Isolated Verification

```sh
cd primitives/aumanncep && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
