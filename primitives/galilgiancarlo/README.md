# `primitives/galilgiancarlo` (`v0.1.0`)

Package galilgiancarlo implements Zvi Galil and Raffaele Giancarlo's (SIAM J. Comput., 1992)
exact (4/3)N comparison-bound string matching certifier with O(1) scan working space,
leading symbol run-prefix decomposition, and naive-oracle parity verification (488th RawGo Primitive).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/galilgiancarlo` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/galilgiancarlo"
)

func main() {
	spec := galilgiancarlo.PresetGalilGiancarloSpec("", "standalone-showcase")
	report, err := galilgiancarlo.CertifyGalilGiancarlo(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type GalilGiancarloReport`** — GalilGiancarloReport summarizes a verified Galil-Giancarlo (4/3)N certification run.
  - `func CertifyGalilGiancarlo(spec GalilGiancarloSpec) (*GalilGiancarloReport, error)` — CertifyGalilGiancarlo executes all signature rules via Galil-Giancarlo matching, verifies the exact <= floor((4*N)/3) comparison bound and naive-oracle parity, and signs a SHA-256 digest.
- **`type GalilGiancarloSpec`** — GalilGiancarloSpec configures a Galil-Giancarlo (4/3)N stream certification run.
  - `func PresetGalilGiancarloSpec(preset, scannerName string) GalilGiancarloSpec` — PresetGalilGiancarloSpec returns one of the three canonical Galil-Giancarlo host stream certification presets.
- **`type RuleStat`** — RuleStat captures per-signature Galil-Giancarlo decomposition and comparison metrics.
- **`type SignatureRule`** — SignatureRule defines a security or runtime signature verified by the Galil-Giancarlo matcher.

## Exported Functions

- `func SearchGalilGiancarlo(pattern, text []byte) ([]int, int)` — SearchGalilGiancarlo executes exact Charras-Lecroq / Galil-Giancarlo (SIAM J. Comput., 1992) string matching of pattern in text, returning all 0-based match offsets and the exact count of character comparisons performed (strictly <= floor((4*N)/3) for N >= 1).

## Isolated Verification

```sh
cd primitives/galilgiancarlo && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
