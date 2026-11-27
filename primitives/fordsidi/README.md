# `primitives/fordsidi` (`v0.1.0`)

Package fordsidi implements William F. Ford and Avram Sidi's (SIAM Journal on
Numerical Analysis 24(5):1212-1232, 1987 — "An Algorithm for a Generalization
of the Richardson Extrapolation Process") Recursive psi-Operator General
Extrapolation Algorithm (W^(m) / Ford-Sidi Algorithm) as RawGo's 596th
standalone zero-dependency primitive (4 away from 600!).

For sequences with multi-phase asymptotic remainders S_n = S + sum_{j=1}^K c_j g_j(n),
Ford & Sidi normalize by g_1(n) first:
  psi_0^(n)(u) = u(n) / g_1(n)
and propagate plain divided differences:
  psi_k^(n)(u) = (psi_{k-1}^(n+1)(u) - psi_{k-1}^(n)(u)) /
                 (psi_{k-1}^(n+1)(g_{k+1}) - psi_{k-1}^(n)(g_{k+1}))
recovering W_k^(n) = psi_k^(n)(S) / psi_k^(n)(1) in 50% fewer multiplications
than Brezinski's E-algorithm while producing the exact same bordered-determinant
generalized Richardson approximant!

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/fordsidi` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/fordsidi"
)

func main() {
	spec := fordsidi.PresetFordSidiSpec("", "standalone-showcase")
	report, err := fordsidi.SolveFordSidi(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type FordSidiChannelAudit`** — FordSidiChannelAudit summarizes Ford & Sidi extrapolation telemetry for one FinOps series.
- **`type FordSidiReport`** — FordSidiReport summarizes a certified Ford & Sidi (1987) psi-operator FinOps plan.
  - `func SolveFordSidi(spec FordSidiSpec) (*FordSidiReport, error)` — SolveFordSidi executes Ford & Sidi's (1987) recursive psi-operator extrapolation across: 1. Alternating Basel rebate series sum_{m=1}^{n+1} (-1)^{m-1}/m^2 -> pi^2/12 2. Monotone Basel amortization series sum_{m=1}^{n+1} 1/m^2 -> pi^2/6 (midpoint odd-power Euler-Maclaurin basis) plus an exact 6-basis synthetic remainder check and bordered Gaussian oracle verification.
- **`type FordSidiSpec`** — FordSidiSpec configures a multi-channel Ford & Sidi (1987) FinOps extrapolation run.
  - `func PresetFordSidiSpec(preset, plannerName string) FordSidiSpec` — PresetFordSidiSpec returns deterministic presets ("ford_sidi_psi_equilibrium", "ford_sidi_psi_drift_warn", "ford_sidi_psi_budget_breach").

## Exported Functions

- `func ExtrapolateFordSidi(sums []float64, basis [][]float64, order int) (float64, error)` — ExtrapolateFordSidi computes Ford & Sidi's (1987) recursive psi-operator general extrapolation W_order^(n0) with n0 = len(sums) - 1 - order.
- `func SolveBorderedGaussianOracle(sums []float64, basis [][]float64, order int) (float64, error)` — SolveBorderedGaussianOracle solves S + sum_{j=1}^order c_j g_j(n0+r) = S_{n0+r} (r = 0..order) directly via partial-pivoting Gaussian elimination to cross-check Ford & Sidi's recurrence.

## Isolated Verification

```sh
cd primitives/fordsidi && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
