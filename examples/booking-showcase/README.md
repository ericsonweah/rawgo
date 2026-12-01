# Booking Showcase (`examples/booking-showcase`)

Demonstrates direct standalone use of `github.com/ericsonweah/rawgo/primitives/booking` in an ordinary Go `net/http` application with zero MVC imports, zero sibling RawGo primitives, and zero third-party dependencies:

- Authoritative IANA timezone & conjunctive multi-provider + multi-resource slot search (`GET /api/slots`).
- Bounded-TTL atomic slot holds (`POST /api/appointments/holds`) and appointment confirmation.
- RFC 5545 recurring event series, cryptographic QR SVG badges, and anti-passback check-in (`POST /api/checkin`).
- Signed `.ics` calendar feeds (`GET /api/feeds/{token}.ics`) and CalDAV `PROPFIND` / `REPORT` (`207 Multi-Status`).

## Run & Test

```bash
GOWORK=off GOPROXY=off go test -race ./...
GOWORK=off GOPROXY=off go run .
```
