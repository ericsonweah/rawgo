# `primitives/stoerneville` (`v0.1.0`)

Package stoerneville implements J. Stoer & R. Bulirsch's
(Introduction to Numerical Analysis, Springer, Section 3.4) Neville-Aitken Divided-Difference
h^2-Step-Size Polynomial Extrapolation Quadrature & Subdiagonal Asymptotic Error Controller
(584th standalone RawGo primitive).

Zero external or sibling RawGo dependencies.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/stoerneville` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/stoerneville"
)

func main() {
	spec := stoerneville.PresetStoerNevilleSpec("", "standalone-showcase")
	report, err := stoerneville.SolveStoerNeville(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type IntensityCurve`** — IntensityCurve specifies a continuous FinOps billing-rate curve I(t) integrated over [0, SpanT].
- **`type NevilleChannelAudit`** — NevilleChannelAudit captures per-channel Stoer-Neville quadrature accuracy & subdiagonal error-control invariants.
- **`type StoerNevilleReport`** — StoerNevilleReport summarizes a certified Wave 90 (584th) Stoer-Neville FinOps quadrature plan.
  - `func SolveStoerNeville(spec StoerNevilleSpec) (*StoerNevilleReport, error)` — SolveStoerNeville executes Wave 90 (584th) Stoer-Bulirsch Neville-Aitken h^2 quadrature certification.
- **`type StoerNevilleSpec`** — StoerNevilleSpec configures a Wave 90 (584th) Neville-Aitken h^2 quadrature FinOps plan.
  - `func PresetStoerNevilleSpec(preset, plannerName string) StoerNevilleSpec` — PresetStoerNevilleSpec returns canonical deterministic presets for Wave 90 (584th).

## Isolated Verification

```sh
cd primitives/stoerneville && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
