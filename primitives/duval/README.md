# `primitives/duval` (`v0.1.0`)

Package duval implements Jean-Pierre Duval's (J. Algorithms, 1983) O(N) in-place
Chen-Fox-Lyndon (CFL) unique non-increasing Lyndon word factorization (S = w_1 >= w_2 >= ... >= w_p)
and Booth-Duval minimal cyclic rotation canonicalization for telemetry ring logs.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/duval` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/duval"
)

func main() {
	spec := duval.PresetDuvalSpec("", "standalone-showcase")
	report, err := duval.ScanDuval(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type AnomalyRule`** — AnomalyRule defines a telemetry motif matched over canonicalized log rings.
- **`type DuvalReport`** — DuvalReport captures the certified Duval CFL factorization & minimal cyclic rotation scan.
  - `func ScanDuval(spec DuvalSpec) (*DuvalReport, error)` — ScanDuval executes Duval's O(N) CFL factorization & minimal cyclic rotation, verifying mathematical invariants.
- **`type DuvalSpec`** — DuvalSpec configures a Duval Chen-Fox-Lyndon telemetry factorization & cyclic ring scan.
  - `func PresetDuvalSpec(preset, scannerName string) DuvalSpec` — PresetDuvalSpec returns deterministic clean, Lyndon-tie warn, or anomaly-storm breach Duval presets.
- **`type LyndonFactor`** — LyndonFactor represents one Lyndon word w_r in the unique Chen-Fox-Lyndon factorization.
  - `func FactorizeCFL(s string) ([]LyndonFactor, int)` — FactorizeCFL computes the unique Chen-Fox-Lyndon factorization S = w_1 ... w_p (w_1 >= ... >= w_p) in <= 2N character comparisons and O(1) auxiliary indices (i, j, k).
- **`type MotifHitStat`** — MotifHitStat summarizes motif occurrences and enclosing CFL Lyndon factor coordinates.

## Exported Functions

- `func IsLyndonWord(w string) bool` — IsLyndonWord checks directly whether w is non-empty and strictly smaller than all its proper non-empty suffixes.
- `func MinimalCyclicRotation(s string) (int, string)` — MinimalCyclicRotation computes the lexicographically smallest cyclic shift of s (and its starting index) in O(N) time using Duval's CFL scan over s + s.

## Isolated Verification

```sh
cd primitives/duval && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
