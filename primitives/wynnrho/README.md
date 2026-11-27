# `primitives/wynnrho` (`v0.1.0`)

Package wynnrho implements Peter Wynn's Nonlinear Rational Rho-Algorithm
Continued-Fraction Sequence Accelerator (560th MILESTONE standalone RawGo
primitive, zero external/sibling dependencies), grounded in P. Wynn
(Proceedings of the Cambridge Philosophical Society 52:663-671, 1956 — "On a
Procrustean Technique for the Numerical Transformation of Slowly Convergent
Sequences and Series").

Given partial sums S_0, S_1, ..., S_{N-1} and auxiliary abscissae x_n = n + 1,
Wynn's rational rho-lozenge evaluates:
  rho_{-1}^{(n)} = 0,   rho_0^{(n)} = S_n,
  rho_{k+1}^{(n)} = rho_{k-1}^{(n+1)} + (x_{n+k+1} - x_n) / (rho_k^{(n+1)} - rho_k^{(n)})
Even columns rho_{2m}^{(n)} construct exact Thiele rational continued-fraction
Padé interpolants in 1/x_n, annihilating algebraic/logarithmic asymptotic
tails S - S_n ~ c_1/x_n + c_2/x_n^2 + ... (such as Basel zeta(2) and Apery
zeta(3)) where Shanks/epsilon/Aitken stagnate!

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/wynnrho` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/wynnrho"
)

func main() {
	spec := wynnrho.PresetWynnRhoSpec("", "standalone-showcase")
	report, err := wynnrho.SolveWynnRho(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type SeriesSpec`** — SeriesSpec configures an asymptotic partial-sum sequence for Wynn's rho-algorithm.
- **`type WynnRhoReport`** — WynnRhoReport is the immutable SHA-256 certificate returned by SolveWynnRho (560th Milestone!).
  - `func SolveWynnRho(spec WynnRhoSpec) (*WynnRhoReport, error)` — SolveWynnRho executes the 560th-Milestone Wynn (1956) rational rho-algorithm FinOps horizon solver.
- **`type WynnRhoSeriesAudit`** — WynnRhoSeriesAudit stores per-series Wynn rho_{2m}^{(n)} vs Aitken Delta^2 telemetry.
- **`type WynnRhoSpec`** — WynnRhoSpec configures a multi-series 560th-Milestone Wynn rho-algorithm FinOps plan.
  - `func PresetWynnRhoSpec(preset, plannerName string) WynnRhoSpec` — PresetWynnRhoSpec returns deterministic 560th-Milestone FinOps horizon plans (~$1,887.99 exact limit, ~$1,852.66 raw).

## Exported Functions

- `func AccelerateWynnRho(partialSums []float64, abscissae []float64) (estimate float64, selectedEvenCol int, lozengeNodes int, err error)` — AccelerateWynnRho evaluates Wynn's (1956) rational rho-algorithm lozenge over partialSums and selects the minimum-Cauchy-residual even column rho_{2m}^{(n)}.

## Isolated Verification

```sh
cd primitives/wynnrho && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
