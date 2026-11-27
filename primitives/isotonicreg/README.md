# `primitives/isotonicreg` (`v0.1.0`)

Package isotonicreg implements Ayer, Brunk, Ewing, Reid & Silverman's (1955) /
Barlow et al.'s (1972) Exact O(n) Pool-Adjacent-Violators Algorithm (PAVA) for
monotone isotonic cone projection of telemetry anomaly & incident probability curves.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/isotonicreg` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/isotonicreg"
)

func main() {
	spec := isotonicreg.PresetIsotonicRegSpec("", "standalone-showcase")
	report, err := isotonicreg.CalibrateIsotonicPAVA(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CalibratedBinItem`** — CalibratedBinItem records raw vs PAVA-pooled monotone incident probabilities and block membership.
- **`type IsotonicBinInput`** — IsotonicBinInput defines one empirical telemetry load bucket and its raw incident rate.
- **`type IsotonicRegReport`** — IsotonicRegReport contains Moreau cone-orthogonality KKT proof, pooled block count, and tail incident verdict.
  - `func CalibrateIsotonicPAVA(spec IsotonicRegSpec) (*IsotonicRegReport, error)` — CalibrateIsotonicPAVA executes exact stack-based O(n) Pool-Adjacent-Violators monotone regression.
- **`type IsotonicRegSpec`** — IsotonicRegSpec configures an O(n) Pool-Adjacent-Violators calibration scan.
  - `func PresetIsotonicRegSpec(preset, calibratorName string) IsotonicRegSpec` — PresetIsotonicRegSpec returns one of three canonical 8-bin telemetry incident-rate calibration curves.

## Isolated Verification

```sh
cd primitives/isotonicreg && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
