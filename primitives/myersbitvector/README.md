# `primitives/myersbitvector` (`v0.1.0`)

Package myersbitvector implements Gene Myers's (J. ACM 46(3):395-415, 1999)
O(nm/w) Bit-Parallel Levenshtein Edit-Distance Differential-Vector Matcher
(613th standalone RawGo primitive, zero external or sibling dependencies).

Myers's bit-vector algorithm encodes vertical dynamic-programming column
differences VP[i] = (C[i,j] - C[i-1,j] == +1) and
VN[i] = (C[i,j] - C[i-1,j] == -1) in 64-bit machine words, propagating full
Levenshtein insertions, deletions, and substitutions in O(1) word operations
per byte with zero heap allocations on ScanZeroAlloc.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/myersbitvector` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/myersbitvector"
)

func main() {
	spec := myersbitvector.PresetMyersBitVectorSpec("", "standalone-showcase")
	report, err := myersbitvector.CertifyMyersBitVector(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type MatchHit`** — MatchHit records an end-offset where C[m, j] <= MaxEdits.
- **`type Matcher`** — Matcher holds precompiled 256-entry character equality masks for zero-alloc Myers bit-vector scanning.
  - `func Compile(rules []SignatureRule) (*Matcher, error)` — Compile builds a zero-allocation Myers (1999) bit-vector multi-signature matcher.
  - `func (mt *Matcher) ScanZeroAlloc(text []byte, onHit func(hit MatchHit)) int` — ScanZeroAlloc scans text across all compiled rules with zero heap allocations, invoking onHit whenever column edit distance C[m, j] <= rule.MaxEdits.
- **`type MyersBitVectorReport`** — MyersBitVectorReport records certified Myers (1999) bit-vector scan metrics and oracle agreement.
  - `func CertifyMyersBitVector(spec MyersBitVectorSpec) (*MyersBitVectorReport, error)` — CertifyMyersBitVector compiles spec.Rules, runs zero-alloc Myers bit-vector scanning across all streams, cross-checks every hit against Sellers's O(nm) dynamic-programming edit-distance oracle, and seals a SHA-256 receipt.
- **`type MyersBitVectorSpec`** — MyersBitVectorSpec configures a host/control-plane Myers (1999) certification run.
  - `func PresetMyersBitVectorSpec(preset, scannerName string) MyersBitVectorSpec` — PresetMyersBitVectorSpec returns deterministic clean, warn, and breach presets for Wave 98 (613th).
- **`type SignatureRule`** — SignatureRule configures one exact or k-edit (Levenshtein) audit signature.

## Exported Functions

- `func SellersOracleColumnScores(pattern, text []byte) []int` — SellersOracleColumnScores computes exact unanchored Sellers (1980) O(nm) DP column edit distances C[m, j] for every j in 0..len(text)-1 as an independent verification oracle.

## Isolated Verification

```sh
cd primitives/myersbitvector && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
