// Package admin — V12 Booking, Appointments, Calendars & Events OS:
// Native Authoritative Timezone/DST Core, RFC 5545 RRULE/.ics/CalDAV & Clean-Room ISO/IEC 18004 QR SVG/PNG.
//
// Maintained natively inside primitives/admin with zero sibling or external dependencies.
// Provenance tracked in ORIGIN_AND_PROVENANCE.md.
package admin

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	_ "time/tzdata"
	"unicode/utf8"
)

var (
	ErrBookingAmbiguousTimezone = errors.New("admin/booking: authoritative IANA timezone required (\"Local\" is forbidden)")
	ErrBookingInvalidTimezone   = errors.New("admin/booking: unknown IANA timezone")
	ErrBookingInvalidWallTime   = errors.New("admin/booking: invalid local date or wall-clock time")
	ErrBookingDSTGap            = errors.New("admin/booking: local wall-clock time falls inside a nonexistent DST spring-forward gap")
	ErrBookingDSTFold           = errors.New("admin/booking: local wall-clock time is ambiguous across a DST fall-back fold")
	ErrBookingInvalidRRULE      = errors.New("admin/booking: invalid RFC 5545 RRULE")
	ErrBookingInvalidICS        = errors.New("admin/booking: invalid RFC 5545 iCalendar payload")
	ErrBookingInvalidToken      = errors.New("admin/booking: invalid, tampered, expired, or revoked cryptographic token")
	ErrBookingSlotConflict      = errors.New("admin/booking: requested slot or resource capacity is no longer available")
	ErrBookingSoldOut           = errors.New("admin/booking: event or ticket tier capacity reached")
	ErrBookingAlreadyCheckedIn  = errors.New("admin/booking: ticket has already been checked in (anti-passback)")
	ErrBookingNoticeCutoff      = errors.New("admin/booking: minimum reschedule or booking notice cutoff exceeded")
)

// BookingDSTPolicy controls DST spring-forward gap and fall-back fold disambiguation.
type BookingDSTPolicy string

const (
	BookingDSTCompatible   BookingDSTPolicy = "compatible"
	BookingDSTReject       BookingDSTPolicy = "reject"
	BookingDSTShiftForward BookingDSTPolicy = "shift_forward"
	BookingDSTFirstFold    BookingDSTPolicy = "first_fold"
	BookingDSTSecondFold   BookingDSTPolicy = "second_fold"
)

// BookingResolvedWallTime pairs a resolved local time and canonical UTC instant with DST diagnostics.
type BookingResolvedWallTime struct {
	UTC        time.Time `json:"utc"`
	Local      time.Time `json:"local"`
	TimeZone   string    `json:"timezone"`
	ZoneAbbrev string    `json:"zone_abbrev"`
	OffsetSecs int       `json:"offset_secs"`
	IsDSTGap   bool      `json:"is_dst_gap,omitempty"`
	IsDSTFold  bool      `json:"is_dst_fold,omitempty"`
	FoldIndex  int       `json:"fold_index,omitempty"`
}

var v12BookingLocCache sync.Map // map[string]*time.Location

// LoadBookingLocation loads an authoritative IANA timezone and rejects empty or "Local".
func LoadBookingLocation(tzName string) (*time.Location, error) {
	tz := strings.TrimSpace(tzName)
	if tz == "" || strings.EqualFold(tz, "local") {
		return nil, ErrBookingAmbiguousTimezone
	}
	if strings.EqualFold(tz, "utc") || tz == "Z" || tz == "Etc/UTC" {
		return time.UTC, nil
	}
	if cached, ok := v12BookingLocCache.Load(tz); ok {
		return cached.(*time.Location), nil
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return nil, fmt.Errorf("%w: %q", ErrBookingInvalidTimezone, tz)
	}
	v12BookingLocCache.Store(tz, loc)
	return loc, nil
}

// ConvertBookingInstantToZone converts any instant into canonical UTC in the target authoritative IANA zone.
func ConvertBookingInstantToZone(instant time.Time, tzName string) (time.Time, error) {
	loc, err := LoadBookingLocation(tzName)
	if err != nil {
		return time.Time{}, err
	}
	return instant.UTC().In(loc), nil
}

func v12ParseYMD(dateStr string) (int, time.Month, int, error) {
	t, err := time.Parse("2006-01-02", strings.TrimSpace(dateStr))
	if err != nil {
		return 0, 0, 0, fmt.Errorf("%w: %q", ErrBookingInvalidWallTime, dateStr)
	}
	return t.Year(), t.Month(), t.Day(), nil
}

func v12ParseHMS(clockStr string) (int, int, int, error) {
	parts := strings.Split(strings.TrimSpace(clockStr), ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, 0, 0, fmt.Errorf("%w: %q", ErrBookingInvalidWallTime, clockStr)
	}
	hh, err1 := strconv.Atoi(parts[0])
	mm, err2 := strconv.Atoi(parts[1])
	ss := 0
	var err3 error
	if len(parts) == 3 {
		ss, err3 = strconv.Atoi(parts[2])
	}
	if err1 != nil || err2 != nil || err3 != nil || hh < 0 || hh > 23 || mm < 0 || mm > 59 || ss < 0 || ss > 59 {
		return 0, 0, 0, fmt.Errorf("%w: %q", ErrBookingInvalidWallTime, clockStr)
	}
	return hh, mm, ss, nil
}

// ResolveBookingWallTime deterministically resolves a local YYYY-MM-DD + HH:MM[:SS] wall time in tzName.
func ResolveBookingWallTime(dateStr, clockStr, tzName string, policy BookingDSTPolicy) (BookingResolvedWallTime, error) {
	loc, err := LoadBookingLocation(tzName)
	if err != nil {
		return BookingResolvedWallTime{}, err
	}
	y, m, d, err := v12ParseYMD(dateStr)
	if err != nil {
		return BookingResolvedWallTime{}, err
	}
	hh, mm, ss, err := v12ParseHMS(clockStr)
	if err != nil {
		return BookingResolvedWallTime{}, err
	}
	return v12ResolveLocalComponents(y, m, d, hh, mm, ss, loc, strings.TrimSpace(tzName), policy)
}

func v12ResolveLocalComponents(y int, m time.Month, d, hh, mm, ss int, loc *time.Location, tzLabel string, policy BookingDSTPolicy) (BookingResolvedWallTime, error) {
	if loc == nil {
		return BookingResolvedWallTime{}, ErrBookingAmbiguousTimezone
	}
	utcCheck := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	if utcCheck.Year() != y || utcCheck.Month() != m || utcCheck.Day() != d ||
		hh < 0 || hh > 23 || mm < 0 || mm > 59 || ss < 0 || ss > 59 {
		return BookingResolvedWallTime{}, fmt.Errorf("%w: calendar date out of range", ErrBookingInvalidWallTime)
	}
	if policy == "" {
		policy = BookingDSTCompatible
	}
	probe := time.Date(y, m, d, hh, mm, ss, 0, loc)
	// O(1) fast path when offset & abbreviation are constant +/- 4 hours around probe and civil components match.
	pAbbr, pOff := probe.Zone()
	bAbbr, bOff := probe.Add(-4 * time.Hour).Zone()
	aAbbr, aOff := probe.Add(4 * time.Hour).Zone()
	if probe.Year() == y && probe.Month() == m && probe.Day() == d &&
		bOff == pOff && aOff == pOff && bAbbr == pAbbr && aAbbr == pAbbr &&
		probe.Hour() == hh && probe.Minute() == mm && probe.Second() == ss {
		return BookingResolvedWallTime{
			UTC:        probe.UTC(),
			Local:      probe,
			TimeZone:   tzLabel,
			ZoneAbbrev: pAbbr,
			OffsetSecs: pOff,
		}, nil
	}

	nominalUTC := time.Date(y, m, d, hh, mm, ss, 0, time.UTC)
	offsets := make([]int, 0, 6)
	var preTransitionOffset int
	hasPre := false
	for step := -36 * 3600; step <= 36*3600; step += 900 {
		_, off := nominalUTC.Add(time.Duration(step) * time.Second).In(loc).Zone()
		if !slices.Contains(offsets, off) {
			offsets = append(offsets, off)
		}
		if step <= -3*3600 {
			preTransitionOffset = off
			hasPre = true
		}
	}
	if !hasPre && len(offsets) > 0 {
		preTransitionOffset = offsets[0]
	}
	var matches []time.Time
	for _, off := range offsets {
		candLocal := nominalUTC.Add(-time.Duration(off) * time.Second).In(loc)
		_, actualOff := candLocal.Zone()
		if actualOff == off &&
			candLocal.Year() == y && candLocal.Month() == m && candLocal.Day() == d &&
			candLocal.Hour() == hh && candLocal.Minute() == mm && candLocal.Second() == ss {
			dup := false
			for _, ex := range matches {
				if ex.UTC().Equal(candLocal.UTC()) {
					dup = true
					break
				}
			}
			if !dup {
				matches = append(matches, candLocal)
			}
		}
	}
	sort.Slice(matches, func(i, j int) bool { return matches[i].UTC().Before(matches[j].UTC()) })

	switch len(matches) {
	case 1:
		abbr, off := matches[0].Zone()
		return BookingResolvedWallTime{
			UTC: matches[0].UTC(), Local: matches[0], TimeZone: tzLabel, ZoneAbbrev: abbr, OffsetSecs: off,
		}, nil
	case 0:
		if policy == BookingDSTReject {
			return BookingResolvedWallTime{}, ErrBookingDSTGap
		}
		approxUTC := nominalUTC.Add(-time.Duration(preTransitionOffset) * time.Second)
		_, preOff := approxUTC.Add(-2 * time.Hour).In(loc).Zone()
		shiftedLocal := nominalUTC.Add(-time.Duration(preOff) * time.Second).In(loc)
		abbr, off := shiftedLocal.Zone()
		return BookingResolvedWallTime{
			UTC: shiftedLocal.UTC(), Local: shiftedLocal, TimeZone: tzLabel, ZoneAbbrev: abbr, OffsetSecs: off, IsDSTGap: true,
		}, nil
	default:
		if policy == BookingDSTReject {
			return BookingResolvedWallTime{}, ErrBookingDSTFold
		}
		idx := 0
		if policy == BookingDSTSecondFold {
			idx = len(matches) - 1
		}
		chosen := matches[idx]
		abbr, off := chosen.Zone()
		return BookingResolvedWallTime{
			UTC: chosen.UTC(), Local: chosen, TimeZone: tzLabel, ZoneAbbrev: abbr, OffsetSecs: off, IsDSTFold: true, FoldIndex: idx + 1,
		}, nil
	}
}

// ---------------------------------------------------------------------------
// RFC 5545 RRULE, RDATE, EXDATE & Series Overrides
// ---------------------------------------------------------------------------

type BookingWeekdayNum struct {
	Ordinal int          `json:"ordinal,omitempty"`
	Weekday time.Weekday `json:"weekday"`
}

type BookingRRule struct {
	Freq       string              `json:"freq"` // DAILY | WEEKLY | MONTHLY | YEARLY
	Interval   int                 `json:"interval"`
	Count      int                 `json:"count,omitempty"`
	Until      *time.Time          `json:"until,omitempty"`
	ByDay      []BookingWeekdayNum `json:"by_day,omitempty"`
	ByMonthDay []int               `json:"by_month_day,omitempty"`
	ByMonth    []int               `json:"by_month,omitempty"`
	BySetPos   []int               `json:"by_set_pos,omitempty"`
	Wkst       time.Weekday        `json:"wkst"`
}

type BookingOccurrenceOverride struct {
	Cancelled        bool       `json:"cancelled,omitempty"`
	NewStartUTC      *time.Time `json:"new_start_utc,omitempty"`
	NewEndUTC        *time.Time `json:"new_end_utc,omitempty"`
	TitleOverride    string     `json:"title_override,omitempty"`
	VenueIDOverride  string     `json:"venue_id_override,omitempty"`
	CapacityOverride *int       `json:"capacity_override,omitempty"`
}

type BookingRecurrenceSpec struct {
	StartDate  string                               `json:"start_date"`
	StartClock string                               `json:"start_clock,omitempty"`
	Duration   time.Duration                        `json:"duration"`
	AllDay     bool                                 `json:"all_day,omitempty"`
	TimeZone   string                               `json:"timezone"`
	DSTPolicy  BookingDSTPolicy                     `json:"dst_policy,omitempty"`
	RRULE      string                               `json:"rrule,omitempty"`
	RDates     []string                             `json:"rdates,omitempty"`
	ExDates    []string                             `json:"exdates,omitempty"`
	Overrides  map[string]BookingOccurrenceOverride `json:"overrides,omitempty"`
}

type BookingExpandedOccurrence struct {
	OccurrenceKey    string    `json:"occurrence_key"`
	OriginalStartUTC time.Time `json:"original_start_utc"`
	StartUTC         time.Time `json:"start_utc"`
	EndUTC           time.Time `json:"end_utc"`
	LocalStart       time.Time `json:"local_start"`
	LocalEnd         time.Time `json:"local_end"`
	TimeZone         string    `json:"timezone"`
	AllDay           bool      `json:"all_day,omitempty"`
	Rescheduled      bool      `json:"rescheduled,omitempty"`
	TitleOverride    string    `json:"title_override,omitempty"`
	VenueIDOverride  string    `json:"venue_id_override,omitempty"`
	CapacityOverride *int      `json:"capacity_override,omitempty"`
}

var v12WeekdayCodes = map[string]time.Weekday{
	"SU": time.Sunday, "MO": time.Monday, "TU": time.Tuesday, "WE": time.Wednesday,
	"TH": time.Thursday, "FR": time.Friday, "SA": time.Saturday,
}
var v12WeekdayNames = [7]string{"SU", "MO", "TU", "WE", "TH", "FR", "SA"}

func ParseBookingRRULE(raw string) (BookingRRule, error) {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(strings.ToUpper(s), "RRULE:") {
		s = strings.TrimSpace(s[6:])
	}
	if s == "" {
		return BookingRRule{}, fmt.Errorf("%w: empty RRULE", ErrBookingInvalidRRULE)
	}
	out := BookingRRule{Interval: 1, Wkst: time.Monday}
	for _, tok := range strings.Split(s, ";") {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		eq := strings.IndexByte(tok, '=')
		if eq <= 0 {
			return BookingRRule{}, fmt.Errorf("%w: malformed token %q", ErrBookingInvalidRRULE, tok)
		}
		k := strings.ToUpper(strings.TrimSpace(tok[:eq]))
		v := strings.TrimSpace(tok[eq+1:])
		switch k {
		case "FREQ":
			f := strings.ToUpper(v)
			if f != "DAILY" && f != "WEEKLY" && f != "MONTHLY" && f != "YEARLY" {
				return BookingRRule{}, fmt.Errorf("%w: unsupported FREQ %q", ErrBookingInvalidRRULE, v)
			}
			out.Freq = f
		case "INTERVAL":
			n, err := strconv.Atoi(v)
			if err != nil || n <= 0 || n > 1000 {
				return BookingRRule{}, fmt.Errorf("%w: invalid INTERVAL %q", ErrBookingInvalidRRULE, v)
			}
			out.Interval = n
		case "COUNT":
			n, err := strconv.Atoi(v)
			if err != nil || n <= 0 || n > 10000 {
				return BookingRRule{}, fmt.Errorf("%w: invalid COUNT %q", ErrBookingInvalidRRULE, v)
			}
			out.Count = n
		case "UNTIL":
			u, isDate, err := v12ParseICSDateTime(v, time.UTC)
			if err != nil {
				return BookingRRule{}, fmt.Errorf("%w: invalid UNTIL %q", ErrBookingInvalidRRULE, v)
			}
			if isDate {
				endOfDay := time.Date(u.Year(), u.Month(), u.Day(), 23, 59, 59, 0, time.UTC)
				out.Until = &endOfDay
			} else {
				utcU := u.UTC()
				out.Until = &utcU
			}
		case "WKST":
			wd, ok := v12WeekdayCodes[strings.ToUpper(v)]
			if !ok {
				return BookingRRule{}, fmt.Errorf("%w: invalid WKST %q", ErrBookingInvalidRRULE, v)
			}
			out.Wkst = wd
		case "BYDAY":
			for _, item := range strings.Split(v, ",") {
				u := strings.ToUpper(strings.TrimSpace(item))
				if len(u) < 2 {
					return BookingRRule{}, ErrBookingInvalidRRULE
				}
				wd, ok := v12WeekdayCodes[u[len(u)-2:]]
				if !ok {
					return BookingRRule{}, ErrBookingInvalidRRULE
				}
				ord := 0
				if len(u) > 2 {
					n, err := strconv.Atoi(u[:len(u)-2])
					if err != nil || n == 0 || n < -53 || n > 53 {
						return BookingRRule{}, ErrBookingInvalidRRULE
					}
					ord = n
				}
				out.ByDay = append(out.ByDay, BookingWeekdayNum{Ordinal: ord, Weekday: wd})
			}
		case "BYMONTHDAY":
			for _, item := range strings.Split(v, ",") {
				n, err := strconv.Atoi(strings.TrimSpace(item))
				if err != nil || n == 0 || n < -31 || n > 31 {
					return BookingRRule{}, ErrBookingInvalidRRULE
				}
				out.ByMonthDay = append(out.ByMonthDay, n)
			}
		case "BYMONTH":
			for _, item := range strings.Split(v, ",") {
				n, err := strconv.Atoi(strings.TrimSpace(item))
				if err != nil || n < 1 || n > 12 {
					return BookingRRule{}, ErrBookingInvalidRRULE
				}
				out.ByMonth = append(out.ByMonth, n)
			}
		case "BYSETPOS":
			for _, item := range strings.Split(v, ",") {
				n, err := strconv.Atoi(strings.TrimSpace(item))
				if err != nil || n == 0 || n < -366 || n > 366 {
					return BookingRRule{}, ErrBookingInvalidRRULE
				}
				out.BySetPos = append(out.BySetPos, n)
			}
		}
	}
	if out.Freq == "" {
		return BookingRRule{}, fmt.Errorf("%w: missing FREQ", ErrBookingInvalidRRULE)
	}
	if out.Count > 0 && out.Until != nil {
		return BookingRRule{}, fmt.Errorf("%w: COUNT and UNTIL are mutually exclusive", ErrBookingInvalidRRULE)
	}
	return out, nil
}

func FormatBookingRRULE(r BookingRRule) string {
	var parts []string
	parts = append(parts, "FREQ="+r.Freq)
	if r.Interval > 1 {
		parts = append(parts, "INTERVAL="+strconv.Itoa(r.Interval))
	}
	if len(r.ByMonth) > 0 {
		ms := make([]string, len(r.ByMonth))
		for i, v := range r.ByMonth {
			ms[i] = strconv.Itoa(v)
		}
		parts = append(parts, "BYMONTH="+strings.Join(ms, ","))
	}
	if len(r.ByMonthDay) > 0 {
		mds := make([]string, len(r.ByMonthDay))
		for i, v := range r.ByMonthDay {
			mds[i] = strconv.Itoa(v)
		}
		parts = append(parts, "BYMONTHDAY="+strings.Join(mds, ","))
	}
	if len(r.ByDay) > 0 {
		ds := make([]string, len(r.ByDay))
		for i, d := range r.ByDay {
			code := v12WeekdayNames[d.Weekday]
			if d.Ordinal != 0 {
				ds[i] = strconv.Itoa(d.Ordinal) + code
			} else {
				ds[i] = code
			}
		}
		parts = append(parts, "BYDAY="+strings.Join(ds, ","))
	}
	if len(r.BySetPos) > 0 {
		sp := make([]string, len(r.BySetPos))
		for i, v := range r.BySetPos {
			sp[i] = strconv.Itoa(v)
		}
		parts = append(parts, "BYSETPOS="+strings.Join(sp, ","))
	}
	if r.Count > 0 {
		parts = append(parts, "COUNT="+strconv.Itoa(r.Count))
	} else if r.Until != nil && !r.Until.IsZero() {
		parts = append(parts, "UNTIL="+r.Until.UTC().Format("20060102T150405Z"))
	}
	if r.Wkst != time.Monday {
		parts = append(parts, "WKST="+v12WeekdayNames[r.Wkst])
	}
	return strings.Join(parts, ";")
}

func v12OrdinalWord(n int) string {
	if n == -1 {
		return "last"
	}
	if n < 0 {
		return fmt.Sprintf("%dth-to-last", -n)
	}
	rem100 := n % 100
	if rem100 >= 11 && rem100 <= 13 {
		return fmt.Sprintf("%dth", n)
	}
	switch n % 10 {
	case 1:
		return fmt.Sprintf("%dst", n)
	case 2:
		return fmt.Sprintf("%dnd", n)
	case 3:
		return fmt.Sprintf("%drd", n)
	default:
		return fmt.Sprintf("%dth", n)
	}
}

// DescribeBookingRRULE formats an RFC 5545 RRULE + EXDATEs into a clear human summary.
func DescribeBookingRRULE(rruleStr string, exDates []string) string {
	if strings.TrimSpace(rruleStr) == "" {
		return "Single event (non-recurring)"
	}
	r, err := ParseBookingRRULE(rruleStr)
	if err != nil {
		return strings.TrimSpace(rruleStr)
	}
	var b strings.Builder
	b.WriteString("Every ")
	switch r.Freq {
	case "DAILY":
		if r.Interval > 1 {
			fmt.Fprintf(&b, "%d days", r.Interval)
		} else {
			b.WriteString("day")
		}
	case "WEEKLY":
		if r.Interval > 1 {
			fmt.Fprintf(&b, "%d weeks", r.Interval)
		} else if len(r.ByDay) == 0 {
			b.WriteString("week")
		}
		if len(r.ByDay) > 0 {
			if r.Interval > 1 {
				b.WriteString(" on ")
			}
			names := make([]string, len(r.ByDay))
			for i, d := range r.ByDay {
				names[i] = d.Weekday.String()
			}
			b.WriteString(strings.Join(names, ", "))
		}
	case "MONTHLY":
		if r.Interval > 1 {
			fmt.Fprintf(&b, "%d months on ", r.Interval)
		}
		if len(r.ByDay) > 0 {
			parts := make([]string, len(r.ByDay))
			for i, d := range r.ByDay {
				ord := d.Ordinal
				if ord == 0 && len(r.BySetPos) > 0 {
					ord = r.BySetPos[0]
				}
				if ord != 0 {
					parts[i] = v12OrdinalWord(ord) + " " + d.Weekday.String()
				} else {
					parts[i] = d.Weekday.String()
				}
			}
			b.WriteString(strings.Join(parts, ", "))
		} else if len(r.ByMonthDay) > 0 {
			parts := make([]string, len(r.ByMonthDay))
			for i, md := range r.ByMonthDay {
				parts[i] = "the " + v12OrdinalWord(md)
			}
			b.WriteString("month on " + strings.Join(parts, ", "))
		} else if r.Interval == 1 {
			b.WriteString("month")
		}
	case "YEARLY":
		if r.Interval > 1 {
			fmt.Fprintf(&b, "%d years", r.Interval)
		} else {
			b.WriteString("year")
		}
	}
	if r.Until != nil && !r.Until.IsZero() {
		b.WriteString(" until " + r.Until.UTC().Format("Jan 2006"))
	} else if r.Count > 0 {
		fmt.Fprintf(&b, " (%d occurrences)", r.Count)
	}
	if len(exDates) > 0 {
		var exList []string
		for _, ex := range exDates {
			if t, _, pErr := v12ParseICSDateTime(ex, time.UTC); pErr == nil {
				exList = append(exList, t.Format("Jan 2"))
			} else if strings.TrimSpace(ex) != "" {
				exList = append(exList, strings.TrimSpace(ex))
			}
		}
		if len(exList) > 0 {
			b.WriteString(", except " + strings.Join(exList, ", "))
		}
	}
	return b.String()
}

type v12LocalYMD struct {
	Y int
	M time.Month
	D int
}

func v12DaysInMonth(year int, month time.Month) int {
	return time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

func v12ApplyBySetPos(cands []v12LocalYMD, setPos []int) []v12LocalYMD {
	if len(setPos) == 0 || len(cands) == 0 {
		return cands
	}
	var picked []v12LocalYMD
	for _, sp := range setPos {
		idx := sp - 1
		if sp < 0 {
			idx = len(cands) + sp
		}
		if idx >= 0 && idx < len(cands) && !slices.Contains(picked, cands[idx]) {
			picked = append(picked, cands[idx])
		}
	}
	sort.Slice(picked, func(i, j int) bool {
		if picked[i].Y != picked[j].Y {
			return picked[i].Y < picked[j].Y
		}
		if picked[i].M != picked[j].M {
			return picked[i].M < picked[j].M
		}
		return picked[i].D < picked[j].D
	})
	return picked
}

func v12CandidateDatesInMonth(year int, month time.Month, rule BookingRRule, startDay int) []v12LocalYMD {
	dim := v12DaysInMonth(year, month)
	var out []v12LocalYMD
	switch {
	case len(rule.ByMonthDay) > 0 && len(rule.ByDay) == 0:
		for _, md := range rule.ByMonthDay {
			day := md
			if md < 0 {
				day = dim + 1 + md
			}
			if day >= 1 && day <= dim {
				out = append(out, v12LocalYMD{Y: year, M: month, D: day})
			}
		}
	case len(rule.ByDay) > 0:
		for _, bd := range rule.ByDay {
			var mDays []int
			for d := 1; d <= dim; d++ {
				if time.Date(year, month, d, 0, 0, 0, 0, time.UTC).Weekday() == bd.Weekday {
					mDays = append(mDays, d)
				}
			}
			if len(mDays) == 0 {
				continue
			}
			if bd.Ordinal > 0 && bd.Ordinal <= len(mDays) {
				out = append(out, v12LocalYMD{Y: year, M: month, D: mDays[bd.Ordinal-1]})
			} else if bd.Ordinal < 0 {
				idx := len(mDays) + bd.Ordinal
				if idx >= 0 && idx < len(mDays) {
					out = append(out, v12LocalYMD{Y: year, M: month, D: mDays[idx]})
				}
			} else if bd.Ordinal == 0 {
				for _, d := range mDays {
					out = append(out, v12LocalYMD{Y: year, M: month, D: d})
				}
			}
		}
		if len(rule.ByMonthDay) > 0 {
			allowedMD := make(map[int]bool, len(rule.ByMonthDay))
			for _, md := range rule.ByMonthDay {
				day := md
				if md < 0 {
					day = dim + 1 + md
				}
				allowedMD[day] = true
			}
			filtered := out[:0]
			for _, c := range out {
				if allowedMD[c.D] {
					filtered = append(filtered, c)
				}
			}
			out = filtered
		}
	default:
		if startDay >= 1 && startDay <= dim {
			out = append(out, v12LocalYMD{Y: year, M: month, D: startDay})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].M != out[j].M {
			return out[i].M < out[j].M
		}
		return out[i].D < out[j].D
	})
	dedup := make([]v12LocalYMD, 0, len(out))
	for _, c := range out {
		if len(dedup) == 0 || dedup[len(dedup)-1] != c {
			dedup = append(dedup, c)
		}
	}
	return v12ApplyBySetPos(dedup, rule.BySetPos)
}

// ExpandBookingRecurrenceWindow evaluates a BookingRecurrenceSpec over [windowStartUTC, windowEndUTC] with zero DB row bloat.
func ExpandBookingRecurrenceWindow(spec BookingRecurrenceSpec, windowStartUTC, windowEndUTC time.Time, maxOccurrences int) ([]BookingExpandedOccurrence, error) {
	loc, err := LoadBookingLocation(spec.TimeZone)
	if err != nil {
		return nil, err
	}
	sy, sm, sd, err := v12ParseYMD(spec.StartDate)
	if err != nil {
		return nil, err
	}
	sh, smin, ssec := 0, 0, 0
	if !spec.AllDay && strings.TrimSpace(spec.StartClock) != "" {
		sh, smin, ssec, err = v12ParseHMS(spec.StartClock)
		if err != nil {
			return nil, err
		}
	}
	dur := spec.Duration
	if spec.AllDay && dur <= 0 {
		dur = 24 * time.Hour
	} else if dur <= 0 {
		dur = time.Hour
	}
	policy := spec.DSTPolicy
	if policy == "" {
		policy = BookingDSTCompatible
	}
	if maxOccurrences <= 0 || maxOccurrences > 5000 {
		maxOccurrences = 1000
	}
	firstRes, err := v12ResolveLocalComponents(sy, sm, sd, sh, smin, ssec, loc, spec.TimeZone, policy)
	if err != nil {
		return nil, err
	}

	exUTC := make(map[int64]bool, len(spec.ExDates))
	exDate := make(map[string]bool, len(spec.ExDates))
	for _, rawEx := range spec.ExDates {
		tr := strings.TrimSpace(rawEx)
		if len(tr) == 10 && strings.Count(tr, "-") == 2 {
			exDate[tr] = true
			continue
		}
		if t, isDate, pErr := v12ParseICSDateTime(tr, loc); pErr == nil {
			if isDate {
				exDate[t.In(loc).Format("2006-01-02")] = true
			} else {
				exUTC[t.UTC().Unix()] = true
			}
		}
	}

	type rawOcc struct {
		res     BookingResolvedWallTime
		dateKey string
		isRDate bool
	}
	var generated []rawOcc
	seen := make(map[int64]bool)

	if strings.TrimSpace(spec.RRULE) == "" {
		generated = append(generated, rawOcc{res: firstRes, dateKey: fmt.Sprintf("%04d-%02d-%02d", sy, int(sm), sd)})
		seen[firstRes.UTC.Unix()] = true
	} else {
		rule, err := ParseBookingRRULE(spec.RRULE)
		if err != nil {
			return nil, err
		}
		hardStop := windowEndUTC.UTC().Add(366 * 24 * time.Hour)
		if rule.Until != nil && !rule.Until.IsZero() && rule.Until.Before(hardStop) {
			hardStop = *rule.Until
		}
		emitted := 0
		stopIter := false
		emitYMD := func(y int, m time.Month, d int) error {
			res, rErr := v12ResolveLocalComponents(y, m, d, sh, smin, ssec, loc, spec.TimeZone, policy)
			if rErr != nil {
				if errors.Is(rErr, ErrBookingDSTGap) || errors.Is(rErr, ErrBookingDSTFold) {
					return rErr
				}
				return nil
			}
			if res.UTC.Before(firstRes.UTC) {
				return nil
			}
			if (rule.Until != nil && res.UTC.After(*rule.Until)) || res.UTC.After(hardStop) {
				stopIter = true
				return nil
			}
			emitted++
			if rule.Count > 0 && emitted > rule.Count {
				stopIter = true
				return nil
			}
			dateStr := fmt.Sprintf("%04d-%02d-%02d", y, int(m), d)
			keyRFC := res.UTC.Format(time.RFC3339)
			hasOv := false
			if spec.Overrides != nil {
				_, hasOv = spec.Overrides[keyRFC]
				if !hasOv {
					_, hasOv = spec.Overrides[dateStr]
				}
			}
			occEnd := res.UTC.Add(dur)
			if hasOv || (!occEnd.Before(windowStartUTC) && !res.UTC.After(windowEndUTC)) {
				if !seen[res.UTC.Unix()] {
					seen[res.UTC.Unix()] = true
					generated = append(generated, rawOcc{res: res, dateKey: dateStr})
				}
			}
			if rule.Count > 0 && emitted >= rule.Count {
				stopIter = true
			}
			return nil
		}
		byMonthOK := func(m time.Month) bool {
			return len(rule.ByMonth) == 0 || slices.Contains(rule.ByMonth, int(m))
		}
		const maxPeriods = 10000
		switch rule.Freq {
		case "DAILY":
			base := time.Date(sy, sm, sd, 0, 0, 0, 0, time.UTC)
			for step := 0; step < maxPeriods && !stopIter; step++ {
				cur := base.AddDate(0, 0, step*rule.Interval)
				if !byMonthOK(cur.Month()) {
					continue
				}
				if len(rule.ByMonthDay) > 0 {
					dim := v12DaysInMonth(cur.Year(), cur.Month())
					okMD := false
					for _, md := range rule.ByMonthDay {
						want := md
						if md < 0 {
							want = dim + 1 + md
						}
						if cur.Day() == want {
							okMD = true
							break
						}
					}
					if !okMD {
						continue
					}
				}
				if len(rule.ByDay) > 0 {
					okWD := false
					for _, bd := range rule.ByDay {
						if bd.Weekday == cur.Weekday() {
							okWD = true
							break
						}
					}
					if !okWD {
						continue
					}
				}
				if err := emitYMD(cur.Year(), cur.Month(), cur.Day()); err != nil {
					return nil, err
				}
			}
		case "WEEKLY":
			targetDays := rule.ByDay
			if len(targetDays) == 0 {
				targetDays = []BookingWeekdayNum{{Weekday: time.Date(sy, sm, sd, 0, 0, 0, 0, time.UTC).Weekday()}}
			}
			startUTC := time.Date(sy, sm, sd, 0, 0, 0, 0, time.UTC)
			offWkst := (int(startUTC.Weekday()) - int(rule.Wkst) + 7) % 7
			wkZero := startUTC.AddDate(0, 0, -offWkst)
			for wk := 0; wk < maxPeriods && !stopIter; wk++ {
				wkBase := wkZero.AddDate(0, 0, wk*7*rule.Interval)
				var wkCands []v12LocalYMD
				for dOff := 0; dOff < 7; dOff++ {
					cand := wkBase.AddDate(0, 0, dOff)
					if !byMonthOK(cand.Month()) {
						continue
					}
					for _, td := range targetDays {
						if td.Weekday == cand.Weekday() {
							wkCands = append(wkCands, v12LocalYMD{Y: cand.Year(), M: cand.Month(), D: cand.Day()})
							break
						}
					}
				}
				for _, c := range v12ApplyBySetPos(wkCands, rule.BySetPos) {
					if stopIter {
						break
					}
					if err := emitYMD(c.Y, c.M, c.D); err != nil {
						return nil, err
					}
				}
			}
		case "MONTHLY":
			for mStep := 0; mStep < maxPeriods && !stopIter; mStep++ {
				tot := (sy*12 + (int(sm) - 1)) + mStep*rule.Interval
				curY, curM := tot/12, time.Month((tot%12)+1)
				if !byMonthOK(curM) {
					continue
				}
				for _, c := range v12CandidateDatesInMonth(curY, curM, rule, sd) {
					if stopIter {
						break
					}
					if err := emitYMD(c.Y, c.M, c.D); err != nil {
						return nil, err
					}
				}
			}
		case "YEARLY":
			months := rule.ByMonth
			if len(months) == 0 {
				months = []int{int(sm)}
			}
			for yStep := 0; yStep < 1000 && !stopIter; yStep++ {
				curY := sy + yStep*rule.Interval
				var yCands []v12LocalYMD
				for _, mInt := range months {
					sub := rule
					sub.BySetPos = nil
					yCands = append(yCands, v12CandidateDatesInMonth(curY, time.Month(mInt), sub, sd)...)
				}
				for _, c := range v12ApplyBySetPos(yCands, rule.BySetPos) {
					if stopIter {
						break
					}
					if err := emitYMD(c.Y, c.M, c.D); err != nil {
						return nil, err
					}
				}
			}
		}
	}

	for _, rawRD := range spec.RDates {
		t, isDate, pErr := v12ParseICSDateTime(rawRD, loc)
		if pErr != nil {
			continue
		}
		var res BookingResolvedWallTime
		if isDate {
			lt := t.In(loc)
			r, rErr := v12ResolveLocalComponents(lt.Year(), lt.Month(), lt.Day(), sh, smin, ssec, loc, spec.TimeZone, policy)
			if rErr != nil {
				continue
			}
			res = r
		} else {
			lt := t.In(loc)
			abbr, off := lt.Zone()
			res = BookingResolvedWallTime{UTC: lt.UTC(), Local: lt, TimeZone: spec.TimeZone, ZoneAbbrev: abbr, OffsetSecs: off}
		}
		if !seen[res.UTC.Unix()] {
			seen[res.UTC.Unix()] = true
			generated = append(generated, rawOcc{res: res, dateKey: res.Local.Format("2006-01-02"), isRDate: true})
		}
	}

	out := make([]BookingExpandedOccurrence, 0, len(generated))
	for _, inst := range generated {
		origUTC := inst.res.UTC
		if !inst.isRDate && (exUTC[origUTC.Unix()] || exDate[inst.dateKey]) {
			continue
		}
		occKey := origUTC.Format(time.RFC3339)
		var ov BookingOccurrenceOverride
		hasOv := false
		if spec.Overrides != nil {
			if found, ok := spec.Overrides[occKey]; ok {
				ov, hasOv = found, true
			} else if found, ok := spec.Overrides[inst.dateKey]; ok {
				ov, hasOv = found, true
			}
		}
		if hasOv && ov.Cancelled {
			continue
		}
		effStart := origUTC
		effEnd := origUTC.Add(dur)
		resched := false
		if hasOv && ov.NewStartUTC != nil && !ov.NewStartUTC.IsZero() {
			effStart = ov.NewStartUTC.UTC()
			if ov.NewEndUTC != nil && !ov.NewEndUTC.IsZero() && ov.NewEndUTC.After(effStart) {
				effEnd = ov.NewEndUTC.UTC()
			} else {
				effEnd = effStart.Add(dur)
			}
			resched = !effStart.Equal(origUTC)
		}
		if effEnd.Before(windowStartUTC) || effEnd.Equal(windowStartUTC) || effStart.After(windowEndUTC) {
			continue
		}
		out = append(out, BookingExpandedOccurrence{
			OccurrenceKey:    occKey,
			OriginalStartUTC: origUTC,
			StartUTC:         effStart,
			EndUTC:           effEnd,
			LocalStart:       effStart.In(loc),
			LocalEnd:         effEnd.In(loc),
			TimeZone:         spec.TimeZone,
			AllDay:           spec.AllDay,
			Rescheduled:      resched,
			TitleOverride:    ov.TitleOverride,
			VenueIDOverride:  ov.VenueIDOverride,
			CapacityOverride: ov.CapacityOverride,
		})
		if len(out) >= maxOccurrences {
			break
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartUTC.Before(out[j].StartUTC) })
	return out, nil
}

// SplitBookingSeriesAt splits a recurring series cleanly at splitFromUTC ("this and following occurrences").
func SplitBookingSeriesAt(orig BookingRecurrenceSpec, splitFromUTC time.Time, newStartClock string, newDuration time.Duration) (BookingRecurrenceSpec, BookingRecurrenceSpec, error) {
	loc, err := LoadBookingLocation(orig.TimeZone)
	if err != nil {
		return BookingRecurrenceSpec{}, BookingRecurrenceSpec{}, err
	}
	rule, err := ParseBookingRRULE(orig.RRULE)
	if err != nil {
		return BookingRecurrenceSpec{}, BookingRecurrenceSpec{}, err
	}
	untilUTC := splitFromUTC.UTC().Add(-time.Second)
	beforeRule := rule
	beforeRule.Count = 0
	beforeRule.Until = &untilUTC
	before := orig
	before.RRULE = FormatBookingRRULE(beforeRule)
	if len(orig.Overrides) > 0 {
		before.Overrides = make(map[string]BookingOccurrenceOverride)
		for k, v := range orig.Overrides {
			if t, _, pErr := v12ParseICSDateTime(k, loc); pErr == nil && !t.UTC().Before(splitFromUTC.UTC()) {
				continue
			}
			before.Overrides[k] = v
		}
	}

	splitLocal := splitFromUTC.UTC().In(loc)
	after := orig
	after.StartDate = splitLocal.Format("2006-01-02")
	if strings.TrimSpace(newStartClock) != "" {
		after.StartClock = strings.TrimSpace(newStartClock)
	} else if !after.AllDay {
		after.StartClock = splitLocal.Format("15:04")
	}
	if newDuration > 0 {
		after.Duration = newDuration
	}
	if rule.Count > 0 {
		wStart := time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC)
		if beforeOccs, bErr := ExpandBookingRecurrenceWindow(before, wStart, splitFromUTC.UTC(), rule.Count+16); bErr == nil {
			remCount := rule.Count - len(beforeOccs)
			if remCount < 1 {
				remCount = 1
			}
			afterRule := rule
			afterRule.Count = remCount
			after.RRULE = FormatBookingRRULE(afterRule)
		}
	}
	if len(orig.Overrides) > 0 {
		after.Overrides = make(map[string]BookingOccurrenceOverride)
		for k, v := range orig.Overrides {
			if t, _, pErr := v12ParseICSDateTime(k, loc); pErr == nil && !t.UTC().Before(splitFromUTC.UTC()) {
				after.Overrides[k] = v
			}
		}
	}
	return before, after, nil
}

// ---------------------------------------------------------------------------
// RFC 5545 iCalendar (.ics) Serializer, Parser, ETag & CalDAV XML Bridge
// ---------------------------------------------------------------------------

type BookingICSEvent struct {
	UID            string    `json:"uid"`
	Sequence       int       `json:"sequence"`
	StartUTC       time.Time `json:"start_utc"`
	EndUTC         time.Time `json:"end_utc"`
	AllDay         bool      `json:"all_day,omitempty"`
	TimeZone       string    `json:"timezone,omitempty"`
	Summary        string    `json:"summary"`
	Description    string    `json:"description,omitempty"`
	Location       string    `json:"location,omitempty"`
	URL            string    `json:"url,omitempty"`
	Status         string    `json:"status,omitempty"` // CONFIRMED | TENTATIVE | CANCELLED
	OrganizerName  string    `json:"organizer_name,omitempty"`
	OrganizerEmail string    `json:"organizer_email,omitempty"`
	AttendeeEmail  string    `json:"attendee_email,omitempty"`
	AttendeeName   string    `json:"attendee_name,omitempty"`
	PartStat       string    `json:"part_stat,omitempty"`
	RRULE          string    `json:"rrule,omitempty"`
	ExDates        []string  `json:"exdates,omitempty"`
	AlarmMinutes   int       `json:"alarm_minutes,omitempty"`
}

type BookingTimeInterval struct {
	StartUTC time.Time `json:"start_utc"`
	EndUTC   time.Time `json:"end_utc"`
	Label    string    `json:"label,omitempty"`
}

type BookingICSCalendar struct {
	Method   string                `json:"method,omitempty"` // PUBLISH | REQUEST | CANCEL | REPLY
	CalName  string                `json:"cal_name,omitempty"`
	TimeZone string                `json:"timezone,omitempty"`
	Events   []BookingICSEvent     `json:"events,omitempty"`
	FreeBusy []BookingTimeInterval `json:"free_busy,omitempty"`
}

func v12EscapeICS(s string) string {
	r := strings.NewReplacer(`\`, `\\`, "\r\n", `\n`, "\n", `\n`, "\r", "", ";", `\;`, ",", `\,`)
	return r.Replace(s)
}

func v12UnescapeICS(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			switch s[i] {
			case 'n', 'N':
				b.WriteByte('\n')
			case '\\', ';', ',':
				b.WriteByte(s[i])
			default:
				b.WriteByte('\\')
				b.WriteByte(s[i])
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func v12WriteFoldedICS(buf *bytes.Buffer, line string) {
	if len(line) <= 75 {
		buf.WriteString(line)
		buf.WriteString("\r\n")
		return
	}
	limit := 75
	cur := 0
	first := true
	for i := 0; i < len(line); {
		_, size := utf8.DecodeRuneInString(line[i:])
		if cur+size > limit && cur > 0 {
			buf.WriteString("\r\n ")
			if first {
				first = false
				limit = 74
			}
			cur = 0
		}
		buf.WriteString(line[i : i+size])
		cur += size
		i += size
	}
	buf.WriteString("\r\n")
}

// SerializeBookingICS renders a standards-compliant RFC 5545 VCALENDAR stream with 75-octet UTF-8 safe folding.
func SerializeBookingICS(cal BookingICSCalendar) []byte {
	var buf bytes.Buffer
	v12WriteFoldedICS(&buf, "BEGIN:VCALENDAR")
	v12WriteFoldedICS(&buf, "VERSION:2.0")
	v12WriteFoldedICS(&buf, "PRODID:-//RawGo//Booking & Events OS//EN")
	v12WriteFoldedICS(&buf, "CALSCALE:GREGORIAN")
	method := strings.ToUpper(strings.TrimSpace(cal.Method))
	if method == "" {
		method = "PUBLISH"
	}
	v12WriteFoldedICS(&buf, "METHOD:"+method)
	if cal.CalName != "" {
		v12WriteFoldedICS(&buf, "X-WR-CALNAME:"+v12EscapeICS(cal.CalName))
	}
	if cal.TimeZone != "" {
		v12WriteFoldedICS(&buf, "X-WR-TIMEZONE:"+v12EscapeICS(cal.TimeZone))
	}
	var latest time.Time
	for _, ev := range cal.Events {
		if ev.StartUTC.After(latest) {
			latest = ev.StartUTC
		}
		if ev.EndUTC.After(latest) {
			latest = ev.EndUTC
		}
	}
	for _, fb := range cal.FreeBusy {
		if fb.EndUTC.After(latest) {
			latest = fb.EndUTC
		}
	}
	if latest.IsZero() {
		latest = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	stamp := latest.UTC().Format("20060102T150405Z")
	for _, ev := range cal.Events {
		v12WriteFoldedICS(&buf, "BEGIN:VEVENT")
		uid := strings.TrimSpace(ev.UID)
		if uid == "" {
			uid = newRandomID("ics") + "@rawgo.local"
		}
		v12WriteFoldedICS(&buf, "UID:"+uid)
		v12WriteFoldedICS(&buf, "DTSTAMP:"+stamp)
		v12WriteFoldedICS(&buf, "SEQUENCE:"+strconv.Itoa(max(ev.Sequence, 0)))
		if ev.AllDay {
			v12WriteFoldedICS(&buf, "DTSTART;VALUE=DATE:"+ev.StartUTC.UTC().Format("20060102"))
			end := ev.EndUTC.UTC()
			if !end.After(ev.StartUTC.UTC()) {
				end = ev.StartUTC.UTC().Add(24 * time.Hour)
			}
			v12WriteFoldedICS(&buf, "DTEND;VALUE=DATE:"+end.Format("20060102"))
		} else {
			v12WriteFoldedICS(&buf, "DTSTART:"+ev.StartUTC.UTC().Format("20060102T150405Z"))
			v12WriteFoldedICS(&buf, "DTEND:"+ev.EndUTC.UTC().Format("20060102T150405Z"))
		}
		if ev.Summary != "" {
			v12WriteFoldedICS(&buf, "SUMMARY:"+v12EscapeICS(ev.Summary))
		}
		if ev.Description != "" {
			v12WriteFoldedICS(&buf, "DESCRIPTION:"+v12EscapeICS(ev.Description))
		}
		if ev.Location != "" {
			v12WriteFoldedICS(&buf, "LOCATION:"+v12EscapeICS(ev.Location))
		}
		if ev.URL != "" {
			v12WriteFoldedICS(&buf, "URL:"+ev.URL)
		}
		st := strings.ToUpper(strings.TrimSpace(ev.Status))
		if st == "" {
			st = "CONFIRMED"
		}
		v12WriteFoldedICS(&buf, "STATUS:"+st)
		if ev.OrganizerEmail != "" {
			if ev.OrganizerName != "" {
				v12WriteFoldedICS(&buf, fmt.Sprintf("ORGANIZER;CN=%s:mailto:%s", v12EscapeICS(ev.OrganizerName), ev.OrganizerEmail))
			} else {
				v12WriteFoldedICS(&buf, "ORGANIZER:mailto:"+ev.OrganizerEmail)
			}
		}
		if ev.AttendeeEmail != "" {
			ps := ev.PartStat
			if ps == "" {
				ps = "ACCEPTED"
			}
			v12WriteFoldedICS(&buf, fmt.Sprintf("ATTENDEE;CN=%s;PARTSTAT=%s;RSVP=TRUE:mailto:%s", v12EscapeICS(ev.AttendeeName), ps, ev.AttendeeEmail))
		}
		if ev.RRULE != "" {
			v12WriteFoldedICS(&buf, "RRULE:"+strings.TrimPrefix(strings.TrimSpace(ev.RRULE), "RRULE:"))
		}
		for _, ex := range ev.ExDates {
			if strings.TrimSpace(ex) != "" {
				v12WriteFoldedICS(&buf, "EXDATE:"+strings.TrimSpace(ex))
			}
		}
		if ev.AlarmMinutes > 0 {
			v12WriteFoldedICS(&buf, "BEGIN:VALARM")
			v12WriteFoldedICS(&buf, "ACTION:DISPLAY")
			v12WriteFoldedICS(&buf, fmt.Sprintf("TRIGGER:-PT%dM", ev.AlarmMinutes))
			v12WriteFoldedICS(&buf, "DESCRIPTION:"+v12EscapeICS("Reminder: "+ev.Summary))
			v12WriteFoldedICS(&buf, "END:VALARM")
		}
		v12WriteFoldedICS(&buf, "END:VEVENT")
	}
	if len(cal.FreeBusy) > 0 {
		v12WriteFoldedICS(&buf, "BEGIN:VFREEBUSY")
		v12WriteFoldedICS(&buf, "UID:freebusy-"+stamp+"@rawgo.local")
		v12WriteFoldedICS(&buf, "DTSTAMP:"+stamp)
		for _, w := range cal.FreeBusy {
			if w.EndUTC.After(w.StartUTC) {
				v12WriteFoldedICS(&buf, fmt.Sprintf("FREEBUSY;FBTYPE=BUSY:%s/%s",
					w.StartUTC.UTC().Format("20060102T150405Z"),
					w.EndUTC.UTC().Format("20060102T150405Z")))
			}
		}
		v12WriteFoldedICS(&buf, "END:VFREEBUSY")
	}
	v12WriteFoldedICS(&buf, "END:VCALENDAR")
	return buf.Bytes()
}

func v12ParseICSDateTime(val string, fallbackLoc *time.Location) (time.Time, bool, error) {
	s := strings.TrimSpace(val)
	if fallbackLoc == nil {
		fallbackLoc = time.UTC
	}
	if len(s) == 8 && !strings.Contains(s, "T") {
		t, err := time.ParseInLocation("20060102", s, fallbackLoc)
		return t, true, err
	}
	if len(s) == 10 && strings.Count(s, "-") == 2 {
		t, err := time.ParseInLocation("2006-01-02", s, fallbackLoc)
		return t, true, err
	}
	if strings.HasSuffix(s, "Z") {
		if t, err := time.Parse("20060102T150405Z", s); err == nil {
			return t.UTC(), false, nil
		}
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC(), false, nil
	}
	t, err := time.ParseInLocation("20060102T150405", s, fallbackLoc)
	return t, false, err
}

// ParseBookingICS parses an RFC 5545 VCALENDAR stream (unfolding continuation lines, VEVENT, VFREEBUSY).
func ParseBookingICS(raw []byte) (BookingICSCalendar, error) {
	normalized := strings.ReplaceAll(string(raw), "\r\n", "\n")
	rawLines := strings.Split(normalized, "\n")
	var lines []string
	for _, rl := range rawLines {
		if len(rl) > 0 && (rl[0] == ' ' || rl[0] == '\t') && len(lines) > 0 {
			lines[len(lines)-1] += rl[1:]
			continue
		}
		if strings.TrimSpace(rl) != "" {
			lines = append(lines, rl)
		}
	}
	var cal BookingICSCalendar
	inCal, inEvent, inAlarm, inFB := false, false, false, false
	var curEv BookingICSEvent
	for _, line := range lines {
		colon := strings.IndexByte(line, ':')
		if colon <= 0 {
			continue
		}
		left, val := line[:colon], line[colon+1:]
		uLeft := strings.ToUpper(strings.TrimSpace(left))
		if uLeft == "BEGIN" {
			switch strings.ToUpper(strings.TrimSpace(val)) {
			case "VCALENDAR":
				inCal = true
			case "VEVENT":
				inEvent, curEv = true, BookingICSEvent{}
			case "VALARM":
				inAlarm = true
			case "VFREEBUSY":
				inFB = true
			}
			continue
		}
		if uLeft == "END" {
			switch strings.ToUpper(strings.TrimSpace(val)) {
			case "VALARM":
				inAlarm = false
			case "VEVENT":
				if inEvent {
					cal.Events = append(cal.Events, curEv)
					inEvent = false
				}
			case "VFREEBUSY":
				inFB = false
			}
			continue
		}
		if !inCal || inAlarm {
			continue
		}
		parts := strings.Split(left, ";")
		prop := strings.ToUpper(strings.TrimSpace(parts[0]))
		tzLoc := time.UTC
		for _, p := range parts[1:] {
			if strings.HasPrefix(strings.ToUpper(p), "TZID=") {
				if l, lErr := LoadBookingLocation(p[5:]); lErr == nil {
					tzLoc = l
				}
			}
		}
		if inEvent {
			switch prop {
			case "UID":
				curEv.UID = strings.TrimSpace(val)
			case "SEQUENCE":
				curEv.Sequence, _ = strconv.Atoi(strings.TrimSpace(val))
			case "DTSTART":
				if t, isDate, err := v12ParseICSDateTime(val, tzLoc); err == nil {
					curEv.StartUTC = t.UTC()
					curEv.AllDay = isDate
				}
			case "DTEND":
				if t, _, err := v12ParseICSDateTime(val, tzLoc); err == nil {
					curEv.EndUTC = t.UTC()
				}
			case "SUMMARY":
				curEv.Summary = v12UnescapeICS(val)
			case "DESCRIPTION":
				curEv.Description = v12UnescapeICS(val)
			case "LOCATION":
				curEv.Location = v12UnescapeICS(val)
			case "STATUS":
				curEv.Status = strings.ToUpper(strings.TrimSpace(val))
			case "RRULE":
				curEv.RRULE = strings.TrimSpace(val)
			case "EXDATE":
				curEv.ExDates = append(curEv.ExDates, strings.Split(val, ",")...)
			case "ATTENDEE":
				if idx := strings.Index(strings.ToLower(val), "mailto:"); idx >= 0 {
					curEv.AttendeeEmail = strings.TrimSpace(val[idx+7:])
				}
				for _, p := range parts[1:] {
					if strings.HasPrefix(strings.ToUpper(p), "PARTSTAT=") {
						curEv.PartStat = strings.ToUpper(strings.TrimSpace(p[9:]))
					}
				}
			}
		} else if inFB && prop == "FREEBUSY" {
			for _, seg := range strings.Split(val, ",") {
				slash := strings.IndexByte(seg, '/')
				if slash > 0 {
					sT, _, e1 := v12ParseICSDateTime(seg[:slash], time.UTC)
					eT, _, e2 := v12ParseICSDateTime(seg[slash+1:], time.UTC)
					if e1 == nil && e2 == nil && eT.After(sT) {
						cal.FreeBusy = append(cal.FreeBusy, BookingTimeInterval{StartUTC: sT.UTC(), EndUTC: eT.UTC()})
					}
				}
			}
		} else {
			switch prop {
			case "METHOD":
				cal.Method = strings.ToUpper(strings.TrimSpace(val))
			case "X-WR-CALNAME":
				cal.CalName = v12UnescapeICS(val)
			case "X-WR-TIMEZONE":
				cal.TimeZone = v12UnescapeICS(val)
			}
		}
	}
	if !inCal {
		return BookingICSCalendar{}, ErrBookingInvalidICS
	}
	return cal, nil
}

// ComputeBookingStrongETag computes a strong SHA-256 HTTP ETag for .ics feeds and CalDAV resources.
func ComputeBookingStrongETag(body []byte) string {
	sum := sha256.Sum256(body)
	return `"` + hex.EncodeToString(sum[:16]) + `"`
}

// RenderBookingCalDAVMultistatusXML renders a standards-compliant RFC 4791 CalDAV XML response.
func RenderBookingCalDAVMultistatusXML(href, displayName, etag, icsBody string) []byte {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="utf-8"?>` + "\n")
	b.WriteString(`<d:multistatus xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav">` + "\n")
	b.WriteString(`  <d:response>` + "\n")
	fmt.Fprintf(&b, "    <d:href>%s</d:href>\n", htmlEscape(href))
	b.WriteString(`    <d:propstat><d:prop>` + "\n")
	if displayName != "" {
		fmt.Fprintf(&b, "      <d:displayname>%s</d:displayname>\n", htmlEscape(displayName))
		b.WriteString("      <d:resourcetype><d:collection/><c:calendar/></d:resourcetype>\n")
	}
	if etag != "" {
		fmt.Fprintf(&b, "      <d:getetag>%s</d:getetag>\n", htmlEscape(etag))
	}
	if icsBody != "" {
		fmt.Fprintf(&b, "      <c:calendar-data>%s</c:calendar-data>\n", htmlEscape(icsBody))
	}
	b.WriteString("    </d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat>\n")
	b.WriteString("  </d:response>\n</d:multistatus>\n")
	return []byte(b.String())
}

// ---------------------------------------------------------------------------
// Clean-Room ISO/IEC 18004 QR Code SVG/PNG Encoder & HMAC Token Codec
// ---------------------------------------------------------------------------

type v12QRSpec struct {
	version      int
	totalDataCW  int
	ecCWPerBlock int
	g1Blocks     int
	g1DataCW     int
	g2Blocks     int
	g2DataCW     int
	alignCenters []int
}

var v12QRSpecsM = []v12QRSpec{
	{1, 16, 10, 1, 16, 0, 0, nil},
	{2, 28, 16, 1, 28, 0, 0, []int{6, 18}},
	{3, 44, 26, 1, 44, 0, 0, []int{6, 22}},
	{4, 64, 18, 2, 32, 0, 0, []int{6, 26}},
	{5, 86, 24, 2, 43, 0, 0, []int{6, 30}},
	{6, 108, 16, 4, 27, 0, 0, []int{6, 34}},
	{7, 124, 18, 4, 31, 0, 0, []int{6, 22, 38}},
	{8, 154, 22, 2, 38, 2, 39, []int{6, 24, 42}},
	{9, 182, 22, 3, 36, 2, 37, []int{6, 26, 46}},
	{10, 216, 26, 4, 43, 1, 44, []int{6, 28, 50}},
}

var v12QRSpecsL = []v12QRSpec{
	{1, 19, 7, 1, 19, 0, 0, nil},
	{2, 34, 10, 1, 34, 0, 0, []int{6, 18}},
	{3, 55, 15, 1, 55, 0, 0, []int{6, 22}},
	{4, 80, 20, 1, 80, 0, 0, []int{6, 26}},
	{5, 108, 26, 1, 108, 0, 0, []int{6, 30}},
	{6, 136, 18, 2, 68, 0, 0, []int{6, 34}},
	{7, 156, 20, 2, 78, 0, 0, []int{6, 22, 38}},
	{8, 194, 24, 2, 97, 0, 0, []int{6, 24, 42}},
	{9, 232, 30, 2, 116, 0, 0, []int{6, 26, 46}},
	{10, 274, 18, 2, 68, 2, 69, []int{6, 28, 50}},
}

func v12BuildGF256() (exp [512]byte, log [256]byte) {
	x := 1
	for i := 0; i < 255; i++ {
		exp[i] = byte(x)
		log[x] = byte(i)
		x <<= 1
		if x&0x100 != 0 {
			x ^= 0x11D
		}
	}
	for i := 255; i < 512; i++ {
		exp[i] = exp[i-255]
	}
	return exp, log
}

func v12RSRemainder(data []byte, degree int, exp *[512]byte, log *[256]byte) []byte {
	gen := []byte{1}
	for i := 0; i < degree; i++ {
		next := make([]byte, len(gen)+1)
		f := exp[i]
		for j, c := range gen {
			next[j] ^= c
			if c != 0 && f != 0 {
				next[j+1] ^= exp[int(log[c])+int(log[f])]
			}
		}
		gen = next
	}
	rem := make([]byte, degree)
	for _, b := range data {
		factor := b ^ rem[0]
		copy(rem, rem[1:])
		rem[degree-1] = 0
		if factor != 0 {
			for j := 0; j < degree; j++ {
				g := gen[j+1]
				if g != 0 {
					rem[j] ^= exp[int(log[g])+int(log[factor])]
				}
			}
		}
	}
	return rem
}

func v12EncodeQRModules(payload string) ([][]bool, int, error) {
	raw := []byte(payload)
	specs := v12QRSpecsM
	ecBits := 0b00 // M
	var chosen *v12QRSpec
	findSpec := func(table []v12QRSpec) *v12QRSpec {
		for i := range table {
			charBits := 8
			if table[i].version >= 10 {
				charBits = 16
			}
			if 4+charBits+len(raw)*8 <= table[i].totalDataCW*8 {
				return &table[i]
			}
		}
		return nil
	}
	chosen = findSpec(specs)
	if chosen == nil {
		chosen = findSpec(v12QRSpecsL)
		ecBits = 0b01 // L
	}
	if chosen == nil {
		return nil, 0, errors.New("admin/booking: QR payload exceeds ISO/IEC 18004 Version 10 capacity")
	}

	totalBits := chosen.totalDataCW * 8
	bits := make([]uint8, 0, totalBits)
	appendBits := func(val, n int) {
		for i := n - 1; i >= 0; i-- {
			bits = append(bits, uint8((val>>i)&1))
		}
	}
	appendBits(0b0100, 4)
	if chosen.version >= 10 {
		appendBits(len(raw), 16)
	} else {
		appendBits(len(raw), 8)
	}
	for _, b := range raw {
		appendBits(int(b), 8)
	}
	for i := 0; i < 4 && len(bits) < totalBits; i++ {
		bits = append(bits, 0)
	}
	for len(bits)%8 != 0 {
		bits = append(bits, 0)
	}
	dataCW := make([]byte, 0, chosen.totalDataCW)
	for i := 0; i < len(bits); i += 8 {
		var cw byte
		for j := 0; j < 8; j++ {
			cw = (cw << 1) | bits[i+j]
		}
		dataCW = append(dataCW, cw)
	}
	padBytes := [2]byte{0xEC, 0x11}
	for p := 0; len(dataCW) < chosen.totalDataCW; p++ {
		dataCW = append(dataCW, padBytes[p%2])
	}

	exp, log := v12BuildGF256()
	totalBlocks := chosen.g1Blocks + chosen.g2Blocks
	dataBlocks := make([][]byte, 0, totalBlocks)
	ecBlocks := make([][]byte, 0, totalBlocks)
	offset := 0
	for i := 0; i < chosen.g1Blocks; i++ {
		blk := dataCW[offset : offset+chosen.g1DataCW]
		offset += chosen.g1DataCW
		dataBlocks = append(dataBlocks, blk)
		ecBlocks = append(ecBlocks, v12RSRemainder(blk, chosen.ecCWPerBlock, &exp, &log))
	}
	for i := 0; i < chosen.g2Blocks; i++ {
		blk := dataCW[offset : offset+chosen.g2DataCW]
		offset += chosen.g2DataCW
		dataBlocks = append(dataBlocks, blk)
		ecBlocks = append(ecBlocks, v12RSRemainder(blk, chosen.ecCWPerBlock, &exp, &log))
	}
	maxDataLen := max(chosen.g1DataCW, chosen.g2DataCW)
	var interleaved []byte
	for col := 0; col < maxDataLen; col++ {
		for b := 0; b < totalBlocks; b++ {
			if col < len(dataBlocks[b]) {
				interleaved = append(interleaved, dataBlocks[b][col])
			}
		}
	}
	for col := 0; col < chosen.ecCWPerBlock; col++ {
		for b := 0; b < totalBlocks; b++ {
			interleaved = append(interleaved, ecBlocks[b][col])
		}
	}
	var finalBits []bool
	for _, cw := range interleaved {
		for i := 7; i >= 0; i-- {
			finalBits = append(finalBits, ((cw>>i)&1) == 1)
		}
	}
	if chosen.version >= 2 && chosen.version <= 6 {
		for i := 0; i < 7; i++ {
			finalBits = append(finalBits, false)
		}
	}

	size := 17 + 4*chosen.version
	isFunc := make([][]bool, size)
	baseMod := make([][]bool, size)
	for r := 0; r < size; r++ {
		isFunc[r] = make([]bool, size)
		baseMod[r] = make([]bool, size)
	}
	setFn := func(r, c int, dark bool) {
		if r >= 0 && r < size && c >= 0 && c < size {
			isFunc[r][c] = true
			baseMod[r][c] = dark
		}
	}
	drawFinder := func(topR, leftC int) {
		for dr := -1; dr <= 7; dr++ {
			for dc := -1; dc <= 7; dc++ {
				dark := false
				if dr >= 0 && dr <= 6 && dc >= 0 && dc <= 6 {
					if dr == 0 || dr == 6 || dc == 0 || dc == 6 || (dr >= 2 && dr <= 4 && dc >= 2 && dc <= 4) {
						dark = true
					}
				}
				setFn(topR+dr, leftC+dc, dark)
			}
		}
	}
	drawFinder(0, 0)
	drawFinder(0, size-7)
	drawFinder(size-7, 0)
	for i := 8; i < size-8; i++ {
		setFn(6, i, i%2 == 0)
		setFn(i, 6, i%2 == 0)
	}
	for _, ar := range chosen.alignCenters {
		for _, ac := range chosen.alignCenters {
			if (ar == 6 && ac == 6) || (ar == 6 && ac == size-7) || (ar == size-7 && ac == 6) {
				continue
			}
			for dr := -2; dr <= 2; dr++ {
				for dc := -2; dc <= 2; dc++ {
					m := max(absInt(dr), absInt(dc))
					setFn(ar+dr, ac+dc, m != 1)
				}
			}
		}
	}
	setFn(size-8, 8, true)
	for i := 0; i <= 8; i++ {
		if i != 6 {
			isFunc[8][i] = true
			isFunc[i][8] = true
		}
	}
	for i := 0; i < 8; i++ {
		isFunc[8][size-1-i] = true
		if i < 7 {
			isFunc[size-1-i][8] = true
		}
	}
	if chosen.version >= 7 {
		rem := chosen.version
		for i := 0; i < 12; i++ {
			rem = (rem << 1) ^ ((rem >> 11) * 0x1F25)
		}
		vBits := (chosen.version << 12) | rem
		for i := 0; i < 18; i++ {
			bit := ((vBits >> i) & 1) == 1
			a, b := size-11+(i%3), i/3
			setFn(b, a, bit)
			setFn(a, b, bit)
		}
	}

	bitIdx := 0
	upward := true
	for right := size - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for vert := 0; vert < size; vert++ {
			r := vert
			if upward {
				r = size - 1 - vert
			}
			for j := 0; j < 2; j++ {
				c := right - j
				if !isFunc[r][c] {
					dark := false
					if bitIdx < len(finalBits) {
						dark = finalBits[bitIdx]
						bitIdx++
					}
					baseMod[r][c] = dark
				}
			}
		}
		upward = !upward
	}

	writeFmt := func(grid [][]bool, mask int) {
		data := (ecBits << 3) | (mask & 0x7)
		rem := data
		for i := 0; i < 10; i++ {
			rem = (rem << 1) ^ ((rem >> 9) * 0x537)
		}
		f := ((data << 10) | rem) ^ 0x5412
		bit := func(i int) bool { return ((f >> i) & 1) == 1 }
		for i := 0; i <= 5; i++ {
			grid[8][i] = bit(i)
		}
		grid[8][7] = bit(6)
		grid[8][8] = bit(7)
		grid[7][8] = bit(8)
		for i := 9; i < 15; i++ {
			grid[14-i][8] = bit(i)
		}
		for i := 0; i < 8; i++ {
			grid[8][size-1-i] = bit(i)
		}
		for i := 8; i < 15; i++ {
			grid[size-15+i][8] = bit(i)
		}
		grid[size-8][8] = true
	}

	maskFn := func(mask, r, c int) bool {
		switch mask {
		case 0:
			return (r+c)%2 == 0
		case 1:
			return r%2 == 0
		case 2:
			return c%3 == 0
		case 3:
			return (r+c)%3 == 0
		case 4:
			return (r/2+c/3)%2 == 0
		case 5:
			return ((r*c)%2 + (r*c)%3) == 0
		case 6:
			return (((r*c)%2 + (r*c)%3) % 2) == 0
		default:
			return (((r+c)%2 + (r*c)%3) % 2) == 0
		}
	}

	out := make([][]bool, size)
	for r := 0; r < size; r++ {
		out[r] = make([]bool, size)
		for c := 0; c < size; c++ {
			val := baseMod[r][c]
			if !isFunc[r][c] && maskFn(0, r, c) {
				val = !val
			}
			out[r][c] = val
		}
	}
	writeFmt(out, 0)
	return out, size, nil
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// RenderBookingQRCodeSVG renders a strict-CSP (zero inline style=) SVG QR code for tickets and check-in passes.
func RenderBookingQRCodeSVG(payload string, ariaLabel string) (string, error) {
	mods, size, err := v12EncodeQRModules(payload)
	if err != nil {
		return "", err
	}
	const quiet = 4
	dim := size + 2*quiet
	if strings.TrimSpace(ariaLabel) == "" {
		ariaLabel = "Ticket Verification QR Code"
	}
	var pathBuf strings.Builder
	for r := 0; r < size; r++ {
		c := 0
		for c < size {
			if !mods[r][c] {
				c++
				continue
			}
			run := 1
			for c+run < size && mods[r][c+run] {
				run++
			}
			fmt.Fprintf(&pathBuf, "M%d %dh%dv1h-%dz", c+quiet, r+quiet, run, run)
			c += run
		}
	}
	var svg strings.Builder
	fmt.Fprintf(&svg, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" width="220" height="220" role="img" aria-label="%s" class="rg-qr-svg">`,
		dim, dim, htmlEscape(ariaLabel))
	fmt.Fprintf(&svg, `<title>%s</title>`, htmlEscape(ariaLabel))
	fmt.Fprintf(&svg, `<rect width="%d" height="%d" fill="#ffffff"/>`, dim, dim)
	fmt.Fprintf(&svg, `<path d="%s" fill="#0f172a"/>`, pathBuf.String())
	svg.WriteString(`</svg>`)
	return svg.String(), nil
}

// RenderBookingQRCodePNG renders a crisp monochrome PNG QR code suitable for embedding in PDF 1.7 tickets.
func RenderBookingQRCodePNG(payload string, scale int) ([]byte, error) {
	mods, size, err := v12EncodeQRModules(payload)
	if err != nil {
		return nil, err
	}
	if scale <= 0 || scale > 16 {
		scale = 6
	}
	const quiet = 4
	dim := (size + 2*quiet) * scale
	img := image.NewGray(image.Rect(0, 0, dim, dim))
	for y := 0; y < dim; y++ {
		for x := 0; x < dim; x++ {
			img.SetGray(x, y, color.Gray{Y: 255})
		}
	}
	for r := 0; r < size; r++ {
		for c := 0; c < size; c++ {
			if !mods[r][c] {
				continue
			}
			y0, x0 := (r+quiet)*scale, (c+quiet)*scale
			for dy := 0; dy < scale; dy++ {
				for dx := 0; dx < scale; dx++ {
					img.SetGray(x0+dx, y0+dy, color.Gray{Y: 15})
				}
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// BookingSignedTokenClaims represents a signed, revocable ticket, magic-link portal, provider, or .ics feed token.
type BookingSignedTokenClaims struct {
	Kind      string `json:"k"` // ticket | portal | provider | feed | waitlist
	SubjectID string `json:"s"`
	EventID   string `json:"e,omitempty"`
	TenantID  string `json:"t,omitempty"`
	Nonce     string `json:"n,omitempty"`
	ExpiresAt int64  `json:"exp"`
}

func (p *Panel) v12SigningKey() []byte {
	if len(p.cfg.CSRFSecret) > 0 {
		return p.cfg.CSRFSecret
	}
	p.cms.mu.RLock()
	k := p.cms.V9SigningKey
	p.cms.mu.RUnlock()
	if k != "" {
		return []byte(k)
	}
	return []byte("rawgo-admin-v12-default-hmac-key")
}

// SignBookingToken signs a compact URL-safe HMAC-SHA256 token for QR tickets, magic portals, and .ics feeds.
func (p *Panel) SignBookingToken(claims BookingSignedTokenClaims) (string, error) {
	if claims.ExpiresAt <= 0 {
		claims.ExpiresAt = time.Now().UTC().Add(90 * 24 * time.Hour).Unix()
	}
	raw, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	b64 := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, p.v12SigningKey())
	_, _ = mac.Write([]byte("rawgo.v12.token." + b64))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return b64 + "." + sig, nil
}

// VerifyBookingToken verifies a token signed via SignBookingToken against expectedKind and current time.
func (p *Panel) VerifyBookingToken(token string, expectedKind string, now time.Time) (BookingSignedTokenClaims, error) {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 2 {
		return BookingSignedTokenClaims{}, ErrBookingInvalidToken
	}
	gotSig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return BookingSignedTokenClaims{}, ErrBookingInvalidToken
	}
	mac := hmac.New(sha256.New, p.v12SigningKey())
	_, _ = mac.Write([]byte("rawgo.v12.token." + parts[0]))
	if !hmac.Equal(gotSig, mac.Sum(nil)) {
		return BookingSignedTokenClaims{}, ErrBookingInvalidToken
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return BookingSignedTokenClaims{}, ErrBookingInvalidToken
	}
	var claims BookingSignedTokenClaims
	if err := json.Unmarshal(raw, &claims); err != nil {
		return BookingSignedTokenClaims{}, ErrBookingInvalidToken
	}
	if expectedKind != "" && claims.Kind != expectedKind {
		return BookingSignedTokenClaims{}, ErrBookingInvalidToken
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if claims.ExpiresAt > 0 && now.UTC().Unix() > claims.ExpiresAt {
		return BookingSignedTokenClaims{}, ErrBookingInvalidToken
	}
	return claims, nil
}

// SanitizeBookingCSVCell prevents spreadsheet formula injection (=, +, -, @, TAB, CR) per OWASP guidance.
func SanitizeBookingCSVCell(val string) string {
	if val == "" {
		return ""
	}
	switch val[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + val
	default:
		return val
	}
}

type bookingPortalCSRFClaims struct {
	TokenHash string `json:"th"`
	ExpiresAt int64  `json:"exp"`
}

// IssueBookingPortalCSRFToken mints a signed, time-bounded CSRF token cryptographically bound to portalToken.
func (p *Panel) IssueBookingPortalCSRFToken(portalToken string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(portalToken)))
	claims := bookingPortalCSRFClaims{
		TokenHash: hex.EncodeToString(sum[:16]),
		ExpiresAt: time.Now().UTC().Add(4 * time.Hour).Unix(),
	}
	raw, _ := json.Marshal(claims)
	b64 := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, p.v12SigningKey())
	_, _ = mac.Write([]byte("rawgo.v12.portal_csrf." + b64))
	return b64 + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// VerifyBookingPortalCSRFToken verifies that csrfToken is validly signed, unexpired, and bound to portalToken.
func (p *Panel) VerifyBookingPortalCSRFToken(portalToken, csrfToken string, now time.Time) bool {
	parts := strings.Split(strings.TrimSpace(csrfToken), ".")
	if len(parts) != 2 || strings.TrimSpace(portalToken) == "" {
		return false
	}
	gotSig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, p.v12SigningKey())
	_, _ = mac.Write([]byte("rawgo.v12.portal_csrf." + parts[0]))
	if !hmac.Equal(gotSig, mac.Sum(nil)) {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return false
	}
	var claims bookingPortalCSRFClaims
	if err := json.Unmarshal(raw, &claims); err != nil {
		return false
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if claims.ExpiresAt < now.UTC().Unix() {
		return false
	}
	sum := sha256.Sum256([]byte(strings.TrimSpace(portalToken)))
	wantHash := hex.EncodeToString(sum[:16])
	return hmac.Equal([]byte(claims.TokenHash), []byte(wantHash))
}

func pdfEscapeStringLiteral(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r < 32 || r > 126 {
			b.WriteByte('?')
			continue
		}
		switch r {
		case '\\', '(', ')':
			b.WriteByte('\\')
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// RenderMinimalBookingInvoicePDF builds a standalone ISO 32000-1 PDF 1.7 invoice/receipt document
// using only the Go standard library when no external BookingEcosystemBridge is attached.
func RenderMinimalBookingInvoicePDF(title, ref, customerName, customerEmail, itemLabel string, totalMinor, paidMinor, refundedMinor int64, currency, status string) []byte {
	cur := strings.ToUpper(strings.TrimSpace(currency))
	if cur == "" {
		cur = "USD"
	}
	lines := []string{
		"Reference: " + ref + "   |   Status: " + strings.ToUpper(status),
		"Customer: " + customerName + " <" + customerEmail + ">",
		"Item: " + itemLabel,
		fmt.Sprintf("Total: %d %s   |   Paid: %d %s   |   Refunded: %d %s", totalMinor, cur, paidMinor, cur, refundedMinor, cur),
		"Issued by RawGo Booking & Events OS",
	}
	var stream strings.Builder
	fmt.Fprintf(&stream, "BT\n/F1 16 Tf\n50 780 Td\n(%s) Tj\n/F1 11 Tf\n", pdfEscapeStringLiteral(title))
	for _, ln := range lines {
		fmt.Fprintf(&stream, "0 -22 Td\n(%s) Tj\n", pdfEscapeStringLiteral(ln))
	}
	stream.WriteString("ET")
	contentBytes := stream.String()

	var pdfBuf bytes.Buffer
	pdfBuf.WriteString("%PDF-1.7\n")
	offsets := make([]int, 6)
	writeObj := func(num int, body string) {
		offsets[num] = pdfBuf.Len()
		fmt.Fprintf(&pdfBuf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	writeObj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	writeObj(2, "<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	writeObj(3, "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>")
	writeObj(4, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	writeObj(5, fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(contentBytes), contentBytes))

	xrefPos := pdfBuf.Len()
	pdfBuf.WriteString("xref\n0 6\n0000000000 65535 f \n")
	for i := 1; i <= 5; i++ {
		fmt.Fprintf(&pdfBuf, "%010d 00000 n \n", offsets[i])
	}
	fmt.Fprintf(&pdfBuf, "trailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", xrefPos)
	return pdfBuf.Bytes()
}
