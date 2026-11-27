# `primitives/apostolico` (`v0.1.0`)

Package apostolico implements Apostolico & Crochemore's ( Theoretical Computer Science 1991 )
optimal O(N) string-matching algorithm guaranteeing <= ceil(3*N/2) character comparisons
by skipping re-inspection of unary border prefixes via 100% Go standard library.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/apostolico` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/apostolico"
)

func main() {
	spec := apostolico.PresetApostolicoSpec("", "standalone-showcase")
	report, err := apostolico.CertifyApostolico(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ACRuleSpec`** — ACRuleSpec defines one release-stream signature verified via Apostolico-Crochemore.
- **`type ACRuleStat`** — ACRuleStat records per-signature unary prefix skip ell and 3N/2 comparison telemetry.
- **`type ApostolicoReport`** — ApostolicoReport certifies <= ceil(3N/2) comparisons per rule, prefix-skip validity, and oracle parity.
  - `func CertifyApostolico(spec ApostolicoSpec) (*ApostolicoReport, error)` — CertifyApostolico executes Apostolico-Crochemore scanning and certifies <= ceil(3N/2) comparisons and oracle parity.
- **`type ApostolicoSpec`** — ApostolicoSpec configures a multi-signature 3N/2-bounded release-stream certification run.
  - `func PresetApostolicoSpec(preset, scannerName string) ApostolicoSpec` — PresetApostolicoSpec returns deterministic Apostolico-Crochemore 3N/2 stream scenarios.

## Exported Functions

- `func BuildTaggedKMPNext(pattern []byte) (kmpNext []int, ell int)` — BuildTaggedKMPNext builds the (m+1)-entry tagged KMP shift table kmpNext and minimal non-unary offset ell.
- `func SearchApostolicoCrochemore(text, pattern []byte) (matches []int, comps int, ell int, tableOK bool, err error)` — SearchApostolicoCrochemore locates all occurrences of pattern in text using <= ceil(3*N/2) comparisons.

## Isolated Verification

```sh
cd primitives/apostolico && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
