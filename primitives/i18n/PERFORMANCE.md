# Performance — `primitives/i18n`

- **Single-Pass ICU Brace Matching & `strings.Builder` Rendering**: `FormatMessage` and `FormatNumber` stream output into pre-sized `strings.Builder` instances without regex compilation.
- **RWMutex-Protected Catalog Lookups**: Concurrent reads across HTTP request goroutines scale without lock contention.
