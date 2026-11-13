# Origin and Provenance Tracking — `rawgo-helpers` (`primitives/helpers`)

Per `AGENTS.md` ("RawGo-owned implementation may be incorporated from one primitive into another as native code owned and maintained by the receiving primitive... Track origins so relevant fixes can be evaluated across copies"):

- **Acronym-Aware Word Splitting & Retry Jitter Lineage**:
  - `Words` / case conversion in [`strings_and_text.go`](./strings_and_text.go) and cryptographic backoff jitter in [`urls_paths_and_control.go`](./urls_paths_and_control.go) share first-party RawGo design lineage with `github.com/ericsonweah/rawgo/primitives/support` (`v0.2.0`), maintained independently as owned source inside `github.com/ericsonweah/rawgo/primitives/helpers` with zero runtime or build coupling between the two primitives.
- **Third-Party Code**: Zero (`0`). All algorithms (Welford's online variance, clamped calendar arithmetic, quote-aware tokenizer, `SafeJoinPath` traversal guard, `URLBuilder` query redaction, and `CloserGroup` LIFO cleanup) are 100% original RawGo-owned Go standard-library implementations.
