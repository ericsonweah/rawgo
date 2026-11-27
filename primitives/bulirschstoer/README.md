# `primitives/bulirschstoer` (`v0.1.0`)

Package bulirschstoer implements R. Bulirsch & J. Stoer's (Numerische Mathematik, 1964)
Neville-type diagonal rational interpolation & extrapolation recurrence for pole-free
SLA burst tariff curves (520th standalone RawGo primitive — 520-Primitive Milestone!).

Zero external dependencies; zero sibling RawGo primitive imports.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/bulirschstoer` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/bulirschstoer"
)

func main() {
	spec := bulirschstoer.PresetBulirschStoerSpec("", "standalone-showcase")
	report, err := bulirschstoer.SolveBulirschStoer(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type BSCurveAudit`** — BSCurveAudit records per-curve diagonal rational vs Neville polynomial accuracy and spend.
- **`type BSTariffCurveSpec`** — BSTariffCurveSpec configures one SLA burst tariff curve for diagonal rational extrapolation.
- **`type BulirschStoerReport`** — BulirschStoerReport summarizes a Bulirsch-Stoer (1964) diagonal rational tariff plan.
  - `func SolveBulirschStoer(spec BulirschStoerSpec) (*BulirschStoerReport, error)` — SolveBulirschStoer synthesizes Bulirsch-Stoer (1964) diagonal rational SLA tariff curves, benchmarks against Neville polynomial interpolation, and produces a SHA-256 receipt.
- **`type BulirschStoerSpec`** — BulirschStoerSpec configures a Bulirsch-Stoer (1964) rational SLA tariff settlement run.
  - `func PresetBulirschStoerSpec(preset, plannerName string) BulirschStoerSpec` — PresetBulirschStoerSpec returns optimal, budget-margin warn, and overcap tariff presets.
- **`type EvalResult`** — EvalResult holds one Bulirsch-Stoer diagonal rational tableau evaluation at query x.
  - `func EvalRational(xs, ys []float64, x float64) (EvalResult, error)` — EvalRational evaluates the Bulirsch-Stoer (1964) diagonal rational interpolant R_{0..n-1}(x) through distinct nodes (xs, ys) using the incremental C/D recurrence.

## Exported Functions

- `func EvalNevillePolynomial(xs, ys []float64, x float64) float64` — EvalNevillePolynomial evaluates Neville's classical polynomial tableau of degree n-1 for baseline comparison.

## Isolated Verification

```sh
cd primitives/bulirschstoer && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
