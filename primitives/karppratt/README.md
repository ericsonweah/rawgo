# `primitives/karppratt` (`v0.1.0`)

Package karppratt implements R. M. Karp, R. E. Miller & A. L. Rosenberg's
(Proc. 4th Annual ACM STOC, pp. 125-136, 1972, "Rapid Identification of Repeated
Patterns in Strings, Trees and Arrays") Doubling-Rank Subword Equivalence Dictionary
combined with Knuth-Morris-Pratt (SIAM J. Comput. 6(2):323-350, 1977) Strong-Border
& Galil/Simon Real-Time Delay-Bounded (1 deterministic transition per byte, 0 heap allocs)
String Matcher (577th standalone RawGo primitive).

Zero external or sibling RawGo dependencies. ScanInto performs zero heap allocations.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/karppratt` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/karppratt"
)

func main() {
	spec := karppratt.PresetKarpPrattSpec("", "standalone-showcase")
	report, err := karppratt.CertifyKarpPratt(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type KMRDoublingIndex`** — KMRDoublingIndex stores Karp-Miller-Rosenberg (STOC 1972) O(N log N) prefix-doubling equivalence classes R_k[i] for lengths 2^k, enabling O(1) subword equality queries.
  - `func BuildKMRDoublingIndex(text []byte) *KMRDoublingIndex` — BuildKMRDoublingIndex constructs the Karp-Miller-Rosenberg (1972) doubling-rank dictionary over text in O(N log^2 N) / O(N log N) levels without external dependencies.
  - `func (idx *KMRDoublingIndex) Levels() int` — Levels returns the number of Karp-Miller-Rosenberg doubling levels constructed.
  - `func (idx *KMRDoublingIndex) SubwordsEqual(i, j, length int) bool` — SubwordsEqual reports in O(1) time whether text[i : i+length] == text[j : j+length] using two overlapping 2^k KMR equivalence-rank pairs.
- **`type KarpPrattReport`** — KarpPrattReport summarizes a certified Wave 89 (577th) Karp-Miller-Rosenberg & Real-Time KMP scan.
  - `func CertifyKarpPratt(spec KarpPrattSpec) (*KarpPrattReport, error)` — CertifyKarpPratt executes Wave 89 (577th) Karp-Miller-Rosenberg & Real-Time KMP certification.
- **`type KarpPrattRuleStat`** — KarpPrattRuleStat captures per-signature KMR doubling-rank & real-time KMP invariants.
- **`type KarpPrattSpec`** — KarpPrattSpec configures a Wave 89 (577th) KMR doubling-rank & real-time KMP certification.
  - `func PresetKarpPrattSpec(preset, scannerName string) KarpPrattSpec` — PresetKarpPrattSpec returns canonical deterministic presets for Wave 89 (577th).
- **`type Matcher`** — Matcher implements a strict real-time (1 transition step per input byte) automaton backed by KMP strong-border failure links pi'[q] and precomputed alphabet transitions over compact active-character ranks (O(m * sigma_pat) compile workspace, 0 scan heap allocs).
  - `func Compile(pattern []byte) (*Matcher, error)` — Compile constructs a KMP strong-border + real-time O(1)-delay deterministic Matcher.
  - `func (m *Matcher) HeapWorkspaceBytes() int` — HeapWorkspaceBytes returns the dynamic heap workspace allocated during ScanInto (strictly 0 bytes).
  - `func (m *Matcher) MaxStrongDelay() int` — MaxStrongDelay returns the worst-case KMP strong-border chain depth (bounded by ceil(log_phi(m+1))).
  - `func (m *Matcher) Period() int` — Period returns the exact minimal period of the compiled pattern.
  - `func (m *Matcher) ScanInto(text []byte, dst []int) (int, ScanStats)` — ScanInto executes the real-time 1-transition-per-byte automaton with 0 heap allocations, while also verifying strong-border delay statistics in O(N) stack-only registers.
- **`type ScanStats`** — ScanStats captures deterministic real-time step, strong-border delay, and workspace metrics.
- **`type SignatureRule`** — SignatureRule configures a host kernel/LSM signature for Wave 89 (577th).

## Exported Functions

- `func FindKMRPatternOffsets(text, pat []byte) ([]int, int)` — FindPatternOffsets uses KMR doubling-rank equivalence over P + text to locate all exact occurrences of pat in idx.text.

## Isolated Verification

```sh
cd primitives/karppratt && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
