package search

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

const (
	// MaxQueryBytes bounds raw query strings parsed by ParseQuery.
	MaxQueryBytes = 4096
	// MaxQueryClauses bounds boolean clauses per query to prevent combinatorial resource exhaustion.
	MaxQueryClauses = 64
	// MaxFuzzyDistance bounds Levenshtein edit distance to <= 2.
	MaxFuzzyDistance = 2
)

var (
	// ErrEmptyDocumentID indicates a Document has an empty ID.
	ErrEmptyDocumentID = errors.New("search: document ID must not be empty")
	// ErrInvalidQuery indicates a query string or AST violates syntax or safety bounds.
	ErrInvalidQuery = errors.New("search: invalid or unbounded search query")
	// ErrIndexLocked indicates another writer holds the directory lock.
	ErrIndexLocked = errors.New("search: index directory is locked by another writer")
	// ErrIndexClosed indicates an operation was attempted after Engine.Close().
	ErrIndexClosed = errors.New("search: engine is closed")
	// ErrCorruptIndex indicates an interior WAL or snapshot checksum failed verification.
	ErrCorruptIndex = errors.New("search: index storage checksum corruption detected")
)

// ClauseOccur specifies boolean requirement semantics on a QueryClause.
type ClauseOccur string

const (
	OccurShould  ClauseOccur = "should"
	OccurMust    ClauseOccur = "must"
	OccurMustNot ClauseOccur = "must_not"
)

// ClauseKind specifies the lexical matching mode of a QueryClause.
type ClauseKind string

const (
	ClauseTerm   ClauseKind = "term"
	ClausePhrase ClauseKind = "phrase"
	ClausePrefix ClauseKind = "prefix"
	ClauseFuzzy  ClauseKind = "fuzzy"
)

// QueryClause represents one parsed or programmatically constructed clause.
type QueryClause struct {
	Occur         ClauseOccur `json:"occur"`
	Kind          ClauseKind  `json:"kind"`
	Field         string      `json:"field,omitempty"`
	Term          string      `json:"term,omitempty"`
	Phrase        []string    `json:"phrase,omitempty"`
	FuzzyDistance int         `json:"fuzzy_distance,omitempty"`
}

// Query represents a structured boolean query over one or more QueryClauses.
type Query struct {
	Clauses []QueryClause `json:"clauses"`
}

// ParseQuery parses a human search expression (`+must -must_not "exact phrase" prefix* term~1 field:value`)
// into a bounded *Query AST. Empty/whitespace queries return an empty match-all *Query.
func ParseQuery(raw string) (*Query, error) {
	if len(raw) > MaxQueryBytes {
		return nil, fmt.Errorf("%w: query exceeds %d bytes", ErrInvalidQuery, MaxQueryBytes)
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return &Query{}, nil
	}

	var clauses []QueryClause
	i := 0
	n := len(s)

	for i < n {
		for i < n && isSpaceByte(s[i]) {
			i++
		}
		if i >= n {
			break
		}
		if len(clauses) >= MaxQueryClauses {
			return nil, fmt.Errorf("%w: query exceeds %d clauses", ErrInvalidQuery, MaxQueryClauses)
		}

		occur := OccurShould
		if s[i] == '+' && i+1 < n && !isSpaceByte(s[i+1]) {
			occur = OccurMust
			i++
		} else if s[i] == '-' && i+1 < n && !isSpaceByte(s[i+1]) {
			occur = OccurMustNot
			i++
		}

		// Optional `field:` prefix before quoted phrase or bare token
		field := ""
		colonPos := scanFieldPrefix(s, i)
		if colonPos > i {
			field = strings.TrimSpace(s[i:colonPos])
			i = colonPos + 1
			if i >= n {
				break
			}
		}

		if s[i] == '"' {
			i++
			start := i
			for i < n && s[i] != '"' {
				i++
			}
			phraseRaw := s[start:i]
			if i < n && s[i] == '"' {
				i++
			}
			words := strings.Fields(phraseRaw)
			if len(words) > 0 {
				clauses = append(clauses, QueryClause{
					Occur:  occur,
					Kind:   ClausePhrase,
					Field:  field,
					Phrase: words,
				})
			}
			continue
		}

		start := i
		for i < n && !isSpaceByte(s[i]) {
			i++
		}
		tok := s[start:i]
		if tok == "" {
			continue
		}

		if strings.HasSuffix(tok, "*") && len(tok) > 1 {
			prefix := strings.TrimSuffix(tok, "*")
			clauses = append(clauses, QueryClause{
				Occur: occur,
				Kind:  ClausePrefix,
				Field: field,
				Term:  prefix,
			})
			continue
		}

		if tilde := strings.LastIndexByte(tok, '~'); tilde > 0 {
			base := tok[:tilde]
			distStr := tok[tilde+1:]
			dist := 1
			if distStr != "" {
				parsed, err := strconv.Atoi(distStr)
				if err != nil || parsed < 0 || parsed > MaxFuzzyDistance {
					return nil, fmt.Errorf("%w: fuzzy edit distance %q outside [0, %d]", ErrInvalidQuery, distStr, MaxFuzzyDistance)
				}
				dist = parsed
			}
			if dist == 0 {
				clauses = append(clauses, QueryClause{
					Occur: occur,
					Kind:  ClauseTerm,
					Field: field,
					Term:  base,
				})
			} else {
				clauses = append(clauses, QueryClause{
					Occur:         occur,
					Kind:          ClauseFuzzy,
					Field:         field,
					Term:          base,
					FuzzyDistance: dist,
				})
			}
			continue
		}

		clauses = append(clauses, QueryClause{
			Occur: occur,
			Kind:  ClauseTerm,
			Field: field,
			Term:  tok,
		})
	}

	return &Query{Clauses: clauses}, nil
}

func scanFieldPrefix(s string, start int) int {
	for j := start; j < len(s); j++ {
		ch := s[j]
		if ch == ':' {
			if j > start && j+1 < len(s) && !isSpaceByte(s[j+1]) {
				return j
			}
			return -1
		}
		if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' || ch == '.') {
			return -1
		}
	}
	return -1
}

func isSpaceByte(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}

// BoundedLevenshtein computes the Levenshtein edit distance between a and b,
// returning maxDist+1 early if the distance exceeds maxDist.
// Uses a zero-allocation ASCII byte fast-path and stack-backed [64]rune / [65]int DP buffers.
func BoundedLevenshtein(a, b string, maxDist int) int {
	if maxDist < 0 {
		return maxDist + 1
	}
	if a == b {
		return 0
	}

	if isPureASCII(a) && isPureASCII(b) {
		if len(b) > len(a) {
			a, b = b, a
		}
		la, lb := len(a), len(b)
		if la-lb > maxDist {
			return maxDist + 1
		}
		if lb == 0 {
			return la
		}

		var prevStack, currStack [65]int
		var prev, curr []int
		if lb <= 64 {
			prev = prevStack[:lb+1]
			curr = currStack[:lb+1]
		} else {
			prev = make([]int, lb+1)
			curr = make([]int, lb+1)
		}
		for j := 0; j <= lb; j++ {
			prev[j] = j
		}
		for i := 1; i <= la; i++ {
			ai := a[i-1]
			curr[0] = i
			rowMin := i
			for j := 1; j <= lb; j++ {
				cost := 0
				if ai != b[j-1] {
					cost = 1
				}
				del := prev[j] + 1
				ins := curr[j-1] + 1
				sub := prev[j-1] + cost
				v := min(del, min(ins, sub))
				curr[j] = v
				if v < rowMin {
					rowMin = v
				}
			}
			if rowMin > maxDist {
				return maxDist + 1
			}
			prev, curr = curr, prev
		}
		return prev[lb]
	}

	var raStack, rbStack [64]rune
	ra := decodeRunesStackOrHeap(a, &raStack)
	rb := decodeRunesStackOrHeap(b, &rbStack)
	if len(rb) > len(ra) {
		ra, rb = rb, ra
	}
	la, lb := len(ra), len(rb)
	if la-lb > maxDist {
		return maxDist + 1
	}
	if lb == 0 {
		return la
	}

	var prevStack, currStack [65]int
	var prev, curr []int
	if lb <= 64 {
		prev = prevStack[:lb+1]
		curr = currStack[:lb+1]
	} else {
		prev = make([]int, lb+1)
		curr = make([]int, lb+1)
	}
	for j := 0; j <= lb; j++ {
		prev[j] = j
	}
	for i := 1; i <= la; i++ {
		ri := ra[i-1]
		curr[0] = i
		rowMin := i
		for j := 1; j <= lb; j++ {
			cost := 0
			if ri != rb[j-1] {
				cost = 1
			}
			del := prev[j] + 1
			ins := curr[j-1] + 1
			sub := prev[j-1] + cost
			v := min(del, min(ins, sub))
			curr[j] = v
			if v < rowMin {
				rowMin = v
			}
		}
		if rowMin > maxDist {
			return maxDist + 1
		}
		prev, curr = curr, prev
	}
	return prev[lb]
}

func isPureASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func decodeRunesStackOrHeap(s string, stack *[64]rune) []rune {
	n := 0
	for _, r := range s {
		if n >= len(stack) {
			return []rune(s)
		}
		stack[n] = r
		n++
	}
	return stack[:n]
}
