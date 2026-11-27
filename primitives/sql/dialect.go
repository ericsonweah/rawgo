package rawsql

import (
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

// PlaceholderStyle identifies how positional query parameters are rendered in SQL.
type PlaceholderStyle uint8

const (
	PlaceholderQuestion PlaceholderStyle = iota + 1 // ? (MySQL, MariaDB)
	PlaceholderDollar                               // $1, $2, ... (PostgreSQL)
)

// DialectCapabilities advertises genuine backend capabilities instead of pretending
// every SQL engine behaves identically.
type DialectCapabilities struct {
	SupportsReturning        bool
	SupportsSavepoints       bool
	SupportsTransactionalDDL bool
	SupportsOnConflictTarget bool // PostgreSQL / SQLite ON CONFLICT (cols) DO UPDATE
	SupportsOnDuplicateKey   bool // MySQL / MariaDB ON DUPLICATE KEY UPDATE
	UsesRowAliasInUpsert     bool // MySQL 8.0.20+/8.4 AS excluded vs MariaDB VALUES(col)
	SupportsSkipLocked       bool
	SupportsAutoIncrement    bool // Auto-increment / identity integer primary key generation
	LiveServerVerified       bool
}

// Dialect defines SQL identifier quoting, placeholder rendering, capability flags,
// isolation-level support, and statement splitting rules for a specific database engine.
type Dialect interface {
	Name() string
	PlaceholderStyle() PlaceholderStyle
	Placeholder(ordinal int) string
	QuoteIdent(ident string) (string, error)
	Capabilities() DialectCapabilities
	SupportsIsolation(level sql.IsolationLevel, readOnly bool) error
}

type mysqlDialect struct{}
type mariadbDialect struct{}
type postgresDialect struct{}
type sqliteDialect struct{}

var (
	// MySQL targets Oracle MySQL 8.4 LTS (live-server verified in RawGo's support matrix).
	MySQL Dialect = mysqlDialect{}

	// MariaDB targets MariaDB 12.3 (live-server verified as a distinct engine/dialect in RawGo's support matrix).
	MariaDB Dialect = mariadbDialect{}

	// Postgres targets PostgreSQL 16+/18+ (graduated production wire driver & live-server verified).
	Postgres Dialect = postgresDialect{}

	// SQLite targets SQLite 3.35+ and pure-Go database/sql SQLite drivers (such as rawgo-sqlite)
	// with ? placeholders, "identifier" quoting, AUTOINCREMENT / RETURNING / Savepoint / ON CONFLICT support,
	// and LIMIT ? OFFSET ? compilation.
	SQLite Dialect = sqliteDialect{}
)

// ParseDialect resolves a dialect name ("mysql", "mariadb", "postgres"/"postgresql", "sqlite"/"sqlite3"/"rawgo-sqlite").
func ParseDialect(name string) (Dialect, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "mysql", "rawgo-mysql":
		return MySQL, nil
	case "mariadb", "rawgo-mariadb":
		return MariaDB, nil
	case "postgres", "postgresql", "pg", "rawgo-pg", "rawgo-postgres":
		return Postgres, nil
	case "sqlite", "sqlite3", "rawgo-sqlite":
		return SQLite, nil
	default:
		return nil, &Error{
			Kind:     KindConfig,
			Message:  fmt.Sprintf("unsupported SQL dialect %q (supported: mysql, mariadb, postgres, sqlite)", name),
			Sentinel: ErrUnsupportedFeature,
		}
	}
}

func (mysqlDialect) Name() string                       { return "mysql" }
func (mysqlDialect) PlaceholderStyle() PlaceholderStyle { return PlaceholderQuestion }
func (mysqlDialect) Placeholder(_ int) string           { return "?" }
func (mysqlDialect) QuoteIdent(ident string) (string, error) {
	return quoteCompoundIdent(ident, '`')
}
func (mysqlDialect) Capabilities() DialectCapabilities {
	return DialectCapabilities{
		SupportsReturning:        false, // Oracle MySQL 8.4 does not support INSERT/UPDATE/DELETE ... RETURNING
		SupportsSavepoints:       true,
		SupportsTransactionalDDL: false, // MySQL DDL causes an implicit commit
		SupportsOnConflictTarget: false,
		SupportsOnDuplicateKey:   true,
		UsesRowAliasInUpsert:     true, // MySQL 8.4 prefers VALUES(...) AS _rawgo_new ON DUPLICATE KEY UPDATE col = _rawgo_new.col
		SupportsSkipLocked:       true,
		SupportsAutoIncrement:    true,
		LiveServerVerified:       true,
	}
}
func (mysqlDialect) SupportsIsolation(level sql.IsolationLevel, _ bool) error {
	return checkStandardSQLIsolation("mysql", level)
}

func (mariadbDialect) Name() string                       { return "mariadb" }
func (mariadbDialect) PlaceholderStyle() PlaceholderStyle { return PlaceholderQuestion }
func (mariadbDialect) Placeholder(_ int) string           { return "?" }
func (mariadbDialect) QuoteIdent(ident string) (string, error) {
	return quoteCompoundIdent(ident, '`')
}
func (mariadbDialect) Capabilities() DialectCapabilities {
	return DialectCapabilities{
		SupportsReturning:        true, // MariaDB 10.5+/12.3 natively supports INSERT/DELETE/REPLACE ... RETURNING
		SupportsSavepoints:       true,
		SupportsTransactionalDDL: false, // MariaDB DDL causes an implicit commit
		SupportsOnConflictTarget: false,
		SupportsOnDuplicateKey:   true,
		UsesRowAliasInUpsert:     false, // MariaDB uses VALUES(col) in ON DUPLICATE KEY UPDATE
		SupportsSkipLocked:       true,
		SupportsAutoIncrement:    true,
		LiveServerVerified:       true,
	}
}
func (mariadbDialect) SupportsIsolation(level sql.IsolationLevel, _ bool) error {
	return checkStandardSQLIsolation("mariadb", level)
}

func (postgresDialect) Name() string                       { return "postgres" }
func (postgresDialect) PlaceholderStyle() PlaceholderStyle { return PlaceholderDollar }
func (postgresDialect) Placeholder(ordinal int) string     { return "$" + strconv.Itoa(ordinal) }
func (postgresDialect) QuoteIdent(ident string) (string, error) {
	return quoteCompoundIdent(ident, '"')
}
func (postgresDialect) Capabilities() DialectCapabilities {
	return DialectCapabilities{
		SupportsReturning:        true,
		SupportsSavepoints:       true,
		SupportsTransactionalDDL: true,
		SupportsOnConflictTarget: true,
		SupportsOnDuplicateKey:   false,
		UsesRowAliasInUpsert:     false,
		SupportsSkipLocked:       true,
		SupportsAutoIncrement:    true,
		LiveServerVerified:       true,
	}
}
func (postgresDialect) SupportsIsolation(level sql.IsolationLevel, _ bool) error {
	return checkStandardSQLIsolation("postgres", level)
}

func (sqliteDialect) Name() string                       { return "sqlite" }
func (sqliteDialect) PlaceholderStyle() PlaceholderStyle { return PlaceholderQuestion }
func (sqliteDialect) Placeholder(_ int) string           { return "?" }
func (sqliteDialect) QuoteIdent(ident string) (string, error) {
	return quoteCompoundIdent(ident, '"')
}
func (sqliteDialect) Capabilities() DialectCapabilities {
	return DialectCapabilities{
		SupportsReturning:        true, // SQLite 3.35+ supports INSERT/UPDATE/DELETE ... RETURNING
		SupportsSavepoints:       true,
		SupportsTransactionalDDL: true,
		SupportsOnConflictTarget: true, // ON CONFLICT (cols) DO UPDATE SET col = EXCLUDED.col / DO NOTHING
		SupportsOnDuplicateKey:   false,
		UsesRowAliasInUpsert:     false,
		SupportsSkipLocked:       false, // SQLite uses single-writer database locking rather than row-level SKIP LOCKED
		SupportsAutoIncrement:    true,  // INTEGER PRIMARY KEY AUTOINCREMENT
		LiveServerVerified:       false, // Consumed via caller-supplied *sql.DB (OpenDB / FromSQL)
	}
}
func (sqliteDialect) SupportsIsolation(level sql.IsolationLevel, _ bool) error {
	return checkStandardSQLIsolation("sqlite", level)
}

// AutoIncrementColumnType returns the canonical auto-increment integer primary key column
// definition fragment for dialect d (for example `INTEGER PRIMARY KEY AUTOINCREMENT` on SQLite).
func AutoIncrementColumnType(d Dialect) string {
	if d == nil {
		d = MySQL
	}
	switch d.Name() {
	case "sqlite":
		return "INTEGER PRIMARY KEY AUTOINCREMENT"
	case "postgres":
		return "BIGINT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY"
	default:
		return "BIGINT AUTO_INCREMENT PRIMARY KEY"
	}
}

func checkStandardSQLIsolation(dialect string, level sql.IsolationLevel) error {
	switch level {
	case sql.LevelDefault, sql.LevelReadUncommitted, sql.LevelReadCommitted, sql.LevelRepeatableRead, sql.LevelSerializable:
		return nil
	default:
		return &Error{
			Kind:     KindUnsupported,
			Dialect:  dialect,
			Message:  fmt.Sprintf("isolation level %s is not supported by %s", level.String(), dialect),
			Sentinel: ErrUnsupportedIsolation,
		}
	}
}

// ValidateSimpleIdent validates a single unqualified SQL identifier (such as a savepoint,
// column, or table name without dots) rejecting empty strings, NUL bytes, control chars,
// whitespace, semicolons, and comment sequences.
func ValidateSimpleIdent(ident string) error {
	if ident == "" || len(ident) > 128 {
		return fmt.Errorf("%w: %q", ErrInvalidIdentifier, ident)
	}
	for i, r := range ident {
		if r == 0 || unicode.IsControl(r) {
			return fmt.Errorf("%w: control character in %q", ErrInvalidIdentifier, ident)
		}
		if i == 0 {
			if !unicode.IsLetter(r) && r != '_' {
				return fmt.Errorf("%w: %q must start with a letter or underscore", ErrInvalidIdentifier, ident)
			}
			continue
		}
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '$' {
			return fmt.Errorf("%w: illegal character %q in %q", ErrInvalidIdentifier, r, ident)
		}
	}
	return nil
}

// quoteCompoundIdent quotes a validated identifier (`users`, `public.users`, `u.*`, or
// `users AS u` / `u.email AS user_email` when allowAlias is handled separately).
func quoteCompoundIdent(ident string, quoteChar byte) (string, error) {
	trimmed := strings.TrimSpace(ident)
	if trimmed == "" {
		return "", fmt.Errorf("%w: empty identifier", ErrInvalidIdentifier)
	}
	if trimmed == "*" {
		return "*", nil
	}
	parts := strings.Split(trimmed, ".")
	if len(parts) > 3 {
		return "", fmt.Errorf("%w: too many dot segments in %q", ErrInvalidIdentifier, ident)
	}
	var out strings.Builder
	qStr := string(quoteChar)
	escapedQ := qStr + qStr
	for idx, part := range parts {
		if idx > 0 {
			out.WriteByte('.')
		}
		if part == "*" && idx == len(parts)-1 {
			out.WriteByte('*')
			continue
		}
		if err := ValidateSimpleIdent(part); err != nil {
			return "", err
		}
		out.WriteByte(quoteChar)
		out.WriteString(strings.ReplaceAll(part, qStr, escapedQ))
		out.WriteByte(quoteChar)
	}
	return out.String(), nil
}

// Rebind rewrites canonical `?` parameter placeholders in query into d's native placeholder
// syntax (for example `$1, $2` on Postgres, or `?, ?` on MySQL/MariaDB) while strictly
// preserving `?`, `$1`, `??` (escaped literal `?`), single-quoted strings, double-quoted
// identifiers, backtick-quoted identifiers, PostgreSQL `$$...$$` / `$tag$...$tag$` dollar
// quotes, `--` and `#` line comments, and `/* ... */` block comments!
func Rebind(d Dialect, query string) (string, int) {
	if strings.IndexByte(query, '?') < 0 {
		return query, 0
	}
	if d == nil {
		d = MySQL
	}
	isQuestionPlaceholder := d.PlaceholderStyle() == PlaceholderQuestion
	if isQuestionPlaceholder && !strings.Contains(query, "??") && !strings.ContainsAny(query, "'\"`-#/*") {
		return query, strings.Count(query, "?")
	}
	isMySQLFamily := d.Name() == "mysql" || d.Name() == "mariadb"
	isBackslashEscape := isMySQLFamily
	isPostgres := d.PlaceholderStyle() == PlaceholderDollar

	var out strings.Builder
	out.Grow(len(query) + 16)
	paramCount := 0
	n := len(query)
	i := 0

	for i < n {
		ch := query[i]

		// 1. Single-quoted string literal '...'
		if ch == '\'' {
			start := i
			i++
			for i < n {
				if isBackslashEscape && query[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				if query[i] == '\'' {
					if i+1 < n && query[i+1] == '\'' {
						i += 2
						continue
					}
					i++
					break
				}
				i++
			}
			out.WriteString(query[start:i])
			continue
		}

		// 2. Double-quoted identifier "..."
		if ch == '"' {
			start := i
			i++
			for i < n {
				if query[i] == '"' {
					if i+1 < n && query[i+1] == '"' {
						i += 2
						continue
					}
					i++
					break
				}
				i++
			}
			out.WriteString(query[start:i])
			continue
		}

		// 3. Backtick-quoted identifier `...`
		if ch == '`' {
			start := i
			i++
			for i < n {
				if query[i] == '`' {
					if i+1 < n && query[i+1] == '`' {
						i += 2
						continue
					}
					i++
					break
				}
				i++
			}
			out.WriteString(query[start:i])
			continue
		}

		// 4. -- single-line comment
		if ch == '-' && i+1 < n && query[i+1] == '-' {
			start := i
			i += 2
			for i < n && query[i] != '\n' {
				i++
			}
			out.WriteString(query[start:i])
			continue
		}

		// 5. # single-line comment (MySQL/MariaDB)
		if isMySQLFamily && ch == '#' {
			start := i
			i++
			for i < n && query[i] != '\n' {
				i++
			}
			out.WriteString(query[start:i])
			continue
		}

		// 6. /* ... */ block comment (supports nested PG block comments)
		if ch == '/' && i+1 < n && query[i+1] == '*' {
			start := i
			i += 2
			depth := 1
			for i < n && depth > 0 {
				if isPostgres && query[i] == '/' && i+1 < n && query[i+1] == '*' {
					depth++
					i += 2
					continue
				}
				if query[i] == '*' && i+1 < n && query[i+1] == '/' {
					depth--
					i += 2
					continue
				}
				i++
			}
			out.WriteString(query[start:i])
			continue
		}

		// 7. PostgreSQL dollar-quoted string $tag$...$tag$ or $$...$$
		if isPostgres && ch == '$' {
			if tagLen := matchDollarTag(query[i:]); tagLen > 0 {
				tag := query[i : i+tagLen]
				out.WriteString(tag)
				i += tagLen
				endRel := strings.Index(query[i:], tag)
				if endRel < 0 {
					out.WriteString(query[i:])
					return out.String(), paramCount
				}
				out.WriteString(query[i : i+endRel+tagLen])
				i += endRel + tagLen
				continue
			}
		}

		// 8. Question-mark placeholder `?` (with `??` escape -> literal `?`)
		if ch == '?' {
			if i+1 < n && query[i+1] == '?' {
				out.WriteByte('?')
				i += 2
				continue
			}
			paramCount++
			out.WriteString(d.Placeholder(paramCount))
			i++
			continue
		}

		out.WriteByte(ch)
		i++
	}
	return out.String(), paramCount
}

func matchDollarTag(s string) int {
	if len(s) < 2 || s[0] != '$' {
		return 0
	}
	if s[1] == '$' {
		return 2
	}
	// Dollar tag cannot start with a digit ($1 is a positional parameter, NOT a dollar quote!)
	if (s[1] < 'a' || s[1] > 'z') && (s[1] < 'A' || s[1] > 'Z') && s[1] != '_' {
		return 0
	}
	for i := 2; i < len(s); i++ {
		c := s[i]
		if c == '$' {
			return i + 1
		}
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '_' {
			return 0
		}
	}
	return 0
}

// SplitStatements splits a multi-statement SQL migration script into executable statements
// using dialect-specific lexical rules:
//   - Ignores semicolons inside single-quoted literals, double-quoted identifiers,
//     backtick-quoted identifiers, -- / # line comments, /* ... */ block comments
//     (while preserving MySQL /*!80400 ... */ conditional execution comments!),
//     PostgreSQL $$...$$ / $tag$...$tag$ dollar-quoted bodies, and compound
//     BEGIN ... END / CASE ... END blocks.
//   - Honors MySQL/MariaDB client `DELIMITER <delim>` directives inside migration scripts.
func SplitStatements(d Dialect, script string) ([]string, error) {
	if d == nil {
		d = MySQL
	}
	isMySQLFamily := d.Name() == "mysql" || d.Name() == "mariadb"
	isBackslashEscape := isMySQLFamily
	isPostgres := d.PlaceholderStyle() == PlaceholderDollar

	var statements []string
	var cur strings.Builder
	delim := ";"
	n := len(script)
	i := 0
	beginDepth := 0
	atLineStart := true

	flush := func() {
		stmt := strings.TrimSpace(cur.String())
		cur.Reset()
		if hasExecutableSQL(stmt, isMySQLFamily) {
			statements = append(statements, stmt)
		}
	}

	for i < n {
		// Check MySQL/MariaDB DELIMITER directive at line start
		if isMySQLFamily && atLineStart {
			lineEnd := i
			for lineEnd < n && script[lineEnd] != '\n' {
				lineEnd++
			}
			trimmedLine := strings.TrimSpace(script[i:lineEnd])
			if len(trimmedLine) >= 10 && strings.EqualFold(trimmedLine[:9], "DELIMITER") && (trimmedLine[9] == ' ' || trimmedLine[9] == '\t') {
				newDelim := strings.TrimSpace(trimmedLine[9:])
				if newDelim == "" {
					return nil, &Error{Kind: KindMigration, Message: "empty DELIMITER directive in migration script"}
				}
				delim = newDelim
				i = lineEnd
				if i < n && script[i] == '\n' {
					i++
				}
				atLineStart = true
				continue
			}
		}

		// Custom delimiter match (or `;` when beginDepth == 0)
		if delim != ";" {
			if strings.HasPrefix(script[i:], delim) {
				flush()
				i += len(delim)
				beginDepth = 0
				continue
			}
		} else if script[i] == ';' && beginDepth == 0 {
			flush()
			i++
			continue
		}

		ch := script[i]
		if ch == '\n' {
			atLineStart = true
			cur.WriteByte(ch)
			i++
			continue
		}
		if ch != ' ' && ch != '\t' && ch != '\r' {
			atLineStart = false
		}

		// Single-quoted literal
		if ch == '\'' {
			start := i
			i++
			closed := false
			for i < n {
				if isBackslashEscape && script[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				if script[i] == '\'' {
					if i+1 < n && script[i+1] == '\'' {
						i += 2
						continue
					}
					i++
					closed = true
					break
				}
				i++
			}
			if !closed {
				return nil, &Error{Kind: KindMigration, Message: "unterminated single-quoted string literal in migration script"}
			}
			cur.WriteString(script[start:i])
			continue
		}

		// Double-quoted identifier
		if ch == '"' {
			start := i
			i++
			closed := false
			for i < n {
				if script[i] == '"' {
					if i+1 < n && script[i+1] == '"' {
						i += 2
						continue
					}
					i++
					closed = true
					break
				}
				i++
			}
			if !closed {
				return nil, &Error{Kind: KindMigration, Message: "unterminated double-quoted identifier in migration script"}
			}
			cur.WriteString(script[start:i])
			continue
		}

		// Backtick-quoted identifier
		if ch == '`' {
			start := i
			i++
			closed := false
			for i < n {
				if script[i] == '`' {
					if i+1 < n && script[i+1] == '`' {
						i += 2
						continue
					}
					i++
					closed = true
					break
				}
				i++
			}
			if !closed {
				return nil, &Error{Kind: KindMigration, Message: "unterminated backtick identifier in migration script"}
			}
			cur.WriteString(script[start:i])
			continue
		}

		// -- line comment
		if ch == '-' && i+1 < n && script[i+1] == '-' {
			start := i
			i += 2
			for i < n && script[i] != '\n' {
				i++
			}
			cur.WriteString(script[start:i])
			continue
		}

		// # line comment (MySQL/MariaDB)
		if isMySQLFamily && ch == '#' {
			start := i
			i++
			for i < n && script[i] != '\n' {
				i++
			}
			cur.WriteString(script[start:i])
			continue
		}

		// /* ... */ block comment
		if ch == '/' && i+1 < n && script[i+1] == '*' {
			start := i
			i += 2
			depth := 1
			for i < n && depth > 0 {
				if isPostgres && script[i] == '/' && i+1 < n && script[i+1] == '*' {
					depth++
					i += 2
					continue
				}
				if script[i] == '*' && i+1 < n && script[i+1] == '/' {
					depth--
					i += 2
					continue
				}
				i++
			}
			if depth > 0 {
				return nil, &Error{Kind: KindMigration, Message: "unterminated /* ... */ block comment in migration script"}
			}
			cur.WriteString(script[start:i])
			continue
		}

		// PostgreSQL dollar-quoted body
		if isPostgres && ch == '$' {
			if tagLen := matchDollarTag(script[i:]); tagLen > 0 {
				tag := script[i : i+tagLen]
				cur.WriteString(tag)
				i += tagLen
				endRel := strings.Index(script[i:], tag)
				if endRel < 0 {
					return nil, &Error{Kind: KindMigration, Message: fmt.Sprintf("unterminated dollar-quoted string %s in migration script", tag)}
				}
				cur.WriteString(script[i : i+endRel+tagLen])
				i += endRel + tagLen
				continue
			}
		}

		// Track BEGIN ... END compound routine blocks when default `;` delimiter is used
		// (carefully distinguishing transaction `BEGIN;` / `BEGIN WORK;` / `BEGIN TRANSACTION;` from procedural `BEGIN <stmt>... END`).
		if isIdentStart(ch) {
			wordStart := i
			for i < n && isIdentContinue(script[i]) {
				i++
			}
			word := script[wordStart:i]
			cur.WriteString(word)
			if delim == ";" && !isPostgres {
				upper := strings.ToUpper(word)
				if upper == "BEGIN" && !isTransactionBeginKeyword(script[i:]) {
					beginDepth++
				} else if upper == "END" && beginDepth > 0 && !isEndCaseOrIfKeyword(script[i:]) {
					beginDepth--
				}
			}
			continue
		}

		cur.WriteByte(ch)
		i++
	}

	flush()
	return statements, nil
}

func isIdentStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_'
}

func isIdentContinue(b byte) bool {
	return isIdentStart(b) || (b >= '0' && b <= '9')
}

func isTransactionBeginKeyword(rest string) bool {
	k := 0
	for k < len(rest) && (rest[k] == ' ' || rest[k] == '\t' || rest[k] == '\r' || rest[k] == '\n') {
		k++
	}
	if k >= len(rest) || rest[k] == ';' {
		return true
	}
	rem := strings.ToUpper(rest[k:])
	return strings.HasPrefix(rem, "WORK") || strings.HasPrefix(rem, "TRANSACTION") || strings.HasPrefix(rem, "READ ") ||
		strings.HasPrefix(rem, "DEFERRED") || strings.HasPrefix(rem, "IMMEDIATE") || strings.HasPrefix(rem, "EXCLUSIVE")
}

func isEndCaseOrIfKeyword(rest string) bool {
	k := 0
	for k < len(rest) && (rest[k] == ' ' || rest[k] == '\t') {
		k++
	}
	rem := strings.ToUpper(rest[k:])
	return strings.HasPrefix(rem, "IF") || strings.HasPrefix(rem, "LOOP") || strings.HasPrefix(rem, "WHILE") || strings.HasPrefix(rem, "REPEAT") || strings.HasPrefix(rem, "CASE")
}

func hasExecutableSQL(stmt string, isMySQLFamily bool) bool {
	n := len(stmt)
	i := 0
	for i < n {
		ch := stmt[i]
		if ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' {
			i++
			continue
		}
		if ch == '-' && i+1 < n && stmt[i+1] == '-' {
			i += 2
			for i < n && stmt[i] != '\n' {
				i++
			}
			continue
		}
		if isMySQLFamily && ch == '#' {
			i++
			for i < n && stmt[i] != '\n' {
				i++
			}
			continue
		}
		if ch == '/' && i+1 < n && stmt[i+1] == '*' {
			// MySQL conditional execution comments /*! ... */ ARE executable SQL!
			if isMySQLFamily && i+2 < n && stmt[i+2] == '!' {
				return true
			}
			i += 2
			for i < n {
				if stmt[i] == '*' && i+1 < n && stmt[i+1] == '/' {
					i += 2
					break
				}
				i++
			}
			continue
		}
		return true
	}
	return false
}
