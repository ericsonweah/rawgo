# `primitives/brezinskitheta` (`v0.1.0`)

Package brezinskitheta implements Claude Brezinski's
(C. R. Acad. Sci. Paris Sér. A 273:727–730, 1971; LNM 584, Springer, 1977)
nonlinear theta-algorithm second-difference lozenge sequence accelerator
— marking the HISTORIC 600th Standalone RawGo Primitive Milestone!

Whereas Wynn's epsilon-algorithm (Shanks transformation) stalls on logarithmically
convergent monotone series (where R_{n+1}/R_n -> 1), Brezinski's theta-algorithm
modifies the even columns with a second-difference relaxation factor:
  theta_{-1}^{(n)} = 0,   theta_0^{(n)} = S_n
  theta_{2k+1}^{(n)} = theta_{2k-1}^{(n+1)} + 1 / Delta theta_{2k}^{(n)}
  theta_{2k+2}^{(n)} = theta_{2k}^{(n+1)} + (Delta theta_{2k}^{(n+1)} * Delta theta_{2k+1}^{(n+1)}) / Delta^2 theta_{2k+1}^{(n)}
simultaneously annihilating BOTH exact geometric remainders S* + c*lambda^n AND
exact rational/logarithmic remainders S* + c/(n+1) in a single step without any
auxiliary remainder basis g_k(n).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/brezinskitheta` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/brezinskitheta"
)

func main() {
	spec := brezinskitheta.PresetBrezinskiThetaSpec("", "standalone-showcase")
	report, err := brezinskitheta.SolveBrezinskiTheta(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type BrezinskiThetaReport`** — BrezinskiThetaReport summarizes a certified Brezinski (1971) theta-algorithm FinOps plan (600th Milestone!).
  - `func SolveBrezinskiTheta(spec BrezinskiThetaSpec) (*BrezinskiThetaReport, error)` — SolveBrezinskiTheta executes Brezinski's (1971) nonlinear theta-algorithm across all FinOps channels.
- **`type BrezinskiThetaSpec`** — BrezinskiThetaSpec configures a Wave 94 (600th Milestone!) FinOps sequence-acceleration run.
  - `func PresetBrezinskiThetaSpec(preset, plannerName string) BrezinskiThetaSpec` — PresetBrezinskiThetaSpec builds canonical Wave 94 (600th Milestone!) FinOps series channels: Channel 1: Alternating Mercator/Leibniz-like commitment rebate series: 500 * ln(2) = $346.57359027997265 Channel 2: Monotone logarithmic Basel storage-amortization series: 420 * (pi^2 / 6) = $690.8723080760899 Total exact limit = $1,037.4458983560626!
- **`type ThetaChannelAudit`** — ThetaChannelAudit summarizes per-channel theta vs raw vs Wynn-epsilon convergence.
- **`type ThetaChannelSpec`** — ThetaChannelSpec defines one FinOps cost series channel accelerated via Brezinski's theta-algorithm.

## Exported Functions

- `func ExtrapolateBrezinskiTheta(sums []float64) (float64, int, error)` — ExtrapolateBrezinskiTheta accelerates partial sums S[0..N-1] using Brezinski's (1971) nonlinear theta-algorithm with translation-invariance stabilization (shifting by S[0] so decaying remainders retain full IEEE-754 mantissa precision). Returns (bestEvenEstimate, highestEvenOrder2K, evenColumnBestErrors).
- `func SolveThetaTwoDimOracle(sums []float64, targetEvenCol int) float64` — SolveThetaTwoDimOracle builds the full explicit 2D Brezinski theta table as an independent verification oracle against the rolling 1D lozenge implementation.
- `func SolveWynnEpsilonComparison(sums []float64) float64` — SolveWynnEpsilonComparison computes Wynn's standard epsilon_{2k} estimate on sums for direct quantitative comparison against Brezinski's theta_{2k} on logarithmic series.

## Isolated Verification

```sh
cd primitives/brezinskitheta && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
