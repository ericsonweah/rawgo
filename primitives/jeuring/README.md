# `primitives/jeuring` (`v0.1.0`)

Package jeuring implements Johan Jeuring's (1994, Science of Computer Programming
22(1-2):137-165, "The Derivation of On-Line Algorithms, with an Application to Finding
Palindromes") online linear-time streaming maximal palindromic suffix, prefix, and
center-radius symmetry detector as RawGo's 523rd standalone zero-dependency primitive.

Processing each trace byte S[i] strictly online (i = 0..N-1) over 2N+1 inter-character/character
centers c in 0..2N, Jeuring's online invariant maintains the active leftmost center c_tail whose
palindrome reaches the current right stream boundary i+1, reusing reflected center radii R[2*c0 - c]
without re-inspecting mirrored characters. Total online character comparisons are bounded by <= 3N.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/jeuring` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/jeuring"
)

func main() {
	spec := jeuring.PresetJeuringSpec("", "standalone-showcase")
	report, err := jeuring.ScanJeuring(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type JeuringReport`** — JeuringReport summarizes a complete Jeuring (1994) online palindromic symmetry audit.
  - `func ScanJeuring(spec JeuringSpec) (*JeuringReport, error)` — ScanJeuring executes Jeuring's (1994) online palindromic symmetry audit across all configured streams.
- **`type JeuringSpec`** — JeuringSpec configures a Jeuring (1994) online palindromic trace symmetry scan.
  - `func PresetJeuringSpec(preset, scannerName string) JeuringSpec` — PresetJeuringSpec returns deterministic observability span symmetry presets.
- **`type OnlineResult`** — OnlineResult holds the complete online prefix trajectory and finalized center radii for one string S[0..N-1].
  - `func ScanOnline(s string) OnlineResult` — ScanOnline executes Jeuring's (1994) online linear-time palindrome state machine byte-by-byte.
- **`type StreamAudit`** — StreamAudit records per-stream online Jeuring invariants and rollback-symmetry metrics.
- **`type TraceStreamWindow`** — TraceStreamWindow defines an observability span token stream audited online for palindromic rollback loops.

## Isolated Verification

```sh
cd primitives/jeuring && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
