# `primitives/fraenkelsimpson` (`v0.1.0`)

Package fraenkelsimpson implements Aviezri S. Fraenkel & Jamie Simpson's
(J. Combin. Theory Ser. A 82(1):112-120, 1998) Distinct-Square < 2n
Rightmost-Occurrence Enumerator & Three-Square Prefix Lemma Certifier
(615th standalone RawGo primitive, zero external or sibling dependencies).

Fraenkel & Simpson proved via the Three-Square Prefix Lemma that for every
index i in a string S of length n >= 2, at most TWO distinct square
substrings u^2 (u != epsilon) can have their rightmost (last) occurrence
starting at i, yielding the global bound DistinctSquares(S) <= 2n - 2.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/fraenkelsimpson` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/fraenkelsimpson"
)

func main() {
	spec := fraenkelsimpson.PresetFraenkelSimpsonSpec("", "standalone-showcase")
	report, err := fraenkelsimpson.ScanFraenkelSimpson(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type DistinctSquare`** — DistinctSquare records one distinct non-empty square factor u^2 in a string, anchored at its first and rightmost starting positions.
  - `func AnalyzeDistinctSquares(s string) (squares []DistinctSquare, maxRightmostAtOneIndex int, rightmostTwoHolds bool, globalBoundHolds bool, zComps int)` — AnalyzeDistinctSquares enumerates all distinct non-empty square substrings u^2 of s, locates each distinct square's first and rightmost starting indices, and verifies Fraenkel & Simpson's (1998) Rightmost-Two Theorem (<= 2 rightmost occurrences at any i) and global <= 2n - 2 bound.
- **`type FraenkelSimpsonReport`** — FraenkelSimpsonReport records distinct-square counts and Fraenkel-Simpson (1998) invariants.
  - `func ScanFraenkelSimpson(spec FraenkelSimpsonSpec) (*FraenkelSimpsonReport, error)` — ScanFraenkelSimpson executes distinct-square enumeration and certifies Fraenkel & Simpson's (1998) Rightmost-Two Lemma (<= 2 rightmost occurrences at any index) and <= 2n - 2 bound.
- **`type FraenkelSimpsonSpec`** — FraenkelSimpsonSpec configures a telemetry trace distinct-square & Three-Square Lemma scan (615th).
  - `func PresetFraenkelSimpsonSpec(preset, scannerName string) FraenkelSimpsonSpec` — PresetFraenkelSimpsonSpec returns deterministic square-free, warn, and storm presets for Wave 98 (615th).

## Isolated Verification

```sh
cd primitives/fraenkelsimpson && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
