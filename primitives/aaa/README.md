# `primitives/aaa` (`v0.1.0`)

Package aaa implements Yuji Nakatsukasa, Olivier Sete & Lloyd N. Trefethen's
(2018) Adaptive Antoulas-Anderson (AAA) rational approximation algorithm
("The AAA Algorithm for Rational Approximation", SIAM Journal on Scientific
Computing 40(3):A1494-A1522), combining greedy support-point selection with
Householder-QR + two-sided Kogbetliantz Loewner-SVD barycentric weight
computation with zero external dependencies.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/aaa` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/aaa"
)

func main() {
	spec := aaa.PresetAAASpec("", "standalone-showcase")
	report, err := aaa.SolveAAA(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type AAAApproximant`** — AAAApproximant holds the learned support points, values, and Loewner-SVD barycentric weights.
  - `func FitAAA(z, f []float64, maxSupport int, relTol float64) (*AAAApproximant, error)` — FitAAA executes Nakatsukasa-Sete-Trefethen's (2018) greedy AAA algorithm on (Z, F).
  - `func (ap *AAAApproximant) Eval(x float64) float64` — Eval evaluates the AAA barycentric rational function r(x) with exact removable-singularity clamping.
- **`type AAACurveAudit`** — AAACurveAudit records greedy Loewner-SVD rational convergence and settled spend for one curve.
- **`type AAACurveSpec`** — AAACurveSpec defines one steep or near-singular SLA tariff curve approximated via AAA.
- **`type AAAReport`** — AAAReport summarizes Nakatsukasa-Sete-Trefethen (2018) AAA rational billing certification.
  - `func SolveAAA(spec AAASpec) (*AAAReport, error)` — SolveAAA executes Nakatsukasa-Sete-Trefethen (2018) AAA rational approximation across all SLA curves.
- **`type AAASpec`** — AAASpec configures a multi-curve AAA barycentric rational tariff settlement run.
  - `func PresetAAASpec(preset, plannerName string) AAASpec` — PresetAAASpec returns deterministic FinOps presets for Nakatsukasa-Sete-Trefethen (2018) AAA rational billing.

## Isolated Verification

```sh
cd primitives/aaa && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
