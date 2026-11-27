# `primitives/levinutransform` (`v0.1.0`)

Package levinutransform implements D. Levin & A. Sidi's Generalized d^(m)-
Transformation Multi-Difference Nonlinear Sequence Accelerator (548th
standalone RawGo primitive, zero external/sibling dependencies), grounded in
D. Levin & A. Sidi (Appl. Math. Comput. 9(4):175-215, 1981 — "Two New Classes
of Nonlinear Transformations for Accelerating the Convergence of Infinite
Integrals and Series").

For sequences satisfying linear difference-type asymptotic expansions
  A_n ~ S + sum_{r=1}^m (n+beta)^alpha_r * Delta^r A_n * sum_{i=0}^{k-1} c_{r,i} / (n+beta)^i,
the Levin-Sidi d^(m)-Transformation solves exact scaled partial-pivoting
collocation systems to annihilate all m*k coupled remainder components
simultaneously while preserving exact affine partition-of-unity weights.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/levinutransform` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/levinutransform"
)

func main() {
	spec := levinutransform.PresetLevinUTransformSpec("", "standalone-showcase")
	report, err := levinutransform.SolveLevinUTransform(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type LevinUTransformReport`** — LevinUTransformReport is the immutable SHA-256 certificate returned by SolveLevinUTransform.
  - `func SolveLevinUTransform(spec LevinUTransformSpec) (*LevinUTransformReport, error)` — SolveLevinUTransform executes Levin-Sidi d^(m) across all configured FinOps series and emits a SHA-256 certificate.
- **`type LevinUTransformSeriesAudit`** — LevinUTransformSeriesAudit stores per-series d^(m)-transformation telemetry.
- **`type LevinUTransformSpec`** — LevinUTransformSpec configures a multi-series Levin-Sidi d^(m) FinOps horizon plan.
  - `func PresetLevinUTransformSpec(preset, plannerName string) LevinUTransformSpec` — PresetLevinUTransformSpec returns deterministic Levin-Sidi d^(m) FinOps horizon presets.
- **`type SeriesSpec`** — SeriesSpec configures an asymptotic partial-sum sequence for the Levin-Sidi d^(m) transform.

## Exported Functions

- `func AccelerateLevinDm(partialSums []float64, diffOrder int, remainderMode string, beta float64) (bestEst float64, bestK int, unityOK bool, err error)` — AccelerateLevinDm executes the Levin-Sidi d^(m)-Transformation (m in {1, 2}) on partialSums. It solves the collocation system for S and the m*k asymptotic coefficients at trailing windows, verifying exact affine partition-of-unity by also solving with RHS == [1, ..., 1]^T.

## Isolated Verification

```sh
cd primitives/levinutransform && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
