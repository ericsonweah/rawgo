# Security & Privacy Policy — `rawgo-phone` (`v0.2.0`)

## Threat Model & Security Controls

1. **Bounded Input Parsing (`DefaultMaxInputBytes = 128`)**
   - `ParseWithOptions` and `ValidateWithOptions` enforce an upper byte limit (`DefaultMaxInputBytes = 128`, configurable via `ParseOptions.MaxInputBytes`) before allocating builders or scanning runes, preventing algorithmic/allocation DoS on untrusted HTTP or batch inputs.
   - Control characters (`< 0x20` other than `\t`) and non-`tel:` URI schemes (`javascript:`, `http:`, `sip:`) are rejected immediately with `ErrInvalidSyntax`.

2. **Separation of Numbering-Plan Validity vs. Verified Ownership**
   - `ValidationResult` always initializes `OwnershipVerified = false` and populates `VerificationDisclaimer` (`OwnershipDisclaimer`).
   - Only a completed `VerificationService.CheckVerification` challenge sets `OwnershipVerified = true` and produces an HMAC-SHA256 signed `OwnershipAttestation`.

3. **Toll-Fraud & Reserved-Test Protection**
   - Outbound telephony (`MemoryTelephonyProvider`, `WebhookSMSProvider`, `VerificationService`) unconditionally blocks `TypePremiumRate` destinations (`ErrPremiumRateBlocked`) to prevent toll-fraud/IRSF abuse.
   - Fictional/reserved test ranges (`555-01XX` in NANP, Ofcom TV numbers in UK, ACMA TV numbers in AU) are flagged with `IsReservedTest = true` and blocked from production OTP dispatch (`ErrReservedTestNumber`) unless `AllowReservedTest` is explicitly enabled for test environments.
   - Outbound SMS and Voice calls require explicit user consent (`ConsentGranted: true`, returning `ErrConsentRequired` otherwise).

4. **Cryptographic OTP & Attestation Hardening**
   - OTP codes are generated exclusively with `crypto/rand` (`generateNumericOTP`).
   - Raw OTP codes are never stored in `VerificationService`: each challenge generates a 16-byte random salt and stores `SHA-256(salt || ":" || challengeID || ":" || e164 || ":" || code)`.
   - Verification checks compare both the canonical E.164 destination and the salted OTP hash using `crypto/subtle.ConstantTimeCompare`.
   - Challenges enforce per-destination cooldowns (`ErrCooldownActive`), per-destination and per-IP sliding-window rate limits (`ErrRateLimited`), strict TTL expiration (`ErrChallengeExpired`), single-use consumption (`ErrChallengeConsumed`), and brute-force attempt lockouts (`ErrMaxAttemptsExceeded`).

5. **PII Redaction (`Mask`)**
   - `Mask(num)` and `num.Masked()` redact middle subscriber digits (`+141****2671`) so logs, metrics, and event buses never leak raw subscriber phone numbers.
