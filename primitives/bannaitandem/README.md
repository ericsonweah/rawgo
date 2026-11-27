# `primitives/bannaitandem` (`v0.1.0`)

Package bannaitandem implements H. Bannai, T. I, S. Inenaga, Y. Nakashima,
M. Takeda & K. Tsuruta's Lyndon-Root Maximal-Runs ("Runs" Theorem, SIAM J. Comput.
46(2):570-589, 2017) & Minimal Unique Substring (MUS) Telemetry Scanner as RawGo's
587th standalone zero-dependency primitive.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/bannaitandem` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/bannaitandem"
)

func main() {
	spec := bannaitandem.PresetBannaiTandemSpec("", "standalone-showcase")
	report, err := bannaitandem.ScanBannaiTandem(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type BannaiTandemReport`** — BannaiTandemReport summarizes a Wave 91 (587th) Lyndon-Root Runs & MUS telemetry audit.
  - `func ScanBannaiTandem(spec BannaiTandemSpec) (*BannaiTandemReport, error)` — ScanBannaiTandem executes Lyndon-root maximal-runs & minimal-unique-substring verification.
- **`type BannaiTandemSpec`** — BannaiTandemSpec configures a Wave 91 (587th) Lyndon-Root Runs & MUS telemetry scan.
  - `func PresetBannaiTandemSpec(preset, scannerName string) BannaiTandemSpec` — PresetBannaiTandemSpec returns one of the canonical Wave 91 (587th) telemetry presets.
- **`type MaximalRun`** — MaximalRun represents a maximal periodic repetition T[start .. end] (inclusive) of minimal period p >= 1.
  - `func BruteForceMaximalRuns(s []byte) []MaximalRun` — BruteForceMaximalRuns computes all maximal runs directly from the definition for oracle checks.
  - `func ComputeLyndonMaximalRuns(s []byte) []MaximalRun` — ComputeLyndonMaximalRuns computes all maximal runs of s via Bannai et al. (2017) dual Lyndon-tree longest-Lyndon-factor extensions under < and > alphabet orders.
- **`type MinimalUniqueSpan`** — MinimalUniqueSpan represents an interval [Start .. End] (inclusive) occurring once in T whose proper substrings [Start+1..End] and [Start..End-1] occur at least twice.
  - `func BruteForceMinimalUniqueSubstrings(s []byte) []MinimalUniqueSpan` — BruteForceMinimalUniqueSubstrings computes MUS directly by substring frequency counting.
  - `func ComputeMinimalUniqueSubstrings(s []byte) []MinimalUniqueSpan` — ComputeMinimalUniqueSubstrings extracts all Minimal Unique Substrings (MUS) via suffix array + Kasai LCP.
- **`type StreamRunAudit`** — StreamRunAudit records per-stream Lyndon-root runs and MUS invariants.
- **`type TelemetryStream`** — TelemetryStream configures one distributed trace / event stream audited by BannaiTandem.

## Isolated Verification

```sh
cd primitives/bannaitandem && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
