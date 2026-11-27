# `primitives/lubkinw` (`v0.1.0`)

Package lubkinw implements Samuel Lubkin's Nonlinear W-Transformation
Three-Ratio Sequence Accelerator (556th standalone RawGo primitive, zero
external/sibling dependencies), grounded in S. Lubkin (Journal of Research
of the National Bureau of Standards 48(3):228-254, 1952 — "A Method of
Summing Infinite Series").

Given partial sums S_0, S_1, ..., S_{N-1} with differences d_n = S_{n+1}-S_n
and consecutive term ratios r_n = d_{n+1}/d_n, Lubkin's W-transformation:
  W_n = S_{n+1} - d_{n+1} * (1 - r_{n+1}) / (1 - 2*r_{n+1} + r_n*r_{n+1})
annihilates BOTH exact geometric remainders (r_n = rho) AND first-order
logarithmic power-law remainders (d_n ~ c*n^{-alpha}), and iterating W^{(k)}
accelerates logarithmic monotone (Basel zeta(2), Apery zeta(3)) and
alternating series far beyond Aitken's Delta^2 process.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/lubkinw` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/lubkinw"
)

func main() {
	spec := lubkinw.PresetLubkinWSpec("", "standalone-showcase")
	report, err := lubkinw.SolveLubkinW(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type LubkinWReport`** — LubkinWReport is the immutable SHA-256 certificate returned by SolveLubkinW.
  - `func SolveLubkinW(spec LubkinWSpec) (*LubkinWReport, error)` — SolveLubkinW executes Lubkin's W-transformation across all FinOps series and emits a SHA-256 certificate.
- **`type LubkinWSeriesAudit`** — LubkinWSeriesAudit captures per-series iterated Lubkin W^{(k)} vs Aitken Delta^2 telemetry.
- **`type LubkinWSpec`** — LubkinWSpec configures a multi-series Lubkin W-transformation FinOps horizon plan.
  - `func PresetLubkinWSpec(preset, plannerName string) LubkinWSpec` — PresetLubkinWSpec returns deterministic Lubkin W-transformation FinOps horizon presets.
- **`type SeriesSpec`** — SeriesSpec configures an asymptotic partial-sum sequence for Lubkin's W-transformation.

## Exported Functions

- `func AccelerateLubkinW(partialSums []float64) (estimate float64, selectedOrderK int, err error)` — AccelerateLubkinW computes iterated Lubkin W^{(k)} columns (each step consuming 3 terms: S_n, S_{n+1}, S_{n+2}, S_{n+3} -> W_n) and selects the minimum-Cauchy-residual column.

## Isolated Verification

```sh
cd primitives/lubkinw && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
