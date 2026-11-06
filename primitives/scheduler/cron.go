package scheduler

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
	_ "time/tzdata" // Embed standard-library IANA tzdata fallback for minimal container deployments
)

// MaxPreviewCount caps the number of future occurrences returned by [CronSchedule.Preview]
// and [Scheduler.Preview] to prevent unbounded slice allocation.
const MaxPreviewCount = 1000

var (
	customTZMu   sync.RWMutex
	customTZData = make(map[string]*time.Location)
)

// RegisterTZData registers an IANA TZif binary payload under name so applications
// can supply updated or custom time-zone definitions at runtime without relying on
// host operating-system zoneinfo files.
func RegisterTZData(name string, tzif []byte) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("%w: empty time zone name", ErrInvalidTimeZone)
	}
	loc, err := time.LoadLocationFromTZData(name, tzif)
	if err != nil {
		return fmt.Errorf("%w: %s: %v", ErrInvalidTimeZone, name, err)
	}
	customTZMu.Lock()
	customTZData[name] = loc
	customTZMu.Unlock()
	return nil
}

// ResolveLocation resolves an IANA time-zone name (e.g. "UTC", "America/New_York",
// "Europe/London") or fixed offset string ("Z", "+02:00", "-05:00", "UTC+05:30").
// It checks custom registered TZif data first, then OS zoneinfo / embedded Go
// standard-library time/tzdata, and finally fixed UTC offset syntax.
func ResolveLocation(name string) (*time.Location, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || strings.EqualFold(trimmed, "UTC") || strings.EqualFold(trimmed, "Z") {
		return time.UTC, nil
	}
	if strings.EqualFold(trimmed, "Local") {
		return nil, fmt.Errorf("%w: ambiguous 'Local' time zone is not permitted; specify 'UTC' or an explicit IANA zone", ErrInvalidTimeZone)
	}

	customTZMu.RLock()
	if loc, ok := customTZData[trimmed]; ok {
		customTZMu.RUnlock()
		return loc, nil
	}
	customTZMu.RUnlock()

	if loc, err := time.LoadLocation(trimmed); err == nil {
		return loc, nil
	}

	if loc, ok := parseFixedOffsetLocation(trimmed); ok {
		return loc, nil
	}

	return nil, fmt.Errorf("%w: %q", ErrInvalidTimeZone, name)
}

func parseFixedOffsetLocation(s string) (*time.Location, bool) {
	raw := s
	upper := strings.ToUpper(s)
	if strings.HasPrefix(upper, "UTC") {
		s = s[3:]
	} else if strings.HasPrefix(upper, "GMT") {
		s = s[3:]
	}
	if len(s) != 6 || (s[0] != '+' && s[0] != '-') || s[3] != ':' {
		return nil, false
	}
	sign := 1
	if s[0] == '-' {
		sign = -1
	}
	hh, err1 := strconv.Atoi(s[1:3])
	mm, err2 := strconv.Atoi(s[4:6])
	if err1 != nil || err2 != nil || hh < 0 || hh > 14 || mm < 0 || mm > 59 {
		return nil, false
	}
	if hh == 14 && mm > 0 {
		return nil, false
	}
	offsetSec := sign * (hh*3600 + mm*60)
	return time.FixedZone(raw, offsetSec), true
}

var monthNames = map[string]int{
	"JAN": 1, "FEB": 2, "MAR": 3, "APR": 4, "MAY": 5, "JUN": 6,
	"JUL": 7, "AUG": 8, "SEP": 9, "OCT": 10, "NOV": 11, "DEC": 12,
}

var dowNames = map[string]int{
	"SUN": 0, "MON": 1, "TUE": 2, "WED": 3, "THU": 4, "FRI": 5, "SAT": 6,
}

var maxDaysPerMonth = [13]int{0, 31, 29, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31}

// CronOptions configures cron parsing and calendar evaluation behavior.
type CronOptions struct {
	// WithSeconds parses a 6-field cron expression ("sec min hour dom month dow").
	WithSeconds bool
	// DOMDOWMode controls evaluation when both Day-of-Month and Day-of-Week are restricted.
	DOMDOWMode CronDOMDOWMode
	// DSTPolicy controls behavior during Daylight Saving Time transitions.
	DSTPolicy DSTPolicy
	// Location is the default evaluation location when none is passed to NextInLocation.
	Location *time.Location
}

// CronSchedule represents a validated 5-field (minute precision) or 6-field
// (second precision) cron schedule.
type CronSchedule struct {
	expr          string
	hasSeconds    bool
	seconds       [60]bool
	minutes       [60]bool
	hours         [24]bool
	dom           [32]bool
	domLastDay    bool // 'L' token in day-of-month
	domRestricted bool // false if field was '*' or '?'
	months        [13]bool
	dow           [7]bool
	dowRestricted bool // false if field was '*' or '?'
	domdowMode    CronDOMDOWMode
	dstPolicy     DSTPolicy
	loc           *time.Location
}

// ParseCron parses a standard 5-field POSIX cron expression ("min hour dom month dow"),
// a standard @descriptor ("@yearly", "@annually", "@monthly", "@weekly", "@daily",
// "@midnight", "@hourly"), or an explicit "@seconds sec min hour dom month dow"
// expression.
func ParseCron(expr string) (*CronSchedule, error) {
	return ParseCronWithOptions(expr, CronOptions{})
}

// ParseCronSeconds parses a 6-field second-precision cron expression
// ("sec min hour dom month dow").
func ParseCronSeconds(expr string) (*CronSchedule, error) {
	return ParseCronWithOptions(expr, CronOptions{WithSeconds: true})
}

// ParseCronWithOptions parses and validates a cron expression using opts.
func ParseCronWithOptions(expr string, opts CronOptions) (*CronSchedule, error) {
	trimmed := strings.TrimSpace(expr)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: empty expression", ErrInvalidCronExpression)
	}

	withSeconds := opts.WithSeconds
	canonicalExpr := trimmed

	if strings.HasPrefix(trimmed, "@") {
		lower := strings.ToLower(trimmed)
		switch {
		case lower == "@yearly" || lower == "@annually":
			trimmed = "0 0 1 1 *"
			withSeconds = false
		case lower == "@monthly":
			trimmed = "0 0 1 * *"
			withSeconds = false
		case lower == "@weekly":
			trimmed = "0 0 * * 0"
			withSeconds = false
		case lower == "@daily" || lower == "@midnight":
			trimmed = "0 0 * * *"
			withSeconds = false
		case lower == "@hourly":
			trimmed = "0 * * * *"
			withSeconds = false
		case strings.HasPrefix(lower, "@seconds ") || strings.HasPrefix(lower, "@seconds\t"):
			trimmed = strings.TrimSpace(trimmed[len("@seconds"):])
			withSeconds = true
		default:
			return nil, fmt.Errorf("%w: unknown descriptor %q", ErrInvalidCronExpression, expr)
		}
	}

	fields := strings.Fields(trimmed)
	expectedFields := 5
	if withSeconds {
		expectedFields = 6
	}
	if len(fields) != expectedFields {
		return nil, fmt.Errorf("%w: %q has %d fields, want %d", ErrInvalidCronExpression, expr, len(fields), expectedFields)
	}

	domdowMode := opts.DOMDOWMode
	if domdowMode == "" {
		domdowMode = DOMDOWOr
	}
	if domdowMode != DOMDOWOr && domdowMode != DOMDOWAnd {
		return nil, fmt.Errorf("%w: invalid DOMDOWMode %q", ErrInvalidCronExpression, domdowMode)
	}

	dstPolicy := opts.DSTPolicy
	if dstPolicy == "" {
		dstPolicy = DSTSkipForwardRunOnce
	}
	if dstPolicy != DSTSkipForwardRunOnce && dstPolicy != DSTSkipNonexistent && dstPolicy != DSTRepeatFold {
		return nil, fmt.Errorf("%w: invalid DSTPolicy %q", ErrInvalidCronExpression, dstPolicy)
	}

	loc := opts.Location
	if loc == nil {
		loc = time.UTC
	}

	cs := &CronSchedule{
		expr:       canonicalExpr,
		hasSeconds: withSeconds,
		domdowMode: domdowMode,
		dstPolicy:  dstPolicy,
		loc:        loc,
	}

	idx := 0
	if withSeconds {
		if _, _, err := parseCronFieldSpec(fields[idx], 0, 59, cs.seconds[:], nil, false, false); err != nil {
			return nil, fmt.Errorf("%w: second field: %v", ErrInvalidCronExpression, err)
		}
		idx++
	} else {
		cs.seconds[0] = true
	}

	if _, _, err := parseCronFieldSpec(fields[idx], 0, 59, cs.minutes[:], nil, false, false); err != nil {
		return nil, fmt.Errorf("%w: minute field: %v", ErrInvalidCronExpression, err)
	}
	idx++

	if _, _, err := parseCronFieldSpec(fields[idx], 0, 23, cs.hours[:], nil, false, false); err != nil {
		return nil, fmt.Errorf("%w: hour field: %v", ErrInvalidCronExpression, err)
	}
	idx++

	domRestricted, domLast, err := parseCronFieldSpec(fields[idx], 1, 31, cs.dom[:], nil, false, true)
	if err != nil {
		return nil, fmt.Errorf("%w: day-of-month field: %v", ErrInvalidCronExpression, err)
	}
	cs.domRestricted = domRestricted
	cs.domLastDay = domLast
	idx++

	if _, _, err := parseCronFieldSpec(fields[idx], 1, 12, cs.months[:], monthNames, false, false); err != nil {
		return nil, fmt.Errorf("%w: month field: %v", ErrInvalidCronExpression, err)
	}
	idx++

	dowRestricted, _, err := parseCronFieldSpec(fields[idx], 0, 7, cs.dow[:], dowNames, true, false)
	if err != nil {
		return nil, fmt.Errorf("%w: day-of-week field: %v", ErrInvalidCronExpression, err)
	}
	cs.dowRestricted = dowRestricted

	if !strings.HasPrefix(canonicalExpr, "@") {
		cs.expr = strings.Join(fields, " ")
	}

	// Validate that the Day-of-Month and Month combination is satisfiable on the Gregorian calendar.
	if err := cs.validateCalendarSatisfiability(); err != nil {
		return nil, err
	}

	return cs, nil
}

func (cs *CronSchedule) validateCalendarSatisfiability() error {
	if !cs.domRestricted || cs.domLastDay {
		return nil
	}
	// Check whether at least one enabled (month, dom) pair exists on the calendar.
	// Even in DOMDOWOr mode, writing an impossible DOM like "0 0 31 2 *" (Feb 31)
	// is a bug in the expression and must be rejected explicitly.
	for m := 1; m <= 12; m++ {
		if !cs.months[m] {
			continue
		}
		maxDay := maxDaysPerMonth[m]
		for d := 1; d <= maxDay; d++ {
			if cs.dom[d] {
				return nil
			}
		}
	}
	return fmt.Errorf("%w: %q has no valid (month, day-of-month) combination", ErrImpossibleCalendarDate, cs.expr)
}

func parseCronFieldSpec(field string, minVal, maxVal int, target []bool, names map[string]int, isDOW bool, allowLastDay bool) (restricted bool, hasLastDay bool, err error) {
	if field == "*" || ((isDOW || allowLastDay) && field == "?") {
		upper := maxVal
		if isDOW && upper == 7 {
			upper = 6
		}
		for v := minVal; v <= upper; v++ {
			target[v] = true
		}
		return false, false, nil
	}

	restricted = true
	parts := strings.Split(field, ",")
	matchedAny := false

	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			return false, false, fmt.Errorf("empty list item in %q", field)
		}
		if allowLastDay && strings.EqualFold(part, "L") {
			hasLastDay = true
			matchedAny = true
			continue
		}

		step := 1
		rangePart := part
		hasSlash := false
		if slash := strings.IndexByte(part, '/'); slash >= 0 {
			hasSlash = true
			if slash == len(part)-1 || strings.IndexByte(part[slash+1:], '/') >= 0 {
				return false, false, fmt.Errorf("invalid step syntax in %q", part)
			}
			rangePart = part[:slash]
			s, err := strconv.Atoi(part[slash+1:])
			if err != nil || s <= 0 {
				return false, false, fmt.Errorf("invalid step in %q", part)
			}
			step = s
		}

		var start, end int
		if rangePart == "*" || ((isDOW || allowLastDay) && rangePart == "?") {
			start = minVal
			end = maxVal
			if isDOW && end == 7 {
				end = 6
			}
			if step == 1 {
				restricted = false
			}
		} else if dash := strings.IndexByte(rangePart, '-'); dash >= 0 {
			if strings.IndexByte(rangePart[dash+1:], '-') >= 0 {
				return false, false, fmt.Errorf("invalid range %q", rangePart)
			}
			v1, err1 := parseCronAtom(rangePart[:dash], names)
			v2, err2 := parseCronAtom(rangePart[dash+1:], names)
			if err1 != nil || err2 != nil || v1 < minVal || v2 > maxVal || v1 > v2 {
				return false, false, fmt.Errorf("invalid range %q (allowed %d..%d)", rangePart, minVal, maxVal)
			}
			start, end = v1, v2
		} else {
			v, err := parseCronAtom(rangePart, names)
			if err != nil || v < minVal || v > maxVal {
				return false, false, fmt.Errorf("value %q out of range [%d..%d]", rangePart, minVal, maxVal)
			}
			start = v
			if hasSlash {
				end = maxVal
				if isDOW && end == 7 {
					end = 6
				}
			} else {
				end = v
			}
		}

		for v := start; v <= end; v += step {
			idx := v
			if isDOW && idx == 7 {
				idx = 0
			}
			target[idx] = true
			matchedAny = true
		}
	}

	if !matchedAny {
		return false, false, fmt.Errorf("no valid values in %q", field)
	}
	return restricted, hasLastDay, nil
}

func parseCronAtom(tok string, names map[string]int) (int, error) {
	if names != nil {
		if v, ok := names[strings.ToUpper(tok)]; ok {
			return v, nil
		}
	}
	return strconv.Atoi(tok)
}

// String returns the canonical cron expression string.
func (cs *CronSchedule) String() string {
	return cs.expr
}

// HasSeconds reports whether cs uses 6-field second resolution.
func (cs *CronSchedule) HasSeconds() bool {
	return cs.hasSeconds
}

// Next returns the earliest occurrence strictly after `after` using the schedule's
// configured Location, DOMDOWMode, and DSTPolicy.
func (cs *CronSchedule) Next(after time.Time) time.Time {
	loc := cs.loc
	if loc == nil {
		loc = time.UTC
	}
	t, _ := cs.NextInLocation(after, loc, cs.domdowMode, cs.dstPolicy)
	return t
}

// Preview returns up to count future occurrences starting strictly after `after`.
// Count is clamped to [0, MaxPreviewCount].
func (cs *CronSchedule) Preview(after time.Time, count int) []time.Time {
	loc := cs.loc
	if loc == nil {
		loc = time.UTC
	}
	return cs.PreviewInLocation(after, count, loc, cs.domdowMode, cs.dstPolicy)
}

// PreviewInLocation returns up to count future occurrences in loc starting strictly after `after`.
func (cs *CronSchedule) PreviewInLocation(after time.Time, count int, loc *time.Location, domdowMode CronDOMDOWMode, dstPolicy DSTPolicy) []time.Time {
	if count <= 0 {
		return nil
	}
	if count > MaxPreviewCount {
		count = MaxPreviewCount
	}
	out := make([]time.Time, 0, count)
	cur := after
	for i := 0; i < count; i++ {
		next, ok := cs.NextInLocation(cur, loc, domdowMode, dstPolicy)
		if !ok {
			break
		}
		out = append(out, next)
		cur = next
	}
	return out
}

// NextInLocation computes the earliest occurrence strictly after `after` evaluated
// in loc using the specified DOM/DOW mode and DST transition policy.
func (cs *CronSchedule) NextInLocation(after time.Time, loc *time.Location, domdowMode CronDOMDOWMode, dstPolicy DSTPolicy) (time.Time, bool) {
	if loc == nil {
		loc = time.UTC
	}
	if domdowMode == "" {
		domdowMode = cs.domdowMode
		if domdowMode == "" {
			domdowMode = DOMDOWOr
		}
	}
	if dstPolicy == "" {
		dstPolicy = cs.dstPolicy
		if dstPolicy == "" {
			dstPolicy = DSTSkipForwardRunOnce
		}
	}

	stepUnit := time.Minute
	if cs.hasSeconds {
		stepUnit = time.Second
	}

	curUTC := after.UTC().Truncate(stepUnit).Add(stepUnit)
	// Search up to 8 years ahead so leap-day schedules (Feb 29 across non-leap century years or 4-year cycles) always resolve.
	limitUTC := curUTC.AddDate(8, 0, 0)

	for curUTC.Before(limitUTC) {
		locTime := curUTC.In(loc)
		y, m, d := locTime.Date()

		// 1. Check Month match
		if !cs.months[int(m)] {
			nextMonthLocal := time.Date(y, m+1, 1, 0, 0, 0, 0, loc)
			if nextMonthLocal.UTC().After(curUTC) {
				curUTC = nextMonthLocal.UTC()
			} else {
				curUTC = curUTC.Add(time.Hour)
			}
			continue
		}

		// 2. Check Day-of-Month / Day-of-Week match
		if !cs.matchesDay(y, m, d, locTime.Weekday(), domdowMode) {
			nextDayLocal := time.Date(y, m, d+1, 0, 0, 0, 0, loc)
			if nextDayLocal.UTC().After(curUTC) {
				curUTC = nextDayLocal.UTC()
			} else {
				curUTC = curUTC.Add(stepUnit)
			}
			continue
		}

		// 3. Check for a Spring-Forward DST gap at curUTC
		// A spring-forward transition occurs at curUTC if the immediately preceding
		// step had a smaller UTC offset, meaning a window of local wall-clock times
		// was jumped over at curUTC.
		prevUTC := curUTC.Add(-stepUnit)
		prevLocal := prevUTC.In(loc)
		_, prevOff := prevLocal.Zone()
		_, curOff := locTime.Zone()
		if curOff > prevOff && (dstPolicy == DSTSkipForwardRunOnce || dstPolicy == DSTRepeatFold) {
			if cs.matchesSkippedGap(prevLocal, locTime, curOff-prevOff, stepUnit, domdowMode) {
				return locTime, true
			}
		}

		// 4. Check Hour, Minute, Second match
		hr, min, sec := locTime.Clock()
		if !cs.hours[hr] {
			jump := time.Duration(60-min) * time.Minute
			if cs.hasSeconds {
				jump = time.Duration(59-min)*time.Minute + time.Duration(60-sec)*time.Second
			}
			if jump < stepUnit {
				jump = stepUnit
			}
			// If a zone offset transition occurs within jump, step by stepUnit so Step 3 catches the exact boundary.
			if _, nextOff := curUTC.Add(jump).In(loc).Zone(); nextOff != curOff {
				curUTC = curUTC.Add(stepUnit)
			} else {
				curUTC = curUTC.Add(jump)
			}
			continue
		}

		if !cs.minutes[min] {
			jump := stepUnit
			if cs.hasSeconds {
				jump = time.Duration(60-sec) * time.Second
			}
			curUTC = curUTC.Add(jump)
			continue
		}

		if !cs.seconds[sec] {
			curUTC = curUTC.Add(stepUnit)
			continue
		}

		// 5. We have a local wall-clock match! Check if this instant is the second
		// (repeated) pass of a Fall-Back DST fold.
		if dstPolicy != DSTRepeatFold && isRepeatedFoldInstant(curUTC, locTime, loc) {
			curUTC = curUTC.Add(stepUnit)
			continue
		}

		return locTime, true
	}

	return time.Time{}, false
}

func (cs *CronSchedule) matchesDay(year int, month time.Month, day int, wd time.Weekday, mode CronDOMDOWMode) bool {
	domMatch := cs.dom[day]
	if cs.domLastDay && day == daysInMonth(year, month) {
		domMatch = true
	}
	dowMatch := cs.dow[int(wd)]

	if cs.domRestricted && cs.dowRestricted {
		if mode == DOMDOWAnd {
			return domMatch && dowMatch
		}
		return domMatch || dowMatch
	}
	if cs.domRestricted {
		return domMatch
	}
	if cs.dowRestricted {
		return dowMatch
	}
	return true
}

func (cs *CronSchedule) matchesSkippedGap(prevLocal, curLocal time.Time, gapSeconds int, stepUnit time.Duration, domdowMode CronDOMDOWMode) bool {
	if gapSeconds <= 0 || gapSeconds > 4*3600 {
		return false
	}
	// Construct a zero-allocation synthetic wall-clock timeline in time.UTC starting at
	// prevLocal's wall clock and stepping by stepUnit across the skipped gapSeconds window.
	py, pm, pd := prevLocal.Date()
	phr, pmin, psec := prevLocal.Clock()
	base := time.Date(py, pm, pd, phr, pmin, psec, 0, time.UTC)
	steps := int(time.Duration(gapSeconds) * time.Second / stepUnit)

	for i := 1; i <= steps; i++ {
		cand := base.Add(time.Duration(i) * stepUnit)
		cy, cm, cd := cand.Date()
		chr, cmin, csec := cand.Clock()
		// Stop if synthetic wall clock has reached curLocal's wall clock
		if cy == curLocal.Year() && cm == curLocal.Month() && cd == curLocal.Day() &&
			chr == curLocal.Hour() && cmin == curLocal.Minute() && csec == curLocal.Second() {
			break
		}
		if !cs.months[int(cm)] {
			continue
		}
		if !cs.matchesDay(cy, cm, cd, cand.Weekday(), domdowMode) {
			continue
		}
		if cs.hours[chr] && cs.minutes[cmin] && cs.seconds[csec] {
			return true
		}
	}
	return false
}

// isRepeatedFoldInstant reports whether curUTC (with local representation locTime in loc)
// is the second occurrence of an ambiguous repeated local wall-clock time during a
// backward (fall-back) DST transition.
func isRepeatedFoldInstant(curUTC time.Time, locTime time.Time, loc *time.Location) bool {
	if loc == time.UTC {
		return false
	}
	_, curOff := locTime.Zone()
	// Check common backward transition deltas (30m, 1h, 2h) prior to curUTC.
	for _, delta := range []time.Duration{30 * time.Minute, time.Hour, 90 * time.Minute, 2 * time.Hour} {
		earlierUTC := curUTC.Add(-delta)
		earlierLocal := earlierUTC.In(loc)
		_, earlierOff := earlierLocal.Zone()
		if earlierOff > curOff &&
			earlierLocal.Year() == locTime.Year() &&
			earlierLocal.Month() == locTime.Month() &&
			earlierLocal.Day() == locTime.Day() &&
			earlierLocal.Hour() == locTime.Hour() &&
			earlierLocal.Minute() == locTime.Minute() &&
			earlierLocal.Second() == locTime.Second() {
			return true
		}
	}
	return false
}

func daysInMonth(year int, month time.Month) int {
	return time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
}
