# `primitives/apostolicopreparata` (`v0.1.0`)

Package apostolicopreparata implements Alberto Apostolico and Franco P.
Preparata's (Theoretical Computer Science 22(3):297-315, 1983 — "Optimal
Off-Line Detection of Repetitions in a String") Suffix-Tree Small-to-Large
Leaf-Set Merging O(n log n) Primitive-Square & Tandem-Repeat Verifier as
RawGo's 595th standalone zero-dependency primitive.

Given a trace string T[0..n-1], Apostolico & Preparata construct the
compacted suffix tree of T$ (where $ is an out-of-alphabet sentinel) and
merge leaf-position ordered sets bottom-up at every internal branching node v
(stringDepth[v] = D > 0) using Hopcroft-Ullman small-to-large AVL/Treap
insertion (sum |small| <= (n+1) log_2(n+1)). By the Synchronization Lemma for
primitive words, a primitive square (i, 2p) has NO leaf of LCA(i, i+p) = v
strictly inside (i, i+p), so checking immediate predecessor/successor upon
each small-to-large insertion and confirming adjacency in the completed leaf
set S_v finds 100% of all positioned primitive tandem squares without
duplicates in O(n log n) time!

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/apostolicopreparata` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/apostolicopreparata"
)

func main() {
	spec := apostolicopreparata.PresetApostolicoPreparataSpec("", "standalone-showcase")
	report, err := apostolicopreparata.ScanApostolicoPreparata(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ApostolicoPreparataReport`** — ApostolicoPreparataReport summarizes a certified Apostolico & Preparata (1983) scan.
  - `func ScanApostolicoPreparata(spec ApostolicoPreparataSpec) (*ApostolicoPreparataReport, error)` — ScanApostolicoPreparata executes Apostolico & Preparata's O(n log n) small-to-large suffix-tree leaf-set merging detector and verifies exact parity against the brute-force oracle.
- **`type ApostolicoPreparataSpec`** — ApostolicoPreparataSpec configures an OpenTelemetry trace repetition & square-free scan.
  - `func PresetApostolicoPreparataSpec(preset, scannerName string) ApostolicoPreparataSpec` — PresetApostolicoPreparataSpec returns deterministic presets ("clean_apostolico_preparata_square_free", "drift_apostolico_preparata_tandem_warn", "storm_apostolico_preparata_retry_critical").
- **`type PrimitiveSquare`** — PrimitiveSquare records a positioned primitive tandem square T[Pos : Pos+2*Period] = u*u.
  - `func BruteForcePrimitiveSquaresOracle(text []byte) []PrimitiveSquare` — BruteForcePrimitiveSquaresOracle enumerates all positioned primitive squares directly in O(n^3).
  - `func DetectPrimitiveSquares(text []byte) (squares []PrimitiveSquare, mergeInsertions int, internalNodes int)` — DetectPrimitiveSquares executes Apostolico & Preparata's (1983) bottom-up small-to-large suffix-tree leaf-set merging algorithm and returns all positioned primitive squares, total small-to-large merge insertions, and explicit suffix-tree internal node count.
- **`type TraceAudit`** — TraceAudit summarizes Apostolico & Preparata (1983) repetition telemetry for one trace.

## Isolated Verification

```sh
cd primitives/apostolicopreparata && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
