// Package faker provides a deterministic, locale-aware, high-performance, zero-dependency
// synthetic data, fixture, and relational dataset generation engine for Go.
//
// Architectural Principles:
//   - Zero Third-Party Dependencies: Uses exclusively the Go 1.27 standard library and
//     RawGo-owned data catalogs and algorithms.
//   - Complete Standalone Independence: Imports zero other RawGo primitives and zero MVC packages.
//   - Cross-Platform Deterministic Reproducibility: Uses an explicit, portable SplitMix64 +
//     xoshiro256** pseudorandom state machine so identical seeds produce identical sequences
//     across operating systems, CPU architectures, Go versions, and worker counts.
//   - Safe-by-Default Synthetic Identifiers: Emails default to RFC 2606 reserved domains
//     (.example.com, .example.org, .test), IPv4/IPv6 addresses support RFC 5737 / RFC 3849
//     documentation ranges, phone numbers use reserved fictional ranges (e.g. NANPA 555-01XX),
//     and financial identifiers (Luhn test cards, test IBANs, 900-series SSNs) are strictly non-live.
//
// Security Notice:
//
// rawgo-faker is a deterministic synthetic test-data generator, NOT a cryptographic random
// number generator and NOT a production data anonymization tool. Never use Faker output for
// passwords, cryptographic keys, session identifiers, or security tokens.
package faker
