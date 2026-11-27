# `primitives/gusfieldtandem` (`v0.1.0`)

Package gusfieldtandem implements Dan Gusfield & Jens Stoye's (2004, Journal of
Computer and System Sciences 69(4):525-546, "Linear Time Algorithms for Finding and
Representing All the Tandem Repeats in a String") Lempel-Ziv s-factorization and
Main-Lorentz Z-boundary tandem-repeat vocabulary certifier as RawGo's 531st standalone
zero-dependency primitive.

By decomposing trace streams into Lempel-Ziv s-factors S = f_1 f_2 ... f_k, detecting
all maximal periodic runs via divide-and-conquer Z-function boundary extensions, and
extracting every distinct tandem-repeat root u^2 (proven <= |S| in vocabulary size),
Gusfield-Stoye pinpoints synchronous RPC retry storms and cascading loop vocabularies.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/gusfieldtandem` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/gusfieldtandem"
)

func main() {
	spec := gusfieldtandem.PresetGusfieldTandemSpec("", "standalone-showcase")
	report, err := gusfieldtandem.ScanGusfieldTandem(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type GusfieldTandemReport`** — GusfieldTandemReport summarizes a complete Gusfield-Stoye (2004) tandem-repeat scan.
  - `func ScanGusfieldTandem(spec GusfieldTandemSpec) (*GusfieldTandemReport, error)` — ScanGusfieldTandem executes Gusfield & Stoye's (2004) tandem-repeat vocabulary analysis.
- **`type GusfieldTandemSpec`** — GusfieldTandemSpec configures a Gusfield-Stoye (2004) tandem-repeat vocabulary scan.
  - `func PresetGusfieldTandemSpec(preset, scannerName string) GusfieldTandemSpec` — PresetGusfieldTandemSpec returns deterministic Gusfield-Stoye (2004) trace presets.
- **`type StreamTandemAudit`** — StreamTandemAudit records per-stream LZ s-factorization and tandem vocabulary metrics.
- **`type TraceSpanStream`** — TraceSpanStream defines a trace span sequence and tandem-repeat storm thresholds.

## Exported Functions

- `func ComputeLZSFactors(s []byte) [][]byte` — ComputeLZSFactors computes the exact Lempel-Ziv s-factorization S = f_1 f_2 ... f_k using Z-functions.
- `func ExtractTandemVocabulary(s []byte) (vocabRoots []string, primitiveCount int, maxSquare2P int)` — ExtractTandemVocabulary uses Main-Lorentz / Gusfield-Stoye Z-function boundary extensions to extract every distinct tandem repeat u^2 occurring in s (both primitive and non-primitive), returning sorted distinct roots u, count of primitive roots, and max square length 2*|u|.

## Isolated Verification

```sh
cd primitives/gusfieldtandem && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
