# `primitives/zhutakaoka` (`v0.1.0`)

Package zhutakaoka implements R. F. Zhu & T. Takaoka's (1987) two-character
hashed Boyer-Moore string matching algorithm ("On Improving the Average Case
of the Boyer-Moore String Matching Algorithm", The Computer Journal 30(3):257-267),
combining a 256x256 two-byte bad-character shift table ztBc[T[i+m-2]][T[i+m-1]]
with exact Boyer-Moore strong good-suffix shifts with zero external dependencies.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/zhutakaoka` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/zhutakaoka"
)

func main() {
	spec := zhutakaoka.PresetZhuTakaokaSpec("", "standalone-showcase")
	report, err := zhutakaoka.CertifyZhuTakaoka(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ZhuTakaokaReport`** — ZhuTakaokaReport summarizes Zhu-Takaoka (1987) two-byte Boyer-Moore stream certification.
  - `func CertifyZhuTakaoka(spec ZhuTakaokaSpec) (*ZhuTakaokaReport, error)` — CertifyZhuTakaoka executes Zhu-Takaoka (1987) scanning across all rules and verifies brute-force oracle parity.
- **`type ZhuTakaokaRule`** — ZhuTakaokaRule defines one signature rule scanned via Zhu-Takaoka's dual shift tables.
- **`type ZhuTakaokaRuleStat`** — ZhuTakaokaRuleStat records per-signature 2-byte bad-char vs good-suffix stride telemetry.
- **`type ZhuTakaokaScanResult`** — ZhuTakaokaScanResult captures detailed match offsets and dual-table stride telemetry.
  - `func SearchZhuTakaoka(text []byte, tbl *ZhuTakaokaTable) ZhuTakaokaScanResult` — SearchZhuTakaoka scans text using Zhu-Takaoka's max(bmGs[j], ztBc[T[i+m-2]][T[i+m-1]]) shift rule.
- **`type ZhuTakaokaSpec`** — ZhuTakaokaSpec configures a multi-rule Zhu-Takaoka stream certification run.
  - `func PresetZhuTakaokaSpec(preset, scannerName string) ZhuTakaokaSpec` — PresetZhuTakaokaSpec returns deterministic server stream presets for Zhu-Takaoka (1987) scanning.
- **`type ZhuTakaokaTable`** — ZhuTakaokaTable stores the precomputed 256x256 2-byte bad-character table and strong good-suffix shifts.
  - `func BuildZhuTakaokaTable(pattern []byte) (*ZhuTakaokaTable, error)` — BuildZhuTakaokaTable precomputes ztBc[256][256] and strong good-suffix bmGs[0..m-1].

## Isolated Verification

```sh
cd primitives/zhutakaoka && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
