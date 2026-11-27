# `primitives/crochemoreroutine` (`v0.1.0`)

Package crochemoreroutine implements Maxime Crochemore's (Inform. Process. Lett.
12(5):244-250, 1981, "An optimal algorithm for computing the repetitions in a word")
Iterative Equivalence-Class Partition Refinement ("Smaller-Half Trick" + difference
buckets) O(n log n) Complete Primitive Tandem-Square Enumerator.

PrimitiveOrdinal = 607 (Wave 96). Zero external or sibling RawGo dependencies.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/crochemoreroutine` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/crochemoreroutine"
)

func main() {
	spec := crochemoreroutine.PresetCrochemoreRoutineSpec("", "standalone-showcase")
	report, err := crochemoreroutine.ScanCrochemoreRoutine(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CrochemoreRoutineReport`** — CrochemoreRoutineReport certifies Crochemore (1981) partition-refinement square detection.
  - `func ScanCrochemoreRoutine(spec CrochemoreRoutineSpec) (*CrochemoreRoutineReport, error)` — ScanCrochemoreRoutine runs Crochemore's (1981) O(n log n) equivalence-class partition refinement across all traces and verifies primitivity and uniqueness on every reported square.
- **`type CrochemoreRoutineSpec`** — CrochemoreRoutineSpec configures a multi-trace primitive-square periodicity scan.
  - `func PresetCrochemoreRoutineSpec(preset, scannerName string) CrochemoreRoutineSpec` — PresetCrochemoreRoutineSpec returns canonical square-free, tandem-warn, and retry-storm presets.
- **`type PrimitiveSquare`** — PrimitiveSquare records an exact primitive tandem square S[Offset : Offset+2*Period] = u*u.
  - `func FindAllPrimitiveSquares(s string) (squares []PrimitiveSquare, refinementMoves int)` — FindAllPrimitiveSquares enumerates every positioned primitive square in s in O(n log n) time via Crochemore's (1981) smaller-half equivalence-class refinement and difference buckets, returning zero duplicates.

## Isolated Verification

```sh
cd primitives/crochemoreroutine && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
