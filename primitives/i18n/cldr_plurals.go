package i18n

import (
	"math"
	"strings"
)

// PluralCategory represents a Unicode CLDR plural category.
type PluralCategory string

const (
	CategoryZero  PluralCategory = "zero"
	CategoryOne   PluralCategory = "one"
	CategoryTwo   PluralCategory = "two"
	CategoryFew   PluralCategory = "few"
	CategoryMany  PluralCategory = "many"
	CategoryOther PluralCategory = "other"
)

// SelectCardinalPlural returns the CLDR cardinal plural category for a locale and count.
func SelectCardinalPlural(locale string, n float64) PluralCategory {
	lang := baseLanguage(locale)
	absN := math.Abs(n)
	i := int64(math.Trunc(absN))
	isInt := absN == float64(i)

	switch lang {
	case "zh", "ja", "ko", "vi", "id", "ms", "th", "tr", "az", "ka", "km", "lo", "my":
		// East/Southeast Asian & Turkic invariant cardinal plural
		return CategoryOther

	case "ar":
		// Arabic 6-form cardinal rules (zero, one, two, few, many, other)
		if !isInt {
			return CategoryOther
		}
		if i == 0 {
			return CategoryZero
		}
		if i == 1 {
			return CategoryOne
		}
		if i == 2 {
			return CategoryTwo
		}
		mod100 := i % 100
		if mod100 >= 3 && mod100 <= 10 {
			return CategoryFew
		}
		if mod100 >= 11 && mod100 <= 99 {
			return CategoryMany
		}
		return CategoryOther

	case "ru", "uk", "be", "sr", "hr", "bs":
		// East/South Slavic 4-form cardinal rules
		if !isInt {
			return CategoryOther
		}
		mod10 := i % 10
		mod100 := i % 100
		if mod10 == 1 && mod100 != 11 {
			return CategoryOne
		}
		if mod10 >= 2 && mod10 <= 4 && (mod100 < 12 || mod100 > 14) {
			return CategoryFew
		}
		if mod10 == 0 || (mod10 >= 5 && mod10 <= 9) || (mod100 >= 11 && mod100 <= 14) {
			return CategoryMany
		}
		return CategoryOther

	case "pl":
		// Polish cardinal rules
		if !isInt {
			return CategoryOther
		}
		if i == 1 {
			return CategoryOne
		}
		mod10 := i % 10
		mod100 := i % 100
		if mod10 >= 2 && mod10 <= 4 && (mod100 < 12 || mod100 > 14) {
			return CategoryFew
		}
		return CategoryMany

	case "cs", "sk":
		// Czech / Slovak cardinal rules
		if !isInt {
			return CategoryMany
		}
		if i == 1 {
			return CategoryOne
		}
		if i >= 2 && i <= 4 {
			return CategoryFew
		}
		return CategoryOther

	case "cy":
		// Welsh 6-form cardinal rules
		if !isInt {
			return CategoryOther
		}
		switch i {
		case 0:
			return CategoryZero
		case 1:
			return CategoryOne
		case 2:
			return CategoryTwo
		case 3:
			return CategoryFew
		case 6:
			return CategoryMany
		default:
			return CategoryOther
		}

	case "ga":
		// Irish 5-form cardinal rules
		if !isInt {
			return CategoryOther
		}
		switch {
		case i == 1:
			return CategoryOne
		case i == 2:
			return CategoryTwo
		case i >= 3 && i <= 6:
			return CategoryFew
		case i >= 7 && i <= 10:
			return CategoryMany
		default:
			return CategoryOther
		}

	case "he", "iw":
		// Hebrew cardinal rules
		if !isInt {
			return CategoryOther
		}
		if i == 1 {
			return CategoryOne
		}
		if i == 2 {
			return CategoryTwo
		}
		return CategoryOther

	case "fr", "pt", "hi", "bn", "fa":
		// French / Portuguese / Hindi: 0 and 1 are "one" (for integer 0 or 1)
		if isInt && (i == 0 || i == 1) {
			return CategoryOne
		}
		return CategoryOther

	default:
		// English, German, Spanish, Italian, Dutch, Swedish, etc.
		if isInt && i == 1 {
			return CategoryOne
		}
		return CategoryOther
	}
}

// SelectOrdinalPlural returns the CLDR ordinal plural category (e.g., 1st -> "one", 2nd -> "two", 3rd -> "few", 4th -> "other").
func SelectOrdinalPlural(locale string, n int64) PluralCategory {
	lang := baseLanguage(locale)
	absN := n
	if absN < 0 {
		absN = -absN
	}
	switch lang {
	case "en":
		mod10 := absN % 10
		mod100 := absN % 100
		if mod10 == 1 && mod100 != 11 {
			return CategoryOne
		}
		if mod10 == 2 && mod100 != 12 {
			return CategoryTwo
		}
		if mod10 == 3 && mod100 != 13 {
			return CategoryFew
		}
		return CategoryOther
	case "fr", "it", "es":
		if absN == 1 {
			return CategoryOne
		}
		return CategoryOther
	default:
		return CategoryOther
	}
}

func baseLanguage(locale string) string {
	t, err := ParseTag(locale)
	if err == nil {
		return t.Language
	}
	cleaned := strings.ToLower(strings.TrimSpace(locale))
	if idx := strings.IndexAny(cleaned, "-_"); idx > 0 {
		return cleaned[:idx]
	}
	return cleaned
}
