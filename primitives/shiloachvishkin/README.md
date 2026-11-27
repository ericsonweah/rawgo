# `primitives/shiloachvishkin` (`v0.1.0`)

Package shiloachvishkin implements Y. Shiloach's (Journal of Algorithms, 1981)
& U. Vishkin fast two-pointer duel circular string canonization & equivalence
scanner (519th standalone RawGo primitive).

Achieves <= 3N worst-case character comparisons per circular ring of length N.
Zero external dependencies; zero sibling RawGo primitive imports.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/shiloachvishkin` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/shiloachvishkin"
)

func main() {
	spec := shiloachvishkin.PresetShiloachVishkinSpec("", "standalone-showcase")
	report, err := shiloachvishkin.ScanShiloachVishkin(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CanonizeResult`** — CanonizeResult holds the output of Shiloach's <= 2N circular string duel canonizer.
  - `func Canonize(ring []byte) CanonizeResult` — Canonize computes the lexicographically smallest circular rotation, primitive period, and duel comparison count in <= max(1, 2*N) character comparisons.
- **`type SVWindowAudit`** — SVWindowAudit stores per-window Shiloach-Vishkin duel canonization metrics.
- **`type SVWindowInput`** — SVWindowInput describes one circular telemetry trace ring window.
- **`type ShiloachVishkinReport`** — ShiloachVishkinReport summarizes a Shiloach-Vishkin circular trace deduplication scan.
  - `func ScanShiloachVishkin(spec ShiloachVishkinSpec) (*ShiloachVishkinReport, error)` — ScanShiloachVishkin canonizes all circular telemetry windows, verifies <= 2N bounds and rotational invariance, and emits a SHA-256-attested scan report.
- **`type ShiloachVishkinSpec`** — ShiloachVishkinSpec configures a Shiloach-Vishkin circular equivalence scan.
  - `func PresetShiloachVishkinSpec(preset, scannerName string) ShiloachVishkinSpec` — PresetShiloachVishkinSpec returns clean, cyclic-drift warn, and phase-storm presets.

## Exported Functions

- `func CircularEquivalent(a, b []byte) (bool, int)` — CircularEquivalent decides in O(N) time whether a and b are circular rotations of one another.

## Isolated Verification

```sh
cd primitives/shiloachvishkin && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
