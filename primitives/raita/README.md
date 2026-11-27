# `primitives/raita` (`v0.1.0`)

Package raita implements Timo Raita's (Software: Practice and Experience, 1992)
Three-Guard Last-First-Middle (L-F-M) Bad-Character String Matcher for high-speed
host log and wire-payload signature certification (496th Standalone RawGo Primitive).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/raita` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/raita"
)

func main() {
	spec := raita.PresetRaitaSpec("", "standalone-showcase")
	report, err := raita.CertifyRaita(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type RaitaReport`** — RaitaReport holds the complete Raita L-F-M certification report.
  - `func CertifyRaita(spec RaitaSpec) (*RaitaReport, error)` — CertifyRaita runs all configured Raita L-F-M signature rules and verifies soundness against BruteForceOffsets.
- **`type RaitaRuleStat`** — RaitaRuleStat summarizes Raita L-F-M guard rejection and match telemetry per rule.
  - `func SearchRaita(text, pat []byte) (matches []int, stat RaitaRuleStat, err error)` — SearchRaita executes Raita's (1992) Last-First-Middle bad-character search on text for pat, returning all 0-indexed match positions and exact guard telemetry.
- **`type RaitaSpec`** — RaitaSpec configures a multi-rule Raita L-F-M stream certification run.
  - `func PresetRaitaSpec(preset, scannerName string) RaitaSpec` — PresetRaitaSpec returns deterministic Raita L-F-M benchmark specifications.
- **`type SignatureRule`** — SignatureRule configures one Raita L-F-M signature rule.

## Exported Functions

- `func BruteForceOffsets(text, pat []byte) []int` — BruteForceOffsets returns all exact 0-indexed occurrences of pat in text for oracle verification.

## Isolated Verification

```sh
cd primitives/raita && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
