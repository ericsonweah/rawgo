# `examples/phone-showcase` — Standalone `rawgo-phone` Consumer Proof

This standalone Go module demonstrates consuming `github.com/ericsonweah/rawgo/primitives/phone` (`rawgo-phone`) directly in an ordinary Go application **without** importing RawGo MVC or any sibling primitive.

## What It Demonstrates

1. **Multi-Region Parsing & Disambiguation**:
   - Shared calling code `+1` (`US` vs `CA`) and `+44` (`GB` vs `JE`).
   - Italian significant leading zero preservation (`06 6981 2345` -> `+390669812345`).
   - Full-width ASCII (`＋８１...`) and Arabic-Indic (`+٩٧١...`) digit normalization.
2. **Multi-Tier Validation**:
   - Emergency number recognition (`112` in `DE`).
   - Reserved/fictional test range detection (`(415) 555-0199` in `US`).
3. **Formatting & Privacy Masking**:
   - `FormatE164`, `FormatInternational`, `FormatNational`, `FormatRFC3966`, `FormatDialFrom`, and `Mask`.
4. **OTP Ownership Verification & Progressive-Enhancement Web Helpers**:
   - `VerificationService` (`StartVerification`, `CheckVerification`, `VerifyAttestation`) with `MemoryTelephonyProvider` and `RenderPhoneInputHTML`.

## Verification Commands

```sh
cd examples/phone-showcase
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -v ./...
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go run .
```
