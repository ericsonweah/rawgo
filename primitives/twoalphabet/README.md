# `primitives/twoalphabet` (`v0.1.0`)

Package twoalphabet implements an Ordered-Alphabet Constant-Extra-Space
Critical-Factorization String-Matching Certifier (541st standalone RawGo
primitive, zero external/sibling dependencies), grounded in D. Breslauer,
L. Colussi & L. Toniolo (Journal of Algorithms 29(1):18-67, 1998),
M. Crochemore & D. Perrin (JACM 38(3):650-674, 1991), and M. Crochemore,
C. Hancart & T. Lecroq (Algorithms on Strings, Cambridge Univ. Press, 2007).

Using dual lexicographic maximal-suffix computation under (<) and (>), the
matcher computes the critical factorization split ell and global shift period
in O(m) time using O(1) extra scalar registers (zero O(m) shift arrays) and
scans text streams in <= 2N - m + 1 byte comparisons with 0 heap allocations.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/twoalphabet` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/twoalphabet"
)

func main() {
	spec := twoalphabet.PresetTwoAlphabetSpec("", "standalone-showcase")
	report, err := twoalphabet.CertifyTwoAlphabet(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CompiledPattern`** — CompiledPattern holds the O(1)-extra-space critical factorization of a pattern.
  - `func Compile(pattern string) (CompiledPattern, error)` — Compile computes the O(1)-extra-space dual-order critical factorization of pattern.
  - `func (cp CompiledPattern) ScanZeroAlloc(text string, onMatch func(pos int)) (matches, alignments, prefixSkips, comps int)` — ScanZeroAlloc executes the constant-extra-space critical-factorization scan over text using 0 heap allocations and returning (matchesCount, alignments, prefixSkips, byteComparisons).
- **`type SignatureRule`** — SignatureRule defines a single LSM / seccomp audit pattern rule.
- **`type TwoAlphabetReport`** — TwoAlphabetReport is the immutable mathematical certificate produced by CertifyTwoAlphabet.
  - `func CertifyTwoAlphabet(spec TwoAlphabetSpec) (*TwoAlphabetReport, error)` — CertifyTwoAlphabet compiles all ordered-alphabet critical factorizations, scans the stream, cross-checks every rule against brute-force positions and <= 2N comparison bounds, and emits a SHA-256 proof.
- **`type TwoAlphabetRuleStats`** — TwoAlphabetRuleStats captures per-signature constant-space scan telemetry.
- **`type TwoAlphabetSpec`** — TwoAlphabetSpec configures a Two-Alphabet / Ordered-Alphabet scan run.
  - `func PresetTwoAlphabetSpec(preset, scannerName string) TwoAlphabetSpec` — PresetTwoAlphabetSpec returns deterministic host seccomp/LSM ordered-alphabet presets.

## Isolated Verification

```sh
cd primitives/twoalphabet && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
