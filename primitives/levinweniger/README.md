# `primitives/levinweniger` (`v0.1.0`)

Package levinweniger implements D. Levin (Int. J. Comput. Math. B3:371-388, 1973) &
E. J. Weniger's (Comput. Phys. Rep. 10(5-6):189-371, 1989, Sec. 7.3) Factorial-Remainder
Nonlinear delta-Transformation & Subdiagonal Error-Control FinOps Tail-Series Accelerator
as RawGo's 588th standalone zero-dependency primitive.

Key mathematical guarantees verified on every run:
 1. Weniger delta-Recurrence (Eq. 7.3-9): Given partial sums s_0, s_1, ..., s_K and
    first-difference remainder estimates omega_m = s_{m+1} - s_m, Weniger's backward
    numerator/denominator recursion eliminates factorial/power asymptotic remainders in
    O(K^2) floating-point operations.
 2. Machine-Precision Acceleration: Accelerates slowly converging O(1/k) alternating
    FinOps rebate/amortization tails from O(10^-2) raw partial-sum error down to < 10^-12
    absolute dollar error (> 10^9x precision gain over raw partial sums of equal length).
 3. Subdiagonal Error Enclosure: |S_K^(0) - S_{K-1}^(0)| + IEEE-754 rounding floor
    reliably encloses |S_K^(0) - S_exact|.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/levinweniger` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/levinweniger"
)

func main() {
	spec := levinweniger.PresetLevinWenigerSpec("", "standalone-showcase")
	report, err := levinweniger.SolveLevinWeniger(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ChannelSeriesAudit`** — ChannelSeriesAudit records per-channel Weniger delta-acceleration vs raw partial sums.
- **`type LevinWenigerReport`** — LevinWenigerReport summarizes a Wave 91 (588th) Weniger delta-transformation FinOps plan.
  - `func SolveLevinWeniger(spec LevinWenigerSpec) (*LevinWenigerReport, error)` — SolveLevinWeniger executes Weniger's factorial-remainder delta-transformation across spec.
- **`type LevinWenigerSpec`** — LevinWenigerSpec configures a Wave 91 (588th) Weniger delta-transformation FinOps run.
  - `func PresetLevinWenigerSpec(preset, plannerName string) LevinWenigerSpec` — PresetLevinWenigerSpec returns one of the canonical Wave 91 (588th) FinOps presets.
- **`type SeriesChannel`** — SeriesChannel configures one slowly converging FinOps reserve/discount tail series.

## Exported Functions

- `func WenigerDeltaTransform(partialSums []float64, orderK int, beta float64) (accelK float64, accelPrev float64, cells int, err error)` — WenigerDeltaTransform computes Weniger's nonlinear delta-transformation S_K^(0) and S_{K-1}^(0) from partial sums s[0..K+1] (where delta_m = s[m+1] - s[m]) with shift parameter beta > 0.

## Isolated Verification

```sh
cd primitives/levinweniger && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
