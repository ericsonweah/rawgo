# `primitives/apostolicogiancarlo` (`v0.1.0`)

Package apostolicogiancarlo implements Alberto Apostolico and Raffaele Giancarlo's
(1986, SIAM Journal on Computing 15(1):98-105, "The Boyer-Moore-Galil String Searching
Strategies Revisited") skip-memorizing Boyer-Moore string matcher as RawGo's 525th
standalone zero-dependency primitive.

Plain Boyer-Moore can re-examine previously matched text segments on periodic inputs and
degrade to Theta(N*M) comparisons. Apostolico-Giancarlo augments bmBc and bmGs with the
pattern suffix-length table suff[0..m-1] and text skip-memory array skip[0..n-1] recording
proven suffix matches ending at each text position, jumping over known-equal regions and
guaranteeing strictly <= 2N character comparisons in the worst case.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/apostolicogiancarlo` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/apostolicogiancarlo"
)

func main() {
	spec := apostolicogiancarlo.PresetApostolicoGiancarloSpec("", "standalone-showcase")
	report, err := apostolicogiancarlo.CertifyApostolicoGiancarlo(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ApostolicoGiancarloReport`** — ApostolicoGiancarloReport summarizes a complete Apostolico-Giancarlo (1986) proof.
  - `func CertifyApostolicoGiancarlo(spec ApostolicoGiancarloSpec) (*ApostolicoGiancarloReport, error)` — CertifyApostolicoGiancarlo executes Apostolico & Giancarlo (1986) across all signature rules.
- **`type ApostolicoGiancarloSpec`** — ApostolicoGiancarloSpec configures an Apostolico-Giancarlo (1986) scan.
  - `func PresetApostolicoGiancarloSpec(preset, scannerName string) ApostolicoGiancarloSpec` — PresetApostolicoGiancarloSpec returns deterministic Linux kmod / binary inspection presets.
- **`type CompiledAG`** — CompiledAG holds precomputed suff[0..m-1], bmGs[0..m-1], and bmBc[0..255] tables.
  - `func CompilePattern(pattern string) (*CompiledAG, error)` — CompilePattern precomputes suff[0..m-1], bmGs[0..m-1], and bmBc[0..255] in O(m + |Sigma|).
  - `func (c *CompiledAG) Search(text []byte) (matches []int, alignments, memJumps, memBytes, byteComps int)` — Search executes Apostolico & Giancarlo's (1986) skip-memorizing Boyer-Moore search.
  - `func (c *CompiledAG) VerifySuffTable() bool` — VerifySuffTable checks suff[i] against direct suffix character comparisons.
- **`type RuleAudit`** — RuleAudit captures per-signature Apostolico-Giancarlo skip-memory telemetry and invariants.
- **`type SignatureRule`** — SignatureRule defines a kernel-module / host binary signature rule.

## Isolated Verification

```sh
cd primitives/apostolicogiancarlo && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
