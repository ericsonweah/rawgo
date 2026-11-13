# Changelog — `rawgo-phone` (`github.com/ericsonweah/rawgo/primitives/phone`)

## `v0.2.0` (2026-11-03)

- **Added**: `MetadataRegistry` (`2026.11-itu-e164-rev4`) with 52 countries and territories across all 9 ITU-T zones, shared calling-code disambiguation (`+1` NANP for `US`, `CA`, `PR`, `DO`, `JM`, `TT`, `BB`, `BS`; `+7` for `RU`, `KZ`; `+44` for `GB`, `JE`, `GG`, `IM`), and Italian significant leading zero preservation (`IT`).
- **Added**: `Parse`, `ParseWithOptions`, `Validate`, `ValidateWithOptions`, and `ValidateSpecialService` with RFC 3966 `tel:` URI support, extensions (`ext.`, `x`, `#`), international exit prefixes (`011`, `00`, `010`, `0011`), Unicode digit normalization (full-width ASCII, Arabic-Indic, Extended Arabic-Indic), optional vanity keypad conversion (`AllowAlphaKeypad`), and reserved test range detection (`555-01XX`, Ofcom TV ranges).
- **Added**: `Format` (`FormatE164`, `FormatInternational`, `FormatNational`, `FormatRFC3966`), `FormatDialFrom`, `Mask`, `Equal`, `EqualStrings`, and `ParseBatch`.
- **Added**: Provider-neutral `SMSProvider` & `VoiceProvider` interfaces, `CalculateSMSSegments` (`GSM-7` / `UCS-2`), `MemoryTelephonyProvider`, `WebhookSMSProvider` (`HMAC-SHA256`), and `VerificationService` (`StartVerification`, `CheckVerification`, `VerifyAttestation`).
- **Added**: Progressive-enhancement HTML/JS form helpers (`RenderPhoneInputHTML`, `PhoneInputEnhancerJS`, `ParseHTTPFormPhone`).
- **Added**: Standalone consumer showcase (`examples/phone-showcase`) and RawGo MVC integration (`mvc/phone_mvc.go`).
