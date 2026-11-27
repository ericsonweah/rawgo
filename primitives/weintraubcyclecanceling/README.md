# `primitives/weintraubcyclecanceling` (`v0.1.0`)

Package weintraubcyclecanceling implements Andres Weintraub's
(Management Science 21(1):87-97, 1974) Assignment-Packed Most-Negative
Disjoint Residual Cycle-Canceling Minimum-Cost Flow Certifier
(614th standalone RawGo primitive, zero external or sibling dependencies).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/weintraubcyclecanceling` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/weintraubcyclecanceling"
)

func main() {
	spec := weintraubcyclecanceling.PresetWeintraubCycleSpec("", "standalone-showcase")
	report, err := weintraubcyclecanceling.CertifyWeintraubCycle(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ArcSpec`** — ArcSpec defines a directed capacitated arc with signed unit cost.
- **`type WeintraubCycleReport`** — WeintraubCycleReport summarizes primal feasibility, Hungarian disjoint cycle packings, and dual optimality.
  - `func CertifyWeintraubCycle(spec WeintraubCycleSpec) (*WeintraubCycleReport, error)` — CertifyWeintraubCycle solves the minimum-cost s-t flow problem via Weintraub's (1974) bipartite assignment negative-cycle packing and certifies Bellman-Ford dual complementary slackness.
- **`type WeintraubCycleSpec`** — WeintraubCycleSpec configures a Weintraub (1974) assignment-packed cycle-canceling run.
  - `func PresetWeintraubCycleSpec(preset, topologyName string) WeintraubCycleSpec` — PresetWeintraubCycleSpec returns deterministic optimal, warn, and breach presets for Wave 98 (614th).

## Isolated Verification

```sh
cd primitives/weintraubcyclecanceling && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
