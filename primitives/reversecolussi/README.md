# `primitives/reversecolussi` (`v0.1.0`)

Package reversecolussi implements L. Colussi's (Journal of Algorithms, 1994)
Reverse Colussi (RC) two-phase exact pattern-matching certifier (517th standalone RawGo primitive).

Zero external dependencies; zero sibling RawGo primitive imports.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/reversecolussi` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/reversecolussi"
)

func main() {
	spec := reversecolussi.PresetReverseColussiSpec("", "standalone-showcase")
	report, err := reversecolussi.CertifyReverseColussi(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CompiledReverseColussi`** — CompiledReverseColussi holds the precomputed hmin/kmin/h two-phase order and rcShift/rcGs tables.
  - `func Compile(pattern []byte) (*CompiledReverseColussi, error)` — Compile builds the Reverse Colussi (1994) two-phase tables for a non-empty pattern.
  - `func (rc *CompiledReverseColussi) Search(text []byte) SearchStats` — Search scans text using the two-phase Reverse Colussi (1994) state machine.
- **`type RCRuleAudit`** — RCRuleAudit captures per-signature two-phase Reverse Colussi telemetry.
- **`type RCSignature`** — RCSignature defines one byte/ASCII signature rule for Reverse Colussi scanning.
- **`type ReverseColussiReport`** — ReverseColussiReport summarizes a certified Reverse Colussi (1994) two-phase scan.
  - `func CertifyReverseColussi(spec ReverseColussiSpec) (*ReverseColussiReport, error)` — CertifyReverseColussi runs all signatures across StreamText and produces a SHA-256-attested receipt.
- **`type ReverseColussiSpec`** — ReverseColussiSpec configures a Reverse Colussi (1994) certification run.
  - `func PresetReverseColussiSpec(preset, scannerName string) ReverseColussiSpec` — PresetReverseColussiSpec returns canonical clean, warn, and breach host-audit presets.
- **`type SearchStats`** — SearchStats records exact matches and operational counters for one Reverse Colussi scan.

## Isolated Verification

```sh
cd primitives/reversecolussi && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
