# Changelog — `rawgo-helpers` (`github.com/ericsonweah/rawgo/primitives/helpers`)

## `v0.2.0` (2026-11-04)

- Initial production release of `github.com/ericsonweah/rawgo/primitives/helpers` (`v0.2.0`) as RawGo's 31st standalone zero-dependency primitive.
- Added string, text, padding, wrapping, quote-aware tokenization, and single-pass interpolation helpers (`Words`, `ToSnake`, `ToKebab`, `ToCamel`, `ToPascal`, `ToSlug`, `PadLeft`, `PadRight`, `PadCenter`, `TruncateMiddle`, `TruncateWords`, `WordWrap`, `IndentLines`, `Dedent`, `Between`, `Before`, `After`, `EnsurePrefix`, `EnsureSuffix`, `CollapseSpaces`, `StripControlChars`, `TokenizeQuoted`, `TemplateInterpolate`).
- Added overflow-safe integer arithmetic, clamping/interpolation, Welford statistical aggregation, and numeric formatting (`Clamp`, `InRange`, `Lerp`, `InverseLerp`, `Remap`, `ApproxEqual`, `RoundToPlaces`, `CheckedAddInt64`, `CheckedSubInt64`, `CheckedMulInt64`, `CheckedDivInt64`, `SummarizeNumbers`, `Percentile`, `FormatThousands`, `FormatBytesIEC`, `FormatPercentage`).
- Added DST-safe calendar boundary, business-day, `TimeRange`, and extended duration helpers (`StartOfDay`..`EndOfYear`, `AddMonthsClamped`, `IsBusinessDay`, `AddBusinessDays`, `BusinessDaysBetween`, `AgeInYears`, `TimeRange`, `ParseHumanDuration`, `FormatHumanDuration`, `RelativeTime`).
- Added generic slice/map diffing, pointer/value defaulting, and diagnostic type conversion helpers (`Ptr`, `ValOr`, `Coalesce`, `DefaultIfZero`, `Ternary`, `DiffSlices`, `ContainsAll`, `Zip`, `Unzip`, `KeyBy`, `GroupBy`, `Pluck`, `Compact`, `RotateSlice`, `MergeMaps`, `PickMap`, `OmitMap`, `InvertMap`, `MapKeysSorted`, `ToInt64`, `ToFloat64`, `ToBool`).
- Added `URLBuilder` (with `RedactedString`), `NormalizeURL`, `SafeJoinPath`, `SanitizeFilename`, `MaskEmail`, `SafeRun`, `ErrorList`, LIFO `CloserGroup`, and `RetryWithBackoff`.
