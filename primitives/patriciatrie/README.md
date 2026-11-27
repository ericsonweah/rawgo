# `primitives/patriciatrie` (`v0.1.0`)

Package patriciatrie implements Morrison's (JACM 1968) PATRICIA crit-bit
path-compressed binary radix trie and IPv4 CIDR Longest-Prefix-Match (LPM)
routing verifier with zero external or sibling dependencies.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/patriciatrie` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/patriciatrie"
)

func main() {
	spec := patriciatrie.PresetPatriciaSpec("", "standalone-showcase")
	report, err := patriciatrie.CertifyPatriciaTrie(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CompressedLPMTrie`**
  - `func (tr *CompressedLPMTrie) Insert(maskedIP uint32, plen int, entry PatriciaRouteEntry)`
  - `func (tr *CompressedLPMTrie) LongestPrefixMatch(ip uint32) (best PatriciaRouteEntry, bestLen int, matched bool, bitTests int)`
- **`type CritBitTree`**
  - `func (t *CritBitTree) Insert(maskedIP uint32, plen int, entry PatriciaRouteEntry) bool`
- **`type PatriciaProbeSpec`** — PatriciaProbeSpec defines a destination IPv4 address probe for LPM verification.
- **`type PatriciaProbeStat`** — PatriciaProbeStat records Longest-Prefix-Match telemetry per probe destination.
- **`type PatriciaReport`** — PatriciaReport certifies Morrison PATRICIA crit-bit invariants and LPM oracle parity.
  - `func CertifyPatriciaTrie(spec PatriciaSpec) (*PatriciaReport, error)` — CertifyPatriciaTrie builds both Morrison's crit-bit tree and compressed LPM radix trie, verifying zero unary branch nodes, strict crit-bit monotonicity, and LPM oracle parity.
- **`type PatriciaRouteEntry`** — PatriciaRouteEntry defines one CIDR prefix route.
- **`type PatriciaSpec`** — PatriciaSpec configures a PATRICIA crit-bit radix routing certification run.
  - `func PresetPatriciaSpec(preset, tableName string) PatriciaSpec` — PresetPatriciaSpec returns deterministic PATRICIA crit-bit CIDR routing scenarios.

## Isolated Verification

```sh
cd primitives/patriciatrie && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
