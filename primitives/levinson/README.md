# `primitives/levinson` (`v0.1.0`)

Package `levinson` provides a standalone, 100% zero-third-party-dependency RawGo primitive (`github.com/ericsonweah/rawgo/primitives/levinson`).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/levinson` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/levinson"
)

func main() {
	spec := levinson.PresetLevinsonSpec("", "standalone-showcase")
	report, err := levinson.ScanLevinsonToeplitz(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type LevinsonOrderStageItem`** — LevinsonOrderStageItem reports PARCOR reflection k_m, AR coefficient a_m, and prediction variance E_m at order m.
- **`type LevinsonReport`** — LevinsonReport captures Levinson-Durbin Toeplitz Yule-Walker & Schur unit-disk stability certificates.
  - `func ScanLevinsonToeplitz(spec LevinsonSpec) (*LevinsonReport, error)` — ScanLevinsonToeplitz solves the p x p Toeplitz Yule-Walker system in O(p^2) via Durbin's recursion and audits Schur stability.
- **`type LevinsonSpec`** — LevinsonSpec configures O(p^2) Levinson-Durbin Toeplitz Yule-Walker AR(p) & Schur reflection stability analysis.
  - `func PresetLevinsonSpec(preset, scannerName string) LevinsonSpec` — PresetLevinsonSpec returns deterministic observability Toeplitz autocovariance presets.

## Isolated Verification

```sh
cd primitives/levinson && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
