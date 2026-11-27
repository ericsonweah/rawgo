# `primitives/neldermead` (`v0.1.0`)

Package `neldermead` provides a standalone, 100% zero-third-party-dependency RawGo primitive (`github.com/ericsonweah/rawgo/primitives/neldermead`).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/neldermead` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/neldermead"
)

func main() {
	spec := neldermead.PresetNelderMeadSpec("", "standalone-showcase")
	report, err := neldermead.OptimizeNelderMeadTuner(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type NelderMeadReport`** — NelderMeadReport captures Nelder-Mead simplex reflection-contraction & compass stationarity certificates.
  - `func OptimizeNelderMeadTuner(spec NelderMeadSpec) (*NelderMeadReport, error)` — OptimizeNelderMeadTuner runs Lagarias-Reeds-Wright-Wright Nelder-Mead with a 2n positive-spanning compass audit.
- **`type NelderMeadSpec`** — NelderMeadSpec configures Lagarias-Reeds-Wright-Wright Nelder-Mead derivative-free polytope optimization.
  - `func PresetNelderMeadSpec(preset, tunerName string) NelderMeadSpec` — PresetNelderMeadSpec returns deterministic derivative-free black-box autoscaler & spend tuning presets.
- **`type TunedKnobAllocation`** — TunedKnobAllocation reports optimal Nelder-Mead vertex coordinates and spend for one knob.
- **`type TuningKnobSpec`** — TuningKnobSpec configures one continuous/stepped autoscaler & pricing knob x_j in [LowerBound, UpperBound].

## Isolated Verification

```sh
cd primitives/neldermead && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
