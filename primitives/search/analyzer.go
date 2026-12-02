package search

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Token represents an analyzed lexical token with position and byte offsets into the source text.
type Token struct {
	Term      string `json:"term"`
	Original  string `json:"original"`
	Position  int    `json:"position"`
	StartByte int    `json:"start_byte"`
	EndByte   int    `json:"end_byte"`
}

// AnalyzerConfig configures text tokenization, folding, stopword removal, and stemming.
type AnalyzerConfig struct {
	Language        string   // "en" (default), "es", "fr", "de", or "none"
	ASCIIFold       bool     // Fold Latin diacritics to ASCII equivalents (enabled by default via NewAnalyzer)
	DisableStemming bool     // Disable Porter-style stemming
	CustomStopWords []string // Additional stopwords to ignore
}

// DefaultAnalyzerConfig returns the standard English full-text AnalyzerConfig.
func DefaultAnalyzerConfig() AnalyzerConfig {
	return AnalyzerConfig{
		Language:  "en",
		ASCIIFold: true,
	}
}

// Analyzer transforms raw UTF-8 text into normalized Token sequences.
type Analyzer struct {
	cfg       AnalyzerConfig
	stopWords map[string]struct{}
}

// NewAnalyzer constructs an Analyzer for cfg.
func NewAnalyzer(cfg AnalyzerConfig) *Analyzer {
	lang := strings.ToLower(strings.TrimSpace(cfg.Language))
	if lang == "" {
		lang = "en"
	}
	cfg.Language = lang

	sw := make(map[string]struct{}, 64)
	for _, w := range builtinStopWords(lang) {
		sw[w] = struct{}{}
	}
	for _, w := range cfg.CustomStopWords {
		clean := strings.ToLower(strings.TrimSpace(w))
		if cfg.ASCIIFold {
			clean = FoldASCII(clean)
		}
		if clean != "" {
			sw[clean] = struct{}{}
		}
	}
	return &Analyzer{
		cfg:       cfg,
		stopWords: sw,
	}
}

// Analyze tokenizes text into normalized Tokens, tracking sequential positions and original byte spans.
func (a *Analyzer) Analyze(text string) []Token {
	return a.analyzeInternal(text, true)
}

// AnalyzeKeepStopWords tokenizes text while retaining stopwords (used for exact phrase queries and snippet alignment).
func (a *Analyzer) AnalyzeKeepStopWords(text string) []Token {
	return a.analyzeInternal(text, false)
}

// NormalizeTerm normalizes a single query term using the analyzer's folding and stemming pipeline.
func (a *Analyzer) NormalizeTerm(raw string, applyStemming bool) string {
	trimmed := trimASCIISpace(raw)
	if trimmed == "" {
		return ""
	}
	if isLowerASCIIClean(trimmed) {
		if applyStemming && !a.cfg.DisableStemming && a.cfg.Language == "en" {
			return StemEnglish(trimmed)
		}
		return trimmed
	}
	s := strings.ToLower(strings.TrimSpace(raw))
	if a.cfg.ASCIIFold {
		s = FoldASCII(s)
	}
	if applyStemming && !a.cfg.DisableStemming && a.cfg.Language == "en" {
		s = StemEnglish(s)
	}
	return s
}

func trimASCIISpace(s string) string {
	start := 0
	for start < len(s) && (s[start] == ' ' || s[start] == '\t' || s[start] == '\n' || s[start] == '\r') {
		start++
	}
	end := len(s)
	for end > start && (s[end-1] == ' ' || s[end-1] == '\t' || s[end-1] == '\n' || s[end-1] == '\r') {
		end--
	}
	if start < end && (s[start] >= utf8.RuneSelf || s[end-1] >= utf8.RuneSelf) {
		return strings.TrimSpace(s)
	}
	return s[start:end]
}

func isLowerASCIIClean(s string) bool {
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b >= utf8.RuneSelf || (b >= 'A' && b <= 'Z') {
			return false
		}
	}
	return true
}

func isASCIITokenByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func asciiLowerString(s string) string {
	var buf strings.Builder
	buf.Grow(len(s))
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		buf.WriteByte(b)
	}
	return buf.String()
}

func (a *Analyzer) analyzeInternal(text string, dropStopWords bool) []Token {
	n := len(text)
	if n == 0 {
		return nil
	}
	tokens := make([]Token, 0, min(64, n/6+1))
	pos := 0
	i := 0
	stemEN := !a.cfg.DisableStemming && a.cfg.Language == "en"
	var lowStack [32]byte

	for i < n {
		// Fast-path skip over ASCII non-token separators (spaces, punctuation).
		for i < n && text[i] < utf8.RuneSelf && !isASCIITokenByte(text[i]) {
			i++
		}
		if i >= n {
			break
		}

		// ASCII token fast-path: scans [a-zA-Z0-9] + internal ASCII apostrophes without UTF-8 rune decoding
		// or strings.ToLower/ReplaceAll/FoldASCII allocations on pure lowercase ASCII tokens.
		if text[i] < utf8.RuneSelf {
			start := i
			hasUpper := text[i] >= 'A' && text[i] <= 'Z'
			pureASCII := true
			i++
			for i < n {
				b := text[i]
				if b < utf8.RuneSelf {
					if isASCIITokenByte(b) {
						if b >= 'A' && b <= 'Z' {
							hasUpper = true
						}
						i++
						continue
					}
					if b == '\'' && i+1 < n {
						if text[i+1] < utf8.RuneSelf {
							if isASCIITokenByte(text[i+1]) {
								i++
								continue
							}
							break
						}
						pureASCII = false
						break
					}
					break
				}
				pureASCII = false
				break
			}

			if pureASCII {
				orig := text[start:i]
				var norm string
				if !hasUpper {
					norm = orig
					if dropStopWords {
						if _, isStop := a.stopWords[norm]; isStop {
							pos++
							continue
						}
					}
				} else if dropStopWords && len(orig) <= len(lowStack) {
					for k := 0; k < len(orig); k++ {
						ch := orig[k]
						if ch >= 'A' && ch <= 'Z' {
							ch += 'a' - 'A'
						}
						lowStack[k] = ch
					}
					if _, isStop := a.stopWords[string(lowStack[:len(orig)])]; isStop {
						pos++
						continue
					}
					norm = string(lowStack[:len(orig)])
				} else {
					norm = asciiLowerString(orig)
					if dropStopWords {
						if _, isStop := a.stopWords[norm]; isStop {
							pos++
							continue
						}
					}
				}
				if stemEN {
					norm = StemEnglish(norm)
				}
				tokens = append(tokens, Token{
					Term:      norm,
					Original:  orig,
					Position:  pos,
					StartByte: start,
					EndByte:   i,
				})
				pos++
				continue
			}

			// Token crossed into non-ASCII mid-word: rewind to start and fall through to general UTF-8 scanner.
			i = start
		}

		r, width := utf8.DecodeRuneInString(text[i:])
		if !isTokenRune(r) {
			i += width
			continue
		}
		start := i
		i += width
		for i < n {
			nr, nw := utf8.DecodeRuneInString(text[i:])
			if isTokenRune(nr) {
				i += nw
				continue
			}
			// Allow internal apostrophe inside alphanumeric words (e.g. "don't", "don’t")
			if (nr == '\'' || nr == '\u2019') && i+nw < n {
				nextR, _ := utf8.DecodeRuneInString(text[i+nw:])
				if unicode.IsLetter(nextR) || unicode.IsNumber(nextR) {
					i += nw
					continue
				}
			}
			break
		}
		orig := text[start:i]
		norm := strings.ToLower(orig)
		norm = strings.ReplaceAll(norm, "\u2019", "'")
		if a.cfg.ASCIIFold {
			norm = FoldASCII(norm)
		}
		norm = strings.Trim(norm, "'")
		if norm == "" {
			continue
		}
		if dropStopWords {
			if _, isStop := a.stopWords[norm]; isStop {
				pos++
				continue
			}
		}
		if stemEN {
			norm = StemEnglish(norm)
		}
		tokens = append(tokens, Token{
			Term:      norm,
			Original:  orig,
			Position:  pos,
			StartByte: start,
			EndByte:   i,
		})
		pos++
	}
	return tokens
}

func isTokenRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsNumber(r)
}

// FoldASCII maps common accented Latin characters (Latin-1 Supplement and Latin Extended-A) to ASCII.
func FoldASCII(s string) string {
	needsFold := false
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			needsFold = true
			break
		}
	}
	if !needsFold {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r < utf8.RuneSelf {
			b.WriteByte(byte(r))
			continue
		}
		if mapped, ok := latinFoldTable[r]; ok {
			b.WriteString(mapped)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

var latinFoldTable = map[rune]string{
	'à': "a", 'á': "a", 'â': "a", 'ã': "a", 'ä': "a", 'å': "a", 'ā': "a", 'ă': "a", 'ą': "a",
	'À': "a", 'Á': "a", 'Â': "a", 'Ã': "a", 'Ä': "a", 'Å': "a", 'Ā': "a", 'Ă': "a", 'Ą': "a",
	'æ': "ae", 'Æ': "ae",
	'ç': "c", 'ć': "c", 'ĉ': "c", 'ċ': "c", 'č': "c",
	'Ç': "c", 'Ć': "c", 'Ĉ': "c", 'Ċ': "c", 'Č': "c",
	'ď': "d", 'đ': "d", 'Ď': "d", 'Đ': "d",
	'è': "e", 'é': "e", 'ê': "e", 'ë': "e", 'ē': "e", 'ĕ': "e", 'ė': "e", 'ę': "e", 'ě': "e",
	'È': "e", 'É': "e", 'Ê': "e", 'Ë': "e", 'Ē': "e", 'Ĕ': "e", 'Ė': "e", 'Ę': "e", 'Ě': "e",
	'ì': "i", 'í': "i", 'î': "i", 'ï': "i", 'ī': "i", 'ĭ': "i", 'į': "i",
	'Ì': "i", 'Í': "i", 'Î': "i", 'Ï': "i", 'Ī': "i", 'Ĭ': "i", 'Į': "i",
	'ł': "l", 'Ł': "l",
	'ñ': "n", 'ń': "n", 'ņ': "n", 'ň': "n", 'Ñ': "n", 'Ń': "n", 'Ņ': "n", 'Ň': "n",
	'ò': "o", 'ó': "o", 'ô': "o", 'õ': "o", 'ö': "o", 'ø': "o", 'ō': "o", 'ŏ': "o", 'ő': "o",
	'Ò': "o", 'Ó': "o", 'Ô': "o", 'Õ': "o", 'Ö': "o", 'Ø': "o", 'Ō': "o", 'Ŏ': "o", 'Ő': "o",
	'œ': "oe", 'Œ': "oe",
	'ś': "s", 'ŝ': "s", 'ş': "s", 'š': "s", 'Ś': "s", 'Ŝ': "s", 'Ş': "s", 'Š': "s",
	'ß': "ss",
	'ù': "u", 'ú': "u", 'û': "u", 'ü': "u", 'ũ': "u", 'ū': "u", 'ŭ': "u", 'ů': "u", 'ű': "u",
	'Ù': "u", 'Ú': "u", 'Û': "u", 'Ü': "u", 'Ũ': "u", 'Ū': "u", 'Ŭ': "u", 'Ů': "u", 'Ű': "u",
	'ý': "y", 'ÿ': "y", 'Ý': "y", 'Ÿ': "y",
	'ź': "z", 'ż': "z", 'ž': "z", 'Ź': "z", 'Ż': "z", 'Ž': "z",
}

func builtinStopWords(lang string) []string {
	switch lang {
	case "en":
		return []string{
			"a", "an", "and", "are", "as", "at", "be", "but", "by", "for",
			"if", "in", "into", "is", "it", "no", "not", "of", "on", "or",
			"such", "that", "the", "their", "then", "there", "these", "they",
			"this", "to", "was", "will", "with",
		}
	case "es":
		return []string{"de", "la", "que", "el", "en", "y", "a", "los", "del", "se", "las", "por", "un", "para", "con", "no", "una", "su", "al", "lo"}
	case "fr":
		return []string{"de", "la", "le", "les", "des", "en", "un", "une", "du", "au", "et", "est", "dans", "pour", "que", "qui", "sur", "par", "pas"}
	case "de":
		return []string{"der", "die", "und", "in", "den", "von", "zu", "das", "mit", "sich", "des", "auf", "fur", "ist", "im", "dem", "nicht", "ein", "eine"}
	default:
		return nil
	}
}
