# `primitives/kmp` (`v0.1.0`)

Package kmp implements Knuth, Morris & Pratt's (1977, SIAM J. Comput. 6(2):323-350)
O(N + M) prefix-border (pi-table) exact frame scanner with certified <= 2N
streaming character comparison bounds for host supervision logs.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/kmp` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/kmp"
)

func main() {
	spec := kmp.PresetKMPSpec("", "standalone-showcase")
	report, err := kmp.CertifyKMP(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type FrameSignature`** — FrameSignature defines one telemetry or protocol frame pattern scanned via KMP.
- **`type KMPMatchHit`** — KMPMatchHit records one exact frame occurrence and the border-table statistics for its rule.
- **`type KMPReport`** — KMPReport summarizes a Knuth-Morris-Pratt O(N + M) prefix-border stream proof.
  - `func CertifyKMP(spec KMPSpec) (*KMPReport, error)` — CertifyKMP builds KMP prefix-border tables and scans FrameStream with certified <= 2N comparisons per rule.
- **`type KMPSpec`** — KMPSpec configures a Knuth-Morris-Pratt O(N + M) prefix-border certification run.
  - `func PresetKMPSpec(preset, scannerName string) KMPSpec` — PresetKMPSpec returns one of three deterministic KMP prefix-border telemetry scenarios.

## Isolated Verification

```sh
cd primitives/kmp && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
