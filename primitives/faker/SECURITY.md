# `rawgo-faker` Security, Privacy & Safe-by-Default Policy

## 1. Synthetic-Only & Non-Live Identifiers by Default

`rawgo-faker` is engineered so generated fixtures never accidentally target real third-party network endpoints, real email inboxes, real telephone subscribers, or real financial/government identities:

- **Email & Domain Safety (RFC 2606)**: `SafeEmail()`, `SafeDomain()`, `Person()`, `B2BCompany()`, and `URL()` strictly emit domains under IANA-reserved testing suffixes (`.example.com`, `.example.org`, `.example.net`, `.test`).
- **IPv4 & IPv6 Documentation Blocks (RFC 5737 / RFC 3849)**: `SafeIPv4()` generates addresses exclusively within `192.0.2.0/24` (TEST-NET-1), `198.51.100.0/24` (TEST-NET-2), and `203.0.113.0/24` (TEST-NET-3). `IPv6()` generates addresses exclusively within `2001:db8::/32`.
- **MAC Address Safety (IEEE 802)**: `MACAddress()` sets the locally-administered unicast bit (`0x02`) on the first octet so generated hardware addresses never collide with globally assigned IEEE OUI vendor burned-in addresses.
- **Telephone Number Safety**: `PhoneE164()` and `PhoneNational()` use reserved fictional ranges (`+1-555-0100..0199` in North America, Ofcom TV/drama `+44 1632 960XXX` in the UK, and non-allocated test prefixes in `fr_FR`, `de_DE`, `es_ES`, and `ja_JP`).
- **Financial & Tax Number Safety**:
  - `TestCreditCard` uses well-known sandbox/test IIN prefixes (`424242...`, `555555...`, `378282...`) and sets `IsSyntheticTestNumber: true`.
  - `TestIBAN` embeds the literal `"TEST"` bank code while satisfying ISO 13616 mod-97 checksums.
  - `TestSSN` uses the `900-XX-XXXX` prefix never assigned by the US Social Security Administration.
  - `B2BCompany().TestTaxID` prefixes all tax identifiers with `TEST-EIN-`.

## 2. Not for Cryptographic Secrets or Authentication Tokens

`DeterministicPRNG` (`xoshiro256**`) is designed for reproducible test fixtures and high-throughput simulation. Even when initialized via `NewRandom()`, `rawgo-faker` outputs must **never** be used as cryptographic keys, production passwords, session IDs, or authentication tokens. Use `crypto/rand`, `rawgo-hash`, `rawgo-jwt`, `rawgo-session`, or `rawgo-auth` for security credentials.

## 3. Resource Exhaustion & Production Seeding Safeguards

- **Batch & Uniqueness Bounds**: `Config.MaxBatchSize` (default `100,000`) and `Config.MaxUniqueAttempts` (default `10,000`) prevent unbounded memory allocation or infinite uniqueness retry loops (`ErrBatchLimitExceeded`, `ErrUniquenessExhausted`).
- **MVC Production Guard**: `mvc.SeedModelWithFaker`, `app.RegisterFakerSeeder`, and `app.NewFakerDatasetHandler` automatically refuse to run when `APP_ENV=production` (`mvc.ErrProductionSeedingBlocked`) unless `ALLOW_PRODUCTION_SEEDING=true` is explicitly configured.
