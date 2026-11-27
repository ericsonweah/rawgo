# `primitives/crochemore` (`v0.1.0`)

Package crochemore implements Maxime Crochemore's (1981) optimal O(N log N)
equivalence-class partitioning algorithm for computing all maximal positioned
primitive repetitions in a word ("An Optimal Algorithm for Computing the
Repetitions in a Word", Information Processing Letters 12(5):244-250), using
small-half splitter refinement and doubly-linked gap lists with zero external
dependencies.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/crochemore` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/crochemore"
)

func main() {
	spec := crochemore.PresetCrochemoreSpec("", "standalone-showcase")
	report, err := crochemore.ScanCrochemore(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CrochemoreMotifRule`** — CrochemoreMotifRule configures an operational trace motif audited alongside repetition partitioning.
- **`type CrochemoreMotifStat`** — CrochemoreMotifStat summarizes repetition exponent and occurrence telemetry for one motif.
- **`type CrochemorePartitionResult`** — CrochemorePartitionResult captures extracted repetitions and internal small-half refinement telemetry.
  - `func ExtractPositionedRepetitions(s []byte) CrochemorePartitionResult` — ExtractPositionedRepetitions runs Crochemore's (1981) O(N log N) equivalence-class refinement with doubly-linked class lists and exact gap buckets to find all maximal positioned primitive repetitions.
- **`type CrochemoreReport`** — CrochemoreReport summarizes Crochemore (1981) O(N log N) equivalence-class repetition scanning.
  - `func ScanCrochemore(spec CrochemoreSpec) (*CrochemoreReport, error)` — ScanCrochemore executes Crochemore's (1981) O(N log N) equivalence-class repetition detector and cross-certifies every positioned primitive repetition against a deterministic oracle.
- **`type CrochemoreSpec`** — CrochemoreSpec configures a Crochemore (1981) O(N log N) equivalence-class repetition scan.
  - `func PresetCrochemoreSpec(preset, scannerName string) CrochemoreSpec` — PresetCrochemoreSpec returns deterministic observability trace presets for Crochemore (1981) repetition scanning.
- **`type PositionedRepetition`** — PositionedRepetition represents a maximal primitive integer-power repetition (Start, Period, Exponent >= 2) where S[Start : Start+Exponent*Period] = u^Exponent for a primitive root u of length Period, and neither Start-Period nor Start+Exponent*Period extends the repetition by another copy of u.

## Isolated Verification

```sh
cd primitives/crochemore && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
