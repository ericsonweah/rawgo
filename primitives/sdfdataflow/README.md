# `primitives/sdfdataflow` (`v0.1.0`)

Package sdfdataflow implements Lee & Messerschmitt (1987) Synchronous Dataflow (SDF)
topology balance-equation solving (Gamma * q = 0), minimal integer repetition vectors,
Periodic Admissible Sequential Schedule (PASS) construction, deadlock detection, and
minimum deadlock-free FIFO ring-buffer sizing for multi-rate telemetry pipelines.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/sdfdataflow` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/sdfdataflow"
)

func main() {
	spec := sdfdataflow.PresetSDFDataflowSpec("", "standalone-showcase")
	report, err := sdfdataflow.AnalyzeSDFDataflow(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type SDFActor`** — SDFActor defines one processing stage in the synchronous dataflow graph.
- **`type SDFActorRepetitionItem`** — SDFActorRepetitionItem summarizes one actor's minimal repetition count q_v per schedule period.
- **`type SDFChannel`** — SDFChannel defines a directed multi-rate FIFO arc Producer -> Consumer with initial tokens.
- **`type SDFChannelBufferItem`** — SDFChannelBufferItem summarizes one FIFO channel's token balance and peak ring-buffer capacity.
- **`type SDFDataflowReport`** — SDFDataflowReport contains exact balance-equation proofs, PASS schedule trace, and buffer sizes.
  - `func AnalyzeSDFDataflow(spec SDFDataflowSpec) (*SDFDataflowReport, error)` — AnalyzeSDFDataflow solves Gamma * q = 0 for the minimal integer repetition vector q, constructs a minimum-buffer PASS firing schedule, and verifies deadlock freedom & token conservation.
- **`type SDFDataflowSpec`** — SDFDataflowSpec configures an SDF pipeline consistency and buffer-sizing check.
  - `func PresetSDFDataflowSpec(preset, pipelineName string) SDFDataflowSpec` — PresetSDFDataflowSpec returns one of three canonical multi-rate observability SDF graphs.

## Isolated Verification

```sh
cd primitives/sdfdataflow && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
