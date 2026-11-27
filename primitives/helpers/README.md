# `rawgo-helpers` (`github.com/ericsonweah/rawgo/primitives/helpers` `v0.2.0`)

**`rawgo-helpers`** is RawGo's zero-dependency, high-performance collection of idiomatic Go utilities across strings and text formatting, overflow-safe mathematics and statistical aggregation, DST-safe calendar and business-day time handling, generic slice/map diffing and transformations, diagnostic type conversions, URL/path builders, and panic-safe/context-aware control flow.

---

## 1. Architectural Identity & Non-Goals

- **100% Zero Third-Party Dependencies**: Uses exclusively the Go standard library (`cmp`, `context`, `crypto/rand`, `crypto/subtle`, `encoding/base64`, `encoding/binary`, `errors`, `fmt`, `io`, `math`, `net/url`, `path`, `path/filepath`, `slices`, `strconv`, `strings`, `sync`, `time`, `unicode`, `unicode/utf8`).
- **Complete Standalone Independence**: `go.mod` contains zero `require` or `replace` directives. `rawgo-helpers` never imports another RawGo primitive or RawGo MVC.
- **Complementary Scope**:
  - `rawgo-helpers` focuses on ergonomic, stateless domain utilities across strings/tokenization, overflow-checked math & Welford statistics, business-day & calendar time intervals, slice diffing, URL redaction, and lexical path traversal guards.
  - It respects the boundaries of `rawgo-fs` (`primitives/storage`), `rawgo-hash` (`primitives/hash`), `rawgo-validator` (`primitives/validation`), `rawgo-config` (`primitives/config`), and `rawgo-support` (`primitives/support`).

---

## 2. Core Capability Areas

### A. String, Text, Tokenization & Safe Display (`strings_and_text.go`)
- **Acronym-Aware Case & Slugs**: `Words`, `ToSnake`, `ToKebab`, `ToCamel`, `ToPascal`, `ToSlug` (with Latin diacritic folding).
- **Padding, Wrapping & Indentation**: `PadLeft`, `PadRight`, `PadCenter`, `TruncateMiddle`, `TruncateWords`, `WordWrap`, `IndentLines`, `Dedent`.
- **Extraction, Sanitization & Tokenization**: `Between`, `Before`, `After`, `EnsurePrefix`, `EnsureSuffix`, `CollapseSpaces`, `StripControlChars`, quote/escape-aware `TokenizeQuoted`, and single-pass `TemplateInterpolate`.

### B. Number, Overflow-Safe Math, Statistics & Formatting (`numbers_and_math.go`)
- **Bounds & Interpolation**: `Clamp[T]`, `InRange[T]`, `Lerp`, `InverseLerp`, `Remap`, `ApproxEqual`, `RoundToPlaces`.
- **Overflow-Checked Integer Arithmetic**: `CheckedAddInt64`, `CheckedSubInt64`, `CheckedMulInt64`, `CheckedDivInt64` (guarding `math.MinInt64 / -1` and `ErrDivisionByZero`).
- **Statistical Aggregation (`StatsSummary`)**: `SummarizeNumbers[T]` (single-allocation Welford online variance/StdDev + interpolated `Median`, `P90`, `P95`, `P99`), `Sum[T]`, `Mean[T]`, `Percentile[T]`.
- **Numeric Formatting**: `FormatThousands`, `FormatBytesIEC`, `FormatPercentage`.

### C. Date, Time, Calendar, Business-Day & Durations (`datetime.go`)
- **DST-Safe Calendar Boundaries**: `StartOfDay`, `EndOfDay`, `StartOfWeek`, `EndOfWeek`, `StartOfMonth`, `EndOfMonth`, `StartOfQuarter`, `EndOfQuarter`, `StartOfYear`, `EndOfYear`, `IsLeapYear`, `DaysInMonth`, `AddMonthsClamped`.
- **Business-Day & Age Calculations**: `IsWeekend`, `IsBusinessDay`, `AddBusinessDays`, `BusinessDaysBetween`, `AgeInYears`.
- **`TimeRange` & Human Durations**: `NewTimeRange`, `Contains`, `Overlaps`, `Intersection`, `SplitByDuration`, `ParseHumanDuration` (supporting `w` weeks and `d` days), `FormatHumanDuration`, `RelativeTime`.

### D. Collection, Diffing, Pointer & Conversion Helpers (`collections_and_values.go`)
- **Value & Pointer Helpers**: `Ptr`, `ValOrZero`, `ValOr`, `Coalesce`, `DefaultIfZero`, `Ternary`, `TernaryLazy`.
- **Generic Slice & Map Helpers**: `DiffSlices` (`Added`, `Removed`, `Unchanged`), `ContainsAll`, `ContainsAny`, `Zip`, `Unzip`, `KeyBy`, `GroupBy`, `Pluck`, `Compact`, `RotateSlice`, `MergeMaps`, `PickMap`, `OmitMap`, `InvertMap`, `MapKeysSorted`, `MapEntriesSorted`.
- **Diagnostic Type Conversions**: `ToInt64`, `ToFloat64`, `ToBool` returning structured `*ConversionError`.

### E. URL Redaction, Safe Paths & Control Flow (`urls_paths_and_control.go`)
- **URL & Path Helpers**: `URLBuilder` (`ParseURLBuilder`, `JoinPath`, `SetQuery`, `RedactedString`), `NormalizeURL`, `SafeJoinPath` (`ErrPathTraversal`), `SanitizeFilename`.
- **Encoding & Masking**: `Base64URLEncode`, `Base64URLDecode`, `ConstantTimeEqualString`, `MaskEmail`.
- **Error & Control-Flow**: `SafeRun`, `SafeRunValue[T]`, `ErrorList`, LIFO `CloserGroup`, and context-aware `RetryWithBackoff[T]`.

---

## 3. Verification Commands

```bash
cd primitives/helpers
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -v -race ./...
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -bench=. -benchmem -run=^$ ./...
```
