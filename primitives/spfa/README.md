# `primitives/spfa` (`v0.1.0`)

Package spfa implements Duan's Shortest Path Faster Algorithm (SPFA) augmented
with Small-Label-First (SLF) and Large-Label-Last (LLL) deque scheduling,
predecessor-subtree negative-cycle witness extraction, and Bellman-Ford agreement.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/spfa` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/spfa"
)

func main() {
	spec := spfa.PresetSPFASpec("", "standalone-showcase")
	report, err := spfa.CertifySPFA(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type PeeringArc`** — PeeringArc defines a directed inter-POP peering edge with latency (or credit rebate) weight in ms.
- **`type SPFAReport`** — SPFAReport summarizes an SPFA SLF/LLL peering shortest-path & negative-cycle audit.
  - `func CertifySPFA(spec SPFASpec) (*SPFAReport, error)` — CertifySPFA executes SPFA with SLF + LLL deque ordering, detects negative cycles, and cross-checks Bellman-Ford.
- **`type SPFASpec`** — SPFASpec configures an SPFA SLF/LLL peering latency & negative-cycle certification run.
  - `func PresetSPFASpec(preset, fabricName string) SPFASpec` — PresetSPFASpec returns one of three deterministic 8-POP peering topologies.
- **`type SPFATargetRoute`** — SPFATargetRoute records the shortest peering route from SourcePOP to one destination POP.

## Isolated Verification

```sh
cd primitives/spfa && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
