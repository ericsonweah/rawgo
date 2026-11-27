# `primitives/suffixautomaton` (`v0.1.0`)

Package suffixautomaton implements Blumer et al. (1985, TCS 40:31-55) &
Crochemore's (1986) linear-time O(N) Suffix Automaton (minimal Directed Acyclic
Word Graph, <= 2N-1 states and <= 3N-4 transitions) with suffix-link endpos
cardinality propagation and exact distinct-substring factor indexing.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/suffixautomaton` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/suffixautomaton"
)

func main() {
	spec := suffixautomaton.PresetSuffixAutomatonSpec("", "standalone-showcase")
	report, err := suffixautomaton.ScanSuffixAutomaton(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type SAMFactorQuery`** — SAMFactorQuery defines one telemetry factor queried in O(|P|) over the Suffix Automaton.
- **`type SAMFactorStat`** — SAMFactorStat summarizes O(|P|) DAWG lookup and endpos occurrence counts for one factor.
- **`type SuffixAutomatonReport`** — SuffixAutomatonReport summarizes a Blumer-Crochemore Suffix Automaton telemetry scan.
  - `func ScanSuffixAutomaton(spec SuffixAutomatonSpec) (*SuffixAutomatonReport, error)` — ScanSuffixAutomaton builds the online Blumer-Crochemore DAWG and executes O(|P|) factor queries.
- **`type SuffixAutomatonSpec`** — SuffixAutomatonSpec configures a Blumer-Crochemore Suffix Automaton (DAWG) scan.
  - `func PresetSuffixAutomatonSpec(preset, indexName string) SuffixAutomatonSpec` — PresetSuffixAutomatonSpec returns one of three deterministic Suffix Automaton telemetry windows.

## Isolated Verification

```sh
cd primitives/suffixautomaton && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
