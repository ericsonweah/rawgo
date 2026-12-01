# `github.com/ericsonweah/rawgo/primitives/booking`

Zero-third-party-dependency **Booking, Appointments, Calendars & Events OS** primitive for Go (`v0.1.0`).

## Highlights

- **Zero External or Sibling Dependencies**: Built strictly on the Go standard library (`time`, `time/tzdata`, `database/sql`, `crypto/hmac`, `crypto/sha256`, `encoding/xml`, `encoding/csv`, `image/png`, `net/http`). Importing `booking` starts zero goroutines, timers, or network listeners.
- **Pillar A — Temporal, DST & RFC 5545 Recurrence Core**:
  - Authoritative IANA timezone loading (`LoadStrictLocation` rejecting `""` and `"Local"`) and explicit spring-forward gap & fall-back fold resolution (`ResolveLocalWallTime` / `ResolveLocalComponents` with `DSTReject`, `DSTCompatible`, `DSTShiftForward`, `DSTFirstFold`, `DSTSecondFold`).
  - Bounded-window RFC 5545 `RRULE` (`DAILY`/`WEEKLY`/`MONTHLY`/`YEARLY`, `INTERVAL`, ordinal `BYDAY` like `2TU`/`-1FR`, `BYMONTHDAY`, `BYMONTH`, `BYSETPOS`, `COUNT`, `UNTIL`, `WKST`), `RDATE`, `EXDATE`, and single / `this_and_following` (`UNTIL` split via `SplitSeriesAt` / `ApplyEventSeriesOverride`) / `all` series overrides without database row bloat.
  - Native `.ics` serializer & parser (`VCALENDAR`, `VEVENT`, `VFREEBUSY`, `VALARM`, `PUBLISH`/`REQUEST`/`CANCEL`/`REPLY`), signed revocable `webcal://` subscription feeds with strong `ETag` (`304`), and an HTTP CalDAV (`PROPFIND` / `REPORT` / `VFREEBUSY`) bridge.
- **Pillar B — Appointments, Multi-Resource Constraints & Calendly++ Routing**:
  - Services, categories, duration tiers, add-on extras, multi-appointment session passes, before/after/location buffers, provider split working hours, holiday blackouts, and anti-burnout caps.
  - Conjunctive Multi-Resource booking (Staff + Physical Room + Shared Equipment Pool quantity `k` simultaneously).
  - `1_on_1`, `collective`, `round_robin` (`weighted`, `least_recently_assigned`, `equalized_hours`, `strict_priority`), `group`, conditional Smart Routing Forms, and Group Meeting Polls ("Find a Time").
- **Pillar C — Events OS, Multi-Track Agendas, Tiered Tickets, SVG Seating, Waitlists & Check-In**:
  - Venues, organizers, speakers, sponsors, conflict-checked multi-track conference agendas, free RSVPs, Early-Bird / VIP / Group Table Bundle tickets, Shared Capacity Pools, pure-SVG reserved seating maps, automated Priority Claim Hold waitlists, clean-room ISO/IEC 18004 QR Code SVG & PNG generation, anti-passback check-in desk, and OWASP formula-safe CSV export.
- **Pluggable Persistence**: `MemoryStore`, atomic `FileStore`, and parameterized `SQLStore` (`SQLDialectQuestion` `?` and `SQLDialectDollar` `$1`).
