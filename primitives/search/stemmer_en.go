package search

import "strings"

// StemEnglish applies a deterministic, allocation-light Porter-style English suffix stemmer.
func StemEnglish(word string) string {
	w := strings.ToLower(strings.TrimSpace(word))
	if len(w) <= 3 {
		return w
	}

	// Step 1a: plurals
	switch {
	case strings.HasSuffix(w, "sses"):
		w = w[:len(w)-2]
	case strings.HasSuffix(w, "ies"):
		if len(w) > 4 {
			w = w[:len(w)-3] + "i"
		} else {
			w = w[:len(w)-2]
		}
	case strings.HasSuffix(w, "ss") || strings.HasSuffix(w, "us"):
		// keep unchanged
	case strings.HasSuffix(w, "s") && len(w) > 3 && containsVowel(w[:len(w)-1]):
		w = w[:len(w)-1]
	}

	// Step 1b: -eed, -ed, -ing
	switch {
	case strings.HasSuffix(w, "eed"):
		base := w[:len(w)-3]
		if measureVC(base) > 0 {
			w = w[:len(w)-1]
		}
	case strings.HasSuffix(w, "ed"):
		base := w[:len(w)-2]
		if containsVowel(base) && len(base) >= 3 {
			w = normalizePostStep1b(base)
		}
	case strings.HasSuffix(w, "ing"):
		base := w[:len(w)-3]
		if containsVowel(base) && len(base) >= 3 {
			w = normalizePostStep1b(base)
		}
	}

	// Step 1c: terminal y -> i when stem has vowel
	if strings.HasSuffix(w, "y") && len(w) > 3 && containsVowel(w[:len(w)-1]) {
		w = w[:len(w)-1] + "i"
	}

	// Step 2 & 3: common derivational suffixes
	suffixes := []struct {
		suf string
		rep string
	}{
		{"ational", "ate"},
		{"tional", "tion"},
		{"enci", "ence"},
		{"anci", "ance"},
		{"izer", "ize"},
		{"abli", "able"},
		{"alli", "al"},
		{"entli", "ent"},
		{"eli", "e"},
		{"ousli", "ous"},
		{"ization", "ize"},
		{"ation", "ate"},
		{"ator", "ate"},
		{"alism", "al"},
		{"iveness", "ive"},
		{"fulness", "ful"},
		{"ousness", "ous"},
		{"aliti", "al"},
		{"iviti", "ive"},
		{"biliti", "ble"},
		{"icate", "ic"},
		{"ative", ""},
		{"alize", "al"},
		{"iciti", "ic"},
		{"ical", "ic"},
		{"ness", ""},
		{"ful", ""},
	}
	for _, rule := range suffixes {
		if strings.HasSuffix(w, rule.suf) {
			base := w[:len(w)-len(rule.suf)]
			if measureVC(base) > 0 && len(base+rule.rep) >= 3 {
				w = base + rule.rep
			}
			break
		}
	}

	// Step 4: residual suffixes when measureVC > 1
	for _, suf := range []string{"ement", "ment", "ance", "ence", "able", "ible", "ant", "ent", "ism", "ate", "iti", "ous", "ive", "ize"} {
		if strings.HasSuffix(w, suf) {
			base := w[:len(w)-len(suf)]
			if measureVC(base) > 1 && len(base) >= 3 {
				w = base
			}
			break
		}
	}

	// Step 5: trailing silent 'e'
	if strings.HasSuffix(w, "e") && len(w) > 4 {
		base := w[:len(w)-1]
		if measureVC(base) > 1 {
			w = base
		}
	}
	return w
}

func normalizePostStep1b(base string) string {
	if strings.HasSuffix(base, "at") || strings.HasSuffix(base, "bl") || strings.HasSuffix(base, "iz") {
		return base + "e"
	}
	if len(base) >= 2 {
		last := base[len(base)-1]
		prev := base[len(base)-2]
		if last == prev && !isStemVowel(base, len(base)-1) && last != 'l' && last != 's' && last != 'z' {
			return base[:len(base)-1]
		}
	}
	return base
}

func isStemVowel(w string, i int) bool {
	switch w[i] {
	case 'a', 'e', 'i', 'o', 'u':
		return true
	case 'y':
		if i == 0 {
			return false
		}
		return !isStemVowel(w, i-1)
	default:
		return false
	}
}

func containsVowel(w string) bool {
	for i := 0; i < len(w); i++ {
		if isStemVowel(w, i) {
			return true
		}
	}
	return false
}

func measureVC(w string) int {
	m := 0
	inVowel := false
	for i := 0; i < len(w); i++ {
		v := isStemVowel(w, i)
		if v {
			inVowel = true
		} else if inVowel {
			m++
			inVowel = false
		}
	}
	return m
}
