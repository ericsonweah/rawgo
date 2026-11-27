package phone

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
)

// DefaultMaxInputBytes bounds the maximum raw phone input string length to prevent CPU/allocation abuse.
const DefaultMaxInputBytes = 128

// Sentinel errors returned during parsing and validation.
var (
	ErrEmptyInput            = errors.New("phone: input string is empty")
	ErrInputTooLong          = errors.New("phone: input exceeds maximum allowed byte length")
	ErrInvalidSyntax         = errors.New("phone: input contains invalid characters or malformed syntax")
	ErrAmbiguousRegion       = errors.New("phone: national number requires an explicit DefaultRegion")
	ErrInvalidCountryCode    = errors.New("phone: unrecognized or unsupported ITU-T country calling code")
	ErrInvalidLength         = errors.New("phone: national significant number length is invalid for region")
	ErrInvalidNationalPrefix = errors.New("phone: national significant number prefix is unassigned in region")
	ErrReservedTestNumber    = errors.New("phone: number belongs to a reserved test or fictional range")
)

// OwnershipDisclaimer explicitly reminds callers that numbering-plan validity never proves line activation or user ownership.
const OwnershipDisclaimer = "Numbering-plan validity confirms structural and prefix assignment only; it does not prove carrier activation, reachability, or user ownership."

// PhoneNumber is an immutable, canonical representation of a parsed telephone number.
// Digits are always stored textually to preserve significant leading zeros and country prefixes.
type PhoneNumber struct {
	RawInput                  string     `json:"raw_input"`
	E164                      string     `json:"e164"`
	CallingCode               string     `json:"calling_code"`
	NationalSignificantNumber string     `json:"national_significant_number"`
	LeadingZeroCount          int        `json:"leading_zero_count,omitempty"`
	Extension                 string     `json:"extension,omitempty"`
	RegionISO2                string     `json:"region_iso2"`
	CountryName               string     `json:"country_name"`
	Type                      NumberType `json:"type"`
	IsReservedTest            bool       `json:"is_reserved_test"`
	MetadataVersion           string     `json:"metadata_version"`
}

// String returns the canonical E.164 representation of the phone number.
func (p PhoneNumber) String() string {
	return p.E164
}

// IsZero reports whether the PhoneNumber is uninitialized.
func (p PhoneNumber) IsZero() bool {
	return p.E164 == "" && p.NationalSignificantNumber == ""
}

// Format renders the PhoneNumber using the requested FormatStyle and the default registry.
func (p PhoneNumber) Format(style FormatStyle) string {
	return FormatWithRegistry(p, style, DefaultRegistry())
}

// Masked returns a privacy-safe redacted representation preserving the calling code and last 4 digits.
func (p PhoneNumber) Masked() string {
	return Mask(p)
}

// ParseOptions configures phone number parsing and validation behavior.
type ParseOptions struct {
	// DefaultRegion is the ISO 3166-1 alpha-2 country code assumed when the input does not include an international prefix.
	DefaultRegion string
	// Registry overrides DefaultRegistry() when non-nil.
	Registry *MetadataRegistry
	// AllowAlphaKeypad enables ITU E.161 vanity letter-to-digit conversion (e.g., "1-800-FLOWERS").
	AllowAlphaKeypad bool
	// RejectReservedTest causes ParseWithOptions to return ErrReservedTestNumber for fictional/test ranges (e.g., 555-01XX).
	RejectReservedTest bool
	// MaxInputBytes overrides DefaultMaxInputBytes when > 0.
	MaxInputBytes int
}

// ValidationResult provides a multi-tier diagnostic breakdown of a phone number candidate.
type ValidationResult struct {
	RawInput               string      `json:"raw_input"`
	DefaultRegion          string      `json:"default_region,omitempty"`
	SyntacticallyParseable bool        `json:"syntactically_parseable"`
	IsPossibleLength       bool        `json:"is_possible_length"`
	IsValidForRegion       bool        `json:"is_valid_for_region"`
	IsReservedTestNumber   bool        `json:"is_reserved_test_number"`
	IsEmergencyNumber      bool        `json:"is_emergency_number"`
	IsShortCode            bool        `json:"is_short_code"`
	OwnershipVerified      bool        `json:"ownership_verified"`
	VerificationDisclaimer string      `json:"verification_disclaimer"`
	Number                 PhoneNumber `json:"number,omitempty"`
	Reason                 string      `json:"reason,omitempty"`
}

// SpecialServiceResult describes an emergency number or carrier short code that is valid for
// local dialing in a specific region but is not routable as a global E.164 subscriber number.
type SpecialServiceResult struct {
	RawInput    string     `json:"raw_input"`
	RegionISO2  string     `json:"region_iso2"`
	Digits      string     `json:"digits"`
	IsEmergency bool       `json:"is_emergency"`
	IsShortCode bool       `json:"is_short_code"`
	Type        NumberType `json:"type"`
}

// Parse parses a phone number string using the given default ISO2 region and DefaultRegistry().
// If rawInput is in international format (e.g. "+442079460958"), defaultRegion may be empty.
func Parse(rawInput string, defaultRegion string) (PhoneNumber, error) {
	return ParseWithOptions(rawInput, ParseOptions{
		DefaultRegion: defaultRegion,
		Registry:      DefaultRegistry(),
	})
}

// ParseWithOptions parses a phone number string with full control over region defaults, vanity keypad
// handling, reserved test number rejection, and metadata registry selection.
func ParseWithOptions(rawInput string, opts ParseOptions) (PhoneNumber, error) {
	maxBytes := opts.MaxInputBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxInputBytes
	}
	if len(rawInput) > maxBytes {
		return PhoneNumber{}, ErrInputTooLong
	}

	reg := opts.Registry
	if reg == nil {
		reg = DefaultRegistry()
	}

	trimmed := strings.TrimSpace(rawInput)
	if trimmed == "" {
		return PhoneNumber{}, ErrEmptyInput
	}

	// Normalize Unicode digits and full-width plus signs while rejecting control chars.
	normalized, err := normalizeRunes(trimmed)
	if err != nil {
		return PhoneNumber{}, err
	}

	// Strip and parse RFC 3966 "tel:" scheme and parameters if present.
	working, uriExt, phoneContext, isTelURI, err := parseTelURI(normalized)
	if err != nil {
		return PhoneNumber{}, err
	}

	// Extract human-written extension from the tail if not already extracted via RFC 3966.
	working, tailExt, err := extractExtension(working)
	if err != nil {
		return PhoneNumber{}, err
	}
	ext := uriExt
	if ext == "" {
		ext = tailExt
	} else if tailExt != "" && tailExt != uriExt {
		return PhoneNumber{}, ErrInvalidSyntax
	}

	// Apply phone-context if supplied by RFC 3966 URI.
	if isTelURI && phoneContext != "" && !strings.HasPrefix(working, "+") {
		if strings.HasPrefix(phoneContext, "+") {
			working = phoneContext + working
		}
	}

	// Strip parenthesized trunk zero in international numbers, e.g. "+44 (0) 20 7946 0123".
	if strings.HasPrefix(working, "+") {
		working = strings.Replace(working, "(0)", "", 1)
	}

	// Convert vanity keypad letters or validate characters.
	cleaned, hasPlus, err := cleanDialCharacters(working, opts.AllowAlphaKeypad)
	if err != nil {
		return PhoneNumber{}, err
	}
	if cleaned == "" {
		return PhoneNumber{}, ErrInvalidSyntax
	}

	defaultISO2 := strings.ToUpper(strings.TrimSpace(opts.DefaultRegion))
	var defaultPlan RegionPlan
	var hasDefaultPlan bool
	if defaultISO2 != "" {
		defaultPlan, hasDefaultPlan = reg.RegionByISO2(defaultISO2)
		if !hasDefaultPlan {
			return PhoneNumber{}, fmt.Errorf("%w: %s", ErrRegionNotFound, defaultISO2)
		}
	}

	// Determine whether input starts with an international exit prefix (IDD) instead of '+'.
	if !hasPlus {
		if stripped, ok := stripInternationalExitPrefix(cleaned, defaultPlan, hasDefaultPlan); ok {
			cleaned = stripped
			hasPlus = true
		}
	}

	var callingCode string
	var nsn string
	var plan RegionPlan

	if hasPlus {
		// International number: extract 1-, 2-, or 3-digit ITU calling code.
		cc, rem, matched := extractCallingCode(cleaned, reg)
		if !matched {
			return PhoneNumber{}, ErrInvalidCountryCode
		}
		callingCode = cc
		nsn = rem

		// Resolve initial candidate plan to check trunk prefix rules.
		candPlan, ok := reg.ResolveSharedCallingCodeRegion(callingCode, nsn)
		if !ok {
			return PhoneNumber{}, ErrInvalidCountryCode
		}
		// If the caller supplied "+4402079460123" (including trunk '0' when LeadingZeroSignificant is false)
		// and stripping the trunk prefix produces a valid NSN length whereas keeping it does not, strip it.
		if !candPlan.LeadingZeroSignificant && candPlan.TrunkPrefix != "" && strings.HasPrefix(nsn, candPlan.TrunkPrefix) {
			withoutTrunk := strings.TrimPrefix(nsn, candPlan.TrunkPrefix)
			if !containsInt(candPlan.PossibleLengths, len(nsn)) && containsInt(candPlan.PossibleLengths, len(withoutTrunk)) {
				nsn = withoutTrunk
			}
		}
		// Re-resolve shared calling code region after any trunk stripping.
		resolvedPlan, ok := reg.ResolveSharedCallingCodeRegion(callingCode, nsn)
		if !ok {
			return PhoneNumber{}, ErrInvalidCountryCode
		}
		plan = resolvedPlan
	} else {
		// National number: requires an explicit DefaultRegion.
		if !hasDefaultPlan {
			return PhoneNumber{}, ErrAmbiguousRegion
		}
		plan = defaultPlan
		callingCode = plan.CallingCode
		nsn = stripNationalTrunkPrefix(cleaned, plan)

		// If the default region shares a calling code (e.g. DefaultRegion="US" but user entered a Canadian or PR area code),
		// preserve the explicit default region if the area code is valid for it, or disambiguate within the shared calling code plan.
		if resolved, ok := reg.ResolveSharedCallingCodeRegion(callingCode, nsn); ok && resolved.ISO2 != plan.ISO2 {
			// If the explicit default region is the primary region (e.g. US for +1) and the area code belongs to CA/PR/etc.,
			// resolve to the specific territory plan.
			if plan.IsPrimaryForCode {
				plan = resolved
			}
		}
	}

	// Enforce ITU-T E.164 total length limit (max 15 digits including calling code, min 4).
	totalDigits := len(callingCode) + len(nsn)
	if totalDigits > 15 || len(nsn) == 0 {
		return PhoneNumber{}, ErrInvalidLength
	}
	if !containsInt(plan.PossibleLengths, len(nsn)) {
		return PhoneNumber{}, ErrInvalidLength
	}

	numType, isReserved := classifyNumberType(plan, nsn)
	if numType == TypeUnknown {
		return PhoneNumber{}, ErrInvalidNationalPrefix
	}
	if isReserved && opts.RejectReservedTest {
		return PhoneNumber{}, ErrReservedTestNumber
	}

	leadingZeros := 0
	for leadingZeros < len(nsn) && nsn[leadingZeros] == '0' {
		leadingZeros++
	}

	return PhoneNumber{
		RawInput:                  rawInput,
		E164:                      "+" + callingCode + nsn,
		CallingCode:               callingCode,
		NationalSignificantNumber: nsn,
		LeadingZeroCount:          leadingZeros,
		Extension:                 ext,
		RegionISO2:                plan.ISO2,
		CountryName:               plan.CountryName,
		Type:                      numType,
		IsReservedTest:            isReserved,
		MetadataVersion:           reg.Version(),
	}, nil
}

// Validate performs multi-tier validation of rawInput using defaultRegion and DefaultRegistry().
// It never panics and returns a structured ValidationResult explaining syntactic, length, regional,
// test-range, emergency/short-code, and ownership-verification status.
func Validate(rawInput string, defaultRegion string) ValidationResult {
	return ValidateWithOptions(rawInput, ParseOptions{
		DefaultRegion: defaultRegion,
		Registry:      DefaultRegistry(),
	})
}

// ValidateWithOptions performs multi-tier validation with custom ParseOptions.
func ValidateWithOptions(rawInput string, opts ParseOptions) ValidationResult {
	reg := opts.Registry
	if reg == nil {
		reg = DefaultRegistry()
	}

	res := ValidationResult{
		RawInput:               rawInput,
		DefaultRegion:          strings.ToUpper(strings.TrimSpace(opts.DefaultRegion)),
		VerificationDisclaimer: OwnershipDisclaimer,
	}

	// Check special service numbers (emergency / short code) first if DefaultRegion is provided.
	if res.DefaultRegion != "" {
		if spec, ok := ValidateSpecialServiceWithRegistry(rawInput, res.DefaultRegion, reg); ok {
			res.SyntacticallyParseable = true
			res.IsEmergencyNumber = spec.IsEmergency
			res.IsShortCode = spec.IsShortCode
			if spec.IsEmergency {
				res.Reason = "emergency service number (local dialing only; not an E.164 subscriber number)"
			} else {
				res.Reason = "carrier short code (local dialing only; not an E.164 subscriber number)"
			}
			return res
		}
	}

	parseOpts := opts
	parseOpts.RejectReservedTest = false
	num, err := ParseWithOptions(rawInput, parseOpts)
	if err == nil {
		res.SyntacticallyParseable = true
		res.IsPossibleLength = true
		res.IsValidForRegion = !num.IsReservedTest || !opts.RejectReservedTest
		res.IsReservedTestNumber = num.IsReservedTest
		res.Number = num
		if num.IsReservedTest {
			res.Reason = "reserved fictional/test number range"
			if opts.RejectReservedTest {
				res.IsValidForRegion = false
			}
		}
		return res
	}

	res.Reason = err.Error()
	if errors.Is(err, ErrInvalidNationalPrefix) {
		res.SyntacticallyParseable = true
		res.IsPossibleLength = true
	} else if errors.Is(err, ErrInvalidLength) {
		res.SyntacticallyParseable = true
	}
	return res
}

// ValidateSpecialService checks whether rawInput is a recognized emergency number (e.g., 911, 112, 999, 000)
// or short code in regionISO2. Emergency and short-code numbers are intentionally distinct from E.164 numbers.
func ValidateSpecialService(rawInput string, regionISO2 string) (SpecialServiceResult, bool) {
	return ValidateSpecialServiceWithRegistry(rawInput, regionISO2, DefaultRegistry())
}

// ValidateSpecialServiceWithRegistry checks emergency and short-code numbers against a specific MetadataRegistry.
func ValidateSpecialServiceWithRegistry(rawInput string, regionISO2 string, reg *MetadataRegistry) (SpecialServiceResult, bool) {
	if reg == nil {
		reg = DefaultRegistry()
	}
	plan, ok := reg.RegionByISO2(strings.TrimSpace(regionISO2))
	if !ok {
		return SpecialServiceResult{}, false
	}
	norm, err := normalizeRunes(strings.TrimSpace(rawInput))
	if err != nil || norm == "" || strings.HasPrefix(norm, "+") {
		return SpecialServiceResult{}, false
	}
	digits, hasPlus, err := cleanDialCharacters(norm, false)
	if err != nil || hasPlus || len(digits) < 2 || len(digits) > 6 {
		return SpecialServiceResult{}, false
	}

	for _, em := range plan.EmergencyNumbers {
		if digits == em {
			return SpecialServiceResult{
				RawInput:    rawInput,
				RegionISO2:  plan.ISO2,
				Digits:      digits,
				IsEmergency: true,
				Type:        TypeEmergency,
			}, true
		}
	}
	if containsInt(plan.ShortCodeLengths, len(digits)) {
		return SpecialServiceResult{
			RawInput:    rawInput,
			RegionISO2:  plan.ISO2,
			Digits:      digits,
			IsShortCode: true,
			Type:        TypeShortCode,
		}, true
	}
	return SpecialServiceResult{}, false
}

// Format renders a parsed PhoneNumber in the specified FormatStyle using DefaultRegistry().
func Format(num PhoneNumber, style FormatStyle) string {
	return FormatWithRegistry(num, style, DefaultRegistry())
}

// FormatWithRegistry renders a parsed PhoneNumber in the specified FormatStyle using reg.
func FormatWithRegistry(num PhoneNumber, style FormatStyle, reg *MetadataRegistry) string {
	if num.IsZero() {
		return ""
	}
	if reg == nil {
		reg = DefaultRegistry()
	}
	plan, ok := reg.RegionByISO2(num.RegionISO2)
	if !ok {
		plans := reg.RegionsByCallingCode(num.CallingCode)
		if len(plans) > 0 {
			plan = plans[0]
		}
	}

	switch style {
	case FormatE164:
		return "+" + num.CallingCode + num.NationalSignificantNumber

	case FormatInternational:
		grouped := groupDigits(num.NationalSignificantNumber, plan.NationalGroupings, " ")
		base := "+" + num.CallingCode + " " + grouped
		if num.Extension != "" {
			return base + " ext. " + num.Extension
		}
		return base

	case FormatNational:
		base := formatNationalDigits(num.NationalSignificantNumber, plan)
		if num.Extension != "" {
			return base + " ext. " + num.Extension
		}
		return base

	case FormatRFC3966:
		grouped := groupDigits(num.NationalSignificantNumber, plan.NationalGroupings, "-")
		base := "tel:+" + num.CallingCode + "-" + grouped
		if num.Extension != "" {
			return base + ";ext=" + num.Extension
		}
		return base

	default:
		return "+" + num.CallingCode + num.NationalSignificantNumber
	}
}

// FormatDialFrom returns the exact sequence of digits/groups needed to dial target from originRegionISO2.
func FormatDialFrom(target PhoneNumber, originRegionISO2 string) (string, error) {
	return FormatDialFromWithRegistry(target, originRegionISO2, DefaultRegistry())
}

// FormatDialFromWithRegistry formats target for dialing from originRegionISO2 using reg.
func FormatDialFromWithRegistry(target PhoneNumber, originRegionISO2 string, reg *MetadataRegistry) (string, error) {
	if target.IsZero() {
		return "", ErrEmptyInput
	}
	if reg == nil {
		reg = DefaultRegistry()
	}
	originPlan, ok := reg.RegionByISO2(strings.TrimSpace(originRegionISO2))
	if !ok {
		return "", fmt.Errorf("%w: %s", ErrRegionNotFound, originRegionISO2)
	}
	targetPlan, _ := reg.RegionByISO2(target.RegionISO2)

	// Same country or shared calling-code zone (e.g. US <-> CA within NANP +1)
	if originPlan.CallingCode == target.CallingCode {
		if originPlan.CallingCode == "1" && originPlan.ISO2 != target.RegionISO2 {
			// NANP cross-territory dialing uses 1 + NPA-NXX-XXXX
			return "1-" + groupDigits(target.NationalSignificantNumber, targetPlan.NationalGroupings, "-"), nil
		}
		return FormatWithRegistry(target, FormatNational, reg), nil
	}

	grouped := groupDigits(target.NationalSignificantNumber, targetPlan.NationalGroupings, " ")
	idd := originPlan.InternationalPrefix
	if idd == "" {
		return "+" + target.CallingCode + " " + grouped, nil
	}
	return idd + " " + target.CallingCode + " " + grouped, nil
}

// Mask returns a privacy-safe redacted string suitable for logs and UI display (e.g. "+1415***2671").
func Mask(num PhoneNumber) string {
	if num.IsZero() {
		return ""
	}
	nsn := num.NationalSignificantNumber
	n := len(nsn)
	if n <= 4 {
		return "+" + num.CallingCode + strings.Repeat("*", n)
	}
	visibleTail := 4
	if n < 7 {
		visibleTail = 2
	}
	prefixKeep := 0
	if n >= 9 {
		prefixKeep = 2
	}
	maskedCount := n - prefixKeep - visibleTail
	return "+" + num.CallingCode + nsn[:prefixKeep] + strings.Repeat("*", maskedCount) + nsn[n-visibleTail:]
}

// Equal reports whether two PhoneNumber values represent the exact same canonical E.164 destination and extension.
func Equal(a, b PhoneNumber) bool {
	if a.IsZero() || b.IsZero() {
		return false
	}
	return a.E164 == b.E164 && a.Extension == b.Extension
}

// EqualStrings parses both raw strings with defaultRegion and reports whether they resolve to the same canonical number.
func EqualStrings(rawA, rawB, defaultRegion string) bool {
	numA, errA := Parse(rawA, defaultRegion)
	if errA != nil {
		return false
	}
	numB, errB := Parse(rawB, defaultRegion)
	if errB != nil {
		return false
	}
	return Equal(numA, numB)
}

// BatchItemResult holds the outcome of a single entry in ParseBatch.
type BatchItemResult struct {
	Index  int         `json:"index"`
	Number PhoneNumber `json:"number,omitempty"`
	Err    error       `json:"-"`
	Error  string      `json:"error,omitempty"`
}

// ParseBatch parses a slice of raw phone inputs efficiently using a single shared ParseOptions configuration.
func ParseBatch(inputs []string, opts ParseOptions) []BatchItemResult {
	if opts.Registry == nil {
		opts.Registry = DefaultRegistry()
	}
	results := make([]BatchItemResult, len(inputs))
	for i, raw := range inputs {
		num, err := ParseWithOptions(raw, opts)
		if err != nil {
			results[i] = BatchItemResult{
				Index: i,
				Err:   err,
				Error: err.Error(),
			}
		} else {
			results[i] = BatchItemResult{
				Index:  i,
				Number: num,
			}
		}
	}
	return results
}

func normalizeRunes(s string) (string, error) {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r < 0x20 && r != '\t' {
			return "", ErrInvalidSyntax
		}
		switch {
		case r >= '０' && r <= '９': // Full-width ASCII digits
			b.WriteByte(byte('0' + (r - '０')))
		case r >= 0x0660 && r <= 0x0669: // Arabic-Indic digits
			b.WriteByte(byte('0' + (r - 0x0660)))
		case r >= 0x06F0 && r <= 0x06F9: // Extended Arabic-Indic digits
			b.WriteByte(byte('0' + (r - 0x06F0)))
		case r == '＋': // Full-width plus
			b.WriteByte('+')
		case r == '－' || r == '–' || r == '—' || r == '−': // Unicode dashes
			b.WriteByte('-')
		case r == '（':
			b.WriteByte('(')
		case r == '）':
			b.WriteByte(')')
		case unicode.IsSpace(r):
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	return b.String(), nil
}

func parseTelURI(s string) (numberPart, ext, phoneContext string, isTel bool, err error) {
	if len(s) < 4 || !strings.EqualFold(s[:4], "tel:") {
		// Reject other URI schemes such as "http:", "sip:", "javascript:"
		if strings.Contains(s, ":") {
			return "", "", "", false, ErrInvalidSyntax
		}
		return s, "", "", false, nil
	}
	isTel = true
	rest := strings.TrimSpace(s[4:])
	if rest == "" {
		return "", "", "", true, ErrInvalidSyntax
	}

	parts := strings.Split(rest, ";")
	numberPart = strings.TrimSpace(parts[0])
	if numberPart == "" {
		return "", "", "", true, ErrInvalidSyntax
	}

	for _, param := range parts[1:] {
		param = strings.TrimSpace(param)
		if param == "" {
			continue
		}
		kv := strings.SplitN(param, "=", 2)
		if len(kv) != 2 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(kv[0]))
		val := strings.TrimSpace(kv[1])
		switch key {
		case "ext":
			if !isDigitsOnly(val) || len(val) == 0 || len(val) > 16 {
				return "", "", "", true, ErrInvalidSyntax
			}
			ext = val
		case "phone-context":
			phoneContext = val
		}
	}
	return numberPart, ext, phoneContext, true, nil
}

func extractExtension(s string) (mainPart, ext string, err error) {
	lower := strings.ToLower(s)
	markers := []string{";ext=", " extension ", " ext. ", " ext ", " ext.", " ext", " x", "#"}
	for _, m := range markers {
		idx := strings.LastIndex(lower, m)
		if idx <= 0 {
			continue
		}
		candidate := strings.TrimSpace(s[idx+len(m):])
		// Strip trailing closing paren if user wrote "(ext. 123)"
		candidate = strings.TrimSuffix(candidate, ")")
		candidate = strings.TrimSpace(candidate)
		if candidate == "" || !isDigitsOnly(candidate) || len(candidate) > 16 {
			return "", "", ErrInvalidSyntax
		}
		prefix := strings.TrimSpace(s[:idx])
		prefix = strings.TrimSuffix(prefix, "(")
		prefix = strings.TrimSuffix(prefix, ",")
		return strings.TrimSpace(prefix), candidate, nil
	}
	return s, "", nil
}

func cleanDialCharacters(s string, allowAlpha bool) (digits string, hasPlus bool, err error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", false, ErrInvalidSyntax
	}
	if strings.HasPrefix(s, "+") {
		hasPlus = true
		s = strings.TrimSpace(s[1:])
	}

	var b strings.Builder
	b.Grow(len(s))
	openParens := 0
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			b.WriteByte(byte(r))
		case r == ' ' || r == '-' || r == '.' || r == '/':
			// Allowed visual formatting separators
		case r == '(':
			openParens++
		case r == ')':
			if openParens <= 0 {
				return "", false, ErrInvalidSyntax
			}
			openParens--
		case (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z'):
			if !allowAlpha {
				return "", false, ErrInvalidSyntax
			}
			b.WriteByte(alphaToKeypadDigit(r))
		default:
			return "", false, ErrInvalidSyntax
		}
	}
	if openParens != 0 {
		return "", false, ErrInvalidSyntax
	}
	return b.String(), hasPlus, nil
}

func alphaToKeypadDigit(r rune) byte {
	if r >= 'a' && r <= 'z' {
		r -= 'a' - 'A'
	}
	switch {
	case r >= 'A' && r <= 'C':
		return '2'
	case r >= 'D' && r <= 'F':
		return '3'
	case r >= 'G' && r <= 'I':
		return '4'
	case r >= 'J' && r <= 'L':
		return '5'
	case r >= 'M' && r <= 'O':
		return '6'
	case r >= 'P' && r <= 'S':
		return '7'
	case r >= 'T' && r <= 'V':
		return '8'
	case r >= 'W' && r <= 'Z':
		return '9'
	default:
		return '0'
	}
}

func stripInternationalExitPrefix(digits string, defaultPlan RegionPlan, hasDefault bool) (string, bool) {
	// Universal ITU-T "00" international exit prefix (no national fixed/mobile number starts with "00" except emergency "000" which has length 3).
	if strings.HasPrefix(digits, "00") && len(digits) > 6 && !strings.HasPrefix(digits, "0011") {
		return digits[2:], true
	}
	if hasDefault && defaultPlan.InternationalPrefix != "" {
		idd := defaultPlan.InternationalPrefix
		if strings.HasPrefix(digits, idd) && len(digits) > len(idd)+6 {
			return digits[len(idd):], true
		}
	}
	return digits, false
}

func extractCallingCode(digits string, reg *MetadataRegistry) (callingCode, rest string, ok bool) {
	// ITU-T E.164 calling codes are 1, 2, or 3 digits and never start with '0'.
	if len(digits) < 4 || digits[0] == '0' {
		return "", "", false
	}
	for ccLen := 1; ccLen <= 3 && ccLen < len(digits); ccLen++ {
		cc := digits[:ccLen]
		if reg.HasCallingCode(cc) {
			return cc, digits[ccLen:], true
		}
	}
	return "", "", false
}

func stripNationalTrunkPrefix(digits string, plan RegionPlan) string {
	if plan.LeadingZeroSignificant || plan.TrunkPrefix == "" {
		return digits
	}
	if strings.HasPrefix(digits, plan.TrunkPrefix) {
		without := digits[len(plan.TrunkPrefix):]
		// Strip the trunk prefix if doing so yields a valid NSN length, or if keeping it exceeds valid NSN lengths.
		if containsInt(plan.PossibleLengths, len(without)) || !containsInt(plan.PossibleLengths, len(digits)) {
			return without
		}
	}
	return digits
}

func classifyNumberType(plan RegionPlan, nsn string) (NumberType, bool) {
	isReserved := matchesAnyPrefix(nsn, plan.ReservedTestPrefixes)
	if !isReserved {
		for _, sub := range plan.ReservedSubstrings {
			// In NANP (+1), 10-digit numbers with NXX-XXXX starting with "55501" (i.e. nsn[3:8] == "55501") are reserved fictional numbers.
			if sub == "55501" && len(nsn) == 10 && nsn[3:8] == "55501" {
				isReserved = true
				break
			}
		}
	}
	if isReserved {
		return TypeReservedTest, true
	}

	if matchesAnyPrefix(nsn, plan.TollFreePrefixes) {
		return TypeTollFree, false
	}
	if matchesAnyPrefix(nsn, plan.PremiumRatePrefixes) {
		return TypePremiumRate, false
	}
	if matchesAnyPrefix(nsn, plan.SharedCostPrefixes) {
		return TypeSharedCost, false
	}
	if matchesAnyPrefix(nsn, plan.VoIPPrefixes) {
		return TypeVoIP, false
	}
	if matchesAnyPrefix(nsn, plan.PersonalNumberPrefixes) {
		return TypePersonalNumber, false
	}

	// Special disambiguation for Brazil (+55): 11-digit NSNs with 3rd digit '9' are mobile; 10-digit NSNs are fixed-line.
	if plan.ISO2 == "BR" {
		if len(nsn) == 11 && matchesAnyPrefix(nsn, plan.MobilePrefixes) {
			return TypeMobile, false
		}
		if len(nsn) == 10 && matchesAnyPrefix(nsn, plan.FixedLinePrefixes) {
			return TypeFixedLine, false
		}
		return TypeUnknown, false
	}

	isMobile := matchesAnyPrefix(nsn, plan.MobilePrefixes)
	isFixed := matchesAnyPrefix(nsn, plan.FixedLinePrefixes)
	isFixedOrMobile := matchesAnyPrefix(nsn, plan.FixedOrMobilePrefixes)

	switch {
	case isMobile && !isFixed:
		return TypeMobile, false
	case isFixed && !isMobile:
		return TypeFixedLine, false
	case (isMobile && isFixed) || isFixedOrMobile:
		// For NANP (+1), ensure neither NPA (first 3 digits) nor NXX (digits 3..6) starts with '0' or '1'.
		if plan.CallingCode == "1" && len(nsn) == 10 {
			if nsn[0] == '0' || nsn[0] == '1' || nsn[3] == '0' || nsn[3] == '1' {
				return TypeUnknown, false
			}
		}
		return TypeFixedLineOrMobile, false
	default:
		return TypeUnknown, false
	}
}

func formatNationalDigits(nsn string, plan RegionPlan) string {
	sep := plan.NationalSeparator
	if sep == "" {
		sep = " "
	}
	if plan.NationalUseParens && len(plan.NationalGroupings) >= 2 && len(nsn) >= plan.NationalGroupings[0]+plan.NationalGroupings[1] {
		g0 := plan.NationalGroupings[0]
		area := nsn[:g0]
		rest := groupDigits(nsn[g0:], plan.NationalGroupings[1:], sep)
		return "(" + area + ") " + rest
	}
	dialed := nsn
	if !plan.LeadingZeroSignificant && plan.TrunkPrefix != "" && plan.CallingCode != "1" {
		dialed = plan.TrunkPrefix + nsn
		// Adjust first group length to include the trunk prefix
		if len(plan.NationalGroupings) > 0 {
			groups := append([]int(nil), plan.NationalGroupings...)
			groups[0] += len(plan.TrunkPrefix)
			return groupDigits(dialed, groups, sep)
		}
	}
	return groupDigits(dialed, plan.NationalGroupings, sep)
}

func groupDigits(digits string, groupings []int, sep string) string {
	if len(groupings) == 0 || len(digits) <= groupings[0] {
		return digits
	}
	var parts []string
	pos := 0
	for i, g := range groupings {
		if pos >= len(digits) {
			break
		}
		if i == len(groupings)-1 || pos+g >= len(digits) {
			parts = append(parts, digits[pos:])
			pos = len(digits)
			break
		}
		parts = append(parts, digits[pos:pos+g])
		pos += g
	}
	if pos < len(digits) {
		parts = append(parts, digits[pos:])
	}
	return strings.Join(parts, sep)
}

func containsInt(list []int, target int) bool {
	for _, v := range list {
		if v == target {
			return true
		}
	}
	return false
}

func isDigitsOnly(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return len(s) > 0
}
