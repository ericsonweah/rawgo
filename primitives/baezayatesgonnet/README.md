# `primitives/baezayatesgonnet` (`v0.1.0`)

Package baezayatesgonnet implements Ricardo A. Baeza-Yates and Gaston H. Gonnet's
("A New Approach to Text Searching", Communications of the ACM 35(10):74-82, 1992)
bit-parallel Shift-Or / Bitap exact and k-mismatch (Hamming distance <= k) string
and multi-signature audit stream matcher (609th standalone RawGo primitive).

For a pattern P of length m <= 63 over byte alphabet Sigma = [0..255], active-low
character masks B[c] store a 0 at bit i iff P[i] == c (and 1 otherwise). Maintaining
k+1 64-bit state registers R[0..k] initialized to all-ones (^uint64(0)), each input
byte c = T[j] updates:

	R'[0] = (R[0] << 1) | B[c]
	R'[d] = ((R[d] << 1) | B[c]) & (R[d-1] << 1)    for 1 <= d <= k

Bit m-1 of R'[d] is 0 if and only if j >= m-1 and Hamming(P, T[j-m+1 : j+1]) <= d,
executing in O(ceil(m/w) * k * n) word operations with zero scan heap allocations.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/baezayatesgonnet` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/baezayatesgonnet"
)

func main() {
	spec := baezayatesgonnet.PresetBaezaYatesGonnetSpec("", "standalone-showcase")
	report, err := baezayatesgonnet.CertifyBaezaYatesGonnet(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type Automaton`** — Automaton holds immutable precomputed Shift-Or character bitmasks for a set of Rules.
  - `func Compile(rules []Rule) (*Automaton, error)` — Compile precomputes 256-entry 64-bit active-low Shift-Or bitmask tables per Rule.
  - `func (a *Automaton) Scan(text []byte) ([]Match, int)` — Scan returns all exact and k-mismatch matches sorted deterministically by (Start, End, RuleID).
  - `func (a *Automaton) ScanZeroAlloc(text []byte, onMatch func(ruleIdx, start, end, mismatches int)) (matches int, wordOps int)` — ScanZeroAlloc executes the Baeza-Yates & Gonnet (1992) Shift-Or / k-mismatch Bitap automaton over text using stack-allocated uint64 registers with zero heap allocations. It returns total matches and total word-level bit transitions performed.
- **`type BaezaYatesGonnetReport`** — BaezaYatesGonnetReport summarizes deterministic Shift-Or / Bitap certification metrics.
  - `func CertifyBaezaYatesGonnet(spec BaezaYatesGonnetSpec) (*BaezaYatesGonnetReport, error)` — CertifyBaezaYatesGonnet compiles the Shift-Or / k-mismatch automaton, scans all streams, cross-checks every match against the brute-force Hamming oracle, and emits a SHA-256 proof.
- **`type BaezaYatesGonnetSpec`** — BaezaYatesGonnetSpec configures a multi-stream Shift-Or / k-mismatch certification run.
  - `func PresetBaezaYatesGonnetSpec(preset, scannerName string) BaezaYatesGonnetSpec` — PresetBaezaYatesGonnetSpec returns canonical host-audit Shift-Or / k-mismatch presets.
- **`type Match`** — Match records one exact or k-mismatch occurrence in a scanned byte stream.
  - `func BruteForceOracle(rules []Rule, text []byte) []Match` — BruteForceOracle computes the exact sliding-window Hamming distance reference matches.
- **`type Rule`** — Rule defines one exact or k-mismatch signature rule compiled into Shift-Or bitmasks.
- **`type StreamSample`** — StreamSample represents a named host audit stream inspected by CertifyBaezaYatesGonnet.

## Isolated Verification

```sh
cd primitives/baezayatesgonnet && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
