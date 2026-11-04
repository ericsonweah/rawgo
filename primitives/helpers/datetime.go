package helpers

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

var (
	// ErrInvalidTimeRange is returned when a TimeRange start is after its end.
	ErrInvalidTimeRange = errors.New("helpers: time range start cannot be after end")
	// ErrInvalidDuration is returned when ParseHumanDuration encounters a malformed duration string.
	ErrInvalidDuration = errors.New("helpers: invalid human duration")
)

// StartOfDay returns 00:00:00.000000000 on t's calendar date in t's Location.
func StartOfDay(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
}

// EndOfDay returns 23:59:59.999999999 on t's calendar date in t's Location.
func EndOfDay(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 23, 59, 59, int(time.Second-time.Nanosecond), t.Location())
}

// StartOfWeek returns the start of the week containing t, anchored to weekStart (e.g., time.Monday).
func StartOfWeek(t time.Time, weekStart time.Weekday) time.Time {
	sod := StartOfDay(t)
	diff := (int(sod.Weekday()) - int(weekStart) + 7) % 7
	y, m, d := sod.Date()
	return time.Date(y, m, d-diff, 0, 0, 0, 0, t.Location())
}

// EndOfWeek returns the end of the week containing t, anchored to weekStart.
func EndOfWeek(t time.Time, weekStart time.Weekday) time.Time {
	sow := StartOfWeek(t, weekStart)
	y, m, d := sow.Date()
	return time.Date(y, m, d+6, 23, 59, 59, int(time.Second-time.Nanosecond), t.Location())
}

// StartOfMonth returns 00:00:00 on the first day of t's month in t's Location.
func StartOfMonth(t time.Time) time.Time {
	y, m, _ := t.Date()
	return time.Date(y, m, 1, 0, 0, 0, 0, t.Location())
}

// EndOfMonth returns 23:59:59.999999999 on the last day of t's month in t's Location.
func EndOfMonth(t time.Time) time.Time {
	y, m, _ := t.Date()
	return time.Date(y, m+1, 0, 23, 59, 59, int(time.Second-time.Nanosecond), t.Location())
}

// StartOfQuarter returns 00:00:00 on the first day of t's calendar quarter in t's Location.
func StartOfQuarter(t time.Time) time.Time {
	y, m, _ := t.Date()
	qStartMonth := time.Month(((int(m)-1)/3)*3 + 1)
	return time.Date(y, qStartMonth, 1, 0, 0, 0, 0, t.Location())
}

// EndOfQuarter returns 23:59:59.999999999 on the last day of t's calendar quarter in t's Location.
func EndOfQuarter(t time.Time) time.Time {
	y, m, _ := t.Date()
	qEndMonth := time.Month(((int(m)-1)/3)*3 + 3)
	return time.Date(y, qEndMonth+1, 0, 23, 59, 59, int(time.Second-time.Nanosecond), t.Location())
}

// StartOfYear returns 00:00:00 on January 1 of t's year in t's Location.
func StartOfYear(t time.Time) time.Time {
	return time.Date(t.Year(), time.January, 1, 0, 0, 0, 0, t.Location())
}

// EndOfYear returns 23:59:59.999999999 on December 31 of t's year in t's Location.
func EndOfYear(t time.Time) time.Time {
	return time.Date(t.Year(), time.December, 31, 23, 59, 59, int(time.Second-time.Nanosecond), t.Location())
}

// IsLeapYear reports whether year is a Gregorian leap year.
func IsLeapYear(year int) bool {
	return year%4 == 0 && (year%100 != 0 || year%400 == 0)
}

// DaysInMonth returns the number of days in the specified month of year.
func DaysInMonth(year int, month time.Month) int {
	return time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

// AddMonthsClamped adds months to t while clamping the day-of-month to the target month's
// maximum day (e.g., Jan 31 + 1 month -> Feb 28/29 instead of overflowing into March).
func AddMonthsClamped(t time.Time, months int) time.Time {
	y, m, d := t.Date()
	hr, min, sec := t.Clock()
	targetFirst := time.Date(y, m+time.Month(months), 1, hr, min, sec, t.Nanosecond(), t.Location())
	maxDay := DaysInMonth(targetFirst.Year(), targetFirst.Month())
	if d > maxDay {
		d = maxDay
	}
	return time.Date(targetFirst.Year(), targetFirst.Month(), d, hr, min, sec, t.Nanosecond(), t.Location())
}

// IsWeekend reports whether t falls on Saturday or Sunday.
func IsWeekend(t time.Time) bool {
	wd := t.Weekday()
	return wd == time.Saturday || wd == time.Sunday
}

// IsBusinessDay reports whether t is a Monday-Friday day that does not match any date in holidays.
func IsBusinessDay(t time.Time, holidays ...time.Time) bool {
	if IsWeekend(t) {
		return false
	}
	ty, tm, td := t.Date()
	for _, h := range holidays {
		hy, hm, hd := h.In(t.Location()).Date()
		if ty == hy && tm == hm && td == hd {
			return false
		}
	}
	return true
}

// AddBusinessDays advances (or rewinds if days < 0) t by the given number of business days,
// skipping weekends and any provided holidays while preserving time-of-day and Location.
func AddBusinessDays(t time.Time, days int, holidays ...time.Time) time.Time {
	if days == 0 {
		return t
	}
	step := 1
	remaining := days
	if days < 0 {
		step = -1
		remaining = -days
	}
	cur := t
	for remaining > 0 {
		cur = cur.AddDate(0, 0, step)
		if IsBusinessDay(cur, holidays...) {
			remaining--
		}
	}
	return cur
}

// BusinessDaysBetween returns the number of business days strictly between start and end dates.
func BusinessDaysBetween(start, end time.Time, holidays ...time.Time) int {
	neg := false
	s := StartOfDay(start)
	e := StartOfDay(end.In(start.Location()))
	if e.Before(s) {
		s, e = e, s
		neg = true
	}
	count := 0
	for cur := s; cur.Before(e); cur = cur.AddDate(0, 0, 1) {
		if IsBusinessDay(cur, holidays...) {
			count++
		}
	}
	if neg {
		return -count
	}
	return count
}

// AgeInYears calculates completed calendar years between birthDate and asOf.
func AgeInYears(birthDate, asOf time.Time) int {
	asOf = asOf.In(birthDate.Location())
	years := asOf.Year() - birthDate.Year()
	if asOf.Month() < birthDate.Month() || (asOf.Month() == birthDate.Month() && asOf.Day() < birthDate.Day()) {
		years--
	}
	return years
}

// TimeRange represents a closed-open or inclusive time interval [Start, End].
type TimeRange struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

// NewTimeRange creates a validated TimeRange where start <= end.
func NewTimeRange(start, end time.Time) (TimeRange, error) {
	if end.Before(start) {
		return TimeRange{}, ErrInvalidTimeRange
	}
	return TimeRange{Start: start, End: end}, nil
}

// Duration returns End.Sub(Start).
func (tr TimeRange) Duration() time.Duration {
	return tr.End.Sub(tr.Start)
}

// Contains reports whether t falls within [Start, End] inclusive.
func (tr TimeRange) Contains(t time.Time) bool {
	return !t.Before(tr.Start) && !t.After(tr.End)
}

// Overlaps reports whether tr and other share at least one instant.
func (tr TimeRange) Overlaps(other TimeRange) bool {
	return !tr.End.Before(other.Start) && !other.End.Before(tr.Start)
}

// Intersection returns the overlapping TimeRange between tr and other, if any.
func (tr TimeRange) Intersection(other TimeRange) (TimeRange, bool) {
	if !tr.Overlaps(other) {
		return TimeRange{}, false
	}
	s := tr.Start
	if other.Start.After(s) {
		s = other.Start
	}
	e := tr.End
	if other.End.Before(e) {
		e = other.End
	}
	return TimeRange{Start: s, End: e}, true
}

// SplitByDuration partitions tr into contiguous sub-intervals of at most step.
func (tr TimeRange) SplitByDuration(step time.Duration) []TimeRange {
	if step <= 0 || tr.Start.Equal(tr.End) {
		return []TimeRange{tr}
	}
	var out []TimeRange
	for cur := tr.Start; cur.Before(tr.End); {
		next := cur.Add(step)
		if next.After(tr.End) {
			next = tr.End
		}
		out = append(out, TimeRange{Start: cur, End: next})
		cur = next
	}
	return out
}

// ParseHumanDuration parses standard Go duration strings as well as days ("d") and weeks ("w"),
// such as "2w3d12h30m" or "-1d6h".
func ParseHumanDuration(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, ErrInvalidDuration
	}
	if !strings.ContainsAny(s, "dw") {
		d, err := time.ParseDuration(s)
		if err != nil {
			return 0, fmt.Errorf("%w: %v", ErrInvalidDuration, err)
		}
		return d, nil
	}

	neg := false
	if s[0] == '-' || s[0] == '+' {
		neg = s[0] == '-'
		s = s[1:]
	}
	if s == "" {
		return 0, ErrInvalidDuration
	}

	var total time.Duration
	for len(s) > 0 {
		i := 0
		for i < len(s) && ((s[i] >= '0' && s[i] <= '9') || s[i] == '.') {
			i++
		}
		if i == 0 || i == len(s) {
			return 0, ErrInvalidDuration
		}
		numStr := s[:i]
		s = s[i:]

		u := 0
		for u < len(s) && (s[u] < '0' || s[u] > '9') && s[u] != '.' {
			u++
		}
		unit := s[:u]
		s = s[u:]

		val, err := strconv.ParseFloat(numStr, 64)
		if err != nil {
			return 0, ErrInvalidDuration
		}
		var mult time.Duration
		switch unit {
		case "w":
			mult = 7 * 24 * time.Hour
		case "d":
			mult = 24 * time.Hour
		case "h":
			mult = time.Hour
		case "m":
			mult = time.Minute
		case "s":
			mult = time.Second
		case "ms":
			mult = time.Millisecond
		case "us", "µs":
			mult = time.Microsecond
		case "ns":
			mult = time.Nanosecond
		default:
			return 0, ErrInvalidDuration
		}
		total += time.Duration(val * float64(mult))
	}
	if neg {
		total = -total
	}
	return total, nil
}

// FormatHumanDuration formats d into a compact human-readable string using d/h/m/s/ms units.
func FormatHumanDuration(d time.Duration) string {
	if d == 0 {
		return "0s"
	}
	neg := d < 0
	if neg {
		d = -d
	}
	var parts []string
	days := d / (24 * time.Hour)
	d %= 24 * time.Hour
	if days > 0 {
		parts = append(parts, strconv.FormatInt(int64(days), 10)+"d")
	}
	hours := d / time.Hour
	d %= time.Hour
	if hours > 0 {
		parts = append(parts, strconv.FormatInt(int64(hours), 10)+"h")
	}
	mins := d / time.Minute
	d %= time.Minute
	if mins > 0 {
		parts = append(parts, strconv.FormatInt(int64(mins), 10)+"m")
	}
	secs := d / time.Second
	d %= time.Second
	if secs > 0 {
		parts = append(parts, strconv.FormatInt(int64(secs), 10)+"s")
	}
	ms := d / time.Millisecond
	if len(parts) == 0 && ms > 0 {
		parts = append(parts, strconv.FormatInt(int64(ms), 10)+"ms")
	}
	if len(parts) == 0 {
		parts = append(parts, d.String())
	}
	res := strings.Join(parts, " ")
	if neg {
		return "-" + res
	}
	return res
}

// RelativeTime formats t relative to ref (e.g., "just now", "5 minutes ago", "in 3 hours", "2 days ago").
func RelativeTime(t, ref time.Time) string {
	diff := t.Sub(ref)
	future := diff > 0
	if !future {
		diff = -diff
	}
	if diff < 5*time.Second {
		return "just now"
	}
	var label string
	switch {
	case diff < time.Minute:
		secs := int(diff / time.Second)
		label = fmt.Sprintf("%d seconds", secs)
	case diff < time.Hour:
		mins := int(diff / time.Minute)
		if mins == 1 {
			label = "1 minute"
		} else {
			label = fmt.Sprintf("%d minutes", mins)
		}
	case diff < 24*time.Hour:
		hrs := int(diff / time.Hour)
		if hrs == 1 {
			label = "1 hour"
		} else {
			label = fmt.Sprintf("%d hours", hrs)
		}
	default:
		days := int(diff / (24 * time.Hour))
		if days == 1 {
			label = "1 day"
		} else {
			label = fmt.Sprintf("%d days", days)
		}
	}
	if future {
		return "in " + label
	}
	return label + " ago"
}
