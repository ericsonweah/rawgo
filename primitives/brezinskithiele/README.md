# `primitives/brezinskithiele` (`v0.1.0`)

Package brezinskithiele implements C. Brezinski's
(Padé-Type Approximation and General Orthogonal Polynomials, Birkhäuser, 1980 /
Accélération de la Convergence en Analyse Numérique, Springer LNM 584, 1977)
Thiele Reciprocal-Difference Rational Continued-Fraction Extrapolator
(572nd standalone RawGo primitive).

Zero external or sibling RawGo dependencies.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/brezinskithiele` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/brezinskithiele"
)

func main() {
	spec := brezinskithiele.PresetBrezinskiThieleSpec("", "standalone-showcase")
	report, err := brezinskithiele.SolveBrezinskiThiele(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type BrezinskiThieleReport`** — BrezinskiThieleReport summarizes a certified Wave 87 (572nd) Thiele rational FinOps plan.
  - `func CertifyFinOpsThieleHorizon(preset string) (*BrezinskiThieleReport, error)` — CertifyFinOpsThieleHorizon solves a preset FinOps horizon plan via Brezinski-Thiele (572nd).
  - `func SolveBrezinskiThiele(spec BrezinskiThieleSpec) (*BrezinskiThieleReport, error)` — SolveBrezinskiThiele executes Brezinski's (1980) Thiele reciprocal-difference continued-fraction extrapolator.
- **`type BrezinskiThieleSpec`** — BrezinskiThieleSpec configures a Wave 87 (572nd) Thiele reciprocal-difference extrapolation plan.
  - `func PresetBrezinskiThieleSpec(preset, plannerName string) BrezinskiThieleSpec` — PresetBrezinskiThieleSpec returns canonical deterministic presets for Wave 87 (572nd).
- **`type CostSeriesChannel`** — CostSeriesChannel describes a slowly converging FinOps partial-sum horizon channel.
- **`type ThieleChannelAudit`** — ThieleChannelAudit captures per-channel Thiele continued-fraction vs Aitken & raw accuracy.

## Isolated Verification

```sh
cd primitives/brezinskithiele && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
