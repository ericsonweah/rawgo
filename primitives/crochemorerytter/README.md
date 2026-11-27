# `primitives/crochemorerytter` (`v0.1.0`)

Package crochemorerytter implements a Prefix-Cube Logarithmic-Period
Time-Space Efficient String-Matching Certifier (545th standalone RawGo
primitive, zero external/sibling dependencies), grounded in M. Crochemore &
W. Rytter (Algorithmica 13:405-425, 1995 — "Squares, Cubes, and Time-Space
Efficient String Searching").

By the Fine-Wilf Periodicity Lemma and Crochemore-Rytter's Three-Squares /
Prefix-Cube Fibonacci Growth Lemma, the sequence of minimal periods
p_1 < p_2 < ... < p_d of cubic prefixes P[0..r_t-1] (r_t >= 3*p_t) grows at
least exponentially (d <= ceil(log_phi(m)) + 1). Combining dual-order
critical factorization with prefix-cube shift certification yields <= 2N-m+1
byte comparisons in O(1) scan heap allocations (0 allocs/scan).

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/crochemorerytter` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/crochemorerytter"
)

func main() {
	spec := crochemorerytter.PresetCrochemoreRytterSpec("", "standalone-showcase")
	report, err := crochemorerytter.CertifyCrochemoreRytter(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type CompiledPattern`** — CompiledPattern holds the prefix-cube decomposition and O(1)-register scan parameters.
  - `func Compile(pattern string) (CompiledPattern, error)` — Compile computes the Crochemore-Rytter prefix-cube hierarchy and critical-split registers.
  - `func (cp CompiledPattern) ScanZeroAlloc(text string, onMatch func(pos int)) (matches, alignments, cubeSkips, comps int)` — ScanZeroAlloc executes the zero-allocation prefix-cube + critical-split scan over text.
- **`type CrochemoreRytterReport`** — CrochemoreRytterReport is the immutable SHA-256 certificate returned by CertifyCrochemoreRytter.
  - `func CertifyCrochemoreRytter(spec CrochemoreRytterSpec) (*CrochemoreRytterReport, error)` — CertifyCrochemoreRytter compiles prefix-cube factorizations, scans the stream, and emits a SHA-256 certificate.
- **`type CrochemoreRytterRuleStats`** — CrochemoreRytterRuleStats captures per-signature prefix-cube scan metrics.
- **`type CrochemoreRytterSpec`** — CrochemoreRytterSpec configures a Crochemore-Rytter (1995) prefix-cube scan run.
  - `func PresetCrochemoreRytterSpec(preset, scannerName string) CrochemoreRytterSpec` — PresetCrochemoreRytterSpec returns deterministic host LSM / kernel-integrity presets.
- **`type PrefixCube`** — PrefixCube describes a periodic prefix P[0..Length-1] with Length >= 3*Period.
- **`type SignatureRule`** — SignatureRule defines a single host LSM / kernel-integrity signature pattern.

## Isolated Verification

```sh
cd primitives/crochemorerytter && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
