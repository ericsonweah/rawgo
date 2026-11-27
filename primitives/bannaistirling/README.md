# `primitives/bannaistirling` (`v0.1.0`)

Package bannaistirling implements an Exact Minimum String-Attractor
gamma*(w), LZ77 Phrase-Attractor Bound, and Subword-Spanning Structural
Certifier (547th standalone RawGo primitive, zero external/sibling
dependencies), grounded in D. Kempa & N. Prezza (STOC 2018, pp. 827-840 —
"At the Roots of Dictionary Compression: String Attractors") and H. Bannai
et al. (Combinatorial Pattern Matching — String Attractors & Repetitiveness).

A set Gamma subseteq {0..N-1} is a string attractor of w iff every non-empty
substring u of w has at least one occurrence w[i..j] = u containing some
p in Gamma. This primitive computes both the LZ77 phrase-end attractor of
size z(w) and an exact minimum-cardinality string attractor Gamma*(w) of
size gamma(w), proving |Sigma(w)| <= gamma(w) <= z(w) <= N and exact
minimality (no subset of size gamma(w)-1 spans all substrings).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/bannaistirling` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/bannaistirling"
)

func main() {
	spec := bannaistirling.PresetBannaiStirlingSpec("", "standalone-showcase")
	report, err := bannaistirling.ScanBannaiStirling(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type BannaiStirlingReport`** — BannaiStirlingReport is the immutable SHA-256 certificate returned by ScanBannaiStirling.
  - `func ScanBannaiStirling(spec BannaiStirlingSpec) (*BannaiStirlingReport, error)` — ScanBannaiStirling certifies minimum string attractors gamma(w) and Kempa-Prezza bounds across all streams.
- **`type BannaiStirlingSpec`** — BannaiStirlingSpec configures a minimum string-attractor & LZ77 scan.
  - `func PresetBannaiStirlingSpec(preset, scannerName string) BannaiStirlingSpec` — PresetBannaiStirlingSpec returns deterministic observability span-trace presets.
- **`type BannaiStirlingStreamAudit`** — BannaiStirlingStreamAudit captures per-stream string-attractor and LZ77 invariants.
- **`type TraceStreamSpec`** — TraceStreamSpec defines a single telemetry trace word to certify.

## Exported Functions

- `func ExactMinimumStringAttractor(s string) (best []int, distinctSubs int, alphabetSize int, err error)` — ExactMinimumStringAttractor computes a minimum-cardinality string attractor Gamma*(s) for strings up to length 64 using bitmask hitting-set search over distinct substrings.
- `func LZ77Attractor(s string) []int` — LZ77Attractor computes the greedy LZ77 parsing where each phrase is either a fresh character or the longest prefix of s[i:] occurring earlier in s[:i+len-1] (self-overlapping allowed as long as start < i), placing an attractor point at the end of each phrase.
- `func VerifyStringAttractor(s string, gamma []int) bool` — VerifyStringAttractor checks by brute force that every non-empty substring of s has at least one occurrence [i..j] containing an element of gamma.

## Isolated Verification

```sh
cd primitives/bannaistirling && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
