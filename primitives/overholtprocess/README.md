# `primitives/overholtprocess` (`v0.1.0`)

Package overholtprocess implements K. J. Overholt's (1965) Nonlinear V-Process
Extended Aitken Fixed-Point & Series Accelerator ("Extended Aitken acceleration",
BIT Numerical Mathematics 5(2):122-138, 1965) as RawGo's 604th zero-dependency
standalone primitive.

Given iterates or partial sums {S_n}_{n=0}^{N-1} with asymptotic error expansion
S_n = S* + c_1 * lambda^n + c_2 * lambda^{2n} + c_3 * lambda^{3n} + ... (|lambda| < 1),
Overholt's triangular V-array eliminates one power of lambda^n per column using only
dimensionless ratios r_k = Delta S_{n+k} / Delta S_{n+k-1} of first differences:

  V_0^(n) = S_n
  V_k^(n) = (r_k^k * V_{k-1}^(n) - V_{k-1}^(n+1)) / (r_k^k - 1)
          = V_{k-1}^(n) + (V_{k-1}^(n+1) - V_{k-1}^(n)) / (1 - r_k^k)    (k >= 1)

Requiring only k + 2 terms (compared to 2k + 1 for Wynn's epsilon-algorithm) to reach
O(lambda^{(k+1)n}) accuracy!

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/overholtprocess` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/overholtprocess"
)

func main() {
	spec := overholtprocess.PresetOverholtProcessSpec("", "standalone-showcase")
	report, err := overholtprocess.SolveOverholtProcess(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type OverholtChannelAudit`** — OverholtChannelAudit records per-channel Overholt V-process precision vs raw and 1-step Aitken.
- **`type OverholtChannelSpec`** — OverholtChannelSpec defines one fixed-point or power-series FinOps channel.
- **`type OverholtProcessReport`** — OverholtProcessReport summarizes a certified Overholt (1965) V-process solve (604th primitive).
  - `func SolveOverholtProcess(spec OverholtProcessSpec) (*OverholtProcessReport, error)` — SolveOverholtProcess executes Overholt's (1965) V-process across all FinOps channels.
- **`type OverholtProcessSpec`** — OverholtProcessSpec configures a Wave 95 OverholtProcess (604th) FinOps run.
  - `func PresetOverholtProcessSpec(preset, plannerName string) OverholtProcessSpec` — PresetOverholtProcessSpec builds two genuine nonlinear fixed-point FinOps equilibrium channels: Channel 1 (Monotone Contractive Reservation Clearing): x_{n+1} = 420 + 180 * exp(-x_n / 500) (exact Banach fixed point x* solved to 1e-15 via 60 Newton steps, lambda = Phi'(x*) ~ -0.149 or monotone Phi(x) = 620 - 140 / (1 + x/400) where Phi'(x*) > 0!). Channel 2 (Subdominant Multi-Tier Spot Amortization): S_n = 545.50 + 85*(0.72)^n + 24*(0.72)^{2n} - 9*(0.72)^{3n} (exact limit $545.50, slow lambda = 0.72 contraction where raw 14-iterate error is ~$0.86!).

## Exported Functions

- `func EvaluateAitkenFirstOrder(seq []float64) float64` — EvaluateAitkenFirstOrder computes standard 1-step Aitken Delta^2 on the last 3 iterates for comparison.
- `func ExtrapolateOverholtV(seq []float64) (float64, int, error)` — ExtrapolateOverholtV computes Overholt's V-process via 1D progressive column sweeps with shift-invariance stabilization (c0 = S_0) and dimensionless ratio r^k evaluation to prevent IEEE-754 underflow of (Delta S)^k. Returns (bestEstimate, highestOrderK, error).
- `func SolveOverholtTwoDimOracle(seq []float64) (float64, bool)` — SolveOverholtTwoDimOracle evaluates Overholt's explicit 2D triangular table V[k][m] using direct log-domain signed power differences as an independent numerical oracle.

## Isolated Verification

```sh
cd primitives/overholtprocess && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
