# `primitives/larssonsadakane` (`v0.1.0`)

Package larssonsadakane implements Larsson & Sadakane's (Theoretical Computer Science 2007)
Faster Suffix Sorting via prefix-doubling, inverse group-end ranks V[], ternary split-sort,
and negative-run sorted-singleton skipping (478th RawGo Primitive) in 100% Go stdlib.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/larssonsadakane` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/larssonsadakane"
)

func main() {
	spec := larssonsadakane.PresetLarssonSadakaneSpec("", "standalone-showcase")
	report, err := larssonsadakane.ScanLarssonSadakane(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type LSFactorStat`** — LSFactorStat records suffix-array interval and inverse-rank range per telemetry factor.
- **`type LSPatternSpec`** — LSPatternSpec defines one telemetry factor queried over the Larsson-Sadakane Suffix Array.
- **`type LarssonSadakaneReport`** — LarssonSadakaneReport certifies singleton-run skipping, SA[V[i]]==i bijection, and oracle parity.
  - `func ScanLarssonSadakane(spec LarssonSadakaneSpec) (*LarssonSadakaneReport, error)` — ScanLarssonSadakane builds SA via Larsson-Sadakane prefix-doubling and certifies bijection and oracle parity.
- **`type LarssonSadakaneSpec`** — LarssonSadakaneSpec configures a Larsson-Sadakane suffix-doubling telemetry scan.
  - `func PresetLarssonSadakaneSpec(preset, scannerName string) LarssonSadakaneSpec` — PresetLarssonSadakaneSpec returns deterministic Larsson-Sadakane telemetry scenarios.

## Exported Functions

- `func BuildSuffixArrayLarssonSadakane(text []byte) (sa, rank []int, phases, splitCalls, runSkips int, skipCollapsedOK bool)` — BuildSuffixArrayLarssonSadakane builds SA[0..n-1] and inverse rank Rank[0..n-1] via Larsson-Sadakane.

## Isolated Verification

```sh
cd primitives/larssonsadakane && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
