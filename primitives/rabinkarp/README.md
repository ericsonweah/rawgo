# `primitives/rabinkarp` (`v0.1.0`)

Package rabinkarp implements Karp & Rabin's (1987, IBM J. Res. Dev. 31(2):249-260)
O(N + M) modular polynomial rolling-hash stream scanner over Mersenne prime
q = 2^61 - 1 with Las Vegas exact byte-by-byte collision verification.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/rabinkarp` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/rabinkarp"
)

func main() {
	spec := rabinkarp.PresetRabinKarpSpec("", "standalone-showcase")
	report, err := rabinkarp.CertifyRabinKarp(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ChunkSignature`** — ChunkSignature defines one release or supervision signature hashed by Karp-Rabin.
- **`type RabinKarpHit`** — RabinKarpHit records one Las Vegas-verified match and its 61-bit Mersenne rolling fingerprint.
- **`type RabinKarpReport`** — RabinKarpReport summarizes a Karp-Rabin modular rolling-hash & Las Vegas verification proof.
  - `func CertifyRabinKarp(spec RabinKarpSpec) (*RabinKarpReport, error)` — CertifyRabinKarp executes Karp-Rabin O(N+M) rolling-hash scanning with Las Vegas verification.
- **`type RabinKarpSpec`** — RabinKarpSpec configures a Karp-Rabin modular rolling-hash certification run.
  - `func PresetRabinKarpSpec(preset, scannerName string) RabinKarpSpec` — PresetRabinKarpSpec returns one of three deterministic Karp-Rabin stream scenarios.

## Isolated Verification

```sh
cd primitives/rabinkarp && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
