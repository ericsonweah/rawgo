// Package phone provides RawGo's zero-dependency, self-contained international
// phone-number intelligence, validation, formatting, and telephony verification
// primitive (`rawgo-phone`).
//
// It extends Go's standard library with:
//   - Authoritative, versioned ITU-T E.164 and national numbering-plan metadata
//     covering 52 countries and territories (`MetadataRegistry`), including shared
//     calling-code disambiguation (`+1` NANP area codes for US/CA/PR/JM/DO/TT/BB/BS,
//     `+7` for RU/KZ, `+44` for GB/JE/GG/IM) and Italian significant leading zeros.
//   - Region-aware parsing (`Parse`, `ParseWithOptions`) supporting E.164, national
//     dialing with trunk prefixes, international exit prefixes (`00`, `011`, `010`,
//     `0011`), RFC 3966 `tel:` URIs, extensions, and Unicode digit normalization.
//   - Multi-tier validation (`Validate`, `ValidateSpecialService`) distinguishing
//     syntactic parseability, structural length possibility, regional plan validity,
//     reserved test ranges (`555-01XX`, Ofcom TV numbers), short codes, emergency
//     numbers, and verified ownership.
//   - Formatting (`FormatE164`, `FormatInternational`, `FormatNational`, `FormatRFC3966`,
//     `FormatDialFrom`), canonical comparison (`Equal`), and PII masking (`Mask`).
//   - Provider-neutral SMS/Voice interfaces (`SMSProvider`, `VoiceProvider`),
//     `MemoryTelephonyProvider`, `WebhookSMSProvider`, OTP ownership verification
//     (`VerificationService`), and progressive-enhancement HTML/JS form helpers.
//
// Importing this package never starts background goroutines, opens network sockets,
// or performs remote lookups.
package phone
