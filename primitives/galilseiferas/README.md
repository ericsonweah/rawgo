# `primitives/galilseiferas` (`v0.1.0`)

Package galilseiferas implements Galil & Seiferas's (JCSS 1983) time-space-optimal
O(N) constant-extra-space k-power-prefix string decomposition and release-stream
certifier using 100% Go standard library with zero auxiliary O(m) tables.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/galilseiferas` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/galilseiferas"
)

func main() {
	spec := galilseiferas.PresetGalilSeiferasSpec("", "standalone-showcase")
	report, err := galilseiferas.CertifyGalilSeiferas(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type GSRuleSpec`** — GSRuleSpec defines one release-frame signature certified via Galil-Seiferas O(1)-space decomposition.
- **`type GSRuleStat`** — GSRuleStat records per-signature k-power decomposition split, O(1) word count, and comparison telemetry.
- **`type GalilSeiferasReport`** — GalilSeiferasReport certifies O(1) auxiliary space, k=4 power-free v-suffix invariants, and oracle parity.
  - `func CertifyGalilSeiferas(spec GalilSeiferasSpec) (*GalilSeiferasReport, error)` — CertifyGalilSeiferas executes Galil-Seiferas O(1)-space decomposition & scanning and verifies invariants.
- **`type GalilSeiferasSpec`** — GalilSeiferasSpec configures a multi-signature constant-extra-space stream certification run.
  - `func PresetGalilSeiferasSpec(preset, scannerName string) GalilSeiferasSpec` — PresetGalilSeiferasSpec returns deterministic Galil-Seiferas O(1)-space stream scenarios.

## Exported Functions

- `func DecomposeGalilSeiferas(pattern []byte) (splitS int, lastPeriod int, decompComps int)` — DecomposeGalilSeiferas splits P = u + v (u = P[:s], v = P[s:]) using only 3 scalar integers (s, p1, q1) so that v = P[s:] contains NO k-power prefix (k = 4).
- `func SearchGalilSeiferas(text, pattern []byte) (matches []int, totalComps int, splitS int, suffixPowerFreeOK bool, err error)` — SearchGalilSeiferas locates all occurrences of pattern in text using O(1) scalar state and the Galil-Seiferas k=4 power-free shift bound shift = j/4 + 1 on v = pattern[s:].

## Isolated Verification

```sh
cd primitives/galilseiferas && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
