# `primitives/birkhoffvon` (`v0.1.0`)

Package birkhoffvon implements Garrett Birkhoff's (1946) & John von Neumann's (1953)
Exact Doubly-Stochastic Permutation Decomposition Theorem (with von Neumann Slack
Augmentation and Hall Bipartite Matching Peeling) for conflict-free CLOS/crossbar scheduling.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/birkhoffvon` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/birkhoffvon"
)

func main() {
	spec := birkhoffvon.PresetBirkhoffSwitchSpec("", "standalone-showcase")
	report, err := birkhoffvon.DecomposeBirkhoffSwitch(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type BirkhoffSwitchReport`** — BirkhoffSwitchReport contains the exact convex combination sum_k alpha_k P_k = S and guard-band capacity analysis.
  - `func DecomposeBirkhoffSwitch(spec BirkhoffSwitchSpec) (*BirkhoffSwitchReport, error)` — DecomposeBirkhoffSwitch executes von Neumann doubly-stochastic completion and Birkhoff bipartite matching peeling.
- **`type BirkhoffSwitchSpec`** — BirkhoffSwitchSpec configures an n x n crossbar packet-switch decomposition.
  - `func PresetBirkhoffSwitchSpec(preset, switchName string) BirkhoffSwitchSpec` — PresetBirkhoffSwitchSpec returns one of three canonical 4x4 100-Gbps crossbar traffic matrices.
- **`type PermutationSlotItem`** — PermutationSlotItem represents one conflict-free crossbar matching P_k and its time-share alpha_k.

## Isolated Verification

```sh
cd primitives/birkhoffvon && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
