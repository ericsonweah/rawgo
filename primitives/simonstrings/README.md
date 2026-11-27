# `primitives/simonstrings` (`v0.1.0`)

Package simonstrings implements Imre Simon's (TCS 1994) Sparse Minimal-Transition
String-Matching Automaton & Release-Stream Certifier (484th RawGo primitive).

Zero external or sibling RawGo dependencies (100% Go standard library).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/simonstrings` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/simonstrings"
)

func main() {
	spec := simonstrings.PresetSimonSpec("", "standalone-showcase")
	report, err := simonstrings.CertifySimonStrings(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type SimonAutomaton`** — SimonAutomaton stores spine characters P[0..m-1] plus sparse backward lists for target >= 2.
  - `func BuildSimonAutomaton(pat []byte) *SimonAutomaton` — BuildSimonAutomaton constructs the minimal sparse Simon automaton for pat in O(m) space.
  - `func (sa *SimonAutomaton) Search(text []byte) (matches []int, inspections int)` — Search executes Simon's sparse automaton over text, returning all match start positions and the number of character/transition inspections performed.
- **`type SimonReport`** — SimonReport summarizes a Simon sparse-automaton certification proof (484th Primitive).
  - `func CertifySimonStrings(spec SimonSpec) (*SimonReport, error)` — CertifySimonStrings executes Simon sparse-automaton certification and verifies TCS 1994 bounds.
- **`type SimonRule`** — SimonRule defines one release-stream signature certified via Simon's sparse DFA.
- **`type SimonRuleStat`** — SimonRuleStat records per-signature sparse transition counts and delay-bounded inspections.
- **`type SimonSpec`** — SimonSpec configures a Simon sparse-automaton release-stream certification run.
  - `func PresetSimonSpec(preset, scannerName string) SimonSpec` — PresetSimonSpec returns deterministic Simon sparse-automaton certification presets.

## Isolated Verification

```sh
cd primitives/simonstrings && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
