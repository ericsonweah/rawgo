# `primitives/commentzwalter` (`v0.1.0`)

Package commentzwalter implements Beate Commentz-Walter's (ICALP '79, LNCS 71:118-132,
1979; RAIRO Inform. Theor. 13(4):331-349, 1979) Reversed-Trie Boyer-Moore Multi-Pattern
String Matcher (`T(P^R)` + BFS failure links + `char` / `d1` / `d2` shift tables) with
zero heap allocations during stream scanning.

PrimitiveOrdinal = 605 (Wave 96). Zero external or sibling RawGo dependencies.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/commentzwalter` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/commentzwalter"
)

func main() {
	spec := commentzwalter.PresetCommentzWalterSpec("", "standalone-showcase")
	report, err := commentzwalter.CertifyCommentzWalter(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CommentzWalterReport`** — CommentzWalterReport summarizes a deterministic Commentz-Walter (1979) certification.
  - `func CertifyCommentzWalter(spec CommentzWalterSpec) (*CommentzWalterReport, error)` — CertifyCommentzWalter compiles the reversed-trie Boyer-Moore automaton, scans all streams, cross-checks every match against an independent naive multi-pattern oracle, and signs a SHA-256 digest.
- **`type CommentzWalterSpec`** — CommentzWalterSpec configures a host-stream Commentz-Walter certification run.
  - `func PresetCommentzWalterSpec(preset, scannerName string) CommentzWalterSpec` — PresetCommentzWalterSpec returns canonical presets for clean, warn, and breach host audit drills.
- **`type Match`** — Match records an exact occurrence of Pattern[PatternIndex] at Text[Offset : Offset+Length].
- **`type Matcher`** — Matcher is an immutable compiled Commentz-Walter (1979) multi-pattern automaton.
  - `func Compile(rules []PatternRule) (*Matcher, error)` — Compile constructs the Commentz-Walter reversed keyword trie T(P^R), BFS failure links, generalized bad-character depth table charDepth[c], and good-suffix shift tables d1[u], d2[u].
  - `func (m *Matcher) FindAll(text []byte) (out []Match, inspections, shiftSkips int)` — FindAll returns all exact multi-pattern occurrences sorted deterministically by (Offset, PatternIndex).
  - `func (m *Matcher) ScanCount(text []byte) (matches, inspections, shiftSkips int)` — ScanCount scans text in zero heap allocations, returning exact match count, byte inspections, and total skipped window positions.
- **`type PatternRule`** — PatternRule pairs an audit/security signature with severity metadata.

## Isolated Verification

```sh
cd primitives/commentzwalter && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
