# `primitives/karpmillerrosenberg` (`v0.1.0`)

Package karpmillerrosenberg implements Richard M. Karp, Raymond E. Miller, and
Arnold L. Rosenberg's (1972, Proc. 4th ACM STOC pp. 125-136, "Rapid Identification
of Repeated Patterns in Strings, Trees and Arrays") O(N log N) prefix-doubling
equivalence-naming repeated-motif detector as RawGo's 527th standalone zero-dependency primitive.

KMR builds canonical integer equivalence-class ranks rank[k][i] for power-of-two lengths 2^k
via deterministic pair renumbering (rank[k-1][i], rank[k-1][i + 2^{k-1}]), and tests equality
of arbitrary length-L substrings in O(1) via overlapping 2^floor(log2 L) block pairs.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/karpmillerrosenberg` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/karpmillerrosenberg"
)

func main() {
	spec := karpmillerrosenberg.PresetKarpMillerRosenbergSpec("", "standalone-showcase")
	report, err := karpmillerrosenberg.ScanKarpMillerRosenberg(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type KMRIndex`** — KMRIndex holds all power-of-two equivalence-class levels rank[k][0..N-2^k].
  - `func BuildKMR(s string) *KMRIndex` — BuildKMR constructs Karp-Miller-Rosenberg equivalence classes for all 2^k <= len(s).
  - `func (idx *KMRIndex) LongestRepeatedSubstring() (maxLen int, sample string, occurrences int)` — LongestRepeatedSubstring finds the exact maximum length L of a substring occurring >= 2 times via binary search over KMR keys.
  - `func (idx *KMRIndex) MaxRepeatAtLength(L int) (bool, int, int)` — MaxRepeatAtLength checks whether s contains any repeated substring of length L >= 1 using O(1) KMR pair keys, returning (exists, earliestPos, maxCount).
  - `func (idx *KMRIndex) VerifyBijection() bool` — VerifyBijection checks that at every doubling level k, rank[k][i] == rank[k][j] iff Text[i:i+2^k] == Text[j:j+2^k].
- **`type KarpMillerRosenbergReport`** — KarpMillerRosenbergReport summarizes a KMR (1972) repeated-motif trace audit.
  - `func ScanKarpMillerRosenberg(spec KarpMillerRosenbergSpec) (*KarpMillerRosenbergReport, error)` — ScanKarpMillerRosenberg executes KMR (1972) prefix-doubling repeated-motif detection across all streams.
- **`type KarpMillerRosenbergSpec`** — KarpMillerRosenbergSpec configures a KMR (1972) repeated-motif observability scan.
  - `func PresetKarpMillerRosenbergSpec(preset, scannerName string) KarpMillerRosenbergSpec` — PresetKarpMillerRosenbergSpec returns deterministic multi-span observability motif presets.
- **`type StreamAudit`** — StreamAudit records per-stream KMR doubling levels, longest repeated motif, and oracle checks.
- **`type TraceSpanStream`** — TraceSpanStream defines a multi-span trace string inspected for repeated livelock motifs.

## Isolated Verification

```sh
cd primitives/karpmillerrosenberg && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
