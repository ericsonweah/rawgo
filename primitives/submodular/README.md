# `primitives/submodular` (`v0.1.0`)

Package `submodular` provides a standalone, 100% zero-third-party-dependency RawGo primitive (`github.com/ericsonweah/rawgo/primitives/submodular`).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/submodular` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/submodular"
)

func main() {
	spec := submodular.PresetSubmodularSpec("", "standalone-showcase")
	report, err := submodular.OptimizeSubmodularPlacement(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ProbeCandidate`** — ProbeCandidate defines one candidate eBPF/OpenTelemetry probe tap point over M failure modes.
- **`type SelectedProbeStep`** — SelectedProbeStep records one Minoux lazy-greedy sensor selection and its marginal gain.
- **`type SubmodularReport`** — SubmodularReport captures lazy-greedy sensor placement, online Leskovec bound, curvature, and exact OPT ratio.
  - `func OptimizeSubmodularPlacement(spec SubmodularSpec) (*SubmodularReport, error)` — OptimizeSubmodularPlacement runs Minoux Accelerated Lazy-Greedy maximization, computes the online Leskovec dual upper bound and total curvature c, and verifies exact brute-force OPT when |V| <= 12.
- **`type SubmodularSpec`** — SubmodularSpec configures a cardinality-constrained monotone submodular sensor placement problem.
  - `func PresetSubmodularSpec(preset, meshName string) SubmodularSpec` — PresetSubmodularSpec returns deterministic 8-candidate, 8-failure-mode observability placement regimes.

## Isolated Verification

```sh
cd primitives/submodular && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
