# `primitives/karkkainensanders` (`v0.1.0`)

Package karkkainensanders implements the Burkhardt-Karkkainen-Sanders (JACM 2006)
Difference-Cover Modulo 7 (DC7 = {1, 2, 4} mod 7) Sublinear-Sample Linear Suffix
& LCP Scanner (486th standalone RawGo primitive).

Zero external or sibling RawGo dependencies (100% Go standard library).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/karkkainensanders` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/karkkainensanders"
)

func main() {
	spec := karkkainensanders.PresetKarkkainenSandersSpec("", "standalone-showcase")
	report, err := karkkainensanders.ScanKarkkainenSanders(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type KarkkainenSandersFactor`** — KarkkainenSandersFactor defines one telemetry factor queried over the DC7 suffix index.
- **`type KarkkainenSandersFactorStat`** — KarkkainenSandersFactorStat records per-factor SA interval and Kasai LCP span.
- **`type KarkkainenSandersReport`** — KarkkainenSandersReport summarizes a Difference-Cover DC7 suffix scan (486th Primitive).
  - `func ScanKarkkainenSanders(spec KarkkainenSandersSpec) (*KarkkainenSandersReport, error)` — ScanKarkkainenSanders executes Difference-Cover DC7 suffix construction and factor verification.
- **`type KarkkainenSandersSpec`** — KarkkainenSandersSpec configures a Difference-Cover DC7 suffix/LCP scan.
  - `func PresetKarkkainenSandersSpec(preset, scannerName string) KarkkainenSandersSpec` — PresetKarkkainenSandersSpec returns deterministic DC7 suffix-scan presets.

## Exported Functions

- `func BuildDC7SuffixArray(text []byte) (sa []int, rank []int, lcp []int, sampleCnt int, depth int, maxDelta int, coverValid bool)` — BuildDC7SuffixArray constructs SA, Rank, and LCP via Burkhardt-Karkkainen DC7 = {1,2,4} mod 7.

## Isolated Verification

```sh
cd primitives/karkkainensanders && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
