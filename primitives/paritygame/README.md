# `primitives/paritygame` (`v0.1.0`)

Package paritygame implements Zielonka's recursive algorithm and monotone
attractor decomposition for two-player infinite-duration turn-based Parity Games
G = (V_0, V_1, E, Omega), synthesizing memoryless positional winning strategies
for omega-regular reactive rollout controllers with closed-subgame cycle proofs.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/paritygame` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/paritygame"
)

func main() {
	spec := paritygame.PresetParityGameSpec("", "standalone-showcase")
	report, err := paritygame.SynthesizeParityController(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ParityCycleAudit`** — ParityCycleAudit records one elementary cycle induced by the winning positional strategy.
- **`type ParityEdge`** — ParityEdge defines a directed game transition From -> To with an action label.
- **`type ParityGameReport`** — ParityGameReport contains the exact W_0 / W_1 partition, memoryless controller strategy, and cycle proof.
  - `func SynthesizeParityController(spec ParityGameSpec) (*ParityGameReport, error)` — SynthesizeParityController solves G = (V_0, V_1, E, Omega) via Zielonka's recursive algorithm and machine-checks closed-subgame trap invariants and induced cycle parities.
- **`type ParityGameSpec`** — ParityGameSpec configures a reactive controller synthesis instance.
  - `func PresetParityGameSpec(preset, controllerName string) ParityGameSpec` — PresetParityGameSpec returns one of three canonical omega-regular rollout parity games.
- **`type ParityVertex`** — ParityVertex defines one state in the parity game (Owner 0 = Controller/Even, Owner 1 = Environment/Odd).
- **`type StrategyRuleItem`** — StrategyRuleItem records one synthesized memoryless positional decision sigma_i(u) = v.

## Isolated Verification

```sh
cd primitives/paritygame && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
