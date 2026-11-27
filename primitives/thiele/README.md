# `primitives/thiele` (`v0.1.0`)

Package thiele implements T. N. Thiele's (1909) reciprocal-difference continued-fraction
rational interpolation primitive (Interpolationsrechnung, Teubner, 1909), pairing
greedy residual-maximizing pivot ordering with Wallis-Euler forward continuant evaluation
and dense denominator sign-invariance pole certification for SLA tariff settlement.

Zero external or sibling RawGo dependencies.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/thiele` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/thiele"
)

func main() {
	spec := thiele.PresetThieleSpec("", "standalone-showcase")
	report, err := thiele.SolveThiele(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ContinuedFraction`** — ContinuedFraction holds ordered Thiele support nodes z[0..k-1] and inverted differences a[0..k-1].
  - `func FitGreedyThiele(xs, ys []float64, maxOrder int, tol float64) (*ContinuedFraction, error)` — FitGreedyThiele builds a greedy adaptive Thiele continued fraction up to maxOrder or residual tolerance tol, guarding against zero reciprocal-difference denominators.
  - `func (cf *ContinuedFraction) EvalBackward(x float64) float64` — EvalBackward evaluates R(x) via standard backward continued-fraction recurrence.
  - `func (cf *ContinuedFraction) EvalWallis(x float64) (val, normAbsDenom float64)` — EvalWallis evaluates R(x) = P_{k-1}(x) / Q_{k-1}(x) via Wallis-Euler forward continuants, returning R(x) and the normalized denominator |Q_{k-1}(x)| / max(|P_{k-1}(x)|, |Q_{k-1}(x)|, 1).
- **`type ThieleCurveAudit`** — ThieleCurveAudit captures per-curve continued-fraction accuracy, pole safety, and spend.
- **`type ThieleCurveSpec`** — ThieleCurveSpec configures one tariff curve for continued-fraction rational settlement.
- **`type ThieleReport`** — ThieleReport holds the cryptographic proof and financial settlement metrics for Thiele (1909).
  - `func SolveThiele(spec ThieleSpec) (*ThieleReport, error)` — SolveThiele executes Thiele (1909) continued-fraction tariff interpolation and certifies exact support interpolation, Wallis-Euler continuant parity, and pole-free denominators.
- **`type ThieleSpec`** — ThieleSpec configures a Thiele continued-fraction billing settlement run.
  - `func PresetThieleSpec(preset, plannerName string) ThieleSpec` — PresetThieleSpec returns deterministic presets for optimal, margin-warn, and overcap tariff windows.

## Isolated Verification

```sh
cd primitives/thiele && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
