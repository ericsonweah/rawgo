# `primitives/deolindalyndon` (`v0.1.0`)

Package deolindalyndon implements a Standard Right-Lyndon Tree, Duval
Chen-Fox-Lyndon Factorization, and Subword-Run Structural Certifier (543rd
standalone RawGo primitive, zero external/sibling dependencies), grounded in
H. Bannai, T. I, S. Inenaga, Y. Nakashima, M. Takeda & K. Tsuruta (SIAM J.
Comput. 46(5):1501-1514, 2017 — "The 'Runs' Theorem"), M. Crochemore et al.
(Journal of Discrete Algorithms 26:49-58, 2014), and M. Lothaire
(Combinatorics on Words, Ch. 5).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/deolindalyndon` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/deolindalyndon"
)

func main() {
	spec := deolindalyndon.PresetDeolindaLyndonSpec("", "standalone-showcase")
	report, err := deolindalyndon.ScanDeolindaLyndon(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type DeolindaLyndonReport`** — DeolindaLyndonReport is the immutable mathematical certificate returned by ScanDeolindaLyndon.
  - `func ScanDeolindaLyndon(spec DeolindaLyndonSpec) (*DeolindaLyndonReport, error)` — ScanDeolindaLyndon certifies CFL factorizations, Standard Right Lyndon splits, and Bannai Runs < N.
- **`type DeolindaLyndonSpec`** — DeolindaLyndonSpec configures a Lyndon-tree and subword-run structural scan.
  - `func PresetDeolindaLyndonSpec(preset, scannerName string) DeolindaLyndonSpec` — PresetDeolindaLyndonSpec returns deterministic observability span-trace presets.
- **`type DeolindaLyndonStreamAudit`** — DeolindaLyndonStreamAudit captures per-stream CFL, Standard Right Split, and Lyndon-Run invariants.
- **`type MaximalRun`** — MaximalRun represents a maximal periodic run [Start..End] (inclusive) of minimal period Period.
  - `func ExtractLyndonRuns(s string) (runs []MaximalRun, treeNodes int)` — ExtractLyndonRuns extracts all maximal periodic runs via Bannai et al. dual-order LLF + bidirectional extension.
- **`type TraceStreamSpec`** — TraceStreamSpec defines a single telemetry trace word to factorize and certify.

## Exported Functions

- `func DuvalCFL(s string) []string` — DuvalCFL computes Duval's linear-time Chen-Fox-Lyndon factorization of s.
- `func StandardRightSplit(w string) (string, string, bool)` — StandardRightSplit computes the Standard Right Factorization (u, v) of a Lyndon word w (|w| >= 2), where v is the longest proper suffix of w that is itself a Lyndon word.

## Isolated Verification

```sh
cd primitives/deolindalyndon && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
