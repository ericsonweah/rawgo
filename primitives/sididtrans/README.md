# `primitives/sididtrans` (`v0.1.0`)

Package sididtrans implements Avram Sidi's Generalized Nonlinear Rational
d^(m)-Transformation for Oscillatory, Alternating & Power-Series Sequence
Acceleration (568th standalone RawGo primitive, zero external/sibling
dependencies), grounded in:
  - A. Sidi (Mathematics of Computation 33(145):315-326, 1979 — "Convergence
    Properties of Some Nonlinear Sequence Transformations")
  - A. Sidi (Practical Extrapolation Methods: Theory and Applications,
    Cambridge University Press, 2003, Chapter 6 — The d^(m)-Transformation).

Solves the exact multi-channel asymptotic collocation system for S = lim S_n:
  - d^(1): 1-channel logarithmic power-series basis omega_1(n) = (n+1)*Delta S_{n-1}
    (recovers monotone zeta(2), zeta(3) tails to high precision)
  - d^(2): 2-channel oscillatory / complex-conjugate difference basis
    (omega_1(n) = a_n, omega_2(n) = a_{n+1}) spanning sin/cos Fourier &
    mixed-phase Dirichlet tails sum_{j>=1} cos(j*theta)/j^2 where scalar
    Aitken Delta^2 and monotone 1-channel transforms stagnate!

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/sididtrans` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/sididtrans"
)

func main() {
	spec := sididtrans.PresetSidiDTransSpec("", "standalone-showcase")
	report, err := sididtrans.SolveSidiDTrans(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type AccelerationResult`** — AccelerationResult captures Sidi's d^(m) limit estimate and stability invariants.
  - `func Accelerate(partials []float64) (*AccelerationResult, error)` — Accelerate evaluates Sidi's d^(1) and d^(2) nonlinear rational transformations and selects the optimal asymptotic order m in {1, 2}.
  - `func AccelerateWithOrder(partials []float64, orderM int) (*AccelerationResult, error)` — AccelerateWithOrder evaluates Sidi's d^(m)-transformation with explicit orderM (0 = auto, 1 = d^(1), 2 = d^(2)).
- **`type SeriesSpec`** — SeriesSpec configures an asymptotic or oscillatory partial-sum sequence.
- **`type SidiDTransReport`** — SidiDTransReport is the immutable SHA-256 certificate returned by SolveSidiDTrans.
  - `func SolveSidiDTrans(spec SidiDTransSpec) (*SidiDTransReport, error)` — SolveSidiDTrans executes Sidi's d^(m)-transformation across all series in spec and emits a deterministic SHA-256 FinOps horizon certificate.
- **`type SidiDTransSeriesAudit`** — SidiDTransSeriesAudit stores per-series Sidi d^(m) vs Aitken Delta^2 telemetry.
- **`type SidiDTransSpec`** — SidiDTransSpec configures a multi-series Sidi d^(m) FinOps horizon plan.
  - `func PresetSidiDTransSpec(preset, plannerName string) SidiDTransSpec` — PresetSidiDTransSpec returns canonical Sidi d^(m) FinOps presets for RawGo /billing.

## Isolated Verification

```sh
cd primitives/sididtrans && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
