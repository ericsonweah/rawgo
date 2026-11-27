# `primitives/bannai` (`v0.1.0`)

Package bannai implements Bannai, I, Inenaga, Matsubara, Shinohara & Takeda's
(2017) Lyndon-Array & LCE algorithm and proof of the Runs Theorem rho(N) < N
("The \"Runs\" Theorem", SIAM Journal on Computing 46(5):1726-1740), extracting
every maximal periodicity via complementary (<_0, <_1) Lyndon roots and O(1)
RMQ longest common extension queries with zero external dependencies.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/bannai` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/bannai"
)

func main() {
	spec := bannai.PresetBannaiSpec("", "standalone-showcase")
	report, err := bannai.ScanBannai(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type BannaiMotifRule`** — BannaiMotifRule configures an operational trace motif audited alongside Lyndon runs.
- **`type BannaiMotifStat`** — BannaiMotifStat summarizes Lyndon-anchored maximal run telemetry for one motif.
- **`type BannaiReport`** — BannaiReport summarizes Bannai et al. (2017) Lyndon-Runs Theorem certification.
  - `func ScanBannai(spec BannaiSpec) (*BannaiReport, error)` — ScanBannai executes Bannai et al.'s (2017) Lyndon-Runs detector and certifies complementary unit Lyndon lengths min(ell_0[i], ell_1[i]) == 1 and rho(N) < N.
- **`type BannaiRun`** — BannaiRun represents a maximal run extracted from its canonical Lyndon root.
  - `func FindRunsBannai(s []byte) (runs []BannaiRun, ell0 []int, ell1 []int, lceQueries int)` — FindRunsBannai extracts all maximal runs in S using Bannai et al.'s (2017) 2N Lyndon-root LCE algorithm.
- **`type BannaiSpec`** — BannaiSpec configures a Bannai et al. (2017) Lyndon-Runs trace scan.
  - `func PresetBannaiSpec(preset, scannerName string) BannaiSpec` — PresetBannaiSpec returns deterministic observability presets for Bannai et al. (2017) Lyndon-Runs scanning.

## Exported Functions

- `func ComputeLyndonArray(s []byte, invert bool) []int` — ComputeLyndonArray computes the longest Lyndon prefix length ell[i] at every i in 0..n-1 under either standard order (invert=false) or inverted byte order (invert=true) via Next Smaller Suffix (NSS) monotone stack over inverse suffix ranks (Bannai et al. Lemma 3.2).

## Isolated Verification

```sh
cd primitives/bannai && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
