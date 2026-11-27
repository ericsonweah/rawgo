# `primitives/smithsearch` (`v0.1.0`)

Package smithsearch implements Paul D. Smith's (1991) dual-stride substring
search algorithm ("Experiments with a Very Fast Substring Search Algorithm",
Software: Practice and Experience 21(10):1065-1074), advancing every window
by max(BMH[T[i+m-1]], QS[T[i+m]]) using both Boyer-Moore-Horspool and Sunday
Quick-Search shift tables with zero external dependencies.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/smithsearch` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/smithsearch"
)

func main() {
	spec := smithsearch.PresetSmithSearchSpec("", "standalone-showcase")
	report, err := smithsearch.CertifySmithSearch(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type SmithRuleStat`** — SmithRuleStat records per-signature dual-table stride and comparison telemetry.
- **`type SmithScanResult`** — SmithScanResult captures match indices and dual-stride telemetry for a single pattern scan.
  - `func SmithIndexAll(text, pattern []byte) (SmithScanResult, error)` — SmithIndexAll scans text for all occurrences of pattern using Smith's max(BMH[T[i+m-1]], QS[T[i+m]]) shift.
- **`type SmithSearchReport`** — SmithSearchReport summarizes Smith (1991) max(BMH, QS) dual-stride stream certification.
  - `func CertifySmithSearch(spec SmithSearchSpec) (*SmithSearchReport, error)` — CertifySmithSearch executes Smith's dual-stride scanner across all configured signature rules and cross-checks every match list against a deterministic brute-force oracle.
- **`type SmithSearchSpec`** — SmithSearchSpec configures a multi-rule Smith dual-stride stream certification run.
  - `func PresetSmithSearchSpec(preset, scannerName string) SmithSearchSpec` — PresetSmithSearchSpec returns deterministic production-representative presets for Smith (1991) dual-stride scanning.
- **`type SmithSignatureRule`** — SmithSignatureRule defines one byte signature rule scanned via Smith's dual shift tables.
- **`type SmithTables`** — SmithTables stores the precomputed Horspool (BMH) and Sunday Quick-Search (QS) shift tables.
  - `func BuildSmithTables(pattern []byte) (SmithTables, error)` — BuildSmithTables precomputes both BMH (m-1 rightmost interior) and QS (m lookahead) tables in O(m + |Sigma|).

## Isolated Verification

```sh
cd primitives/smithsearch && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
