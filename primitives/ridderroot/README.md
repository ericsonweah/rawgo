# `primitives/ridderroot` (`v0.1.0`)

Package `ridderroot` provides a standalone, 100% zero-third-party-dependency RawGo primitive (`github.com/ericsonweah/rawgo/primitives/ridderroot`).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/ridderroot` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/ridderroot"
)

func main() {
	spec := ridderroot.PresetRidderRootSpec("", "standalone-showcase")
	report, err := ridderroot.SolveRidderRootTariff(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type RidderChannelResult`** — RidderChannelResult records one channel's bracketed exponential-factor clearing equilibrium.
- **`type RidderRootReport`** — RidderRootReport summarizes Ridders' exponential-factor (p = sqrt(2) per eval) tariff clearing.
  - `func SolveRidderRootTariff(spec RidderRootSpec) (*RidderRootReport, error)` — SolveRidderRootTariff executes Ridders' exponential-factor false-position clearing across all tariff channels.
- **`type RidderRootSpec`** — RidderRootSpec configures Ridders' exponential-factor false-position tariff equilibrium optimizer.
  - `func PresetRidderRootSpec(preset, name string) RidderRootSpec` — PresetRidderRootSpec returns deterministic 4-pool tariff portfolios for Ridders' exponential-factor optimizer.
- **`type RidderTariffChannel`** — RidderTariffChannel defines one regional commitment pool cleared via Ridders' exponential-factor method.

## Isolated Verification

```sh
cd primitives/ridderroot && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
