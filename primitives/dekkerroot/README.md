# `primitives/dekkerroot` (`v0.1.0`)

Package `dekkerroot` provides a standalone, 100% zero-third-party-dependency RawGo primitive (`github.com/ericsonweah/rawgo/primitives/dekkerroot`).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/dekkerroot` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/dekkerroot"
)

func main() {
	spec := dekkerroot.PresetDekkerRootSpec("", "standalone-showcase")
	report, err := dekkerroot.SolveDekkerRootTariff(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type DekkerChannelResult`** — DekkerChannelResult records one channel's Dekker contrapoint clearing root and step breakdown.
- **`type DekkerRootReport`** — DekkerRootReport summarizes Dekker's contrapoint secant-bisection tariff equilibrium optimization.
  - `func SolveDekkerRootTariff(spec DekkerRootSpec) (*DekkerRootReport, error)` — SolveDekkerRootTariff executes Theodorus Dekker's (1969) contrapoint secant-bisection method across all channels.
- **`type DekkerRootSpec`** — DekkerRootSpec configures Dekker's (1969) contrapoint secant-bisection tariff equilibrium optimizer.
  - `func PresetDekkerRootSpec(preset, name string) DekkerRootSpec` — PresetDekkerRootSpec returns deterministic 4-pool tariff portfolios for Dekker's contrapoint optimizer.
- **`type DekkerTariffChannel`** — DekkerTariffChannel defines one regional commitment pool cleared via Dekker's contrapoint secant-bisection method.

## Isolated Verification

```sh
cd primitives/dekkerroot && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
