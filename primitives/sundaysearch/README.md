# `primitives/sundaysearch` (`v0.1.0`)

Package sundaysearch implements Daniel M. Sunday's Quick-Search (CACM 1990)
sublinear substring matching algorithm with a 256-entry next-byte (T[i+m])
shift table (1 <= shift[c] <= m+1) and cryptographic proof generation.
Zero third-party dependencies; zero sibling RawGo imports.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/sundaysearch` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/sundaysearch"
)

func main() {
	spec := sundaysearch.PresetSundaySpec("", "standalone-showcase")
	report, err := sundaysearch.CertifySundaySearch(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type SignatureRule`** — SignatureRule defines a binary or log frame signature evaluated via Sunday Quick-Search.
- **`type SundayReport`** — SundayReport summarizes a certified Sunday Quick-Search sublinear stream scan.
  - `func CertifySundaySearch(spec SundaySpec) (*SundayReport, error)` — CertifySundaySearch executes Sunday Quick-Search across all configured signatures and emits a deterministic proof.
- **`type SundayRuleStat`** — SundayRuleStat records per-signature Sunday Quick-Search m+1 shift telemetry.
- **`type SundaySpec`** — SundaySpec configures a Sunday Quick-Search stream certification run.
  - `func PresetSundaySpec(preset, scannerName string) SundaySpec` — PresetSundaySpec returns one of three deterministic Sunday Quick-Search stream scenarios.

## Exported Functions

- `func BuildShiftTable(pattern []byte) ([256]int, error)` — BuildShiftTable constructs Sunday's 256-entry next-byte shift table: shift[c] = m + 1 for bytes absent from P, and m - j for the rightmost occurrence P[j] = c.
- `func SearchAll(text, pattern []byte) (matches []int, alignments int, comparisons int, maxShift int, tableOK bool, err error)` — SearchAll executes Sunday's Quick-Search on text, returning all exact match offsets, window alignments, total byte comparisons, and maximum shift jump observed.

## Isolated Verification

```sh
cd primitives/sundaysearch && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
