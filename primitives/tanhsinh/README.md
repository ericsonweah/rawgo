# `primitives/tanhsinh` (`v0.1.0`)

Package tanhsinh implements Takahasi & Mori's (Publ. RIMS 1974)
Double-Exponential (tanh-sinh) quadrature with cancellation-free endpoint
offset evaluation and nested h -> h/2 error control using 100% Go standard library.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/tanhsinh` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/tanhsinh"
)

func main() {
	spec := tanhsinh.PresetTanhSinhSpec("", "standalone-showcase")
	report, err := tanhsinh.SolveTanhSinh(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type OffsetIntegrand`** — OffsetIntegrand receives cancellation-free distances (dxLeft = t - a, dxRight = b - t) and t.
- **`type TanhSinhPoolResult`** — TanhSinhPoolResult captures per-pool nested tanh-sinh quadrature and analytic error metrics.
- **`type TanhSinhPoolSpec`** — TanhSinhPoolSpec models a continuous SLA tariff with cold-start inverse-root burst singularity: r(t) = BaseRate + HarmonicAmp*cos(HarmonicFreq*t/T) + ColdStartBurst / (2*sqrt(t + SingularityShift))
- **`type TanhSinhReport`** — TanhSinhReport certifies double-exponential endpoint-singularity quadrature and SLA settlement.
  - `func SolveTanhSinh(spec TanhSinhSpec) (*TanhSinhReport, error)` — SolveTanhSinh executes nested Takahasi-Mori quadrature and certifies exact endpoint-singularity parity.
- **`type TanhSinhSpec`** — TanhSinhSpec configures a multi-pool Takahasi-Mori Double-Exponential SLA settlement.
  - `func PresetTanhSinhSpec(preset, integratorName string) TanhSinhSpec` — PresetTanhSinhSpec returns deterministic Takahasi-Mori SLA tariff scenarios.

## Exported Functions

- `func IntegrateTanhSinhNested(fn OffsetIntegrand, a, b float64) (fineIntegral, estErr float64, nestedEvals, unsharedEvals int)` — IntegrateTanhSinhNested integrates fn over [a, b] using nested Takahasi-Mori step-halving (coarse step h = 0.25 embedded inside fine step h/2 = 0.125 over u in [-3.5, 3.5]), reusing all coarse evaluations on the even indices of the fine grid.

## Isolated Verification

```sh
cd primitives/tanhsinh && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
