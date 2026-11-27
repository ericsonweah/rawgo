# `primitives/galilamir` (`v0.1.0`)

Package galilamir implements an Alphabet-Independent Witness-Duel &
Periodicity-Certified String-Matching Certifier (549th standalone RawGo
primitive, zero external/sibling dependencies), grounded in A. Amir,
G. Benson & M. Farach (J. Comput. System Sci. 49(2):208-222, 1994 — "An
Alphabet Independent Approach to Two-Dimensional Pattern Matching") and
Z. Galil / U. Vishkin deterministic witness-duel string matching.

For any pattern P[0..m-1] with minimal period p, every non-period offset
1 <= d < p admits a mismatch witness W[d] with P[W[d]] != P[d + W[d]].
Given two candidate alignments i < j with j - i = d < p, inspecting the
single text byte T[j + W[d]] eliminates at least one of {i, j} in O(1) time
with zero alphabet-size tables. Surviving p-separated candidates are then
verified with Galil prefix-period memory in <= 2N total byte probes and
0 scan heap allocations.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/galilamir` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/galilamir"
)

func main() {
	spec := galilamir.PresetGalilAmirSpec("", "standalone-showcase")
	report, err := galilamir.CertifyGalilAmir(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CompiledWitnessPattern`** — CompiledWitnessPattern stores the alphabet-independent witness array W[1..p-1] and pattern self-prefix LCP table PrefixLCP[0..m-1] for Galil O(N) verification.
  - `func CompileWitness(pattern string) (*CompiledWitnessPattern, error)` — CompileWitness builds the minimal period p and witness array W[0..p-1] where for every 1 <= d < p, P[W[d]] != P[d + W[d]].
  - `func (cp *CompiledWitnessPattern) Duel(text string, i, j int) int` — Duel eliminates at least one of candidate alignments i < j (with j - i < MinPeriodP) using exactly 1 text byte inspection at text[j + W[j-i]].
  - `func (cp *CompiledWitnessPattern) ScanZeroAlloc(text string, onMatch func(pos int)) (matches, duels, survived, memSkips, probes int)` — ScanZeroAlloc executes the two-stage Amir-Benson-Farach witness-duel sieve + Galil prefix-frontier verification with 0 heap allocations. Stage 1 uses <= N - m duels (1 byte probe each) and surviving candidates are separated by >= p; Stage 2 monotonically advances the verified frontier `right` (reusing PrefixLCP + any cached mismatch byte at `right`), inspecting each text index at most once in Stage 2 and guaranteeing totalProbes <= 2*N - m!
- **`type GalilAmirReport`** — GalilAmirReport is the immutable SHA-256 certificate returned by CertifyGalilAmir.
  - `func CertifyGalilAmir(spec GalilAmirSpec) (*GalilAmirReport, error)` — CertifyGalilAmir compiles alphabet-independent witness tables, runs O(1)-alloc witness-duel scans, and emits a SHA-256 certificate.
- **`type GalilAmirRuleStats`** — GalilAmirRuleStats captures per-signature witness-duel and period-memory telemetry.
- **`type GalilAmirSpec`** — GalilAmirSpec configures an Amir-Benson-Farach / Galil witness-duel scan.
  - `func PresetGalilAmirSpec(preset, scannerName string) GalilAmirSpec` — PresetGalilAmirSpec returns deterministic host LSM / kernel-module integrity presets.
- **`type SignatureRule`** — SignatureRule defines a host kernel / LSM audit signature pattern.

## Isolated Verification

```sh
cd primitives/galilamir && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
