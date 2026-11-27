# `primitives/dpor` (`v0.1.0`)

Package dpor implements a zero-dependency Dynamic Partial-Order Reduction
(DPOR) & Mazurkiewicz Trace Concurrency Verifier (Flanagan & Godefroid).

It explores minimal representative Mazurkiewicz equivalence classes over
concurrent webhook/cache/lease threads using persistent sleep sets and
dynamic dependent-event backtrack injection, checking happens-before race
freedom and cache-origin linearizability without enumerating redundant
commutative interleavings.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/dpor` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/dpor"
)

func main() {
	spec := dpor.PresetConcurrencySpec("", "standalone-showcase")
	report, err := dpor.VerifyDPORConcurrency(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ConcurrencyReport`** — ConcurrencyReport summarizes DPOR state-space pruning and safety verification.
  - `func VerifyDPORConcurrency(spec ConcurrencySpec) (*ConcurrencyReport, error)` — VerifyDPORConcurrency explores Mazurkiewicz trace classes via sleep-set + dynamic backtrack DPOR and checks happens-before race & cache linearizability.
- **`type ConcurrencySpec`** — ConcurrencySpec configures a DPOR + Mazurkiewicz trace model-checking run.
  - `func PresetConcurrencySpec(preset, name string) ConcurrencySpec` — PresetConcurrencySpec builds one of three canonical edge/webhook/cache concurrency protocols.
- **`type Step`** — Step defines one atomic operation in a thread's sequential program.
- **`type ThreadProgram`** — ThreadProgram defines one concurrent actor's finite step sequence.
- **`type TraceClassSummary`** — TraceClassSummary records one explored maximal Mazurkiewicz equivalence class.

## Isolated Verification

```sh
cd primitives/dpor && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
