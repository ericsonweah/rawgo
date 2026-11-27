# `primitives/twoway` (`v0.1.0`)

Package twoway implements the Crochemore-Perrin Critical-Factorization Two-Way
String-Matching algorithm (JACM 38(3), 1991), achieving O(n+m) time (<= 2n - m
comparisons) in strictly O(1) auxiliary working memory without shift tables or hashing.
Zero third-party dependencies; zero sibling RawGo imports.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/twoway` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/twoway"
)

func main() {
	spec := twoway.PresetTwoWaySpec("", "standalone-showcase")
	report, err := twoway.ScanTwoWay(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type FactorRule`** — FactorRule defines a telemetry anomaly pattern scanned via Crochemore-Perrin Two-Way.
- **`type TwoWayFactorStat`** — TwoWayFactorStat records critical-factorization split, period, and comparison telemetry per rule.
- **`type TwoWayReport`** — TwoWayReport summarizes a certified Crochemore-Perrin Two-Way telemetry scan.
  - `func ScanTwoWay(spec TwoWaySpec) (*TwoWayReport, error)` — ScanTwoWay executes Crochemore-Perrin Two-Way across all configured telemetry factors and emits a proof.
- **`type TwoWaySpec`** — TwoWaySpec configures a Crochemore-Perrin Two-Way telemetry scan.
  - `func PresetTwoWaySpec(preset, scannerName string) TwoWaySpec` — PresetTwoWaySpec returns one of three deterministic Crochemore-Perrin Two-Way telemetry scenarios.

## Exported Functions

- `func CriticalFactorization(needle []byte) (ell int, period int, periodic bool)` — CriticalFactorization computes the Crochemore-Perrin critical split ell (-1 <= ell < m), period p >= 1, and whether needle is periodic with period p on its left prefix.
- `func SearchAll(haystack, needle []byte) (matches []int, ell int, period int, periodic bool, comparisons int, err error)` — SearchAll finds all exact occurrences of needle in haystack using O(1)-space Crochemore-Perrin Two-Way, returning match indices, critical split ell, period, periodic flag, and exact byte comparisons.

## Isolated Verification

```sh
cd primitives/twoway && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
