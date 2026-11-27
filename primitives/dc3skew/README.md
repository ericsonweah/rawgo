# `primitives/dc3skew` (`v0.1.0`)

Package dc3skew implements Karkkainen, Sanders & Burkhardt's (JACM 2006)
O(N) Difference-Cover Modulo-3 (DC3 / Skew) recursive suffix-array construction
(2/3 sample i mod 3 != 0 + linear i mod 3 == 0 induction & O(1) merge) in 100% Go stdlib.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/dc3skew` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/dc3skew"
)

func main() {
	spec := dc3skew.PresetDC3SkewSpec("", "standalone-showcase")
	report, err := dc3skew.ScanDC3Skew(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type DC3FactorStat`** — DC3FactorStat records DC3 suffix-array interval and modulo-3 bucket distribution per factor.
- **`type DC3PatternSpec`** — DC3PatternSpec defines one telemetry factor queried over the DC3 Suffix Array.
- **`type DC3SkewReport`** — DC3SkewReport certifies DC3 recursion depth, radix/merge linearity, and exact suffix-sort parity.
  - `func ScanDC3Skew(spec DC3SkewSpec) (*DC3SkewReport, error)` — ScanDC3Skew builds the DC3 Suffix Array and verifies modulo-3 partition, permutation, and oracle parity.
- **`type DC3SkewSpec`** — DC3SkewSpec configures a DC3 / Skew Modulo-3 Suffix-Array telemetry scan.
  - `func PresetDC3SkewSpec(preset, scannerName string) DC3SkewSpec` — PresetDC3SkewSpec returns deterministic DC3 / Skew Modulo-3 telemetry scenarios.

## Exported Functions

- `func BuildSuffixArrayDC3(text []byte) (sa []int, levels int, radixPasses int, mergeComps int)` — BuildSuffixArrayDC3 constructs SA[0..n-1] in O(N) worst-case time via Karkkainen-Sanders DC3.

## Isolated Verification

```sh
cd primitives/dc3skew && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
