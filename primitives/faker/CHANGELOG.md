# Changelog — `rawgo-faker`

## `v0.2.0` (2026-11-03)

- **Deterministic Cross-Platform PRNG**: Implemented `DeterministicPRNG` (`SplitMix64` + `xoshiro256**`), `PRNGState` checkpoint/restore (`SaveState` / `RestoreState`), and non-mutating child stream derivation (`Fork`).
- **Multi-Locale Catalogs**: Added built-in `LocaleCatalog` dictionaries for `en_US`, `en_GB`, `fr_FR`, `de_DE`, `es_ES`, and `ja_JP` with automatic fallback to `en_US` and custom locale registration (`RegisterLocale`).
- **Coherent Domain & Safe-by-Default Generators**: Added `PersonProfile`, `AddressProfile`, `CompanyProfile`, `ProductRecord`, `OrderRecord`, `InvoiceRecord`, `TestCreditCardRecord` (`VerifyLuhn`), `TestIBAN` (`VerifyIBAN`), `TestSSN`, RFC 2606 safe emails/domains, RFC 5737/3849 safe IPs, IEEE 802 locally-administered MAC addresses, `UUIDv4`, `UUIDv7`, and `ULID`.
- **Generic Model Factories & Cached Struct-Tag Reflection**: Added `Factory[T]` (`WithTrait`, `ApplyTraits`, `WithOverride`, `Make`, and parallel deterministic `MakeParallel`), `Unique`, `Optional`, and cached `Populate(dst)` struct-tag population.
- **Relational Dataset Graph & Streaming Exporters**: Added `BuildRelationalDataset` + `VerifyIntegrity()`, `EdgeCases()`, and zero-buffering `StreamJSON`, `StreamJSONLines`, and `StreamCSV`.
- **Standalone Showcase & MVC Integration**: Added `examples/faker-showcase` and `mvc/faker_mvc.go` (`NewFakerFactory`, `SeedModelWithFaker`, `RegisterFakerSeeder`, `NewFakerDatasetHandler`, and `rawgo fake-dataset` CLI command).
