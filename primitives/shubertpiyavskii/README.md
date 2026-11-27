# `primitives/shubertpiyavskii` (`v0.1.0`)

Package shubertpiyavskii implements the Shubert (1972) / Piyavskii (1972)
global Lipschitz sawtooth-minorant optimization algorithm for non-convex
multi-modal enterprise cloud discount-cliff tariffs, certifying exact global
lower bounds B_lower <= f* <= f_best while escaping deceptive local minima.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/shubertpiyavskii` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/shubertpiyavskii"
)

func main() {
	spec := shubertpiyavskii.PresetShubertPiyavskiiSpec("", "standalone-showcase")
	report, err := shubertpiyavskii.SolveShubertPiyavskii(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ShubertChannelResult`** — ShubertChannelResult captures one channel's global minimizer, sawtooth minorant bound, and local-trap savings.
- **`type ShubertChannelSpec`** — ShubertChannelSpec defines one non-convex multi-modal cloud commitment tariff on [DomainA, DomainB].
- **`type ShubertPiyavskiiReport`** — ShubertPiyavskiiReport contains the machine-checkable global Lipschitz sawtooth certificate.
  - `func SolveShubertPiyavskii(spec ShubertPiyavskiiSpec) (*ShubertPiyavskiiReport, error)` — SolveShubertPiyavskii executes Shubert-Piyavskii sawtooth minorant global Lipschitz optimization across all channels and certifies global lower and upper bounds.
- **`type ShubertPiyavskiiSpec`** — ShubertPiyavskiiSpec defines a multi-channel global Lipschitz tariff optimization run.
  - `func PresetShubertPiyavskiiSpec(preset, solverName string) ShubertPiyavskiiSpec` — PresetShubertPiyavskiiSpec returns deterministic non-convex multi-modal enterprise rebate portfolios.

## Isolated Verification

```sh
cd primitives/shubertpiyavskii && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
