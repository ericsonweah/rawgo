// Package booking provides RawGo's zero-third-party-dependency Booking, Appointments,
// Calendars & Events OS engine.
//
// Importing package booking starts zero goroutines, timers, or network listeners and
// mutates zero global state. Embedded IANA timezone fallback data is linked via
// standard-library time/tzdata so authoritative timezone and DST resolution works
// deterministically even in minimal container environments.
package booking

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	_ "time/tzdata"
)

// Version identifies the standalone release version of primitives/booking.
const Version = "v0.1.0"

var (
	// ErrAmbiguousTimezone is returned when a timezone is empty or "Local".
	ErrAmbiguousTimezone = errors.New("booking: authoritative IANA timezone required (\"Local\" is forbidden)")
	// ErrInvalidTimezone is returned when an IANA timezone name cannot be loaded.
	ErrInvalidTimezone = errors.New("booking: unknown IANA timezone")
	// ErrInvalidWallTime is returned when a date or HH:MM wall-clock string is malformed.
	ErrInvalidWallTime = errors.New("booking: invalid local date or wall-clock time")
	// ErrDSTNonexistentGap is returned under DSTReject when a wall-clock time falls in a spring-forward gap.
	ErrDSTNonexistentGap = errors.New("booking: local wall-clock time falls inside a nonexistent DST spring-forward gap")
	// ErrDSTAmbiguousFold is returned under DSTReject when a wall-clock time falls in a repeated fall-back fold.
	ErrDSTAmbiguousFold = errors.New("booking: local wall-clock time is ambiguous across a DST fall-back fold")
	// ErrInvalidRRULE is returned when an RFC 5545 RRULE string is malformed or unsupported.
	ErrInvalidRRULE = errors.New("booking: invalid RFC 5545 RRULE")
)

// DSTDisambiguation controls how nonexistent (spring-forward gap) and repeated (fall-back fold)
// local wall-clock times are resolved into canonical UTC instants.
type DSTDisambiguation string

const (
	// DSTCompatible matches RFC 5545 and ECMAScript Temporal "compatible":
	// shifts forward across spring-forward gaps and selects the first (earlier) occurrence in fall-back folds.
	DSTCompatible DSTDisambiguation = "compatible"
	// DSTReject fails closed on both nonexistent gaps and ambiguous folds.
	DSTReject DSTDisambiguation = "reject"
	// DSTShiftForward shifts nonexistent gap times forward by the transition delta (and picks earlier on folds).
	DSTShiftForward DSTDisambiguation = "shift_forward"
	// DSTFirstFold explicitly selects the earlier (first) instant during a fall-back fold.
	DSTFirstFold DSTDisambiguation = "first_fold"
	// DSTSecondFold explicitly selects the later (second) instant during a fall-back fold.
	DSTSecondFold DSTDisambiguation = "second_fold"
)

// ResolvedWallTime pairs a resolved local time and its canonical UTC instant with DST transition diagnostics.
type ResolvedWallTime struct {
	UTC        time.Time `json:"utc"`
	Local      time.Time `json:"local"`
	TimeZone   string    `json:"timezone"`
	ZoneAbbrev string    `json:"zone_abbrev"`
	OffsetSecs int       `json:"offset_secs"`
	IsDSTGap   bool      `json:"is_dst_gap,omitempty"`
	IsDSTFold  bool      `json:"is_dst_fold,omitempty"`
	FoldIndex  int       `json:"fold_index,omitempty"` // 1 or 2 when IsDSTFold is true
}

var strictLocationCache sync.Map // map[string]*time.Location

// LoadStrictLocation loads an authoritative IANA timezone and rejects empty or "Local" specifications.
func LoadStrictLocation(tzName string) (*time.Location, error) {
	tz := strings.TrimSpace(tzName)
	if tz == "" || strings.EqualFold(tz, "local") {
		return nil, ErrAmbiguousTimezone
	}
	if strings.EqualFold(tz, "utc") || tz == "Z" || tz == "Etc/UTC" {
		return time.UTC, nil
	}
	if cached, ok := strictLocationCache.Load(tz); ok {
		return cached.(*time.Location), nil
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return nil, fmt.Errorf("%w: %q (%v)", ErrInvalidTimezone, tz, err)
	}
	strictLocationCache.Store(tz, loc)
	return loc, nil
}

// ConvertInstantToZone converts any instant into canonical UTC and the target authoritative IANA zone.
func ConvertInstantToZone(instant time.Time, tzName string) (time.Time, error) {
	loc, err := LoadStrictLocation(tzName)
	if err != nil {
		return time.Time{}, err
	}
	return instant.UTC().In(loc), nil
}

func parseDateYMD(dateStr string) (int, time.Month, int, error) {
	s := strings.TrimSpace(dateStr)
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("%w: date %q", ErrInvalidWallTime, dateStr)
	}
	return t.Year(), t.Month(), t.Day(), nil
}

func parseClockHMS(clockStr string) (int, int, int, error) {
	s := strings.TrimSpace(clockStr)
	parts := strings.Split(s, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, 0, 0, fmt.Errorf("%w: clock %q", ErrInvalidWallTime, clockStr)
	}
	hh, err1 := strconv.Atoi(parts[0])
	mm, err2 := strconv.Atoi(parts[1])
	ss := 0
	var err3 error
	if len(parts) == 3 {
		ss, err3 = strconv.Atoi(parts[2])
	}
	if err1 != nil || err2 != nil || err3 != nil || hh < 0 || hh > 23 || mm < 0 || mm > 59 || ss < 0 || ss > 59 {
		return 0, 0, 0, fmt.Errorf("%w: clock %q", ErrInvalidWallTime, clockStr)
	}
	return hh, mm, ss, nil
}

// ResolveLocalWallTime deterministically resolves a local YYYY-MM-DD date and HH:MM[:SS] wall clock
// inside an authoritative IANA timezone, detecting and resolving DST spring-forward gaps and fall-back folds.
func ResolveLocalWallTime(dateStr, clockStr, tzName string, policy DSTDisambiguation) (ResolvedWallTime, error) {
	loc, err := LoadStrictLocation(tzName)
	if err != nil {
		return ResolvedWallTime{}, err
	}
	y, m, d, err := parseDateYMD(dateStr)
	if err != nil {
		return ResolvedWallTime{}, err
	}
	hh, mm, ss, err := parseClockHMS(clockStr)
	if err != nil {
		return ResolvedWallTime{}, err
	}
	return ResolveLocalComponents(y, m, d, hh, mm, ss, loc, tzName, policy)
}

// ResolveLocalComponents resolves civil components in loc with exact DST gap and fold detection.
func ResolveLocalComponents(y int, m time.Month, d, hh, mm, ss int, loc *time.Location, tzName string, policy DSTDisambiguation) (ResolvedWallTime, error) {
	if loc == nil {
		return ResolvedWallTime{}, ErrAmbiguousTimezone
	}
	utcCheck := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	if utcCheck.Year() != y || utcCheck.Month() != m || utcCheck.Day() != d ||
		hh < 0 || hh > 23 || mm < 0 || mm > 59 || ss < 0 || ss > 59 {
		return ResolvedWallTime{}, fmt.Errorf("%w: %04d-%02d-%02d %02d:%02d:%02d", ErrInvalidWallTime, y, int(m), d, hh, mm, ss)
	}
	if policy == "" {
		policy = DSTCompatible
	}
	canonicalTZ := strings.TrimSpace(tzName)
	if canonicalTZ == "" {
		canonicalTZ = loc.String()
	}

	// Fast path: when zone offset is constant across [-4h, +4h] around candidate and civil fields match,
	// no DST gap or fold can exist near this instant (O(1), zero allocations).
	fastCand := time.Date(y, m, d, hh, mm, ss, 0, loc)
	if fastCand.Year() == y && fastCand.Month() == m && fastCand.Day() == d &&
		fastCand.Hour() == hh && fastCand.Minute() == mm && fastCand.Second() == ss {
		abbr, offCand := fastCand.Zone()
		_, offBefore := fastCand.Add(-4 * time.Hour).Zone()
		_, offAfter := fastCand.Add(4 * time.Hour).Zone()
		if offBefore == offCand && offAfter == offCand {
			return ResolvedWallTime{
				UTC:        fastCand.UTC(),
				Local:      fastCand,
				TimeZone:   canonicalTZ,
				ZoneAbbrev: abbr,
				OffsetSecs: offCand,
			}, nil
		}
	}

	wantCivilUTC := time.Date(y, m, d, hh, mm, ss, 0, time.UTC).Unix()

	// Probe offsets across [-36h, +36h] around wantCivilUTC in 30-minute steps to capture every zone offset
	// active before, during, and after any DST transition (including 30m and 2h transitions).
	var seenOffsets []int
	var preTransitionOffset int
	hasPre := false
	for deltaMin := -36 * 60; deltaMin <= 36*60; deltaMin += 30 {
		probe := time.Unix(wantCivilUTC+int64(deltaMin*60), 0).In(loc)
		_, off := probe.Zone()
		if !slices.Contains(seenOffsets, off) {
			seenOffsets = append(seenOffsets, off)
		}
		if deltaMin <= -180 {
			preTransitionOffset = off
			hasPre = true
		}
	}
	if !hasPre && len(seenOffsets) > 0 {
		preTransitionOffset = seenOffsets[0]
	}

	var exactMatches []time.Time
	for _, off := range seenOffsets {
		cand := time.Unix(wantCivilUTC-int64(off), 0).In(loc)
		_, actualOff := cand.Zone()
		if actualOff == off &&
			cand.Year() == y && cand.Month() == m && cand.Day() == d &&
			cand.Hour() == hh && cand.Minute() == mm && cand.Second() == ss {
			dup := false
			for _, ex := range exactMatches {
				if ex.Equal(cand) {
					dup = true
					break
				}
			}
			if !dup {
				exactMatches = append(exactMatches, cand)
			}
		}
	}
	sort.Slice(exactMatches, func(i, j int) bool {
		return exactMatches[i].Before(exactMatches[j])
	})

	switch len(exactMatches) {
	case 1:
		chosen := exactMatches[0]
		abbr, off := chosen.Zone()
		return ResolvedWallTime{
			UTC:        chosen.UTC(),
			Local:      chosen,
			TimeZone:   canonicalTZ,
			ZoneAbbrev: abbr,
			OffsetSecs: off,
		}, nil

	case 0:
		// Spring-forward nonexistent gap!
		if policy == DSTReject {
			return ResolvedWallTime{}, fmt.Errorf("%w: %04d-%02d-%02d %02d:%02d:%02d in %s",
				ErrDSTNonexistentGap, y, int(m), d, hh, mm, ss, canonicalTZ)
		}
		// Refine pre-transition offset immediately prior to the gap:
		// walk backward from wantCivilUTC-preTransitionOffset to find the offset active right before the jump.
		approxUTC := wantCivilUTC - int64(preTransitionOffset)
		beforeProbe := time.Unix(approxUTC-7200, 0).In(loc)
		_, preOff := beforeProbe.Zone()
		shifted := time.Unix(wantCivilUTC-int64(preOff), 0).In(loc)
		abbr, off := shifted.Zone()
		return ResolvedWallTime{
			UTC:        shifted.UTC(),
			Local:      shifted,
			TimeZone:   canonicalTZ,
			ZoneAbbrev: abbr,
			OffsetSecs: off,
			IsDSTGap:   true,
		}, nil

	default:
		// Fall-back repeated fold (len >= 2)!
		if policy == DSTReject {
			return ResolvedWallTime{}, fmt.Errorf("%w: %04d-%02d-%02d %02d:%02d:%02d in %s",
				ErrDSTAmbiguousFold, y, int(m), d, hh, mm, ss, canonicalTZ)
		}
		idx := 0
		if policy == DSTSecondFold {
			idx = len(exactMatches) - 1
		}
		chosen := exactMatches[idx]
		abbr, off := chosen.Zone()
		return ResolvedWallTime{
			UTC:        chosen.UTC(),
			Local:      chosen,
			TimeZone:   canonicalTZ,
			ZoneAbbrev: abbr,
			OffsetSecs: off,
			IsDSTFold:  true,
			FoldIndex:  idx + 1,
		}, nil
	}
}

// ============================================================================
// RFC 5545 Recurrence Engine (RRULE, RDATE, EXDATE & Series Overrides)
// ============================================================================

// RecurrenceFreq enumerates supported RFC 5545 FREQ values.
type RecurrenceFreq string

const (
	FreqDaily   RecurrenceFreq = "DAILY"
	FreqWeekly  RecurrenceFreq = "WEEKLY"
	FreqMonthly RecurrenceFreq = "MONTHLY"
	FreqYearly  RecurrenceFreq = "YEARLY"
)

// WeekdayNum models an RFC 5545 BYDAY token with optional signed ordinal (e.g., 2TU, -1FR, MO).
type WeekdayNum struct {
	Ordinal int          `json:"ordinal,omitempty"` // e.g., 2 for 2nd, -1 for last, 0 for every
	Weekday time.Weekday `json:"weekday"`
}

// RRule represents a parsed RFC 5545 recurrence rule.
type RRule struct {
	Freq       RecurrenceFreq `json:"freq"`
	Interval   int            `json:"interval"`
	Count      int            `json:"count,omitempty"`
	Until      *time.Time     `json:"until,omitempty"`
	UntilDate  bool           `json:"until_date,omitempty"`
	ByDay      []WeekdayNum   `json:"by_day,omitempty"`
	ByMonthDay []int          `json:"by_month_day,omitempty"`
	ByMonth    []int          `json:"by_month,omitempty"`
	BySetPos   []int          `json:"by_set_pos,omitempty"`
	Wkst       time.Weekday   `json:"wkst"`
}

// OccurrenceOverride models a single-instance edit or cancellation on a recurring series
// without duplicating rows in the database.
type OccurrenceOverride struct {
	OriginalStartKey string     `json:"original_start_key"` // Canonical UTC RFC3339 or YYYY-MM-DD key of original instance
	Cancelled        bool       `json:"cancelled,omitempty"`
	NewStartUTC      *time.Time `json:"new_start_utc,omitempty"`
	NewEndUTC        *time.Time `json:"new_end_utc,omitempty"`
	TitleOverride    string     `json:"title_override,omitempty"`
	VenueIDOverride  string     `json:"venue_id_override,omitempty"`
	CapacityOverride int        `json:"capacity_override,omitempty"`
	Notes            string     `json:"notes,omitempty"`
}

// RecurrenceSeries defines a complete RFC 5545 recurring schedule anchored in an authoritative IANA timezone.
type RecurrenceSeries struct {
	StartDate  string                        `json:"start_date"`            // YYYY-MM-DD in TimeZone
	StartClock string                        `json:"start_clock,omitempty"` // HH:MM[:SS] in TimeZone (ignored when AllDay)
	AllDay     bool                          `json:"all_day,omitempty"`
	Duration   time.Duration                 `json:"duration"`
	TimeZone   string                        `json:"timezone"`
	RRULE      string                        `json:"rrule,omitempty"`
	RDates     []string                      `json:"rdates,omitempty"`  // RFC3339 or YYYY-MM-DDTHH:MM in TimeZone
	ExDates    []string                      `json:"exdates,omitempty"` // RFC3339 or YYYY-MM-DD keys to exclude
	Overrides  map[string]OccurrenceOverride `json:"overrides,omitempty"`
	DSTPolicy  DSTDisambiguation             `json:"dst_policy,omitempty"`
}

// ExpandedOccurrence represents one materialized occurrence within a query window.
type ExpandedOccurrence struct {
	OccurrenceKey    string    `json:"occurrence_key"` // Stable original start UTC RFC3339 key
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
	CapacityOverride int       `json:"capacity_override,omitempty"`
	IsRDate          bool      `json:"is_rdate,omitempty"`
	IsDSTGap         bool      `json:"is_dst_gap,omitempty"`
	IsDSTFold        bool      `json:"is_dst_fold,omitempty"`
}

var icsWeekdayMap = map[string]time.Weekday{
	"SU": time.Sunday,
	"MO": time.Monday,
	"TU": time.Tuesday,
	"WE": time.Wednesday,
	"TH": time.Thursday,
	"FR": time.Friday,
	"SA": time.Saturday,
}

var weekdayToICS = map[time.Weekday]string{
	time.Sunday:    "SU",
	time.Monday:    "MO",
	time.Tuesday:   "TU",
	time.Wednesday: "WE",
	time.Thursday:  "TH",
	time.Friday:    "FR",
	time.Saturday:  "SA",
}

// ParseRRULE parses an RFC 5545 RRULE string (with or without a leading "RRULE:" prefix).
func ParseRRULE(raw string) (RRule, error) {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(strings.ToUpper(s), "RRULE:") {
		s = strings.TrimSpace(s[6:])
	}
	if s == "" {
		return RRule{}, fmt.Errorf("%w: empty rule", ErrInvalidRRULE)
	}
	rule := RRule{
		Interval: 1,
		Wkst:     time.Monday,
	}
	seenFreq := false
	for _, part := range strings.Split(s, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		kv := strings.SplitN(part, "=", 2)
		if len(kv) != 2 {
			return RRule{}, fmt.Errorf("%w: malformed parameter %q", ErrInvalidRRULE, part)
		}
		key := strings.ToUpper(strings.TrimSpace(kv[0]))
		val := strings.TrimSpace(kv[1])
		switch key {
		case "FREQ":
			seenFreq = true
			switch RecurrenceFreq(strings.ToUpper(val)) {
			case FreqDaily, FreqWeekly, FreqMonthly, FreqYearly:
				rule.Freq = RecurrenceFreq(strings.ToUpper(val))
			default:
				return RRule{}, fmt.Errorf("%w: unsupported FREQ %q", ErrInvalidRRULE, val)
			}
		case "INTERVAL":
			n, err := strconv.Atoi(val)
			if err != nil || n < 1 || n > 1000 {
				return RRule{}, fmt.Errorf("%w: invalid INTERVAL %q", ErrInvalidRRULE, val)
			}
			rule.Interval = n
		case "COUNT":
			n, err := strconv.Atoi(val)
			if err != nil || n < 1 || n > 100000 {
				return RRule{}, fmt.Errorf("%w: invalid COUNT %q", ErrInvalidRRULE, val)
			}
			rule.Count = n
		case "UNTIL":
			u, isDate, err := parseICSDateTimeValue(val, time.UTC)
			if err != nil {
				return RRule{}, fmt.Errorf("%w: invalid UNTIL %q", ErrInvalidRRULE, val)
			}
			utcU := u.UTC()
			rule.Until = &utcU
			rule.UntilDate = isDate
		case "WKST":
			wd, ok := icsWeekdayMap[strings.ToUpper(val)]
			if !ok {
				return RRule{}, fmt.Errorf("%w: invalid WKST %q", ErrInvalidRRULE, val)
			}
			rule.Wkst = wd
		case "BYDAY":
			for _, tok := range strings.Split(val, ",") {
				wn, err := parseWeekdayNum(tok)
				if err != nil {
					return RRule{}, err
				}
				rule.ByDay = append(rule.ByDay, wn)
			}
		case "BYMONTHDAY":
			for _, tok := range strings.Split(val, ",") {
				n, err := strconv.Atoi(strings.TrimSpace(tok))
				if err != nil || n == 0 || n < -31 || n > 31 {
					return RRule{}, fmt.Errorf("%w: invalid BYMONTHDAY %q", ErrInvalidRRULE, tok)
				}
				rule.ByMonthDay = append(rule.ByMonthDay, n)
			}
		case "BYMONTH":
			for _, tok := range strings.Split(val, ",") {
				n, err := strconv.Atoi(strings.TrimSpace(tok))
				if err != nil || n < 1 || n > 12 {
					return RRule{}, fmt.Errorf("%w: invalid BYMONTH %q", ErrInvalidRRULE, tok)
				}
				rule.ByMonth = append(rule.ByMonth, n)
			}
		case "BYSETPOS":
			for _, tok := range strings.Split(val, ",") {
				n, err := strconv.Atoi(strings.TrimSpace(tok))
				if err != nil || n == 0 || n < -366 || n > 366 {
					return RRule{}, fmt.Errorf("%w: invalid BYSETPOS %q", ErrInvalidRRULE, tok)
				}
				rule.BySetPos = append(rule.BySetPos, n)
			}
		}
	}
	if !seenFreq {
		return RRule{}, fmt.Errorf("%w: missing FREQ", ErrInvalidRRULE)
	}
	return rule, nil
}

func parseWeekdayNum(raw string) (WeekdayNum, error) {
	s := strings.ToUpper(strings.TrimSpace(raw))
	if len(s) < 2 {
		return WeekdayNum{}, fmt.Errorf("%w: invalid BYDAY %q", ErrInvalidRRULE, raw)
	}
	dayCode := s[len(s)-2:]
	wd, ok := icsWeekdayMap[dayCode]
	if !ok {
		return WeekdayNum{}, fmt.Errorf("%w: invalid BYDAY weekday %q", ErrInvalidRRULE, raw)
	}
	ordStr := s[:len(s)-2]
	if ordStr == "" {
		return WeekdayNum{Weekday: wd}, nil
	}
	ord, err := strconv.Atoi(ordStr)
	if err != nil || ord == 0 || ord < -53 || ord > 53 {
		return WeekdayNum{}, fmt.Errorf("%w: invalid BYDAY ordinal %q", ErrInvalidRRULE, raw)
	}
	return WeekdayNum{Ordinal: ord, Weekday: wd}, nil
}

func parseICSDateTimeValue(raw string, defaultLoc *time.Location) (time.Time, bool, error) {
	s := strings.TrimSpace(raw)
	if defaultLoc == nil {
		defaultLoc = time.UTC
	}
	if len(s) == 8 && !strings.Contains(s, "-") {
		t, err := time.ParseInLocation("20060102", s, defaultLoc)
		if err != nil {
			return time.Time{}, false, err
		}
		return time.Date(t.Year(), t.Month(), t.Day(), 23, 59, 59, 0, defaultLoc), true, nil
	}
	if len(s) == 10 && strings.Count(s, "-") == 2 {
		t, err := time.ParseInLocation("2006-01-02", s, defaultLoc)
		if err != nil {
			return time.Time{}, false, err
		}
		return time.Date(t.Year(), t.Month(), t.Day(), 23, 59, 59, 0, defaultLoc), true, nil
	}
	if strings.HasSuffix(strings.ToUpper(s), "Z") {
		clean := s[:len(s)-1]
		if t, err := time.Parse("20060102T150405", clean); err == nil {
			return t.UTC(), false, nil
		}
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, false, nil
	}
	if t, err := time.ParseInLocation("20060102T150405", s, defaultLoc); err == nil {
		return t, false, nil
	}
	if t, err := time.ParseInLocation("2006-01-02T15:04:05", s, defaultLoc); err == nil {
		return t, false, nil
	}
	if t, err := time.ParseInLocation("2006-01-02T15:04", s, defaultLoc); err == nil {
		return t, false, nil
	}
	return time.Time{}, false, fmt.Errorf("unrecognized datetime %q", raw)
}

// FormatRRULE serializes an RRule back to canonical RFC 5545 parameter syntax (without "RRULE:").
func FormatRRULE(r RRule) string {
	var parts []string
	parts = append(parts, "FREQ="+string(r.Freq))
	if r.Interval > 1 {
		parts = append(parts, "INTERVAL="+strconv.Itoa(r.Interval))
	}
	if len(r.ByMonth) > 0 {
		ms := make([]string, len(r.ByMonth))
		for i, m := range r.ByMonth {
			ms[i] = strconv.Itoa(m)
		}
		parts = append(parts, "BYMONTH="+strings.Join(ms, ","))
	}
	if len(r.ByMonthDay) > 0 {
		mds := make([]string, len(r.ByMonthDay))
		for i, d := range r.ByMonthDay {
			mds[i] = strconv.Itoa(d)
		}
		parts = append(parts, "BYMONTHDAY="+strings.Join(mds, ","))
	}
	if len(r.ByDay) > 0 {
		bds := make([]string, len(r.ByDay))
		for i, bd := range r.ByDay {
			code := weekdayToICS[bd.Weekday]
			if bd.Ordinal != 0 {
				bds[i] = strconv.Itoa(bd.Ordinal) + code
			} else {
				bds[i] = code
			}
		}
		parts = append(parts, "BYDAY="+strings.Join(bds, ","))
	}
	if len(r.BySetPos) > 0 {
		sps := make([]string, len(r.BySetPos))
		for i, sp := range r.BySetPos {
			sps[i] = strconv.Itoa(sp)
		}
		parts = append(parts, "BYSETPOS="+strings.Join(sps, ","))
	}
	if r.Count > 0 {
		parts = append(parts, "COUNT="+strconv.Itoa(r.Count))
	}
	if r.Until != nil && !r.Until.IsZero() {
		if r.UntilDate {
			parts = append(parts, "UNTIL="+r.Until.UTC().Format("20060102"))
		} else {
			parts = append(parts, "UNTIL="+r.Until.UTC().Format("20060102T150405Z"))
		}
	}
	if r.Wkst != time.Monday {
		if code, ok := weekdayToICS[r.Wkst]; ok {
			parts = append(parts, "WKST="+code)
		}
	}
	return strings.Join(parts, ";")
}

func formatOrdinalWord(n int) string {
	if n == -1 {
		return "last"
	}
	if n < 0 {
		return fmt.Sprintf("%dth-to-last", -n)
	}
	abs := n
	rem100 := abs % 100
	if rem100 >= 11 && rem100 <= 13 {
		return fmt.Sprintf("%dth", n)
	}
	switch abs % 10 {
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

// DescribeRRULE renders a human-readable summary of an RFC 5545 RRULE and EXDATE list,
// such as "Every 2nd Tuesday until Dec 2027, except Nov 26".
func DescribeRRULE(rruleStr string, exDates []string) string {
	r, err := ParseRRULE(rruleStr)
	if err != nil {
		return strings.TrimSpace(rruleStr)
	}
	var b strings.Builder
	b.WriteString("Every ")
	switch r.Freq {
	case FreqDaily:
		if r.Interval > 1 {
			fmt.Fprintf(&b, "%d days", r.Interval)
		} else {
			b.WriteString("day")
		}
	case FreqWeekly:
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
	case FreqMonthly:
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
					parts[i] = formatOrdinalWord(ord) + " " + d.Weekday.String()
				} else {
					parts[i] = d.Weekday.String()
				}
			}
			b.WriteString(strings.Join(parts, ", "))
		} else if len(r.ByMonthDay) > 0 {
			parts := make([]string, len(r.ByMonthDay))
			for i, md := range r.ByMonthDay {
				parts[i] = "the " + formatOrdinalWord(md)
			}
			b.WriteString("month on " + strings.Join(parts, ", "))
		} else {
			if r.Interval == 1 {
				b.WriteString("month")
			}
		}
	case FreqYearly:
		if r.Interval > 1 {
			fmt.Fprintf(&b, "%d years", r.Interval)
		} else {
			b.WriteString("year")
		}
		if len(r.ByMonth) > 0 {
			mNames := make([]string, len(r.ByMonth))
			for i, m := range r.ByMonth {
				mNames[i] = time.Month(m).String()[:3]
			}
			b.WriteString(" in " + strings.Join(mNames, ", "))
		}
	}

	if r.Until != nil && !r.Until.IsZero() {
		b.WriteString(" until " + r.Until.UTC().Format("Jan 2006"))
	} else if r.Count > 0 {
		fmt.Fprintf(&b, " (%d occurrences)", r.Count)
	}

	if len(exDates) > 0 {
		var formattedEx []string
		for _, ex := range exDates {
			if t, _, pErr := parseICSDateTimeValue(ex, time.UTC); pErr == nil {
				formattedEx = append(formattedEx, t.Format("Jan 2"))
			} else if strings.TrimSpace(ex) != "" {
				formattedEx = append(formattedEx, strings.TrimSpace(ex))
			}
		}
		if len(formattedEx) > 0 {
			b.WriteString(", except " + strings.Join(formattedEx, ", "))
		}
	}
	return b.String()
}

func daysInMonth(year int, month time.Month) int {
	return time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

type localYMD struct {
	Y int
	M time.Month
	D int
}

func candidateDatesInMonth(year int, month time.Month, rule RRule, startDay int) []localYMD {
	dim := daysInMonth(year, month)
	var out []localYMD

	switch {
	case len(rule.ByMonthDay) > 0 && len(rule.ByDay) == 0:
		for _, md := range rule.ByMonthDay {
			day := md
			if md < 0 {
				day = dim + 1 + md
			}
			if day >= 1 && day <= dim {
				out = append(out, localYMD{Y: year, M: month, D: day})
			}
		}
	case len(rule.ByDay) > 0:
		// Collect matching days in the month; support both explicit ByDay ordinals (2TU, -1FR) and un-ordinaled ByDay (+ BySetPos)
		for _, bd := range rule.ByDay {
			var matchingDays []int
			for d := 1; d <= dim; d++ {
				if time.Date(year, month, d, 0, 0, 0, 0, time.UTC).Weekday() == bd.Weekday {
					matchingDays = append(matchingDays, d)
				}
			}
			if len(matchingDays) == 0 {
				continue
			}
			if bd.Ordinal > 0 {
				if bd.Ordinal <= len(matchingDays) {
					out = append(out, localYMD{Y: year, M: month, D: matchingDays[bd.Ordinal-1]})
				}
			} else if bd.Ordinal < 0 {
				idx := len(matchingDays) + bd.Ordinal
				if idx >= 0 && idx < len(matchingDays) {
					out = append(out, localYMD{Y: year, M: month, D: matchingDays[idx]})
				}
			} else {
				for _, d := range matchingDays {
					out = append(out, localYMD{Y: year, M: month, D: d})
				}
			}
		}
		// Filter by ByMonthDay if both BYDAY and BYMONTHDAY are present (RFC 5545 intersection)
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
			out = append(out, localYMD{Y: year, M: month, D: startDay})
		}
	}

	// Deduplicate and sort chronologically within the month
	sort.Slice(out, func(i, j int) bool {
		if out[i].M != out[j].M {
			return out[i].M < out[j].M
		}
		return out[i].D < out[j].D
	})
	dedup := make([]localYMD, 0, len(out))
	for _, c := range out {
		if len(dedup) == 0 || dedup[len(dedup)-1] != c {
			dedup = append(dedup, c)
		}
	}
	return applyBySetPos(dedup, rule.BySetPos)
}

func applyBySetPos(cands []localYMD, setPos []int) []localYMD {
	if len(setPos) == 0 || len(cands) == 0 {
		return cands
	}
	var picked []localYMD
	for _, sp := range setPos {
		idx := sp - 1
		if sp < 0 {
			idx = len(cands) + sp
		}
		if idx >= 0 && idx < len(cands) {
			if !slices.Contains(picked, cands[idx]) {
				picked = append(picked, cands[idx])
			}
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

// ExpandRecurrenceWindow evaluates a RecurrenceSeries over [windowStartUTC, windowEndUTC] without database row bloat.
// It honors RFC 5545 RRULE, RDATE, EXDATE, DST disambiguation, and single-instance OccurrenceOverrides.
func ExpandRecurrenceWindow(series RecurrenceSeries, windowStartUTC, windowEndUTC time.Time, maxOccurrences int) ([]ExpandedOccurrence, error) {
	loc, err := LoadStrictLocation(series.TimeZone)
	if err != nil {
		return nil, err
	}
	sy, sm, sd, err := parseDateYMD(series.StartDate)
	if err != nil {
		return nil, err
	}
	sh, smin, ssec := 0, 0, 0
	if !series.AllDay && strings.TrimSpace(series.StartClock) != "" {
		sh, smin, ssec, err = parseClockHMS(series.StartClock)
		if err != nil {
			return nil, err
		}
	}
	dur := series.Duration
	if series.AllDay && dur <= 0 {
		dur = 24 * time.Hour
	} else if dur <= 0 {
		dur = 30 * time.Minute
	}
	policy := series.DSTPolicy
	if policy == "" {
		policy = DSTCompatible
	}
	if maxOccurrences <= 0 || maxOccurrences > 5000 {
		maxOccurrences = 1000
	}

	firstResolved, err := ResolveLocalComponents(sy, sm, sd, sh, smin, ssec, loc, series.TimeZone, policy)
	if err != nil {
		return nil, err
	}

	// Build EXDATE lookup set supporting both exact UTC RFC3339 keys and local YYYY-MM-DD date keys
	exUTCSet := make(map[int64]bool, len(series.ExDates))
	exLocalDateSet := make(map[string]bool, len(series.ExDates))
	for _, rawEx := range series.ExDates {
		trimmed := strings.TrimSpace(rawEx)
		if trimmed == "" {
			continue
		}
		if len(trimmed) == 10 && strings.Count(trimmed, "-") == 2 {
			exLocalDateSet[trimmed] = true
			continue
		}
		if len(trimmed) == 8 && !strings.Contains(trimmed, "-") {
			if t, pErr := time.Parse("20060102", trimmed); pErr == nil {
				exLocalDateSet[t.Format("2006-01-02")] = true
				continue
			}
		}
		if t, isDate, pErr := parseICSDateTimeValue(trimmed, loc); pErr == nil {
			if isDate {
				exLocalDateSet[t.In(loc).Format("2006-01-02")] = true
			} else {
				exUTCSet[t.UTC().Unix()] = true
			}
		}
	}

	type rawInstance struct {
		res     ResolvedWallTime
		dateKey string
		isRDate bool
	}

	var generated []rawInstance
	seenInstUTC := make(map[int64]bool)

	addDateCandidate := func(y int, m time.Month, d int, isRDate bool) (ResolvedWallTime, bool, error) {
		res, rErr := ResolveLocalComponents(y, m, d, sh, smin, ssec, loc, series.TimeZone, policy)
		if rErr != nil {
			if errors.Is(rErr, ErrDSTNonexistentGap) || errors.Is(rErr, ErrDSTAmbiguousFold) {
				return ResolvedWallTime{}, false, rErr
			}
			return ResolvedWallTime{}, false, nil
		}
		return res, true, nil
	}

	if strings.TrimSpace(series.RRULE) == "" {
		generated = append(generated, rawInstance{
			res:     firstResolved,
			dateKey: fmt.Sprintf("%04d-%02d-%02d", sy, int(sm), sd),
		})
		seenInstUTC[firstResolved.UTC.Unix()] = true
	} else {
		rule, err := ParseRRULE(series.RRULE)
		if err != nil {
			return nil, err
		}
		byMonthAllowed := func(m time.Month) bool {
			if len(rule.ByMonth) == 0 {
				return true
			}
			return slices.Contains(rule.ByMonth, int(m))
		}

		// Upper bound for iteration: min(rule.Until, windowEndUTC + 366d for overrides)
		hardStopUTC := windowEndUTC.UTC().Add(366 * 24 * time.Hour)
		if rule.Until != nil && !rule.Until.IsZero() && rule.Until.Before(hardStopUTC) {
			hardStopUTC = *rule.Until
		}

		emittedCount := 0
		stopIter := false
		emitYMD := func(y int, m time.Month, d int) error {
			res, ok, cErr := addDateCandidate(y, m, d, false)
			if cErr != nil {
				return cErr
			}
			if !ok {
				return nil
			}
			if res.UTC.Before(firstResolved.UTC) {
				return nil
			}
			if rule.Until != nil && res.UTC.After(*rule.Until) {
				stopIter = true
				return nil
			}
			if res.UTC.After(hardStopUTC) {
				stopIter = true
				return nil
			}
			emittedCount++
			if rule.Count > 0 && emittedCount > rule.Count {
				stopIter = true
				return nil
			}
			// Only retain in memory if near or inside the query window (or overridden into window)
			dateStr := fmt.Sprintf("%04d-%02d-%02d", y, int(m), d)
			keyRFC := res.UTC.Format(time.RFC3339)
			hasOverride := false
			if series.Overrides != nil {
				_, hasOverride = series.Overrides[keyRFC]
				if !hasOverride {
					_, hasOverride = series.Overrides[dateStr]
				}
			}
			occEnd := res.UTC.Add(dur)
			if hasOverride || (!occEnd.Before(windowStartUTC) && !res.UTC.After(windowEndUTC)) {
				if !seenInstUTC[res.UTC.Unix()] {
					seenInstUTC[res.UTC.Unix()] = true
					generated = append(generated, rawInstance{res: res, dateKey: dateStr})
				}
			}
			if rule.Count > 0 && emittedCount >= rule.Count {
				stopIter = true
			}
			return nil
		}

		const maxPeriods = 20000
		switch rule.Freq {
		case FreqDaily:
			base := time.Date(sy, sm, sd, 0, 0, 0, 0, time.UTC)
			for step := 0; step < maxPeriods && !stopIter; step++ {
				cur := base.AddDate(0, 0, step*rule.Interval)
				if !byMonthAllowed(cur.Month()) {
					continue
				}
				if len(rule.ByMonthDay) > 0 {
					dim := daysInMonth(cur.Year(), cur.Month())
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

		case FreqWeekly:
			targetDays := rule.ByDay
			if len(targetDays) == 0 {
				targetDays = []WeekdayNum{{Weekday: time.Date(sy, sm, sd, 0, 0, 0, 0, time.UTC).Weekday()}}
			}
			startDateUTC := time.Date(sy, sm, sd, 0, 0, 0, 0, time.UTC)
			offsetToWkst := (int(startDateUTC.Weekday()) - int(rule.Wkst) + 7) % 7
			weekZeroStart := startDateUTC.AddDate(0, 0, -offsetToWkst)

			for wk := 0; wk < maxPeriods && !stopIter; wk++ {
				wkBase := weekZeroStart.AddDate(0, 0, wk*7*rule.Interval)
				var weekCands []localYMD
				for dOff := 0; dOff < 7; dOff++ {
					cand := wkBase.AddDate(0, 0, dOff)
					if !byMonthAllowed(cand.Month()) {
						continue
					}
					for _, td := range targetDays {
						if td.Weekday == cand.Weekday() {
							weekCands = append(weekCands, localYMD{Y: cand.Year(), M: cand.Month(), D: cand.Day()})
							break
						}
					}
				}
				weekCands = applyBySetPos(weekCands, rule.BySetPos)
				for _, c := range weekCands {
					if stopIter {
						break
					}
					if err := emitYMD(c.Y, c.M, c.D); err != nil {
						return nil, err
					}
				}
			}

		case FreqMonthly:
			for mStep := 0; mStep < maxPeriods && !stopIter; mStep++ {
				totalMonths := (sy*12 + (int(sm) - 1)) + mStep*rule.Interval
				curY := totalMonths / 12
				curM := time.Month((totalMonths % 12) + 1)
				if !byMonthAllowed(curM) {
					continue
				}
				cands := candidateDatesInMonth(curY, curM, rule, sd)
				for _, c := range cands {
					if stopIter {
						break
					}
					if err := emitYMD(c.Y, c.M, c.D); err != nil {
						return nil, err
					}
				}
			}

		case FreqYearly:
			months := rule.ByMonth
			if len(months) == 0 {
				months = []int{int(sm)}
			}
			for yStep := 0; yStep < 2000 && !stopIter; yStep++ {
				curY := sy + yStep*rule.Interval
				var yearCands []localYMD
				for _, mInt := range months {
					curM := time.Month(mInt)
					var subRule RRule = rule
					subRule.BySetPos = nil // Apply BYSETPOS across the whole year set for FREQ=YEARLY
					mc := candidateDatesInMonth(curY, curM, subRule, sd)
					yearCands = append(yearCands, mc...)
				}
				yearCands = applyBySetPos(yearCands, rule.BySetPos)
				for _, c := range yearCands {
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

	// Add explicit RDATE instances
	for _, rawRD := range series.RDates {
		t, isDate, pErr := parseICSDateTimeValue(rawRD, loc)
		if pErr != nil {
			continue
		}
		var res ResolvedWallTime
		if isDate {
			lt := t.In(loc)
			r, rErr := ResolveLocalComponents(lt.Year(), lt.Month(), lt.Day(), sh, smin, ssec, loc, series.TimeZone, policy)
			if rErr != nil {
				continue
			}
			res = r
		} else {
			lt := t.In(loc)
			abbr, off := lt.Zone()
			res = ResolvedWallTime{
				UTC:        lt.UTC(),
				Local:      lt,
				TimeZone:   series.TimeZone,
				ZoneAbbrev: abbr,
				OffsetSecs: off,
			}
		}
		if !seenInstUTC[res.UTC.Unix()] {
			seenInstUTC[res.UTC.Unix()] = true
			generated = append(generated, rawInstance{
				res:     res,
				dateKey: res.Local.Format("2006-01-02"),
				isRDate: true,
			})
		}
	}

	// Apply EXDATE exclusions and single-occurrence overrides, then filter to [windowStartUTC, windowEndUTC]
	out := make([]ExpandedOccurrence, 0, len(generated))
	for _, inst := range generated {
		origUTC := inst.res.UTC
		if !inst.isRDate && (exUTCSet[origUTC.Unix()] || exLocalDateSet[inst.dateKey]) {
			continue
		}
		occKey := origUTC.Format(time.RFC3339)
		var ov OccurrenceOverride
		hasOv := false
		if series.Overrides != nil {
			if found, ok := series.Overrides[occKey]; ok {
				ov, hasOv = found, true
			} else if found, ok := series.Overrides[inst.dateKey]; ok {
				ov, hasOv = found, true
			}
		}
		if hasOv && ov.Cancelled {
			continue
		}

		effStartUTC := origUTC
		effEndUTC := origUTC.Add(dur)
		rescheduled := false
		if hasOv && ov.NewStartUTC != nil && !ov.NewStartUTC.IsZero() {
			effStartUTC = ov.NewStartUTC.UTC()
			if ov.NewEndUTC != nil && !ov.NewEndUTC.IsZero() && ov.NewEndUTC.After(effStartUTC) {
				effEndUTC = ov.NewEndUTC.UTC()
			} else {
				effEndUTC = effStartUTC.Add(dur)
			}
			rescheduled = !effStartUTC.Equal(origUTC)
		}

		// Window overlap check: [effStartUTC, effEndUTC) intersects [windowStartUTC, windowEndUTC]
		if effEndUTC.Before(windowStartUTC) || effEndUTC.Equal(windowStartUTC) || effStartUTC.After(windowEndUTC) {
			continue
		}

		out = append(out, ExpandedOccurrence{
			OccurrenceKey:    occKey,
			OriginalStartUTC: origUTC,
			StartUTC:         effStartUTC,
			EndUTC:           effEndUTC,
			LocalStart:       effStartUTC.In(loc),
			LocalEnd:         effEndUTC.In(loc),
			TimeZone:         series.TimeZone,
			AllDay:           series.AllDay,
			Rescheduled:      rescheduled,
			TitleOverride:    ov.TitleOverride,
			VenueIDOverride:  ov.VenueIDOverride,
			CapacityOverride: ov.CapacityOverride,
			IsRDate:          inst.isRDate,
			IsDSTGap:         inst.res.IsDSTGap,
			IsDSTFold:        inst.res.IsDSTFold,
		})
		if len(out) >= maxOccurrences {
			break
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if !out[i].StartUTC.Equal(out[j].StartUTC) {
			return out[i].StartUTC.Before(out[j].StartUTC)
		}
		return out[i].OccurrenceKey < out[j].OccurrenceKey
	})
	return out, nil
}

// SplitSeriesAt truncates original at splitFromUTC - 1s (RFC 5545 "this and following occurrences" split)
// and returns (truncatedBeforeSeries, newFollowingSeries, error).
func SplitSeriesAt(original RecurrenceSeries, splitFromUTC time.Time, newStartClock string, newDuration time.Duration) (RecurrenceSeries, RecurrenceSeries, error) {
	loc, err := LoadStrictLocation(original.TimeZone)
	if err != nil {
		return RecurrenceSeries{}, RecurrenceSeries{}, err
	}
	rule, err := ParseRRULE(original.RRULE)
	if err != nil {
		return RecurrenceSeries{}, RecurrenceSeries{}, err
	}

	// Truncate the original series cleanly one second before splitFromUTC
	untilUTC := splitFromUTC.UTC().Add(-time.Second)
	beforeRule := rule
	beforeRule.Count = 0
	beforeRule.Until = &untilUTC
	beforeRule.UntilDate = false

	beforeSeries := original
	beforeSeries.RRULE = FormatRRULE(beforeRule)
	if len(original.Overrides) > 0 {
		beforeSeries.Overrides = make(map[string]OccurrenceOverride)
		for k, v := range original.Overrides {
			if t, _, pErr := parseICSDateTimeValue(k, loc); pErr == nil && !t.UTC().Before(splitFromUTC.UTC()) {
				continue
			}
			beforeSeries.Overrides[k] = v
		}
	}

	splitLocal := splitFromUTC.UTC().In(loc)
	afterSeries := original
	afterSeries.StartDate = splitLocal.Format("2006-01-02")
	if strings.TrimSpace(newStartClock) != "" {
		afterSeries.StartClock = strings.TrimSpace(newStartClock)
	} else if !afterSeries.AllDay {
		afterSeries.StartClock = splitLocal.Format("15:04")
	}
	if newDuration > 0 {
		afterSeries.Duration = newDuration
	}
	if rule.Count > 0 {
		wStart := time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC)
		if beforeOccs, bErr := ExpandRecurrenceWindow(beforeSeries, wStart, splitFromUTC.UTC(), rule.Count+16); bErr == nil {
			remCount := rule.Count - len(beforeOccs)
			if remCount < 1 {
				remCount = 1
			}
			afterRule := rule
			afterRule.Count = remCount
			afterSeries.RRULE = FormatRRULE(afterRule)
		}
	}
	if len(original.Overrides) > 0 {
		afterSeries.Overrides = make(map[string]OccurrenceOverride)
		for k, v := range original.Overrides {
			if t, _, pErr := parseICSDateTimeValue(k, loc); pErr == nil && !t.UTC().Before(splitFromUTC.UTC()) {
				afterSeries.Overrides[k] = v
			}
		}
	}
	return beforeSeries, afterSeries, nil
}
