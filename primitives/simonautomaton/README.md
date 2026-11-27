# `primitives/simonautomaton` (`v0.1.0`)

Package simonautomaton implements I. Simon's (String Matching Algorithms and Automata, 1993)
& C. Hancart's (Information Processing Letters 47(2):95-99, 1993, "On Simon's String Searching
Algorithm") Sparse Minimal-Delay Forward-plus-Backward-Arc String Matching Automaton
(|E_back| <= m, comparisons <= (2 - 1/m)N, 0B scan heap workspace)
(581st standalone RawGo primitive).

Zero external or sibling RawGo dependencies. ScanInto performs zero heap allocations.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/simonautomaton` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/simonautomaton"
)

func main() {
	spec := simonautomaton.PresetSimonAutomatonSpec("", "standalone-showcase")
	report, err := simonautomaton.CertifySimonAutomaton(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type Matcher`** — Matcher stores Simon's sparse minimal-delay automaton S(P): - m forward spine arcs: q --P[q]--> q+1 for 0 <= q < m - at most m non-zero backward arcs stored contiguously in backPool[rowOff[q] : rowOff[q+1]]
  - `func Compile(pattern []byte) (*Matcher, error)` — Compile constructs Simon's (1993) sparse minimal-delay automaton in O(m) time and space, guaranteeing at most m non-zero backward transitions total across all m+1 states.
  - `func (m *Matcher) BackwardArcsCount() int` — BackwardArcsCount returns the exact count of non-zero non-spine backward transitions (strictly <= len(P)).
  - `func (m *Matcher) HeapWorkspaceBytes() int` — HeapWorkspaceBytes returns the dynamic heap workspace allocated during ScanInto (strictly 0 bytes).
  - `func (m *Matcher) Period() int` — Period returns the exact minimal period p of the compiled pattern.
  - `func (m *Matcher) ScanInto(text []byte, dst []int) (int, ScanStats)` — ScanInto executes Hancart's (1993) optimal comparison ordering over Simon's sparse automaton S(P): - Checks the forward spine character P[state] first (for state < m), - Otherwise scans at most deg_back(state) sparse backward transitions in backPool, guaranteeing <= (2 - 1/m)N byte comparisons (for m >= 2) and 0 heap allocations.
- **`type ScanStats`** — ScanStats captures deterministic Simon/Hancart comparison, backward-arc, and workspace telemetry.
- **`type SignatureRule`** — SignatureRule configures a host kernel/LSM signature for Wave 90 (581st).
- **`type SimonAutomatonReport`** — SimonAutomatonReport summarizes a certified Wave 90 (581st) Simon & Hancart sparse automaton scan.
  - `func CertifySimonAutomaton(spec SimonAutomatonSpec) (*SimonAutomatonReport, error)` — CertifySimonAutomaton executes Wave 90 (581st) Simon & Hancart sparse minimal-delay automaton certification.
- **`type SimonAutomatonRuleStat`** — SimonAutomatonRuleStat captures per-signature Simon backward-arc & Hancart comparison bounds.
- **`type SimonAutomatonSpec`** — SimonAutomatonSpec configures a Wave 90 (581st) Simon/Hancart sparse minimal-delay certification.
  - `func PresetSimonAutomatonSpec(preset, scannerName string) SimonAutomatonSpec` — PresetSimonAutomatonSpec returns canonical deterministic presets for Wave 90 (581st).

## Exported Functions

- `func HancartComparisonBound(n, m int) int` — HancartComparisonBound returns Hancart's (1993) exact worst-case comparison bound for pattern length m on text length n: - For m == 1: n - For m >= 2: floor((2 - 1/m) * n) = 2*n - (n + m - 1)/m ... conservatively 2*n - n/m.

## Isolated Verification

```sh
cd primitives/simonautomaton && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
