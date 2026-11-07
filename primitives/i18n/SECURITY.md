# Security Policy — `primitives/i18n`

- **Bounded Header & Tag Parsing**: `ParseTag` and `NegotiateAcceptLanguage` cap tag length (`64` bytes) and `Accept-Language` header size (`4096` bytes, `64` ranges) to prevent CPU exhaustion on malformed headers.
- **XSS-Safe Parameter Interpolation**: `Catalog.FormatHTML` escapes untrusted interpolation values with `html.EscapeString` prior to substituting into trusted templates, verified by `FuzzAcceptLanguageAndICUFormat`.
