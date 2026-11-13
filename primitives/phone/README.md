# `rawgo-phone` (`github.com/ericsonweah/rawgo/primitives/phone` `v0.2.0`)

**Enterprise-Grade International Phone Number Intelligence, Multi-Tier Validation, Formatting, and Telephony Verification Primitive for Go.**

`rawgo-phone` is a 100% zero-third-party-dependency, self-contained RawGo primitive built solely on Go's standard library. It works directly in any ordinary Go application and integrates cleanly into RawGo MVC (`mvc/phone_mvc.go`) through its public API.

---

## Core Capabilities

1. **Authoritative ITU-T E.164 & National Numbering-Plan Metadata (`MetadataRegistry`)**
   - Pre-populated, versioned (`2026.11-itu-e164-rev4`) national numbering plans for **52 countries and territories** across all 9 ITU-T geographic zones.
   - Shared calling-code disambiguation by area/subscriber prefix:
     - `+1` NANP (`US`, `CA`, `PR`, `DO`, `JM`, `TT`, `BB`, `BS`)
     - `+7` (`RU`, `KZ`)
     - `+44` (`GB`, `JE`, `GG`, `IM`)
   - Significant leading zero preservation for Italian geographic fixed lines (`IT`, `LeadingZeroSignificant: true`, e.g., `+390669812345`).
   - Service type classification (`TypeMobile`, `TypeFixedLine`, `TypeFixedLineOrMobile`, `TypeTollFree`, `TypePremiumRate`, `TypeSharedCost`, `TypeVoIP`, `TypePersonalNumber`, `TypeReservedTest`, `TypeEmergency`, `TypeShortCode`).
   - Cloneable registry (`DefaultRegistry().Clone()`) and `RegisterRegion` for custom or updated national numbering rules without mutating global state.

2. **Region-Aware Parsing & Normalization (`Parse`, `ParseWithOptions`)**
   - Preserves phone numbers textually (`PhoneNumber`) — never converts phone numbers into integers.
   - Supports E.164 (`+14155552671`), national dialing with trunk prefixes (`020 7946 0123`, `(415) 555-2671`), international exit prefixes (`011`, `00`, `010`, `0011`, `810`, `001`, `0014`), parenthesized trunk zero stripping (`+44 (0) 20 7946 0123`), RFC 3966 `tel:` URIs (`tel:+44-2079-460123;ext=88` and `;phone-context=+44`), and human extensions (`ext. 123`, `x456`, `#789`).
   - Normalizes full-width ASCII (`＋１（４１５）...`), Arabic-Indic (`+٩٧١...`), and Extended Arabic-Indic digits.
   - Optional ITU E.161 vanity keypad conversion (`AllowAlphaKeypad: true`, e.g., `1-800-FLOWERS` -> `+18003569377`).

3. **Multi-Tier Validation (`Validate`, `ValidateWithOptions`, `ValidateSpecialService`)**
   - Explicitly separates:
     - `SyntacticallyParseable`
     - `IsPossibleLength`
     - `IsValidForRegion`
     - `IsReservedTestNumber` (e.g., NANP `555-01XX`, UK Ofcom TV ranges `01632 960XXX`, `07700 900XXX`, AU ACMA TV ranges)
     - `IsEmergencyNumber` (`911`, `112`, `999`, `000`, `110`, `119`) and `IsShortCode`
     - `OwnershipVerified` (explicitly `false` until verified via `VerificationService`, accompanied by `OwnershipDisclaimer`).

4. **Formatting, Dialing, Comparison & Privacy Masking**
   - `FormatE164`, `FormatInternational`, `FormatNational`, `FormatRFC3966`
   - `FormatDialFrom(target, originRegionISO2)` for local, cross-NANP, and international IDD dialing
   - `Mask(num)` PII redaction (`+141****2671`) safe for logs and audit trails
   - `Equal(a, b)` & `EqualStrings(rawA, rawB, defaultRegion)`
   - `ParseBatch(inputs, opts)` for high-throughput bulk ingestion

5. **Telephony Delivery, OTP Ownership Verification & Progressive-Enhancement Web Helpers**
   - Provider-neutral `SMSProvider` and `VoiceProvider` interfaces, `CalculateSMSSegments` (`GSM-7` vs `UCS-2`), `MemoryTelephonyProvider`, and `WebhookSMSProvider` (`HMAC-SHA256` signed HTTP webhooks).
   - `VerificationService` (`StartVerification`, `CheckVerification`, `VerifyAttestation`): enforces user consent (`ConsentGranted`), blocks premium-rate and reserved-test numbers, applies per-destination and per-IP rate limits + resend cooldowns, stores only salted SHA-256 OTP hashes, compares codes in constant time (`subtle.ConstantTimeCompare`), caps brute-force attempts, and issues HMAC-SHA256 signed `OwnershipAttestation` tokens.
   - Accessible, progressive-enhancement HTML/JS form helpers (`RenderPhoneInputHTML`, `PhoneInputEnhancerJS`, `ParseHTTPFormPhone`).

---

## Quick Start (Standalone Go)

```go
package main

import (
	"fmt"
	"github.com/ericsonweah/rawgo/primitives/phone"
)

func main() {
	num, err := phone.Parse("(415) 555-2671 ext. 42", "US")
	if err != nil {
		panic(err)
	}
	fmt.Println("E.164:", num.E164)                                      // +14155552671
	fmt.Println("International:", phone.Format(num, phone.FormatInternational)) // +1 415-555-2671 ext. 42
	fmt.Println("RFC3966:", phone.Format(num, phone.FormatRFC3966))      // tel:+1-415-555-2671;ext=42
	fmt.Println("Masked:", phone.Mask(num))                              // +141****2671
}
```

---

## Standalone Verification Commands

```sh
cd primitives/phone
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go vet ./...
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -v ./...
GOWORK=off GOPROXY=off GOSUMDB=off go test -race ./...
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -bench=. -benchmem -run=^$ ./...
```
