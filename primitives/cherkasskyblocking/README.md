# `primitives/cherkasskyblocking` (`v0.1.0`)

Package cherkasskyblocking implements B. V. Cherkassky & A. V. Goldberg's
(Algorithmica 19(4):390-410, 1997, "On Implementing the Push-Relabel Method for the
Maximum Flow Problem") Highest-Label Push-Relabel Maximum-Flow & Minimum-Cut Certifier
with Periodic Backward-BFS Global Relabeling and Derigs-Meier Gap Heuristic Eviction
(578th standalone RawGo primitive).

Zero external or sibling RawGo dependencies.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/cherkasskyblocking` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/cherkasskyblocking"
)

func main() {
	spec := cherkasskyblocking.PresetCherkasskyBlockingSpec("", "standalone-showcase")
	report, err := cherkasskyblocking.CertifyCherkasskyBlocking(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CherkasskyBlockingReport`** — CherkasskyBlockingReport summarizes a Cherkassky-Goldberg (578th) Highest-Label Push-Relabel proof.
  - `func CertifyCherkasskyBlocking(spec CherkasskyBlockingSpec) (*CherkasskyBlockingReport, error)` — CertifyCherkasskyBlocking executes Wave 89 (578th) Highest-Label Push-Relabel + Global Relabel + Gap certification.
- **`type CherkasskyBlockingSpec`** — CherkasskyBlockingSpec configures a Wave 89 (578th) Highest-Label Push-Relabel certification.
  - `func PresetCherkasskyBlockingSpec(preset, topologyName string) CherkasskyBlockingSpec` — PresetCherkasskyBlockingSpec returns canonical deterministic presets for Wave 89 (578th).
- **`type CrossingCutArc`** — CrossingCutArc describes a saturated forward arc crossing the certified minimum (S, T) cut.
- **`type DirectedArc`** — DirectedArc specifies a directed capacitated link in Gbps.

## Isolated Verification

```sh
cd primitives/cherkasskyblocking && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
