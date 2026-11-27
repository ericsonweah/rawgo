# `primitives/homeier` (`v0.1.0`)

Package homeier implements the 540th MILESTONE standalone RawGo primitive:
H. H. H. Homeier (Journal of Computational and Applied Mathematics 122(1-2):
81-149, 2000, "Scalar Levin-Type Sequence Transformations") iterative
J-transformation recursive divided-difference nonlinear sequence accelerator
annihilating inverse-Pochhammer asymptotic tails across both logarithmically
convergent monotone series (Basel zeta(2), Apery zeta(3)) and alternating/
divergent series with verified barycentric partition-of-unity weights.

Zero third-party dependencies. Zero sibling RawGo primitive imports.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/homeier` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/homeier"
)

func main() {
	spec := homeier.PresetHomeierSpec("", "standalone-showcase")
	report, err := homeier.SolveHomeier(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ForecastSeriesSpec`** — ForecastSeriesSpec defines a partial-sum sequence accelerated by Homeier's J-transformation.
- **`type HomeierReport`** — HomeierReport is the auditable mathematical proof artifact for the 540th Milestone primitive.
  - `func SolveHomeier(spec HomeierSpec) (*HomeierReport, error)` — SolveHomeier executes the 540th Milestone Homeier (2000) iterative J-transformation FinOps solver.
- **`type HomeierSeriesAudit`** — HomeierSeriesAudit records iterative J-table convergence vs Aitken Delta^2 and raw partial sums.
- **`type HomeierSpec`** — HomeierSpec configures a 540th-milestone Homeier (2000) J-transformation FinOps plan.
  - `func PresetHomeierSpec(preset, plannerName string) HomeierSpec` — PresetHomeierSpec returns deterministic 540th-milestone FinOps presets ("homeier_j_horizon_equilibrium", "warn_homeier_j_cap_margin", "overcap_homeier_j_breach").

## Exported Functions

- `func AccelerateHomeierJ(s []float64, beta float64, remainderKind string) (bestEst, aitkenEst, rawEst float64, bestOrder int, unityOK bool, err error)` — AccelerateHomeierJ executes Homeier's (2000) iterative J-transformation triangular recurrence: N_n^{(0)} = s_n / omega_n, D_n^{(0)} = 1 / omega_n X_n^{(k)} = ((beta + n + 2k - 2)*(beta + n + 2k - 1) / k) * (X_{n+1}^{(k-1)} - X_n^{(k-1)}) simultaneously tracking the linear operator weights on s_0..s_{m-2} to verify exact barycentric partition-of-unity sum_j w_j / D == 1.0!

## Isolated Verification

```sh
cd primitives/homeier && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
