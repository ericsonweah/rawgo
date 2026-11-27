# `primitives/fraenkelsquares` (`v0.1.0`)

Package fraenkelsquares implements A. S. Fraenkel & J. Simpson's
(Journal of Combinatorial Theory, Series A 82(1):112-120, 1998, "How Many Squares Can a
String Contain?") & L. Ilie's (Theoretical Computer Science 380(3):373-376, 2007,
"A Note on the Number of Squares in a Word") Rightmost-Occurrence Three-Squares Prefix Lemma
(at most 2 rightmost-occurring distinct squares start at any position i) & Tight
Distinct-Squares (sigma(N) <= 2N - 2) Span Certifier (583rd standalone RawGo primitive).

Zero external or sibling RawGo dependencies.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/fraenkelsquares` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/fraenkelsquares"
)

func main() {
	spec := fraenkelsquares.PresetFraenkelSquaresSpec("", "standalone-showcase")
	report, err := fraenkelsquares.ScanFraenkelSquares(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type FraenkelSquaresReport`** — FraenkelSquaresReport summarizes a certified Wave 90 (583rd) Fraenkel-Simpson & Ilie scan.
  - `func ScanFraenkelSquares(spec FraenkelSquaresSpec) (*FraenkelSquaresReport, error)` — ScanFraenkelSquares executes Wave 90 (583rd) Fraenkel-Simpson Three-Squares Prefix Lemma & Ilie bound certification.
- **`type FraenkelSquaresSpec`** — FraenkelSquaresSpec configures a Wave 90 (583rd) Three-Squares Prefix Lemma & Distinct-Squares scan.
  - `func PresetFraenkelSquaresSpec(preset, scannerName string) FraenkelSquaresSpec` — PresetFraenkelSquaresSpec returns canonical deterministic presets for Wave 90 (583rd).
- **`type FraenkelStreamAudit`** — FraenkelStreamAudit records per-stream Three-Squares Prefix Lemma (maxRightmost <= 2) & Ilie sigma(N) <= 2N - 2 invariants.
- **`type TraceStream`** — TraceStream configures a symbolic observability span sequence.

## Isolated Verification

```sh
cd primitives/fraenkelsquares && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
