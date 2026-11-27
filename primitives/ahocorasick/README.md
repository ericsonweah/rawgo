# `primitives/ahocorasick` (`v0.1.0`)

Package ahocorasick implements Aho & Corasick's (1975, CACM 18(6):333-340)
O(N + M + Z) multi-pattern failure-link automaton with compressed dictionary-suffix
output chains for zero-backtracking host supervision stream scanning.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/ahocorasick` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/ahocorasick"
)

func main() {
	spec := ahocorasick.PresetAhoCorasickSpec("", "standalone-showcase")
	report, err := ahocorasick.CertifyAhoCorasick(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type AhoCorasickReport`** — AhoCorasickReport summarizes an Aho-Corasick O(N + M + Z) failure-automaton scan.
  - `func CertifyAhoCorasick(spec AhoCorasickSpec) (*AhoCorasickReport, error)` — CertifyAhoCorasick builds the Aho-Corasick failure + dictionary-suffix automaton and scans AuditStream in O(N + M + Z).
- **`type AhoCorasickSpec`** — AhoCorasickSpec configures an Aho-Corasick multi-pattern stream certification run.
  - `func PresetAhoCorasickSpec(preset, scannerName string) AhoCorasickSpec` — PresetAhoCorasickSpec returns one of three deterministic host audit stream scenarios.
- **`type PatternMatchHit`** — PatternMatchHit records one exact multi-pattern occurrence emitted via trie or dictionary-suffix link.
- **`type SignaturePattern`** — SignaturePattern defines one threat or telemetry pattern in the Aho-Corasick dictionary.

## Isolated Verification

```sh
cd primitives/ahocorasick && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
