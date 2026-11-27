# `primitives/tunedbm` (`v0.1.0`)

Package tunedbm implements Andrew Hume and Daniel Sunday's (1991) Tuned Boyer-Moore
("ufast.fwd.md2", Software: Practice and Experience 21(11):1221-1248) string-matching
certifier as RawGo's 521st standalone zero-dependency primitive.

Tuned Boyer-Moore replaces the classic inner character-comparison loop with a 3-unrolled
zero-branch skip loop over bad-character table skip[0..255] where skip[P[m-1]] = 0 acts
as an anchor sentinel, paired with m+3 trailing copies of P[m-1] appended to a bounded
scan buffer (eliminating inner-loop end-of-buffer bounds checks) and mini-good-suffix shift
md2 >= 1 (distance to the rightmost earlier occurrence of P[m-1] in P[0..m-2], or m if none).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/tunedbm` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/tunedbm"
)

func main() {
	spec := tunedbm.PresetTunedBMSpec("", "standalone-showcase")
	report, err := tunedbm.CertifyTunedBM(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CompiledTunedBM`** — CompiledTunedBM holds the precomputed Hume-Sunday ufast.fwd.md2 tables for pattern P[0..m-1].
  - `func CompilePattern(pattern string) (*CompiledTunedBM, error)` — CompilePattern precomputes skip[0..255] with skip[P[m-1]] = 0 and mini-good-suffix shift md2 >= 1.
  - `func (c *CompiledTunedBM) Search(text []byte) (matches []int, unrollCycles, anchorHits, prefixComps int)` — Search executes Hume & Sunday's 3-unrolled zero-cost fast skip loop with appended anchor sentinels.
  - `func (c *CompiledTunedBM) VerifyInvariants() (sentinelOK, md2OK bool)` — VerifyInvariants checks Hume-Sunday skip sentinel and md2 mini-good-suffix exactness.
- **`type RuleAudit`** — RuleAudit captures per-signature Tuned Boyer-Moore invariants and telemetry.
- **`type SignatureRule`** — SignatureRule defines a single host binary / ELF / syscall signature scanned by Tuned Boyer-Moore.
- **`type TunedBMReport`** — TunedBMReport summarizes a complete Hume-Sunday (1991) Tuned Boyer-Moore scan and proof.
  - `func CertifyTunedBM(spec TunedBMSpec) (*TunedBMReport, error)` — CertifyTunedBM executes Hume & Sunday's (1991) Tuned Boyer-Moore across all configured rules and verifies exactness.
- **`type TunedBMSpec`** — TunedBMSpec configures a Hume-Sunday (1991) Tuned Boyer-Moore certification run.
  - `func PresetTunedBMSpec(preset, scannerName string) TunedBMSpec` — PresetTunedBMSpec returns deterministic fleet ELF binary scanning presets.

## Isolated Verification

```sh
cd primitives/tunedbm && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
