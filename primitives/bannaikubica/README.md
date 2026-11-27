# `primitives/bannaikubica` (`v0.1.0`)

Package bannaikubica implements Bannai, I, Inenaga, Nakashima, Takeda &
Tsuruta's Exact Lyndon-Tree & L-Root Runs Theorem (rho(N) < N) Certifier
(563rd standalone RawGo primitive, zero external/sibling dependencies),
grounded in H. Bannai, T. I, S. Inenaga, Y. Nakashima, M. Takeda & K. Tsuruta
(SIAM Journal on Computing 46(5):1501-1514, 2017 — "The 'Runs' Theorem").

Constructs explicit Chen-Fox-Lyndon standard-factorization Lyndon trees under
both forward (<_0) and inverted (<_1) alphabet orders (certifying u <_alpha v
and Lyndon primitivity at all internal split nodes), extracts longest Lyndon
roots l_0[i], l_1[i], maps every maximal run r = (b, e, p) to an explicit
witnessing L-root, and verifies rho(N) < N, sum(e_r) < 3*N, and 100% set
equality against an independent brute-force periodicity oracle.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/bannaikubica` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/bannaikubica"
)

func main() {
	spec := bannaikubica.PresetBannaiKubicaSpec("", "standalone-showcase")
	report, err := bannaikubica.ScanBannaiKubica(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type BannaiKubicaReport`** — BannaiKubicaReport is the immutable SHA-256 certificate returned by ScanBannaiKubica.
  - `func ScanBannaiKubica(spec BannaiKubicaSpec) (*BannaiKubicaReport, error)` — ScanBannaiKubica audits observability trace streams using Bannai et al.'s (2017) Lyndon-tree runs certifier and returns a SHA-256 signed report.
- **`type BannaiKubicaSpec`** — BannaiKubicaSpec configures a Bannai et al. (2017) Lyndon-tree runs scan.
  - `func PresetBannaiKubicaSpec(preset, scannerName string) BannaiKubicaSpec` — PresetBannaiKubicaSpec returns canonical observability span trace presets for bannaikubica (563rd).
- **`type BannaiKubicaStreamAudit`** — BannaiKubicaStreamAudit stores per-stream Lyndon-tree & runs theorem invariants.
- **`type LyndonRunsCertificate`** — LyndonRunsCertificate holds the complete Bannai et al. (2017) proof for one word.
  - `func CertifyString(text string) LyndonRunsCertificate` — CertifyString runs Bannai et al.'s (2017) Lyndon-tree & L-root runs certifier on text.
- **`type LyndonTreeNode`** — LyndonTreeNode represents a node [Left .. Right) in the standard-factorization Lyndon tree of sentinel-prepended word ~w[0..N].
- **`type MaximalRun`** — MaximalRun represents a maximal periodicity w[Start .. End] of minimal period Period together with its witnessing Bannai et al. (2017) Lyndon root [LRootStart .. LRootStart+Period-1].
- **`type TraceStreamSpec`** — TraceStreamSpec configures one observability span trace word to audit.

## Isolated Verification

```sh
cd primitives/bannaikubica && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
