# `primitives/brent` (`v0.1.0`)

Package `brent` provides a standalone, 100% zero-third-party-dependency RawGo primitive (`github.com/ericsonweah/rawgo/primitives/brent`).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/brent` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/brent"
)

func main() {
	spec := brent.PresetBrentSpec("", "standalone-showcase")
	report, err := brent.SolveBrentEquilibrium(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type BrentChannelItem`** — BrentChannelItem reports Brent 1D minimizer x*, Dekker-Brent break-even root, and parabolic vs golden step counts.
- **`type BrentReport`** — BrentReport captures Brent parabolic-golden minimization and Dekker-Brent Zeroin certificates.
  - `func SolveBrentEquilibrium(spec BrentSpec) (*BrentReport, error)` — SolveBrentEquilibrium executes Brent's 1973 safeguarded parabolic-golden 1D minimizer + Dekker-Brent Zeroin root solver across channels.
- **`type BrentSpec`** — BrentSpec configures Brent safeguarded parabolic-golden minimization and Dekker-Brent Zeroin equilibrium solving.
  - `func PresetBrentSpec(preset, solverName string) BrentSpec` — PresetBrentSpec returns deterministic Brent parabolic-golden & Dekker-Brent equilibrium cloud spend presets.
- **`type BrentTierChannelSpec`** — BrentTierChannelSpec defines one cloud commitment channel optimized via Brent parabolic-golden 1D minimization + Dekker-Brent break-even root finding.

## Isolated Verification

```sh
cd primitives/brent && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
