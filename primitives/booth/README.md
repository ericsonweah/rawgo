# `primitives/booth` (`v0.1.0`)

Package booth implements K. S. Booth's (1980) linear-time lexicographically least
circular substring rotation & canonical cyclic necklace classifier
("Lexicographically least circular substrings", Information Processing Letters
10(4-5):240-242, 1980), canonizing circular telemetry ring-buffers in <= 3N comparisons.

Zero external or sibling RawGo dependencies.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/booth` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/booth"
)

func main() {
	spec := booth.PresetBoothSpec("", "standalone-showcase")
	report, err := booth.ScanBooth(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type BoothReport`** — BoothReport holds the proof and metrics for Booth (1980) circular trace canonization.
  - `func ScanBooth(spec BoothSpec) (*BoothReport, error)` — ScanBooth executes Booth (1980) O(N) circular canonization across all ring-buffer windows, verifying <= 3N comparison bounds, cyclic rotation invariance, and naive-oracle parity.
- **`type BoothRingWindow`** — BoothRingWindow defines a circular ring-buffer telemetry trace from a worker/shard.
- **`type BoothSpec`** — BoothSpec configures a Booth (1980) cyclic necklace canonization scan.
  - `func PresetBoothSpec(preset, scannerName string) BoothSpec` — PresetBoothSpec returns deterministic presets for clean, cyclic-drift warn, and phase-storm ring traces.
- **`type BoothWindowAudit`** — BoothWindowAudit records Booth O(N) canonization metrics for one ring buffer.

## Exported Functions

- `func LeastCircularRotation(s []byte) (offset int, canonical []byte, comparisons int)` — LeastCircularRotation executes K. S. Booth's (1980) modified failure-function algorithm on s, returning the smallest starting index k in [0, len(s)-1] that produces the lexicographically least circular rotation, the canonical byte slice, and exact byte comparisons.

## Isolated Verification

```sh
cd primitives/booth && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
