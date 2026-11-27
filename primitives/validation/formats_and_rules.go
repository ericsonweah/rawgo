package validation

import (
	"encoding/base64"
	"encoding/json"
	"math"
	"net/mail"
	"net/netip"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxRegexInputBytes bounds the input length passed to regular-expression rules
// to protect against algorithmic complexity / memory exhaustion on adversarial inputs.
const MaxRegexInputBytes = 16 * 1024

func isFiniteFloat(f float64) bool {
	return !math.IsNaN(f) && !math.IsInf(f, 0)
}

// IsEmail validates whether s is a well-formed RFC 5322 / HTML5 email address
// with a non-empty local part, '@' separator, and valid domain containing at least one dot.
func IsEmail(s string) bool {
	if len(s) < 3 || len(s) > 254 {
		return false
	}
	at := strings.LastIndexByte(s, '@')
	if at <= 0 || at == len(s)-1 {
		return false
	}
	local := s[:at]
	domain := s[at+1:]
	if len(local) > 64 || len(domain) > 253 || !strings.Contains(domain, ".") {
		return false
	}
	if !IsHostname(domain) {
		return false
	}
	// Fast zero-allocation check for standard unquoted addr-spec local parts (RFC 5322 atext + interior dots)
	if isStandardEmailLocalPart(local) {
		return true
	}
	if strings.ContainsAny(s, " \t\r\n") {
		return false
	}
	addr, err := mail.ParseAddress(s)
	return err == nil && addr.Address == s
}

func isStandardEmailLocalPart(local string) bool {
	if len(local) == 0 || local[0] == '.' || local[len(local)-1] == '.' {
		return false
	}
	prevDot := false
	for i := 0; i < len(local); i++ {
		c := local[i]
		if c == '.' {
			if prevDot {
				return false
			}
			prevDot = true
			continue
		}
		prevDot = false
		if isAlphaNumASCII(c) {
			continue
		}
		switch c {
		case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '/', '=', '?', '^', '_', '`', '{', '|', '}', '~':
			continue
		default:
			return false
		}
	}
	return true
}

// IsURL validates whether s is a well-formed absolute URL with a scheme and host.
func IsURL(s string) bool {
	if len(s) == 0 || len(s) > 2048 || strings.ContainsAny(s, " \t\r\n") {
		return false
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return false
	}
	return true
}

// IsHTTPURL validates whether s is an absolute http:// or https:// URL with a non-empty host
// and no embedded user:password credentials.
func IsHTTPURL(s string) bool {
	if strings.HasPrefix(s, "https://") {
		return isCleanHTTPAuthorityAndPath(s[8:])
	}
	if strings.HasPrefix(s, "http://") {
		return isCleanHTTPAuthorityAndPath(s[7:])
	}
	return false
}

// IsHTTPSURL validates whether s is an absolute https:// URL with a non-empty host
// and no embedded user:password credentials.
func IsHTTPSURL(s string) bool {
	if strings.HasPrefix(s, "https://") {
		return isCleanHTTPAuthorityAndPath(s[8:])
	}
	return false
}

func isCleanHTTPAuthorityAndPath(rest string) bool {
	if len(rest) == 0 || len(rest) > 2040 {
		return false
	}
	for i := 0; i < len(rest); i++ {
		if rest[i] <= 0x20 || rest[i] == 0x7F {
			return false
		}
	}
	authority := rest
	if idx := strings.IndexAny(rest, "/?#"); idx >= 0 {
		authority = rest[:idx]
	}
	if authority == "" || strings.IndexByte(authority, '@') >= 0 {
		return false
	}
	host := authority
	if strings.HasPrefix(authority, "[") {
		closeIdx := strings.IndexByte(authority, ']')
		if closeIdx < 0 {
			return false
		}
		ipv6 := authority[1:closeIdx]
		if !IsIPv6(ipv6) {
			return false
		}
		if closeIdx+1 < len(authority) {
			if authority[closeIdx+1] != ':' || !isValidPortString(authority[closeIdx+2:]) {
				return false
			}
		}
		return true
	}
	if colonIdx := strings.LastIndexByte(authority, ':'); colonIdx >= 0 {
		host = authority[:colonIdx]
		if !isValidPortString(authority[colonIdx+1:]) {
			return false
		}
	}
	return IsHostname(host) || IsIPv4(host)
}

func isValidPortString(port string) bool {
	if len(port) == 0 || len(port) > 5 {
		return false
	}
	n := 0
	for i := 0; i < len(port); i++ {
		if port[i] < '0' || port[i] > '9' {
			return false
		}
		n = n*10 + int(port[i]-'0')
	}
	return n >= 1 && n <= 65535
}

// IsUUID validates canonical 36-character UUID strings (xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx)
// with zero allocations.
func IsUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < 36; i++ {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if s[i] != '-' {
				return false
			}
			continue
		}
		if !isHexByte(s[i]) {
			return false
		}
	}
	return true
}

// IsULID validates 26-character Crockford Base32 ULID strings with zero allocations.
func IsULID(s string) bool {
	if len(s) != 26 {
		return false
	}
	// First character of a 128-bit ULID cannot exceed '7'
	if s[0] < '0' || s[0] > '7' {
		return false
	}
	for i := 0; i < 26; i++ {
		c := s[i]
		if (c >= '0' && c <= '9') || (c >= 'A' && c <= 'Z' && c != 'I' && c != 'L' && c != 'O' && c != 'U') ||
			(c >= 'a' && c <= 'z' && c != 'i' && c != 'l' && c != 'o' && c != 'u') {
			continue
		}
		return false
	}
	return true
}

// IsIP validates whether s is a valid IPv4 or IPv6 address using net/netip.
func IsIP(s string) bool {
	if len(s) == 0 || len(s) > 64 {
		return false
	}
	addr, err := netip.ParseAddr(s)
	return err == nil && addr.IsValid()
}

// IsIPv4 validates whether s is a valid IPv4 address.
func IsIPv4(s string) bool {
	if len(s) == 0 || len(s) > 15 {
		return false
	}
	addr, err := netip.ParseAddr(s)
	return err == nil && addr.Is4()
}

// IsIPv6 validates whether s is a valid IPv6 address.
func IsIPv6(s string) bool {
	if len(s) == 0 || len(s) > 64 {
		return false
	}
	addr, err := netip.ParseAddr(s)
	return err == nil && addr.Is6()
}

// IsCIDR validates whether s is a valid IPv4 or IPv6 CIDR prefix (e.g. "10.0.0.0/8").
func IsCIDR(s string) bool {
	if len(s) == 0 || len(s) > 68 {
		return false
	}
	p, err := netip.ParsePrefix(s)
	return err == nil && p.IsValid()
}

// IsHostname validates RFC 1123 hostnames (1..253 chars, labels 1..63 chars, alphanumeric + interior hyphens)
// with zero allocations.
func IsHostname(s string) bool {
	s = strings.TrimSuffix(s, ".")
	if len(s) == 0 || len(s) > 253 {
		return false
	}
	labelLen := 0
	lastChar := byte(0)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '.' {
			if labelLen == 0 || labelLen > 63 || lastChar == '-' {
				return false
			}
			labelLen = 0
			lastChar = c
			continue
		}
		if c == '-' {
			if labelLen == 0 {
				return false
			}
			labelLen++
			lastChar = c
			continue
		}
		if !isAlphaNumASCII(c) {
			return false
		}
		labelLen++
		if labelLen > 63 {
			return false
		}
		lastChar = c
	}
	return labelLen > 0 && labelLen <= 63 && lastChar != '-'
}

// IsSlug validates lowercase URL slugs (a-z, 0-9, with single interior hyphens) with zero allocations.
func IsSlug(s string) bool {
	if len(s) == 0 || len(s) > 256 {
		return false
	}
	prevHyphen := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '-' {
			if i == 0 || i == len(s)-1 || prevHyphen {
				return false
			}
			prevHyphen = true
			continue
		}
		prevHyphen = false
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}

// IsAlpha reports whether s is non-empty and contains only Unicode letters.
func IsAlpha(s string) bool {
	if s == "" || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if !unicode.IsLetter(r) {
			return false
		}
	}
	return true
}

// IsAlphaNum reports whether s is non-empty and contains only Unicode letters and digits.
func IsAlphaNum(s string) bool {
	if s == "" || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

// IsASCII reports whether s contains only 7-bit ASCII characters (0x00..0x7F).
func IsASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] > 0x7F {
			return false
		}
	}
	return true
}

// IsNumericString reports whether s is non-empty and contains only ASCII digits ('0'..'9').
func IsNumericString(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// IsHex reports whether s is non-empty and contains only hexadecimal characters.
func IsHex(s string) bool {
	s = strings.TrimPrefix(strings.TrimPrefix(s, "0x"), "0X")
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isHexByte(s[i]) {
			return false
		}
	}
	return true
}

// IsBase64 reports whether s is a valid standard or URL-safe Base64 string.
func IsBase64(s string) bool {
	if len(s) == 0 || len(s) > 65536 {
		return false
	}
	if _, err := base64.StdEncoding.DecodeString(s); err == nil {
		return true
	}
	if _, err := base64.RawURLEncoding.DecodeString(s); err == nil {
		return true
	}
	return false
}

// IsSemVer validates Semantic Versioning 2.0.0 strings (optional 'v' prefix, MAJOR.MINOR.PATCH[-prerelease][+build]).
func IsSemVer(s string) bool {
	s = strings.TrimPrefix(s, "v")
	if len(s) < 5 || len(s) > 128 {
		return false
	}
	// Strip optional +build metadata
	if plusIdx := strings.IndexByte(s, '+'); plusIdx >= 0 {
		build := s[plusIdx+1:]
		if build == "" || !isValidSemVerIdentifiers(build, false) {
			return false
		}
		s = s[:plusIdx]
	}
	// Strip optional -prerelease
	if dashIdx := strings.IndexByte(s, '-'); dashIdx >= 0 {
		pre := s[dashIdx+1:]
		if pre == "" || !isValidSemVerIdentifiers(pre, true) {
			return false
		}
		s = s[:dashIdx]
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return false
	}
	for _, p := range parts {
		if !IsNumericString(p) {
			return false
		}
		if len(p) > 1 && p[0] == '0' {
			return false
		}
	}
	return true
}

func isValidSemVerIdentifiers(s string, disallowLeadingZeroNumeric bool) bool {
	parts := strings.Split(s, ".")
	for _, p := range parts {
		if len(p) == 0 {
			return false
		}
		allDigits := true
		for i := 0; i < len(p); i++ {
			c := p[i]
			if !(c == '-' || isAlphaNumASCII(c)) {
				return false
			}
			if c < '0' || c > '9' {
				allDigits = false
			}
		}
		if disallowLeadingZeroNumeric && allDigits && len(p) > 1 && p[0] == '0' {
			return false
		}
	}
	return true
}

// IsJSON reports whether s is syntactically valid JSON (bounded to 1 MiB).
func IsJSON(s string) bool {
	if len(s) == 0 || len(s) > 1024*1024 {
		return false
	}
	return json.Valid([]byte(s))
}

// IsLuhn validates a numeric string (such as a payment card or IMEI) using the Luhn mod-10 algorithm.
func IsLuhn(s string) bool {
	if len(s) < 8 || len(s) > 32 {
		return false
	}
	sum := 0
	digits := 0
	double := false
	for i := len(s) - 1; i >= 0; i-- {
		c := s[i]
		if c == ' ' || c == '-' {
			continue
		}
		if c < '0' || c > '9' {
			return false
		}
		d := int(c - '0')
		if double {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
		digits++
		double = !double
	}
	return digits >= 8 && digits <= 19 && sum%10 == 0
}

// IsE164 validates strict ITU-T E.164 phone numbers (+[1-9]\d{6,14}) with zero allocations.
func IsE164(s string) bool {
	if len(s) < 8 || len(s) > 16 || s[0] != '+' {
		return false
	}
	if s[1] < '1' || s[1] > '9' {
		return false
	}
	for i := 2; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

var validISO3166Alpha2 = map[string]bool{
	"US": true, "CA": true, "MX": true, "BR": true, "AR": true, "CL": true, "CO": true, "PE": true,
	"GB": true, "IE": true, "FR": true, "DE": true, "IT": true, "ES": true, "PT": true, "NL": true,
	"BE": true, "CH": true, "AT": true, "SE": true, "NO": true, "DK": true, "FI": true, "PL": true,
	"CZ": true, "GR": true, "RO": true, "UA": true, "TR": true, "IL": true, "AE": true, "SA": true,
	"EG": true, "ZA": true, "NG": true, "KE": true, "GH": true, "IN": true, "SG": true, "MY": true,
	"ID": true, "TH": true, "PH": true, "VN": true, "CN": true, "HK": true, "TW": true, "JP": true,
	"KR": true, "AU": true, "NZ": true, "RU": true, "KZ": true, "PR": true, "DO": true, "JM": true,
}

// IsISO3166Alpha2 validates 2-letter uppercase ISO 3166-1 alpha-2 country codes.
func IsISO3166Alpha2(s string) bool {
	if len(s) != 2 {
		return false
	}
	return validISO3166Alpha2[strings.ToUpper(s)]
}

var validISO4217 = map[string]bool{
	"USD": true, "EUR": true, "GBP": true, "CAD": true, "AUD": true, "NZD": true, "JPY": true,
	"CHF": true, "SEK": true, "NOK": true, "DKK": true, "PLN": true, "CZK": true, "BRL": true,
	"MXN": true, "ARS": true, "CLP": true, "COP": true, "PEN": true, "INR": true, "SGD": true,
	"HKD": true, "TWD": true, "KRW": true, "CNY": true, "ZAR": true, "NGN": true, "KES": true,
	"AED": true, "SAR": true, "ILS": true, "TRY": true, "PHP": true, "THB": true, "IDR": true,
}

// IsISO4217Currency validates 3-letter uppercase ISO 4217 currency codes.
func IsISO4217Currency(s string) bool {
	if len(s) != 3 {
		return false
	}
	return validISO4217[strings.ToUpper(s)]
}

// PasswordPolicy defines password complexity requirements.
type PasswordPolicy struct {
	MinLength      int
	MaxLength      int
	RequireUpper   bool
	RequireLower   bool
	RequireDigit   bool
	RequireSymbol  bool
}

// DefaultPasswordPolicy returns a standard complexity policy (8..128 runes, upper, lower, digit, symbol).
func DefaultPasswordPolicy() PasswordPolicy {
	return PasswordPolicy{
		MinLength:     8,
		MaxLength:     128,
		RequireUpper:  true,
		RequireLower:  true,
		RequireDigit:  true,
		RequireSymbol: true,
	}
}

// CheckPasswordStrength verifies s against a PasswordPolicy without logging or returning the password value.
func CheckPasswordStrength(s string, p PasswordPolicy) bool {
	if !utf8.ValidString(s) {
		return false
	}
	runes := utf8.RuneCountInString(s)
	if p.MinLength > 0 && runes < p.MinLength {
		return false
	}
	if p.MaxLength > 0 && runes > p.MaxLength {
		return false
	}
	var hasUpper, hasLower, hasDigit, hasSymbol bool
	for _, r := range s {
		switch {
		case unicode.IsUpper(r):
			hasUpper = true
		case unicode.IsLower(r):
			hasLower = true
		case unicode.IsDigit(r):
			hasDigit = true
		case unicode.IsPunct(r) || unicode.IsSymbol(r):
			hasSymbol = true
		}
	}
	if p.RequireUpper && !hasUpper {
		return false
	}
	if p.RequireLower && !hasLower {
		return false
	}
	if p.RequireDigit && !hasDigit {
		return false
	}
	if p.RequireSymbol && !hasSymbol {
		return false
	}
	return true
}

func isHexByte(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func isAlphaNumASCII(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}
