# Changelog — `rawgo-validator` (`github.com/ericsonweah/rawgo/primitives/validation`)

## `v0.2.0` (2026-11-04)

### Added
- **Structured Error & Localization System (`validation.go`)**:
  - `FieldError`, `Result` (`Items`, `FieldErrors`, `First`, `ToErrors`, `MarshalJSON`), and `ConfigError` separating user-input validation errors from rule/schema configuration errors.
  - `Translator` and `CatalogTranslator` with built-in `"en"`, `"es"`, and `"fr"` message templates.
  - Automatic sensitive field and token value redaction in `Result`.
- **Zero-Allocation Foundational Format Validators (`formats_and_rules.go`)**:
  - `IsEmail`, `IsURL`, `IsHTTPURL`, `IsHTTPSURL`, `IsUUID`, `IsULID`, `IsIP`, `IsIPv4`, `IsIPv6`, `IsCIDR`, `IsHostname`, `IsSlug`, `IsAlpha`, `IsAlphaNum`, `IsASCII`, `IsNumericString`, `IsHex`, `IsBase64`, `IsSemVer`, `IsJSON`, `IsLuhn`, `IsE164`, `IsISO3166Alpha2`, `IsISO4217Currency`, and `CheckPasswordStrength`.
- **Reflection-Cached Struct Tag Engine (`engine_and_tags.go`)**:
  - `Engine` (`NewEngine`, `ValidateStruct`, `ValidateStructPartial`, `ValidateContext`, `ValidateValue`).
  - Nested structs, `dive` slices/arrays/maps (`keys`/`endkeys`), cross-field comparisons (`eqfield`, `nefield`, `gtfield`, `gtefield`, `ltfield`, `ltefield`), and conditional rules (`required_if`, `required_unless`, `required_with`, `required_without`, `excluded_with`).
  - Cycle detection (`cycle_detected`), `MaxDepth` protection (`max_depth`), `RegisterRule`, `RegisterContextRule` (short-circuiting on local failure), `Validatable`, and `ContextValidatable`.
- **Immutable Compiled Schemas & HTTP Helpers (`schema_and_http.go`)**:
  - `StructSchema[T]` (`CompileStructSchema[T]`) and `MapSchema` (`RequireAtLeastOne`, `RequireExactlyOne`, `MutuallyExclusive`, `When`, `ValidateMap`, `ValidatePartialMap`, `ValidateForm`).
  - `DecodeAndValidateJSON[T]` and `WriteValidationErrorJSON`.

### Preserved (`v0.1.0` Compatibility)
- `Errors` (`map[string][]string`), `New()`, `*Validator` fluent methods, and `SanitizeOldInput` remain 100% backward-compatible.
