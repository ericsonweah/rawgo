package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// ACFMoneyValue stores an exact minor-unit monetary value (e.g., cents) and ISO-4217 currency code
// with zero floating-point rounding drift.
type ACFMoneyValue struct {
	AmountMinor int64  `json:"amount_minor"`
	Currency    string `json:"currency"`
	Formatted   string `json:"formatted,omitempty"`
}

// ACFDateRangeValue stores a validated start/end date or datetime span.
type ACFDateRangeValue struct {
	Start    string `json:"start"`
	End      string `json:"end"`
	Timezone string `json:"timezone,omitempty"`
}

// ACFDurationValue stores an exact duration in seconds alongside ISO-8601 and human representations.
type ACFDurationValue struct {
	Seconds int64  `json:"seconds"`
	ISO8601 string `json:"iso8601"`
	Human   string `json:"human,omitempty"`
}

// ACFGeoPointValue stores validated WGS84 coordinates, zoom, bounds, and GeoJSON output.
type ACFGeoPointValue struct {
	Lat    float64     `json:"lat"`
	Lng    float64     `json:"lng"`
	Zoom   int         `json:"zoom,omitempty"`
	Label  string      `json:"label,omitempty"`
	Bounds *[4]float64 `json:"bounds,omitempty"` // [south, west, north, east]
}

// GeoJSON returns an RFC 7946 GeoJSON Point object `[lng, lat]`.
func (g ACFGeoPointValue) GeoJSON() map[string]any {
	return map[string]any{
		"type":        "Point",
		"coordinates": []float64{g.Lng, g.Lat},
	}
}

// ACFKeyValuePair represents one ordered key/value entry in an ACFKeyValue field.
type ACFKeyValuePair struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// ACFMatrixTableValue stores typed column headers and rectangular row cells.
type ACFMatrixTableValue struct {
	Headers []string   `json:"headers"`
	Rows    [][]string `json:"rows"`
}

// ACFColorTokenValue represents a design-system color token synced with V6 theme.json and WCAG contrast metadata.
type ACFColorTokenValue struct {
	Token         string  `json:"token"`                    // e.g. "primary", "surface", or "custom"
	Hex           string  `json:"hex"`                      // e.g. "#2271b1"
	CSSVar        string  `json:"css_var,omitempty"`        // e.g. "var(--wp--preset--color--primary)"
	ContrastRatio float64 `json:"contrast_ratio,omitempty"` // vs. active theme BackgroundColor
	WCAGLevel     string  `json:"wcag_level,omitempty"`     // AAA | AA | AA-Large | Low
}

var iso4217Exponents = map[string]int{
	"USD": 2, "EUR": 2, "GBP": 2, "CAD": 2, "AUD": 2, "CHF": 2, "CNY": 2, "INR": 2, "BRL": 2, "MXN": 2, "SGD": 2, "HKD": 2, "NZD": 2, "SEK": 2, "NOK": 2, "DKK": 2, "PLN": 2, "ZAR": 2, "AED": 2, "SAR": 2,
	"JPY": 0, "KRW": 0, "VND": 0, "CLP": 0, "ISK": 0,
	"BHD": 3, "KWD": 3, "OMR": 3, "JOD": 3, "TND": 3,
}

var currencySymbols = map[string]string{
	"USD": "$", "EUR": "€", "GBP": "£", "JPY": "¥", "CAD": "CA$", "AUD": "A$", "CHF": "CHF ", "INR": "₹", "BRL": "R$",
}

func currencyMinorExponent(code string) (int, bool) {
	c := strings.ToUpper(strings.TrimSpace(code))
	if exp, ok := iso4217Exponents[c]; ok {
		return exp, true
	}
	if len(c) == 3 && c[0] >= 'A' && c[0] <= 'Z' && c[1] >= 'A' && c[1] <= 'Z' && c[2] >= 'A' && c[2] <= 'Z' {
		return 2, true
	}
	return 2, false
}

// FormatMoneyMinorUnits formats integer minor units into a deterministic decimal currency string without float math.
func FormatMoneyMinorUnits(minor int64, currency string) string {
	cur := strings.ToUpper(strings.TrimSpace(currency))
	if cur == "" {
		cur = "USD"
	}
	exp, _ := currencyMinorExponent(cur)
	neg := minor < 0
	absVal := minor
	if neg {
		absVal = -absVal
	}
	sym := currencySymbols[cur]
	if sym == "" {
		sym = cur + " "
	}
	var numStr string
	if exp == 0 {
		numStr = strconv.FormatInt(absVal, 10)
	} else {
		pow := int64(1)
		for i := 0; i < exp; i++ {
			pow *= 10
		}
		whole := absVal / pow
		frac := absVal % pow
		numStr = fmt.Sprintf("%d.%0*d", whole, exp, frac)
	}
	if neg {
		return "-" + sym + numStr
	}
	return sym + numStr
}

// ParseMoneyMinorUnits parses structured `{amount_minor, currency}` or exact decimal strings (`"129.99"`, `"USD 49.50"`)
// using integer string arithmetic so floating-point precision drift never occurs.
func ParseMoneyMinorUnits(raw any, defaultCurrency string, allowedCurrencies []string) (ACFMoneyValue, error) {
	defCur := strings.ToUpper(strings.TrimSpace(defaultCurrency))
	if defCur == "" {
		defCur = "USD"
	}
	if m, ok := raw.(ACFMoneyValue); ok {
		if m.Currency == "" {
			m.Currency = defCur
		}
		m.Currency = strings.ToUpper(strings.TrimSpace(m.Currency))
		if _, valid := currencyMinorExponent(m.Currency); !valid {
			return ACFMoneyValue{}, fmt.Errorf("invalid ISO-4217 currency %q", m.Currency)
		}
		if len(allowedCurrencies) > 0 && !containsFold(allowedCurrencies, m.Currency) {
			return ACFMoneyValue{}, fmt.Errorf("currency %q is not in allowed list", m.Currency)
		}
		m.Formatted = FormatMoneyMinorUnits(m.AmountMinor, m.Currency)
		return m, nil
	}

	mAny := decodeMapAny(raw)
	if len(mAny) > 0 {
		cur := strings.ToUpper(strings.TrimSpace(strOrEmpty(mAny["currency"])))
		if cur == "" {
			cur = defCur
		}
		if _, valid := currencyMinorExponent(cur); !valid {
			return ACFMoneyValue{}, fmt.Errorf("invalid ISO-4217 currency %q", cur)
		}
		if len(allowedCurrencies) > 0 && !containsFold(allowedCurrencies, cur) {
			return ACFMoneyValue{}, fmt.Errorf("currency %q is not in allowed list", cur)
		}
		if mAny["amount_minor"] != nil && strOrEmpty(mAny["amount_minor"]) != "" {
			minor, err := parseStrictInt64(mAny["amount_minor"])
			if err != nil {
				return ACFMoneyValue{}, fmt.Errorf("amount_minor must be an integer: %w", err)
			}
			return ACFMoneyValue{AmountMinor: minor, Currency: cur, Formatted: FormatMoneyMinorUnits(minor, cur)}, nil
		}
		if mAny["amount"] != nil {
			minor, err := parseDecimalStringToMinor(fmt.Sprint(mAny["amount"]), cur)
			if err != nil {
				return ACFMoneyValue{}, err
			}
			return ACFMoneyValue{AmountMinor: minor, Currency: cur, Formatted: FormatMoneyMinorUnits(minor, cur)}, nil
		}
	}

	s := strings.TrimSpace(fmt.Sprint(raw))
	cur := defCur
	// Support optional leading/trailing 3-letter ISO currency code e.g. "EUR 49.95" or "49.95 GBP"
	fields := strings.Fields(s)
	if len(fields) == 2 {
		if len(fields[0]) == 3 && isAlphaASCII(fields[0]) {
			cur = strings.ToUpper(fields[0])
			s = fields[1]
		} else if len(fields[1]) == 3 && isAlphaASCII(fields[1]) {
			cur = strings.ToUpper(fields[1])
			s = fields[0]
		}
	}
	if _, valid := currencyMinorExponent(cur); !valid {
		return ACFMoneyValue{}, fmt.Errorf("invalid ISO-4217 currency %q", cur)
	}
	if len(allowedCurrencies) > 0 && !containsFold(allowedCurrencies, cur) {
		return ACFMoneyValue{}, fmt.Errorf("currency %q is not in allowed list", cur)
	}
	minor, err := parseDecimalStringToMinor(s, cur)
	if err != nil {
		return ACFMoneyValue{}, err
	}
	return ACFMoneyValue{AmountMinor: minor, Currency: cur, Formatted: FormatMoneyMinorUnits(minor, cur)}, nil
}

func parseStrictInt64(v any) (int64, error) {
	switch tv := v.(type) {
	case int64:
		return tv, nil
	case int:
		return int64(tv), nil
	case float64:
		if math.Trunc(tv) != tv {
			return 0, errors.New("non-integer float")
		}
		return int64(tv), nil
	default:
		return strconv.ParseInt(strings.TrimSpace(fmt.Sprint(v)), 10, 64)
	}
}

func parseDecimalStringToMinor(rawDec, currency string) (int64, error) {
	exp, _ := currencyMinorExponent(currency)
	clean := strings.TrimSpace(rawDec)
	clean = strings.TrimLeft(clean, "$€£¥₹")
	clean = strings.ReplaceAll(clean, ",", "")
	clean = strings.TrimSpace(clean)
	if clean == "" {
		return 0, errors.New("amount is empty")
	}
	neg := false
	if strings.HasPrefix(clean, "-") {
		neg = true
		clean = strings.TrimPrefix(clean, "-")
	} else if strings.HasPrefix(clean, "+") {
		clean = strings.TrimPrefix(clean, "+")
	}
	wholePart, fracPart, hasDot := strings.Cut(clean, ".")
	if wholePart == "" {
		wholePart = "0"
	}
	wholeInt, err := strconv.ParseInt(wholePart, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid major amount %q", rawDec)
	}
	if exp == 0 {
		if hasDot && strings.Trim(fracPart, "0") != "" {
			return 0, fmt.Errorf("currency %s does not use fractional minor units", currency)
		}
		if neg {
			return -wholeInt, nil
		}
		return wholeInt, nil
	}
	if len(fracPart) > exp {
		return 0, fmt.Errorf("amount %q exceeds %d decimal places for %s", rawDec, exp, currency)
	}
	for len(fracPart) < exp {
		fracPart += "0"
	}
	var fracInt int64
	if fracPart != "" {
		fracInt, err = strconv.ParseInt(fracPart, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("invalid fractional amount %q", rawDec)
		}
	}
	pow := int64(1)
	for i := 0; i < exp; i++ {
		pow *= 10
	}
	total := wholeInt*pow + fracInt
	if neg {
		total = -total
	}
	return total, nil
}

func containsFold(list []string, target string) bool {
	for _, s := range list {
		if strings.EqualFold(strings.TrimSpace(s), target) {
			return true
		}
	}
	return false
}

func isAlphaASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return false
		}
	}
	return len(s) > 0
}

// --- WCAG 2.2 Color Contrast & V6 Theme Token Resolution ---

func parseHexRGB(hexStr string) (r, g, b uint8, ok bool) {
	s := strings.TrimPrefix(strings.TrimSpace(hexStr), "#")
	if len(s) == 3 {
		s = string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
	}
	if len(s) != 6 {
		return 0, 0, 0, false
	}
	rv, err1 := strconv.ParseUint(s[0:2], 16, 8)
	gv, err2 := strconv.ParseUint(s[2:4], 16, 8)
	bv, err3 := strconv.ParseUint(s[4:6], 16, 8)
	if err1 != nil || err2 != nil || err3 != nil {
		return 0, 0, 0, false
	}
	return uint8(rv), uint8(gv), uint8(bv), true
}

func relativeLuminanceChannel(c uint8) float64 {
	srgb := float64(c) / 255.0
	if srgb <= 0.04045 {
		return srgb / 12.92
	}
	return math.Pow((srgb+0.055)/1.055, 2.4)
}

// ComputeWCAGContrastRatio computes the WCAG 2.2 relative luminance contrast ratio (1.0 .. 21.0) between two hex colors.
func ComputeWCAGContrastRatio(fgHex, bgHex string) (float64, bool) {
	fr, fg, fb, ok1 := parseHexRGB(fgHex)
	br, bg, bb, ok2 := parseHexRGB(bgHex)
	if !ok1 || !ok2 {
		return 0, false
	}
	l1 := 0.2126*relativeLuminanceChannel(fr) + 0.7152*relativeLuminanceChannel(fg) + 0.0722*relativeLuminanceChannel(fb)
	l2 := 0.2126*relativeLuminanceChannel(br) + 0.7152*relativeLuminanceChannel(bg) + 0.0722*relativeLuminanceChannel(bb)
	lighter, darker := max(l1, l2), min(l1, l2)
	ratio := math.Round(((lighter+0.05)/(darker+0.05))*100) / 100
	return ratio, true
}

// WCAGContrastLevel classifies a WCAG 2.2 contrast ratio into AAA (>=7.0), AA (>=4.5), AA-Large (>=3.0), or Low.
func WCAGContrastLevel(ratio float64) string {
	switch {
	case ratio >= 7.0:
		return "AAA"
	case ratio >= 4.5:
		return "AA"
	case ratio >= 3.0:
		return "AA-Large"
	default:
		return "Low"
	}
}

// ResolveThemeColorTokens returns the active V6 ThemeGlobalStyles palette tokens with live WCAG contrast ratios.
func (p *Panel) ResolveThemeColorTokens(tenantID, themeID string) []ACFColorTokenValue {
	var st ThemeGlobalStyles
	if p != nil {
		st = p.GetThemeGlobalStyles(tenantID, themeID)
	} else {
		st = DefaultThemeGlobalStyles(DefaultThemes()[0])
	}
	raw := []struct {
		slug string
		hex  string
	}{
		{"primary", st.PrimaryColor},
		{"primary-hover", st.PrimaryHoverColor},
		{"contrast", st.TextColor},
		{"muted", st.MutedColor},
		{"surface", st.SurfaceColor},
		{"base", st.BackgroundColor},
		{"border", st.BorderColor},
	}
	out := make([]ACFColorTokenValue, 0, len(raw))
	for _, item := range raw {
		ratio, _ := ComputeWCAGContrastRatio(item.hex, st.BackgroundColor)
		out = append(out, ACFColorTokenValue{
			Token:         item.slug,
			Hex:           strings.ToLower(item.hex),
			CSSVar:        "var(--wp--preset--color--" + item.slug + ")",
			ContrastRatio: ratio,
			WCAGLevel:     WCAGContrastLevel(ratio),
		})
	}
	return out
}

// --- Date Range, Duration & GeoPoint Parsers ---

func ParseDateRangeValue(raw any) (ACFDateRangeValue, error) {
	if dr, ok := raw.(ACFDateRangeValue); ok {
		return validateDateRangeStruct(dr)
	}
	m := decodeMapAny(raw)
	if len(m) == 0 {
		s := strings.TrimSpace(fmt.Sprint(raw))
		if start, end, ok := strings.Cut(s, ".."); ok {
			m = map[string]any{"start": strings.TrimSpace(start), "end": strings.TrimSpace(end)}
		} else if start, end, ok := strings.Cut(s, " to "); ok {
			m = map[string]any{"start": strings.TrimSpace(start), "end": strings.TrimSpace(end)}
		}
	}
	return validateDateRangeStruct(ACFDateRangeValue{
		Start:    strings.TrimSpace(strOrEmpty(m["start"])),
		End:      strings.TrimSpace(strOrEmpty(m["end"])),
		Timezone: strings.TrimSpace(strOrEmpty(m["timezone"])),
	})
}

func validateDateRangeStruct(dr ACFDateRangeValue) (ACFDateRangeValue, error) {
	if dr.Start == "" || dr.End == "" {
		return ACFDateRangeValue{}, errors.New("both start and end dates are required")
	}
	tsStart, err1 := parseDateOrTimeForRange(dr.Start)
	tsEnd, err2 := parseDateOrTimeForRange(dr.End)
	if err1 != nil || err2 != nil {
		return ACFDateRangeValue{}, errors.New("start and end must be valid YYYY-MM-DD or RFC3339 timestamps")
	}
	if tsEnd.Before(tsStart) {
		return ACFDateRangeValue{}, errors.New("end date/time must be on or after start date/time")
	}
	if dr.Timezone == "" {
		dr.Timezone = "UTC"
	}
	return dr, nil
}

func parseDateOrTimeForRange(s string) (time.Time, error) {
	if t, err := time.Parse("2006-01-02", s); err == nil {
		return t.UTC(), nil
	}
	return parseFlexibleTime(s)
}

var iso8601DurRe = regexp.MustCompile(`^P(?:(\d+)D)?(?:T(?:(\d+)H)?(?:(\d+)M)?(?:(\d+)S)?)?$`)

func formatISO8601Duration(sec int64) (iso string, human string) {
	if sec <= 0 {
		return "PT0S", "0s"
	}
	rem := sec
	days := rem / 86400
	rem %= 86400
	hours := rem / 3600
	rem %= 3600
	mins := rem / 60
	secs := rem % 60

	var ib, hb strings.Builder
	ib.WriteByte('P')
	if days > 0 {
		fmt.Fprintf(&ib, "%dD", days)
		fmt.Fprintf(&hb, "%dd ", days)
	}
	if hours > 0 || mins > 0 || secs > 0 || days == 0 {
		ib.WriteByte('T')
		if hours > 0 {
			fmt.Fprintf(&ib, "%dH", hours)
			fmt.Fprintf(&hb, "%dh ", hours)
		}
		if mins > 0 {
			fmt.Fprintf(&ib, "%dM", mins)
			fmt.Fprintf(&hb, "%dm ", mins)
		}
		if secs > 0 || (days == 0 && hours == 0 && mins == 0) {
			fmt.Fprintf(&ib, "%dS", secs)
			fmt.Fprintf(&hb, "%ds", secs)
		}
	}
	return ib.String(), strings.TrimSpace(hb.String())
}

// ParseDurationValue parses seconds, ISO-8601 (`PT1H30M`), `HH:MM:SS`, or Go-style `"1h30m"` strings.
func ParseDurationValue(raw any) (ACFDurationValue, error) {
	if dv, ok := raw.(ACFDurationValue); ok {
		if dv.Seconds < 0 {
			return ACFDurationValue{}, errors.New("duration cannot be negative")
		}
		iso, hum := formatISO8601Duration(dv.Seconds)
		return ACFDurationValue{Seconds: dv.Seconds, ISO8601: iso, Human: hum}, nil
	}
	if m := decodeMapAny(raw); len(m) > 0 {
		if m["seconds"] != nil && strOrEmpty(m["seconds"]) != "" {
			sec, err := parseStrictInt64(m["seconds"])
			if err != nil || sec < 0 {
				return ACFDurationValue{}, errors.New("seconds must be a non-negative integer")
			}
			iso, hum := formatISO8601Duration(sec)
			return ACFDurationValue{Seconds: sec, ISO8601: iso, Human: hum}, nil
		}
		if isoRaw := strOrEmpty(m["iso8601"]); isoRaw != "" {
			return ParseDurationValue(isoRaw)
		}
	}
	s := strings.TrimSpace(fmt.Sprint(raw))
	if s == "" {
		return ACFDurationValue{}, errors.New("duration is empty")
	}
	if sec, err := strconv.ParseInt(s, 10, 64); err == nil {
		if sec < 0 {
			return ACFDurationValue{}, errors.New("duration cannot be negative")
		}
		iso, hum := formatISO8601Duration(sec)
		return ACFDurationValue{Seconds: sec, ISO8601: iso, Human: hum}, nil
	}
	up := strings.ToUpper(s)
	if m := iso8601DurRe.FindStringSubmatch(up); len(m) == 5 && up != "P" && up != "PT" {
		d, _ := strconv.ParseInt(m[1], 10, 64)
		h, _ := strconv.ParseInt(m[2], 10, 64)
		mn, _ := strconv.ParseInt(m[3], 10, 64)
		sc, _ := strconv.ParseInt(m[4], 10, 64)
		total := d*86400 + h*3600 + mn*60 + sc
		iso, hum := formatISO8601Duration(total)
		return ACFDurationValue{Seconds: total, ISO8601: iso, Human: hum}, nil
	}
	if parts := strings.Split(s, ":"); len(parts) == 2 || len(parts) == 3 {
		var h, mn, sc int64
		var e1, e2, e3 error
		if len(parts) == 3 {
			h, e1 = strconv.ParseInt(parts[0], 10, 64)
			mn, e2 = strconv.ParseInt(parts[1], 10, 64)
			sc, e3 = strconv.ParseInt(parts[2], 10, 64)
		} else {
			mn, e1 = strconv.ParseInt(parts[0], 10, 64)
			sc, e2 = strconv.ParseInt(parts[1], 10, 64)
		}
		if e1 == nil && e2 == nil && e3 == nil && h >= 0 && mn >= 0 && sc >= 0 {
			total := h*3600 + mn*60 + sc
			iso, hum := formatISO8601Duration(total)
			return ACFDurationValue{Seconds: total, ISO8601: iso, Human: hum}, nil
		}
	}
	compact := strings.ReplaceAll(strings.ToLower(s), " ", "")
	if dur, err := time.ParseDuration(compact); err == nil && dur >= 0 {
		total := int64(dur.Seconds())
		iso, hum := formatISO8601Duration(total)
		return ACFDurationValue{Seconds: total, ISO8601: iso, Human: hum}, nil
	}
	return ACFDurationValue{}, fmt.Errorf("invalid duration %q (use seconds, ISO-8601 PT1H30M, HH:MM:SS, or 1h 30m)", s)
}

// ParseGeoPointValue validates WGS84 coordinates (`lat` in [-90, 90], `lng` in [-180, 180]).
func ParseGeoPointValue(raw any) (ACFGeoPointValue, error) {
	if gp, ok := raw.(ACFGeoPointValue); ok {
		return validateGeoPointStruct(gp)
	}
	m := decodeMapAny(raw)
	if len(m) == 0 {
		s := strings.TrimSpace(fmt.Sprint(raw))
		if latStr, lngStr, ok := strings.Cut(s, ","); ok {
			lat, e1 := strconv.ParseFloat(strings.TrimSpace(latStr), 64)
			lng, e2 := strconv.ParseFloat(strings.TrimSpace(lngStr), 64)
			if e1 != nil || e2 != nil {
				return ACFGeoPointValue{}, errors.New("coordinates must be 'lat, lng' numbers")
			}
			return validateGeoPointStruct(ACFGeoPointValue{Lat: lat, Lng: lng})
		}
		return ACFGeoPointValue{}, errors.New("geo_point requires lat and lng coordinates")
	}
	lat, okLat := acfValueAsFloat(m["lat"])
	lng, okLng := acfValueAsFloat(m["lng"])
	if (!okLat || !okLng) && m["coordinates"] != nil {
		// Support RFC 7946 GeoJSON [lng, lat]
		if coords, okC := m["coordinates"].([]any); okC && len(coords) >= 2 {
			lng, okLng = acfValueAsFloat(coords[0])
			lat, okLat = acfValueAsFloat(coords[1])
		}
	}
	if !okLat || !okLng {
		return ACFGeoPointValue{}, errors.New("geo_point requires numeric lat and lng")
	}
	zoom := 0
	if z, okZ := acfValueAsFloat(m["zoom"]); okZ {
		zoom = int(z)
	}
	gp := ACFGeoPointValue{
		Lat:   lat,
		Lng:   lng,
		Zoom:  zoom,
		Label: strings.TrimSpace(strOrEmpty(m["label"])),
	}
	if rawB, okB := m["bounds"].([]any); okB && len(rawB) == 4 {
		b0, o0 := acfValueAsFloat(rawB[0])
		b1, o1 := acfValueAsFloat(rawB[1])
		b2, o2 := acfValueAsFloat(rawB[2])
		b3, o3 := acfValueAsFloat(rawB[3])
		if o0 && o1 && o2 && o3 {
			gp.Bounds = &[4]float64{b0, b1, b2, b3}
		}
	}
	return validateGeoPointStruct(gp)
}

func validateGeoPointStruct(gp ACFGeoPointValue) (ACFGeoPointValue, error) {
	if math.IsNaN(gp.Lat) || gp.Lat < -90 || gp.Lat > 90 {
		return ACFGeoPointValue{}, fmt.Errorf("latitude %v must be between -90 and 90", gp.Lat)
	}
	if math.IsNaN(gp.Lng) || gp.Lng < -180 || gp.Lng > 180 {
		return ACFGeoPointValue{}, fmt.Errorf("longitude %v must be between -180 and 180", gp.Lng)
	}
	if gp.Zoom < 0 || gp.Zoom > 22 {
		gp.Zoom = max(0, min(22, gp.Zoom))
	}
	return gp, nil
}

// --- V11 Field Coercion Dispatcher ---

func (p *Panel) coerceV11FieldType(
	ctx context.Context,
	_ *Principal,
	tenantID string,
	errKey string,
	f ACFFieldSpec,
	rawVal any,
	enforceRequired bool,
) (any, *ValidationError) {
	ve := &ValidationError{}
	lbl := f.Label
	if strings.TrimSpace(lbl) == "" {
		lbl = f.Name
	}

	switch f.Type {
	case ACFComputed:
		return rawVal, nil

	case ACFColorToken:
		s := strings.TrimSpace(strOrEmpty(rawVal))
		if m := decodeMapAny(rawVal); len(m) > 0 {
			if tok := strOrEmpty(m["token"]); tok != "" && tok != "custom" {
				s = tok
			} else if hx := strOrEmpty(m["hex"]); hx != "" {
				s = hx
			}
		}
		if s == "" {
			if enforceRequired {
				ve.Add(errKey, fmt.Sprintf("%s is required", lbl))
				return nil, ve
			}
			return map[string]any{}, nil
		}
		tokens := p.ResolveThemeColorTokens(tenantID, "")
		for _, tok := range tokens {
			if strings.EqualFold(tok.Token, s) || strings.EqualFold(tok.CSSVar, s) {
				return map[string]any{
					"token":          tok.Token,
					"hex":            tok.Hex,
					"css_var":        tok.CSSVar,
					"contrast_ratio": tok.ContrastRatio,
					"wcag_level":     tok.WCAGLevel,
				}, nil
			}
		}
		if _, _, _, okHex := parseHexRGB(s); !okHex {
			ve.Add(errKey, fmt.Sprintf("%s must be a registered theme color token or hex color (#RRGGBB)", lbl))
			return nil, ve
		}
		bgHex := "#ffffff"
		if p != nil {
			bgHex = p.GetThemeGlobalStyles(tenantID, "").BackgroundColor
		}
		if !strings.HasPrefix(s, "#") {
			s = "#" + s
		}
		ratio, _ := ComputeWCAGContrastRatio(s, bgHex)
		return map[string]any{
			"token":          "custom",
			"hex":            strings.ToLower(s),
			"contrast_ratio": ratio,
			"wcag_level":     WCAGContrastLevel(ratio),
		}, nil

	case ACFIcon:
		slug := Slugify(strOrEmpty(rawVal))
		if slug == "" {
			if enforceRequired {
				ve.Add(errKey, fmt.Sprintf("%s is required", lbl))
				return nil, ve
			}
			return "", nil
		}
		if !IsValidIconSlug(slug) {
			ve.Add(errKey, fmt.Sprintf("%s has unknown SVG icon slug %q", lbl, slug))
			return nil, ve
		}
		return slug, nil

	case ACFMoney:
		if isACFValueEmpty(rawVal) {
			if enforceRequired {
				ve.Add(errKey, fmt.Sprintf("%s is required", lbl))
				return nil, ve
			}
			return nil, nil
		}
		mv, err := ParseMoneyMinorUnits(rawVal, f.CurrencyDefault, f.AllowedCurrencies)
		if err != nil {
			ve.Add(errKey, fmt.Sprintf("%s: %v", lbl, err))
			return nil, ve
		}
		if f.Min != nil && float64(mv.AmountMinor) < *f.Min {
			ve.Add(errKey, fmt.Sprintf("%s must be at least %v minor units", lbl, *f.Min))
			return nil, ve
		}
		if f.Max != nil && float64(mv.AmountMinor) > *f.Max {
			ve.Add(errKey, fmt.Sprintf("%s must be at most %v minor units", lbl, *f.Max))
			return nil, ve
		}
		return map[string]any{
			"amount_minor": mv.AmountMinor,
			"currency":     mv.Currency,
			"formatted":    mv.Formatted,
		}, nil

	case ACFDateRange:
		if isACFValueEmpty(rawVal) {
			if enforceRequired {
				ve.Add(errKey, fmt.Sprintf("%s is required", lbl))
				return nil, ve
			}
			return nil, nil
		}
		dr, err := ParseDateRangeValue(rawVal)
		if err != nil {
			ve.Add(errKey, fmt.Sprintf("%s: %v", lbl, err))
			return nil, ve
		}
		return map[string]any{
			"start":    dr.Start,
			"end":      dr.End,
			"timezone": dr.Timezone,
		}, nil

	case ACFDuration:
		if isACFValueEmpty(rawVal) {
			if enforceRequired {
				ve.Add(errKey, fmt.Sprintf("%s is required", lbl))
				return nil, ve
			}
			return nil, nil
		}
		dv, err := ParseDurationValue(rawVal)
		if err != nil {
			ve.Add(errKey, fmt.Sprintf("%s: %v", lbl, err))
			return nil, ve
		}
		return map[string]any{
			"seconds": dv.Seconds,
			"iso8601": dv.ISO8601,
			"human":   dv.Human,
		}, nil

	case ACFGeoPoint:
		if isACFValueEmpty(rawVal) {
			if enforceRequired {
				ve.Add(errKey, fmt.Sprintf("%s is required", lbl))
				return nil, ve
			}
			return nil, nil
		}
		gp, err := ParseGeoPointValue(rawVal)
		if err != nil {
			ve.Add(errKey, fmt.Sprintf("%s: %v", lbl, err))
			return nil, ve
		}
		res := map[string]any{
			"lat":     gp.Lat,
			"lng":     gp.Lng,
			"geojson": gp.GeoJSON(),
		}
		if gp.Zoom > 0 {
			res["zoom"] = gp.Zoom
		}
		if gp.Label != "" {
			res["label"] = gp.Label
		}
		if gp.Bounds != nil {
			res["bounds"] = []float64{gp.Bounds[0], gp.Bounds[1], gp.Bounds[2], gp.Bounds[3]}
		}
		return res, nil

	case ACFKeyValue:
		pairs := decodeKeyValuePairs(rawVal)
		if enforceRequired && len(pairs) == 0 {
			ve.Add(errKey, fmt.Sprintf("%s requires at least 1 key/value pair", lbl))
			return nil, ve
		}
		if f.MaxRows > 0 && len(pairs) > f.MaxRows {
			ve.Add(errKey, fmt.Sprintf("%s allows at most %d pairs", lbl, f.MaxRows))
			return nil, ve
		}
		seenK := make(map[string]bool, len(pairs))
		out := make([]map[string]any, 0, len(pairs))
		for _, kv := range pairs {
			k := strings.TrimSpace(kv.Key)
			if k == "" {
				continue
			}
			if seenK[k] {
				ve.Add(errKey, fmt.Sprintf("%s contains duplicate key %q", lbl, k))
				continue
			}
			if f.KeyPattern != "" && !acfStringMatchesPattern(k, f.KeyPattern) {
				ve.Add(errKey, fmt.Sprintf("%s key %q does not match pattern %s", lbl, k, f.KeyPattern))
				continue
			}
			seenK[k] = true
			out = append(out, map[string]any{"key": k, "value": kv.Value})
		}
		if ve.HasAny() {
			return nil, ve
		}
		return out, nil

	case ACFMatrixTable:
		mt := decodeMatrixTableValue(rawVal, f.MatrixHeaders)
		if enforceRequired && len(mt.Rows) == 0 {
			ve.Add(errKey, fmt.Sprintf("%s requires at least 1 row", lbl))
			return nil, ve
		}
		return map[string]any{
			"headers": mt.Headers,
			"rows":    mt.Rows,
		}, nil

	case ACFRating:
		if isACFValueEmpty(rawVal) {
			if enforceRequired {
				ve.Add(errKey, fmt.Sprintf("%s is required", lbl))
				return nil, ve
			}
			return float64(0), nil
		}
		score, ok := acfValueAsFloat(rawVal)
		if !ok {
			ve.Add(errKey, fmt.Sprintf("%s must be a numeric rating", lbl))
			return nil, ve
		}
		maxR := float64(f.RatingMax)
		if maxR <= 0 {
			maxR = 5
		}
		if score < 0 || score > maxR {
			ve.Add(errKey, fmt.Sprintf("%s must be between 0 and %v", lbl, maxR))
			return nil, ve
		}
		if f.RatingAllowHalf {
			if math.Mod(score*2, 1.0) != 0 {
				ve.Add(errKey, fmt.Sprintf("%s must use 0.5 increments", lbl))
				return nil, ve
			}
		} else if math.Trunc(score) != score {
			ve.Add(errKey, fmt.Sprintf("%s must be a whole integer rating", lbl))
			return nil, ve
		}
		return score, nil

	case ACFRichBlocks:
		blocks := decodeRichBlocksSlice(rawVal)
		if enforceRequired && len(blocks) == 0 {
			ve.Add(errKey, fmt.Sprintf("%s requires at least 1 content block", lbl))
			return nil, ve
		}
		var custom map[string]CustomBlockSpec
		if p != nil {
			p.mu.RLock()
			custom = maps2(p.customBlocks)
			p.mu.RUnlock()
		}
		normBlocks, err := NormalizeAndValidateBlocksWithCustom(blocks, custom)
		if err != nil {
			ve.Add(errKey, fmt.Sprintf("%s: %v", lbl, err))
			return nil, ve
		}
		if len(f.AllowedBlockTypes) > 0 {
			for _, blk := range normBlocks {
				if !slices.ContainsFunc(f.AllowedBlockTypes, func(a string) bool { return strings.EqualFold(strings.TrimSpace(a), blk.Type) }) {
					ve.Add(errKey, fmt.Sprintf("%s disallows block type %q", lbl, blk.Type))
				}
			}
			if ve.HasAny() {
				return nil, ve
			}
		}
		rendered, rErr := RenderBlocksHTMLWithCustom(ctx, normBlocks, custom)
		if rErr != nil {
			ve.Add(errKey, fmt.Sprintf("%s: %v", lbl, rErr))
			return nil, ve
		}
		return map[string]any{
			"blocks":        normBlocks,
			"rendered_html": rendered,
		}, nil
	}
	return rawVal, nil
}

func decodeKeyValuePairs(v any) []ACFKeyValuePair {
	if v == nil {
		return nil
	}
	if kv, ok := v.([]ACFKeyValuePair); ok {
		return slices.Clone(kv)
	}
	if sliceMaps := decodeSliceOfMaps(v); len(sliceMaps) > 0 {
		out := make([]ACFKeyValuePair, 0, len(sliceMaps))
		for _, m := range sliceMaps {
			out = append(out, ACFKeyValuePair{Key: strOrEmpty(m["key"]), Value: strOrEmpty(m["value"])})
		}
		return out
	}
	if m := decodeMapAny(v); len(m) > 0 {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		out := make([]ACFKeyValuePair, 0, len(keys))
		for _, k := range keys {
			out = append(out, ACFKeyValuePair{Key: k, Value: strOrEmpty(m[k])})
		}
		return out
	}
	if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
		var out []ACFKeyValuePair
		for _, line := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
			if k, val, okCut := strings.Cut(line, ":"); okCut && strings.TrimSpace(k) != "" {
				out = append(out, ACFKeyValuePair{Key: strings.TrimSpace(k), Value: strings.TrimSpace(val)})
			} else if k, val, okEq := strings.Cut(line, "="); okEq && strings.TrimSpace(k) != "" {
				out = append(out, ACFKeyValuePair{Key: strings.TrimSpace(k), Value: strings.TrimSpace(val)})
			}
		}
		return out
	}
	return nil
}

func decodeMatrixTableValue(v any, defaultHeaders []string) ACFMatrixTableValue {
	var out ACFMatrixTableValue
	if mt, ok := v.(ACFMatrixTableValue); ok {
		out = mt
	} else {
		m := decodeMapAny(v)
		if len(m) > 0 {
			out.Headers = decodeStringSlice(m["headers"])
			if rawRows, okR := m["rows"].([]any); okR {
				for _, r := range rawRows {
					if cells, okC := r.([]any); okC {
						row := make([]string, len(cells))
						for i, c := range cells {
							row[i] = strOrEmpty(c)
						}
						out.Rows = append(out.Rows, row)
					} else if sCells, okSC := r.([]string); okSC {
						out.Rows = append(out.Rows, slices.Clone(sCells))
					}
				}
			} else if sRows, okSR := m["rows"].([][]string); okSR {
				for _, r := range sRows {
					out.Rows = append(out.Rows, slices.Clone(r))
				}
			}
		}
	}
	if len(out.Headers) == 0 && len(defaultHeaders) > 0 {
		out.Headers = slices.Clone(defaultHeaders)
	}
	cols := len(out.Headers)
	if cols > 0 {
		for i := range out.Rows {
			if len(out.Rows[i]) < cols {
				padded := make([]string, cols)
				copy(padded, out.Rows[i])
				out.Rows[i] = padded
			} else if len(out.Rows[i]) > cols {
				out.Rows[i] = out.Rows[i][:cols]
			}
		}
	}
	return out
}

func decodeRichBlocksSlice(v any) []ContentBlock {
	if v == nil {
		return nil
	}
	if blks, ok := v.([]ContentBlock); ok {
		return slices.Clone(blks)
	}
	if m := decodeMapAny(v); len(m) > 0 && m["blocks"] != nil {
		raw, _ := json.Marshal(m["blocks"])
		var blks []ContentBlock
		if json.Unmarshal(raw, &blks) == nil {
			return blks
		}
	}
	switch tv := v.(type) {
	case string:
		s := strings.TrimSpace(tv)
		if strings.HasPrefix(s, "[") {
			var blks []ContentBlock
			if json.Unmarshal([]byte(s), &blks) == nil {
				return blks
			}
		}
		if s != "" {
			return []ContentBlock{{Type: "paragraph", Text: s}}
		}
	default:
		raw, _ := json.Marshal(v)
		var blks []ContentBlock
		if json.Unmarshal(raw, &blks) == nil {
			return blks
		}
	}
	return nil
}

// --- Conditional Logic Extended Operators (`in`, `matches_regex`) ---

func acfValueInSet(raw any, wantCSV string) bool {
	parts := strings.Split(wantCSV, ",")
	for _, p := range parts {
		cand := strings.TrimSpace(p)
		if cand != "" && acfValueMatchesString(raw, cand) {
			return true
		}
	}
	return false
}

func acfStringMatchesPattern(val, pattern string) bool {
	pat := strings.TrimSpace(pattern)
	if pat == "" || len(pat) > 512 {
		return false
	}
	re, err := regexp.Compile(pat)
	if err != nil {
		return false
	}
	return re.MatchString(val)
}

func acfValueMatchesRegex(raw any, pattern string) bool {
	return acfStringMatchesPattern(strOrEmpty(raw), pattern)
}

// --- Deterministic, Zero-Eval Formula & Template Evaluator for ACFComputed ---

// EvaluateComputedFormula evaluates a deterministic formula or `{field}` string template against scope.
// If formula starts with `=`, it is parsed as an arithmetic/function expression; otherwise `{field_name}`
// placeholders are interpolated safely. Zero dynamic code execution or reflection is used.
func EvaluateComputedFormula(formula string, scope map[string]any) (any, error) {
	expr := strings.TrimSpace(formula)
	if expr == "" {
		return "", nil
	}
	if !strings.HasPrefix(expr, "=") && strings.Contains(expr, "{") && strings.Contains(expr, "}") {
		return interpolateComputedTemplate(expr, scope), nil
	}
	expr = strings.TrimSpace(strings.TrimPrefix(expr, "="))
	tokens, err := tokenizeFormula(expr)
	if err != nil {
		return nil, err
	}
	parser := &formulaParser{tokens: tokens, scope: scope}
	val, err := parser.parseExpr()
	if err != nil {
		return nil, err
	}
	if parser.pos < len(parser.tokens) {
		return nil, fmt.Errorf("unexpected token %q", parser.tokens[parser.pos].val)
	}
	if f, ok := val.(float64); ok {
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return float64(0), nil
		}
		// Cleanly round IEEE-754 dust at 1e-9
		return math.Round(f*1e9) / 1e9, nil
	}
	return val, nil
}

var templateVarRe = regexp.MustCompile(`\{([a-zA-Z0-9_.]+)\}`)

func interpolateComputedTemplate(tpl string, scope map[string]any) string {
	return templateVarRe.ReplaceAllStringFunc(tpl, func(match string) string {
		key := match[1 : len(match)-1]
		v := lookupFormulaPath(scope, key)
		return scalarFormulaString(v)
	})
}

func lookupFormulaPath(scope map[string]any, path string) any {
	if scope == nil || path == "" {
		return nil
	}
	if direct, ok := scope[path]; ok {
		return direct
	}
	segs := strings.Split(path, ".")
	var cur any = scope
	for _, seg := range segs {
		switch m := cur.(type) {
		case map[string]any:
			cur = m[seg]
		case Record:
			cur = m[seg]
		default:
			return nil
		}
	}
	return cur
}

func scalarFormulaString(v any) string {
	if v == nil {
		return ""
	}
	if m := decodeMapAny(v); len(m) > 0 {
		if fm := strOrEmpty(m["formatted"]); fm != "" {
			return fm
		}
		if u := strOrEmpty(m["url"]); u != "" {
			return u
		}
		if h := strOrEmpty(m["human"]); h != "" {
			return h
		}
	}
	if f, ok := v.(float64); ok {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	return strOrEmpty(v)
}

func scalarFormulaNumber(v any) float64 {
	if v == nil {
		return 0
	}
	if m := decodeMapAny(v); len(m) > 0 {
		if m["amount_minor"] != nil {
			if n, ok := acfValueAsFloat(m["amount_minor"]); ok {
				cur := strOrEmpty(m["currency"])
				exp, _ := currencyMinorExponent(cur)
				return n / math.Pow10(exp)
			}
		}
		if m["seconds"] != nil {
			if n, ok := acfValueAsFloat(m["seconds"]); ok {
				return n
			}
		}
	}
	if b, ok := v.(bool); ok {
		if b {
			return 1
		}
		return 0
	}
	n, _ := acfValueAsFloat(v)
	return n
}

type formulaTokKind int

const (
	fTokNumber formulaTokKind = iota
	fTokString
	fTokIdent
	fTokOp
	fTokLParen
	fTokRParen
	fTokComma
)

type formulaTok struct {
	kind formulaTokKind
	val  string
	num  float64
}

func tokenizeFormula(src string) ([]formulaTok, error) {
	var out []formulaTok
	i := 0
	for i < len(src) {
		ch := src[i]
		if ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r' {
			i++
			continue
		}
		if ch == '(' {
			out = append(out, formulaTok{kind: fTokLParen, val: "("})
			i++
			continue
		}
		if ch == ')' {
			out = append(out, formulaTok{kind: fTokRParen, val: ")"})
			i++
			continue
		}
		if ch == ',' {
			out = append(out, formulaTok{kind: fTokComma, val: ","})
			i++
			continue
		}
		if ch == '"' || ch == '\'' {
			quote := ch
			i++
			var sb strings.Builder
			for i < len(src) && src[i] != quote {
				if src[i] == '\\' && i+1 < len(src) {
					i++
				}
				sb.WriteByte(src[i])
				i++
			}
			if i >= len(src) {
				return nil, errors.New("unterminated string literal in formula")
			}
			i++
			out = append(out, formulaTok{kind: fTokString, val: sb.String()})
			continue
		}
		if (ch >= '0' && ch <= '9') || (ch == '.' && i+1 < len(src) && src[i+1] >= '0' && src[i+1] <= '9') {
			start := i
			hasDot := false
			for i < len(src) && ((src[i] >= '0' && src[i] <= '9') || (!hasDot && src[i] == '.')) {
				if src[i] == '.' {
					hasDot = true
				}
				i++
			}
			n, err := strconv.ParseFloat(src[start:i], 64)
			if err != nil {
				return nil, err
			}
			out = append(out, formulaTok{kind: fTokNumber, val: src[start:i], num: n})
			continue
		}
		if i+1 < len(src) {
			two := src[i : i+2]
			if two == "==" || two == "!=" || two == ">=" || two == "<=" || two == "&&" || two == "||" {
				out = append(out, formulaTok{kind: fTokOp, val: two})
				i += 2
				continue
			}
		}
		if strings.ContainsRune("+-*/%><!", rune(ch)) {
			out = append(out, formulaTok{kind: fTokOp, val: string(ch)})
			i++
			continue
		}
		if unicode.IsLetter(rune(ch)) || ch == '_' {
			start := i
			for i < len(src) && (unicode.IsLetter(rune(src[i])) || unicode.IsDigit(rune(src[i])) || src[i] == '_' || src[i] == '.') {
				i++
			}
			out = append(out, formulaTok{kind: fTokIdent, val: src[start:i]})
			continue
		}
		return nil, fmt.Errorf("unexpected character %q in formula", ch)
	}
	return out, nil
}

type formulaParser struct {
	tokens []formulaTok
	pos    int
	scope  map[string]any
}

func (fp *formulaParser) peek() (formulaTok, bool) {
	if fp.pos >= len(fp.tokens) {
		return formulaTok{}, false
	}
	return fp.tokens[fp.pos], true
}

func (fp *formulaParser) parseExpr() (any, error) {
	return fp.parseOr()
}

func (fp *formulaParser) parseOr() (any, error) {
	left, err := fp.parseAnd()
	if err != nil {
		return nil, err
	}
	for {
		tok, ok := fp.peek()
		if !ok || tok.kind != fTokOp || tok.val != "||" {
			return left, nil
		}
		fp.pos++
		right, err := fp.parseAnd()
		if err != nil {
			return nil, err
		}
		left = formulaTruthy(left) || formulaTruthy(right)
	}
}

func (fp *formulaParser) parseAnd() (any, error) {
	left, err := fp.parseCompare()
	if err != nil {
		return nil, err
	}
	for {
		tok, ok := fp.peek()
		if !ok || tok.kind != fTokOp || tok.val != "&&" {
			return left, nil
		}
		fp.pos++
		right, err := fp.parseCompare()
		if err != nil {
			return nil, err
		}
		left = formulaTruthy(left) && formulaTruthy(right)
	}
}

func (fp *formulaParser) parseCompare() (any, error) {
	left, err := fp.parseAddSub()
	if err != nil {
		return nil, err
	}
	tok, ok := fp.peek()
	if !ok || tok.kind != fTokOp || !slices.Contains([]string{"==", "!=", ">", ">=", "<", "<="}, tok.val) {
		return left, nil
	}
	fp.pos++
	right, err := fp.parseAddSub()
	if err != nil {
		return nil, err
	}
	switch tok.val {
	case "==":
		return scalarFormulaString(left) == scalarFormulaString(right), nil
	case "!=":
		return scalarFormulaString(left) != scalarFormulaString(right), nil
	case ">":
		return scalarFormulaNumber(left) > scalarFormulaNumber(right), nil
	case ">=":
		return scalarFormulaNumber(left) >= scalarFormulaNumber(right), nil
	case "<":
		return scalarFormulaNumber(left) < scalarFormulaNumber(right), nil
	case "<=":
		return scalarFormulaNumber(left) <= scalarFormulaNumber(right), nil
	}
	return left, nil
}

func (fp *formulaParser) parseAddSub() (any, error) {
	left, err := fp.parseMulDiv()
	if err != nil {
		return nil, err
	}
	for {
		tok, ok := fp.peek()
		if !ok || tok.kind != fTokOp || (tok.val != "+" && tok.val != "-") {
			return left, nil
		}
		fp.pos++
		right, err := fp.parseMulDiv()
		if err != nil {
			return nil, err
		}
		if tok.val == "+" {
			_, lStr := left.(string)
			_, rStr := right.(string)
			if lStr || rStr {
				left = scalarFormulaString(left) + scalarFormulaString(right)
			} else {
				left = scalarFormulaNumber(left) + scalarFormulaNumber(right)
			}
		} else {
			left = scalarFormulaNumber(left) - scalarFormulaNumber(right)
		}
	}
}

func (fp *formulaParser) parseMulDiv() (any, error) {
	left, err := fp.parseUnary()
	if err != nil {
		return nil, err
	}
	for {
		tok, ok := fp.peek()
		if !ok || tok.kind != fTokOp || (tok.val != "*" && tok.val != "/" && tok.val != "%") {
			return left, nil
		}
		fp.pos++
		right, err := fp.parseUnary()
		if err != nil {
			return nil, err
		}
		ln, rn := scalarFormulaNumber(left), scalarFormulaNumber(right)
		switch tok.val {
		case "*":
			left = ln * rn
		case "/":
			if rn == 0 {
				left = float64(0)
			} else {
				left = ln / rn
			}
		case "%":
			if rn == 0 {
				left = float64(0)
			} else {
				left = math.Mod(ln, rn)
			}
		}
	}
}

func (fp *formulaParser) parseUnary() (any, error) {
	tok, ok := fp.peek()
	if ok && tok.kind == fTokOp {
		if tok.val == "-" {
			fp.pos++
			v, err := fp.parseUnary()
			if err != nil {
				return nil, err
			}
			return -scalarFormulaNumber(v), nil
		}
		if tok.val == "!" {
			fp.pos++
			v, err := fp.parseUnary()
			if err != nil {
				return nil, err
			}
			return !formulaTruthy(v), nil
		}
	}
	return fp.parsePrimary()
}

func (fp *formulaParser) parsePrimary() (any, error) {
	tok, ok := fp.peek()
	if !ok {
		return nil, errors.New("unexpected end of formula")
	}
	switch tok.kind {
	case fTokNumber:
		fp.pos++
		return tok.num, nil
	case fTokString:
		fp.pos++
		return tok.val, nil
	case fTokLParen:
		fp.pos++
		val, err := fp.parseExpr()
		if err != nil {
			return nil, err
		}
		end, okEnd := fp.peek()
		if !okEnd || end.kind != fTokRParen {
			return nil, errors.New("missing closing ')' in formula")
		}
		fp.pos++
		return val, nil
	case fTokIdent:
		fp.pos++
		if tok.val == "true" {
			return true, nil
		}
		if tok.val == "false" {
			return false, nil
		}
		if next, hasNext := fp.peek(); hasNext && next.kind == fTokLParen {
			fp.pos++
			var args []any
			if cl, okCl := fp.peek(); okCl && cl.kind == fTokRParen {
				fp.pos++
			} else {
				for {
					arg, err := fp.parseExpr()
					if err != nil {
						return nil, err
					}
					args = append(args, arg)
					sep, okSep := fp.peek()
					if !okSep {
						return nil, errors.New("unclosed function call in formula")
					}
					if sep.kind == fTokRParen {
						fp.pos++
						break
					}
					if sep.kind != fTokComma {
						return nil, fmt.Errorf("expected ',' or ')' in function %s", tok.val)
					}
					fp.pos++
				}
			}
			return evalFormulaFunc(strings.ToLower(tok.val), args)
		}
		return lookupFormulaPath(fp.scope, tok.val), nil
	default:
		return nil, fmt.Errorf("unexpected token %q", tok.val)
	}
}

func formulaTruthy(v any) bool {
	return !isACFValueEmpty(v)
}

func evalFormulaFunc(fn string, args []any) (any, error) {
	switch fn {
	case "round":
		if len(args) == 0 {
			return float64(0), nil
		}
		x := scalarFormulaNumber(args[0])
		dec := 0
		if len(args) >= 2 {
			dec = max(0, min(8, int(scalarFormulaNumber(args[1]))))
		}
		pow := math.Pow10(dec)
		return math.Round(x*pow) / pow, nil
	case "abs":
		if len(args) == 0 {
			return float64(0), nil
		}
		return math.Abs(scalarFormulaNumber(args[0])), nil
	case "min":
		if len(args) == 0 {
			return float64(0), nil
		}
		best := scalarFormulaNumber(args[0])
		for _, a := range args[1:] {
			best = min(best, scalarFormulaNumber(a))
		}
		return best, nil
	case "max":
		if len(args) == 0 {
			return float64(0), nil
		}
		best := scalarFormulaNumber(args[0])
		for _, a := range args[1:] {
			best = max(best, scalarFormulaNumber(a))
		}
		return best, nil
	case "coalesce":
		for _, a := range args {
			if !isACFValueEmpty(a) {
				return a, nil
			}
		}
		return "", nil
	case "concat":
		var b strings.Builder
		for _, a := range args {
			b.WriteString(scalarFormulaString(a))
		}
		return b.String(), nil
	case "upper":
		if len(args) == 0 {
			return "", nil
		}
		return strings.ToUpper(scalarFormulaString(args[0])), nil
	case "lower":
		if len(args) == 0 {
			return "", nil
		}
		return strings.ToLower(scalarFormulaString(args[0])), nil
	case "slugify":
		if len(args) == 0 {
			return "", nil
		}
		return Slugify(scalarFormulaString(args[0])), nil
	case "len", "count":
		if len(args) == 0 || args[0] == nil {
			return float64(0), nil
		}
		switch tv := args[0].(type) {
		case []map[string]any:
			return float64(len(tv)), nil
		case []any:
			return float64(len(tv)), nil
		case []string:
			return float64(len(tv)), nil
		case string:
			return float64(len([]rune(tv))), nil
		default:
			if rows := decodeSliceOfMaps(args[0]); rows != nil {
				return float64(len(rows)), nil
			}
			return float64(len(scalarFormulaString(args[0]))), nil
		}
	case "sum", "avg":
		if len(args) == 0 {
			return float64(0), nil
		}
		rows := decodeSliceOfMaps(args[0])
		if len(rows) == 0 {
			return float64(0), nil
		}
		subField := ""
		if len(args) >= 2 {
			subField = scalarFormulaString(args[1])
		}
		var total float64
		for _, r := range rows {
			if subField != "" {
				total += scalarFormulaNumber(r[subField])
			}
		}
		if fn == "avg" {
			return total / float64(len(rows)), nil
		}
		return total, nil
	case "if":
		if len(args) < 3 {
			return "", errors.New("if(cond, thenVal, elseVal) requires 3 arguments")
		}
		if formulaTruthy(args[0]) {
			return args[1], nil
		}
		return args[2], nil
	default:
		return nil, fmt.Errorf("unsupported formula function %q", fn)
	}
}
