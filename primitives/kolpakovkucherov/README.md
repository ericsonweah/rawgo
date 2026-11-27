# `primitives/kolpakovkucherov` (`v0.1.0`)

Package kolpakovkucherov implements Roman Kolpakov & Gregory Kucherov's (1999)
maximal runs (maximal fractional periodicities of exponent >= 2) detector
("Finding Maximal Repetitions in a Word in Linear Time", 40th IEEE FOCS,
pp. 596-604), certifying the Run Theorem bounds rho(N) < N and sum(e) < 2N
with zero external dependencies.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/kolpakovkucherov` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/kolpakovkucherov"
)

func main() {
	spec := kolpakovkucherov.PresetKolpakovSpec("", "standalone-showcase")
	report, err := kolpakovkucherov.ScanKolpakovKucherov(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type KolpakovMotifRule`** — KolpakovMotifRule configures an operational trace motif audited alongside maximal runs.
- **`type KolpakovMotifStat`** — KolpakovMotifStat summarizes maximal fractional run telemetry for one motif.
- **`type KolpakovReport`** — KolpakovReport summarizes Kolpakov-Kucherov (1999) maximal runs trace certification.
  - `func ScanKolpakovKucherov(spec KolpakovSpec) (*KolpakovReport, error)` — ScanKolpakovKucherov executes Kolpakov-Kucherov maximal runs detection and certifies the Run Theorem (rho(N) < N and sum(e) < 2N) plus exact brute-force oracle agreement.
- **`type KolpakovSpec`** — KolpakovSpec configures a Kolpakov-Kucherov maximal runs trace scan.
  - `func PresetKolpakovSpec(preset, scannerName string) KolpakovSpec` — PresetKolpakovSpec returns deterministic observability presets for Kolpakov-Kucherov (1999) maximal runs.
- **`type MaximalRun`** — MaximalRun represents a maximal periodicity S[Left : Right+1] with shortest primitive period Period >= 1 and length Length = Right - Left + 1 >= 2*Period, which cannot be extended by 1 character left or right while preserving Period.
  - `func FindAllMaximalRuns(s []byte) ([]MaximalRun, int)` — FindAllMaximalRuns computes all maximal runs in s via Z-box midpoint extension and O(1) LCP/LCS global anchoring.

## Isolated Verification

```sh
cd primitives/kolpakovkucherov && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
