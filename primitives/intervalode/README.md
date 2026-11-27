# `primitives/intervalode` (`v0.1.0`)

Package intervalode implements Lohner's QR-Preconditioned Parallelotope and
Validated Picard-Lindelof Interval Taylor-Model ODE Flowpipe Encloser for
nonlinear continuous-time host electro-thermal and voltage-droop transients,
guaranteeing rigorous continuous-time safety tubes while suppressing Moore's wrapping effect.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/intervalode` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/intervalode"
)

func main() {
	spec := intervalode.PresetIntervalODESpec("", "standalone-showcase")
	report, err := intervalode.VerifyIntervalODEFlowpipe(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ChannelTubeAudit`** — ChannelTubeAudit summarizes the validated continuous-time flowpipe envelope on one state axis.
- **`type FlowpipeSliceItem`** — FlowpipeSliceItem records sampled time-tube intervals along the integration horizon.
- **`type Interval`** — Interval represents a closed real interval [Lo, Hi] with outward rounding inflation.
- **`type IntervalODEReport`** — IntervalODEReport contains the Picard-Lindelof existence certificate and Lohner QR flowpipe bounds.
  - `func VerifyIntervalODEFlowpipe(spec IntervalODESpec) (*IntervalODEReport, error)` — VerifyIntervalODEFlowpipe propagates validated Picard-Lindelof enclosures and Lohner QR parallelotopes.
- **`type IntervalODESpec`** — IntervalODESpec configures a 3-state nonlinear host electro-thermal ODE flowpipe integration. State vector x = [die_temp_c, vrm_temp_c, rail_droop_mv].
  - `func PresetIntervalODESpec(preset, modelName string) IntervalODESpec` — PresetIntervalODESpec returns one of three canonical nonlinear electro-thermal ODE regimes.

## Isolated Verification

```sh
cd primitives/intervalode && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
