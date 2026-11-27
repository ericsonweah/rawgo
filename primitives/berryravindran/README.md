# `primitives/berryravindran` (`v0.1.0`)

Package berryravindran implements T. Berry & S. Ravindran's (1999) two-character
lookahead substring search algorithm ("A Fast String Matching Algorithm and
Experimental Results", Software: Practice and Experience 29(15):1425-1435),
precomputing a 256x256 shift table BR[T[i+m]][T[i+m+1]] capable of advancing
up to m + 2 bytes in a single stride with zero external dependencies.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/berryravindran` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/berryravindran"
)

func main() {
	spec := berryravindran.PresetBerryRavindranSpec("", "standalone-showcase")
	report, err := berryravindran.CertifyBerryRavindran(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type BerryRavindranReport`** — BerryRavindranReport summarizes Berry-Ravindran (1999) two-character lookahead stream certification.
  - `func CertifyBerryRavindran(spec BerryRavindranSpec) (*BerryRavindranReport, error)` — CertifyBerryRavindran executes Berry-Ravindran's 2-character lookahead scanner across all rules and cross-checks every match list against a deterministic brute-force oracle.
- **`type BerryRavindranRule`** — BerryRavindranRule defines one signature rule scanned via the 2-byte lookahead table.
- **`type BerryRavindranRuleStat`** — BerryRavindranRuleStat records per-signature 2-byte lookahead stride and comparison telemetry.
- **`type BerryRavindranScanResult`** — BerryRavindranScanResult records match positions and two-character lookahead telemetry.
  - `func BerryRavindranIndexAll(text, pattern []byte) (BerryRavindranScanResult, error)` — BerryRavindranIndexAll finds all occurrences of pattern in text using BR[T[i+m]][T[i+m+1]].
- **`type BerryRavindranSpec`** — BerryRavindranSpec configures a multi-rule Berry-Ravindran stream certification run.
  - `func PresetBerryRavindranSpec(preset, scannerName string) BerryRavindranSpec` — PresetBerryRavindranSpec returns deterministic production presets for Berry-Ravindran (1999) scanning.
- **`type BerryRavindranTable`** — BerryRavindranTable holds the precomputed 256x256 two-byte lookahead shift table and 1-byte tail fallback.
  - `func BuildBerryRavindranTable(pattern []byte) (*BerryRavindranTable, error)` — BuildBerryRavindranTable precomputes BR[a][b] in [1 .. m+2] for lookahead pair (T[i+m], T[i+m+1]).

## Isolated Verification

```sh
cd primitives/berryravindran && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
