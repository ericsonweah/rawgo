# `primitives/floydcycle` (`v0.1.0`)

Package floydcycle implements Floyd's tortoise-and-hare and Brent's power-of-two
teleportation O(1)-space cycle-finding certifiers for deterministic supervision
state-transition automata, extracting exact transient tail mu and fundamental period lambda.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/floydcycle` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/floydcycle"
)

func main() {
	spec := floydcycle.PresetFloydCycleSpec("", "standalone-showcase")
	report, err := floydcycle.CertifyFloydCycle(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type FloydCycleReport`** — FloydCycleReport summarizes a Brent-Floyd O(1)-space state-machine orbit proof.
  - `func CertifyFloydCycle(spec FloydCycleSpec) (*FloydCycleReport, error)` — CertifyFloydCycle executes Floyd's tortoise-hare and Brent's teleporting cycle algorithms in O(1) space.
- **`type FloydCycleSpec`** — FloydCycleSpec configures a Brent-Floyd O(1)-space state-machine orbit certification.
  - `func PresetFloydCycleSpec(preset, machineName string) FloydCycleSpec` — PresetFloydCycleSpec returns one of three deterministic 16-state supervision automata.
- **`type OrbitTraceStep`** — OrbitTraceStep records one state along the rho-orbit (tail [0..mu-1] + cycle [mu..mu+lambda-1]).
- **`type StateTransition`** — StateTransition defines one deterministic out-degree-1 state rule s -> NextState.

## Isolated Verification

```sh
cd primitives/floydcycle && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
