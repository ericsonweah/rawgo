package i18n

import (
	"errors"
	"sort"
	"strconv"
	"strings"
)

var (
	// ErrInvalidLanguageTag is returned when a BCP 47 tag cannot be parsed.
	ErrInvalidLanguageTag = errors.New("i18n: invalid BCP 47 language tag")
	// ErrMessageNotFound is returned when a message key is missing across the fallback chain.
	ErrMessageNotFound = errors.New("i18n: message key not found")
	// ErrInvalidICUSyntax is returned when an ICU plural/select expression is malformed.
	ErrInvalidICUSyntax = errors.New("i18n: invalid ICU message syntax")
)

// Direction represents text directionality ("ltr" or "rtl").
type Direction string

const (
	DirectionLTR Direction = "ltr"
	DirectionRTL Direction = "rtl"
)

// Tag represents a parsed BCP 47 language tag (e.g., "en-US", "zh-Hant-HK", "ar-EG").
type Tag struct {
	Language string `json:"language"`
	Script   string `json:"script,omitempty"`
	Region   string `json:"region,omitempty"`
	Canonical string `json:"canonical"`
}

var rtlLanguages = map[string]struct{}{
	"ar": {}, "arc": {}, "ckb": {}, "dv": {}, "fa": {},
	"ha": {}, "he": {}, "iw": {}, "khw": {}, "ks": {},
	"ku": {}, "ps": {}, "sd": {}, "ug": {}, "ur": {}, "yi": {},
}

var rtlScripts = map[string]struct{}{
	"Arab": {}, "Hebr": {}, "Syrc": {}, "Thaa": {}, "Nkoo": {}, "Adlm": {},
}

// ParseTag parses and normalizes a BCP 47 language tag.
func ParseTag(raw string) (Tag, error) {
	cleaned := strings.TrimSpace(strings.ReplaceAll(raw, "_", "-"))
	if cleaned == "" || len(cleaned) > 64 {
		return Tag{}, ErrInvalidLanguageTag
	}
	parts := strings.Split(cleaned, "-")
	if len(parts) == 0 {
		return Tag{}, ErrInvalidLanguageTag
	}
	lang := strings.ToLower(parts[0])
	if len(lang) < 2 || len(lang) > 8 || !isAlphaASCII(lang) {
		return Tag{}, ErrInvalidLanguageTag
	}
	// Normalize legacy ISO 639 codes
	switch lang {
	case "iw":
		lang = "he"
	case "in":
		lang = "id"
	case "ji":
		lang = "yi"
	}

	tag := Tag{Language: lang}
	idx := 1
	if idx < len(parts) && len(parts[idx]) == 4 && isAlphaASCII(parts[idx]) {
		tag.Script = strings.ToUpper(parts[idx][:1]) + strings.ToLower(parts[idx][1:])
		idx++
	}
	if idx < len(parts) {
		reg := parts[idx]
		if (len(reg) == 2 && isAlphaASCII(reg)) || (len(reg) == 3 && isDigitASCII(reg)) {
			tag.Region = strings.ToUpper(reg)
			idx++
		}
	}
	// Validate remaining subtags (variants/extensions) are alphanumeric 1..8 chars
	for ; idx < len(parts); idx++ {
		sub := parts[idx]
		if len(sub) < 1 || len(sub) > 8 || !isAlphaNumASCII(sub) {
			return Tag{}, ErrInvalidLanguageTag
		}
	}

	var b strings.Builder
	b.WriteString(tag.Language)
	if tag.Script != "" {
		b.WriteByte('-')
		b.WriteString(tag.Script)
	}
	if tag.Region != "" {
		b.WriteByte('-')
		b.WriteString(tag.Region)
	}
	tag.Canonical = b.String()
	return tag, nil
}

// Direction returns DirectionRTL for right-to-left scripts/languages and DirectionLTR otherwise.
func (t Tag) Direction() Direction {
	if _, ok := rtlScripts[t.Script]; ok {
		return DirectionRTL
	}
	if t.Script == "Latn" {
		return DirectionLTR
	}
	if _, ok := rtlLanguages[t.Language]; ok {
		return DirectionRTL
	}
	return DirectionLTR
}

// FallbackChain returns the ordered lookup chain for a tag (e.g., ["zh-Hant-HK", "zh-Hant", "zh", fallback]).
func (t Tag) FallbackChain(fallback string) []string {
	seen := make(map[string]struct{}, 4)
	var out []string
	add := func(s string) {
		if s == "" {
			return
		}
		if _, exists := seen[s]; !exists {
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	add(t.Canonical)
	if t.Script != "" && t.Region != "" {
		add(t.Language + "-" + t.Script)
	}
	if t.Region != "" {
		add(t.Language + "-" + t.Region)
	}
	add(t.Language)
	if fbTag, err := ParseTag(fallback); err == nil {
		add(fbTag.Canonical)
		add(fbTag.Language)
	} else if fallback != "" {
		add(fallback)
	}
	return out
}

type acceptEntry struct {
	raw   string
	tag   Tag
	isAll bool
	q     float64
	order int
}

// NegotiateAcceptLanguage selects the best matching supported locale for an RFC 9110 / RFC 4647 Accept-Language header.
func NegotiateAcceptLanguage(header string, supported []string, fallback string) string {
	if len(supported) == 0 {
		return fallback
	}
	normSupported := make([]Tag, 0, len(supported))
	for _, s := range supported {
		if t, err := ParseTag(s); err == nil {
			normSupported = append(normSupported, t)
		}
	}
	if len(normSupported) == 0 {
		return fallback
	}
	if strings.TrimSpace(header) == "" || len(header) > 4096 {
		return fallback
	}

	rawParts := strings.Split(header, ",")
	if len(rawParts) > 64 {
		rawParts = rawParts[:64]
	}
	entries := make([]acceptEntry, 0, len(rawParts))
	for i, part := range rawParts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		sub := strings.Split(part, ";")
		langRange := strings.TrimSpace(sub[0])
		q := 1.0
		validQ := true
		for _, param := range sub[1:] {
			param = strings.TrimSpace(param)
			if strings.HasPrefix(param, "q=") || strings.HasPrefix(param, "Q=") {
				val, err := strconv.ParseFloat(strings.TrimSpace(param[2:]), 64)
				if err != nil || val < 0 || val > 1.0 {
					validQ = false
					break
				}
				q = val
			}
		}
		if !validQ || q <= 0 {
			continue
		}
		if langRange == "*" {
			entries = append(entries, acceptEntry{raw: "*", isAll: true, q: q, order: i})
			continue
		}
		if t, err := ParseTag(langRange); err == nil {
			entries = append(entries, acceptEntry{raw: t.Canonical, tag: t, q: q, order: i})
		}
	}

	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].q != entries[j].q {
			return entries[i].q > entries[j].q
		}
		return entries[i].order < entries[j].order
	})

	for _, e := range entries {
		if e.isAll {
			return normSupported[0].Canonical
		}
		// 1. Exact canonical match
		for _, sup := range normSupported {
			if strings.EqualFold(sup.Canonical, e.tag.Canonical) {
				return sup.Canonical
			}
		}
		// 2. Language + Script or Language + Region match
		for _, sup := range normSupported {
			if sup.Language == e.tag.Language && e.tag.Region != "" && sup.Region == e.tag.Region {
				return sup.Canonical
			}
			if sup.Language == e.tag.Language && e.tag.Script != "" && sup.Script == e.tag.Script {
				return sup.Canonical
			}
		}
		// 3. Base language match
		for _, sup := range normSupported {
			if sup.Language == e.tag.Language {
				return sup.Canonical
			}
		}
	}

	return fallback
}

func isAlphaASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return false
		}
	}
	return true
}

func isDigitASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isAlphaNumASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}
