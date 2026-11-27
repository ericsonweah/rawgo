# `primitives/floaterhormann` (`v0.1.0`)

Package floaterhormann implements Michael S. Floater & Kai Hormann's (2007)
guaranteed pole-free barycentric rational interpolator ("Barycentric Rational
Interpolation with No Poles and High Rates of Approximation", Numerische
Mathematik 107:315-331), blending local degree-d Lagrange polynomials into a
strictly real-pole-free rational function of O(h^{d+1}) accuracy even on
equispaced Runge surge tariff tables with zero external dependencies.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/floaterhormann` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/floaterhormann"
)

func main() {
	spec := floaterhormann.PresetFloaterHormannSpec("", "standalone-showcase")
	report, err := floaterhormann.SolveFloaterHormann(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type FloaterHormannCurveAudit`** — FloaterHormannCurveAudit records pole-free certificates, Runge suppression, and settled USD for one curve.
- **`type FloaterHormannCurveSpec`** — FloaterHormannCurveSpec defines one SLA or surge billing curve sampled on N+1 equispaced nodes.
- **`type FloaterHormannReport`** — FloaterHormannReport summarizes Floater-Hormann (2007) pole-free rational billing certification.
  - `func SolveFloaterHormann(spec FloaterHormannSpec) (*FloaterHormannReport, error)` — SolveFloaterHormann evaluates Floater-Hormann (2007) pole-free rational tariff curves and certifies alternating weights, absence of real poles, and Runge suppression on equispaced tables.
- **`type FloaterHormannSpec`** — FloaterHormannSpec configures a multi-curve Floater-Hormann pole-free rational tariff run.
  - `func PresetFloaterHormannSpec(preset, plannerName string) FloaterHormannSpec` — PresetFloaterHormannSpec returns deterministic FinOps presets for Floater-Hormann (2007) pole-free rational tariffs.

## Exported Functions

- `func ComputeFloaterHormannWeights(nodes []float64, d int) ([]float64, error)` — ComputeFloaterHormannWeights computes exact barycentric rational weights w_0..w_N for arbitrary strictly increasing nodes x[0..N] and blending degree 0 <= d <= N, normalized to max|w_k| = 1.
- `func EvalBarycentric(nodes, values, weights []float64, x float64) float64` — EvalBarycentric evaluates sum(w_k f_k / (x - x_k)) / sum(w_k / (x - x_k)) with exact node short-circuiting.

## Isolated Verification

```sh
cd primitives/floaterhormann && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
