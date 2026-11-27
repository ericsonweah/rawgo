# `primitives/remez` (`v0.1.0`)

Package remez implements Evgeny Y. Remez's (1934) Chebyshev equioscillation
exchange algorithm ("Sur la determination des polynomes d'approximation de
degre donne", C. R. Acad. Sci. Paris 199:337-340) for best uniform (L_infinity
minimax) polynomial approximation of continuous SLA & surge billing tariffs,
certified via de la Vallee-Poussin lower/upper error brackets and Chebyshev's
Alternation Theorem with zero external dependencies.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/remez` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/remez"
)

func main() {
	spec := remez.PresetRemezSpec("", "standalone-showcase")
	report, err := remez.SolveRemez(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type RemezCurveAudit`** — RemezCurveAudit records Remez exchange convergence, de la Vallee-Poussin optimality bracket, equioscillation alternation, and settled SLA billing USD for one tariff curve.
- **`type RemezCurveSpec`** — RemezCurveSpec defines one continuous non-polynomial SLA or cloud surge tariff curve on [A, B].
- **`type RemezFitResult`** — RemezFitResult holds the converged minimax Chebyshev polynomial and optimality certificates.
  - `func FitMinimaxPolynomial(fn func(float64) float64, a, b float64, n int) (RemezFitResult, error)` — FitMinimaxPolynomial computes the degree-n minimax polynomial approximation on [a, b] via Remez exchange.
- **`type RemezReport`** — RemezReport summarizes Remez (1934) Chebyshev equioscillation minimax polynomial billing certification.
  - `func SolveRemez(spec RemezSpec) (*RemezReport, error)` — SolveRemez executes Remez (1934) Chebyshev equioscillation exchange across all configured tariff curves.
- **`type RemezSpec`** — RemezSpec configures a multi-curve Remez minimax polynomial tariff settlement run.
  - `func PresetRemezSpec(preset, plannerName string) RemezSpec` — PresetRemezSpec returns deterministic FinOps minimax polynomial tariff presets for Remez (1934).

## Isolated Verification

```sh
cd primitives/remez && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
