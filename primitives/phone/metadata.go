package phone

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// MetadataVersion identifies the bundled ITU-T E.164 and national numbering-plan release.
const MetadataVersion = "2026.11-itu-e164-rev4"

// NumberType classifies a phone number's service category within a national numbering plan.
type NumberType string

const (
	TypeUnknown           NumberType = "UNKNOWN"
	TypeMobile            NumberType = "MOBILE"
	TypeFixedLine         NumberType = "FIXED_LINE"
	TypeFixedLineOrMobile NumberType = "FIXED_LINE_OR_MOBILE"
	TypeTollFree          NumberType = "TOLL_FREE"
	TypePremiumRate       NumberType = "PREMIUM_RATE"
	TypeSharedCost        NumberType = "SHARED_COST"
	TypeVoIP              NumberType = "VOIP"
	TypePersonalNumber    NumberType = "PERSONAL_NUMBER"
	TypePager             NumberType = "PAGER"
	TypeUAN               NumberType = "UAN"
	TypeEmergency         NumberType = "EMERGENCY"
	TypeShortCode         NumberType = "SHORT_CODE"
	TypeReservedTest      NumberType = "RESERVED_TEST"
)

// FormatStyle specifies how a parsed PhoneNumber should be rendered.
type FormatStyle int

const (
	// FormatE164 renders compact canonical ITU-T E.164 format (e.g., "+14155552671").
	FormatE164 FormatStyle = iota
	// FormatInternational renders human-readable international format (e.g., "+1 415-555-2671").
	FormatInternational
	// FormatNational renders local dialing format with trunk prefix or area parens (e.g., "(415) 555-2671" or "020 7946 0958").
	FormatNational
	// FormatRFC3966 renders standard URI format with optional extension (e.g., "tel:+1-415-555-2671;ext=123").
	FormatRFC3966
)

// RegionPlan defines the national numbering plan rules, prefixes, and formatting metadata
// for an ISO 3166-1 alpha-2 country or territory.
type RegionPlan struct {
	ISO2                   string   `json:"iso2"`
	CountryName            string   `json:"country_name"`
	CallingCode            string   `json:"calling_code"`
	IsPrimaryForCode       bool     `json:"is_primary_for_code"`
	InternationalPrefix    string   `json:"international_prefix"`
	TrunkPrefix            string   `json:"trunk_prefix"`
	LeadingZeroSignificant bool     `json:"leading_zero_significant"`
	PossibleLengths        []int    `json:"possible_lengths"`
	AreaCodes              []string `json:"area_codes,omitempty"`
	MobilePrefixes         []string `json:"mobile_prefixes,omitempty"`
	FixedLinePrefixes      []string `json:"fixed_line_prefixes,omitempty"`
	FixedOrMobilePrefixes  []string `json:"fixed_or_mobile_prefixes,omitempty"`
	TollFreePrefixes       []string `json:"toll_free_prefixes,omitempty"`
	PremiumRatePrefixes    []string `json:"premium_rate_prefixes,omitempty"`
	SharedCostPrefixes     []string `json:"shared_cost_prefixes,omitempty"`
	VoIPPrefixes           []string `json:"voip_prefixes,omitempty"`
	PersonalNumberPrefixes []string `json:"personal_number_prefixes,omitempty"`
	ReservedTestPrefixes   []string `json:"reserved_test_prefixes,omitempty"`
	ReservedSubstrings     []string `json:"reserved_substrings,omitempty"`
	EmergencyNumbers       []string `json:"emergency_numbers,omitempty"`
	ShortCodeLengths       []int    `json:"short_code_lengths,omitempty"`
	NationalGroupings      []int    `json:"national_groupings,omitempty"`
	NationalUseParens      bool     `json:"national_use_parens"`
	NationalSeparator      string   `json:"national_separator"`
	ExampleMobileE164      string   `json:"example_mobile_e164"`
	ExampleFixedE164       string   `json:"example_fixed_e164"`
}

// MetadataRegistry stores and queries national numbering-plan rules in a concurrency-safe manner.
type MetadataRegistry struct {
	mu            sync.RWMutex
	version       string
	byISO2        map[string]RegionPlan
	byCallingCode map[string][]RegionPlan
	areaCodeMap   map[string]map[string]string // callingCode -> areaCodePrefix -> ISO2
}

// NewMetadataRegistry creates an empty MetadataRegistry with the given version identifier.
func NewMetadataRegistry(version string) *MetadataRegistry {
	if strings.TrimSpace(version) == "" {
		version = MetadataVersion
	}
	return &MetadataRegistry{
		version:       version,
		byISO2:        make(map[string]RegionPlan, 64),
		byCallingCode: make(map[string][]RegionPlan, 64),
		areaCodeMap:   make(map[string]map[string]string, 4),
	}
}

// Clone creates an independent deep copy of the registry so callers can register custom or updated
// regional numbering plans without mutating the shared default registry.
func (r *MetadataRegistry) Clone() *MetadataRegistry {
	r.mu.RLock()
	defer r.mu.RUnlock()

	clone := NewMetadataRegistry(r.version)
	for _, plan := range r.byISO2 {
		_ = clone.RegisterRegion(plan)
	}
	return clone
}

// Version returns the metadata release version string.
func (r *MetadataRegistry) Version() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.version
}

// RegisterRegion adds or replaces a RegionPlan in the registry after validating its invariants.
func (r *MetadataRegistry) RegisterRegion(plan RegionPlan) error {
	iso2 := strings.ToUpper(strings.TrimSpace(plan.ISO2))
	if len(iso2) != 2 || iso2[0] < 'A' || iso2[0] > 'Z' || iso2[1] < 'A' || iso2[1] > 'Z' {
		return fmt.Errorf("phone: invalid ISO2 region code %q", plan.ISO2)
	}
	cc := strings.TrimSpace(plan.CallingCode)
	if cc == "" || len(cc) > 3 {
		return fmt.Errorf("phone: invalid calling code %q for region %s", plan.CallingCode, iso2)
	}
	for i := 0; i < len(cc); i++ {
		if cc[i] < '0' || cc[i] > '9' {
			return fmt.Errorf("phone: calling code %q contains non-digits", cc)
		}
	}
	if len(plan.PossibleLengths) == 0 {
		return fmt.Errorf("phone: region %s must specify at least one possible NSN length", iso2)
	}
	for _, l := range plan.PossibleLengths {
		if l < 3 || l > 15-len(cc) {
			return fmt.Errorf("phone: invalid NSN length %d for region %s (calling code +%s)", l, iso2, cc)
		}
	}

	plan.ISO2 = iso2
	plan.CallingCode = cc
	if plan.NationalSeparator == "" {
		plan.NationalSeparator = " "
	}

	lengths := append([]int(nil), plan.PossibleLengths...)
	sort.Ints(lengths)
	plan.PossibleLengths = lengths

	r.mu.Lock()
	defer r.mu.Unlock()

	r.byISO2[iso2] = plan

	existing := r.byCallingCode[cc]
	replaced := false
	for i := range existing {
		if existing[i].ISO2 == iso2 {
			existing[i] = plan
			replaced = true
			break
		}
	}
	if !replaced {
		if plan.IsPrimaryForCode {
			existing = append([]RegionPlan{plan}, existing...)
		} else {
			existing = append(existing, plan)
		}
	}
	r.byCallingCode[cc] = existing

	if len(plan.AreaCodes) > 0 {
		acMap, ok := r.areaCodeMap[cc]
		if !ok {
			acMap = make(map[string]string, len(plan.AreaCodes))
			r.areaCodeMap[cc] = acMap
		}
		for _, ac := range plan.AreaCodes {
			ac = strings.TrimSpace(ac)
			if ac != "" {
				acMap[ac] = iso2
			}
		}
	}
	return nil
}

// RegionByISO2 looks up a RegionPlan by its 2-letter ISO 3166-1 alpha-2 code (case-insensitive).
func (r *MetadataRegistry) RegionByISO2(iso2 string) (RegionPlan, bool) {
	if len(iso2) != 2 {
		return RegionPlan{}, false
	}
	key := strings.ToUpper(iso2)
	r.mu.RLock()
	plan, ok := r.byISO2[key]
	r.mu.RUnlock()
	return plan, ok
}

// HasCallingCode reports whether at least one region is registered for the numeric country calling code
// without allocating a slice copy.
func (r *MetadataRegistry) HasCallingCode(callingCode string) bool {
	r.mu.RLock()
	n := len(r.byCallingCode[callingCode])
	r.mu.RUnlock()
	return n > 0
}

// RegionsByCallingCode returns all RegionPlans sharing the numeric country calling code.
// The primary region for that calling code is always first in the returned slice.
func (r *MetadataRegistry) RegionsByCallingCode(callingCode string) []RegionPlan {
	r.mu.RLock()
	plans := r.byCallingCode[callingCode]
	if len(plans) == 0 {
		r.mu.RUnlock()
		return nil
	}
	out := make([]RegionPlan, len(plans))
	copy(out, plans)
	r.mu.RUnlock()
	return out
}

// ResolveSharedCallingCodeRegion disambiguates the exact ISO2 region for shared calling codes
// (+1 NANP, +7 RU/KZ, +44 GB/JE/GG/IM, etc.) by matching the National Significant Number prefix
// against registered territory area codes before falling back to the primary region.
func (r *MetadataRegistry) ResolveSharedCallingCodeRegion(callingCode, nsn string) (RegionPlan, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	plans := r.byCallingCode[callingCode]
	if len(plans) == 0 {
		return RegionPlan{}, false
	}
	if len(plans) == 1 {
		return plans[0], true
	}

	if acMap, ok := r.areaCodeMap[callingCode]; ok && len(nsn) >= 1 {
		// Check longest prefix first (up to 5 digits, e.g. UK Crown Dependencies 1534, 1481, 1624, 7797, etc.)
		maxCheck := 5
		if len(nsn) < maxCheck {
			maxCheck = len(nsn)
		}
		for prefixLen := maxCheck; prefixLen >= 1; prefixLen-- {
			if iso2, found := acMap[nsn[:prefixLen]]; found {
				if plan, exists := r.byISO2[iso2]; exists {
					return plan, true
				}
			}
		}
	}

	// Next check if only one secondary region matches a specific prefix rule.
	for _, p := range plans {
		if !p.IsPrimaryForCode && matchesAnyPrefix(nsn, p.MobilePrefixes, p.FixedLinePrefixes, p.TollFreePrefixes) {
			return p, true
		}
	}

	// Fall back to primary region for the calling code.
	for _, p := range plans {
		if p.IsPrimaryForCode {
			return p, true
		}
	}
	return plans[0], true
}

// AllRegions returns all registered RegionPlans sorted alphabetically by ISO2 code.
func (r *MetadataRegistry) AllRegions() []RegionPlan {
	r.mu.RLock()
	out := make([]RegionPlan, 0, len(r.byISO2))
	for _, p := range r.byISO2 {
		out = append(out, p)
	}
	r.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		return out[i].ISO2 < out[j].ISO2
	})
	return out
}

func matchesAnyPrefix(nsn string, groups ...[]string) bool {
	for _, group := range groups {
		for _, p := range group {
			if p != "" && strings.HasPrefix(nsn, p) {
				return true
			}
		}
	}
	return false
}

var (
	defaultRegistryOnce sync.Once
	defaultRegistryInst *MetadataRegistry
)

// DefaultRegistry returns the shared, pre-populated ITU-T E.164 and national numbering-plan registry.
func DefaultRegistry() *MetadataRegistry {
	defaultRegistryOnce.Do(func() {
		reg := NewMetadataRegistry(MetadataVersion)
		for _, plan := range builtinRegionPlans() {
			if err := reg.RegisterRegion(plan); err != nil {
				panic(err)
			}
		}
		defaultRegistryInst = reg
	})
	return defaultRegistryInst
}

// ErrRegionNotFound indicates an unknown ISO2 region or calling code.
var ErrRegionNotFound = errors.New("phone: region not found in metadata registry")

func builtinRegionPlans() []RegionPlan {
	// Canadian NANP area codes (comprehensive list of active Canadian NPAs)
	canadianNPAs := []string{
		"204", "226", "236", "249", "250", "263", "289", "306", "343", "354",
		"365", "367", "368", "382", "387", "403", "416", "418", "428", "431",
		"437", "438", "450", "468", "474", "506", "514", "519", "548", "579",
		"581", "584", "587", "604", "613", "639", "647", "672", "683", "705",
		"709", "742", "753", "778", "780", "782", "807", "819", "825", "867",
		"873", "879", "902", "905",
	}

	return []RegionPlan{
		// --- ITU Zone 1: NANP (+1) ---
		{
			ISO2:                "US",
			CountryName:         "United States",
			CallingCode:         "1",
			IsPrimaryForCode:    true,
			InternationalPrefix: "011",
			TrunkPrefix:         "1",
			PossibleLengths:     []int{10},
			FixedOrMobilePrefixes: []string{
				"2", "3", "4", "5", "6", "7", "8", "9",
			},
			TollFreePrefixes:       []string{"800", "833", "844", "855", "866", "877", "888"},
			PremiumRatePrefixes:    []string{"900"},
			PersonalNumberPrefixes: []string{"500", "521", "522", "533", "544", "566", "577", "588"},
			ReservedTestPrefixes:   []string{"55501"},
			ReservedSubstrings:     []string{"55501"}, // Any NPA-555-01XX in NANP is reserved for fictional/test use
			EmergencyNumbers:       []string{"911"},
			ShortCodeLengths:       []int{5, 6},
			NationalGroupings:      []int{3, 3, 4},
			NationalUseParens:      true,
			NationalSeparator:      "-",
			ExampleMobileE164:      "+14155552671",
			ExampleFixedE164:       "+12125552368",
		},
		{
			ISO2:                  "CA",
			CountryName:           "Canada",
			CallingCode:           "1",
			IsPrimaryForCode:      false,
			InternationalPrefix:   "011",
			TrunkPrefix:           "1",
			PossibleLengths:       []int{10},
			AreaCodes:             canadianNPAs,
			FixedOrMobilePrefixes: canadianNPAs,
			TollFreePrefixes:      []string{"800", "833", "844", "855", "866", "877", "888"},
			PremiumRatePrefixes:   []string{"900"},
			ReservedTestPrefixes:  []string{"55501"},
			ReservedSubstrings:    []string{"55501"},
			EmergencyNumbers:      []string{"911"},
			ShortCodeLengths:      []int{5, 6},
			NationalGroupings:     []int{3, 3, 4},
			NationalUseParens:     true,
			NationalSeparator:     "-",
			ExampleMobileE164:     "+14165552671",
			ExampleFixedE164:      "+16135552368",
		},
		{
			ISO2:                  "PR",
			CountryName:           "Puerto Rico",
			CallingCode:           "1",
			IsPrimaryForCode:      false,
			InternationalPrefix:   "011",
			TrunkPrefix:           "1",
			PossibleLengths:       []int{10},
			AreaCodes:             []string{"787", "939"},
			FixedOrMobilePrefixes: []string{"787", "939"},
			TollFreePrefixes:      []string{"800", "833", "844", "855", "866", "877", "888"},
			ReservedSubstrings:    []string{"55501"},
			EmergencyNumbers:      []string{"911"},
			ShortCodeLengths:      []int{5, 6},
			NationalGroupings:     []int{3, 3, 4},
			NationalUseParens:     true,
			NationalSeparator:     "-",
			ExampleMobileE164:     "+17875552671",
			ExampleFixedE164:      "+19395552368",
		},
		{
			ISO2:                  "DO",
			CountryName:           "Dominican Republic",
			CallingCode:           "1",
			IsPrimaryForCode:      false,
			InternationalPrefix:   "011",
			TrunkPrefix:           "1",
			PossibleLengths:       []int{10},
			AreaCodes:             []string{"809", "829", "849"},
			FixedOrMobilePrefixes: []string{"809", "829", "849"},
			TollFreePrefixes:      []string{"800", "888"},
			ReservedSubstrings:    []string{"55501"},
			EmergencyNumbers:      []string{"911"},
			ShortCodeLengths:      []int{4, 5},
			NationalGroupings:     []int{3, 3, 4},
			NationalUseParens:     true,
			NationalSeparator:     "-",
			ExampleMobileE164:     "+18095552671",
			ExampleFixedE164:      "+18295552368",
		},
		{
			ISO2:                "JM",
			CountryName:         "Jamaica",
			CallingCode:         "1",
			IsPrimaryForCode:    false,
			InternationalPrefix: "011",
			TrunkPrefix:         "1",
			PossibleLengths:     []int{10},
			AreaCodes:           []string{"658", "876"},
			MobilePrefixes:      []string{"8762", "8763", "8764", "8765", "8767", "8768", "658"},
			FixedLinePrefixes:   []string{"8766", "8769"},
			TollFreePrefixes:    []string{"800", "888"},
			EmergencyNumbers:    []string{"119", "911"},
			ShortCodeLengths:    []int{4, 5},
			NationalGroupings:   []int{3, 3, 4},
			NationalUseParens:   true,
			NationalSeparator:   "-",
			ExampleMobileE164:   "+18763552671",
			ExampleFixedE164:    "+18769222368",
		},
		{
			ISO2:                "TT",
			CountryName:         "Trinidad and Tobago",
			CallingCode:         "1",
			IsPrimaryForCode:    false,
			InternationalPrefix: "011",
			TrunkPrefix:         "1",
			PossibleLengths:     []int{10},
			AreaCodes:           []string{"868"},
			MobilePrefixes:      []string{"8682", "8683", "8684", "86868", "8687"},
			FixedLinePrefixes:   []string{"8686"},
			TollFreePrefixes:    []string{"800"},
			EmergencyNumbers:    []string{"999", "990", "811"},
			ShortCodeLengths:    []int{4, 5},
			NationalGroupings:   []int{3, 3, 4},
			NationalUseParens:   true,
			NationalSeparator:   "-",
			ExampleMobileE164:   "+18683552671",
			ExampleFixedE164:    "+18686222368",
		},
		{
			ISO2:                "BB",
			CountryName:         "Barbados",
			CallingCode:         "1",
			IsPrimaryForCode:    false,
			InternationalPrefix: "011",
			TrunkPrefix:         "1",
			PossibleLengths:     []int{10},
			AreaCodes:           []string{"246"},
			MobilePrefixes:      []string{"2462", "2468"},
			FixedLinePrefixes:   []string{"2464", "2465", "2466"},
			EmergencyNumbers:    []string{"211", "311", "511", "911"},
			ShortCodeLengths:    []int{4, 5},
			NationalGroupings:   []int{3, 3, 4},
			NationalUseParens:   true,
			NationalSeparator:   "-",
			ExampleMobileE164:   "+12462552671",
			ExampleFixedE164:    "+12464222368",
		},
		{
			ISO2:                "BS",
			CountryName:         "Bahamas",
			CallingCode:         "1",
			IsPrimaryForCode:    false,
			InternationalPrefix: "011",
			TrunkPrefix:         "1",
			PossibleLengths:     []int{10},
			AreaCodes:           []string{"242"},
			MobilePrefixes:      []string{"24235", "2424", "2425", "2427", "2428"},
			FixedLinePrefixes:   []string{"2423", "2426"},
			EmergencyNumbers:    []string{"911", "919"},
			ShortCodeLengths:    []int{4, 5},
			NationalGroupings:   []int{3, 3, 4},
			NationalUseParens:   true,
			NationalSeparator:   "-",
			ExampleMobileE164:   "+12424552671",
			ExampleFixedE164:    "+12423222368",
		},

		// --- ITU Zone 2: Africa ---
		{
			ISO2:                "EG",
			CountryName:         "Egypt",
			CallingCode:         "20",
			IsPrimaryForCode:    true,
			InternationalPrefix: "00",
			TrunkPrefix:         "0",
			PossibleLengths:     []int{8, 9, 10},
			MobilePrefixes:      []string{"10", "11", "12", "15"},
			FixedLinePrefixes:   []string{"2", "3", "4", "5", "6", "8", "9"},
			TollFreePrefixes:    []string{"800"},
			PremiumRatePrefixes: []string{"900"},
			EmergencyNumbers:    []string{"122", "123", "180"},
			ShortCodeLengths:    []int{5},
			NationalGroupings:   []int{2, 4, 4},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+201001234567",
			ExampleFixedE164:    "+20227951234",
		},
		{
			ISO2:                "MA",
			CountryName:         "Morocco",
			CallingCode:         "212",
			IsPrimaryForCode:    true,
			InternationalPrefix: "00",
			TrunkPrefix:         "0",
			PossibleLengths:     []int{9},
			MobilePrefixes:      []string{"6", "7"},
			FixedLinePrefixes:   []string{"5"},
			TollFreePrefixes:    []string{"80"},
			PremiumRatePrefixes: []string{"89"},
			EmergencyNumbers:    []string{"15", "19", "177"},
			ShortCodeLengths:    []int{4},
			NationalGroupings:   []int{3, 2, 2, 2},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+212612345678",
			ExampleFixedE164:    "+212522123456",
		},
		{
			ISO2:                "ZA",
			CountryName:         "South Africa",
			CallingCode:         "27",
			IsPrimaryForCode:    true,
			InternationalPrefix: "00",
			TrunkPrefix:         "0",
			PossibleLengths:     []int{9},
			MobilePrefixes:      []string{"6", "7", "81", "82", "83", "84"},
			FixedLinePrefixes:   []string{"1", "2", "3", "4", "5"},
			TollFreePrefixes:    []string{"80"},
			SharedCostPrefixes:  []string{"860"},
			PremiumRatePrefixes: []string{"862", "90"},
			VoIPPrefixes:        []string{"87"},
			EmergencyNumbers:    []string{"10111", "10177", "112"},
			ShortCodeLengths:    []int{5},
			NationalGroupings:   []int{2, 3, 4},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+27821234567",
			ExampleFixedE164:    "+27111234567",
		},
		{
			ISO2:                "NG",
			CountryName:         "Nigeria",
			CallingCode:         "234",
			IsPrimaryForCode:    true,
			InternationalPrefix: "009",
			TrunkPrefix:         "0",
			PossibleLengths:     []int{8, 9, 10},
			MobilePrefixes:      []string{"70", "80", "81", "90", "91"},
			FixedLinePrefixes:   []string{"1", "2", "3", "4", "5", "6", "7", "8", "9"},
			TollFreePrefixes:    []string{"800"},
			EmergencyNumbers:    []string{"112", "199"},
			ShortCodeLengths:    []int{3, 4, 5},
			NationalGroupings:   []int{3, 3, 4},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+2348031234567",
			ExampleFixedE164:    "+23412712345",
		},
		{
			ISO2:                "KE",
			CountryName:         "Kenya",
			CallingCode:         "254",
			IsPrimaryForCode:    true,
			InternationalPrefix: "000",
			TrunkPrefix:         "0",
			PossibleLengths:     []int{9},
			MobilePrefixes:      []string{"11", "7"},
			FixedLinePrefixes:   []string{"20", "4", "5", "6"},
			TollFreePrefixes:    []string{"800"},
			PremiumRatePrefixes: []string{"900"},
			EmergencyNumbers:    []string{"999", "112"},
			ShortCodeLengths:    []int{3, 4, 5},
			NationalGroupings:   []int{3, 3, 3},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+254712345678",
			ExampleFixedE164:    "+254202221234",
		},
		{
			ISO2:                "GH",
			CountryName:         "Ghana",
			CallingCode:         "233",
			IsPrimaryForCode:    true,
			InternationalPrefix: "00",
			TrunkPrefix:         "0",
			PossibleLengths:     []int{9},
			MobilePrefixes:      []string{"20", "23", "24", "25", "26", "27", "28", "50", "53", "54", "55", "57", "59"},
			FixedLinePrefixes:   []string{"30", "31", "32", "33", "34", "35", "36", "37", "38", "39"},
			TollFreePrefixes:    []string{"800"},
			EmergencyNumbers:    []string{"112", "191", "192", "193"},
			ShortCodeLengths:    []int{3, 4},
			NationalGroupings:   []int{2, 3, 4},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+233241234567",
			ExampleFixedE164:    "+233302123456",
		},

		// --- ITU Zones 3 & 4: Europe (+3X, +4X) ---
		{
			ISO2:                "GB",
			CountryName:         "United Kingdom",
			CallingCode:         "44",
			IsPrimaryForCode:    true,
			InternationalPrefix: "00",
			TrunkPrefix:         "0",
			PossibleLengths:     []int{9, 10},
			MobilePrefixes:      []string{"71", "72", "73", "74", "75", "77", "78", "79"},
			FixedLinePrefixes:   []string{"1", "2"},
			TollFreePrefixes:    []string{"800", "808"},
			SharedCostPrefixes:  []string{"84", "870"},
			PremiumRatePrefixes: []string{"871", "872", "873", "90", "91", "98"},
			VoIPPrefixes:        []string{"56"},
			PersonalNumberPrefixes: []string{"70"},
			// Ofcom TV and drama reserved test ranges
			ReservedTestPrefixes: []string{"1632960", "7700900", "8081570", "9098790", "2079460", "1174960", "1314960"},
			EmergencyNumbers:     []string{"999", "112"},
			ShortCodeLengths:     []int{5, 6},
			NationalGroupings:    []int{4, 6},
			NationalSeparator:    " ",
			ExampleMobileE164:    "+447400123456",
			ExampleFixedE164:     "+442079460123",
		},
		{
			ISO2:                "JE",
			CountryName:         "Jersey",
			CallingCode:         "44",
			IsPrimaryForCode:    false,
			InternationalPrefix: "00",
			TrunkPrefix:         "0",
			PossibleLengths:     []int{10},
			AreaCodes:           []string{"1534", "7509", "77003", "77007", "77008", "7797", "7829", "7937"},
			MobilePrefixes:      []string{"7509", "77003", "77007", "77008", "7797", "7829", "7937"},
			FixedLinePrefixes:   []string{"1534"},
			EmergencyNumbers:    []string{"999", "112"},
			NationalGroupings:   []int{4, 6},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+447797123456",
			ExampleFixedE164:    "+441534123456",
		},
		{
			ISO2:                "GG",
			CountryName:         "Guernsey",
			CallingCode:         "44",
			IsPrimaryForCode:    false,
			InternationalPrefix: "00",
			TrunkPrefix:         "0",
			PossibleLengths:     []int{10},
			AreaCodes:           []string{"1481", "7781", "7839", "79111", "79117"},
			MobilePrefixes:      []string{"7781", "7839", "79111", "79117"},
			FixedLinePrefixes:   []string{"1481"},
			EmergencyNumbers:    []string{"999", "112"},
			NationalGroupings:   []int{4, 6},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+447781123456",
			ExampleFixedE164:    "+441481123456",
		},
		{
			ISO2:                "IM",
			CountryName:         "Isle of Man",
			CallingCode:         "44",
			IsPrimaryForCode:    false,
			InternationalPrefix: "00",
			TrunkPrefix:         "0",
			PossibleLengths:     []int{10},
			AreaCodes:           []string{"1624", "7524", "7624", "7924"},
			MobilePrefixes:      []string{"7524", "7624", "7924"},
			FixedLinePrefixes:   []string{"1624"},
			EmergencyNumbers:    []string{"999", "112"},
			NationalGroupings:   []int{4, 6},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+447624123456",
			ExampleFixedE164:    "+441624123456",
		},
		{
			ISO2:                "FR",
			CountryName:         "France",
			CallingCode:         "33",
			IsPrimaryForCode:    true,
			InternationalPrefix: "00",
			TrunkPrefix:         "0",
			PossibleLengths:     []int{9},
			MobilePrefixes:      []string{"6", "7"},
			FixedLinePrefixes:   []string{"1", "2", "3", "4", "5"},
			VoIPPrefixes:        []string{"9"},
			TollFreePrefixes:    []string{"800", "801", "802", "803", "804", "805"},
			SharedCostPrefixes:  []string{"81", "82"},
			PremiumRatePrefixes: []string{"89"},
			EmergencyNumbers:    []string{"112", "15", "17", "18"},
			ShortCodeLengths:    []int{4, 5},
			NationalGroupings:   []int{1, 2, 2, 2, 2},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+33612345678",
			ExampleFixedE164:    "+33142685500",
		},
		{
			ISO2:                "DE",
			CountryName:         "Germany",
			CallingCode:         "49",
			IsPrimaryForCode:    true,
			InternationalPrefix: "00",
			TrunkPrefix:         "0",
			PossibleLengths:     []int{7, 8, 9, 10, 11},
			MobilePrefixes:      []string{"15", "16", "17"},
			FixedLinePrefixes:   []string{"2", "3", "4", "5", "6", "7", "8", "9"},
			TollFreePrefixes:    []string{"800"},
			SharedCostPrefixes:  []string{"180"},
			PremiumRatePrefixes: []string{"900"},
			PersonalNumberPrefixes: []string{"700"},
			EmergencyNumbers:    []string{"112", "110"},
			ShortCodeLengths:    []int{4, 5},
			NationalGroupings:   []int{3, 4, 4},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+4915123456789",
			ExampleFixedE164:    "+493012345678",
		},
		{
			ISO2:                   "IT",
			CountryName:            "Italy",
			CallingCode:            "39",
			IsPrimaryForCode:       true,
			InternationalPrefix:    "00",
			TrunkPrefix:            "",
			LeadingZeroSignificant: true, // Italian geographic fixed lines retain leading '0' in E.164 (+3906...)
			PossibleLengths:        []int{8, 9, 10, 11},
			MobilePrefixes:         []string{"3"},
			FixedLinePrefixes:      []string{"0"},
			TollFreePrefixes:       []string{"800", "803"},
			SharedCostPrefixes:     []string{"840", "848"},
			PremiumRatePrefixes:    []string{"892", "894", "895", "899"},
			VoIPPrefixes:           []string{"55"},
			EmergencyNumbers:       []string{"112", "113", "115", "118"},
			ShortCodeLengths:       []int{4, 5},
			NationalGroupings:      []int{3, 3, 4},
			NationalSeparator:      " ",
			ExampleMobileE164:      "+393471234567",
			ExampleFixedE164:       "+390669812345",
		},
		{
			ISO2:                "ES",
			CountryName:         "Spain",
			CallingCode:         "34",
			IsPrimaryForCode:    true,
			InternationalPrefix: "00",
			TrunkPrefix:         "",
			PossibleLengths:     []int{9},
			MobilePrefixes:      []string{"6", "71", "72", "73", "74"},
			FixedLinePrefixes:   []string{"81", "82", "83", "84", "85", "86", "87", "88", "91", "92", "93", "94", "95", "96", "97", "98"},
			TollFreePrefixes:    []string{"800", "900"},
			SharedCostPrefixes:  []string{"901", "902"},
			PremiumRatePrefixes: []string{"803", "806", "807"},
			PersonalNumberPrefixes: []string{"70"},
			EmergencyNumbers:    []string{"112", "091", "061"},
			ShortCodeLengths:    []int{4, 5},
			NationalGroupings:   []int{3, 3, 3},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+34612345678",
			ExampleFixedE164:    "+34911234567",
		},
		{
			ISO2:                "NL",
			CountryName:         "Netherlands",
			CallingCode:         "31",
			IsPrimaryForCode:    true,
			InternationalPrefix: "00",
			TrunkPrefix:         "0",
			PossibleLengths:     []int{9},
			MobilePrefixes:      []string{"6"},
			FixedLinePrefixes:   []string{"1", "2", "3", "4", "5", "7"},
			VoIPPrefixes:        []string{"85", "91"},
			TollFreePrefixes:    []string{"800"},
			PremiumRatePrefixes: []string{"900", "906", "909"},
			EmergencyNumbers:    []string{"112"},
			ShortCodeLengths:    []int{4},
			NationalGroupings:   []int{2, 3, 4},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+31612345678",
			ExampleFixedE164:    "+31201234567",
		},
		{
			ISO2:                "BE",
			CountryName:         "Belgium",
			CallingCode:         "32",
			IsPrimaryForCode:    true,
			InternationalPrefix: "00",
			TrunkPrefix:         "0",
			PossibleLengths:     []int{8, 9},
			MobilePrefixes:      []string{"45", "46", "47", "48", "49"},
			FixedLinePrefixes:   []string{"1", "2", "3", "42", "43", "5", "6", "71", "8", "9"},
			TollFreePrefixes:    []string{"800"},
			PremiumRatePrefixes: []string{"90"},
			EmergencyNumbers:    []string{"112", "100", "101"},
			ShortCodeLengths:    []int{4},
			NationalGroupings:   []int{3, 2, 2, 2},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+32470123456",
			ExampleFixedE164:    "+3221234567",
		},
		{
			ISO2:                "CH",
			CountryName:         "Switzerland",
			CallingCode:         "41",
			IsPrimaryForCode:    true,
			InternationalPrefix: "00",
			TrunkPrefix:         "0",
			PossibleLengths:     []int{9},
			MobilePrefixes:      []string{"74", "75", "76", "77", "78", "79"},
			FixedLinePrefixes:   []string{"2", "3", "4", "5", "6", "81", "91"},
			TollFreePrefixes:    []string{"800"},
			SharedCostPrefixes:  []string{"840", "842", "844", "848"},
			PremiumRatePrefixes: []string{"900", "901", "906"},
			EmergencyNumbers:    []string{"112", "117", "118", "144"},
			ShortCodeLengths:    []int{3, 4, 5},
			NationalGroupings:   []int{2, 3, 2, 2},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+41791234567",
			ExampleFixedE164:    "+41441234567",
		},
		{
			ISO2:                "AT",
			CountryName:         "Austria",
			CallingCode:         "43",
			IsPrimaryForCode:    true,
			InternationalPrefix: "00",
			TrunkPrefix:         "0",
			PossibleLengths:     []int{8, 9, 10, 11, 12},
			MobilePrefixes:      []string{"65", "66", "67", "68", "69"},
			FixedLinePrefixes:   []string{"1", "2", "3", "4", "5", "61", "62", "64", "7"},
			TollFreePrefixes:    []string{"800"},
			SharedCostPrefixes:  []string{"810", "820"},
			PremiumRatePrefixes: []string{"900", "930"},
			VoIPPrefixes:        []string{"720", "780"},
			EmergencyNumbers:    []string{"112", "122", "133", "144"},
			ShortCodeLengths:    []int{4, 5},
			NationalGroupings:   []int{3, 3, 4},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+436641234567",
			ExampleFixedE164:    "+4315123456",
		},
		{
			ISO2:                "SE",
			CountryName:         "Sweden",
			CallingCode:         "46",
			IsPrimaryForCode:    true,
			InternationalPrefix: "00",
			TrunkPrefix:         "0",
			PossibleLengths:     []int{7, 8, 9},
			MobilePrefixes:      []string{"70", "72", "73", "76", "79"},
			FixedLinePrefixes:   []string{"1", "2", "3", "4", "5", "6", "8", "9"},
			TollFreePrefixes:    []string{"20"},
			PremiumRatePrefixes: []string{"900", "939", "944"},
			EmergencyNumbers:    []string{"112"},
			ShortCodeLengths:    []int{4, 5},
			NationalGroupings:   []int{2, 3, 2, 2},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+46701234567",
			ExampleFixedE164:    "+4681234567",
		},
		{
			ISO2:                "NO",
			CountryName:         "Norway",
			CallingCode:         "47",
			IsPrimaryForCode:    true,
			InternationalPrefix: "00",
			TrunkPrefix:         "",
			PossibleLengths:     []int{8},
			MobilePrefixes:      []string{"4", "9"},
			FixedLinePrefixes:   []string{"2", "3", "5", "6", "7"},
			TollFreePrefixes:    []string{"800"},
			SharedCostPrefixes:  []string{"810", "815"},
			PremiumRatePrefixes: []string{"820", "829"},
			VoIPPrefixes:        []string{"85"},
			EmergencyNumbers:    []string{"110", "112", "113"},
			ShortCodeLengths:    []int{4, 5},
			NationalGroupings:   []int{3, 2, 3},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+4741234567",
			ExampleFixedE164:    "+4721234567",
		},
		{
			ISO2:                "DK",
			CountryName:         "Denmark",
			CallingCode:         "45",
			IsPrimaryForCode:    true,
			InternationalPrefix: "00",
			TrunkPrefix:         "",
			PossibleLengths:     []int{8},
			MobilePrefixes:      []string{"2", "30", "31", "40", "41", "42", "50", "51", "52", "53", "60", "61", "71", "81", "91", "92", "93"},
			FixedLinePrefixes:   []string{"32", "33", "35", "36", "38", "39", "43", "44", "45", "46", "47", "48", "49", "54", "55", "56", "57", "58", "59", "62", "63", "64", "65", "66", "72", "73", "74", "75", "76", "79", "86", "87", "89", "96", "97", "98", "99"},
			TollFreePrefixes:    []string{"80"},
			PremiumRatePrefixes: []string{"90"},
			EmergencyNumbers:    []string{"112", "114"},
			ShortCodeLengths:    []int{4},
			NationalGroupings:   []int{2, 2, 2, 2},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+4520123456",
			ExampleFixedE164:    "+4532123456",
		},
		{
			ISO2:                "FI",
			CountryName:         "Finland",
			CallingCode:         "358",
			IsPrimaryForCode:    true,
			InternationalPrefix: "00",
			TrunkPrefix:         "0",
			PossibleLengths:     []int{8, 9, 10},
			MobilePrefixes:      []string{"4", "50"},
			FixedLinePrefixes:   []string{"1", "2", "3", "5", "6", "8", "9"},
			TollFreePrefixes:    []string{"800"},
			PremiumRatePrefixes: []string{"600", "700"},
			EmergencyNumbers:    []string{"112"},
			ShortCodeLengths:    []int{5, 6},
			NationalGroupings:   []int{2, 3, 4},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+358401234567",
			ExampleFixedE164:    "+35891234567",
		},
		{
			ISO2:                "PL",
			CountryName:         "Poland",
			CallingCode:         "48",
			IsPrimaryForCode:    true,
			InternationalPrefix: "00",
			TrunkPrefix:         "",
			PossibleLengths:     []int{9},
			MobilePrefixes:      []string{"45", "50", "51", "53", "57", "60", "66", "69", "72", "73", "78", "79", "88"},
			FixedLinePrefixes:   []string{"1", "2", "3", "41", "42", "43", "44", "46", "48", "52", "54", "55", "56", "58", "59", "61", "62", "63", "65", "67", "68", "71", "74", "75", "76", "77", "81", "82", "83", "84", "85", "86", "87", "89", "91", "94", "95"},
			VoIPPrefixes:        []string{"39"},
			TollFreePrefixes:    []string{"800"},
			SharedCostPrefixes:  []string{"801"},
			PremiumRatePrefixes: []string{"70"},
			EmergencyNumbers:    []string{"112", "997", "998", "999"},
			ShortCodeLengths:    []int{4, 5},
			NationalGroupings:   []int{3, 3, 3},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+48501234567",
			ExampleFixedE164:    "+48221234567",
		},
		{
			ISO2:                "IE",
			CountryName:         "Ireland",
			CallingCode:         "353",
			IsPrimaryForCode:    true,
			InternationalPrefix: "00",
			TrunkPrefix:         "0",
			PossibleLengths:     []int{8, 9},
			MobilePrefixes:      []string{"83", "85", "86", "87", "89"},
			FixedLinePrefixes:   []string{"1", "2", "4", "5", "6", "7", "9"},
			VoIPPrefixes:        []string{"76"},
			TollFreePrefixes:    []string{"1800"},
			SharedCostPrefixes:  []string{"1850", "1890", "818"},
			PremiumRatePrefixes: []string{"15"},
			EmergencyNumbers:    []string{"112", "999"},
			ShortCodeLengths:    []int{5},
			NationalGroupings:   []int{2, 3, 4},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+353871234567",
			ExampleFixedE164:    "+35312345678",
		},
		{
			ISO2:                "PT",
			CountryName:         "Portugal",
			CallingCode:         "351",
			IsPrimaryForCode:    true,
			InternationalPrefix: "00",
			TrunkPrefix:         "",
			PossibleLengths:     []int{9},
			MobilePrefixes:      []string{"91", "92", "93", "96"},
			FixedLinePrefixes:   []string{"2"},
			VoIPPrefixes:        []string{"30"},
			TollFreePrefixes:    []string{"800"},
			SharedCostPrefixes:  []string{"808"},
			PremiumRatePrefixes: []string{"760", "761", "762"},
			EmergencyNumbers:    []string{"112"},
			ShortCodeLengths:    []int{4, 5},
			NationalGroupings:   []int{3, 3, 3},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+351912345678",
			ExampleFixedE164:    "+351212345678",
		},
		{
			ISO2:                "GR",
			CountryName:         "Greece",
			CallingCode:         "30",
			IsPrimaryForCode:    true,
			InternationalPrefix: "00",
			TrunkPrefix:         "",
			PossibleLengths:     []int{10},
			MobilePrefixes:      []string{"69"},
			FixedLinePrefixes:   []string{"2"},
			TollFreePrefixes:    []string{"800"},
			SharedCostPrefixes:  []string{"801"},
			PremiumRatePrefixes: []string{"90"},
			EmergencyNumbers:    []string{"112", "100", "166", "199"},
			ShortCodeLengths:    []int{4, 5},
			NationalGroupings:   []int{3, 3, 4},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+306912345678",
			ExampleFixedE164:    "+302101234567",
		},
		{
			ISO2:                "CZ",
			CountryName:         "Czechia",
			CallingCode:         "420",
			IsPrimaryForCode:    true,
			InternationalPrefix: "00",
			TrunkPrefix:         "",
			PossibleLengths:     []int{9},
			MobilePrefixes:      []string{"60", "70", "72", "73", "77", "79"},
			FixedLinePrefixes:   []string{"2", "3", "4", "5"},
			TollFreePrefixes:    []string{"800"},
			SharedCostPrefixes:  []string{"81", "83", "84"},
			PremiumRatePrefixes: []string{"90"},
			VoIPPrefixes:        []string{"910"},
			EmergencyNumbers:    []string{"112", "150", "155", "158"},
			ShortCodeLengths:    []int{4, 5},
			NationalGroupings:   []int{3, 3, 3},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+420601123456",
			ExampleFixedE164:    "+420212345678",
		},
		{
			ISO2:                "HU",
			CountryName:         "Hungary",
			CallingCode:         "36",
			IsPrimaryForCode:    true,
			InternationalPrefix: "00",
			TrunkPrefix:         "06",
			PossibleLengths:     []int{8, 9},
			MobilePrefixes:      []string{"20", "30", "31", "50", "70"},
			FixedLinePrefixes:   []string{"1", "2", "3", "4", "5", "6", "7", "8", "9"},
			TollFreePrefixes:    []string{"80"},
			PremiumRatePrefixes: []string{"90", "91"},
			EmergencyNumbers:    []string{"112", "104", "105", "107"},
			ShortCodeLengths:    []int{4},
			NationalGroupings:   []int{2, 3, 4},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+36201234567",
			ExampleFixedE164:    "+3612345678",
		},
		{
			ISO2:                "RO",
			CountryName:         "Romania",
			CallingCode:         "40",
			IsPrimaryForCode:    true,
			InternationalPrefix: "00",
			TrunkPrefix:         "0",
			PossibleLengths:     []int{9},
			MobilePrefixes:      []string{"7"},
			FixedLinePrefixes:   []string{"2", "3"},
			TollFreePrefixes:    []string{"800"},
			PremiumRatePrefixes: []string{"900", "903", "906"},
			EmergencyNumbers:    []string{"112"},
			ShortCodeLengths:    []int{4},
			NationalGroupings:   []int{3, 3, 3},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+40721234567",
			ExampleFixedE164:    "+40211234567",
		},
		{
			ISO2:                "UA",
			CountryName:         "Ukraine",
			CallingCode:         "380",
			IsPrimaryForCode:    true,
			InternationalPrefix: "00",
			TrunkPrefix:         "0",
			PossibleLengths:     []int{9},
			MobilePrefixes:      []string{"50", "63", "66", "67", "68", "73", "91", "92", "93", "94", "95", "96", "97", "98", "99"},
			FixedLinePrefixes:   []string{"3", "4", "5", "61", "62", "64", "65", "69"},
			TollFreePrefixes:    []string{"800"},
			PremiumRatePrefixes: []string{"900"},
			EmergencyNumbers:    []string{"112", "101", "102", "103"},
			ShortCodeLengths:    []int{3, 4},
			NationalGroupings:   []int{2, 3, 2, 2},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+380501234567",
			ExampleFixedE164:    "+380441234567",
		},

		// --- ITU Zone 5: Americas Outside NANP (+5X) ---
		{
			ISO2:                "MX",
			CountryName:         "Mexico",
			CallingCode:         "52",
			IsPrimaryForCode:    true,
			InternationalPrefix: "00",
			TrunkPrefix:         "",
			PossibleLengths:     []int{10},
			FixedOrMobilePrefixes: []string{
				"2", "3", "4", "5", "6", "7", "8", "9",
			},
			TollFreePrefixes:    []string{"800"},
			PremiumRatePrefixes: []string{"900"},
			EmergencyNumbers:    []string{"911"},
			ShortCodeLengths:    []int{4, 5},
			NationalGroupings:   []int{2, 4, 4},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+525512345678",
			ExampleFixedE164:    "+523312345678",
		},
		{
			ISO2:                "BR",
			CountryName:         "Brazil",
			CallingCode:         "55",
			IsPrimaryForCode:    true,
			InternationalPrefix: "0014",
			TrunkPrefix:         "0",
			PossibleLengths:     []int{10, 11},
			// Brazilian mobile numbers have 11 digits (2-digit DDD + 9XXXXXXXX); fixed lines have 10 digits.
			MobilePrefixes: []string{
				"119", "129", "139", "149", "159", "169", "179", "189", "199",
				"219", "229", "249", "279", "289", "319", "329", "339", "349",
				"359", "379", "389", "419", "429", "439", "449", "459", "469",
				"479", "489", "499", "519", "539", "549", "559", "619", "629",
				"639", "649", "659", "669", "679", "689", "699", "719", "739",
				"749", "759", "779", "799", "819", "829", "839", "849", "859",
				"869", "879", "889", "899", "919", "929", "939", "949", "959",
				"969", "979", "989", "999",
			},
			FixedLinePrefixes:   []string{"1", "2", "3", "4", "5", "6", "7", "8", "9"},
			TollFreePrefixes:    []string{"800"},
			SharedCostPrefixes:  []string{"300", "400"},
			PremiumRatePrefixes: []string{"900"},
			EmergencyNumbers:    []string{"190", "192", "193"},
			ShortCodeLengths:    []int{3, 4, 5},
			NationalGroupings:   []int{2, 5, 4},
			NationalUseParens:   true,
			NationalSeparator:   "-",
			ExampleMobileE164:   "+5511987654321",
			ExampleFixedE164:    "+551132145678",
		},
		{
			ISO2:                "AR",
			CountryName:         "Argentina",
			CallingCode:         "54",
			IsPrimaryForCode:    true,
			InternationalPrefix: "00",
			TrunkPrefix:         "0",
			PossibleLengths:     []int{10, 11},
			MobilePrefixes:      []string{"9"},
			FixedLinePrefixes:   []string{"11", "2", "3"},
			TollFreePrefixes:    []string{"800"},
			SharedCostPrefixes:  []string{"810"},
			PremiumRatePrefixes: []string{"600", "609"},
			EmergencyNumbers:    []string{"911", "100", "101", "107"},
			ShortCodeLengths:    []int{4, 5},
			NationalGroupings:   []int{2, 4, 4},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+5491123456789",
			ExampleFixedE164:    "+541143215678",
		},
		{
			ISO2:                "CL",
			CountryName:         "Chile",
			CallingCode:         "56",
			IsPrimaryForCode:    true,
			InternationalPrefix: "00",
			TrunkPrefix:         "",
			PossibleLengths:     []int{9},
			MobilePrefixes:      []string{"9"},
			FixedLinePrefixes:   []string{"2", "3", "4", "5", "6", "7"},
			VoIPPrefixes:        []string{"44"},
			TollFreePrefixes:    []string{"800"},
			SharedCostPrefixes:  []string{"600"},
			EmergencyNumbers:    []string{"131", "132", "133"},
			ShortCodeLengths:    []int{4},
			NationalGroupings:   []int{1, 4, 4},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+56987654321",
			ExampleFixedE164:    "+56221234567",
		},
		{
			ISO2:                "CO",
			CountryName:         "Colombia",
			CallingCode:         "57",
			IsPrimaryForCode:    true,
			InternationalPrefix: "009",
			TrunkPrefix:         "",
			PossibleLengths:     []int{10},
			MobilePrefixes:      []string{"3"},
			FixedLinePrefixes:   []string{"60"},
			TollFreePrefixes:    []string{"1800"},
			PremiumRatePrefixes: []string{"190"},
			EmergencyNumbers:    []string{"123", "112"},
			ShortCodeLengths:    []int{3, 4, 5},
			NationalGroupings:   []int{3, 3, 4},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+573101234567",
			ExampleFixedE164:    "+576012345678",
		},
		{
			ISO2:                "PE",
			CountryName:         "Peru",
			CallingCode:         "51",
			IsPrimaryForCode:    true,
			InternationalPrefix: "00",
			TrunkPrefix:         "0",
			PossibleLengths:     []int{8, 9},
			MobilePrefixes:      []string{"9"},
			FixedLinePrefixes:   []string{"1", "4", "5", "6", "7", "8"},
			TollFreePrefixes:    []string{"800"},
			SharedCostPrefixes:  []string{"801"},
			PremiumRatePrefixes: []string{"805"},
			EmergencyNumbers:    []string{"105", "116", "117"},
			ShortCodeLengths:    []int{4},
			NationalGroupings:   []int{3, 3, 3},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+51987654321",
			ExampleFixedE164:    "+5112345678",
		},

		// --- ITU Zone 6: Southeast Asia & Oceania (+6X) ---
		{
			ISO2:                 "AU",
			CountryName:          "Australia",
			CallingCode:          "61",
			IsPrimaryForCode:     true,
			InternationalPrefix:  "0011",
			TrunkPrefix:          "0",
			PossibleLengths:      []int{9, 10},
			MobilePrefixes:       []string{"4"},
			FixedLinePrefixes:    []string{"2", "3", "7", "8"},
			VoIPPrefixes:         []string{"55"},
			TollFreePrefixes:     []string{"1800"},
			SharedCostPrefixes:   []string{"1300"},
			PremiumRatePrefixes:  []string{"190"},
			ReservedTestPrefixes: []string{"491570", "25550", "37010", "75550", "85550"},
			EmergencyNumbers:     []string{"000", "112", "106"},
			ShortCodeLengths:     []int{6},
			NationalGroupings:    []int{3, 3, 3},
			NationalSeparator:    " ",
			ExampleMobileE164:    "+61412345678",
			ExampleFixedE164:     "+61298765432",
		},
		{
			ISO2:                "NZ",
			CountryName:         "New Zealand",
			CallingCode:         "64",
			IsPrimaryForCode:    true,
			InternationalPrefix: "00",
			TrunkPrefix:         "0",
			PossibleLengths:     []int{8, 9, 10},
			MobilePrefixes:      []string{"21", "22", "27", "28", "29"},
			FixedLinePrefixes:   []string{"3", "4", "6", "7", "9"},
			VoIPPrefixes:        []string{"28"},
			TollFreePrefixes:    []string{"800", "508"},
			PremiumRatePrefixes: []string{"900"},
			EmergencyNumbers:    []string{"111"},
			ShortCodeLengths:    []int{3, 4},
			NationalGroupings:   []int{2, 3, 4},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+64211234567",
			ExampleFixedE164:    "+6493551234",
		},
		{
			ISO2:                "SG",
			CountryName:         "Singapore",
			CallingCode:         "65",
			IsPrimaryForCode:    true,
			InternationalPrefix: "001",
			TrunkPrefix:         "",
			PossibleLengths:     []int{8, 10},
			MobilePrefixes:      []string{"8", "9"},
			FixedLinePrefixes:   []string{"6"},
			VoIPPrefixes:        []string{"3"},
			TollFreePrefixes:    []string{"1800"},
			PremiumRatePrefixes: []string{"1900"},
			EmergencyNumbers:    []string{"999", "995"},
			ShortCodeLengths:    []int{4, 5},
			NationalGroupings:   []int{4, 4},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+6581234567",
			ExampleFixedE164:    "+6561234567",
		},
		{
			ISO2:                "MY",
			CountryName:         "Malaysia",
			CallingCode:         "60",
			IsPrimaryForCode:    true,
			InternationalPrefix: "00",
			TrunkPrefix:         "0",
			PossibleLengths:     []int{8, 9, 10},
			MobilePrefixes:      []string{"10", "11", "12", "13", "14", "16", "17", "18", "19"},
			FixedLinePrefixes:   []string{"3", "4", "5", "6", "7", "8", "9"},
			VoIPPrefixes:        []string{"15"},
			TollFreePrefixes:    []string{"1800"},
			SharedCostPrefixes:  []string{"1300"},
			PremiumRatePrefixes: []string{"1600"},
			EmergencyNumbers:    []string{"999", "112"},
			ShortCodeLengths:    []int{5},
			NationalGroupings:   []int{2, 3, 4},
			NationalSeparator:   "-",
			ExampleMobileE164:   "+60123456789",
			ExampleFixedE164:    "+60321234567",
		},
		{
			ISO2:                "TH",
			CountryName:         "Thailand",
			CallingCode:         "66",
			IsPrimaryForCode:    true,
			InternationalPrefix: "001",
			TrunkPrefix:         "0",
			PossibleLengths:     []int{8, 9},
			MobilePrefixes:      []string{"6", "8", "9"},
			FixedLinePrefixes:   []string{"2", "3", "4", "5", "7"},
			TollFreePrefixes:    []string{"1800"},
			PremiumRatePrefixes: []string{"1900"},
			EmergencyNumbers:    []string{"191", "1669", "199"},
			ShortCodeLengths:    []int{4},
			NationalGroupings:   []int{2, 3, 4},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+66812345678",
			ExampleFixedE164:    "+6621234567",
		},
		{
			ISO2:                "ID",
			CountryName:         "Indonesia",
			CallingCode:         "62",
			IsPrimaryForCode:    true,
			InternationalPrefix: "001",
			TrunkPrefix:         "0",
			PossibleLengths:     []int{8, 9, 10, 11, 12},
			MobilePrefixes:      []string{"8"},
			FixedLinePrefixes:   []string{"2", "3", "4", "5", "6", "7", "9"},
			TollFreePrefixes:    []string{"800"},
			PremiumRatePrefixes: []string{"809"},
			EmergencyNumbers:    []string{"112", "110", "118"},
			ShortCodeLengths:    []int{4, 5},
			NationalGroupings:   []int{3, 4, 4},
			NationalSeparator:   "-",
			ExampleMobileE164:   "+6281234567890",
			ExampleFixedE164:    "+622112345678",
		},
		{
			ISO2:                "PH",
			CountryName:         "Philippines",
			CallingCode:         "63",
			IsPrimaryForCode:    true,
			InternationalPrefix: "00",
			TrunkPrefix:         "0",
			PossibleLengths:     []int{9, 10},
			MobilePrefixes:      []string{"9"},
			FixedLinePrefixes:   []string{"2", "3", "4", "5", "6", "7", "8"},
			TollFreePrefixes:    []string{"1800"},
			EmergencyNumbers:    []string{"911"},
			ShortCodeLengths:    []int{4},
			NationalGroupings:   []int{3, 3, 4},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+639171234567",
			ExampleFixedE164:    "+63281234567",
		},

		// --- ITU Zone 7: Russia & Kazakhstan (+7) ---
		{
			ISO2:                "RU",
			CountryName:         "Russia",
			CallingCode:         "7",
			IsPrimaryForCode:    true,
			InternationalPrefix: "810",
			TrunkPrefix:         "8",
			PossibleLengths:     []int{10},
			MobilePrefixes:      []string{"9"},
			FixedLinePrefixes:   []string{"3", "4", "8"},
			TollFreePrefixes:    []string{"800"},
			SharedCostPrefixes:  []string{"804"},
			PremiumRatePrefixes: []string{"803", "809"},
			EmergencyNumbers:    []string{"112", "101", "102", "103"},
			ShortCodeLengths:    []int{4},
			NationalGroupings:   []int{3, 3, 2, 2},
			NationalSeparator:   "-",
			ExampleMobileE164:   "+79161234567",
			ExampleFixedE164:    "+74951234567",
		},
		{
			ISO2:                "KZ",
			CountryName:         "Kazakhstan",
			CallingCode:         "7",
			IsPrimaryForCode:    false,
			InternationalPrefix: "810",
			TrunkPrefix:         "8",
			PossibleLengths:     []int{10},
			AreaCodes:           []string{"6", "7"},
			MobilePrefixes:      []string{"70", "74", "77"},
			FixedLinePrefixes:   []string{"71", "72"},
			TollFreePrefixes:    []string{"800"},
			EmergencyNumbers:    []string{"112", "101", "102", "103"},
			ShortCodeLengths:    []int{4},
			NationalGroupings:   []int{3, 3, 2, 2},
			NationalSeparator:   "-",
			ExampleMobileE164:   "+77011234567",
			ExampleFixedE164:    "+77271234567",
		},

		// --- ITU Zone 8: East Asia (+8X) ---
		{
			ISO2:                "JP",
			CountryName:         "Japan",
			CallingCode:         "81",
			IsPrimaryForCode:    true,
			InternationalPrefix: "010",
			TrunkPrefix:         "0",
			PossibleLengths:     []int{9, 10},
			MobilePrefixes:      []string{"70", "80", "90"},
			FixedLinePrefixes:   []string{"1", "2", "3", "4", "5", "6", "7", "8", "9"},
			VoIPPrefixes:        []string{"50"},
			TollFreePrefixes:    []string{"120", "800"},
			SharedCostPrefixes:  []string{"570"},
			PremiumRatePrefixes: []string{"990"},
			EmergencyNumbers:    []string{"110", "119", "118"},
			ShortCodeLengths:    []int{4},
			NationalGroupings:   []int{2, 4, 4},
			NationalSeparator:   "-",
			ExampleMobileE164:   "+819012345678",
			ExampleFixedE164:    "+81312345678",
		},
		{
			ISO2:                "KR",
			CountryName:         "South Korea",
			CallingCode:         "82",
			IsPrimaryForCode:    true,
			InternationalPrefix: "001",
			TrunkPrefix:         "0",
			PossibleLengths:     []int{8, 9, 10},
			MobilePrefixes:      []string{"10", "11", "16", "17", "18", "19"},
			FixedLinePrefixes:   []string{"2", "3", "4", "5", "6"},
			VoIPPrefixes:        []string{"70"},
			TollFreePrefixes:    []string{"80"},
			PremiumRatePrefixes: []string{"60"},
			EmergencyNumbers:    []string{"112", "119"},
			ShortCodeLengths:    []int{4},
			NationalGroupings:   []int{2, 4, 4},
			NationalSeparator:   "-",
			ExampleMobileE164:   "+821012345678",
			ExampleFixedE164:    "+8221234567",
		},
		{
			ISO2:                "CN",
			CountryName:         "China",
			CallingCode:         "86",
			IsPrimaryForCode:    true,
			InternationalPrefix: "00",
			TrunkPrefix:         "0",
			PossibleLengths:     []int{10, 11},
			MobilePrefixes:      []string{"13", "14", "15", "16", "17", "18", "19"},
			FixedLinePrefixes:   []string{"10", "2", "3", "4", "5", "6", "7", "8", "9"},
			TollFreePrefixes:    []string{"800"},
			SharedCostPrefixes:  []string{"400"},
			EmergencyNumbers:    []string{"110", "119", "120"},
			ShortCodeLengths:    []int{5},
			NationalGroupings:   []int{3, 4, 4},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+8613800138000",
			ExampleFixedE164:    "+861065551234",
		},
		{
			ISO2:                "VN",
			CountryName:         "Vietnam",
			CallingCode:         "84",
			IsPrimaryForCode:    true,
			InternationalPrefix: "00",
			TrunkPrefix:         "0",
			PossibleLengths:     []int{9, 10},
			MobilePrefixes:      []string{"3", "5", "7", "8", "9"},
			FixedLinePrefixes:   []string{"2"},
			TollFreePrefixes:    []string{"1800"},
			PremiumRatePrefixes: []string{"1900"},
			EmergencyNumbers:    []string{"113", "114", "115"},
			ShortCodeLengths:    []int{4},
			NationalGroupings:   []int{3, 3, 3},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+84912345678",
			ExampleFixedE164:    "+842438251234",
		},

		// --- ITU Zone 9: South/Central/West Asia & Middle East (+9X) ---
		{
			ISO2:                "IN",
			CountryName:         "India",
			CallingCode:         "91",
			IsPrimaryForCode:    true,
			InternationalPrefix: "00",
			TrunkPrefix:         "0",
			PossibleLengths:     []int{10},
			MobilePrefixes:      []string{"6", "7", "8", "9"},
			FixedLinePrefixes:   []string{"11", "2", "3", "4", "5"},
			TollFreePrefixes:    []string{"1800"},
			SharedCostPrefixes:  []string{"1860"},
			EmergencyNumbers:    []string{"112", "100", "101", "102"},
			ShortCodeLengths:    []int{3, 4, 5},
			NationalGroupings:   []int{5, 5},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+919876543210",
			ExampleFixedE164:    "+911123456789",
		},
		{
			ISO2:                "TR",
			CountryName:         "Turkey",
			CallingCode:         "90",
			IsPrimaryForCode:    true,
			InternationalPrefix: "00",
			TrunkPrefix:         "0",
			PossibleLengths:     []int{10},
			MobilePrefixes:      []string{"5"},
			FixedLinePrefixes:   []string{"2", "3", "4"},
			VoIPPrefixes:        []string{"850"},
			TollFreePrefixes:    []string{"800"},
			PremiumRatePrefixes: []string{"900"},
			EmergencyNumbers:    []string{"112"},
			ShortCodeLengths:    []int{4},
			NationalGroupings:   []int{3, 3, 2, 2},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+905321234567",
			ExampleFixedE164:    "+902121234567",
		},
		{
			ISO2:                "IL",
			CountryName:         "Israel",
			CallingCode:         "972",
			IsPrimaryForCode:    true,
			InternationalPrefix: "00",
			TrunkPrefix:         "0",
			PossibleLengths:     []int{8, 9, 10},
			MobilePrefixes:      []string{"5"},
			FixedLinePrefixes:   []string{"2", "3", "4", "8", "9"},
			VoIPPrefixes:        []string{"7"},
			TollFreePrefixes:    []string{"1800"},
			SharedCostPrefixes:  []string{"1700"},
			PremiumRatePrefixes: []string{"19"},
			EmergencyNumbers:    []string{"100", "101", "102", "112"},
			ShortCodeLengths:    []int{4},
			NationalGroupings:   []int{2, 3, 4},
			NationalSeparator:   "-",
			ExampleMobileE164:   "+972501234567",
			ExampleFixedE164:    "+97231234567",
		},
		{
			ISO2:                "AE",
			CountryName:         "United Arab Emirates",
			CallingCode:         "971",
			IsPrimaryForCode:    true,
			InternationalPrefix: "00",
			TrunkPrefix:         "0",
			PossibleLengths:     []int{8, 9},
			MobilePrefixes:      []string{"50", "52", "54", "55", "56", "58"},
			FixedLinePrefixes:   []string{"2", "3", "4", "6", "7", "9"},
			TollFreePrefixes:    []string{"800"},
			SharedCostPrefixes:  []string{"600"},
			PremiumRatePrefixes: []string{"900"},
			EmergencyNumbers:    []string{"999", "998", "997"},
			ShortCodeLengths:    []int{4},
			NationalGroupings:   []int{2, 3, 4},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+971501234567",
			ExampleFixedE164:    "+97141234567",
		},
		{
			ISO2:                "SA",
			CountryName:         "Saudi Arabia",
			CallingCode:         "966",
			IsPrimaryForCode:    true,
			InternationalPrefix: "00",
			TrunkPrefix:         "0",
			PossibleLengths:     []int{9, 10},
			MobilePrefixes:      []string{"5"},
			FixedLinePrefixes:   []string{"11", "12", "13", "14", "16", "17"},
			VoIPPrefixes:        []string{"811"},
			TollFreePrefixes:    []string{"800"},
			SharedCostPrefixes:  []string{"9200"},
			EmergencyNumbers:    []string{"911", "999", "997", "998"},
			ShortCodeLengths:    []int{4, 5},
			NationalGroupings:   []int{2, 3, 4},
			NationalSeparator:   " ",
			ExampleMobileE164:   "+966501234567",
			ExampleFixedE164:    "+966112345678",
		},
	}
}
