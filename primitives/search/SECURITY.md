# Security Policy & Controls — `github.com/ericsonweah/rawgo/primitives/search`

## XSS-Safe Snippet Highlighting

- `HighlightSnippet` passes every untrusted substring of document text (both inside and outside matched token byte spans) through `html.EscapeString` before inserting literal `<mark>` and `</mark>` tags. Embedded HTML/script payloads (`<script>`, `<img onerror=...>`) can never break out into executable markup.

## Algorithmic Complexity Bounds

- `ParseQuery` caps input length at `MaxQueryBytes = 4096` and boolean clauses at `MaxQueryClauses = 64`.
- Fuzzy queries enforce `MaxFuzzyDistance = 2` via `BoundedLevenshtein` with early row-minimum termination, and prefix/fuzzy term expansions cap candidate vocabulary expansions per clause (`<= 64`).
- Search pagination caps `Limit <= 500`.

## Storage Integrity & Single-Writer Safety

- Durable `Open(dir, ...)` acquires an exclusive OS directory lock (`syscall.Flock` on Unix, exclusive `LOCK` file on Windows), returning `ErrIndexLocked` on concurrent writer contention.
- Every WAL record and compacted snapshot carries a `CRC32-IEEE` checksum; interior corruption fails closed with `ErrCorruptIndex`.
