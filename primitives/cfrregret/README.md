# `primitives/cfrregret` (`v0.1.0`)

Package cfrregret implements Zinkevich's Counterfactual Regret Minimization
with Tammelin's CFR+ (Regret-Matching+ and linear strategy averaging) for
zero-sum imperfect-information extensive-form security and honey-token deception
games, certified via exact imperfect-information best-response exploitability.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/cfrregret` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/cfrregret"
)

func main() {
	spec := cfrregret.PresetCFRRegretSpec("", "standalone-showcase")
	report, err := cfrregret.SolveCFREquilibrium(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ActionBranch`** — ActionBranch defines a player action transition from a decision node.
- **`type CFRRegretReport`** — CFRRegretReport contains the converged Nash strategy profile and exact exploitability proof.
  - `func SolveCFREquilibrium(spec CFRRegretSpec) (*CFRRegretReport, error)` — SolveCFREquilibrium runs Tammelin CFR+ over the extensive-form game tree and verifies Nash exploitability.
- **`type CFRRegretSpec`** — CFRRegretSpec configures an extensive-form imperfect-information security game.
  - `func PresetCFRRegretSpec(preset, gameName string) CFRRegretSpec` — PresetCFRRegretSpec returns one of three canonical honey-token & credential-inspection EFG trees.
- **`type ChanceBranch`** — ChanceBranch defines a nature transition with fixed probability.
- **`type GameNode`** — GameNode defines one node in an extensive-form imperfect-information game tree. Kind: "chance", "player", or "terminal". Player: 0 (Defender, maximizes DefenderPayoff) or 1 (Attacker, minimizes DefenderPayoff).
- **`type InfoSetStrategyItem`** — InfoSetStrategyItem summarizes the converged average behavioral strategy at one information set.

## Isolated Verification

```sh
cd primitives/cfrregret && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
