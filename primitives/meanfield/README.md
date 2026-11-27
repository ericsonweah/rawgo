# `primitives/meanfield` (`v0.1.0`)

Package `meanfield` provides a standalone, 100% zero-third-party-dependency RawGo primitive (`github.com/ericsonweah/rawgo/primitives/meanfield`).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/meanfield` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/meanfield"
)

func main() {
	spec := meanfield.PresetMeanFieldSpec("", "standalone-showcase")
	report, err := meanfield.SolveMeanFieldEquilibrium(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type DensitySliceItem`** — DensitySliceItem summarizes the fleet utilization distribution m(x, t_k) at horizon checkpoint k.
- **`type MeanFieldReport`** — MeanFieldReport captures the coupled HJB-FP fixed-point residual, mass conservation, and herd metrics.
  - `func SolveMeanFieldEquilibrium(spec MeanFieldSpec) (*MeanFieldReport, error)` — SolveMeanFieldEquilibrium solves the coupled backward HJB + forward Fokker-Planck system via damped Mann iteration.
- **`type MeanFieldSpec`** — MeanFieldSpec configures a coupled backward HJB + forward Kolmogorov-Fokker-Planck fleet game.
  - `func PresetMeanFieldSpec(preset, fleetName string) MeanFieldSpec` — PresetMeanFieldSpec returns deterministic fleet autoscaling Mean-Field Game configurations.

## Isolated Verification

```sh
cd primitives/meanfield && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
