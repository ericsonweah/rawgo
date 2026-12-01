package booking

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	// ErrInvalidICS indicates malformed or truncated RFC 5545 iCalendar input.
	ErrInvalidICS = errors.New("booking: invalid RFC 5545 iCalendar payload")
	// ErrInvalidFeedToken indicates a forged, expired, or revoked subscription feed token.
	ErrInvalidFeedToken = errors.New("booking: invalid, expired, or revoked calendar feed token")
)

// ICSMethod enumerates RFC 5545 / RFC 5546 iTIP calendar methods.
type ICSMethod string

const (
	ICSMethodPublish ICSMethod = "PUBLISH"
	ICSMethodRequest ICSMethod = "REQUEST"
	ICSMethodCancel  ICSMethod = "CANCEL"
	ICSMethodReply   ICSMethod = "REPLY"
)

// ICSAttendee represents an RFC 5545 ATTENDEE property.
type ICSAttendee struct {
	Name     string `json:"name,omitempty"`
	Email    string `json:"email"`
	Role     string `json:"role,omitempty"`      // REQ-PARTICIPANT | OPT-PARTICIPANT | CHAIR
	PartStat string `json:"part_stat,omitempty"` // NEEDS-ACTION | ACCEPTED | DECLINED | TENTATIVE
	RSVP     bool   `json:"rsvp,omitempty"`
}

// ICSAlarm represents an RFC 5545 VALARM display reminder.
type ICSAlarm struct {
	TriggerBefore time.Duration `json:"trigger_before"`
	Description   string        `json:"description"`
}

// ICSEvent represents an RFC 5545 VEVENT component.
type ICSEvent struct {
	UID            string        `json:"uid"`
	Sequence       int           `json:"sequence"`
	DTStamp        time.Time     `json:"dtstamp"`
	StartUTC       time.Time     `json:"start_utc"`
	EndUTC         time.Time     `json:"end_utc"`
	AllDay         bool          `json:"all_day,omitempty"`
	TimeZone       string        `json:"timezone,omitempty"`
	Summary        string        `json:"summary"`
	Description    string        `json:"description,omitempty"`
	Location       string        `json:"location,omitempty"`
	URL            string        `json:"url,omitempty"`
	Status         string        `json:"status,omitempty"` // CONFIRMED | TENTATIVE | CANCELLED
	OrganizerName  string        `json:"organizer_name,omitempty"`
	OrganizerEmail string        `json:"organizer_email,omitempty"`
	Attendees      []ICSAttendee `json:"attendees,omitempty"`
	Categories     []string      `json:"categories,omitempty"`
	RRULE          string        `json:"rrule,omitempty"`
	ExDates        []string      `json:"exdates,omitempty"`
	RDates         []string      `json:"rdates,omitempty"`
	RecurrenceID   string        `json:"recurrence_id,omitempty"`
	Alarms         []ICSAlarm    `json:"alarms,omitempty"`
}

// TimeInterval represents a half-open UTC interval [StartUTC, EndUTC).
type TimeInterval struct {
	StartUTC time.Time `json:"start_utc"`
	EndUTC   time.Time `json:"end_utc"`
	Kind     string    `json:"kind,omitempty"` // BUSY | BUSY-UNAVAILABLE | BUSY-TENTATIVE
	Label    string    `json:"label,omitempty"`
}

// ICSFreeBusy represents an RFC 5545 VFREEBUSY component.
type ICSFreeBusy struct {
	UID            string         `json:"uid"`
	DTStamp        time.Time      `json:"dtstamp"`
	OrganizerEmail string         `json:"organizer_email,omitempty"`
	AttendeeEmail  string         `json:"attendee_email,omitempty"`
	StartUTC       time.Time      `json:"start_utc"`
	EndUTC         time.Time      `json:"end_utc"`
	BusyWindows    []TimeInterval `json:"busy_windows,omitempty"`
}

// ICSCalendar represents a complete RFC 5545 VCALENDAR stream.
type ICSCalendar struct {
	ProdID   string        `json:"prod_id"`
	Method   ICSMethod     `json:"method,omitempty"`
	CalName  string        `json:"cal_name,omitempty"`
	TimeZone string        `json:"timezone,omitempty"`
	Events   []ICSEvent    `json:"events,omitempty"`
	FreeBusy []ICSFreeBusy `json:"free_busy,omitempty"`
}

func escapeICSText(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, "\r\n", `\n`)
	s = strings.ReplaceAll(s, "\n", `\n`)
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.ReplaceAll(s, ";", `\;`)
	s = strings.ReplaceAll(s, ",", `\,`)
	return s
}

func unescapeICSText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			switch s[i] {
			case 'n', 'N':
				b.WriteByte('\n')
			case '\\':
				b.WriteByte('\\')
			case ';':
				b.WriteByte(';')
			case ',':
				b.WriteByte(',')
			default:
				b.WriteByte(s[i])
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func sanitizeICSParamValue(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == 0 {
			return -1
		}
		return r
	}, s)
	if strings.ContainsAny(s, ";:,") {
		return `"` + strings.ReplaceAll(s, `"`, `'`) + `"`
	}
	return s
}

// writeICSFoldedLine writes an RFC 5545 §3.1 content line folded at <= 75 octets on UTF-8 rune boundaries using CRLF + SPACE.
func writeICSFoldedLine(buf *bytes.Buffer, line string) {
	line = strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == 0 {
			return -1
		}
		return r
	}, line)
	if len(line) <= 75 {
		buf.WriteString(line)
		buf.WriteString("\r\n")
		return
	}
	first := true
	rem := line
	for len(rem) > 0 {
		limit := 75
		if !first {
			limit = 74 // Leading continuation space counts as 1 octet
		}
		if len(rem) <= limit {
			if !first {
				buf.WriteByte(' ')
			}
			buf.WriteString(rem)
			buf.WriteString("\r\n")
			break
		}
		cut := limit
		for cut > 0 && !utf8.RuneStart(rem[cut]) {
			cut--
		}
		if cut == 0 {
			cut = limit
		}
		if !first {
			buf.WriteByte(' ')
		}
		buf.WriteString(rem[:cut])
		buf.WriteString("\r\n")
		rem = rem[cut:]
		first = false
	}
}

func formatICSDuration(d time.Duration) string {
	neg := d < 0
	if neg {
		d = -d
	}
	secs := int64(d.Seconds())
	if secs == 0 {
		return "PT0S"
	}
	var b strings.Builder
	if neg {
		b.WriteByte('-')
	}
	b.WriteByte('P')
	days := secs / 86400
	secs %= 86400
	if days > 0 {
		fmt.Fprintf(&b, "%dD", days)
	}
	if secs > 0 {
		b.WriteByte('T')
		hrs := secs / 3600
		secs %= 3600
		mins := secs / 60
		secs %= 60
		if hrs > 0 {
			fmt.Fprintf(&b, "%dH", hrs)
		}
		if mins > 0 {
			fmt.Fprintf(&b, "%dM", mins)
		}
		if secs > 0 {
			fmt.Fprintf(&b, "%dS", secs)
		}
	}
	return b.String()
}

// SerializeICS renders an ICSCalendar into a standards-compliant RFC 5545 CRLF-delimited, 75-octet-folded byte stream.
func SerializeICS(cal ICSCalendar) []byte {
	var buf bytes.Buffer
	writeICSFoldedLine(&buf, "BEGIN:VCALENDAR")
	writeICSFoldedLine(&buf, "VERSION:2.0")
	prodID := strings.TrimSpace(cal.ProdID)
	if prodID == "" {
		prodID = "-//RawGo//Booking & Events OS v1.0//EN"
	}
	writeICSFoldedLine(&buf, "PRODID:"+escapeICSText(prodID))
	writeICSFoldedLine(&buf, "CALSCALE:GREGORIAN")
	if cal.Method != "" {
		writeICSFoldedLine(&buf, "METHOD:"+strings.ToUpper(strings.TrimSpace(string(cal.Method))))
	}
	if cal.CalName != "" {
		writeICSFoldedLine(&buf, "X-WR-CALNAME:"+escapeICSText(cal.CalName))
	}
	if cal.TimeZone != "" {
		writeICSFoldedLine(&buf, "X-WR-TIMEZONE:"+escapeICSText(cal.TimeZone))
	}

	nowUTC := time.Now().UTC()
	for _, ev := range cal.Events {
		writeICSFoldedLine(&buf, "BEGIN:VEVENT")
		uid := strings.TrimSpace(ev.UID)
		if uid == "" {
			uid = fmt.Sprintf("evt-%d@rawgo.booking", nowUTC.UnixNano())
		}
		writeICSFoldedLine(&buf, "UID:"+uid)
		stamp := ev.DTStamp
		if stamp.IsZero() {
			stamp = nowUTC
		}
		writeICSFoldedLine(&buf, "DTSTAMP:"+stamp.UTC().Format("20060102T150405Z"))
		if ev.Sequence >= 0 {
			writeICSFoldedLine(&buf, "SEQUENCE:"+strconv.Itoa(ev.Sequence))
		}

		if ev.AllDay {
			loc := time.UTC
			if ev.TimeZone != "" {
				if loaded, err := LoadStrictLocation(ev.TimeZone); err == nil {
					loc = loaded
				}
			}
			sLocal := ev.StartUTC.In(loc)
			eLocal := ev.EndUTC.In(loc)
			if !eLocal.After(sLocal) {
				eLocal = sLocal.AddDate(0, 0, 1)
			}
			writeICSFoldedLine(&buf, "DTSTART;VALUE=DATE:"+sLocal.Format("20060102"))
			writeICSFoldedLine(&buf, "DTEND;VALUE=DATE:"+eLocal.Format("20060102"))
		} else if ev.TimeZone != "" {
			if loc, err := LoadStrictLocation(ev.TimeZone); err == nil && loc != time.UTC {
				tzParam := sanitizeICSParamValue(ev.TimeZone)
				writeICSFoldedLine(&buf, fmt.Sprintf("DTSTART;TZID=%s:%s", tzParam, ev.StartUTC.In(loc).Format("20060102T150405")))
				writeICSFoldedLine(&buf, fmt.Sprintf("DTEND;TZID=%s:%s", tzParam, ev.EndUTC.In(loc).Format("20060102T150405")))
			} else {
				writeICSFoldedLine(&buf, "DTSTART:"+ev.StartUTC.UTC().Format("20060102T150405Z"))
				writeICSFoldedLine(&buf, "DTEND:"+ev.EndUTC.UTC().Format("20060102T150405Z"))
			}
		} else {
			writeICSFoldedLine(&buf, "DTSTART:"+ev.StartUTC.UTC().Format("20060102T150405Z"))
			writeICSFoldedLine(&buf, "DTEND:"+ev.EndUTC.UTC().Format("20060102T150405Z"))
		}

		if ev.RecurrenceID != "" {
			writeICSFoldedLine(&buf, "RECURRENCE-ID:"+strings.TrimSpace(ev.RecurrenceID))
		}
		if ev.Summary != "" {
			writeICSFoldedLine(&buf, "SUMMARY:"+escapeICSText(ev.Summary))
		}
		if ev.Description != "" {
			writeICSFoldedLine(&buf, "DESCRIPTION:"+escapeICSText(ev.Description))
		}
		if ev.Location != "" {
			writeICSFoldedLine(&buf, "LOCATION:"+escapeICSText(ev.Location))
		}
		if ev.URL != "" {
			writeICSFoldedLine(&buf, "URL:"+strings.TrimSpace(ev.URL))
		}
		status := strings.ToUpper(strings.TrimSpace(ev.Status))
		if status == "" {
			if cal.Method == ICSMethodCancel {
				status = "CANCELLED"
			} else {
				status = "CONFIRMED"
			}
		}
		writeICSFoldedLine(&buf, "STATUS:"+status)

		if ev.OrganizerEmail != "" {
			orgLine := "ORGANIZER"
			if ev.OrganizerName != "" {
				orgLine += ";CN=" + sanitizeICSParamValue(ev.OrganizerName)
			}
			orgLine += ":mailto:" + strings.TrimSpace(ev.OrganizerEmail)
			writeICSFoldedLine(&buf, orgLine)
		}
		for _, att := range ev.Attendees {
			if strings.TrimSpace(att.Email) == "" {
				continue
			}
			var params []string
			role := strings.ToUpper(strings.TrimSpace(att.Role))
			if role == "" {
				role = "REQ-PARTICIPANT"
			}
			params = append(params, "ROLE="+role)
			ps := strings.ToUpper(strings.TrimSpace(att.PartStat))
			if ps == "" {
				ps = "NEEDS-ACTION"
			}
			params = append(params, "PARTSTAT="+ps)
			if att.RSVP {
				params = append(params, "RSVP=TRUE")
			}
			if att.Name != "" {
				params = append(params, "CN="+sanitizeICSParamValue(att.Name))
			}
			writeICSFoldedLine(&buf, "ATTENDEE;"+strings.Join(params, ";")+":mailto:"+strings.TrimSpace(att.Email))
		}
		if len(ev.Categories) > 0 {
			escapedCats := make([]string, 0, len(ev.Categories))
			for _, c := range ev.Categories {
				if strings.TrimSpace(c) != "" {
					escapedCats = append(escapedCats, escapeICSText(strings.TrimSpace(c)))
				}
			}
			if len(escapedCats) > 0 {
				writeICSFoldedLine(&buf, "CATEGORIES:"+strings.Join(escapedCats, ","))
			}
		}
		if rrule := strings.TrimPrefix(strings.TrimSpace(ev.RRULE), "RRULE:"); rrule != "" {
			writeICSFoldedLine(&buf, "RRULE:"+rrule)
		}
		for _, ex := range ev.ExDates {
			if strings.TrimSpace(ex) != "" {
				writeICSFoldedLine(&buf, "EXDATE:"+strings.TrimSpace(ex))
			}
		}
		for _, rd := range ev.RDates {
			if strings.TrimSpace(rd) != "" {
				writeICSFoldedLine(&buf, "RDATE:"+strings.TrimSpace(rd))
			}
		}
		for _, al := range ev.Alarms {
			dur := al.TriggerBefore
			if dur <= 0 {
				dur = 15 * time.Minute
			}
			desc := al.Description
			if desc == "" {
				desc = "Reminder: " + ev.Summary
			}
			writeICSFoldedLine(&buf, "BEGIN:VALARM")
			writeICSFoldedLine(&buf, "ACTION:DISPLAY")
			writeICSFoldedLine(&buf, "TRIGGER:"+formatICSDuration(-dur))
			writeICSFoldedLine(&buf, "DESCRIPTION:"+escapeICSText(desc))
			writeICSFoldedLine(&buf, "END:VALARM")
		}
		writeICSFoldedLine(&buf, "END:VEVENT")
	}

	for _, fb := range cal.FreeBusy {
		writeICSFoldedLine(&buf, "BEGIN:VFREEBUSY")
		uid := strings.TrimSpace(fb.UID)
		if uid == "" {
			uid = fmt.Sprintf("fb-%d@rawgo.booking", nowUTC.UnixNano())
		}
		writeICSFoldedLine(&buf, "UID:"+uid)
		stamp := fb.DTStamp
		if stamp.IsZero() {
			stamp = nowUTC
		}
		writeICSFoldedLine(&buf, "DTSTAMP:"+stamp.UTC().Format("20060102T150405Z"))
		if !fb.StartUTC.IsZero() {
			writeICSFoldedLine(&buf, "DTSTART:"+fb.StartUTC.UTC().Format("20060102T150405Z"))
		}
		if !fb.EndUTC.IsZero() {
			writeICSFoldedLine(&buf, "DTEND:"+fb.EndUTC.UTC().Format("20060102T150405Z"))
		}
		if fb.OrganizerEmail != "" {
			writeICSFoldedLine(&buf, "ORGANIZER:mailto:"+strings.TrimSpace(fb.OrganizerEmail))
		}
		if fb.AttendeeEmail != "" {
			writeICSFoldedLine(&buf, "ATTENDEE:mailto:"+strings.TrimSpace(fb.AttendeeEmail))
		}
		for _, bw := range fb.BusyWindows {
			if !bw.EndUTC.After(bw.StartUTC) {
				continue
			}
			fbType := strings.ToUpper(strings.TrimSpace(bw.Kind))
			if fbType == "" {
				fbType = "BUSY"
			}
			writeICSFoldedLine(&buf, fmt.Sprintf("FREEBUSY;FBTYPE=%s:%s/%s",
				fbType,
				bw.StartUTC.UTC().Format("20060102T150405Z"),
				bw.EndUTC.UTC().Format("20060102T150405Z")))
		}
		writeICSFoldedLine(&buf, "END:VFREEBUSY")
	}

	writeICSFoldedLine(&buf, "END:VCALENDAR")
	return buf.Bytes()
}

// ComputeICSETag computes a strong RFC 9110 SHA-256 ETag over an iCalendar byte stream.
func ComputeICSETag(icsBytes []byte) string {
	sum := sha256.Sum256(icsBytes)
	return `"` + hex.EncodeToString(sum[:16]) + `"`
}

func unfoldICSLines(raw string) []string {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	rawLines := strings.Split(normalized, "\n")
	var out []string
	for _, l := range rawLines {
		if len(l) > 0 && (l[0] == ' ' || l[0] == '\t') {
			if len(out) > 0 {
				out[len(out)-1] += l[1:]
			}
			continue
		}
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return out
}

func splitICSProperty(line string) (name string, params map[string]string, value string, ok bool) {
	// Respect quoted parameter values when splitting on ':'
	inQuote := false
	colonIdx := -1
	for i := 0; i < len(line); i++ {
		if line[i] == '"' {
			inQuote = !inQuote
		} else if line[i] == ':' && !inQuote {
			colonIdx = i
			break
		}
	}
	if colonIdx <= 0 {
		return "", nil, "", false
	}
	head := line[:colonIdx]
	value = line[colonIdx+1:]
	params = make(map[string]string)

	var headParts []string
	start := 0
	inQuote = false
	for i := 0; i < len(head); i++ {
		if head[i] == '"' {
			inQuote = !inQuote
		} else if head[i] == ';' && !inQuote {
			headParts = append(headParts, head[start:i])
			start = i + 1
		}
	}
	headParts = append(headParts, head[start:])
	name = strings.ToUpper(strings.TrimSpace(headParts[0]))
	for _, p := range headParts[1:] {
		kv := strings.SplitN(p, "=", 2)
		if len(kv) == 2 {
			pk := strings.ToUpper(strings.TrimSpace(kv[0]))
			pv := strings.Trim(strings.TrimSpace(kv[1]), `"`)
			params[pk] = pv
		}
	}
	return name, params, value, true
}

func stripMailto(v string) string {
	s := strings.TrimSpace(v)
	if len(s) >= 7 && strings.EqualFold(s[:7], "mailto:") {
		return strings.TrimSpace(s[7:])
	}
	return s
}

func parseICSTriggerDuration(raw string) time.Duration {
	s := strings.ToUpper(strings.TrimSpace(raw))
	s = strings.TrimPrefix(s, "-")
	s = strings.TrimPrefix(s, "+")
	s = strings.TrimPrefix(s, "P")
	var total time.Duration
	inTime := false
	numBuf := ""
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch == 'T' {
			inTime = true
			continue
		}
		if ch >= '0' && ch <= '9' {
			numBuf += string(ch)
			continue
		}
		n, _ := strconv.Atoi(numBuf)
		numBuf = ""
		switch ch {
		case 'W':
			total += time.Duration(n) * 7 * 24 * time.Hour
		case 'D':
			total += time.Duration(n) * 24 * time.Hour
		case 'H':
			total += time.Duration(n) * time.Hour
		case 'M':
			if inTime {
				total += time.Duration(n) * time.Minute
			}
		case 'S':
			total += time.Duration(n) * time.Second
		}
	}
	return total
}

// ParseICS parses an RFC 5545 VCALENDAR payload (VEVENT, VFREEBUSY, VALARM, METHOD).
func ParseICS(raw []byte) (ICSCalendar, error) {
	lines := unfoldICSLines(string(raw))
	if len(lines) == 0 {
		return ICSCalendar{}, ErrInvalidICS
	}
	var cal ICSCalendar
	inCalendar := false
	inEvent := false
	inAlarm := false
	inFreeBusy := false
	var curEv ICSEvent
	var curAlarm ICSAlarm
	var curFB ICSFreeBusy

	for _, line := range lines {
		prop, params, val, ok := splitICSProperty(line)
		if !ok {
			continue
		}
		if prop == "BEGIN" {
			switch strings.ToUpper(strings.TrimSpace(val)) {
			case "VCALENDAR":
				inCalendar = true
			case "VEVENT":
				inEvent = true
				curEv = ICSEvent{TimeZone: cal.TimeZone}
			case "VALARM":
				if inEvent {
					inAlarm = true
					curAlarm = ICSAlarm{}
				}
			case "VFREEBUSY":
				inFreeBusy = true
				curFB = ICSFreeBusy{}
			}
			continue
		}
		if prop == "END" {
			switch strings.ToUpper(strings.TrimSpace(val)) {
			case "VALARM":
				if inAlarm {
					curEv.Alarms = append(curEv.Alarms, curAlarm)
					inAlarm = false
				}
			case "VEVENT":
				if inEvent {
					if !curEv.EndUTC.After(curEv.StartUTC) && !curEv.StartUTC.IsZero() {
						if curEv.AllDay {
							curEv.EndUTC = curEv.StartUTC.Add(24 * time.Hour)
						} else {
							curEv.EndUTC = curEv.StartUTC.Add(30 * time.Minute)
						}
					}
					cal.Events = append(cal.Events, curEv)
					inEvent = false
				}
			case "VFREEBUSY":
				if inFreeBusy {
					cal.FreeBusy = append(cal.FreeBusy, curFB)
					inFreeBusy = false
				}
			case "VCALENDAR":
				inCalendar = false
			}
			continue
		}
		if !inCalendar {
			continue
		}
		if inAlarm {
			switch prop {
			case "TRIGGER":
				curAlarm.TriggerBefore = parseICSTriggerDuration(val)
			case "DESCRIPTION":
				curAlarm.Description = unescapeICSText(val)
			}
			continue
		}
		if inEvent {
			switch prop {
			case "UID":
				curEv.UID = strings.TrimSpace(val)
			case "SEQUENCE":
				curEv.Sequence, _ = strconv.Atoi(strings.TrimSpace(val))
			case "DTSTAMP":
				if t, _, err := parseICSDateTimeValue(val, time.UTC); err == nil {
					curEv.DTStamp = t.UTC()
				}
			case "DTSTART":
				loc := time.UTC
				if tz := params["TZID"]; tz != "" {
					curEv.TimeZone = tz
					if l, err := LoadStrictLocation(tz); err == nil {
						loc = l
					}
				}
				if strings.EqualFold(params["VALUE"], "DATE") || (len(strings.TrimSpace(val)) == 8 && !strings.Contains(val, "T")) {
					curEv.AllDay = true
					if t, err := time.ParseInLocation("20060102", strings.TrimSpace(val), loc); err == nil {
						curEv.StartUTC = t.UTC()
					}
				} else if t, _, err := parseICSDateTimeValue(val, loc); err == nil {
					curEv.StartUTC = t.UTC()
				}
			case "DTEND":
				loc := time.UTC
				if tz := params["TZID"]; tz != "" {
					if l, err := LoadStrictLocation(tz); err == nil {
						loc = l
					}
				} else if curEv.TimeZone != "" {
					if l, err := LoadStrictLocation(curEv.TimeZone); err == nil {
						loc = l
					}
				}
				if strings.EqualFold(params["VALUE"], "DATE") || (len(strings.TrimSpace(val)) == 8 && !strings.Contains(val, "T")) {
					if t, err := time.ParseInLocation("20060102", strings.TrimSpace(val), loc); err == nil {
						curEv.EndUTC = t.UTC()
					}
				} else if t, _, err := parseICSDateTimeValue(val, loc); err == nil {
					curEv.EndUTC = t.UTC()
				}
			case "RECURRENCE-ID":
				curEv.RecurrenceID = strings.TrimSpace(val)
			case "SUMMARY":
				curEv.Summary = unescapeICSText(val)
			case "DESCRIPTION":
				curEv.Description = unescapeICSText(val)
			case "LOCATION":
				curEv.Location = unescapeICSText(val)
			case "URL":
				curEv.URL = strings.TrimSpace(val)
			case "STATUS":
				curEv.Status = strings.ToUpper(strings.TrimSpace(val))
			case "ORGANIZER":
				curEv.OrganizerEmail = stripMailto(val)
				curEv.OrganizerName = params["CN"]
			case "ATTENDEE":
				curEv.Attendees = append(curEv.Attendees, ICSAttendee{
					Name:     params["CN"],
					Email:    stripMailto(val),
					Role:     params["ROLE"],
					PartStat: params["PARTSTAT"],
					RSVP:     strings.EqualFold(params["RSVP"], "TRUE"),
				})
			case "CATEGORIES":
				for _, c := range strings.Split(val, ",") {
					if uc := strings.TrimSpace(unescapeICSText(c)); uc != "" {
						curEv.Categories = append(curEv.Categories, uc)
					}
				}
			case "RRULE":
				curEv.RRULE = strings.TrimSpace(val)
			case "EXDATE":
				for _, part := range strings.Split(val, ",") {
					if strings.TrimSpace(part) != "" {
						curEv.ExDates = append(curEv.ExDates, strings.TrimSpace(part))
					}
				}
			case "RDATE":
				for _, part := range strings.Split(val, ",") {
					if strings.TrimSpace(part) != "" {
						curEv.RDates = append(curEv.RDates, strings.TrimSpace(part))
					}
				}
			}
			continue
		}
		if inFreeBusy {
			switch prop {
			case "UID":
				curFB.UID = strings.TrimSpace(val)
			case "DTSTAMP":
				if t, _, err := parseICSDateTimeValue(val, time.UTC); err == nil {
					curFB.DTStamp = t.UTC()
				}
			case "DTSTART":
				if t, _, err := parseICSDateTimeValue(val, time.UTC); err == nil {
					curFB.StartUTC = t.UTC()
				}
			case "DTEND":
				if t, _, err := parseICSDateTimeValue(val, time.UTC); err == nil {
					curFB.EndUTC = t.UTC()
				}
			case "ORGANIZER":
				curFB.OrganizerEmail = stripMailto(val)
			case "ATTENDEE":
				curFB.AttendeeEmail = stripMailto(val)
			case "FREEBUSY":
				fbKind := params["FBTYPE"]
				if fbKind == "" {
					fbKind = "BUSY"
				}
				for _, pair := range strings.Split(val, ",") {
					se := strings.SplitN(strings.TrimSpace(pair), "/", 2)
					if len(se) != 2 {
						continue
					}
					st, _, err1 := parseICSDateTimeValue(se[0], time.UTC)
					et, _, err2 := parseICSDateTimeValue(se[1], time.UTC)
					if err1 == nil && err2 == nil && et.After(st) {
						curFB.BusyWindows = append(curFB.BusyWindows, TimeInterval{
							StartUTC: st.UTC(),
							EndUTC:   et.UTC(),
							Kind:     fbKind,
						})
					}
				}
			}
			continue
		}

		// Top-level VCALENDAR properties
		switch prop {
		case "PRODID":
			cal.ProdID = unescapeICSText(val)
		case "METHOD":
			cal.Method = ICSMethod(strings.ToUpper(strings.TrimSpace(val)))
		case "X-WR-CALNAME":
			cal.CalName = unescapeICSText(val)
		case "X-WR-TIMEZONE":
			cal.TimeZone = unescapeICSText(val)
		}
	}

	if cal.ProdID == "" && len(cal.Events) == 0 && len(cal.FreeBusy) == 0 {
		return ICSCalendar{}, ErrInvalidICS
	}
	return cal, nil
}

// ============================================================================
// Signed, Revocable webcal:// / .ics Subscription Feeds & CalDAV Bridge
// ============================================================================

// SubscriptionFeedClaims represents the HMAC-signed claims inside a revocable webcal/.ics feed URL.
type SubscriptionFeedClaims struct {
	FeedID      string `json:"fid"`
	Scope       string `json:"scp"` // staff | resource | customer | category | public
	TargetID    string `json:"tid"`
	TenantID    string `json:"ten,omitempty"`
	Epoch       int64  `json:"epc"`
	ExpiresUnix int64  `json:"exp,omitempty"`
}

// SignSubscriptionFeedToken issues a URL-safe HMAC-SHA256 signed subscription token.
func SignSubscriptionFeedToken(secret []byte, claims SubscriptionFeedClaims) (string, error) {
	if len(secret) == 0 {
		return "", errors.New("booking: non-empty signing secret required")
	}
	raw, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("rawgo-ics-feed-v1|"))
	mac.Write([]byte(payload))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return payload + "." + sig, nil
}

// VerifySubscriptionFeedToken verifies an HMAC-SHA256 subscription token against secret, clock now, and revocation check.
func VerifySubscriptionFeedToken(secret []byte, token string, now time.Time, isRevoked func(SubscriptionFeedClaims) bool) (SubscriptionFeedClaims, error) {
	if len(secret) == 0 {
		return SubscriptionFeedClaims{}, ErrInvalidFeedToken
	}
	token = strings.TrimSuffix(strings.TrimSpace(token), ".ics")
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return SubscriptionFeedClaims{}, ErrInvalidFeedToken
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("rawgo-ics-feed-v1|"))
	mac.Write([]byte(parts[0]))
	wantSig := mac.Sum(nil)
	gotSig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || !hmac.Equal(gotSig, wantSig) {
		return SubscriptionFeedClaims{}, ErrInvalidFeedToken
	}
	rawJSON, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return SubscriptionFeedClaims{}, ErrInvalidFeedToken
	}
	var claims SubscriptionFeedClaims
	if err := json.Unmarshal(rawJSON, &claims); err != nil {
		return SubscriptionFeedClaims{}, ErrInvalidFeedToken
	}
	if claims.ExpiresUnix > 0 && now.UTC().Unix() > claims.ExpiresUnix {
		return SubscriptionFeedClaims{}, ErrInvalidFeedToken
	}
	if isRevoked != nil && isRevoked(claims) {
		return SubscriptionFeedClaims{}, ErrInvalidFeedToken
	}
	return claims, nil
}

// ExternalBusyProvider allows plugging external calendar adapters (CalDAV, iCal URLs, Exchange/Google bridges)
// into slot availability computation without introducing third-party dependencies.
type ExternalBusyProvider interface {
	FetchBusyIntervals(ctx context.Context, tenantID, providerID string, windowStartUTC, windowEndUTC time.Time) ([]TimeInterval, error)
}

// ExternalBusyProviderFunc adapts a function to ExternalBusyProvider.
type ExternalBusyProviderFunc func(ctx context.Context, tenantID, providerID string, windowStartUTC, windowEndUTC time.Time) ([]TimeInterval, error)

func (fn ExternalBusyProviderFunc) FetchBusyIntervals(ctx context.Context, tenantID, providerID string, windowStartUTC, windowEndUTC time.Time) ([]TimeInterval, error) {
	return fn(ctx, tenantID, providerID, windowStartUTC, windowEndUTC)
}

// MergeTimeIntervals coalesces overlapping or adjacent UTC intervals into a minimal sorted slice.
func MergeTimeIntervals(in []TimeInterval) []TimeInterval {
	valid := make([]TimeInterval, 0, len(in))
	for _, iv := range in {
		if iv.EndUTC.After(iv.StartUTC) {
			valid = append(valid, TimeInterval{
				StartUTC: iv.StartUTC.UTC(),
				EndUTC:   iv.EndUTC.UTC(),
				Kind:     iv.Kind,
				Label:    iv.Label,
			})
		}
	}
	if len(valid) <= 1 {
		return valid
	}
	sort.Slice(valid, func(i, j int) bool {
		if !valid[i].StartUTC.Equal(valid[j].StartUTC) {
			return valid[i].StartUTC.Before(valid[j].StartUTC)
		}
		return valid[i].EndUTC.Before(valid[j].EndUTC)
	})
	merged := []TimeInterval{valid[0]}
	for _, cur := range valid[1:] {
		last := &merged[len(merged)-1]
		if !cur.StartUTC.After(last.EndUTC) {
			if cur.EndUTC.After(last.EndUTC) {
				last.EndUTC = cur.EndUTC
			}
		} else {
			merged = append(merged, cur)
		}
	}
	return merged
}

// ParseCalDAVTimeRange extracts start/end UTC bounds from an RFC 4791 CalDAV REPORT XML body
// (<C:time-range start="20261101T000000Z" end="20261201T000000Z"/>), defaulting to [now-7d, now+90d].
func ParseCalDAVTimeRange(xmlBody []byte, now time.Time) (startUTC, endUTC time.Time, isFreeBusy bool) {
	s := string(xmlBody)
	low := strings.ToLower(s)
	isFreeBusy = strings.Contains(low, "free-busy-query")
	startUTC = now.UTC().AddDate(0, 0, -7)
	endUTC = now.UTC().AddDate(0, 0, 90)

	extractAttr := func(attr string) string {
		idx := strings.Index(low, attr+`="`)
		if idx < 0 {
			return ""
		}
		rest := s[idx+len(attr)+2:]
		endQ := strings.IndexByte(rest, '"')
		if endQ < 0 {
			return ""
		}
		return rest[:endQ]
	}
	if stRaw := extractAttr("start"); stRaw != "" {
		if t, _, err := parseICSDateTimeValue(stRaw, time.UTC); err == nil {
			startUTC = t.UTC()
		}
	}
	if etRaw := extractAttr("end"); etRaw != "" {
		if t, _, err := parseICSDateTimeValue(etRaw, time.UTC); err == nil {
			endUTC = t.UTC()
		}
	}
	if !endUTC.After(startUTC) {
		endUTC = startUTC.Add(30 * 24 * time.Hour)
	}
	return startUTC, endUTC, isFreeBusy
}

func escapeXMLText(s string) string {
	r := strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		`"`, "&quot;",
		"'", "&apos;",
	)
	return r.Replace(s)
}

// RenderCalDAVMultiStatusXML formats RFC 4791 207 Multi-Status XML responses for calendar-query REPORTs.
func RenderCalDAVMultiStatusXML(collectionHref string, events []ICSEvent, calMeta ICSCalendar) []byte {
	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0" encoding="utf-8"?>` + "\n")
	b.WriteString(`<D:multistatus xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">` + "\n")
	baseHref := strings.TrimRight(collectionHref, "/")
	for _, ev := range events {
		singleCal := ICSCalendar{
			ProdID:   calMeta.ProdID,
			TimeZone: calMeta.TimeZone,
			Events:   []ICSEvent{ev},
		}
		icsRaw := SerializeICS(singleCal)
		etag := ComputeICSETag(icsRaw)
		href := fmt.Sprintf("%s/%s.ics", baseHref, escapeXMLText(ev.UID))
		b.WriteString("  <D:response>\n")
		b.WriteString("    <D:href>" + href + "</D:href>\n")
		b.WriteString("    <D:propstat>\n")
		b.WriteString("      <D:prop>\n")
		b.WriteString("        <D:getetag>" + escapeXMLText(etag) + "</D:getetag>\n")
		b.WriteString("        <C:calendar-data>" + escapeXMLText(string(icsRaw)) + "</C:calendar-data>\n")
		b.WriteString("      </D:prop>\n")
		b.WriteString("      <D:status>HTTP/1.1 200 OK</D:status>\n")
		b.WriteString("    </D:propstat>\n")
		b.WriteString("  </D:response>\n")
	}
	b.WriteString("</D:multistatus>\n")
	return b.Bytes()
}

// WriteICSResponseWithETag writes an iCalendar HTTP response with strong ETag / 304 Not Modified handling.
func WriteICSResponseWithETag(w http.ResponseWriter, r *http.Request, filename string, icsBytes []byte) {
	etag := ComputeICSETag(icsBytes)
	w.Header().Set("ETag", etag)
	w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
	w.Header().Set("Cache-Control", "private, max-age=0, must-revalidate")
	if filename != "" {
		cleanName := strings.Map(func(ch rune) rune {
			if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '-' || ch == '_' || ch == '.' {
				return ch
			}
			return '-'
		}, filename)
		w.Header().Set("Content-Disposition", fmt.Sprintf(`inline; filename="%s"`, cleanName))
	}
	if inm := strings.TrimSpace(r.Header.Get("If-None-Match")); inm != "" {
		for _, cand := range strings.Split(inm, ",") {
			if strings.TrimPrefix(strings.TrimSpace(cand), "W/") == etag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
	}
	if slices.Contains([]string{http.MethodHead}, r.Method) {
		w.WriteHeader(http.StatusOK)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(icsBytes)
}
