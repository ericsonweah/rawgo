# `primitives/colussi` (`v0.1.0`)

Package colussi implements Colussi's (Information and Computation 1994) partitioned
nohole/hole two-phase tight O(N) string-matching algorithm (476th RawGo Primitive)
guaranteeing <= (3*N)/2 character comparisons via 100% Go standard library.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/colussi` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/colussi"
)

func main() {
	spec := colussi.PresetColussiSpec("", "standalone-showcase")
	report, err := colussi.CertifyColussi(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ColussiReport`** — ColussiReport certifies nohole/hole partition bijection, <= floor(3N/2) comparisons, and oracle parity.
  - `func CertifyColussi(spec ColussiSpec) (*ColussiReport, error)` — CertifyColussi executes Colussi two-phase matching and certifies partition bijection, <= (3N)/2 bound, and oracle parity.
- **`type ColussiRuleSpec`** — ColussiRuleSpec defines one release-stream signature verified via Colussi partitioned matching.
- **`type ColussiRuleStat`** — ColussiRuleStat records per-signature nohole/hole partition counts and comparison telemetry.
- **`type ColussiSpec`** — ColussiSpec configures a multi-signature Colussi partitioned stream certification run.
  - `func PresetColussiSpec(preset, scannerName string) ColussiSpec` — PresetColussiSpec returns deterministic Colussi partitioned stream scenarios.

## Exported Functions

- `func BuildColussiTables(pattern []byte) (h, shift, next []int, nd int)` — BuildColussiTables partitions [0..m-1] into noholes (h[0..nd-1], ascending) and holes (h[nd..m-1], descending) and computes Colussi's shift[0..m] and next[0..m] tables.
- `func SearchColussi(text, pattern []byte) (matches []int, comps int, nd int, bijectionOK bool, err error)` — SearchColussi locates all occurrences of pattern in text via Colussi's two-phase nohole/hole scan.

## Isolated Verification

```sh
cd primitives/colussi && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
