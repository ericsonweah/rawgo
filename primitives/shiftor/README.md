# `primitives/shiftor` (`v0.1.0`)

Package shiftor implements the Baeza-Yates & Gonnet (CACM 1992) Shift-Or
bit-parallel exact string matching and release-stream certification primitive
using 100% Go standard library with zero external or sibling dependencies.

## Architectural Boundaries

- **Module**: `github.com/ericsonweah/rawgo/primitives/shiftor` (`v0.1.0`)
- **Dependencies**: Zero third-party packages; zero sibling RawGo or MVC imports (`CGO_ENABLED=0` pure Go standard library).
- **Lifecycle**: Importing this package starts no background goroutines, opens no network sockets, and mutates no global state.

## Quickstart (Standalone Go)

```go
package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/shiftor"
)

func main() {
	spec := shiftor.PresetShiftOrSpec("", "standalone-showcase")
	report, err := shiftor.CertifyShiftOr(spec)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%+v\n", report)
}
```

## Exported Types

- **`type ShiftOrReport`** — ShiftOrReport certifies a Baeza-Yates & Gonnet Shift-Or bit-parallel scan.
  - `func CertifyShiftOr(spec ShiftOrSpec) (*ShiftOrReport, error)` — CertifyShiftOr executes multi-signature 64-bit Shift-Or verification and mathematical proof synthesis.
- **`type ShiftOrRuleSpec`** — ShiftOrRuleSpec defines one bit-parallel signature (1 <= len(Pattern) <= 64).
- **`type ShiftOrRuleStat`** — ShiftOrRuleStat captures per-signature 64-bit word update and match telemetry.
- **`type ShiftOrSpec`** — ShiftOrSpec configures a multi-signature Shift-Or stream certification run.
  - `func PresetShiftOrSpec(preset, scannerName string) ShiftOrSpec` — PresetShiftOrSpec returns deterministic release-frame bit-parallel certification scenarios.

## Exported Functions

- `func BuildShiftOrMaskTable(pattern []byte) ([256]uint64, int, error)` — BuildShiftOrMaskTable constructs the 256-entry 64-bit inverted character bitmask B[c]. Bit j of B[c] is 0 iff pattern[j] == c, and 1 otherwise.
- `func SearchShiftOr(text, pattern []byte) (matches []int, wordOps int, maskOK bool, distinct int, err error)` — SearchShiftOr executes the Baeza-Yates & Gonnet branchless 64-bit state update D = (D << 1) | B[text[i]], returning all match start offsets and word updates executed.

## Isolated Verification

```sh
cd primitives/shiftor && CGO_ENABLED=0 GOWORK=off GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local go test -v ./...
```
