# `primitives/brezinskiepsilon` (`v0.1.0`)

Package brezinskiepsilon implements P. Wynn (Math. Comp. 16:301-308, 1962) &
C. Brezinski's (Numer. Math. 17:199-205, 1971 / Extrapolation Methods: Theory and Practice,
North-Holland, 1991) Samelson-Inverse Coupled Vector Epsilon-Algorithm
(576th standalone RawGo primitive).

Zero external or sibling RawGo dependencies.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/brezinskiepsilon` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/brezinskiepsilon"
)

func main() {
	spec := brezinskiepsilon.PresetBrezinskiEpsilonSpec("", "standalone-showcase")
	report, err := brezinskiepsilon.SolveBrezinskiEpsilon(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type BrezinskiEpsilonReport`** — BrezinskiEpsilonReport summarizes a certified Wave 88 (576th) coupled vector epsilon FinOps plan.
  - `func CertifyPreset(preset string) (*BrezinskiEpsilonReport, error)` — CertifyPreset evaluates SolveBrezinskiEpsilon on the named canonical preset.
  - `func SolveBrezinskiEpsilon(spec BrezinskiEpsilonSpec) (*BrezinskiEpsilonReport, error)` — SolveBrezinskiEpsilon executes and certifies a Wave 88 (576th) Samelson-inverse vector epsilon FinOps plan.
- **`type BrezinskiEpsilonSpec`** — BrezinskiEpsilonSpec configures a Wave 88 (576th) Samelson-inverse vector epsilon extrapolation plan.
  - `func PresetBrezinskiEpsilonSpec(preset, plannerName string) BrezinskiEpsilonSpec` — PresetBrezinskiEpsilonSpec returns canonical deterministic presets for Wave 88 (576th).
- **`type CoupledVectorChannel`** — CoupledVectorChannel describes one coordinate of a D-dimensional coupled FinOps partial-sum sequence.
- **`type EpsilonChannelAudit`** — EpsilonChannelAudit captures per-channel accuracy of the coupled Samelson vector epsilon limit vs scalar Aitken & raw.

## Exported Functions

- `func ExtrapolateCoupledVectorSequence(seq [][]float64) (bestVec []float64, bestOrder2M, inversions int, involAllOK bool)` — ExtrapolateCoupledVectorSequence applies Wynn-Brezinski's Samelson-Inverse Vector Epsilon-Algorithm to a sequence seq[0..N-1] of vectors in R^D:

## Isolated Verification

```sh
cd primitives/brezinskiepsilon && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
