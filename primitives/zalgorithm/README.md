# `primitives/zalgorithm` (`v0.1.0`)

Package zalgorithm implements Dan Gusfield's (1997, Algorithms on Strings,
Trees, and Sequences, Section 1.4) linear-time O(N + M) Z-Box [L, R]
prefix-substring scanner for observability motif localization.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/zalgorithm` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/zalgorithm"
)

func main() {
	spec := zalgorithm.PresetZAlgorithmSpec("", "standalone-showcase")
	report, err := zalgorithm.ScanZAlgorithm(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ZAlgorithmReport`** — ZAlgorithmReport summarizes a Gusfield Z-Box [L, R] linear-time telemetry scan.
  - `func ScanZAlgorithm(spec ZAlgorithmSpec) (*ZAlgorithmReport, error)` — ScanZAlgorithm executes Gusfield's O(N+M) Z-Box motif scan across all rules.
- **`type ZAlgorithmSpec`** — ZAlgorithmSpec configures a Gusfield Z-Box [L, R] motif scan.
  - `func PresetZAlgorithmSpec(preset, scannerName string) ZAlgorithmSpec` — PresetZAlgorithmSpec returns one of three deterministic Gusfield Z-Box telemetry payloads.
- **`type ZMotifRule`** — ZMotifRule defines one telemetry motif scanned via Gusfield's Z-algorithm.
- **`type ZMotifStat`** — ZMotifStat summarizes per-motif Z-box reuse and explicit comparison counts.

## Isolated Verification

```sh
cd primitives/zalgorithm && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
