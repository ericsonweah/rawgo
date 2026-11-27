# `primitives/badkobehruns` (`v0.1.0`)

Package badkobehruns implements Badkobeh, Crochemore & Iliopoulos's Sparse
Lyndon-Root & Minimal-Square Runs Certifier (567th standalone RawGo
primitive, zero external/sibling dependencies), grounded in:
  - G. Badkobeh, M. Crochemore & C. S. Iliopoulos (Inf. Process. Lett.
    112(17-18):677-681, 2012) & M. Crochemore, C. S. Iliopoulos, M. Kubica,
    J. Radoszewski, W. Rytter & T. Walen (Theoret. Comput. Sci. 521:29-41, 2014)
  - Fraenkel-Simpson / Brlek-Li Distinct Square Density (< N) & Three-Squares
    Minimal-Square Anchoring of Maximal Runs.

Extracts minimal primitively-rooted squares starting at each position (at
most one minimal square per start index i, so <= N-1 total minimal squares),
pairs them with sparse Lyndon roots under forward (<_0) and inverted (<_1)
orders, certifies that every maximal run r = (b, e, p) is simultaneously
witnessed by an explicit minimal square AND an L-root, and verifies rho(N) < N,
distinct squares < N, and 100% set equality against a brute-force oracle.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/badkobehruns` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/badkobehruns"
)

func main() {
	spec := badkobehruns.PresetBadkobehRunsSpec("", "standalone-showcase")
	report, err := badkobehruns.ScanBadkobehRuns(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type AnchoredRun`** — AnchoredRun represents a maximal periodicity w[Start .. End] of minimal period Period, together with its witnessing minimal square start and sparse Lyndon root.
- **`type BadkobehRunsReport`** — BadkobehRunsReport is the immutable SHA-256 certificate returned by ScanBadkobehRuns.
  - `func ScanBadkobehRuns(spec BadkobehRunsSpec) (*BadkobehRunsReport, error)` — ScanBadkobehRuns certifies minimal squares, distinct square density (< N), and sparse Lyndon-root maximal runs across all trace streams.
- **`type BadkobehRunsSpec`** — BadkobehRunsSpec configures a Badkobeh-Crochemore-Iliopoulos sparse runs scan.
  - `func PresetBadkobehRunsSpec(preset, scannerName string) BadkobehRunsSpec` — PresetBadkobehRunsSpec returns canonical observability trace presets for RawGo /observability.
- **`type BadkobehStreamAudit`** — BadkobehStreamAudit stores per-stream minimal-square & sparse L-root telemetry.
- **`type MinimalSquare`** — MinimalSquare records the shortest square w[Start .. Start+2*HalfLen-1] starting at Start.
- **`type SparseRunsCertificate`** — SparseRunsCertificate holds the complete Badkobeh-Crochemore-Iliopoulos proof for one word.
  - `func CertifyString(text string) SparseRunsCertificate` — CertifyString runs the Badkobeh-Crochemore-Iliopoulos sparse Lyndon-root & minimal-square runs certifier on text.
- **`type TraceStreamSpec`** — TraceStreamSpec configures one observability span stream to audit.

## Isolated Verification

```sh
cd primitives/badkobehruns && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
