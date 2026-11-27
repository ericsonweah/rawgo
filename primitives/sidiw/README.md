# `primitives/sidiw` (`v0.1.0`)

Package sidiw implements A. Sidi's Generalized Richardson W-Algorithm
Asymptotic Sequence Accelerator (544th standalone RawGo primitive, zero
external/sibling dependencies), grounded in A. Sidi (Journal of Computational
and Applied Mathematics 7(1):37-47, 1981; Mathematics of Computation
38(157):127-142, 1982; Practical Extrapolation Methods, Cambridge Univ.
Press, 2003).

Given partial sums A_n ~ S + omega_n * sum_{i>=0} beta_i * t_n^i with
nodes t_n = 1/(n + beta), Sidi's W-Algorithm propagates coupled Neville-type
divided-difference triangular arrays M^(j)_n and N^(j)_n:

  M^(0)_n = A_n / omega_n,                  N^(0)_n = 1 / omega_n
  M^(j)_n = (M^(j-1)_{n+1}-M^(j-1)_n)/(t_{n+j}-t_n)
  N^(j)_n = (N^(j-1)_{n+1}-N^(j-1)_n)/(t_{n+j}-t_n)
  W^(j)_n = M^(j)_n / N^(j)_n

certifying exact partition-of-unity barycentric weights and machine-precision
annihilation of exact k-panel Poincare asymptotic remainders.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/sidiw` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/sidiw"
)

func main() {
	spec := sidiw.PresetSidiWSpec("", "standalone-showcase")
	report, err := sidiw.SolveSidiW(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type SeriesSpec`** — SeriesSpec configures an asymptotic partial-sum sequence for Sidi's W-Algorithm.
- **`type SidiWReport`** — SidiWReport is the immutable mathematical certificate returned by SolveSidiW.
  - `func SolveSidiW(spec SidiWSpec) (*SidiWReport, error)` — SolveSidiW executes Sidi's W-Algorithm across all configured FinOps series and emits a SHA-256 certificate.
- **`type SidiWSeriesAudit`** — SidiWSeriesAudit stores per-series Sidi W-Algorithm extrapolation telemetry.
- **`type SidiWSpec`** — SidiWSpec configures a multi-series Sidi W-Algorithm FinOps horizon plan.
  - `func PresetSidiWSpec(preset, plannerName string) SidiWSpec` — PresetSidiWSpec returns deterministic FinOps asymptotic horizon extrapolation presets.

## Exported Functions

- `func AccelerateSidiW(partialSums []float64, remainderKind string, beta float64) (bestEst float64, bestOrder int, unityOK bool, err error)` — AccelerateSidiW runs Sidi's W-Algorithm on partialSums with auxiliary remainder kind ("alternating_delta" or "monotone_integral") and shift beta > 0.

## Isolated Verification

```sh
cd primitives/sidiw && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
