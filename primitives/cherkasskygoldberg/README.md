# `primitives/cherkasskygoldberg` (`v0.1.0`)

Package cherkasskygoldberg implements the 534th standalone RawGo primitive:
B. V. Cherkassky & A. V. Goldberg (Algorithmica 19(4):390-410, 1997,
"On Implementing the Push-Relabel Method for the Maximum Flow Problem")
highest-label preflow push-relabel O(V^2 * sqrt(E)) maximum-flow and minimum
s-t cut certifier equipped with both Global Relabeling (reverse BFS from t)
and Gap Relabeling (empty distance-layer pruning) heuristics, Phase-II
preflow-to-flow conversion, and independent Edmonds-Karp oracle verification.

Zero third-party dependencies. Zero sibling RawGo primitive imports.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/cherkasskygoldberg` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/cherkasskygoldberg"
)

func main() {
	spec := cherkasskygoldberg.PresetCherkasskyGoldbergSpec("", "standalone-showcase")
	report, err := cherkasskygoldberg.CertifyCherkasskyGoldberg(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CherkasskyGoldbergReport`** — CherkasskyGoldbergReport is the auditable mathematical proof artifact for the 534th primitive.
  - `func CertifyCherkasskyGoldberg(spec CherkasskyGoldbergSpec) (*CherkasskyGoldbergReport, error)` — CertifyCherkasskyGoldberg executes Cherkassky-Goldberg (1997) highest-label push-relabel with global + gap relabeling and verifies duality + Edmonds-Karp oracle equality.
- **`type CherkasskyGoldbergSpec`** — CherkasskyGoldbergSpec configures a Cherkassky-Goldberg (1997) max-flow / min-cut run.
  - `func PresetCherkasskyGoldbergSpec(preset, topologyName string) CherkasskyGoldbergSpec` — PresetCherkasskyGoldbergSpec returns deterministic topologies ("resilient_anycast_mesh", "warn_trunk_margin_squeeze", "choke_severed_backbone_cut") for RawGo & MVC.
- **`type CrossingArcAudit`** — CrossingArcAudit records a saturated forward arc crossing the certified minimum s-t cut (S, T).
- **`type DirectedArc`** — DirectedArc defines a capacitated directed trunk link u -> v in Gbps.

## Exported Functions

- `func SolveEdmondsKarpOracle(n, src, sink int, edges [][3]int64) int64` — SolveEdmondsKarpOracle computes exact max-flow via shortest-augmenting-path BFS.
- `func SolveHighestLabelPushRelabel(
	n int,
	src, sink int,
	edges [][3]int64,
) (
	maxFlow int64,
	minCut int64,
	sideS []bool,
	crossing [][3]int64,
	satPushes, nonSatPushes, relabels, globalRelabels, gapEvents, gapPruned int,
	conservationOK bool,
)` — SolveHighestLabelPushRelabel runs Cherkassky & Goldberg's (1997) highest-label preflow push-relabel algorithm with Global Relabeling and Gap Relabeling heuristics, followed by Phase-II excess return to s so every internal vertex has exact 0 excess.

## Isolated Verification

```sh
cd primitives/cherkasskygoldberg && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
