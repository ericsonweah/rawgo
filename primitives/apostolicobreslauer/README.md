# `primitives/apostolicobreslauer` (`v0.1.0`)

Package apostolicobreslauer implements A. Apostolico and D. Breslauer's (1996)
work-optimal block-canonicalizer, witness-duel, and LCE_L/LCE_R envelope algorithm
for detecting all primitive tandem squares in a string ("An Optimal O(log log n)-Time
Parallel Algorithm for Detecting All Squares in a String", SIAM J. Comput.
25(6):1318-1331, 1996) as RawGo's 603rd zero-dependency standalone primitive.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/apostolicobreslauer` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/apostolicobreslauer"
)

func main() {
	spec := apostolicobreslauer.PresetApostolicoBreslauerSpec("", "standalone-showcase")
	report, err := apostolicobreslauer.ScanApostolicoBreslauer(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ApostolicoBreslauerReport`** — ApostolicoBreslauerReport summarizes a certified Apostolico-Breslauer (1996) scan (603rd primitive).
  - `func ScanApostolicoBreslauer(spec ApostolicoBreslauerSpec) (*ApostolicoBreslauerReport, error)` — ScanApostolicoBreslauer executes the Apostolico-Breslauer (1996) witness-square detector and cross-checks every trace against BruteForcePrimitiveSquaresOracle.
- **`type ApostolicoBreslauerSpec`** — ApostolicoBreslauerSpec configures a Wave 95 ApostolicoBreslauer (603rd) scan.
  - `func PresetApostolicoBreslauerSpec(preset, scannerName string) ApostolicoBreslauerSpec` — PresetApostolicoBreslauerSpec returns deterministic square-free, drift-warn, and storm-breach presets.
- **`type ApostolicoBreslauerTraceAudit`** — ApostolicoBreslauerTraceAudit summarizes one trace's witness blocks, LCE queries, and primitive squares.
- **`type PrimitiveSquare`** — PrimitiveSquare represents a primitive tandem square S[Start : Start + 2*Period] = u^2 where u = S[Start : Start + Period] is a primitive (aperiodic) root word.
  - `func BruteForcePrimitiveSquaresOracle(s []byte) []PrimitiveSquare` — BruteForcePrimitiveSquaresOracle enumerates all primitive tandem squares in O(n^3) for oracle cross-checks.
  - `func FindAllPrimitiveSquares(s []byte) ([]PrimitiveSquare, int, int, bool)` — FindAllPrimitiveSquares enumerates every primitive tandem square (start, period) in s without duplicates via Apostolico-Breslauer dyadic block anchors, witness tables, and O(1) LCE_L + LCE_R maximal-run envelope decomposition. Returns (squares, lceQueries, witnessBlocksChecked, witnessConsistentOK).
- **`type TraceItem`** — TraceItem defines one execution trace scanned for periodic retry-square storms.

## Exported Functions

- `func ComputeBlockWitnessTable(block []byte) (minimalPeriod int, witness []int)` — ComputeBlockWitnessTable computes Vishkin / Apostolico-Breslauer witness indices for pattern block P: minimalPeriod is the smallest period p of P (1 <= p <= |P|), and for every 1 <= d < minimalPeriod, witness[d] = w satisfies P[w] != P[w-d], enabling O(1) pairwise duel elimination!

## Isolated Verification

```sh
cd primitives/apostolicobreslauer && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
