# rawgo-i18n (`primitives/i18n`)

`github.com/ericsonweah/rawgo/primitives/i18n` is a 100% zero-third-party-dependency internationalization, localization, BCP 47 language tag negotiation, CLDR pluralization, ICU message formatting, and isomorphic browser bundle export engine for Go applications and RawGo MVC.

## Capabilities

- **BCP 47 Tag Parsing & RFC 4647 `Accept-Language` Negotiation**: Normalizes language/script/region subtags, resolves RTL/LTR directionality (`DirectionRTL` vs `DirectionLTR`), and negotiates HTTP `Accept-Language` headers with `q=` weights.
- **CLDR Cardinal & Ordinal Plural Rules**: Built-in plural category selection (`zero`, `one`, `two`, `few`, `many`, `other`) across 20+ language families (Germanic, Romance, Slavic, Semitic/Arabic, Celtic, CJK).
- **ICU Message Compiler & XSS-Safe HTML Formatting**: Evaluates `{count, plural, ...}`, `{rank, selectordinal, ...}`, `{role, select, ...}`, and `{var}` placeholders, with `FormatHTML` escaping untrusted argument values before substitution.
- **Locale-Aware Number, Currency, Date & Relative-Time Formatting**: Formats numbers, ISO 4217 currencies (`USD`, `EUR`, `GBP`, `JPY`, etc.), dates, and relative times.
- **Isomorphic Browser Bundle Export**: `ExportBrowserBundle(locale)` produces a merged fallback table with a deterministic SHA-256 digest for `@rawgo/frontend/i18n`.

## Verification

```sh
GOWORK=off GOPROXY=off go test -race -v ./...
GOWORK=off GOPROXY=off go test -fuzz=FuzzAcceptLanguageAndICUFormat -fuzztime=3s ./...
```
