# Origin, Provenance & Reuse Record — `github.com/ericsonweah/rawgo/primitives/booking`

## 1. First-Party Clean-Room Ownership & Zero-Dependency Boundary

`github.com/ericsonweah/rawgo/primitives/booking` (`v0.1.0`, MIT License) is a 100% first-party, clean-room Go standard-library implementation authored directly for RawGo against public IETF / ISO / W3C specifications:

- **IETF RFC 5545 / RFC 5546 / RFC 6047 / RFC 4791**: iCalendar (`VCALENDAR`, `VEVENT`, `VFREEBUSY`, `VALARM`, `RRULE`, `RDATE`, `EXDATE`), iTIP/iMIP (`PUBLISH`, `REQUEST`, `CANCEL`, `REPLY`), and CalDAV (`PROPFIND`, `REPORT`, `free-busy-query`).
- **ISO/IEC 18004**: Byte-mode QR Code Versions 1–10 (Error Correction Levels L & M) using GF(256) Reed-Solomon polynomial remainder (`0x11D`), BCH format info (`0x537` XOR `0x5412`), Golay version info (`0x1F25`), and 8-mask penalty evaluation rendered directly to strict-CSP SVG (`RenderQRCodeSVG`) and lossless PNG (`RenderQRCodePNG`).
- **Zero External or Sibling Imports**: `go.mod` declares zero `require` or `replace` directives. Verified offline via `GOWORK=off GOPROXY=off go test -race ./...` and `rawgo verify-deps`.

## 2. Independently Maintained First-Party Copies Across Primitives

In accordance with `AGENTS.md` (*Independent primitive architecture*: *"RawGo-owned code may be incorporated as native implementation maintained independently by the receiving primitive. Remove dependency on its origin and track provenance and relevant fixes across copies"*):

| Capability | Canonical Standalone Primitive | Independently Maintained Native Copy in `primitives/admin` |
|---|---|---|
| Authoritative IANA Timezone & DST Gap/Fold Resolution (`time/tzdata`) | [`temporal_and_rrule.go`](./temporal_and_rrule.go) | [`../admin/v12_booking_ics_qr.go`](../admin/v12_booking_ics_qr.go) |
| RFC 5545 `RRULE` Bounded Evaluator & `.ics` Serializer/Parser | [`temporal_and_rrule.go`](./temporal_and_rrule.go), [`ics_and_caldav.go`](./ics_and_caldav.go) | [`../admin/v12_booking_ics_qr.go`](../admin/v12_booking_ics_qr.go) |
| Clean-Room ISO/IEC 18004 QR Code SVG Generator & HMAC Token Codec | [`qr_iso18004.go`](./qr_iso18004.go) | [`../admin/v12_booking_ics_qr.go`](../admin/v12_booking_ics_qr.go) |
| Admin Studio + Standalone Scheduling/Events Domain Coordination | [`models_and_stores.go`](./models_and_stores.go), [`availability_and_engine.go`](./availability_and_engine.go), [`http_handler.go`](./http_handler.go) | [`../admin/v12_booking_engine.go`](../admin/v12_booking_engine.go) + MVC composition in [`../../mvc/packs/booking`](../../mvc/packs/booking) & [`../../mvc/packs/admin`](../../mvc/packs/admin) |
