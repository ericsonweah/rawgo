package waf

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// Version is the semantic version of github.com/ericsonweah/rawgo/primitives/waf.
const Version = "0.2.0"

const (
	// CategoryJSONLimit classifies JSON body depth, key-count, or string-size policy violations.
	CategoryJSONLimit AttackCategory = "JSON_LIMIT"
	// CategoryTemplateInjection classifies client/server template injection payloads.
	CategoryTemplateInjection AttackCategory = "TEMPLATE_INJECTION"
	// CategoryOutboundLeak classifies CRS 950xxx/951xxx outbound SQL/key/stack data leakage.
	CategoryOutboundLeak AttackCategory = "OUTBOUND_LEAK"
)

// ============================================================================
// 1. Zero-ReDoS Libinjection-Style O(n) Lexical SQLi Fingerprint Engine
// ============================================================================

// SQLToken represents a single lexeme emitted by the linear O(n) SQL state-machine lexer.
//
// Token Type codes follow Libinjection structural conventions:
//   - 's': string literal ('...', "...")
//   - '1': numeric, hex (0x..., X'...'), binary, boolean, or NULL literal
//   - 'v': SQL variable (@var, @@global, $1)
//   - 'n': identifier / table / column name
//   - 'k': SQL clause/modifier keyword (FROM, WHERE, BY, TABLE, AS, ...)
//   - 'E': query/DML execution keyword (SELECT, INSERT, UPDATE, DELETE, EXEC, ...)
//   - 'K': DDL / administrative / file keyword (DROP, ALTER, TRUNCATE, OUTFILE, LOAD_FILE, ...)
//   - 'U': set operator (UNION, INTERSECT, EXCEPT)
//   - '&': logical conjunction/disjunction (AND, OR, XOR, &&, ||)
//   - 'o': comparison / arithmetic / bitwise operator (=, !=, <>, <=, LIKE, IN, *, ...)
//   - 'f': SQL function identifier followed by '(' (SLEEP, BENCHMARK, PG_SLEEP, CONCAT, ...)
//   - '(', ')', ',', ';': structural delimiters
//   - 'c': SQL comment (--, #, /*...*/)
type SQLToken struct {
	Type   byte   `json:"type"`
	Value  string `json:"value"`
	Offset int    `json:"offset"`
}

// SQLiAttackFamily classifies the structural class of a matched SQLi token fingerprint.
type SQLiAttackFamily string

const (
	SQLiFamilyNone         SQLiAttackFamily = ""
	SQLiFamilyTautology    SQLiAttackFamily = "TAUTOLOGY"
	SQLiFamilyUnion        SQLiAttackFamily = "UNION_QUERY"
	SQLiFamilyStackedQuery SQLiAttackFamily = "STACKED_QUERY"
	SQLiFamilyTimeBlind    SQLiAttackFamily = "TIME_BLIND"
	SQLiFamilyBooleanBlind SQLiAttackFamily = "BOOLEAN_BLIND"
	SQLiFamilyErrorBased   SQLiAttackFamily = "ERROR_OR_COMMENT"
)

// SQLiLexicalResult reports the outcome of zero-ReDoS Libinjection-style SQLi analysis.
type SQLiLexicalResult struct {
	Detected    bool             `json:"detected"`
	Fingerprint string           `json:"fingerprint,omitempty"`
	Family      SQLiAttackFamily `json:"family,omitempty"`
	Context     string           `json:"context,omitempty"` // "unquoted", "single_quote", "double_quote"
	Score       int              `json:"score"`
	Tokens      []SQLToken       `json:"tokens,omitempty"`
}

var sqlKeywordTypeMap = map[string]byte{
	// Set operators ('U')
	"UNION":     'U',
	"INTERSECT": 'U',
	"EXCEPT":    'U',

	// Query / DML starters ('E')
	"SELECT":  'E',
	"INSERT":  'E',
	"UPDATE":  'E',
	"DELETE":  'E',
	"REPLACE": 'E',
	"MERGE":   'E',
	"EXEC":    'E',
	"EXECUTE": 'E',
	"CALL":    'E',
	"HANDLER": 'E',
	"DO":      'E',

	// DDL / Administrative / Destructive / File keywords ('K')
	"DROP":      'K',
	"ALTER":     'K',
	"TRUNCATE":  'K',
	"CREATE":    'K',
	"GRANT":     'K',
	"REVOKE":    'K',
	"SHUTDOWN":  'K',
	"OUTFILE":   'K',
	"DUMPFILE":  'K',
	"LOAD_FILE": 'K',
	"COPY":      'K',

	// Logical operators ('&')
	"AND": 'm', // mapped to '&' below (distinct check unnecessary, direct '&')
	"OR":  '&',
	"XOR": '&',

	// Relational / pattern operators ('o')
	"LIKE":    'o',
	"ILIKE":   'o',
	"RLIKE":   'o',
	"REGEXP":  'o',
	"SIMILAR": 'o',
	"IN":      'o',
	"BETWEEN": 'o',
	"IS":      'o',
	"DIV":     'o',
	"MOD":     'o',
	"SOUNDS":  'o',

	// Constants ('1')
	"NULL":  '1',
	"TRUE":  '1',
	"FALSE": '1',

	// Built-in pseudo-variables ('v')
	"CURRENT_USER":      'v',
	"SESSION_USER":      'v',
	"SYSTEM_USER":       'v',
	"CURRENT_TIMESTAMP": 'v',

	// Known time/blind functions even before paren check ('f')
	"SLEEP":        'f',
	"PG_SLEEP":     'f',
	"BENCHMARK":    'f',
	"EXTRACTVALUE": 'f',
	"UPDATEXML":    'f',
	"XP_CMDSHELL":  'f',

	// SQL clauses & modifiers ('k')
	"ALL":                'k',
	"DISTINCT":           'k',
	"FROM":               'k',
	"WHERE":              'k',
	"HAVING":             'k',
	"GROUP":              'k',
	"ORDER":              'k',
	"BY":                 'k',
	"LIMIT":              'k',
	"OFFSET":             'k',
	"FETCH":              'k',
	"INTO":               'k',
	"VALUES":             'k',
	"SET":                'k',
	"TABLE":              'k',
	"DATABASE":           'k',
	"SCHEMA":             'k',
	"CASE":               'k',
	"WHEN":               'k',
	"THEN":               'k',
	"ELSE":               'k',
	"END":                'k',
	"AS":                 'k',
	"ASC":                'k',
	"DESC":               'k',
	"JOIN":               'k',
	"INNER":              'k',
	"LEFT":               'k',
	"RIGHT":              'k',
	"CROSS":              'k',
	"ON":                 'k',
	"USING":              'k',
	"EXISTS":             'k',
	"NOT":                'k',
	"WAITFOR":            'k',
	"DELAY":              'k',
	"WITH":               'k',
	"INFORMATION_SCHEMA": 'k',
	"PG_CATALOG":         'k',
}

func init() {
	sqlKeywordTypeMap["AND"] = '&'
}

// nonFunctionKeywords are SQL keywords that may precede '(' without being function calls.
var nonFunctionKeywords = map[string]bool{
	"IN": true, "VALUES": true, "SELECT": true, "WHERE": true,
	"AND": true, "OR": true, "XOR": true, "UNION": true,
	"FROM": true, "EXISTS": true, "CASE": true, "WHEN": true,
	"NOT": true, "AS": true, "ON": true, "SET": true, "TABLE": true,
}

// TokenizeSQL tokenizes an SQL or candidate HTTP parameter string in strictly linear O(n) time
// using an explicit finite-state lexer with zero regular-expression backtracking.
//
// It handles ANSI/MySQL string escapes (\', ''), hex/binary literals (0x..., X'...', 0b...),
// line comments (-- and #), block comments (/*...*/), and unwraps MySQL versioned conditional
// comments (/*!50000 ... */) in-place.
func TokenizeSQL(input string) []SQLToken {
	return tokenizeSQLWithQuoteContext(input, 0)
}

func tokenizeSQLWithQuoteContext(s string, openQuote byte) []SQLToken {
	n := len(s)
	if n == 0 {
		return nil
	}
	tokens := make([]SQLToken, 0, 16)
	i := 0
	inConditionalComment := false

	// If simulating injection inside an existing host string literal ('...' or "..."),
	// scan up to the first unescaped matching quote and emit the closed prefix as 's'.
	if openQuote == '\'' || openQuote == '"' {
		closedAt := -1
		j := 0
		for j < n {
			ch := s[j]
			if ch == '\\' && j+1 < n {
				j += 2
				continue
			}
			if ch == openQuote {
				if j+1 < n && s[j+1] == openQuote {
					j += 2
					continue
				}
				closedAt = j
				break
			}
			j++
		}
		if closedAt < 0 {
			return []SQLToken{{Type: 's', Value: s, Offset: 0}}
		}
		tokens = append(tokens, SQLToken{Type: 's', Value: s[:closedAt+1], Offset: 0})
		i = closedAt + 1
	}

	const maxTokens = 256
	for i < n && len(tokens) < maxTokens {
		ch := s[i]

		// Whitespace & null bytes
		if ch <= ' ' || ch == 0x7f {
			i++
			continue
		}

		// Closing */ of unwrapped MySQL conditional comment /*! ... */
		if inConditionalComment && ch == '*' && i+1 < n && s[i+1] == '/' {
			inConditionalComment = false
			i += 2
			continue
		}

		// Block comment /* ... */ or MySQL conditional comment /*!50000 ... */
		if ch == '/' && i+1 < n && s[i+1] == '*' {
			if i+2 < n && s[i+2] == '!' {
				// Unwrap MySQL executable conditional comment!
				inConditionalComment = true
				i += 3
				digits := 0
				for i < n && digits < 6 && s[i] >= '0' && s[i] <= '9' {
					i++
					digits++
				}
				continue
			}
			start := i
			i += 2
			for i < n {
				if s[i] == '*' && i+1 < n && s[i+1] == '/' {
					i += 2
					break
				}
				i++
			}
			tokens = append(tokens, SQLToken{Type: 'c', Value: s[start:i], Offset: start})
			continue
		}

		// Line comment: -- ...
		if ch == '-' && i+1 < n && s[i+1] == '-' {
			start := i
			i += 2
			for i < n && s[i] != '\n' && s[i] != '\r' {
				i++
			}
			tokens = append(tokens, SQLToken{Type: 'c', Value: s[start:i], Offset: start})
			continue
		}

		// MySQL line comment: # ...
		if ch == '#' {
			start := i
			i++
			for i < n && s[i] != '\n' && s[i] != '\r' {
				i++
			}
			tokens = append(tokens, SQLToken{Type: 'c', Value: s[start:i], Offset: start})
			continue
		}

		// Hex/binary string literal X'4142' or B'0101'
		if (ch == 'x' || ch == 'X' || ch == 'b' || ch == 'B') && i+1 < n && s[i+1] == '\'' {
			start := i
			isHex := ch == 'x' || ch == 'X'
			j := i + 2
			valid := true
			for j < n && s[j] != '\'' {
				if isHex && !isASCIIHex(s[j]) {
					valid = false
					break
				}
				if !isHex && s[j] != '0' && s[j] != '1' {
					valid = false
					break
				}
				j++
			}
			if valid && j < n && s[j] == '\'' {
				i = j + 1
				tokens = append(tokens, SQLToken{Type: '1', Value: s[start:i], Offset: start})
				continue
			}
		}

		// String literal: '...' or "..."
		if ch == '\'' || ch == '"' {
			quote := ch
			start := i
			i++
			for i < n {
				if s[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				if s[i] == quote {
					if i+1 < n && s[i+1] == quote {
						i += 2
						continue
					}
					i++
					break
				}
				i++
			}
			tokens = append(tokens, SQLToken{Type: 's', Value: s[start:i], Offset: start})
			continue
		}

		// Backtick `...` or bracket [...] quoted identifier
		if ch == '`' || ch == '[' {
			closeCh := byte('`')
			if ch == '[' {
				closeCh = ']'
			}
			start := i
			i++
			for i < n && s[i] != closeCh {
				i++
			}
			if i < n {
				i++
			}
			tokens = append(tokens, SQLToken{Type: 'n', Value: s[start:i], Offset: start})
			continue
		}

		// SQL Variable: @var, @@version, $1
		if ch == '@' || (ch == '$' && i+1 < n && isASCIIDigit(s[i+1])) {
			start := i
			i++
			if ch == '@' && i < n && s[i] == '@' {
				i++
			}
			for i < n && isSQLIdentPart(s[i]) {
				i++
			}
			tokens = append(tokens, SQLToken{Type: 'v', Value: s[start:i], Offset: start})
			continue
		}

		// Numeric / Hex (0x...) / Binary (0b...) literal
		if isASCIIDigit(ch) || (ch == '.' && i+1 < n && isASCIIDigit(s[i+1])) {
			start := i
			if ch == '0' && i+2 <= n && i+1 < n && (s[i+1] == 'x' || s[i+1] == 'X') {
				i += 2
				for i < n && isASCIIHex(s[i]) {
					i++
				}
				tokens = append(tokens, SQLToken{Type: '1', Value: s[start:i], Offset: start})
				continue
			}
			if ch == '0' && i+1 < n && (s[i+1] == 'b' || s[i+1] == 'B') {
				j := i + 2
				for j < n && (s[j] == '0' || s[j] == '1') {
					j++
				}
				if j > i+2 && (j == n || !isSQLIdentPart(s[j])) {
					i = j
					tokens = append(tokens, SQLToken{Type: '1', Value: s[start:i], Offset: start})
					continue
				}
			}
			for i < n && isASCIIDigit(s[i]) {
				i++
			}
			if i < n && s[i] == '.' {
				i++
				for i < n && isASCIIDigit(s[i]) {
					i++
				}
			}
			if i < n && (s[i] == 'e' || s[i] == 'E') {
				j := i + 1
				if j < n && (s[j] == '+' || s[j] == '-') {
					j++
				}
				if j < n && isASCIIDigit(s[j]) {
					i = j + 1
					for i < n && isASCIIDigit(s[i]) {
						i++
					}
				}
			}
			tokens = append(tokens, SQLToken{Type: '1', Value: s[start:i], Offset: start})
			continue
		}

		// Bare word: keyword, function, or identifier
		if isSQLIdentStart(ch) {
			start := i
			i++
			for i < n && isSQLIdentPart(s[i]) {
				i++
			}
			word := s[start:i]
			upper := asciiUpper(word)
			nextCh := peekNextSQLNonSpaceOrComment(s, i)
			if nextCh == '(' && !nonFunctionKeywords[upper] {
				tokens = append(tokens, SQLToken{Type: 'f', Value: word, Offset: start})
				continue
			}
			if kwType, ok := sqlKeywordTypeMap[upper]; ok {
				tokens = append(tokens, SQLToken{Type: kwType, Value: word, Offset: start})
			} else {
				tokens = append(tokens, SQLToken{Type: 'n', Value: word, Offset: start})
			}
			continue
		}

		// Single-character delimiters
		switch ch {
		case '(', ')', ',', ';':
			tokens = append(tokens, SQLToken{Type: ch, Value: s[i : i+1], Offset: i})
			i++
			continue
		case '.':
			tokens = append(tokens, SQLToken{Type: '.', Value: ".", Offset: i})
			i++
			continue
		}

		// Multi-char logical & comparison operators
		if ch == '&' && i+1 < n && s[i+1] == '&' {
			tokens = append(tokens, SQLToken{Type: '&', Value: "&&", Offset: i})
			i += 2
			continue
		}
		if ch == '|' && i+1 < n && s[i+1] == '|' {
			tokens = append(tokens, SQLToken{Type: '&', Value: "||", Offset: i})
			i += 2
			continue
		}
		if ch == '<' && i+2 < n && s[i+1] == '=' && s[i+2] == '>' {
			tokens = append(tokens, SQLToken{Type: 'o', Value: "<=>", Offset: i})
			i += 3
			continue
		}
		if i+1 < n {
			two := s[i : i+2]
			switch two {
			case "!=", "<>", "<=", ">=", ":=", "<<", ">>":
				tokens = append(tokens, SQLToken{Type: 'o', Value: two, Offset: i})
				i += 2
				continue
			}
		}
		switch ch {
		case '=', '<', '>', '+', '-', '*', '/', '%', '^', '|', '&', '~', '!':
			tokens = append(tokens, SQLToken{Type: 'o', Value: s[i : i+1], Offset: i})
			i++
			continue
		default:
			// Ignore non-SQL punctuation (e.g., '{', '}', ':', '?') without aborting scan.
			i++
		}
	}
	return tokens
}

func peekNextSQLNonSpaceOrComment(s string, idx int) byte {
	n := len(s)
	i := idx
	for i < n {
		c := s[i]
		if c <= ' ' || c == 0x7f {
			i++
			continue
		}
		if c == '/' && i+1 < n && s[i+1] == '*' {
			if i+2 < n && s[i+2] == '!' {
				return 0
			}
			i += 2
			for i < n {
				if s[i] == '*' && i+1 < n && s[i+1] == '/' {
					i += 2
					break
				}
				i++
			}
			continue
		}
		return c
	}
	return 0
}

// foldSQLTokens applies deterministic Libinjection-style token folding in O(k) time,
// collapsing inline comments, qualified names, compound keywords, comma expression lists,
// and tautological/relational comparisons into a canonical <=5-token structural fingerprint.
func foldSQLTokens(raw []SQLToken) ([]SQLToken, string) {
	if len(raw) == 0 {
		return nil, ""
	}

	// Step 1: Strip leading/inline comments ('c'), preserving at most one trailing comment 'c'.
	work := make([]SQLToken, 0, len(raw))
	for idx, tok := range raw {
		if tok.Type == 'c' {
			isTrailing := true
			for rem := idx + 1; rem < len(raw); rem++ {
				if raw[rem].Type != 'c' {
					isTrailing = false
					break
				}
			}
			if isTrailing && len(work) > 0 {
				work = append(work, tok)
				break
			}
			continue
		}
		work = append(work, tok)
	}
	if len(work) == 0 {
		if len(raw) > 0 && raw[0].Type == 'c' {
			return raw[:1], "c"
		}
		return nil, ""
	}

	// Step 2: Fold compound multi-word keywords & qualified dot-identifiers (schema.table).
	step2 := make([]SQLToken, 0, len(work))
	for i := 0; i < len(work); i++ {
		cur := work[i]
		upCur := asciiUpper(cur.Value)
		if i+1 < len(work) {
			nxt := work[i+1]
			upNxt := asciiUpper(nxt.Value)
			// UNION ALL / UNION DISTINCT -> 'U'
			if cur.Type == 'U' && nxt.Type == 'k' && (upNxt == "ALL" || upNxt == "DISTINCT") {
				step2 = append(step2, cur)
				i++
				continue
			}
			// WAITFOR DELAY -> 'f'
			if cur.Type == 'k' && upCur == "WAITFOR" && nxt.Type == 'k' && upNxt == "DELAY" {
				step2 = append(step2, SQLToken{Type: 'f', Value: "WAITFOR DELAY", Offset: cur.Offset})
				i++
				continue
			}
			// ORDER BY / GROUP BY -> 'k'
			if cur.Type == 'k' && (upCur == "ORDER" || upCur == "GROUP") && nxt.Type == 'k' && upNxt == "BY" {
				step2 = append(step2, cur)
				i++
				continue
			}
			// IS NOT -> 'o', NOT IN / NOT LIKE -> 'o'
			if (cur.Type == 'o' && upCur == "IS" && nxt.Type == 'k' && upNxt == "NOT") ||
				(cur.Type == 'k' && upCur == "NOT" && nxt.Type == 'o') {
				step2 = append(step2, SQLToken{Type: 'o', Value: cur.Value + " " + nxt.Value, Offset: cur.Offset})
				i++
				continue
			}
		}
		// schema.table or table.* -> 'n'
		if (cur.Type == 'n' || cur.Type == 'k') && i+2 < len(work) && work[i+1].Type == '.' {
			rhs := work[i+2]
			if rhs.Type == 'n' || rhs.Type == 'k' || (rhs.Type == 'o' && rhs.Value == "*") {
				mergedType := byte('n')
				if upCur == "INFORMATION_SCHEMA" || upCur == "PG_CATALOG" {
					mergedType = 'n'
				}
				step2 = append(step2, SQLToken{Type: mergedType, Value: cur.Value + "." + rhs.Value, Offset: cur.Offset})
				i += 2
				continue
			}
		}
		if cur.Type == '.' {
			continue
		}
		step2 = append(step2, cur)
	}

	// Step 3: Bounded fixed-point structural reductions (4 passes).
	cur := step2
	for pass := 0; pass < 4; pass++ {
		changed := false
		out := make([]SQLToken, 0, len(cur))
		for i := 0; i < len(cur); i++ {
			t := cur[i]

			// Unary +/-/~ before numeric literal
			if t.Type == 'o' && (t.Value == "+" || t.Value == "-" || t.Value == "~" || t.Value == "!") &&
				i+1 < len(cur) && cur[i+1].Type == '1' {
				prevOK := len(out) == 0
				if !prevOK {
					pt := out[len(out)-1].Type
					prevOK = pt == '(' || pt == ',' || pt == '&' || pt == 'o' || pt == 'E' || pt == ';' || pt == 'k'
				}
				if prevOK {
					out = append(out, cur[i+1])
					i++
					changed = true
					continue
				}
			}

			// Fold adjacent bare words: n n -> n
			if t.Type == 'n' && i+1 < len(cur) && cur[i+1].Type == 'n' {
				out = append(out, t)
				i++
				changed = true
				continue
			}

			// Fold comma-separated scalar/column lists: X , Y -> X
			if isSQLScalarOrIdent(t.Type) && i+2 < len(cur) && cur[i+1].Type == ',' && isSQLScalarOrIdent(cur[i+2].Type) {
				out = append(out, t)
				i += 2
				changed = true
				continue
			}

			// Fold parenthesized single scalar: ( 1 ) -> 1, ( s ) -> s, ( n ) -> n (when NOT preceded by 'f')
			if t.Type == '(' && i+2 < len(cur) && isSQLScalarOrIdent(cur[i+1].Type) && cur[i+2].Type == ')' {
				if len(out) == 0 || out[len(out)-1].Type != 'f' {
					out = append(out, cur[i+1])
					i += 2
					changed = true
					continue
				}
			}

			// Libinjection comparison folding after '&', '(', or WHERE:
			// e.g. ' OR 1=1-- => 's', '&', ('1' 'o' '1' -> '1'), 'c' => "s&1c"
			if isSQLScalarOrIdent(t.Type) && i+2 < len(cur) && cur[i+1].Type == 'o' && isSQLScalarOrIdent(cur[i+2].Type) {
				if len(out) > 0 {
					prev := out[len(out)-1]
					if prev.Type == '&' || prev.Type == '(' || (prev.Type == 'k' && asciiUpper(prev.Value) == "WHERE") {
						out = append(out, SQLToken{Type: '1', Value: t.Value + cur[i+1].Value + cur[i+2].Value, Offset: t.Offset})
						i += 2
						changed = true
						continue
					}
				}
			}

			out = append(out, t)
		}
		cur = out
		if !changed {
			break
		}
	}

	limit := len(cur)
	if limit > 5 {
		limit = 5
	}
	var fp [5]byte
	for i := 0; i < limit; i++ {
		fp[i] = cur[i].Type
	}
	return cur[:limit], string(fp[:limit])
}

func isSQLScalarOrIdent(t byte) bool {
	return t == '1' || t == 's' || t == 'n' || t == 'v'
}

// Lookup table + structural classifier of canonical <=5-token Libinjection fingerprints.
var knownSQLiFingerprints = map[string]SQLiAttackFamily{
	// Tautologies & Auth Bypasses
	"s&1c":  SQLiFamilyTautology,
	"s&1":   SQLiFamilyTautology,
	"s&sc":  SQLiFamilyTautology,
	"s&s":   SQLiFamilyTautology,
	"s&vc":  SQLiFamilyTautology,
	"s)&1c": SQLiFamilyTautology,
	"s)&1":  SQLiFamilyTautology,
	"1&1c":  SQLiFamilyTautology,
	"1&1":   SQLiFamilyTautology,
	"so1c":  SQLiFamilyTautology,
	"sosc":  SQLiFamilyTautology,

	// UNION Query Injections
	"1UEok": SQLiFamilyUnion,
	"1UEon": SQLiFamilyUnion,
	"1UEoc": SQLiFamilyUnion,
	"1UE1k": SQLiFamilyUnion,
	"1UE1c": SQLiFamilyUnion,
	"1UE1":  SQLiFamilyUnion,
	"1UEnk": SQLiFamilyUnion,
	"1UEnc": SQLiFamilyUnion,
	"1UEn":  SQLiFamilyUnion,
	"1UEfk": SQLiFamilyUnion,
	"1UEf(": SQLiFamilyUnion,
	"1UEvk": SQLiFamilyUnion,
	"1UEvc": SQLiFamilyUnion,
	"1UEsk": SQLiFamilyUnion,
	"1UEsc": SQLiFamilyUnion,
	"sUEok": SQLiFamilyUnion,
	"sUEoc": SQLiFamilyUnion,
	"sUE1k": SQLiFamilyUnion,
	"sUE1c": SQLiFamilyUnion,
	"sUE1":  SQLiFamilyUnion,
	"sUEnk": SQLiFamilyUnion,
	"sUEnc": SQLiFamilyUnion,
	"sUEn":  SQLiFamilyUnion,
	"sUEfk": SQLiFamilyUnion,
	"sUEf(": SQLiFamilyUnion,
	"sUEvk": SQLiFamilyUnion,
	"sUEvc": SQLiFamilyUnion,
	"sUEsk": SQLiFamilyUnion,
	"sUEsc": SQLiFamilyUnion,
	"s)UEo": SQLiFamilyUnion,
	"s)UE1": SQLiFamilyUnion,
	"s)UEn": SQLiFamilyUnion,
	"1)UEo": SQLiFamilyUnion,
	"1)UE1": SQLiFamilyUnion,
	"UEokn": SQLiFamilyUnion,
	"UE1kn": SQLiFamilyUnion,
	"UE1c":  SQLiFamilyUnion,

	// Stacked Queries
	"s;Kkn": SQLiFamilyStackedQuery,
	"s;Knc": SQLiFamilyStackedQuery,
	"s;Kn":  SQLiFamilyStackedQuery,
	"s;K":   SQLiFamilyStackedQuery,
	"1;Kkn": SQLiFamilyStackedQuery,
	"1;Kn":  SQLiFamilyStackedQuery,
	"1;K":   SQLiFamilyStackedQuery,
	"s;Enk": SQLiFamilyStackedQuery,
	"s;Eok": SQLiFamilyStackedQuery,
	"s;E1c": SQLiFamilyStackedQuery,
	"s;Ef(": SQLiFamilyStackedQuery,
	"s;En":  SQLiFamilyStackedQuery,
	"1;Ef(": SQLiFamilyStackedQuery,
	"1;Eok": SQLiFamilyStackedQuery,
	"1;Enk": SQLiFamilyStackedQuery,
	"1;E1c": SQLiFamilyStackedQuery,

	// Time-Blind & Function-Based Injections
	"s&f(1": SQLiFamilyTimeBlind,
	"s&f(s": SQLiFamilyTimeBlind,
	"s&f(n": SQLiFamilyTimeBlind,
	"s&f()": SQLiFamilyTimeBlind,
	"1&f(1": SQLiFamilyTimeBlind,
	"1&f(s": SQLiFamilyTimeBlind,
	"s;fsc": SQLiFamilyTimeBlind,
	"s;fs":  SQLiFamilyTimeBlind,
	"1;fsc": SQLiFamilyTimeBlind,
	"1;fs":  SQLiFamilyTimeBlind,
	"s&fsc": SQLiFamilyTimeBlind,
	"1&fsc": SQLiFamilyTimeBlind,
	"sof(1": SQLiFamilyTimeBlind,
	"1of(1": SQLiFamilyTimeBlind,
	"f(1)c": SQLiFamilyTimeBlind,

	// Boolean-Blind / Subquery Injections
	"s&(Ef": SQLiFamilyBooleanBlind,
	"s&(E1": SQLiFamilyBooleanBlind,
	"s&(En": SQLiFamilyBooleanBlind,
	"s&(Eo": SQLiFamilyBooleanBlind,
	"1&(Ef": SQLiFamilyBooleanBlind,
	"1&(E1": SQLiFamilyBooleanBlind,
	"1&(En": SQLiFamilyBooleanBlind,
	"so(Ef": SQLiFamilyBooleanBlind,
	"so(E1": SQLiFamilyBooleanBlind,
}

func classifySQLFingerprint(fp string, folded []SQLToken, raw string) SQLiAttackFamily {
	if fam, ok := knownSQLiFingerprints[fp]; ok {
		return fam
	}
	// Prefix/structural rules covering 4/5-token variants of UNION, stacked queries, and subqueries
	if strings.Contains(fp, "UE") {
		idx := strings.Index(fp, "UE")
		if idx+2 < len(fp) {
			after := fp[idx+2]
			if after == '1' || after == 's' || after == 'n' || after == 'o' || after == 'f' || after == 'v' || after == '(' {
				return SQLiFamilyUnion
			}
		}
	}
	if len(fp) >= 3 && (fp[0] == 's' || fp[0] == '1' || fp[0] == ')') {
		if strings.Contains(fp, ";K") || strings.Contains(fp, ";E") {
			return SQLiFamilyStackedQuery
		}
		if strings.Contains(fp, ";f") {
			return SQLiFamilyTimeBlind
		}
	}
	// Quote-comment auth bypass (e.g. admin'-- or admin'# where comment immediately follows closing quote)
	if fp == "sc" && len(folded) == 2 && folded[0].Type == 's' && folded[1].Type == 'c' {
		if strings.Contains(raw, "'--") || strings.Contains(raw, "'#") || strings.Contains(raw, "'/*") ||
			strings.Contains(raw, `"--`) || strings.Contains(raw, `"#`) {
			return SQLiFamilyErrorBased
		}
	}
	return SQLiFamilyNone
}

// AnalyzeSQLiLexical performs multi-encoding normalization followed by up to 3 linear O(n)
// Libinjection quote-context lexical passes (unquoted, single-quoted, double-quoted) with zero regexes.
func AnalyzeSQLiLexical(input string) SQLiLexicalResult {
	if strings.TrimSpace(input) == "" {
		return SQLiLexicalResult{}
	}
	norm := normalizeLexicalInput(input, false)

	type ctxSpec struct {
		name  string
		quote byte
		run   bool
	}
	contexts := []ctxSpec{
		{name: "unquoted", quote: 0, run: true},
		{name: "single_quote", quote: '\'', run: strings.IndexByte(norm, '\'') >= 0},
		{name: "double_quote", quote: '"', run: strings.IndexByte(norm, '"') >= 0},
	}

	for _, c := range contexts {
		if !c.run {
			continue
		}
		rawToks := tokenizeSQLWithQuoteContext(norm, c.quote)
		folded, fp := foldSQLTokens(rawToks)
		if fam := classifySQLFingerprint(fp, folded, norm); fam != SQLiFamilyNone {
			score := 55
			switch fam {
			case SQLiFamilyUnion, SQLiFamilyStackedQuery, SQLiFamilyTimeBlind:
				score = 65
			}
			return SQLiLexicalResult{
				Detected:    true,
				Fingerprint: fp,
				Family:      fam,
				Context:     c.name,
				Score:       score,
				Tokens:      folded,
			}
		}
	}
	return SQLiLexicalResult{}
}

// ============================================================================
// 2. Zero-ReDoS Context-Aware Lexical XSS & Template Injection Engine
// ============================================================================

// XSSLexicalResult reports the outcome of context-aware lexical XSS inspection.
type XSSLexicalResult struct {
	Detected         bool     `json:"detected"`
	Context          string   `json:"context,omitempty"` // "html_tag", "event_handler", "uri_scheme", "js_sink", "template_expr"
	Vector           string   `json:"vector,omitempty"`
	Score            int      `json:"score"`
	NormalizedSample string   `json:"normalized_sample,omitempty"`
	MatchedTokens    []string `json:"matched_tokens,omitempty"`
}

var dangerousHTMLTags = map[string]bool{
	"script": true, "iframe": true, "object": true, "embed": true,
	"applet": true, "base": true, "svg": true, "math": true,
	"meta": true, "link": true, "frame": true, "frameset": true,
}

var uriBearingAttrs = map[string]bool{
	"href": true, "src": true, "action": true, "formaction": true,
	"data": true, "xlink:href": true, "srcdoc": true, "poster": true,
	"background": true, "lowsrc": true, "dynsrc": true,
}

// AnalyzeXSSLexical normalizes multi-encoded URL, HTML named/decimal/hex entity, and JS escape
// sequences in linear O(n) time and runs a context-aware HTML/attribute/event-handler/URI/template
// state machine with zero regular-expression backtracking.
func AnalyzeXSSLexical(input string) XSSLexicalResult {
	if strings.TrimSpace(input) == "" {
		return XSSLexicalResult{}
	}
	norm := normalizeLexicalInput(input, true)
	lower := asciiLower(norm)
	n := len(lower)

	var matched []string
	bestCtx := ""
	bestVec := ""
	bestScore := 0
	recordHit := func(ctxName, vec string, score int) {
		matched = append(matched, vec)
		if score > bestScore {
			bestScore = score
			bestCtx = ctxName
			bestVec = vec
		}
	}

	// Pass 1: Linear HTML tag, attribute, event-handler (on*=), and <svg/onload=...> state machine.
	i := 0
	for i < n {
		if lower[i] == '<' && i+1 < n {
			j := i + 1
			if j < n && lower[j] == '!' {
				// <![CDATA[ or <!--
				i++
				continue
			}
			closingTag := false
			if j < n && lower[j] == '/' {
				closingTag = true
				j++
			}
			for j < n && lower[j] <= ' ' {
				j++
			}
			tagStart := j
			for j < n && (isASCIILowerAlpha(lower[j]) || isASCIIDigit(lower[j]) || lower[j] == '-') {
				j++
			}
			if j > tagStart {
				tagName := lower[tagStart:j]
				if dangerousHTMLTags[tagName] {
					if tagName == "script" || tagName == "iframe" || tagName == "object" || tagName == "embed" || tagName == "applet" || tagName == "base" {
						recordHit("html_tag", "<"+tagName+">", 65)
					} else if !closingTag {
						// <svg>, <math>, <meta>, <link> score high when paired with attributes or inline payload
						recordHit("html_tag", "<"+tagName+">", 50)
					}
				}
				// Scan attributes inside <tag ...> until '>' or EOF
				for j < n && lower[j] != '>' {
					// Skip whitespace and tag-attribute slash separators (e.g. <svg/onload=alert(1)>)
					for j < n && (lower[j] <= ' ' || lower[j] == '/') {
						j++
					}
					if j >= n || lower[j] == '>' {
						break
					}
					attrStart := j
					for j < n && lower[j] != '=' && lower[j] != '>' && lower[j] > ' ' && lower[j] != '/' {
						j++
					}
					attrName := lower[attrStart:j]
					for j < n && lower[j] <= ' ' {
						j++
					}
					var attrVal string
					hasEq := false
					if j < n && lower[j] == '=' {
						hasEq = true
						j++
						for j < n && lower[j] <= ' ' {
							j++
						}
						if j < n && (lower[j] == '\'' || lower[j] == '"' || lower[j] == '`') {
							q := lower[j]
							j++
							valStart := j
							for j < n && lower[j] != q {
								j++
							}
							attrVal = lower[valStart:j]
							if j < n {
								j++
							}
						} else {
							valStart := j
							for j < n && lower[j] > ' ' && lower[j] != '>' {
								j++
							}
							attrVal = lower[valStart:j]
						}
					}
					if hasEq && isEventHandlerAttr(attrName) {
						recordHit("event_handler", attrName+"=", 65)
					}
					if hasEq && (uriBearingAttrs[attrName] || attrName == "style") {
						if scheme := detectDangerousScheme(attrVal); scheme != "" {
							recordHit("uri_scheme", attrName+"="+scheme, 65)
						} else if attrName == "srcdoc" && strings.Contains(attrVal, "<") {
							recordHit("html_tag", "srcdoc_html", 60)
						}
					}
				}
				i = j + 1
				continue
			}
		}
		i++
	}

	// Pass 2: Attribute-breakout & standalone event handlers / URI schemes (e.g. `" autofocus onfocus=alert(1)` or `javascript:alert(1)`).
	scanStandaloneEventHandlersAndSchemes(lower, recordHit)

	// Pass 3: Client/Server Template Injection (`{{...}}`, `${...}`, `<%=...%>`).
	scanTemplateInjection(lower, recordHit)

	if bestScore == 0 {
		return XSSLexicalResult{}
	}
	sample := norm
	if len(sample) > 128 {
		sample = sample[:128]
	}
	return XSSLexicalResult{
		Detected:         true,
		Context:          bestCtx,
		Vector:           bestVec,
		Score:            bestScore,
		NormalizedSample: sample,
		MatchedTokens:    matched,
	}
}

func isEventHandlerAttr(attr string) bool {
	if len(attr) < 4 || attr[0] != 'o' || attr[1] != 'n' {
		return false
	}
	for i := 2; i < len(attr); i++ {
		if !isASCIILowerAlpha(attr[i]) {
			return false
		}
	}
	// Exclude benign English words like "once=" or "only=" if ever used as custom attributes
	switch attr {
	case "once", "only", "one":
		return false
	}
	return true
}

func detectDangerousScheme(val string) string {
	// Strip ASCII whitespace/control characters hidden inside scheme (e.g., "java\t\nscript:")
	var compact [32]byte
	clen := 0
	for i := 0; i < len(val) && clen < len(compact); i++ {
		c := val[i]
		if c <= ' ' || c == 0x7f || c == 0 {
			continue
		}
		compact[clen] = c
		clen++
	}
	s := string(compact[:clen])
	for _, scheme := range []string{"javascript:", "vbscript:", "data:text/html", "data:image/svg+xml"} {
		if strings.HasPrefix(s, scheme) {
			return scheme
		}
	}
	return ""
}

func scanStandaloneEventHandlersAndSchemes(lower string, recordHit func(string, string, int)) {
	// Check standalone dangerous URI schemes at start or after quote/delimiter
	if scheme := detectDangerousScheme(lower); scheme != "" {
		recordHit("uri_scheme", scheme, 65)
	}
	for _, needle := range []string{"javascript:", "vbscript:", "data:text/html"} {
		if strings.Contains(lower, needle) {
			recordHit("uri_scheme", needle, 65)
		}
	}

	// Scan for attribute-context breakout: quote/space/slash + on<event>=
	n := len(lower)
	for i := 0; i+4 < n; i++ {
		if lower[i] == 'o' && lower[i+1] == 'n' && isASCIILowerAlpha(lower[i+2]) {
			if i > 0 {
				prev := lower[i-1]
				if prev != ' ' && prev != '\t' && prev != '\n' && prev != '\r' &&
					prev != '/' && prev != '\'' && prev != '"' && prev != '`' {
					continue
				}
			}
			j := i + 2
			for j < n && isASCIILowerAlpha(lower[j]) {
				j++
			}
			attr := lower[i:j]
			if !isEventHandlerAttr(attr) {
				continue
			}
			for j < n && lower[j] <= ' ' {
				j++
			}
			if j < n && lower[j] == '=' {
				recordHit("event_handler", attr+"=", 60)
				i = j
			}
		}
	}

	// High-signal JS DOM execution sinks when combined with parens/property access
	for _, sink := range []string{
		"document.cookie",
		"document.write(",
		"window.location=",
		"eval(",
		"settimeout(",
		"setinterval(",
		"constructor.constructor(",
	} {
		if strings.Contains(lower, sink) {
			recordHit("js_sink", sink, 55)
		}
	}
}

func scanTemplateInjection(lower string, recordHit func(string, string, int)) {
	// Angular/Jinja/Twig/Go/SSTI `{{ ... }}` with executable operators/calls
	if idx := strings.Index(lower, "{{"); idx >= 0 {
		if end := strings.Index(lower[idx+2:], "}}"); end >= 0 {
			expr := lower[idx+2 : idx+2+end]
			if strings.ContainsAny(expr, "*+()[]") ||
				strings.Contains(expr, "constructor") ||
				strings.Contains(expr, "__") ||
				strings.Contains(expr, "alert") ||
				strings.Contains(expr, "self.") {
				recordHit("template_expr", "{{...}}", 60)
			}
		}
	}
	// JS template literal / EL `${...}` with call or object traversal
	if idx := strings.Index(lower, "${"); idx >= 0 {
		if end := strings.IndexByte(lower[idx+2:], '}'); end >= 0 {
			expr := lower[idx+2 : idx+2+end]
			if strings.ContainsAny(expr, "()[]") || strings.Contains(expr, "runtime") || strings.Contains(expr, "jndi:") {
				recordHit("template_expr", "${...}", 60)
			}
		}
	}
	if strings.Contains(lower, "<%=") && strings.Contains(lower, "%>") {
		recordHit("template_expr", "<%=...%>", 60)
	}
}

// normalizeLexicalInput performs up to 3 bounded linear O(n) passes decoding URL %XX/%uXXXX,
// HTML named/decimal/hex entities (including leading zeros and optional semicolons), and JS \xXX/\uXXXX
// escapes while stripping NUL bytes.
func normalizeLexicalInput(raw string, stripInlineControlInSchemes bool) string {
	cur := raw
	for pass := 0; pass < 3; pass++ {
		next := decodeSinglePassLexical(cur)
		if next == cur {
			break
		}
		cur = next
	}
	if strings.IndexByte(cur, 0) >= 0 {
		cur = strings.ReplaceAll(cur, "\x00", "")
	}
	_ = stripInlineControlInSchemes
	return cur
}

var htmlNamedEntities = map[string]byte{
	"lt":      '<',
	"gt":      '>',
	"quot":    '"',
	"apos":    '\'',
	"amp":     '&',
	"colon":   ':',
	"tab":     '\t',
	"newline": '\n',
	"sol":     '/',
	"lpar":    '(',
	"rpar":    ')',
	"semi":    ';',
	"equals":  '=',
}

func decodeSinglePassLexical(s string) string {
	n := len(s)
	var b strings.Builder
	b.Grow(n)
	i := 0
	for i < n {
		c := s[i]

		// 1. URL %XX or IIS %uXXXX
		if c == '%' {
			if i+5 < n && (s[i+1] == 'u' || s[i+1] == 'U') &&
				isASCIIHex(s[i+2]) && isASCIIHex(s[i+3]) && isASCIIHex(s[i+4]) && isASCIIHex(s[i+5]) {
				cp := (hexVal(s[i+2]) << 12) | (hexVal(s[i+3]) << 8) | (hexVal(s[i+4]) << 4) | hexVal(s[i+5])
				if cp > 0 && utf8.ValidRune(rune(cp)) {
					b.WriteRune(rune(cp))
					i += 6
					continue
				}
			}
			if i+2 < n && isASCIIHex(s[i+1]) && isASCIIHex(s[i+2]) {
				val := byte((hexVal(s[i+1]) << 4) | hexVal(s[i+2]))
				if val != 0 {
					b.WriteByte(val)
				}
				i += 3
				continue
			}
		}

		// 2. HTML numeric (&#60;, &#0000060, &#x3c;) & named (&lt;, &colon;) entities
		if c == '&' && i+2 < n {
			if s[i+1] == '#' {
				j := i + 2
				isHex := false
				if j < n && (s[j] == 'x' || s[j] == 'X') {
					isHex = true
					j++
				}
				startDigits := j
				var cp int64
				for j < n && j-startDigits < 10 {
					if isHex && isASCIIHex(s[j]) {
						if cp < 0x110000 {
							cp = (cp << 4) | int64(hexVal(s[j]))
						}
						j++
					} else if !isHex && isASCIIDigit(s[j]) {
						if cp < 0x110000 {
							cp = cp*10 + int64(s[j]-'0')
						}
						j++
					} else {
						break
					}
				}
				if j > startDigits && cp > 0 && cp <= 0x10ffff && utf8.ValidRune(rune(cp)) {
					if j < n && s[j] == ';' {
						j++
					}
					b.WriteRune(rune(cp))
					i = j
					continue
				}
			} else if isASCIIAlpha(s[i+1]) {
				j := i + 1
				for j < n && j-(i+1) < 12 && isASCIIAlpha(s[j]) {
					j++
				}
				name := asciiLower(s[i+1 : j])
				if repl, ok := htmlNamedEntities[name]; ok && j < n && s[j] == ';' {
					b.WriteByte(repl)
					i = j + 1
					continue
				}
			}
		}

		// 3. JS hex/unicode escapes (\x3c, \u003c) when representing ASCII printable chars
		if c == '\\' && i+3 < n && s[i+1] == 'x' && isASCIIHex(s[i+2]) && isASCIIHex(s[i+3]) {
			val := byte((hexVal(s[i+2]) << 4) | hexVal(s[i+3]))
			if val >= 0x20 && val <= 0x7e {
				b.WriteByte(val)
				i += 4
				continue
			}
		}
		if c == '\\' && i+5 < n && s[i+1] == 'u' &&
			isASCIIHex(s[i+2]) && isASCIIHex(s[i+3]) && isASCIIHex(s[i+4]) && isASCIIHex(s[i+5]) {
			cp := (hexVal(s[i+2]) << 12) | (hexVal(s[i+3]) << 8) | (hexVal(s[i+4]) << 4) | hexVal(s[i+5])
			if cp >= 0x20 && cp <= 0x7e {
				b.WriteByte(byte(cp))
				i += 6
				continue
			}
		}

		b.WriteByte(c)
		i++
	}
	return b.String()
}

// ============================================================================
// 3. Inbound/Outbound Anomaly-Scoring CRS http.Handler Middleware
// ============================================================================

// AnomalyPolicy configures the inbound/outbound OWASP CRS-style anomaly WAF middleware.
type AnomalyPolicy struct {
	InboundAnomalyThreshold  int
	OutboundAnomalyThreshold int
	MaxBodyBytes             int64
	MaxJSONDepth             int
	MaxJSONKeys              int
	MaxJSONStringBytes       int
	RateWindow               time.Duration
	MaxRequestsPerWindow     int
	MaxJABurstPerWindow      int
	InspectOutboundBody      bool
	BlockStatusCode          int
	RateLimitStatusCode      int
	OnVerdict                func(WAFInspectionVerdict)
	ExtractClientIP          func(*http.Request) string
	ExtractJAFingerprint     func(*http.Request) string
	NowFunc                  func() time.Time
}

func (p AnomalyPolicy) withDefaults() AnomalyPolicy {
	if p.InboundAnomalyThreshold <= 0 {
		p.InboundAnomalyThreshold = 50
	}
	if p.OutboundAnomalyThreshold <= 0 {
		p.OutboundAnomalyThreshold = 50
	}
	if p.MaxBodyBytes <= 0 {
		p.MaxBodyBytes = 1 << 20 // 1 MiB
	}
	if p.MaxJSONDepth <= 0 {
		p.MaxJSONDepth = 16
	}
	if p.MaxJSONKeys <= 0 {
		p.MaxJSONKeys = 512
	}
	if p.MaxJSONStringBytes <= 0 {
		p.MaxJSONStringBytes = 64 << 10 // 64 KiB
	}
	if p.RateWindow <= 0 {
		p.RateWindow = 10 * time.Second
	}
	if p.MaxRequestsPerWindow <= 0 {
		p.MaxRequestsPerWindow = 100
	}
	if p.MaxJABurstPerWindow <= 0 {
		p.MaxJABurstPerWindow = 150
	}
	if p.BlockStatusCode <= 0 {
		p.BlockStatusCode = http.StatusForbidden
	}
	if p.RateLimitStatusCode <= 0 {
		p.RateLimitStatusCode = http.StatusTooManyRequests
	}
	if p.NowFunc == nil {
		p.NowFunc = time.Now
	}
	return p
}

// WAFInspectionVerdict is the structured inbound/outbound CRS anomaly audit record.
type WAFInspectionVerdict struct {
	RequestID           string             `json:"request_id"`
	Timestamp           time.Time          `json:"timestamp"`
	ClientIP            string             `json:"client_ip"`
	JAFingerprint       string             `json:"ja_fingerprint,omitempty"`
	Method              string             `json:"method"`
	Path                string             `json:"path"`
	CanonicalPath       string             `json:"canonical_path"`
	Action              Verdict            `json:"action"`
	BlockedPhase        string             `json:"blocked_phase,omitempty"` // "", "inbound", "outbound"
	StatusCode          int                `json:"status_code"`
	InboundScore        int                `json:"inbound_score"`
	OutboundScore       int                `json:"outbound_score"`
	TotalScore          int                `json:"total_score"`
	SQLiResult          *SQLiLexicalResult `json:"sqli_result,omitempty"`
	XSSResult           *XSSLexicalResult  `json:"xss_result,omitempty"`
	PathTraversal       bool               `json:"path_traversal"`
	JSONViolation       string             `json:"json_violation,omitempty"`
	RateBurstExceeded   bool               `json:"rate_burst_exceeded"`
	OutboundLeakReasons []string           `json:"outbound_leak_reasons,omitempty"`
	TriggeredRules      []string           `json:"triggered_rules,omitempty"`
}

type slidingWindowCounter struct {
	timestamps []time.Time
}

func (c *slidingWindowCounter) recordAndCount(now time.Time, window time.Duration) int {
	cutoff := now.Add(-window)
	keepIdx := 0
	for keepIdx < len(c.timestamps) && c.timestamps[keepIdx].Before(cutoff) {
		keepIdx++
	}
	if keepIdx > 0 {
		c.timestamps = append(c.timestamps[:0], c.timestamps[keepIdx:]...)
	}
	c.timestamps = append(c.timestamps, now)
	return len(c.timestamps)
}

// NewAnomalyWAFMiddleware constructs a concurrency-safe inbound/outbound OWASP CRS-style
// anomaly-scoring http.Handler middleware combining zero-ReDoS lexical SQLi/XSS detection,
// path-traversal canonicalization, streaming JSON depth/key limits, sliding-window per-client
// and JA-fingerprint burst scoring, outbound secret/SQL-error leak prevention, and structured
// WAFInspectionVerdict audit callbacks.
func NewAnomalyWAFMiddleware(policy AnomalyPolicy, next http.Handler) http.Handler {
	cfg := policy.withDefaults()
	var (
		rateMu    sync.Mutex
		ipWindows = make(map[string]*slidingWindowCounter)
		jaWindows = make(map[string]*slidingWindowCounter)
		reqSeq    atomic.Uint64
	)

	recordBurst := func(now time.Time, clientIP, jaFP string) (ipCount, jaCount int) {
		rateMu.Lock()
		defer rateMu.Unlock()
		if len(ipWindows) > 8192 {
			clear(ipWindows)
		}
		if len(jaWindows) > 8192 {
			clear(jaWindows)
		}
		ipc := ipWindows[clientIP]
		if ipc == nil {
			ipc = &slidingWindowCounter{}
			ipWindows[clientIP] = ipc
		}
		ipCount = ipc.recordAndCount(now, cfg.RateWindow)
		if jaFP != "" {
			jac := jaWindows[jaFP]
			if jac == nil {
				jac = &slidingWindowCounter{}
				jaWindows[jaFP] = jac
			}
			jaCount = jac.recordAndCount(now, cfg.RateWindow)
		}
		return ipCount, jaCount
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		now := cfg.NowFunc().UTC()
		seq := reqSeq.Add(1)
		reqID := fmt.Sprintf("crs-%d", seq)

		clientIP := extractDefaultClientIP(r)
		if cfg.ExtractClientIP != nil {
			if v := strings.TrimSpace(cfg.ExtractClientIP(r)); v != "" {
				clientIP = v
			}
		}
		jaFP := extractDefaultJAFingerprint(r)
		if cfg.ExtractJAFingerprint != nil {
			if v := strings.TrimSpace(cfg.ExtractJAFingerprint(r)); v != "" {
				jaFP = v
			}
		}

		verdict := WAFInspectionVerdict{
			RequestID:     reqID,
			Timestamp:     now,
			ClientIP:      clientIP,
			JAFingerprint: jaFP,
			Method:        r.Method,
			Path:          r.URL.Path,
			Action:        VerdictAllow,
		}

		addRule := func(ruleID string, score int) {
			verdict.InboundScore += score
			verdict.TriggeredRules = append(verdict.TriggeredRules, ruleID)
		}

		// 1. Sliding-window per-client IP & JA-fingerprint burst scoring
		ipCnt, jaCnt := recordBurst(now, clientIP, jaFP)
		if ipCnt > cfg.MaxRequestsPerWindow {
			verdict.RateBurstExceeded = true
			addRule("CRS-912100-IP-RATE-BURST", cfg.InboundAnomalyThreshold)
		}
		if jaFP != "" && jaCnt > cfg.MaxJABurstPerWindow {
			verdict.RateBurstExceeded = true
			addRule("CRS-912110-JA-FINGERPRINT-BURST", cfg.InboundAnomalyThreshold)
		}

		// 2. Path-traversal canonicalization & sensitive file check (CRS 930xxx)
		canonPath, pathTrav := CanonicalizeAndCheckPathTraversal(r.URL.RequestURI())
		verdict.CanonicalPath = canonPath
		if pathTrav {
			verdict.PathTraversal = true
			addRule("CRS-930100-PATH-TRAVERSAL", 55)
		}

		// 3. Collect inbound string surfaces (raw query params, headers, and bounded request body)
		var surfaces []string
		if r.URL.RawQuery != "" {
			surfaces = append(surfaces, extractQueryValuesLexical(r.URL.RawQuery)...)
		}
		for _, hdrName := range []string{"Referer", "Cookie", "X-Forwarded-Host"} {
			if hv := r.Header.Get(hdrName); hv != "" {
				surfaces = append(surfaces, hv)
			}
		}
		if ua := r.Header.Get("User-Agent"); ua != "" {
			surfaces = append(surfaces, ua)
			fpScore, reasons := ScoreClientFingerprint(ClientFingerprint{
				UserAgent:      ua,
				AcceptLanguage: r.Header.Get("Accept-Language"),
			})
			if fpScore > 0 {
				addRule("CRS-913100-SCANNER-UA:"+strings.Join(reasons, ","), fpScore)
			}
		}

		if r.Body != nil && r.ContentLength != 0 {
			limited, err := io.ReadAll(io.LimitReader(r.Body, cfg.MaxBodyBytes+1))
			_ = r.Body.Close()
			if err != nil {
				addRule("CRS-920100-BODY-READ-ERR", cfg.InboundAnomalyThreshold)
			} else if int64(len(limited)) > cfg.MaxBodyBytes {
				verdict.JSONViolation = "request body exceeds MaxBodyBytes"
				addRule("CRS-920400-BODY-TOO-LARGE", cfg.InboundAnomalyThreshold)
			} else {
				r.Body = io.NopCloser(bytes.NewReader(limited))
				ct := asciiLower(r.Header.Get("Content-Type"))
				if len(limited) > 0 && (strings.Contains(ct, "application/json") || strings.Contains(ct, "+json")) {
					jsonStrings, jsonViol := inspectJSONLimitsAndExtractStrings(limited, cfg.MaxJSONDepth, cfg.MaxJSONKeys, cfg.MaxJSONStringBytes)
					if jsonViol != "" {
						verdict.JSONViolation = jsonViol
						addRule("CRS-920500-JSON-LIMIT", cfg.InboundAnomalyThreshold)
					}
					surfaces = append(surfaces, jsonStrings...)
				} else if len(limited) > 0 {
					surfaces = append(surfaces, string(limited))
				}
			}
		}

		// 4. Zero-ReDoS Lexical SQLi & XSS analysis across all extracted surfaces
		for _, surf := range surfaces {
			if sqli := AnalyzeSQLiLexical(surf); sqli.Detected {
				if verdict.SQLiResult == nil || sqli.Score > verdict.SQLiResult.Score {
					cp := sqli
					verdict.SQLiResult = &cp
				}
				addRule("CRS-942100-SQLI-"+sqli.Fingerprint, sqli.Score)
			}
			if xss := AnalyzeXSSLexical(surf); xss.Detected {
				if verdict.XSSResult == nil || xss.Score > verdict.XSSResult.Score {
					cp := xss
					verdict.XSSResult = &cp
				}
				addRule("CRS-941100-XSS-"+xss.Context, xss.Score)
			}
		}

		verdict.TotalScore = verdict.InboundScore
		if verdict.InboundScore >= cfg.InboundAnomalyThreshold {
			verdict.Action = VerdictBlock
			verdict.BlockedPhase = "inbound"
			status := cfg.BlockStatusCode
			if verdict.RateBurstExceeded && verdict.SQLiResult == nil && verdict.XSSResult == nil && !verdict.PathTraversal && verdict.JSONViolation == "" {
				status = cfg.RateLimitStatusCode
			}
			verdict.StatusCode = status
			if cfg.OnVerdict != nil {
				cfg.OnVerdict(verdict)
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("X-RawGo-WAF-Verdict", string(VerdictBlock))
			w.Header().Set("X-RawGo-WAF-Request-ID", reqID)
			w.WriteHeader(status)
			_, _ = fmt.Fprintf(w, `{"error":"blocked by RawGo CRS WAF","request_id":%q,"phase":"inbound","score":%d}`, reqID, verdict.TotalScore)
			return
		}

		if next == nil {
			verdict.StatusCode = http.StatusOK
			if cfg.OnVerdict != nil {
				cfg.OnVerdict(verdict)
			}
			w.WriteHeader(http.StatusOK)
			return
		}

		if !cfg.InspectOutboundBody {
			rec := &statusTrackingWriter{ResponseWriter: w, status: http.StatusOK}
			w.Header().Set("X-RawGo-WAF-Verdict", string(VerdictAllow))
			w.Header().Set("X-RawGo-WAF-Request-ID", reqID)
			next.ServeHTTP(rec, r)
			verdict.StatusCode = rec.status
			if cfg.OnVerdict != nil {
				cfg.OnVerdict(verdict)
			}
			return
		}

		// 5. Outbound CRS 950xxx/951xxx Data-Leakage Inspection
		capW := newBoundedCaptureWriter(int(min(cfg.MaxBodyBytes, 256<<10)))
		next.ServeHTTP(capW, r)

		outScore, leaks := analyzeOutboundLeakage(capW.status, capW.buf.String())
		verdict.OutboundScore = outScore
		verdict.OutboundLeakReasons = leaks
		verdict.TotalScore = verdict.InboundScore + verdict.OutboundScore
		for _, lk := range leaks {
			verdict.TriggeredRules = append(verdict.TriggeredRules, "CRS-951100-OUTBOUND-"+lk)
		}

		if verdict.OutboundScore >= cfg.OutboundAnomalyThreshold {
			verdict.Action = VerdictBlock
			verdict.BlockedPhase = "outbound"
			verdict.StatusCode = cfg.BlockStatusCode
			if cfg.OnVerdict != nil {
				cfg.OnVerdict(verdict)
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("X-RawGo-WAF-Verdict", string(VerdictBlock))
			w.Header().Set("X-RawGo-WAF-Request-ID", reqID)
			w.WriteHeader(cfg.BlockStatusCode)
			_, _ = fmt.Fprintf(w, `{"error":"response suppressed by RawGo CRS WAF outbound filter","request_id":%q,"phase":"outbound"}`, reqID)
			return
		}

		verdict.StatusCode = capW.status
		if cfg.OnVerdict != nil {
			cfg.OnVerdict(verdict)
		}
		for k, vals := range capW.hdr {
			for _, v := range vals {
				w.Header().Add(k, v)
			}
		}
		w.Header().Set("X-RawGo-WAF-Verdict", string(VerdictAllow))
		w.Header().Set("X-RawGo-WAF-Request-ID", reqID)
		w.WriteHeader(capW.status)
		_, _ = w.Write(capW.rawBody)
	})
}

// CanonicalizeAndCheckPathTraversal decodes multi-encoded path segments in O(n) time,
// resolves "." / ".." segments, and flags root-escape traversal, null-byte injection,
// backslash traversal, or sensitive system/vcs path probes.
func CanonicalizeAndCheckPathTraversal(rawURI string) (string, bool) {
	pathOnly := rawURI
	if qIdx := strings.IndexByte(pathOnly, '?'); qIdx >= 0 {
		pathOnly = pathOnly[:qIdx]
	}
	// Check raw null byte %00 before normalization strips it
	lowerRaw := asciiLower(rawURI)
	if strings.Contains(lowerRaw, "%00") || strings.IndexByte(rawURI, 0) >= 0 {
		return "/", true
	}

	decoded := pathOnly
	for pass := 0; pass < 3; pass++ {
		next := decodeURLPercentOnly(decoded)
		if next == decoded {
			break
		}
		decoded = next
	}
	if strings.IndexByte(decoded, 0) >= 0 {
		return "/", true
	}
	hasBackslashTrav := strings.Contains(decoded, `..\`) || strings.Contains(decoded, `\..`)
	normSlash := strings.ReplaceAll(decoded, `\`, "/")

	parts := strings.Split(normSlash, "/")
	stack := make([]string, 0, len(parts))
	escapedRoot := false
	sawDotDot := false
	for _, seg := range parts {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			sawDotDot = true
			if len(stack) == 0 {
				escapedRoot = true
			} else {
				stack = stack[:len(stack)-1]
			}
			continue
		}
		stack = append(stack, seg)
	}
	canon := "/" + strings.Join(stack, "/")
	lowerCanon := asciiLower(canon)

	sensitive := strings.HasPrefix(lowerCanon, "/etc/passwd") ||
		strings.HasPrefix(lowerCanon, "/etc/shadow") ||
		strings.HasPrefix(lowerCanon, "/proc/self/") ||
		strings.HasPrefix(lowerCanon, "/.git/") ||
		lowerCanon == "/.env"

	// Also inspect query string for multi-encoded ../ or /etc/passwd LFI payloads
	queryTrav := false
	if qIdx := strings.IndexByte(rawURI, '?'); qIdx >= 0 {
		qNorm := normalizeLexicalInput(rawURI[qIdx+1:], false)
		qLow := asciiLower(qNorm)
		if strings.Contains(qLow, "../") || strings.Contains(qLow, `..\`) ||
			strings.Contains(qLow, "/etc/passwd") || strings.Contains(qLow, "/etc/shadow") ||
			strings.Contains(qLow, "/proc/self/environ") {
			queryTrav = true
		}
	}

	return canon, escapedRoot || sawDotDot || hasBackslashTrav || sensitive || queryTrav
}

func decodeURLPercentOnly(s string) string {
	n := len(s)
	var b strings.Builder
	b.Grow(n)
	for i := 0; i < n; i++ {
		if s[i] == '%' && i+2 < n && isASCIIHex(s[i+1]) && isASCIIHex(s[i+2]) {
			val := byte((hexVal(s[i+1]) << 4) | hexVal(s[i+2]))
			b.WriteByte(val)
			i += 2
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func extractQueryValuesLexical(rawQuery string) []string {
	var out []string
	rem := rawQuery
	for rem != "" {
		var pair string
		if idx := strings.IndexByte(rem, '&'); idx >= 0 {
			pair = rem[:idx]
			rem = rem[idx+1:]
		} else {
			pair = rem
			rem = ""
		}
		if pair == "" {
			continue
		}
		plusFixed := strings.ReplaceAll(pair, "+", " ")
		if k, v, ok := strings.Cut(plusFixed, "="); ok {
			if k != "" {
				out = append(out, k)
			}
			if v != "" {
				out = append(out, v)
			}
		} else {
			out = append(out, plusFixed)
		}
	}
	return out
}

func inspectJSONLimitsAndExtractStrings(raw []byte, maxDepth, maxKeys, maxStrBytes int) ([]string, string) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	type containerKind uint8
	const (
		contObj containerKind = 1
		contArr containerKind = 2
	)
	type frame struct {
		kind        containerKind
		expectKey   bool
		afterColon  bool
	}
	var stack []frame
	totalKeys := 0
	var extracted []string

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return extracted, "malformed JSON payload"
		}
		switch v := tok.(type) {
		case json.Delim:
			switch v {
			case '{':
				if len(stack) > 0 && stack[len(stack)-1].kind == contObj && !stack[len(stack)-1].expectKey {
					stack[len(stack)-1].expectKey = true
				}
				stack = append(stack, frame{kind: contObj, expectKey: true})
				if len(stack) > maxDepth {
					return extracted, fmt.Sprintf("JSON nesting depth %d exceeds MaxJSONDepth %d", len(stack), maxDepth)
				}
			case '[':
				if len(stack) > 0 && stack[len(stack)-1].kind == contObj && !stack[len(stack)-1].expectKey {
					stack[len(stack)-1].expectKey = true
				}
				stack = append(stack, frame{kind: contArr})
				if len(stack) > maxDepth {
					return extracted, fmt.Sprintf("JSON nesting depth %d exceeds MaxJSONDepth %d", len(stack), maxDepth)
				}
			case '}', ']':
				if len(stack) > 0 {
					stack = stack[:len(stack)-1]
				}
			}
		case string:
			if len(v) > maxStrBytes {
				return extracted, fmt.Sprintf("JSON string length %d exceeds MaxJSONStringBytes %d", len(v), maxStrBytes)
			}
			if len(stack) > 0 && stack[len(stack)-1].kind == contObj {
				top := &stack[len(stack)-1]
				if top.expectKey {
					totalKeys++
					if totalKeys > maxKeys {
						return extracted, fmt.Sprintf("JSON key count %d exceeds MaxJSONKeys %d", totalKeys, maxKeys)
					}
					top.expectKey = false
				} else {
					top.expectKey = true
				}
			}
			extracted = append(extracted, v)
		default:
			if len(stack) > 0 && stack[len(stack)-1].kind == contObj {
				stack[len(stack)-1].expectKey = true
			}
		}
	}
	return extracted, ""
}

func analyzeOutboundLeakage(status int, body string) (int, []string) {
	if body == "" {
		return 0, nil
	}
	lower := asciiLower(body)
	score := 0
	var reasons []string

	sqlLeakSignatures := []struct {
		sig  string
		name string
	}{
		{"you have an error in your sql syntax", "MYSQL_SYNTAX_ERROR"},
		{"postgresql error:", "POSTGRES_ERROR"},
		{"pg_query(): query failed", "POSTGRES_QUERY_ERROR"},
		{"sqlite3::sqlexception", "SQLITE_EXCEPTION"},
		{"ora-00933", "ORACLE_SQL_ERROR"},
		{"unclosed quotation mark after the character string", "MSSQL_SYNTAX_ERROR"},
	}
	for _, s := range sqlLeakSignatures {
		if strings.Contains(lower, s.sig) {
			score += 60
			reasons = append(reasons, s.name)
		}
	}
	if strings.Contains(body, "-----BEGIN PRIVATE KEY-----") ||
		strings.Contains(body, "-----BEGIN EC PRIVATE KEY-----") ||
		strings.Contains(body, "-----BEGIN RSA PRIVATE KEY-----") {
		score += 80
		reasons = append(reasons, "PEM_PRIVATE_KEY_LEAK")
	}
	if status >= 500 && strings.Contains(lower, "goroutine ") && strings.Contains(lower, "panic:") {
		score += 50
		reasons = append(reasons, "UNHANDLED_STACK_TRACE")
	}
	return score, reasons
}

func extractDefaultClientIP(r *http.Request) string {
	if r == nil {
		return "127.0.0.1"
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil && host != "" {
		return host
	}
	if r.RemoteAddr != "" {
		return r.RemoteAddr
	}
	return "127.0.0.1"
}

func extractDefaultJAFingerprint(r *http.Request) string {
	if r == nil {
		return ""
	}
	for _, h := range []string{"X-JA4-Fingerprint", "X-JA3-Fingerprint"} {
		if v := strings.TrimSpace(r.Header.Get(h)); v != "" {
			return v
		}
	}
	if r.TLS != nil {
		return strconv.FormatUint(uint64(r.TLS.Version), 16) + ":" + strconv.FormatUint(uint64(r.TLS.CipherSuite), 16)
	}
	return ""
}

type statusTrackingWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusTrackingWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

type boundedCaptureWriter struct {
	hdr      http.Header
	status   int
	wroteHdr bool
	maxScan  int
	buf      strings.Builder
	rawBody  []byte
}

func newBoundedCaptureWriter(maxScan int) *boundedCaptureWriter {
	return &boundedCaptureWriter{
		hdr:     make(http.Header),
		status:  http.StatusOK,
		maxScan: maxScan,
	}
}

func (w *boundedCaptureWriter) Header() http.Header { return w.hdr }

func (w *boundedCaptureWriter) WriteHeader(code int) {
	if !w.wroteHdr {
		w.status = code
		w.wroteHdr = true
	}
}

func (w *boundedCaptureWriter) Write(p []byte) (int, error) {
	if !w.wroteHdr {
		w.wroteHdr = true
	}
	w.rawBody = append(w.rawBody, p...)
	if rem := w.maxScan - w.buf.Len(); rem > 0 {
		if len(p) <= rem {
			w.buf.Write(p)
		} else {
			w.buf.Write(p[:rem])
		}
	}
	return len(p), nil
}

// ============================================================================
// Pure-ASCII O(1) Character Helpers (Zero Regexp / Zero Locale Overhead)
// ============================================================================

func isASCIIDigit(c byte) bool      { return c >= '0' && c <= '9' }
func isASCIILowerAlpha(c byte) bool { return c >= 'a' && c <= 'z' }
func isASCIIAlpha(c byte) bool      { return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') }

func isASCIIHex(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func hexVal(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c - 'a' + 10)
	case c >= 'A' && c <= 'F':
		return int(c - 'A' + 10)
	default:
		return 0
	}
}

func isSQLIdentStart(c byte) bool {
	return isASCIIAlpha(c) || c == '_'
}

func isSQLIdentPart(c byte) bool {
	return isASCIIAlpha(c) || isASCIIDigit(c) || c == '_' || c == '$'
}

func asciiUpper(s string) string {
	needs := false
	for i := 0; i < len(s); i++ {
		if s[i] >= 'a' && s[i] <= 'z' {
			needs = true
			break
		}
	}
	if !needs {
		return s
	}
	b := make([]byte, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' {
			c -= 'a' - 'A'
		}
		b[i] = c
	}
	return string(b)
}

func asciiLower(s string) string {
	needs := false
	for i := 0; i < len(s); i++ {
		if s[i] >= 'A' && s[i] <= 'Z' {
			needs = true
			break
		}
	}
	if !needs {
		return s
	}
	b := make([]byte, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		b[i] = c
	}
	return string(b)
}
