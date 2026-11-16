package sqlite

import (
	"fmt"
	"strconv"
	"strings"
)

type parser struct {
	input     string
	tokens    []token
	pos       int
	nextParam int
}

// ParseSQL parses one or more semicolon-delimited SQL statements.
func ParseSQL(sql string) ([]Statement, error) {
	toks, err := tokenizeSQL(sql)
	if err != nil {
		return nil, err
	}
	p := &parser{
		input:  sql,
		tokens: toks,
	}
	var stmts []Statement
	for !p.atEOF() {
		for p.matchKind(tokSemicolon) {
		}
		if p.atEOF() {
			break
		}
		// Reset positional parameter counter per top-level statement.
		p.nextParam = 0
		stmt, err := p.parseStatement()
		if err != nil {
			return nil, err
		}
		stmts = append(stmts, stmt)
		if !p.atEOF() && !p.matchKind(tokSemicolon) {
			tok := p.peek()
			return nil, fmt.Errorf("%w: unexpected token %q at position %d", ErrSyntax, tok.text, tok.pos)
		}
	}
	return stmts, nil
}

func (p *parser) peek() token {
	if p.pos >= len(p.tokens) {
		return token{kind: tokEOF, pos: len(p.input), end: len(p.input)}
	}
	return p.tokens[p.pos]
}

func (p *parser) prev() token {
	if p.pos == 0 {
		return p.tokens[0]
	}
	return p.tokens[p.pos-1]
}

func (p *parser) next() token {
	t := p.peek()
	if p.pos < len(p.tokens) {
		p.pos++
	}
	return t
}

func (p *parser) atEOF() bool {
	return p.peek().kind == tokEOF
}

func (p *parser) matchKind(k tokenKind) bool {
	if p.peek().kind == k {
		p.pos++
		return true
	}
	return false
}

func (p *parser) expectKind(k tokenKind, desc string) (token, error) {
	t := p.peek()
	if t.kind != k {
		return token{}, fmt.Errorf("%w: expected %s, got %q at %d", ErrSyntax, desc, t.text, t.pos)
	}
	p.pos++
	return t, nil
}

func (p *parser) isKeyword(kw string) bool {
	t := p.peek()
	return t.kind == tokIdent && t.upper == kw
}

func (p *parser) matchKeyword(kw string) bool {
	if p.isKeyword(kw) {
		p.pos++
		return true
	}
	return false
}

func (p *parser) expectKeyword(kw string) error {
	if !p.matchKeyword(kw) {
		t := p.peek()
		return fmt.Errorf("%w: expected %s, got %q at %d", ErrSyntax, kw, t.text, t.pos)
	}
	return nil
}

func (p *parser) expectIdent() (string, error) {
	t := p.peek()
	if t.kind == tokIdent || t.kind == tokQuotedIdent {
		p.pos++
		return t.text, nil
	}
	return "", fmt.Errorf("%w: expected identifier, got %q at %d", ErrSyntax, t.text, t.pos)
}

var reservedClauseKeywords = map[string]bool{
	"SELECT": true, "FROM": true, "WHERE": true, "JOIN": true, "INNER": true,
	"LEFT": true, "RIGHT": true, "FULL": true, "OUTER": true, "CROSS": true,
	"NATURAL": true, "ON": true, "USING": true, "GROUP": true, "HAVING": true,
	"ORDER": true, "LIMIT": true, "OFFSET": true, "UNION": true, "EXCEPT": true,
	"INTERSECT": true, "SET": true, "VALUES": true, "INTO": true, "RETURNING": true,
	"CONFLICT": true, "DO": true, "NOTHING": true, "UPDATE": true, "DELETE": true,
	"INSERT": true, "CREATE": true, "DROP": true, "ALTER": true, "WITH": true,
	"WINDOW": true, "AS": true, "AND": true, "INDEXED": true,
	"OR": true, "NOT": true, "NULL": true, "IS": true, "IN": true, "BETWEEN": true,
	"LIKE": true, "MATCH": true, "CASE": true, "WHEN": true, "THEN": true,
	"ELSE": true, "END": true, "BEGIN": true, "ASOF": true, "OPTION": true,
	"PIVOT": true, "UNPIVOT": true, "QUALIFY": true, "LATERAL": true,
}

func (p *parser) parseOptionalAlias() string {
	if p.matchKeyword("AS") {
		name, err := p.expectIdent()
		if err == nil {
			return name
		}
		return ""
	}
	t := p.peek()
	if t.kind == tokQuotedIdent {
		p.pos++
		return t.text
	}
	if t.kind == tokIdent && !reservedClauseKeywords[t.upper] {
		p.pos++
		return t.text
	}
	return ""
}

func (p *parser) parseStatement() (Statement, error) {
	t := p.peek()
	if t.kind != tokIdent {
		return nil, fmt.Errorf("%w: expected statement keyword, got %q at %d", ErrSyntax, t.text, t.pos)
	}
	switch t.upper {
	case "CREATE":
		return p.parseCreate()
	case "ALTER":
		return p.parseAlterTable()
	case "DROP":
		return p.parseDrop()
	case "INSERT", "REPLACE":
		return p.parseInsert()
	case "SELECT", "VALUES":
		return p.parseSelect()
	case "WITH":
		return p.parseWithStatement()
	case "UPDATE":
		return p.parseUpdate()
	case "DELETE":
		return p.parseDelete()
	case "BEGIN":
		return p.parseBegin()
	case "COMMIT", "END":
		p.next()
		p.matchKeyword("TRANSACTION")
		return &CommitStmt{}, nil
	case "ROLLBACK":
		return p.parseRollback()
	case "SAVEPOINT":
		p.next()
		name, err := p.expectIdent()
		if err != nil {
			return nil, err
		}
		return &SavepointStmt{Name: name}, nil
	case "RELEASE":
		p.next()
		p.matchKeyword("SAVEPOINT")
		name, err := p.expectIdent()
		if err != nil {
			return nil, err
		}
		return &ReleaseStmt{Name: name}, nil
	case "PRAGMA":
		return p.parsePragma()
	case "ATTACH":
		return p.parseAttach()
	case "DETACH":
		return p.parseDetach()
	case "ANALYZE":
		return p.parseAnalyze()
	case "VACUUM":
		return p.parseVacuum()
	case "MERGE":
		return p.parseMerge()
	case "EXPLAIN":
		return p.parseExplain()
	default:
		return nil, fmt.Errorf("%w: unsupported statement %q at %d", ErrSyntax, t.text, t.pos)
	}
}

func (p *parser) parseAnalyze() (*AnalyzeStmt, error) {
	p.next() // ANALYZE
	if p.atEOF() || p.peek().kind == tokSemicolon {
		return &AnalyzeStmt{}, nil
	}
	sch, name, err := p.parseQualifiedName()
	if err != nil {
		return nil, err
	}
	return &AnalyzeStmt{Schema: sch, Target: name}, nil
}

func (p *parser) parseVacuum() (*VacuumStmt, error) {
	p.next() // VACUUM
	st := &VacuumStmt{}
	if p.atEOF() || p.peek().kind == tokSemicolon {
		return st, nil
	}
	if !p.matchKeyword("INTO") {
		sch, err := p.expectIdent()
		if err != nil {
			return nil, err
		}
		st.Schema = sch
		if p.atEOF() || p.peek().kind == tokSemicolon {
			return st, nil
		}
		if err := p.expectKeyword("INTO"); err != nil {
			return nil, err
		}
	}
	expr, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	st.IntoExpr = expr
	return st, nil
}

func (p *parser) parseExplain() (*ExplainStmt, error) {
	p.next() // EXPLAIN
	queryPlan := false
	if p.matchKeyword("QUERY") {
		if err := p.expectKeyword("PLAN"); err != nil {
			return nil, err
		}
		queryPlan = true
	}
	if p.atEOF() || p.peek().kind == tokSemicolon {
		return nil, fmt.Errorf("%w: expected SQL statement after EXPLAIN", ErrSyntax)
	}
	inner, err := p.parseStatement()
	if err != nil {
		return nil, err
	}
	if _, nested := inner.(*ExplainStmt); nested {
		return nil, fmt.Errorf("%w: nested EXPLAIN is not supported", ErrSyntax)
	}
	return &ExplainStmt{
		QueryPlan: queryPlan,
		Stmt:      inner,
	}, nil
}

func (p *parser) parseQualifiedName() (schema string, name string, err error) {
	first, err := p.expectIdent()
	if err != nil {
		return "", "", err
	}
	if p.matchKind(tokDot) {
		second, err := p.expectIdent()
		if err != nil {
			return "", "", err
		}
		return first, second, nil
	}
	return "", first, nil
}

func (p *parser) parseAttach() (*AttachStmt, error) {
	p.next() // ATTACH
	p.matchKeyword("DATABASE")
	expr, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	if err := p.expectKeyword("AS"); err != nil {
		return nil, err
	}
	schemaName, err := p.expectIdent()
	if err != nil {
		return nil, err
	}
	return &AttachStmt{Expr: expr, SchemaName: schemaName}, nil
}

func (p *parser) parseDetach() (*DetachStmt, error) {
	p.next() // DETACH
	p.matchKeyword("DATABASE")
	schemaName, err := p.expectIdent()
	if err != nil {
		return nil, err
	}
	return &DetachStmt{SchemaName: schemaName}, nil
}

func (p *parser) parseCreate() (Statement, error) {
	startPos := p.peek().pos
	p.next() // CREATE

	if p.matchKeyword("VIRTUAL") {
		if err := p.expectKeyword("TABLE"); err != nil {
			return nil, err
		}
		return p.parseCreateVirtualTable()
	}

	temp := p.matchKeyword("TEMP") || p.matchKeyword("TEMPORARY")

	if p.matchKeyword("TABLE") {
		return p.parseCreateTable(startPos, temp)
	}
	unique := p.matchKeyword("UNIQUE")
	if p.matchKeyword("INDEX") {
		if temp {
			return nil, fmt.Errorf("%w: TEMPORARY is not allowed on CREATE INDEX", ErrSyntax)
		}
		return p.parseCreateIndex(startPos, unique)
	}
	if !unique && (p.isKeyword("INCREMENTAL") || p.isKeyword("MATERIALIZED")) {
		return p.parseCreateIncrementalView()
	}
	if !unique && p.matchKeyword("VIEW") {
		return p.parseCreateView(temp)
	}
	if !unique && p.matchKeyword("TRIGGER") {
		return p.parseCreateTrigger(temp)
	}
	t := p.peek()
	return nil, fmt.Errorf("%w: expected TABLE, INDEX, VIEW, TRIGGER, or VIRTUAL TABLE after CREATE, got %q", ErrSyntax, t.text)
}

func (p *parser) parseCreateTable(startPos int, temp bool) (*CreateTableStmt, error) {
	stmt := &CreateTableStmt{Temp: temp}
	if p.matchKeyword("IF") {
		if err := p.expectKeyword("NOT"); err != nil {
			return nil, err
		}
		if err := p.expectKeyword("EXISTS"); err != nil {
			return nil, err
		}
		stmt.IfNotExists = true
	}

	schema, name, err := p.parseQualifiedName()
	if err != nil {
		return nil, err
	}
	if temp {
		if schema != "" && !strings.EqualFold(schema, "temp") {
			return nil, fmt.Errorf("%w: temporary table name must be unqualified", ErrSyntax)
		}
		schema = "temp"
	}
	stmt.Schema = schema
	stmt.Name = name

	if _, err := p.expectKind(tokLParen, "("); err != nil {
		return nil, err
	}

	for !p.atEOF() && p.peek().kind != tokRParen {
		if p.isTableConstraintStart() {
			tc, err := p.parseTableConstraint()
			if err != nil {
				return nil, err
			}
			stmt.Constraints = append(stmt.Constraints, tc)
		} else {
			col, err := p.parseColumnDef()
			if err != nil {
				return nil, err
			}
			stmt.Columns = append(stmt.Columns, col)
		}
		if !p.matchKind(tokComma) {
			break
		}
	}

	rp, err := p.expectKind(tokRParen, ")")
	if err != nil {
		return nil, err
	}
	endPos := rp.end
	for {
		if p.matchKeyword("WITHOUT") {
			if err := p.expectKeyword("ROWID"); err != nil {
				return nil, err
			}
			stmt.WithoutRowID = true
			endPos = p.prev().end
		} else if p.matchKeyword("STRICT") {
			stmt.Strict = true
			endPos = p.prev().end
		} else {
			break
		}
		if !p.matchKind(tokComma) {
			break
		}
	}

	if temp || stmt.Schema != "" {
		stmt.RawSQL = formatCreateTableSQL(stmt)
	} else {
		stmt.RawSQL = normalizeSchemaSQL(p.input[startPos:endPos], stmt.IfNotExists)
	}
	return stmt, nil
}

func (p *parser) parseCreateView(temp bool) (*CreateViewStmt, error) {
	stmt := &CreateViewStmt{Temp: temp}
	if p.matchKeyword("IF") {
		if err := p.expectKeyword("NOT"); err != nil {
			return nil, err
		}
		if err := p.expectKeyword("EXISTS"); err != nil {
			return nil, err
		}
		stmt.IfNotExists = true
	}
	schema, name, err := p.parseQualifiedName()
	if err != nil {
		return nil, err
	}
	if temp {
		if schema != "" && !strings.EqualFold(schema, "temp") {
			return nil, fmt.Errorf("%w: temporary view name must be unqualified", ErrSyntax)
		}
		schema = "temp"
	}
	stmt.Schema = schema
	stmt.Name = name

	if p.matchKind(tokLParen) {
		for !p.atEOF() && p.peek().kind != tokRParen {
			col, err := p.expectIdent()
			if err != nil {
				return nil, err
			}
			stmt.Columns = append(stmt.Columns, col)
			if !p.matchKind(tokComma) {
				break
			}
		}
		if _, err := p.expectKind(tokRParen, ")"); err != nil {
			return nil, err
		}
	}

	if err := p.expectKeyword("AS"); err != nil {
		return nil, err
	}
	selStart := p.peek().pos
	sel, err := p.parseSelect()
	if err != nil {
		return nil, err
	}
	selEnd := p.prev().end
	stmt.Select = sel

	var hdr strings.Builder
	hdr.WriteString("CREATE VIEW ")
	hdr.WriteString(formatSQLIdent(stmt.Name))
	if len(stmt.Columns) > 0 {
		hdr.WriteString(" (")
		for i, c := range stmt.Columns {
			if i > 0 {
				hdr.WriteString(", ")
			}
			hdr.WriteString(formatSQLIdent(c))
		}
		hdr.WriteByte(')')
	}
	hdr.WriteString(" AS ")
	hdr.WriteString(strings.TrimSpace(p.input[selStart:selEnd]))
	stmt.RawSQL = hdr.String()
	return stmt, nil
}

func (p *parser) parseCreateTrigger(temp bool) (*CreateTriggerStmt, error) {
	savedNextParam := p.nextParam
	defer func() { p.nextParam = savedNextParam }()

	stmt := &CreateTriggerStmt{Temp: temp}
	if p.matchKeyword("IF") {
		if err := p.expectKeyword("NOT"); err != nil {
			return nil, err
		}
		if err := p.expectKeyword("EXISTS"); err != nil {
			return nil, err
		}
		stmt.IfNotExists = true
	}

	schema, name, err := p.parseQualifiedName()
	if err != nil {
		return nil, err
	}
	if temp {
		if schema != "" && !strings.EqualFold(schema, "temp") {
			return nil, fmt.Errorf("%w: temporary trigger name must be unqualified", ErrSyntax)
		}
		schema = "temp"
	}
	stmt.Schema = schema
	stmt.Name = name

	switch {
	case p.matchKeyword("BEFORE"):
		stmt.Timing = TriggerBefore
	case p.matchKeyword("AFTER"):
		stmt.Timing = TriggerAfter
	case p.matchKeyword("INSTEAD"):
		if err := p.expectKeyword("OF"); err != nil {
			return nil, err
		}
		stmt.Timing = TriggerInsteadOf
	default:
		stmt.Timing = TriggerAfter
	}

	switch {
	case p.matchKeyword("INSERT"):
		stmt.Event = TriggerInsert
	case p.matchKeyword("DELETE"):
		stmt.Event = TriggerDelete
	case p.matchKeyword("UPDATE"):
		stmt.Event = TriggerUpdate
		if p.matchKeyword("OF") {
			for {
				col, err := p.expectIdent()
				if err != nil {
					return nil, err
				}
				stmt.UpdateCols = append(stmt.UpdateCols, col)
				if !p.matchKind(tokComma) {
					break
				}
			}
		}
	default:
		return nil, fmt.Errorf("%w: expected INSERT, UPDATE, or DELETE in CREATE TRIGGER, got %q", ErrSyntax, p.peek().text)
	}

	if err := p.expectKeyword("ON"); err != nil {
		return nil, err
	}
	tblSchema, tblName, err := p.parseQualifiedName()
	if err != nil {
		return nil, err
	}
	if tblSchema != "" {
		if stmt.Schema == "" {
			stmt.Schema = tblSchema
		} else if !stmt.Temp && !strings.EqualFold(stmt.Schema, tblSchema) {
			return nil, fmt.Errorf("%w: trigger %s cannot reference table in another schema %s", ErrSyntax, stmt.Name, tblSchema)
		}
	}
	stmt.Table = tblName

	if p.matchKeyword("FOR") {
		if err := p.expectKeyword("EACH"); err != nil {
			return nil, err
		}
		if err := p.expectKeyword("ROW"); err != nil {
			return nil, err
		}
		stmt.ForEachRow = true
	}

	tailStart := p.peek().pos
	if p.matchKeyword("WHEN") {
		wExpr, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		stmt.When = wExpr
	}

	if err := p.expectKeyword("BEGIN"); err != nil {
		return nil, err
	}
	for !p.atEOF() && !p.isKeyword("END") {
		for p.matchKind(tokSemicolon) {
		}
		if p.isKeyword("END") || p.atEOF() {
			break
		}
		bodyTok := p.peek()
		if bodyTok.kind != tokIdent {
			return nil, fmt.Errorf("%w: unexpected token %q in trigger body", ErrSyntax, bodyTok.text)
		}
		var bodyStmt Statement
		switch bodyTok.upper {
		case "INSERT", "REPLACE":
			bodyStmt, err = p.parseInsert()
		case "UPDATE":
			bodyStmt, err = p.parseUpdate()
		case "DELETE":
			bodyStmt, err = p.parseDelete()
		case "SELECT", "WITH", "VALUES":
			bodyStmt, err = p.parseSelect()
		default:
			return nil, fmt.Errorf("%w: statement %q is not allowed inside trigger body", ErrSyntax, bodyTok.text)
		}
		if err != nil {
			return nil, err
		}
		stmt.Body = append(stmt.Body, bodyStmt)
		if !p.matchKind(tokSemicolon) {
			return nil, fmt.Errorf("%w: expected ';' after trigger statement, got %q", ErrSyntax, p.peek().text)
		}
	}
	if len(stmt.Body) == 0 {
		return nil, fmt.Errorf("%w: trigger body requires at least one statement", ErrSyntax)
	}
	if err := p.expectKeyword("END"); err != nil {
		return nil, err
	}
	endPos := p.prev().end

	var hdr strings.Builder
	hdr.WriteString("CREATE TRIGGER ")
	hdr.WriteString(formatSQLIdent(stmt.Name))
	switch stmt.Timing {
	case TriggerBefore:
		hdr.WriteString(" BEFORE ")
	case TriggerAfter:
		hdr.WriteString(" AFTER ")
	case TriggerInsteadOf:
		hdr.WriteString(" INSTEAD OF ")
	}
	switch stmt.Event {
	case TriggerInsert:
		hdr.WriteString("INSERT")
	case TriggerDelete:
		hdr.WriteString("DELETE")
	case TriggerUpdate:
		hdr.WriteString("UPDATE")
		if len(stmt.UpdateCols) > 0 {
			hdr.WriteString(" OF ")
			for i, uc := range stmt.UpdateCols {
				if i > 0 {
					hdr.WriteString(", ")
				}
				hdr.WriteString(formatSQLIdent(uc))
			}
		}
	}
	hdr.WriteString(" ON ")
	hdr.WriteString(formatSQLIdent(stmt.Table))
	if stmt.ForEachRow {
		hdr.WriteString(" FOR EACH ROW")
	}
	hdr.WriteByte(' ')
	hdr.WriteString(strings.TrimSpace(p.input[tailStart:endPos]))
	stmt.RawSQL = hdr.String()
	return stmt, nil
}

func (p *parser) parseCreateVirtualTable() (*CreateVirtualTableStmt, error) {
	stmt := &CreateVirtualTableStmt{Tokenizer: "unicode61"}
	if p.matchKeyword("IF") {
		if err := p.expectKeyword("NOT"); err != nil {
			return nil, err
		}
		if err := p.expectKeyword("EXISTS"); err != nil {
			return nil, err
		}
		stmt.IfNotExists = true
	}

	schema, name, err := p.parseQualifiedName()
	if err != nil {
		return nil, err
	}
	stmt.Schema = schema
	stmt.Name = name

	if err := p.expectKeyword("USING"); err != nil {
		return nil, err
	}
	modName, err := p.expectIdent()
	if err != nil {
		return nil, err
	}
	stmt.Module = modName

	if _, err := p.expectKind(tokLParen, "("); err != nil {
		return nil, err
	}
	for !p.atEOF() && p.peek().kind != tokRParen {
		// Detect option key = value (e.g. tokenize = 'porter', prefix = '2 3')
		if (p.peek().kind == tokIdent || p.peek().kind == tokQuotedIdent) &&
			p.pos+1 < len(p.tokens) && p.tokens[p.pos+1].kind == tokEq {
			optKey := p.next().text
			p.next() // '='
			var valParts []string
			for !p.atEOF() && p.peek().kind != tokComma && p.peek().kind != tokRParen {
				tok := p.next()
				valParts = append(valParts, tok.text)
			}
			optVal := strings.TrimSpace(strings.Join(valParts, " "))
			if strings.EqualFold(optKey, "tokenize") {
				lowVal := strings.ToLower(optVal)
				switch {
				case strings.Contains(lowVal, "porter"):
					stmt.Tokenizer = "porter"
				case strings.Contains(lowVal, "ascii"):
					stmt.Tokenizer = "ascii"
				case strings.Contains(lowVal, "unicode61") || lowVal == "":
					stmt.Tokenizer = "unicode61"
				default:
					return nil, fmt.Errorf("%w: unsupported FTS tokenizer %q", ErrSyntax, optVal)
				}
			}
		} else {
			isAux := false
			if isSupportedRTreeModule(stmt.Module) && p.matchKind(tokPlus) {
				isAux = true
			}
			colName, err := p.expectIdent()
			if err != nil {
				return nil, err
			}
			unindexed := false
			for !p.atEOF() && p.peek().kind != tokComma && p.peek().kind != tokRParen {
				if p.matchKeyword("UNINDEXED") {
					unindexed = true
					continue
				}
				p.next()
			}
			stmt.Columns = append(stmt.Columns, VirtualColumnDef{
				Name:      colName,
				Unindexed: unindexed,
				IsAux:     isAux,
			})
		}
		if !p.matchKind(tokComma) {
			break
		}
	}
	if _, err := p.expectKind(tokRParen, ")"); err != nil {
		return nil, err
	}
	if len(stmt.Columns) == 0 {
		return nil, fmt.Errorf("%w: virtual table %s requires at least one column", ErrSyntax, stmt.Name)
	}

	// Build /usr/bin/sqlite3-compatible schema SQL using rawgo_fts(...) or rawgo_rtree(...)
	var args []string
	for _, c := range stmt.Columns {
		entry := formatSQLIdent(c.Name)
		if c.IsAux {
			entry = "+" + entry
		}
		if c.Unindexed {
			entry += " UNINDEXED"
		}
		args = append(args, entry)
	}
	if isSupportedRTreeModule(stmt.Module) {
		stmt.RawSQL = fmt.Sprintf("CREATE VIRTUAL TABLE %s USING rawgo_rtree(%s)", formatSQLIdent(stmt.Name), strings.Join(args, ", "))
	} else {
		if stmt.Tokenizer != "" && stmt.Tokenizer != "unicode61" {
			args = append(args, fmt.Sprintf("tokenize = '%s'", stmt.Tokenizer))
		}
		stmt.RawSQL = fmt.Sprintf("CREATE VIRTUAL TABLE %s USING rawgo_fts(%s)", formatSQLIdent(stmt.Name), strings.Join(args, ", "))
	}
	return stmt, nil
}

func normalizeSchemaSQL(raw string, stripIfNotExists bool) string {
	s := strings.TrimSpace(raw)
	if !stripIfNotExists {
		return s
	}
	// SQLite strips IF NOT EXISTS when storing CREATE TABLE / CREATE INDEX in sqlite_schema.
	toks, err := tokenizeSQL(s)
	if err != nil {
		return s
	}
	for i := 0; i+2 < len(toks); i++ {
		if toks[i].kind == tokIdent && toks[i].upper == "IF" &&
			toks[i+1].kind == tokIdent && toks[i+1].upper == "NOT" &&
			toks[i+2].kind == tokIdent && toks[i+2].upper == "EXISTS" {
			left := strings.TrimRight(s[:toks[i].pos], " \t")
			right := strings.TrimLeft(s[toks[i+2].end:], " \t")
			return left + " " + right
		}
	}
	return s
}

func (p *parser) isTableConstraintStart() bool {
	t := p.peek()
	if t.kind != tokIdent {
		return false
	}
	switch t.upper {
	case "CONSTRAINT", "PRIMARY", "UNIQUE", "FOREIGN", "CHECK":
		return true
	default:
		return false
	}
}

func (p *parser) parseColumnDef() (ColumnDef, error) {
	name, err := p.expectIdent()
	if err != nil {
		return ColumnDef{}, err
	}
	col := ColumnDef{Name: name}

	// Optional column type (may have multiple words and optional (len[, scale]))
	var typeParts []string
	for !p.atEOF() {
		t := p.peek()
		if t.kind == tokComma || t.kind == tokRParen || t.kind == tokSemicolon {
			break
		}
		if t.kind == tokLParen {
			p.next()
			var args []string
			for !p.atEOF() && p.peek().kind != tokRParen {
				tok := p.next()
				args = append(args, tok.text)
			}
			if _, err := p.expectKind(tokRParen, ")"); err != nil {
				return ColumnDef{}, err
			}
			if len(typeParts) > 0 {
				typeParts[len(typeParts)-1] += "(" + strings.Join(args, "") + ")"
			}
			break
		}
		if t.kind == tokIdent && isColumnConstraintKeyword(t.upper) {
			break
		}
		if t.kind == tokIdent || t.kind == tokQuotedIdent {
			p.next()
			typeParts = append(typeParts, t.text)
		} else {
			break
		}
	}
	col.TypeName = strings.Join(typeParts, " ")

	// Column constraints
	for !p.atEOF() {
		t := p.peek()
		if t.kind == tokComma || t.kind == tokRParen || t.kind == tokSemicolon {
			break
		}
		if p.matchKeyword("CONSTRAINT") {
			if _, err := p.expectIdent(); err != nil {
				return ColumnDef{}, err
			}
			continue
		}
		if p.matchKeyword("PRIMARY") {
			if err := p.expectKeyword("KEY"); err != nil {
				return ColumnDef{}, err
			}
			col.PrimaryKey = true
			if p.matchKeyword("ASC") {
				col.PKDesc = false
			} else if p.matchKeyword("DESC") {
				col.PKDesc = true
			}
			if p.matchKeyword("AUTOINCREMENT") {
				col.AutoIncrement = true
			}
			continue
		}
		if p.matchKeyword("AUTOINCREMENT") {
			col.AutoIncrement = true
			continue
		}
		if p.matchKeyword("NOT") {
			if err := p.expectKeyword("NULL"); err != nil {
				return ColumnDef{}, err
			}
			col.NotNull = true
			continue
		}
		if p.matchKeyword("NULL") {
			continue
		}
		if p.matchKeyword("UNIQUE") {
			col.Unique = true
			continue
		}
		if p.matchKeyword("DEFAULT") {
			col.HasDefault = true
			dStart := p.peek().pos
			if p.matchKind(tokLParen) {
				expr, err := p.parseExpr()
				if err != nil {
					return ColumnDef{}, err
				}
				rp, err := p.expectKind(tokRParen, ")")
				if err != nil {
					return ColumnDef{}, err
				}
				col.DefaultExpr = expr
				col.DefaultRaw = strings.TrimSpace(p.input[dStart:rp.end])
			} else {
				expr, endOff, err := p.parseDefaultLiteralOrSigned()
				if err != nil {
					return ColumnDef{}, err
				}
				col.DefaultExpr = expr
				col.DefaultRaw = strings.TrimSpace(p.input[dStart:endOff])
			}
			continue
		}
		if p.matchKeyword("REFERENCES") {
			fk, err := p.parseReferencesBody()
			if err != nil {
				return ColumnDef{}, err
			}
			col.References = fk
			continue
		}
		if p.matchKeyword("CHECK") {
			if _, err := p.expectKind(tokLParen, "("); err != nil {
				return ColumnDef{}, err
			}
			ce, err := p.parseExpr()
			if err != nil {
				return ColumnDef{}, err
			}
			if _, err := p.expectKind(tokRParen, ")"); err != nil {
				return ColumnDef{}, err
			}
			col.CheckExpr = ce
			continue
		}
		if p.matchKeyword("COLLATE") {
			coll, err := p.expectIdent()
			if err != nil {
				return ColumnDef{}, err
			}
			col.Collation = strings.ToUpper(coll)
			continue
		}
		if p.matchKeyword("GENERATED") {
			if err := p.expectKeyword("ALWAYS"); err != nil {
				return ColumnDef{}, err
			}
			if err := p.expectKeyword("AS"); err != nil {
				return ColumnDef{}, err
			}
			if err := p.parseGeneratedColumnBody(&col); err != nil {
				return ColumnDef{}, err
			}
			continue
		}
		if p.matchKeyword("AS") {
			if err := p.parseGeneratedColumnBody(&col); err != nil {
				return ColumnDef{}, err
			}
			continue
		}
		return ColumnDef{}, fmt.Errorf("%w: unexpected token %q in column definition", ErrSyntax, t.text)
	}

	if col.IsGenerated {
		if col.HasDefault {
			return ColumnDef{}, fmt.Errorf("%w: cannot use DEFAULT on a generated column", ErrSyntax)
		}
		if col.PrimaryKey {
			return ColumnDef{}, fmt.Errorf("%w: generated columns cannot be part of the PRIMARY KEY", ErrSyntax)
		}
		if col.AutoIncrement {
			return ColumnDef{}, fmt.Errorf("%w: AUTOINCREMENT is only allowed on an INTEGER PRIMARY KEY", ErrSyntax)
		}
	}

	return col, nil
}

func (p *parser) parseGeneratedColumnBody(col *ColumnDef) error {
	if col.IsGenerated {
		return fmt.Errorf("%w: duplicate GENERATED ALWAYS AS clause on column %q", ErrSyntax, col.Name)
	}
	if _, err := p.expectKind(tokLParen, "("); err != nil {
		return err
	}
	exprStart := p.peek().pos
	ge, err := p.parseExpr()
	if err != nil {
		return err
	}
	rp, err := p.expectKind(tokRParen, ")")
	if err != nil {
		return err
	}
	col.IsGenerated = true
	col.GeneratedExpr = ge
	if exprStart >= 0 && rp.pos >= exprStart && rp.pos <= len(p.input) {
		col.GeneratedRaw = strings.TrimSpace(p.input[exprStart:rp.pos])
	}
	if p.matchKeyword("STORED") {
		col.GeneratedStored = true
	} else if p.matchKeyword("VIRTUAL") {
		col.GeneratedStored = false
	}
	return nil
}

func isColumnConstraintKeyword(up string) bool {
	switch up {
	case "CONSTRAINT", "PRIMARY", "NOT", "NULL", "UNIQUE", "CHECK", "DEFAULT", "COLLATE", "REFERENCES", "AUTOINCREMENT", "GENERATED", "AS":
		return true
	default:
		return false
	}
}

func (p *parser) parseDefaultLiteralOrSigned() (Expr, int, error) {
	sign := UnaryOp(0)
	if p.matchKind(tokMinus) {
		sign = OpNeg
	} else if p.matchKind(tokPlus) {
		sign = OpPos
	}
	t := p.peek()
	switch t.kind {
	case tokNumber:
		p.next()
		lit, err := parseNumberLiteral(t.text)
		if err != nil {
			return nil, 0, err
		}
		if sign == OpNeg {
			return &UnaryExpr{Op: OpNeg, Expr: lit}, t.end, nil
		}
		return lit, t.end, nil
	case tokString:
		p.next()
		return &LiteralExpr{Val: TextValue(t.text), Raw: "'" + t.text + "'"}, t.end, nil
	case tokBlob:
		p.next()
		return &LiteralExpr{Val: BlobValue(t.blob)}, t.end, nil
	case tokIdent:
		p.next()
		switch t.upper {
		case "NULL":
			return &LiteralExpr{Val: NullValue(), Raw: "NULL"}, t.end, nil
		case "TRUE":
			return &LiteralExpr{Val: IntValue(1), Raw: "TRUE"}, t.end, nil
		case "FALSE":
			return &LiteralExpr{Val: IntValue(0), Raw: "FALSE"}, t.end, nil
		case "CURRENT_TIMESTAMP", "CURRENT_DATE", "CURRENT_TIME":
			return &FuncCallExpr{Name: t.upper}, t.end, nil
		default:
			return &LiteralExpr{Val: TextValue(t.text), Raw: t.text}, t.end, nil
		}
	default:
		return nil, 0, fmt.Errorf("%w: invalid DEFAULT value at %d", ErrSyntax, t.pos)
	}
}

func (p *parser) parseReferencesBody() (*ForeignKeyRef, error) {
	tbl, err := p.expectIdent()
	if err != nil {
		return nil, err
	}
	fk := &ForeignKeyRef{Table: tbl}
	if p.matchKind(tokLParen) {
		for !p.atEOF() && p.peek().kind != tokRParen {
			c, err := p.expectIdent()
			if err != nil {
				return nil, err
			}
			fk.Columns = append(fk.Columns, c)
			if !p.matchKind(tokComma) {
				break
			}
		}
		if _, err := p.expectKind(tokRParen, ")"); err != nil {
			return nil, err
		}
	}
	for !p.atEOF() {
		if p.matchKeyword("ON") {
			isDel := p.matchKeyword("DELETE")
			isUpd := false
			if !isDel {
				isUpd = p.matchKeyword("UPDATE")
			}
			if !isDel && !isUpd {
				return nil, fmt.Errorf("%w: expected DELETE or UPDATE after ON", ErrSyntax)
			}
			action, err := p.parseFKAction()
			if err != nil {
				return nil, err
			}
			if isDel {
				fk.OnDelete = action
			} else {
				fk.OnUpdate = action
			}
			continue
		}
		if p.matchKeyword("MATCH") {
			if _, err := p.expectIdent(); err != nil {
				return nil, err
			}
			continue
		}
		if p.isKeyword("NOT") && p.pos+1 < len(p.tokens) && p.tokens[p.pos+1].kind == tokIdent && p.tokens[p.pos+1].upper == "DEFERRABLE" {
			p.next() // NOT
			p.next() // DEFERRABLE
			if p.matchKeyword("INITIALLY") {
				if !p.matchKeyword("DEFERRED") && !p.matchKeyword("IMMEDIATE") {
					return nil, fmt.Errorf("%w: expected DEFERRED or IMMEDIATE after INITIALLY", ErrSyntax)
				}
			}
			continue
		}
		if p.matchKeyword("DEFERRABLE") {
			if p.matchKeyword("INITIALLY") {
				if !p.matchKeyword("DEFERRED") && !p.matchKeyword("IMMEDIATE") {
					return nil, fmt.Errorf("%w: expected DEFERRED or IMMEDIATE after INITIALLY", ErrSyntax)
				}
			}
			continue
		}
		break
	}
	return fk, nil
}

func (p *parser) parseFKAction() (string, error) {
	if p.matchKeyword("CASCADE") {
		return "CASCADE", nil
	}
	if p.matchKeyword("RESTRICT") {
		return "RESTRICT", nil
	}
	if p.matchKeyword("SET") {
		if p.matchKeyword("NULL") {
			return "SET NULL", nil
		}
		if p.matchKeyword("DEFAULT") {
			return "SET DEFAULT", nil
		}
		return "", fmt.Errorf("%w: expected NULL or DEFAULT after SET", ErrSyntax)
	}
	if p.matchKeyword("NO") {
		if err := p.expectKeyword("ACTION"); err != nil {
			return "", err
		}
		return "NO ACTION", nil
	}
	return "", fmt.Errorf("%w: invalid foreign key action %q", ErrSyntax, p.peek().text)
}

func (p *parser) parseTableConstraint() (TableConstraint, error) {
	var tc TableConstraint
	if p.matchKeyword("CONSTRAINT") {
		name, err := p.expectIdent()
		if err != nil {
			return tc, err
		}
		tc.Name = name
	}
	switch {
	case p.matchKeyword("PRIMARY"):
		if err := p.expectKeyword("KEY"); err != nil {
			return tc, err
		}
		tc.Kind = ConstraintPrimaryKey
		cols, err := p.parseIndexedColumnList()
		if err != nil {
			return tc, err
		}
		tc.Columns = cols
	case p.matchKeyword("UNIQUE"):
		tc.Kind = ConstraintUnique
		cols, err := p.parseIndexedColumnList()
		if err != nil {
			return tc, err
		}
		tc.Columns = cols
	case p.matchKeyword("FOREIGN"):
		if err := p.expectKeyword("KEY"); err != nil {
			return tc, err
		}
		tc.Kind = ConstraintForeignKey
		ic, err := p.parseIndexedColumnList()
		if err != nil {
			return tc, err
		}
		for _, c := range ic {
			tc.LocalCols = append(tc.LocalCols, c.Name)
		}
		if err := p.expectKeyword("REFERENCES"); err != nil {
			return tc, err
		}
		fk, err := p.parseReferencesBody()
		if err != nil {
			return tc, err
		}
		tc.ForeignKey = fk
	case p.matchKeyword("CHECK"):
		tc.Kind = ConstraintCheck
		if _, err := p.expectKind(tokLParen, "("); err != nil {
			return tc, err
		}
		ce, err := p.parseExpr()
		if err != nil {
			return tc, err
		}
		if _, err := p.expectKind(tokRParen, ")"); err != nil {
			return tc, err
		}
		tc.CheckExpr = ce
	default:
		return tc, fmt.Errorf("%w: unexpected table constraint %q", ErrSyntax, p.peek().text)
	}
	return tc, nil
}

func (p *parser) parseIndexedColumnList() ([]IndexedColumn, error) {
	if _, err := p.expectKind(tokLParen, "("); err != nil {
		return nil, err
	}
	var cols []IndexedColumn
	for !p.atEOF() && p.peek().kind != tokRParen {
		name, err := p.expectIdent()
		if err != nil {
			return nil, err
		}
		var coll string
		if p.matchKeyword("COLLATE") {
			c, err := p.expectIdent()
			if err != nil {
				return nil, err
			}
			coll = strings.ToUpper(c)
		}
		desc := false
		if p.matchKeyword("ASC") {
			desc = false
		} else if p.matchKeyword("DESC") {
			desc = true
		}
		cols = append(cols, IndexedColumn{Name: name, Collation: coll, Desc: desc})
		if !p.matchKind(tokComma) {
			break
		}
	}
	if _, err := p.expectKind(tokRParen, ")"); err != nil {
		return nil, err
	}
	return cols, nil
}

func isSimpleIndexPlainColumnStart(t token) bool {
	if t.kind == tokQuotedIdent {
		return true
	}
	if t.kind != tokIdent {
		return false
	}
	switch t.upper {
	case "NULL", "TRUE", "FALSE", "CURRENT_TIMESTAMP", "CURRENT_DATE", "CURRENT_TIME":
		return false
	default:
		return true
	}
}

func isIndexTermFollower(t token) bool {
	if t.kind == tokComma || t.kind == tokRParen {
		return true
	}
	if t.kind == tokIdent {
		switch t.upper {
		case "COLLATE", "ASC", "DESC":
			return true
		}
	}
	return false
}

func (p *parser) parseCreateIndexColumnList() ([]IndexedColumn, error) {
	if _, err := p.expectKind(tokLParen, "("); err != nil {
		return nil, err
	}
	var cols []IndexedColumn
	for !p.atEOF() && p.peek().kind != tokRParen {
		savedPos := p.pos
		t := p.peek()
		if isSimpleIndexPlainColumnStart(t) && p.pos+1 < len(p.tokens) && isIndexTermFollower(p.tokens[p.pos+1]) {
			p.next()
			var coll string
			if p.matchKeyword("COLLATE") {
				c, err := p.expectIdent()
				if err != nil {
					return nil, err
				}
				coll = strings.ToUpper(c)
			}
			desc := false
			if p.matchKeyword("ASC") {
				desc = false
			} else if p.matchKeyword("DESC") {
				desc = true
			}
			cols = append(cols, IndexedColumn{Name: t.text, Collation: coll, Desc: desc})
		} else {
			p.pos = savedPos
			termStart := p.peek().pos
			ex, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			exprEnd := p.prev().end
			rawExpr := ""
			if termStart >= 0 && exprEnd >= termStart && exprEnd <= len(p.input) {
				rawExpr = strings.TrimSpace(p.input[termStart:exprEnd])
			}
			var coll string
			if p.matchKeyword("COLLATE") {
				c, err := p.expectIdent()
				if err != nil {
					return nil, err
				}
				coll = strings.ToUpper(c)
			}
			desc := false
			if p.matchKeyword("ASC") {
				desc = false
			} else if p.matchKeyword("DESC") {
				desc = true
			}
			cols = append(cols, IndexedColumn{
				Expr:      ex,
				RawExpr:   rawExpr,
				Collation: coll,
				Desc:      desc,
			})
		}
		if !p.matchKind(tokComma) {
			break
		}
	}
	if _, err := p.expectKind(tokRParen, ")"); err != nil {
		return nil, err
	}
	if len(cols) == 0 {
		return nil, fmt.Errorf("%w: index must specify at least one column or expression", ErrSyntax)
	}
	return cols, nil
}

func (p *parser) parseCreateIndex(startPos int, unique bool) (*CreateIndexStmt, error) {
	stmt := &CreateIndexStmt{Unique: unique}
	if p.matchKeyword("IF") {
		if err := p.expectKeyword("NOT"); err != nil {
			return nil, err
		}
		if err := p.expectKeyword("EXISTS"); err != nil {
			return nil, err
		}
		stmt.IfNotExists = true
	}
	schema, name, err := p.parseQualifiedName()
	if err != nil {
		return nil, err
	}
	stmt.Schema = schema
	stmt.Name = name
	if err := p.expectKeyword("ON"); err != nil {
		return nil, err
	}
	tblSchema, tbl, err := p.parseQualifiedName()
	if err != nil {
		return nil, err
	}
	if tblSchema != "" {
		if stmt.Schema == "" {
			stmt.Schema = tblSchema
		} else if !strings.EqualFold(stmt.Schema, tblSchema) {
			return nil, fmt.Errorf("%w: index %s cannot reference table in another schema %s", ErrSyntax, stmt.Name, tblSchema)
		}
	}
	stmt.Table = tbl
	cols, err := p.parseCreateIndexColumnList()
	if err != nil {
		return nil, err
	}
	stmt.Columns = cols
	if p.matchKeyword("WHERE") {
		w, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		stmt.Where = w
	}
	endPos := p.prev().end
	if indexStmtNeedsCanonicalSQL(stmt) {
		stmt.RawSQL = formatCreateIndexSQL(stmt)
	} else {
		stmt.RawSQL = normalizeSchemaSQL(p.input[startPos:endPos], stmt.IfNotExists)
	}
	return stmt, nil
}

func (p *parser) parseDrop() (Statement, error) {
	p.next() // DROP
	var kind string
	switch {
	case p.matchKeyword("TABLE"):
		kind = "TABLE"
	case p.matchKeyword("INDEX"):
		kind = "INDEX"
	case p.matchKeyword("INCREMENTAL"):
		p.matchKeyword("MATERIALIZED")
		if err := p.expectKeyword("VIEW"); err != nil {
			return nil, err
		}
		kind = "INCREMENTAL_VIEW"
	case p.matchKeyword("MATERIALIZED"):
		p.matchKeyword("INCREMENTAL")
		if err := p.expectKeyword("VIEW"); err != nil {
			return nil, err
		}
		kind = "INCREMENTAL_VIEW"
	case p.matchKeyword("VIEW"):
		kind = "VIEW"
	case p.matchKeyword("TRIGGER"):
		kind = "TRIGGER"
	default:
		return nil, fmt.Errorf("%w: expected TABLE, INDEX, VIEW, or TRIGGER after DROP", ErrSyntax)
	}
	ifExists := false
	if p.matchKeyword("IF") {
		if err := p.expectKeyword("EXISTS"); err != nil {
			return nil, err
		}
		ifExists = true
	}
	schema, name, err := p.parseQualifiedName()
	if err != nil {
		return nil, err
	}
	switch kind {
	case "TABLE":
		return &DropTableStmt{IfExists: ifExists, Schema: schema, Name: name}, nil
	case "INDEX":
		return &DropIndexStmt{IfExists: ifExists, Schema: schema, Name: name}, nil
	case "VIEW":
		return &DropViewStmt{IfExists: ifExists, Schema: schema, Name: name}, nil
	case "INCREMENTAL_VIEW":
		return &DropIncrementalViewStmt{IfExists: ifExists, Schema: schema, Name: name}, nil
	default:
		return &DropTriggerStmt{IfExists: ifExists, Schema: schema, Name: name}, nil
	}
}

func (p *parser) parseAlterTable() (*AlterTableStmt, error) {
	p.next() // ALTER
	if err := p.expectKeyword("TABLE"); err != nil {
		return nil, err
	}
	schema, tbl, err := p.parseQualifiedName()
	if err != nil {
		return nil, err
	}
	stmt := &AlterTableStmt{Schema: schema, Table: tbl}
	switch {
	case p.matchKeyword("ADD"):
		p.matchKeyword("COLUMN")
		col, err := p.parseColumnDef()
		if err != nil {
			return nil, err
		}
		stmt.Action = AlterAddColumn
		stmt.NewColumn = col
		return stmt, nil

	case p.matchKeyword("RENAME"):
		if p.matchKeyword("TO") {
			newName, err := p.expectIdent()
			if err != nil {
				return nil, err
			}
			stmt.Action = AlterRenameTable
			stmt.NewTableName = newName
			return stmt, nil
		}
		p.matchKeyword("COLUMN")
		oldCol, err := p.expectIdent()
		if err != nil {
			return nil, err
		}
		if err := p.expectKeyword("TO"); err != nil {
			return nil, err
		}
		newCol, err := p.expectIdent()
		if err != nil {
			return nil, err
		}
		stmt.Action = AlterRenameColumn
		stmt.OldColumnName = oldCol
		stmt.NewColumnName = newCol
		return stmt, nil

	case p.matchKeyword("DROP"):
		p.matchKeyword("COLUMN")
		colName, err := p.expectIdent()
		if err != nil {
			return nil, err
		}
		stmt.Action = AlterDropColumn
		stmt.DropColumnName = colName
		return stmt, nil

	default:
		return nil, fmt.Errorf("%w: unsupported ALTER TABLE action %q", ErrSyntax, p.peek().text)
	}
}

func (p *parser) parseInsert() (*InsertStmt, error) {
	stmt := &InsertStmt{}
	if p.matchKeyword("REPLACE") {
		stmt.OrAction = ConflictReplace
	} else {
		p.next() // INSERT
		if p.matchKeyword("OR") {
			switch {
			case p.matchKeyword("IGNORE"):
				stmt.OrAction = ConflictIgnore
			case p.matchKeyword("REPLACE"):
				stmt.OrAction = ConflictReplace
			default:
				return nil, fmt.Errorf("%w: unsupported INSERT OR %s", ErrSyntax, p.peek().text)
			}
		}
	}
	if err := p.expectKeyword("INTO"); err != nil {
		return nil, err
	}
	schema, tbl, err := p.parseQualifiedName()
	if err != nil {
		return nil, err
	}
	stmt.Schema = schema
	stmt.Table = tbl
	if p.matchKeyword("AS") {
		al, err := p.expectIdent()
		if err != nil {
			return nil, err
		}
		stmt.Alias = al
	}

	if p.matchKind(tokLParen) {
		for !p.atEOF() && p.peek().kind != tokRParen {
			col, err := p.expectIdent()
			if err != nil {
				return nil, err
			}
			stmt.Columns = append(stmt.Columns, col)
			if !p.matchKind(tokComma) {
				break
			}
		}
		if _, err := p.expectKind(tokRParen, ")"); err != nil {
			return nil, err
		}
	}

	if p.matchKeyword("DEFAULT") {
		if err := p.expectKeyword("VALUES"); err != nil {
			return nil, err
		}
		stmt.DefaultValues = true
	} else if p.isKeyword("SELECT") || p.isKeyword("WITH") {
		sel, err := p.parseSelect()
		if err != nil {
			return nil, err
		}
		stmt.Select = sel
	} else {
		if err := p.expectKeyword("VALUES"); err != nil {
			return nil, err
		}
		for {
			if _, err := p.expectKind(tokLParen, "("); err != nil {
				return nil, err
			}
			var row []Expr
			for !p.atEOF() && p.peek().kind != tokRParen {
				e, err := p.parseExpr()
				if err != nil {
					return nil, err
				}
				row = append(row, e)
				if !p.matchKind(tokComma) {
					break
				}
			}
			if _, err := p.expectKind(tokRParen, ")"); err != nil {
				return nil, err
			}
			stmt.Values = append(stmt.Values, row)
			if !p.matchKind(tokComma) {
				break
			}
		}
	}

	if p.matchKeyword("ON") {
		if err := p.expectKeyword("CONFLICT"); err != nil {
			return nil, err
		}
		up := &UpsertClause{}
		if p.peek().kind == tokLParen {
			tCols, err := p.parseCreateIndexColumnList()
			if err != nil {
				return nil, err
			}
			up.TargetExprs = tCols
			for _, tc := range tCols {
				if tc.Name != "" {
					up.TargetCols = append(up.TargetCols, tc.Name)
				}
			}
		}
		// Optional conflict target WHERE (e.g. matching partial UNIQUE index predicate)
		if p.matchKeyword("WHERE") {
			tw, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			up.TargetWhere = tw
		}
		if err := p.expectKeyword("DO"); err != nil {
			return nil, err
		}
		if p.matchKeyword("NOTHING") {
			up.DoNothing = true
		} else if p.matchKeyword("UPDATE") {
			if err := p.expectKeyword("SET"); err != nil {
				return nil, err
			}
			assigns, err := p.parseAssignments()
			if err != nil {
				return nil, err
			}
			up.Assignments = assigns
			if p.matchKeyword("WHERE") {
				w, err := p.parseExpr()
				if err != nil {
					return nil, err
				}
				up.Where = w
			}
		} else {
			return nil, fmt.Errorf("%w: expected NOTHING or UPDATE after ON CONFLICT DO", ErrSyntax)
		}
		stmt.Upsert = up
	}

	if p.matchKeyword("RETURNING") {
		ret, err := p.parseSelectItems()
		if err != nil {
			return nil, err
		}
		stmt.Returning = ret
	}

	return stmt, nil
}

func (p *parser) parseAssignments() ([]Assignment, error) {
	var list []Assignment
	for {
		col, err := p.expectIdent()
		if err != nil {
			return nil, err
		}
		if _, err := p.expectKind(tokEq, "="); err != nil {
			return nil, err
		}
		val, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		list = append(list, Assignment{Column: col, Expr: val})
		if !p.matchKind(tokComma) {
			break
		}
	}
	return list, nil
}

func (p *parser) parseWithClause() (*WithClause, error) {
	if err := p.expectKeyword("WITH"); err != nil {
		return nil, err
	}
	wc := &WithClause{
		Recursive: p.matchKeyword("RECURSIVE"),
	}
	seen := make(map[string]bool)
	for {
		name, err := p.expectIdent()
		if err != nil {
			return nil, err
		}
		low := strings.ToLower(name)
		if seen[low] {
			return nil, fmt.Errorf("%w: duplicate WITH table name: %s", ErrSyntax, name)
		}
		seen[low] = true

		var cols []string
		if p.matchKind(tokLParen) {
			for !p.atEOF() && p.peek().kind != tokRParen {
				c, err := p.expectIdent()
				if err != nil {
					return nil, err
				}
				cols = append(cols, c)
				if !p.matchKind(tokComma) {
					break
				}
			}
			if _, err := p.expectKind(tokRParen, ")"); err != nil {
				return nil, err
			}
		}
		if err := p.expectKeyword("AS"); err != nil {
			return nil, err
		}
		if p.matchKeyword("NOT") {
			if err := p.expectKeyword("MATERIALIZED"); err != nil {
				return nil, err
			}
		} else {
			p.matchKeyword("MATERIALIZED")
		}
		if _, err := p.expectKind(tokLParen, "("); err != nil {
			return nil, err
		}
		sub, err := p.parseSelect()
		if err != nil {
			return nil, err
		}
		if _, err := p.expectKind(tokRParen, ")"); err != nil {
			return nil, err
		}
		wc.CTEs = append(wc.CTEs, CTEDef{
			Name:    name,
			Columns: cols,
			Select:  sub,
		})
		if !p.matchKind(tokComma) {
			break
		}
	}
	return wc, nil
}

func (p *parser) parseWithStatement() (Statement, error) {
	wc, err := p.parseWithClause()
	if err != nil {
		return nil, err
	}
	if p.isKeyword("UPDATE") {
		upd, err := p.parseUpdate()
		if err != nil {
			return nil, err
		}
		upd.With = wc
		return upd, nil
	}
	if p.isKeyword("MERGE") {
		m, err := p.parseMerge()
		if err != nil {
			return nil, err
		}
		m.With = wc
		return m, nil
	}
	return p.parseSelectAfterWith(wc)
}

func (p *parser) parseSelect() (*SelectStmt, error) {
	var wc *WithClause
	if p.isKeyword("WITH") {
		var err error
		wc, err = p.parseWithClause()
		if err != nil {
			return nil, err
		}
	}
	return p.parseSelectAfterWith(wc)
}

func (p *parser) parseSelectAfterWith(wc *WithClause) (*SelectStmt, error) {
	stmt, err := p.parseSelectCore()
	if err != nil {
		return nil, err
	}
	stmt.With = wc

	for {
		var op CompoundOp
		if p.matchKeyword("UNION") {
			if p.matchKeyword("ALL") {
				op = CompoundUnionAll
			} else {
				op = CompoundUnion
			}
		} else if p.matchKeyword("INTERSECT") {
			op = CompoundIntersect
		} else if p.matchKeyword("EXCEPT") {
			op = CompoundExcept
		} else {
			break
		}
		rhs, err := p.parseSelectCore()
		if err != nil {
			return nil, err
		}
		stmt.Compounds = append(stmt.Compounds, CompoundBranch{Op: op, Core: rhs})
	}

	if p.matchKeyword("ORDER") {
		if err := p.expectKeyword("BY"); err != nil {
			return nil, err
		}
		items, err := p.parseOrderByItems()
		if err != nil {
			return nil, err
		}
		stmt.OrderBy = items
	}

	if p.matchKeyword("LIMIT") {
		lim, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		if p.matchKind(tokComma) {
			// SQLite syntax: LIMIT offset, count
			cnt, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			stmt.Offset = lim
			stmt.Limit = cnt
		} else {
			stmt.Limit = lim
			if p.matchKeyword("OFFSET") {
				off, err := p.parseExpr()
				if err != nil {
					return nil, err
				}
				stmt.Offset = off
			}
		}
	}

	if p.matchKeyword("OPTION") {
		if _, err := p.expectKind(tokLParen, "("); err != nil {
			return nil, err
		}
		if err := p.expectKeyword("JOIN"); err != nil {
			return nil, err
		}
		if err := p.expectKeyword("ORDER"); err != nil {
			return nil, err
		}
		if err := p.expectKeyword("FIXED"); err != nil {
			return nil, err
		}
		if _, err := p.expectKind(tokRParen, ")"); err != nil {
			return nil, err
		}
		stmt.JoinOrderFixed = true
	}

	return stmt, nil
}

func (p *parser) matchJoinOrderFixedKeywords() bool {
	if p.isKeyword("JOIN") && p.pos+2 < len(p.tokens) &&
		p.tokens[p.pos+1].kind == tokIdent && p.tokens[p.pos+1].upper == "ORDER" &&
		p.tokens[p.pos+2].kind == tokIdent && p.tokens[p.pos+2].upper == "FIXED" {
		p.pos += 3
		return true
	}
	return false
}

func (p *parser) parseSelectCore() (*SelectStmt, error) {
	if p.matchKeyword("VALUES") {
		stmt := &SelectStmt{}
		for {
			if _, err := p.expectKind(tokLParen, "("); err != nil {
				return nil, err
			}
			var row []Expr
			for !p.atEOF() && p.peek().kind != tokRParen {
				e, err := p.parseExpr()
				if err != nil {
					return nil, err
				}
				row = append(row, e)
				if !p.matchKind(tokComma) {
					break
				}
			}
			if _, err := p.expectKind(tokRParen, ")"); err != nil {
				return nil, err
			}
			if len(row) == 0 {
				return nil, fmt.Errorf("%w: VALUES row cannot be empty", ErrSyntax)
			}
			if len(stmt.ValuesRows) > 0 && len(row) != len(stmt.ValuesRows[0]) {
				return nil, fmt.Errorf("%w: all VALUES must have the same number of terms", ErrSyntax)
			}
			stmt.ValuesRows = append(stmt.ValuesRows, row)
			if !p.matchKind(tokComma) {
				break
			}
		}
		return stmt, nil
	}

	hintScanStart := 0
	if p.pos > 0 {
		hintScanStart = p.prev().end
	}
	if err := p.expectKeyword("SELECT"); err != nil {
		return nil, err
	}
	stmt := &SelectStmt{}
	if p.matchKeyword("DISTINCT") {
		stmt.Distinct = true
	} else {
		p.matchKeyword("ALL")
	}
	if p.matchJoinOrderFixedKeywords() {
		stmt.JoinOrderFixed = true
	}

	items, err := p.parseSelectItems()
	if err != nil {
		return nil, err
	}
	stmt.Items = items

	if p.matchKeyword("FROM") {
		fromRef, joins, err := p.parseFromAndJoinClauses()
		if err != nil {
			return nil, err
		}
		stmt.From = fromRef
		stmt.Joins = joins
	}

	if p.matchKeyword("WHERE") {
		w, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		stmt.Where = w
	}

	if p.matchKeyword("GROUP") {
		if err := p.expectKeyword("BY"); err != nil {
			return nil, err
		}
		if err := p.parseGroupByClause(stmt); err != nil {
			return nil, err
		}
	}

	if p.matchKeyword("HAVING") {
		h, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		stmt.Having = h
	}

	for p.isKeyword("WINDOW") || p.isKeyword("QUALIFY") {
		if p.matchKeyword("WINDOW") {
			for {
				wName, err := p.expectIdent()
				if err != nil {
					return nil, err
				}
				if err := p.expectKeyword("AS"); err != nil {
					return nil, err
				}
				wSpec, err := p.parseWindowSpecParens()
				if err != nil {
					return nil, err
				}
				stmt.NamedWindows = append(stmt.NamedWindows, NamedWindowDef{Name: wName, Spec: wSpec})
				if !p.matchKind(tokComma) {
					break
				}
			}
		} else if p.matchKeyword("QUALIFY") {
			if stmt.Qualify != nil {
				return nil, fmt.Errorf("%w: duplicate QUALIFY clause", ErrSyntax)
			}
			q, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			stmt.Qualify = q
		}
	}

	if p.matchJoinOrderFixedKeywords() {
		stmt.JoinOrderFixed = true
	}
	if !stmt.JoinOrderFixed && sqlRangeHasJoinOrderFixedHint(p.input, hintScanStart, p.prev().end) {
		stmt.JoinOrderFixed = true
	}

	return stmt, nil
}

func (p *parser) parseOrderByItems() ([]OrderByItem, error) {
	var items []OrderByItem
	for {
		oe, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		desc := false
		if p.matchKeyword("ASC") {
			desc = false
		} else if p.matchKeyword("DESC") {
			desc = true
		}
		var nf *bool
		if p.matchKeyword("NULLS") {
			if p.matchKeyword("FIRST") {
				v := true
				nf = &v
			} else if p.matchKeyword("LAST") {
				v := false
				nf = &v
			} else {
				return nil, fmt.Errorf("%w: expected FIRST or LAST after NULLS", ErrSyntax)
			}
		}
		items = append(items, OrderByItem{Expr: oe, Desc: desc, NullsFirst: nf})
		if !p.matchKind(tokComma) {
			break
		}
	}
	return items, nil
}

func (p *parser) matchJoinType() (JoinType, bool, error) {
	if p.matchKeyword("JOIN") {
		return JoinInner, true, nil
	}
	if p.matchKeyword("INNER") {
		if err := p.expectKeyword("JOIN"); err != nil {
			return 0, false, err
		}
		return JoinInner, true, nil
	}
	if p.matchKeyword("ASOF") {
		p.matchKeyword("INNER")
		if err := p.expectKeyword("JOIN"); err != nil {
			return 0, false, err
		}
		return JoinAsof, true, nil
	}
	if p.matchKeyword("LEFT") {
		if p.matchKeyword("ASOF") {
			p.matchKeyword("OUTER")
			if err := p.expectKeyword("JOIN"); err != nil {
				return 0, false, err
			}
			return JoinLeftAsof, true, nil
		}
		p.matchKeyword("OUTER")
		if err := p.expectKeyword("JOIN"); err != nil {
			return 0, false, err
		}
		return JoinLeft, true, nil
	}
	if p.matchKeyword("CROSS") {
		if err := p.expectKeyword("JOIN"); err != nil {
			return 0, false, err
		}
		return JoinCross, true, nil
	}
	return 0, false, nil
}

func (p *parser) parseOptionalIndexHint() (string, bool, error) {
	if p.matchKeyword("INDEXED") {
		if err := p.expectKeyword("BY"); err != nil {
			return "", false, err
		}
		idxName, err := p.expectIdent()
		if err != nil {
			return "", false, err
		}
		return idxName, false, nil
	}
	if p.matchKeyword("NOT") {
		if err := p.expectKeyword("INDEXED"); err != nil {
			return "", false, err
		}
		return "", true, nil
	}
	return "", false, nil
}

func (p *parser) parseTableRef() (TableRef, error) {
	base, err := p.parseBaseTableRef()
	if err != nil {
		return TableRef{}, err
	}
	return p.parsePostfixPivotUnpivot(base)
}

func (p *parser) parseBaseTableRef() (TableRef, error) {
	isLateral := p.matchKeyword("LATERAL")
	if isLateral && p.peek().kind != tokLParen {
		return TableRef{}, fmt.Errorf("%w: expected '(' after LATERAL", ErrSyntax)
	}
	if p.matchKind(tokLParen) {
		sub, err := p.parseSelect()
		if err != nil {
			return TableRef{}, err
		}
		if _, err := p.expectKind(tokRParen, ")"); err != nil {
			return TableRef{}, err
		}
		alias := p.parseOptionalAlias()
		var colAliases []string
		if alias != "" && p.matchKind(tokLParen) {
			for !p.atEOF() && p.peek().kind != tokRParen {
				cn, err := p.expectIdent()
				if err != nil {
					return TableRef{}, err
				}
				colAliases = append(colAliases, cn)
				if !p.matchKind(tokComma) {
					break
				}
			}
			if _, err := p.expectKind(tokRParen, ")"); err != nil {
				return TableRef{}, err
			}
		}
		if idxBy, notIdx, err := p.parseOptionalIndexHint(); err != nil {
			return TableRef{}, err
		} else if idxBy != "" || notIdx {
			return TableRef{}, fmt.Errorf("%w: INDEXED BY or NOT INDEXED cannot be used on a subquery", ErrSyntax)
		}
		return TableRef{Subquery: sub, Alias: alias, Lateral: isLateral, ColumnAliases: colAliases}, nil
	}
	schema, name, err := p.parseQualifiedName()
	if err != nil {
		return TableRef{}, err
	}
	if p.matchKind(tokLParen) {
		var args []Expr
		if p.peek().kind != tokRParen {
			for {
				arg, err := p.parseExpr()
				if err != nil {
					return TableRef{}, err
				}
				args = append(args, arg)
				if !p.matchKind(tokComma) {
					break
				}
			}
		}
		if _, err := p.expectKind(tokRParen, ")"); err != nil {
			return TableRef{}, err
		}
		alias := p.parseOptionalAlias()
		if idxBy, notIdx, err := p.parseOptionalIndexHint(); err != nil {
			return TableRef{}, err
		} else if idxBy != "" || notIdx {
			return TableRef{}, fmt.Errorf("%w: INDEXED BY or NOT INDEXED cannot be used on table-valued function %s", ErrSyntax, name)
		}
		return TableRef{
			Schema:        schema,
			Name:          name,
			Alias:         alias,
			IsTableFunc:   true,
			TableFuncArgs: args,
		}, nil
	}
	alias := p.parseOptionalAlias()
	indexedBy, notIndexed, err := p.parseOptionalIndexHint()
	if err != nil {
		return TableRef{}, err
	}
	return TableRef{
		Schema:     schema,
		Name:       name,
		Alias:      alias,
		IndexedBy:  indexedBy,
		NotIndexed: notIndexed,
	}, nil
}

func (p *parser) parseSelectItems() ([]SelectItem, error) {
	var items []SelectItem
	for {
		start := p.peek().pos
		if p.matchKind(tokStar) {
			items = append(items, SelectItem{Star: true, RawLabel: "*"})
		} else if (p.peek().kind == tokIdent || p.peek().kind == tokQuotedIdent) &&
			p.pos+4 < len(p.tokens) &&
			p.tokens[p.pos+1].kind == tokDot &&
			(p.tokens[p.pos+2].kind == tokIdent || p.tokens[p.pos+2].kind == tokQuotedIdent) &&
			p.tokens[p.pos+3].kind == tokDot &&
			p.tokens[p.pos+4].kind == tokStar {
			sch := p.next().text
			p.next() // .
			tbl := p.next().text
			p.next() // .
			p.next() // *
			items = append(items, SelectItem{SchemaStar: sch, TableStar: tbl, RawLabel: sch + "." + tbl + ".*"})
		} else if (p.peek().kind == tokIdent || p.peek().kind == tokQuotedIdent) &&
			p.pos+2 < len(p.tokens) && p.tokens[p.pos+1].kind == tokDot && p.tokens[p.pos+2].kind == tokStar {
			tbl := p.next().text
			p.next() // .
			p.next() // *
			items = append(items, SelectItem{TableStar: tbl, RawLabel: tbl + ".*"})
		} else {
			expr, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			end := p.prev().end
			rawLabel := strings.TrimSpace(p.input[start:end])
			if id, ok := expr.(*IdentExpr); ok && id.Table == "" {
				rawLabel = id.Name
			}
			alias := p.parseOptionalAlias()
			items = append(items, SelectItem{Expr: expr, Alias: alias, RawLabel: rawLabel})
		}
		if !p.matchKind(tokComma) {
			break
		}
	}
	return items, nil
}

func (p *parser) parseFromAndJoinClauses() (*TableRef, []JoinClause, error) {
	first, err := p.parseTableRef()
	if err != nil {
		return nil, nil, err
	}
	var joins []JoinClause
	for {
		if p.matchKind(tokComma) {
			right, err := p.parseTableRef()
			if err != nil {
				return nil, nil, err
			}
			joins = append(joins, JoinClause{Type: JoinInner, PinnedOrder: right.Lateral, Right: right})
			continue
		}
		jt, ok, err := p.matchJoinType()
		if err != nil {
			return nil, nil, err
		}
		if !ok {
			break
		}
		right, err := p.parseTableRef()
		if err != nil {
			return nil, nil, err
		}
		var onExpr Expr
		if p.matchKeyword("ON") {
			onExpr, err = p.parseExpr()
			if err != nil {
				return nil, nil, err
			}
		}
		if (jt == JoinAsof || jt == JoinLeftAsof) && onExpr == nil {
			return nil, nil, fmt.Errorf("%w: ASOF JOIN requires an ON clause with a temporal inequality predicate", ErrSyntax)
		}
		joins = append(joins, JoinClause{
			Type:        jt,
			PinnedOrder: right.Lateral || jt == JoinCross || jt == JoinAsof || jt == JoinLeftAsof,
			Right:       right,
			On:          onExpr,
		})
	}
	return &first, joins, nil
}

func (p *parser) parseUpdate() (*UpdateStmt, error) {
	p.next() // UPDATE
	schema, tbl, err := p.parseQualifiedName()
	if err != nil {
		return nil, err
	}
	alias := p.parseOptionalAlias()
	indexedBy, notIndexed, err := p.parseOptionalIndexHint()
	if err != nil {
		return nil, err
	}
	if err := p.expectKeyword("SET"); err != nil {
		return nil, err
	}
	assigns, err := p.parseAssignments()
	if err != nil {
		return nil, err
	}
	stmt := &UpdateStmt{
		Schema:      schema,
		Table:       tbl,
		Alias:       alias,
		IndexedBy:   indexedBy,
		NotIndexed:  notIndexed,
		Assignments: assigns,
	}
	if p.matchKeyword("FROM") {
		fromRef, joins, err := p.parseFromAndJoinClauses()
		if err != nil {
			return nil, err
		}
		stmt.From = fromRef
		stmt.Joins = joins
	}
	if p.matchKeyword("WHERE") {
		w, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		stmt.Where = w
	}
	if p.matchKeyword("RETURNING") {
		ret, err := p.parseSelectItems()
		if err != nil {
			return nil, err
		}
		stmt.Returning = ret
	}
	return stmt, nil
}

func (p *parser) parseDelete() (*DeleteStmt, error) {
	p.next() // DELETE
	if err := p.expectKeyword("FROM"); err != nil {
		return nil, err
	}
	schema, tbl, err := p.parseQualifiedName()
	if err != nil {
		return nil, err
	}
	alias := p.parseOptionalAlias()
	indexedBy, notIndexed, err := p.parseOptionalIndexHint()
	if err != nil {
		return nil, err
	}
	stmt := &DeleteStmt{
		Schema:     schema,
		Table:      tbl,
		Alias:      alias,
		IndexedBy:  indexedBy,
		NotIndexed: notIndexed,
	}
	if p.matchKeyword("WHERE") {
		w, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		stmt.Where = w
	}
	if p.matchKeyword("RETURNING") {
		ret, err := p.parseSelectItems()
		if err != nil {
			return nil, err
		}
		stmt.Returning = ret
	}
	return stmt, nil
}

func (p *parser) parseBegin() (*BeginStmt, error) {
	p.next() // BEGIN
	mode := "DEFERRED"
	switch {
	case p.matchKeyword("DEFERRED"):
		mode = "DEFERRED"
	case p.matchKeyword("IMMEDIATE"):
		mode = "IMMEDIATE"
	case p.matchKeyword("EXCLUSIVE"):
		mode = "EXCLUSIVE"
	}
	p.matchKeyword("TRANSACTION")
	return &BeginStmt{Mode: mode}, nil
}

func (p *parser) parseRollback() (*RollbackStmt, error) {
	p.next() // ROLLBACK
	p.matchKeyword("TRANSACTION")
	stmt := &RollbackStmt{}
	if p.matchKeyword("TO") {
		p.matchKeyword("SAVEPOINT")
		sp, err := p.expectIdent()
		if err != nil {
			return nil, err
		}
		stmt.ToSavepoint = sp
	}
	return stmt, nil
}

func (p *parser) parsePragma() (*PragmaStmt, error) {
	p.next() // PRAGMA
	schema, name, err := p.parseQualifiedName()
	if err != nil {
		return nil, err
	}
	stmt := &PragmaStmt{Schema: schema, Name: name}
	if p.matchKind(tokLParen) {
		sign := ""
		if p.peek().kind == tokMinus {
			p.next()
			sign = "-"
		} else if p.peek().kind == tokPlus {
			p.next()
		}
		t := p.peek()
		if t.kind == tokString || t.kind == tokIdent || t.kind == tokQuotedIdent || t.kind == tokNumber {
			p.next()
			stmt.Arg = sign + t.text
		}
		if _, err := p.expectKind(tokRParen, ")"); err != nil {
			return nil, err
		}
	} else if p.matchKind(tokEq) {
		stmt.HasValue = true
		if p.peek().kind == tokIdent {
			tok := p.next()
			switch tok.upper {
			case "ON", "TRUE", "YES":
				stmt.Value = &LiteralExpr{Val: IntValue(1)}
			case "OFF", "FALSE", "NO":
				stmt.Value = &LiteralExpr{Val: IntValue(0)}
			default:
				stmt.Value = &LiteralExpr{Val: TextValue(tok.text)}
			}
		} else {
			val, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			stmt.Value = val
		}
	}
	return stmt, nil
}

// ============================================================================
// Expression Recursive-Descent Parser
// ============================================================================

func (p *parser) parseExpr() (Expr, error) {
	return p.parseOr()
}

func (p *parser) parseOr() (Expr, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.matchKeyword("OR") {
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = &BinaryExpr{Op: OpOr, Left: left, Right: right}
	}
	return left, nil
}

func (p *parser) parseAnd() (Expr, error) {
	left, err := p.parseNot()
	if err != nil {
		return nil, err
	}
	for p.matchKeyword("AND") {
		right, err := p.parseNot()
		if err != nil {
			return nil, err
		}
		left = &BinaryExpr{Op: OpAnd, Left: left, Right: right}
	}
	return left, nil
}

func (p *parser) parseNot() (Expr, error) {
	if p.matchKeyword("NOT") {
		if p.matchKeyword("EXISTS") {
			if _, err := p.expectKind(tokLParen, "("); err != nil {
				return nil, err
			}
			sub, err := p.parseSelect()
			if err != nil {
				return nil, err
			}
			if _, err := p.expectKind(tokRParen, ")"); err != nil {
				return nil, err
			}
			return &SubqueryExpr{Select: sub, Exists: true, Not: true}, nil
		}
		sub, err := p.parseNot()
		if err != nil {
			return nil, err
		}
		return &UnaryExpr{Op: OpNot, Expr: sub}, nil
	}
	return p.parseEquality()
}

func (p *parser) parseEquality() (Expr, error) {
	left, err := p.parseRelational()
	if err != nil {
		return nil, err
	}

	for {
		if p.matchKind(tokEq) {
			right, err := p.parseRelational()
			if err != nil {
				return nil, err
			}
			left = &BinaryExpr{Op: OpEq, Left: left, Right: right}
			continue
		}
		if p.matchKind(tokNeq) {
			right, err := p.parseRelational()
			if err != nil {
				return nil, err
			}
			left = &BinaryExpr{Op: OpNeq, Left: left, Right: right}
			continue
		}
		if p.matchKeyword("ISNULL") {
			left = &IsNullExpr{Expr: left, Not: false}
			continue
		}
		if p.matchKeyword("NOTNULL") {
			left = &IsNullExpr{Expr: left, Not: true}
			continue
		}
		if p.matchKeyword("IS") {
			not := p.matchKeyword("NOT")
			if p.matchKeyword("DISTINCT") {
				if err := p.expectKeyword("FROM"); err != nil {
					return nil, err
				}
				right, err := p.parseRelational()
				if err != nil {
					return nil, err
				}
				op := OpIsNot
				if not {
					op = OpIs
				}
				left = &BinaryExpr{Op: op, Left: left, Right: right}
				continue
			}
			if p.matchKeyword("NULL") {
				left = &IsNullExpr{Expr: left, Not: not}
				continue
			}
			right, err := p.parseRelational()
			if err != nil {
				return nil, err
			}
			op := OpIs
			if not {
				op = OpIsNot
			}
			left = &BinaryExpr{Op: op, Left: left, Right: right}
			continue
		}

		notMod := false
		saved := p.pos
		if p.matchKeyword("NOT") {
			notMod = true
		}

		if p.matchKeyword("IN") {
			if _, err := p.expectKind(tokLParen, "("); err != nil {
				return nil, err
			}
			inNode := &InExpr{Expr: left, Not: notMod}
			if p.isKeyword("SELECT") || p.isKeyword("WITH") || p.isKeyword("VALUES") {
				sub, err := p.parseSelect()
				if err != nil {
					return nil, err
				}
				inNode.Subquery = sub
			} else if p.peek().kind != tokRParen {
				for {
					item, err := p.parseExpr()
					if err != nil {
						return nil, err
					}
					inNode.List = append(inNode.List, item)
					if !p.matchKind(tokComma) {
						break
					}
				}
			}
			if _, err := p.expectKind(tokRParen, ")"); err != nil {
				return nil, err
			}
			left = inNode
			continue
		}

		if p.matchKeyword("BETWEEN") {
			low, err := p.parseConcat()
			if err != nil {
				return nil, err
			}
			if err := p.expectKeyword("AND"); err != nil {
				return nil, err
			}
			high, err := p.parseConcat()
			if err != nil {
				return nil, err
			}
			left = &BetweenExpr{Expr: left, Low: low, High: high, Not: notMod}
			continue
		}

		if p.matchKeyword("LIKE") {
			pat, err := p.parseConcat()
			if err != nil {
				return nil, err
			}
			var esc Expr
			if p.matchKeyword("ESCAPE") {
				esc, err = p.parseConcat()
				if err != nil {
					return nil, err
				}
			}
			left = &LikeExpr{Expr: left, Pattern: pat, Escape: esc, Not: notMod}
			continue
		}

		if p.matchKeyword("MATCH") {
			pat, err := p.parseConcat()
			if err != nil {
				return nil, err
			}
			left = &MatchExpr{Expr: left, Pattern: pat, Not: notMod}
			continue
		}

		if notMod {
			p.pos = saved
		}
		break
	}
	return left, nil
}

func (p *parser) parseRelational() (Expr, error) {
	left, err := p.parseConcat()
	if err != nil {
		return nil, err
	}
	for {
		switch {
		case p.matchKind(tokLt):
			right, err := p.parseConcat()
			if err != nil {
				return nil, err
			}
			left = &BinaryExpr{Op: OpLt, Left: left, Right: right}
		case p.matchKind(tokLte):
			right, err := p.parseConcat()
			if err != nil {
				return nil, err
			}
			left = &BinaryExpr{Op: OpLte, Left: left, Right: right}
		case p.matchKind(tokGt):
			right, err := p.parseConcat()
			if err != nil {
				return nil, err
			}
			left = &BinaryExpr{Op: OpGt, Left: left, Right: right}
		case p.matchKind(tokGte):
			right, err := p.parseConcat()
			if err != nil {
				return nil, err
			}
			left = &BinaryExpr{Op: OpGte, Left: left, Right: right}
		default:
			return left, nil
		}
	}
}

func (p *parser) parseConcat() (Expr, error) {
	left, err := p.parseAdditive()
	if err != nil {
		return nil, err
	}
	for p.matchKind(tokConcat) {
		right, err := p.parseAdditive()
		if err != nil {
			return nil, err
		}
		left = &BinaryExpr{Op: OpConcat, Left: left, Right: right}
	}
	return left, nil
}

func (p *parser) parseAdditive() (Expr, error) {
	left, err := p.parseMultiplicative()
	if err != nil {
		return nil, err
	}
	for {
		if p.matchKind(tokPlus) {
			right, err := p.parseMultiplicative()
			if err != nil {
				return nil, err
			}
			left = &BinaryExpr{Op: OpAdd, Left: left, Right: right}
		} else if p.matchKind(tokMinus) {
			right, err := p.parseMultiplicative()
			if err != nil {
				return nil, err
			}
			left = &BinaryExpr{Op: OpSub, Left: left, Right: right}
		} else {
			return left, nil
		}
	}
}

func (p *parser) parseMultiplicative() (Expr, error) {
	left, err := p.parseJSONArrow()
	if err != nil {
		return nil, err
	}
	for {
		if p.matchKind(tokStar) {
			right, err := p.parseJSONArrow()
			if err != nil {
				return nil, err
			}
			left = &BinaryExpr{Op: OpMul, Left: left, Right: right}
		} else if p.matchKind(tokSlash) {
			right, err := p.parseJSONArrow()
			if err != nil {
				return nil, err
			}
			left = &BinaryExpr{Op: OpDiv, Left: left, Right: right}
		} else if p.matchKind(tokPercent) {
			right, err := p.parseJSONArrow()
			if err != nil {
				return nil, err
			}
			left = &BinaryExpr{Op: OpMod, Left: left, Right: right}
		} else {
			return left, nil
		}
	}
}

func (p *parser) parseJSONArrow() (Expr, error) {
	left, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for {
		if p.matchKind(tokArrow) {
			right, err := p.parseUnary()
			if err != nil {
				return nil, err
			}
			left = &BinaryExpr{Op: OpJSONExtractJson, Left: left, Right: right}
		} else if p.matchKind(tokArrowText) {
			right, err := p.parseUnary()
			if err != nil {
				return nil, err
			}
			left = &BinaryExpr{Op: OpJSONExtractSql, Left: left, Right: right}
		} else {
			return left, nil
		}
	}
}

func (p *parser) parseUnary() (Expr, error) {
	if p.matchKind(tokMinus) {
		sub, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return &UnaryExpr{Op: OpNeg, Expr: sub}, nil
	}
	if p.matchKind(tokPlus) {
		sub, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return &UnaryExpr{Op: OpPos, Expr: sub}, nil
	}
	if p.matchKeyword("NOT") {
		sub, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return &UnaryExpr{Op: OpNot, Expr: sub}, nil
	}
	return p.parsePrimary()
}

func (p *parser) parsePrimary() (Expr, error) {
	t := p.peek()

	switch t.kind {
	case tokNumber:
		p.next()
		return parseNumberLiteral(t.text)

	case tokString:
		p.next()
		return &LiteralExpr{Val: TextValue(t.text), Raw: "'" + t.text + "'"}, nil

	case tokBlob:
		p.next()
		return &LiteralExpr{Val: BlobValue(t.blob)}, nil

	case tokPlaceholder:
		p.next()
		return p.makePlaceholder(t.text)

	case tokLParen:
		p.next()
		if p.isKeyword("SELECT") || p.isKeyword("WITH") || p.isKeyword("VALUES") {
			sub, err := p.parseSelect()
			if err != nil {
				return nil, err
			}
			if _, err := p.expectKind(tokRParen, ")"); err != nil {
				return nil, err
			}
			return &SubqueryExpr{Select: sub}, nil
		}
		inner, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		if p.matchKind(tokComma) {
			elems := []Expr{inner}
			for {
				elem, err := p.parseExpr()
				if err != nil {
					return nil, err
				}
				elems = append(elems, elem)
				if !p.matchKind(tokComma) {
					break
				}
			}
			if _, err := p.expectKind(tokRParen, ")"); err != nil {
				return nil, err
			}
			return &RowValueExpr{Elems: elems}, nil
		}
		if _, err := p.expectKind(tokRParen, ")"); err != nil {
			return nil, err
		}
		return inner, nil

	case tokIdent, tokQuotedIdent:
		if t.kind == tokIdent {
			switch t.upper {
			case "NULL":
				p.next()
				return &LiteralExpr{Val: NullValue(), Raw: "NULL"}, nil
			case "TRUE":
				p.next()
				return &LiteralExpr{Val: IntValue(1), Raw: "TRUE"}, nil
			case "FALSE":
				p.next()
				return &LiteralExpr{Val: IntValue(0), Raw: "FALSE"}, nil
			case "CURRENT_TIMESTAMP", "CURRENT_DATE", "CURRENT_TIME":
				p.next()
				return &FuncCallExpr{Name: t.upper}, nil
			case "EXISTS":
				p.next()
				if _, err := p.expectKind(tokLParen, "("); err != nil {
					return nil, err
				}
				sub, err := p.parseSelect()
				if err != nil {
					return nil, err
				}
				if _, err := p.expectKind(tokRParen, ")"); err != nil {
					return nil, err
				}
				return &SubqueryExpr{Select: sub, Exists: true}, nil
			case "CASE":
				return p.parseCaseExpr()
			case "CAST":
				return p.parseCastExpr()
			case "RAISE":
				if p.pos+1 < len(p.tokens) && p.tokens[p.pos+1].kind == tokLParen {
					return p.parseRaiseExpr()
				}
			}
		}

		p.next()
		// Function call: ident(...)
		if p.matchKind(tokLParen) {
			fc := &FuncCallExpr{Name: strings.ToUpper(t.text)}
			if p.matchKind(tokStar) {
				fc.Star = true
			} else if p.peek().kind != tokRParen {
				if p.matchKeyword("DISTINCT") {
					fc.Distinct = true
				} else {
					p.matchKeyword("ALL")
				}
				for {
					arg, err := p.parseExpr()
					if err != nil {
						return nil, err
					}
					fc.Args = append(fc.Args, arg)
					if !p.matchKind(tokComma) {
						break
					}
				}
			}
			if _, err := p.expectKind(tokRParen, ")"); err != nil {
				return nil, err
			}
			if err := p.parseOptionalWithinGroupClause(fc); err != nil {
				return nil, err
			}
			if p.matchKeyword("FILTER") {
				if _, err := p.expectKind(tokLParen, "("); err != nil {
					return nil, err
				}
				if err := p.expectKeyword("WHERE"); err != nil {
					return nil, err
				}
				fe, err := p.parseExpr()
				if err != nil {
					return nil, err
				}
				if _, err := p.expectKind(tokRParen, ")"); err != nil {
					return nil, err
				}
				fc.Filter = fe
			}
			if p.matchKeyword("OVER") {
				spec, err := p.parseOverClause()
				if err != nil {
					return nil, err
				}
				return &WindowExpr{
					Func:   fc,
					Filter: fc.Filter,
					Spec:   spec,
				}, nil
			}
			return fc, nil
		}

		// Qualified identifier: table.column or schema.table.column
		if p.matchKind(tokDot) {
			secondName, err := p.expectIdent()
			if err != nil {
				return nil, err
			}
			if p.matchKind(tokDot) {
				thirdName, err := p.expectIdent()
				if err != nil {
					return nil, err
				}
				return &IdentExpr{Schema: t.text, Table: secondName, Name: thirdName}, nil
			}
			return &IdentExpr{Table: t.text, Name: secondName}, nil
		}
		return &IdentExpr{Name: t.text}, nil

	default:
		return nil, fmt.Errorf("%w: unexpected token %q in expression at %d", ErrSyntax, t.text, t.pos)
	}
}

func (p *parser) parseRaiseExpr() (Expr, error) {
	p.next() // RAISE
	if _, err := p.expectKind(tokLParen, "("); err != nil {
		return nil, err
	}
	var kind RaiseKind
	switch {
	case p.matchKeyword("IGNORE"):
		kind = RaiseIgnore
	case p.matchKeyword("ROLLBACK"):
		kind = RaiseRollback
	case p.matchKeyword("ABORT"):
		kind = RaiseAbort
	case p.matchKeyword("FAIL"):
		kind = RaiseFail
	default:
		return nil, fmt.Errorf("%w: expected IGNORE, ROLLBACK, ABORT, or FAIL in RAISE(), got %q", ErrSyntax, p.peek().text)
	}
	var msg Expr
	if kind != RaiseIgnore {
		if _, err := p.expectKind(tokComma, ","); err != nil {
			return nil, err
		}
		var err error
		msg, err = p.parseExpr()
		if err != nil {
			return nil, err
		}
	}
	if _, err := p.expectKind(tokRParen, ")"); err != nil {
		return nil, err
	}
	return &RaiseExpr{Kind: kind, Message: msg}, nil
}

func (p *parser) parseCaseExpr() (Expr, error) {
	p.next() // CASE
	ce := &CaseExpr{}
	if !p.isKeyword("WHEN") {
		op, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		ce.Operand = op
	}
	for p.matchKeyword("WHEN") {
		cond, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		if err := p.expectKeyword("THEN"); err != nil {
			return nil, err
		}
		thenExpr, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		ce.Whens = append(ce.Whens, CaseWhen{Cond: cond, Then: thenExpr})
	}
	if len(ce.Whens) == 0 {
		return nil, fmt.Errorf("%w: CASE requires at least one WHEN", ErrSyntax)
	}
	if p.matchKeyword("ELSE") {
		el, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		ce.Else = el
	}
	if err := p.expectKeyword("END"); err != nil {
		return nil, err
	}
	return ce, nil
}

func (p *parser) parseCastExpr() (Expr, error) {
	p.next() // CAST
	if _, err := p.expectKind(tokLParen, "("); err != nil {
		return nil, err
	}
	inner, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	if err := p.expectKeyword("AS"); err != nil {
		return nil, err
	}
	var typeParts []string
	for !p.atEOF() && p.peek().kind != tokRParen {
		if p.peek().kind == tokLParen {
			p.next()
			for !p.atEOF() && p.peek().kind != tokRParen {
				p.next()
			}
			_, _ = p.expectKind(tokRParen, ")")
			break
		}
		tok := p.next()
		typeParts = append(typeParts, tok.text)
	}
	if _, err := p.expectKind(tokRParen, ")"); err != nil {
		return nil, err
	}
	return &CastExpr{Expr: inner, TypeName: strings.Join(typeParts, " ")}, nil
}

func (p *parser) makePlaceholder(raw string) (*PlaceholderExpr, error) {
	if raw == "?" {
		p.nextParam++
		return &PlaceholderExpr{Index: p.nextParam}, nil
	}
	prefix := raw[0]
	rest := raw[1:]
	if prefix == '?' || prefix == '$' {
		if idx, err := strconv.Atoi(rest); err == nil && idx >= 1 {
			if idx > p.nextParam {
				p.nextParam = idx
			}
			return &PlaceholderExpr{Index: idx}, nil
		}
	}
	p.nextParam++
	return &PlaceholderExpr{Index: p.nextParam, Name: rest}, nil
}

func parseNumberLiteral(raw string) (*LiteralExpr, error) {
	if strings.HasPrefix(raw, "0x") || strings.HasPrefix(raw, "0X") {
		u, err := strconv.ParseUint(raw[2:], 16, 64)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid hex integer %q", ErrSyntax, raw)
		}
		return &LiteralExpr{Val: IntValue(int64(u)), Raw: raw}, nil
	}
	if !strings.ContainsAny(raw, ".eE") {
		if i, err := strconv.ParseInt(raw, 10, 64); err == nil {
			return &LiteralExpr{Val: IntValue(i), Raw: raw}, nil
		}
	}
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid numeric literal %q", ErrSyntax, raw)
	}
	return &LiteralExpr{Val: FloatValue(f), Raw: raw}, nil
}

func (p *parser) parseOverClause() (WindowSpec, error) {
	if p.peek().kind == tokLParen {
		return p.parseWindowSpecParens()
	}
	name, err := p.expectIdent()
	if err != nil {
		return WindowSpec{}, err
	}
	return WindowSpec{BaseName: name}, nil
}

func (p *parser) parseWindowSpecParens() (WindowSpec, error) {
	if _, err := p.expectKind(tokLParen, "("); err != nil {
		return WindowSpec{}, err
	}
	spec := WindowSpec{HasParens: true}

	// Optional base window name if next token is an identifier that does not start a window clause.
	t := p.peek()
	if t.kind == tokQuotedIdent || (t.kind == tokIdent &&
		t.upper != "PARTITION" && t.upper != "ORDER" &&
		t.upper != "ROWS" && t.upper != "RANGE" && t.upper != "GROUPS") {
		p.next()
		spec.BaseName = t.text
	}

	if p.matchKeyword("PARTITION") {
		if err := p.expectKeyword("BY"); err != nil {
			return WindowSpec{}, err
		}
		for {
			pe, err := p.parseExpr()
			if err != nil {
				return WindowSpec{}, err
			}
			spec.PartitionBy = append(spec.PartitionBy, pe)
			if !p.matchKind(tokComma) {
				break
			}
		}
	}

	if p.matchKeyword("ORDER") {
		if err := p.expectKeyword("BY"); err != nil {
			return WindowSpec{}, err
		}
		ob, err := p.parseOrderByItems()
		if err != nil {
			return WindowSpec{}, err
		}
		spec.OrderBy = ob
	}

	var mode FrameMode
	if p.matchKeyword("ROWS") {
		mode = FrameRows
	} else if p.matchKeyword("RANGE") {
		mode = FrameRange
	} else if p.matchKeyword("GROUPS") {
		mode = FrameGroups
	}

	if mode != 0 {
		fs, err := p.parseFrameSpec(mode)
		if err != nil {
			return WindowSpec{}, err
		}
		spec.Frame = fs
	}

	if _, err := p.expectKind(tokRParen, ")"); err != nil {
		return WindowSpec{}, err
	}
	return spec, nil
}

func (p *parser) parseFrameSpec(mode FrameMode) (*FrameSpec, error) {
	var startB, endB FrameBound
	if p.matchKeyword("BETWEEN") {
		var err error
		startB, err = p.parseFrameBound()
		if err != nil {
			return nil, err
		}
		if startB.Kind == BoundUnboundedFollowing {
			return nil, fmt.Errorf("%w: frame start cannot be UNBOUNDED FOLLOWING", ErrSyntax)
		}
		if err := p.expectKeyword("AND"); err != nil {
			return nil, err
		}
		endB, err = p.parseFrameBound()
		if err != nil {
			return nil, err
		}
		if endB.Kind == BoundUnboundedPreceding {
			return nil, fmt.Errorf("%w: frame end cannot be UNBOUNDED PRECEDING", ErrSyntax)
		}
		if (startB.Kind == BoundCurrentRow && endB.Kind == BoundPreceding) ||
			(startB.Kind == BoundFollowing && (endB.Kind == BoundPreceding || endB.Kind == BoundCurrentRow)) {
			return nil, fmt.Errorf("%w: invalid window frame bounds", ErrSyntax)
		}
	} else {
		var err error
		startB, err = p.parseFrameBound()
		if err != nil {
			return nil, err
		}
		if startB.Kind == BoundFollowing || startB.Kind == BoundUnboundedFollowing {
			return nil, fmt.Errorf("%w: FOLLOWING frame bound requires BETWEEN", ErrSyntax)
		}
		endB = FrameBound{Kind: BoundCurrentRow}
	}

	excl := ExcludeNoOthers
	if p.matchKeyword("EXCLUDE") {
		switch {
		case p.matchKeyword("NO"):
			if err := p.expectKeyword("OTHERS"); err != nil {
				return nil, err
			}
			excl = ExcludeNoOthers
		case p.matchKeyword("CURRENT"):
			if err := p.expectKeyword("ROW"); err != nil {
				return nil, err
			}
			excl = ExcludeCurrentRow
		case p.matchKeyword("GROUP"):
			excl = ExcludeGroup
		case p.matchKeyword("TIES"):
			excl = ExcludeTies
		default:
			return nil, fmt.Errorf("%w: invalid EXCLUDE clause", ErrSyntax)
		}
	}

	return &FrameSpec{
		Mode:    mode,
		Start:   startB,
		End:     endB,
		Exclude: excl,
	}, nil
}

func (p *parser) parseFrameBound() (FrameBound, error) {
	if p.matchKeyword("UNBOUNDED") {
		if p.matchKeyword("PRECEDING") {
			return FrameBound{Kind: BoundUnboundedPreceding}, nil
		}
		if p.matchKeyword("FOLLOWING") {
			return FrameBound{Kind: BoundUnboundedFollowing}, nil
		}
		return FrameBound{}, fmt.Errorf("%w: expected PRECEDING or FOLLOWING after UNBOUNDED", ErrSyntax)
	}
	if p.matchKeyword("CURRENT") {
		if err := p.expectKeyword("ROW"); err != nil {
			return FrameBound{}, err
		}
		return FrameBound{Kind: BoundCurrentRow}, nil
	}
	off, err := p.parseConcat()
	if err != nil {
		return FrameBound{}, err
	}
	if p.matchKeyword("PRECEDING") {
		return FrameBound{Kind: BoundPreceding, Offset: off}, nil
	}
	if p.matchKeyword("FOLLOWING") {
		return FrameBound{Kind: BoundFollowing, Offset: off}, nil
	}
	return FrameBound{}, fmt.Errorf("%w: expected PRECEDING or FOLLOWING in frame bound", ErrSyntax)
}
