# `primitives/vishkinwitness` (`v0.1.0`)

Package vishkinwitness implements Uzi Vishkin's Deterministic Sampling &
Witness-Decision-Tree String-Matching Certifier (553rd standalone RawGo
primitive, zero external/sibling dependencies), grounded in U. Vishkin
(SIAM J. Comput. 14(4):995-1000, 1985; Information and Computation
91(2):143-165, 1991 — "Deterministic Sampling—A New Technique for Fast
Pattern Matching").

For any pattern P[0..m-1] with minimal period p, Vishkin's deterministic
sampling compiles a minimax witness decision tree over all shifts
r in {0..p-1} within a p-alignment block [b .. b+p-1]. Each internal node
selects the witness column c that minimizes worst-case surviving alignments,
branching only on pattern bytes covering c plus a single alphabet-independent
default branch. Every p-block is reduced to <= 1 surviving candidate in
<= p-1 probes (logarithmic depth on balanced splits), and surviving
candidates are verified via Galil's monotonic prefix-frontier register in
<= N additional probes with 0 scan heap allocations.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/vishkinwitness` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/vishkinwitness"
)

func main() {
	spec := vishkinwitness.PresetVishkinWitnessSpec("", "standalone-showcase")
	report, err := vishkinwitness.CertifyVishkinWitness(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CompiledVishkinSample`** — CompiledVishkinSample stores the compiled witness decision tree and prefix-LCP table.
  - `func CompileVishkinSample(pattern string) (*CompiledVishkinSample, error)` — CompileVishkinSample builds the minimal period p, witness table W[1..p-1], minimax deterministic-sampling decision tree over {0..p-1}, and PrefixLCP[0..m-1].
  - `func (cs *CompiledVishkinSample) ScanZeroAlloc(text string, onMatch func(pos int)) (matches, blocks, survived, frontierSkips, probes int)` — ScanZeroAlloc executes Vishkin deterministic-sampling p-block tree elimination followed by Galil monotonic prefix-frontier verification with 0 heap allocations.
- **`type SignatureRule`** — SignatureRule defines a host LSM / kernel-audit signature pattern.
- **`type VishkinWitnessReport`** — VishkinWitnessReport is the immutable SHA-256 certificate returned by CertifyVishkinWitness.
  - `func CertifyVishkinWitness(spec VishkinWitnessSpec) (*VishkinWitnessReport, error)` — CertifyVishkinWitness compiles Vishkin deterministic-sampling trees, executes 0-alloc scans, and emits a SHA-256 proof.
- **`type VishkinWitnessRuleStats`** — VishkinWitnessRuleStats captures per-signature sampling tree & frontier telemetry.
- **`type VishkinWitnessSpec`** — VishkinWitnessSpec configures a Vishkin deterministic-sampling scan.
  - `func PresetVishkinWitnessSpec(preset, scannerName string) VishkinWitnessSpec` — PresetVishkinWitnessSpec returns deterministic host LSM / eBPF audit presets.

## Isolated Verification

```sh
cd primitives/vishkinwitness && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
