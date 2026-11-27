# `primitives/bndm` (`v0.1.0`)

Package bndm implements Navarro & Raffinot's (Algorithmica 2000) Backward
Nondeterministic DAWG Matching (BNDM) sublinear bit-parallel string search
and release-stream certifier using 100% Go standard library.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/bndm` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/bndm"
)

func main() {
	spec := bndm.PresetBNDMSpec("", "standalone-showcase")
	report, err := bndm.CertifyBNDM(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type BNDMReport`** — BNDMReport certifies Navarro-Raffinot BNDM sublinear leaps and naive-oracle parity.
  - `func CertifyBNDM(spec BNDMSpec) (*BNDMReport, error)` — CertifyBNDM executes Navarro-Raffinot BNDM scanning and verifies sublinear skip & oracle parity.
- **`type BNDMRuleSpec`** — BNDMRuleSpec defines one BNDM reverse-DAWG signature (1 <= len(Pattern) <= 64).
- **`type BNDMRuleStat`** — BNDMRuleStat records per-signature backward DAWG leap and byte-skip telemetry.
- **`type BNDMSpec`** — BNDMSpec configures a multi-signature BNDM sublinear stream certification run.
  - `func PresetBNDMSpec(preset, scannerName string) BNDMSpec` — PresetBNDMSpec returns deterministic Navarro-Raffinot BNDM stream certification scenarios.

## Exported Functions

- `func BuildReverseMask(pattern []byte) ([256]uint64, uint64, error)` — BuildReverseMask constructs the 256-entry 64-bit reverse pattern bitmask B[c]: bit (m - 1 - j) of B[c] is 1 iff pattern[j] == c.
- `func SearchBNDM(text, pattern []byte) (matches []int, inspections int, leaps int, maxLeap int, maskOK bool, err error)` — SearchBNDM scans text right-to-left inside each m-byte window via bit-parallel reverse DAWG simulation, advancing by the longest matched prefix shift `last`.

## Isolated Verification

```sh
cd primitives/bndm && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
