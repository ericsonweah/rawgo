# `primitives/fjs` (`v0.1.0`)

Package fjs implements the Franek-Jennings-Smyth (2007) hybrid pattern-matching
primitive ("A simple fast hybrid pattern-matching algorithm", Journal of Discrete
Algorithms 5(4):682-690, 2007), combining Sunday's QuickSearch (m+1)-lookahead
bad-character shifts on the rightmost pattern byte with Knuth-Morris-Pratt strong
beta' border shifts for guaranteed linear O(N + M) worst-case time.

Zero external or sibling RawGo dependencies.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/fjs` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/fjs"
)

func main() {
	spec := fjs.PresetFJSSpec("", "standalone-showcase")
	report, err := fjs.CertifyFJS(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CompiledFJS`** — CompiledFJS holds precomputed Sunday QuickSearch Delta' and strong KMP beta' tables.
  - `func CompileFJS(pattern string) (*CompiledFJS, error)` — CompileFJS precomputes Sunday's (m+1) shift table and strong KMP beta' failure array in O(m + |Sigma|).
  - `func (c *CompiledFJS) Search(text []byte) (matches []int, comps, sundayShifts, kmpShifts, mPlusOneJumps, totalSteps int)` — Search executes the exact Franek-Jennings-Smyth (2007) hybrid search over text, returning all 0-based match offsets along with Sunday/KMP shift telemetry.
- **`type FJSReport`** — FJSReport holds the cryptographic proof and operational metrics for FJS (2007).
  - `func CertifyFJS(spec FJSSpec) (*FJSReport, error)` — CertifyFJS compiles all signature rules, runs Franek-Jennings-Smyth (2007) scanning, and cross-verifies table soundness, linear O(N) bounds, and brute-force oracle parity.
- **`type FJSRule`** — FJSRule defines a signature pattern for Franek-Jennings-Smyth hybrid scanning.
- **`type FJSRuleAudit`** — FJSRuleAudit captures per-signature Sunday vs KMP phase telemetry.
- **`type FJSSpec`** — FJSSpec configures a Franek-Jennings-Smyth (2007) certification run.
  - `func PresetFJSSpec(preset, scannerName string) FJSSpec` — PresetFJSSpec returns deterministic presets for clean, warn-drift, and critical-breach host streams.

## Isolated Verification

```sh
cd primitives/fjs && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
