# Security Policy & Threat Mitigations — `rawgo-validator` (`v0.2.0`)

## 1. Automatic Sensitive Field & Value Redaction
- `Result.Add` inspects field names, labels, `sensitive:"true"` struct tags, and string values (`IsSensitiveFieldName`, `IsSensitiveValueString`).
- Any field matching `password`, `passwd`, `secret`, `token`, `api_key`, `private_key`, `credit_card`, `card_number`, `cvv`, `ssn`, or `_csrf` has `FieldError.Value` stripped (`nil`) before storage or JSON serialization.
- `SanitizeOldInput` strips sensitive fields before repopulating HTML form values.

## 2. Cyclic Graph & Deep Nesting Protection
- `Engine` tracks visited pointer addresses along the active traversal branch and enforces `MaxDepth` (default `32`).
- Cyclic pointer graphs emit a structured `validation.cycle_detected` error and terminate immediately without stack overflow.
- Deeply nested structures exceeding `MaxDepth` emit `validation.max_depth`.

## 3. Algorithmic & Memory Bounds
- Go's standard `regexp` package uses a linear-time Thompson NFA engine, and `MaxRegexInputBytes` (`16 KiB`) bounds regex input size.
- `IsEmail`, `IsHTTPURL`, `IsHTTPSURL`, `IsHostname`, `IsUUID`, `IsULID`, `IsSlug`, and `IsE164` enforce strict RFC length limits before parsing.
- `DecodeAndValidateJSON` bounds HTTP request bodies via `io.LimitReader` (default `1 MiB`).

## 4. Non-Mutating Deterministic Evaluation
- Validation never mutates caller structs, slices, or maps.
- External context-aware rules (`RegisterContextRule`) only execute if all deterministic local rules on the same field pass first, preventing invalid/malformed inputs from triggering database queries.
