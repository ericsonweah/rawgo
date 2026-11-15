package sqlite

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// vtabSchema describes an FTS virtual table registered in catalog.vtabs.
type vtabSchema struct {
	SchemaRowID    int64
	Name           string
	Module         string // persisted module in sqlite_schema ("rawgo_fts" / "rawgo_rtree")
	OriginalModule string // user-specified module ("fts5", "fts", "rawgo_fts", "rtree", "rtree_i32")
	Columns        []VirtualColumnDef
	ColNames       []string
	ColIndex       map[string]int
	AuxColStart    int    // index of first +aux column on R-Tree (== len(Columns) when none)
	Tokenizer      string // "unicode61", "ascii", or "porter"
	SQL            string
}

type ftsRowMeta struct {
	vtab    *vtabSchema
	docid   int64
	bm25    float64
	colVals []string
	query   *ftsQueryNode
	stats   *ftsCorpusStats
}

type ftsCorpusStats struct {
	totalDocs   int64
	avgColLen   []float64
	docColLens  map[int64][]int
	leafDocFreq map[int]int64
	leafTF      map[int]map[int64][]int // leafID -> docid -> per-column match counts
}

type ftsToken struct {
	term      string
	raw       string
	pos       int
	startByte int
	endByte   int
}

// ============================================================================
// Shadow Table Naming & Inspection Helpers
// ============================================================================

func ftsContentTableName(vtabName string) string  { return vtabName + "_content" }
func ftsDoclenTableName(vtabName string) string   { return vtabName + "_doclen" }
func ftsPostingsTableName(vtabName string) string { return vtabName + "_postings" }
func ftsMetaTableName(vtabName string) string     { return vtabName + "_meta" }
func ftsTermIdxName(vtabName string) string       { return "idx_" + vtabName + "_postings_term" }
func ftsDocidIdxName(vtabName string) string      { return "idx_" + vtabName + "_postings_docid" }

func isSupportedFTSModule(mod string) bool {
	switch strings.ToLower(strings.TrimSpace(mod)) {
	case "fts5", "fts", "rawgo_fts":
		return true
	default:
		return false
	}
}

func normalizeFTSTokenizer(spec string) (string, error) {
	fields := strings.Fields(strings.ToLower(strings.TrimSpace(spec)))
	if len(fields) == 0 {
		return "unicode61", nil
	}
	switch fields[0] {
	case "unicode61":
		return "unicode61", nil
	case "ascii":
		return "ascii", nil
	case "porter":
		return "porter", nil
	default:
		return "", fmt.Errorf("%w: unknown FTS tokenizer %q", ErrSyntax, spec)
	}
}

func isFTSShadowTable(cat *catalog, tblName string) bool {
	return isVirtualShadowTable(cat, tblName)
}

func buildVTabSchemaFromAST(schemaRowID int64, rawSQL string, stmt *CreateVirtualTableStmt) (*vtabSchema, error) {
	if isSupportedRTreeModule(stmt.Module) {
		return buildRTreeVTabSchemaFromAST(schemaRowID, rawSQL, stmt)
	}
	if !isSupportedFTSModule(stmt.Module) {
		return nil, fmt.Errorf("%w: no such module: %s", ErrSyntax, stmt.Module)
	}
	if len(stmt.Columns) == 0 {
		return nil, fmt.Errorf("%w: virtual table %s requires at least one column", ErrSyntax, stmt.Name)
	}
	tok, err := normalizeFTSTokenizer(stmt.Tokenizer)
	if err != nil {
		return nil, err
	}
	colNames := make([]string, len(stmt.Columns))
	colIdx := make(map[string]int, len(stmt.Columns))
	for i, c := range stmt.Columns {
		low := strings.ToLower(c.Name)
		if low == "rowid" || low == "_rowid_" || low == "oid" || low == "rank" {
			return nil, fmt.Errorf("%w: reserved FTS column name %s", ErrSyntax, c.Name)
		}
		if _, exists := colIdx[low]; exists {
			return nil, fmt.Errorf("%w: duplicate column name %s", ErrSyntax, c.Name)
		}
		colNames[i] = c.Name
		colIdx[low] = i
	}
	return &vtabSchema{
		SchemaRowID:    schemaRowID,
		Name:           stmt.Name,
		Module:         "rawgo_fts",
		OriginalModule: strings.ToLower(stmt.Module),
		Columns:        stmt.Columns,
		ColNames:       colNames,
		ColIndex:       colIdx,
		Tokenizer:      tok,
		SQL:            rawSQL,
	}, nil
}

func readVTabMetaInto(p *pager, cat *catalog, vt *vtabSchema) {
	metaTS := cat.tables[strings.ToLower(ftsMetaTableName(vt.Name))]
	if metaTS == nil {
		return
	}
	_ = p.tableScan(metaTS.RootPage, func(rowid int64, payload []byte) (bool, error) {
		vals, err := decodeTableRow(metaTS, rowid, payload)
		if err != nil || len(vals) < 2 {
			return true, nil
		}
		k := strings.ToLower(vals[0].AsString())
		v := vals[1].AsString()
		switch k {
		case "module":
			if v != "" {
				vt.OriginalModule = v
			}
		case "tokenizer":
			if norm, err := normalizeFTSTokenizer(v); err == nil {
				vt.Tokenizer = norm
			}
		case "unindexed":
			applyFTSUnindexedMeta(vt, v)
		}
		return true, nil
	})
}

func countFTSRows(p *pager, cat *catalog, vt *vtabSchema) (int64, error) {
	contentTS := cat.tables[strings.ToLower(ftsContentTableName(vt.Name))]
	if contentTS == nil {
		return 0, nil
	}
	var count int64
	err := p.tableScan(contentTS.RootPage, func(_ int64, _ []byte) (bool, error) {
		count++
		return true, nil
	})
	return count, err
}

// ============================================================================
// Pure-Go Tokenizers: unicode61, ascii, and Porter English Stemmer
// ============================================================================

func tokenizeFTS(text string, tokenizer string) []ftsToken {
	switch strings.ToLower(tokenizer) {
	case "ascii":
		return tokenizeASCII(text)
	case "porter":
		toks := tokenizeUnicode61(text)
		for i := range toks {
			toks[i].term = porterStem(toks[i].term)
		}
		return toks
	default:
		return tokenizeUnicode61(text)
	}
}

func foldQueryPrefix(raw string, tokenizer string) string {
	if strings.EqualFold(tokenizer, "ascii") {
		toks := tokenizeASCII(raw)
		if len(toks) > 0 {
			return toks[0].term
		}
		return strings.ToLower(raw)
	}
	toks := tokenizeUnicode61(raw)
	if len(toks) > 0 {
		return toks[0].term
	}
	return strings.ToLower(raw)
}

func isASCIIAlnum(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
}

func tokenizeASCII(text string) []ftsToken {
	var out []ftsToken
	inTok := false
	start := 0
	var b strings.Builder
	pos := 0

	flush := func(end int) {
		if !inTok {
			return
		}
		term := b.String()
		if term != "" {
			out = append(out, ftsToken{
				term:      term,
				raw:       text[start:end],
				pos:       pos,
				startByte: start,
				endByte:   end,
			})
			pos++
		}
		b.Reset()
		inTok = false
	}

	for idx, r := range text {
		isTokChar := isASCIIAlnum(r) || (r >= 0x80 && (unicode.IsLetter(r) || unicode.IsNumber(r)))
		if isTokChar {
			if !inTok {
				inTok = true
				start = idx
			}
			if r >= 'A' && r <= 'Z' {
				b.WriteByte(byte(r + ('a' - 'A')))
			} else {
				b.WriteRune(r)
			}
		} else {
			flush(idx)
		}
	}
	flush(len(text))
	return out
}

func tokenizeUnicode61(text string) []ftsToken {
	var out []ftsToken
	inTok := false
	start := 0
	var b strings.Builder
	pos := 0

	flush := func(end int) {
		if !inTok {
			return
		}
		term := b.String()
		if term != "" {
			out = append(out, ftsToken{
				term:      term,
				raw:       text[start:end],
				pos:       pos,
				startByte: start,
				endByte:   end,
			})
			pos++
		}
		b.Reset()
		inTok = false
	}

	for idx, r := range text {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			if !inTok {
				inTok = true
				start = idx
			}
			writeFoldedUnicode61Rune(&b, r)
		} else if inTok && unicode.Is(unicode.Mn, r) {
			// Combining diacritical mark attached to an active token: strip diacritic mark while keeping span.
			continue
		} else {
			flush(idx)
		}
	}
	flush(len(text))
	return out
}

func writeFoldedUnicode61Rune(b *strings.Builder, r rune) {
	low := unicode.ToLower(r)
	switch low {
	case 'à', 'á', 'â', 'ã', 'ä', 'å', 'ā', 'ă', 'ą':
		b.WriteByte('a')
	case 'ç', 'ć', 'č', 'ĉ', 'ċ':
		b.WriteByte('c')
	case 'ď', 'đ':
		b.WriteByte('d')
	case 'è', 'é', 'ê', 'ë', 'ē', 'ĕ', 'ė', 'ę', 'ě':
		b.WriteByte('e')
	case 'ĝ', 'ğ', 'ġ', 'ģ':
		b.WriteByte('g')
	case 'ĥ', 'ħ':
		b.WriteByte('h')
	case 'ì', 'í', 'î', 'ï', 'ĩ', 'ī', 'ĭ', 'į', 'ı':
		b.WriteByte('i')
	case 'ĵ':
		b.WriteByte('j')
	case 'ķ':
		b.WriteByte('k')
	case 'ĺ', 'ļ', 'ľ', 'ŀ', 'ł':
		b.WriteByte('l')
	case 'ñ', 'ń', 'ņ', 'ň':
		b.WriteByte('n')
	case 'ò', 'ó', 'ô', 'õ', 'ö', 'ø', 'ō', 'ŏ', 'ő':
		b.WriteByte('o')
	case 'ŕ', 'ŗ', 'ř':
		b.WriteByte('r')
	case 'ś', 'ŝ', 'ş', 'š':
		b.WriteByte('s')
	case 'ß':
		b.WriteString("ss")
	case 'ţ', 'ť', 'ŧ':
		b.WriteByte('t')
	case 'ù', 'ú', 'û', 'ü', 'ũ', 'ū', 'ŭ', 'ů', 'ű', 'ų':
		b.WriteByte('u')
	case 'ŵ':
		b.WriteByte('w')
	case 'ý', 'ÿ', 'ŷ':
		b.WriteByte('y')
	case 'ź', 'ż', 'ž':
		b.WriteByte('z')
	case 'æ':
		b.WriteString("ae")
	case 'œ':
		b.WriteString("oe")
	default:
		b.WriteRune(low)
	}
}

// porterStem implements Martin Porter's 1980 English stemming algorithm in pure Go,
// plus common irregular past-tense normalization ("ran" -> "run").
func porterStem(word string) string {
	if len(word) <= 2 {
		return word
	}
	for i := 0; i < len(word); i++ {
		if word[i] < 'a' || word[i] > 'z' {
			return word
		}
	}
	if word == "ran" {
		return "run"
	}

	b := []byte(word)

	// Step 1a
	if strings.HasSuffix(string(b), "sses") {
		b = b[:len(b)-2]
	} else if strings.HasSuffix(string(b), "ies") {
		b = b[:len(b)-2]
	} else if !strings.HasSuffix(string(b), "ss") && strings.HasSuffix(string(b), "s") {
		b = b[:len(b)-1]
	}

	// Step 1b
	step1bExtra := false
	if strings.HasSuffix(string(b), "eed") {
		stem := b[:len(b)-3]
		if porterMeasure(stem) > 0 {
			b = b[:len(b)-1]
		}
	} else if strings.HasSuffix(string(b), "ed") {
		stem := b[:len(b)-2]
		if porterHasVowel(stem) {
			b = stem
			step1bExtra = true
		}
	} else if strings.HasSuffix(string(b), "ing") {
		stem := b[:len(b)-3]
		if porterHasVowel(stem) {
			b = stem
			step1bExtra = true
		}
	}

	if step1bExtra {
		s := string(b)
		if strings.HasSuffix(s, "at") || strings.HasSuffix(s, "bl") || strings.HasSuffix(s, "iz") {
			b = append(b, 'e')
		} else if porterDoubleConsonant(b) {
			last := b[len(b)-1]
			if last != 'l' && last != 's' && last != 'z' {
				b = b[:len(b)-1]
			}
		} else if porterMeasure(b) == 1 && porterCVC(b) {
			b = append(b, 'e')
		}
	}

	// Step 1c: replace trailing 'y' with 'i' when preceded by a consonant (Porter2 rule,
	// preserving vowel+'y' stems so deploy/deploying/deployments -> deploy while happy/happiness -> happi).
	if len(b) > 2 && b[len(b)-1] == 'y' && porterIsConsonant(b, len(b)-2) {
		b[len(b)-1] = 'i'
	}

	// Step 2
	step2Pairs := [][2]string{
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
		{"logi", "log"},
	}
	s2 := string(b)
	for _, pair := range step2Pairs {
		if strings.HasSuffix(s2, pair[0]) {
			stem := b[:len(b)-len(pair[0])]
			if porterMeasure(stem) > 0 {
				b = append(stem, pair[1]...)
			}
			break
		}
	}

	// Step 3
	step3Pairs := [][2]string{
		{"icate", "ic"},
		{"ative", ""},
		{"alize", "al"},
		{"iciti", "ic"},
		{"ical", "ic"},
		{"ful", ""},
		{"ness", ""},
	}
	s3 := string(b)
	for _, pair := range step3Pairs {
		if strings.HasSuffix(s3, pair[0]) {
			stem := b[:len(b)-len(pair[0])]
			if porterMeasure(stem) > 0 {
				b = append(stem, pair[1]...)
			}
			break
		}
	}

	// Step 4
	step4Suffixes := []string{
		"al", "ance", "ence", "er", "ic", "able", "ible", "ant",
		"ement", "ment", "ent", "ion", "ou", "ism", "ate", "iti",
		"ous", "ive", "ize",
	}
	s4 := string(b)
	for _, suf := range step4Suffixes {
		if strings.HasSuffix(s4, suf) {
			stem := b[:len(b)-len(suf)]
			if suf == "ion" {
				if len(stem) > 0 && (stem[len(stem)-1] == 's' || stem[len(stem)-1] == 't') && porterMeasure(stem) > 1 {
					b = stem
				}
			} else if porterMeasure(stem) > 1 {
				b = stem
			}
			break
		}
	}

	// Step 5a
	if len(b) > 0 && b[len(b)-1] == 'e' {
		stem := b[:len(b)-1]
		m := porterMeasure(stem)
		if m > 1 || (m == 1 && !porterCVC(stem)) {
			b = stem
		}
	}

	// Step 5b
	if porterMeasure(b) > 1 && porterDoubleConsonant(b) && b[len(b)-1] == 'l' {
		b = b[:len(b)-1]
	}

	return string(b)
}

func porterIsConsonant(b []byte, i int) bool {
	switch b[i] {
	case 'a', 'e', 'i', 'o', 'u':
		return false
	case 'y':
		if i == 0 {
			return true
		}
		return !porterIsConsonant(b, i-1)
	default:
		return true
	}
}

func porterMeasure(b []byte) int {
	n := len(b)
	i := 0
	for i < n && porterIsConsonant(b, i) {
		i++
	}
	m := 0
	for i < n {
		for i < n && !porterIsConsonant(b, i) {
			i++
		}
		if i >= n {
			break
		}
		m++
		for i < n && porterIsConsonant(b, i) {
			i++
		}
	}
	return m
}

func porterHasVowel(b []byte) bool {
	for i := 0; i < len(b); i++ {
		if !porterIsConsonant(b, i) {
			return true
		}
	}
	return false
}

func porterDoubleConsonant(b []byte) bool {
	n := len(b)
	if n < 2 || b[n-1] != b[n-2] {
		return false
	}
	return porterIsConsonant(b, n-1)
}

func porterCVC(b []byte) bool {
	n := len(b)
	if n < 3 {
		return false
	}
	if !porterIsConsonant(b, n-1) || porterIsConsonant(b, n-2) || !porterIsConsonant(b, n-3) {
		return false
	}
	last := b[n-1]
	return last != 'w' && last != 'x' && last != 'y'
}

// ============================================================================
// Virtual Table DDL Execution
// ============================================================================

func (e *Engine) execCreateVirtualTable(stmt *CreateVirtualTableStmt) error {
	if isReservedSystemTable(stmt.Name) {
		return fmt.Errorf("%w: virtual table %s may not be created", ErrSyntax, stmt.Name)
	}
	low := strings.ToLower(stmt.Name)
	if e.catalog.tables[low] != nil || e.catalog.views[low] != nil || e.catalog.vtabs[low] != nil {
		if stmt.IfNotExists {
			return nil
		}
		return fmt.Errorf("sqlite: table %s already exists", stmt.Name)
	}

	if isSupportedRTreeModule(stmt.Module) {
		return e.execCreateRTreeVirtualTable(stmt)
	}

	vt, err := buildVTabSchemaFromAST(0, stmt.RawSQL, stmt)
	if err != nil {
		return err
	}

	// Ensure none of the shadow tables collide with pre-existing user tables.
	shadowNames := []string{
		ftsContentTableName(vt.Name),
		ftsDoclenTableName(vt.Name),
		ftsPostingsTableName(vt.Name),
		ftsMetaTableName(vt.Name),
	}
	for _, sn := range shadowNames {
		if e.catalog.tables[strings.ToLower(sn)] != nil {
			return fmt.Errorf("sqlite: shadow table %s already exists", sn)
		}
	}

	// 1. <name>_content(id INTEGER PRIMARY KEY, c0 TEXT, c1 TEXT, ...)
	var contentCols strings.Builder
	contentCols.WriteString("id INTEGER PRIMARY KEY")
	for i := range vt.Columns {
		fmt.Fprintf(&contentCols, ", c%d TEXT", i)
	}
	contentDDL := fmt.Sprintf("CREATE TABLE %s(%s)", formatSQLIdent(ftsContentTableName(vt.Name)), contentCols.String())
	if err := e.execInternalShadowDDL(contentDDL); err != nil {
		return err
	}

	// 2. <name>_doclen(id INTEGER PRIMARY KEY, total_tokens INTEGER, col_lens TEXT)
	doclenDDL := fmt.Sprintf(
		"CREATE TABLE %s(id INTEGER PRIMARY KEY, total_tokens INTEGER, col_lens TEXT)",
		formatSQLIdent(ftsDoclenTableName(vt.Name)),
	)
	if err := e.execInternalShadowDDL(doclenDDL); err != nil {
		return err
	}

	// 3. <name>_postings(id INTEGER PRIMARY KEY, term TEXT, docid INTEGER, col INTEGER, pos INTEGER) + B-Tree indexes
	postingsDDL := fmt.Sprintf(
		"CREATE TABLE %s(id INTEGER PRIMARY KEY, term TEXT, docid INTEGER, col INTEGER, pos INTEGER)",
		formatSQLIdent(ftsPostingsTableName(vt.Name)),
	)
	if err := e.execInternalShadowDDL(postingsDDL); err != nil {
		return err
	}

	termIdxDDL := fmt.Sprintf(
		"CREATE INDEX %s ON %s(term, docid)",
		formatSQLIdent(ftsTermIdxName(vt.Name)),
		formatSQLIdent(ftsPostingsTableName(vt.Name)),
	)
	if err := e.execInternalShadowDDL(termIdxDDL); err != nil {
		return err
	}

	docidIdxDDL := fmt.Sprintf(
		"CREATE INDEX %s ON %s(docid)",
		formatSQLIdent(ftsDocidIdxName(vt.Name)),
		formatSQLIdent(ftsPostingsTableName(vt.Name)),
	)
	if err := e.execInternalShadowDDL(docidIdxDDL); err != nil {
		return err
	}

	// 4. <name>_meta(k TEXT, v TEXT)
	metaDDL := fmt.Sprintf("CREATE TABLE %s(k TEXT, v TEXT)", formatSQLIdent(ftsMetaTableName(vt.Name)))
	if err := e.execInternalShadowDDL(metaDDL); err != nil {
		return err
	}

	metaTS := e.catalog.tables[strings.ToLower(ftsMetaTableName(vt.Name))]
	if metaTS != nil {
		metaPairs := [][2]string{
			{"module", vt.OriginalModule},
			{"tokenizer", vt.Tokenizer},
			{"columns", strings.Join(vt.ColNames, ",")},
			{"unindexed", formatFTSUnindexedMeta(vt.Columns)},
		}
		for i, kv := range metaPairs {
			rec := encodeTableRow(metaTS, []Value{TextValue(kv[0]), TextValue(kv[1])})
			if _, err := e.pager.tableInsert(metaTS.RootPage, int64(i+1), rec, true); err != nil {
				return err
			}
		}
	}

	// 5. Persist virtual table definition in sqlite_schema with rootpage = 0 and USING rawgo_fts(...).
	if _, err := e.pager.insertSchemaEntry("table", vt.Name, vt.Name, 0, TextValue(vt.SQL)); err != nil {
		return err
	}
	return e.reloadCatalog()
}

func (e *Engine) execInternalShadowDDL(sqlText string) error {
	stmts, err := ParseSQL(sqlText)
	if err != nil {
		return err
	}
	for _, s := range stmts {
		switch st := s.(type) {
		case *CreateTableStmt:
			if err := e.execCreateTable(st); err != nil {
				return err
			}
		case *CreateIndexStmt:
			if err := e.execCreateIndex(st); err != nil {
				return err
			}
		default:
			return fmt.Errorf("sqlite: unexpected internal FTS DDL %T", s)
		}
	}
	return nil
}

func (e *Engine) execDropVirtualTable(vt *vtabSchema) error {
	if isRTreeVTab(vt) {
		return e.execDropRTreeVirtualTable(vt)
	}
	shadows := []string{
		ftsPostingsTableName(vt.Name),
		ftsDoclenTableName(vt.Name),
		ftsContentTableName(vt.Name),
		ftsMetaTableName(vt.Name),
	}
	for _, sh := range shadows {
		if e.catalog.tables[strings.ToLower(sh)] != nil {
			if err := e.execDropTable(&DropTableStmt{Name: sh, IfExists: true}); err != nil {
				return err
			}
		}
	}
	if err := e.pager.deleteSchemaEntry(vt.SchemaRowID); err != nil {
		return err
	}
	return e.reloadCatalog()
}

// ============================================================================
// Shadow B-Tree Document Storage & DML
// ============================================================================

type ftsShadowHandles struct {
	contentTS *tableSchema
	doclenTS  *tableSchema
	postTS    *tableSchema
	termIdx   *indexSchema
	docIdx    *indexSchema
}

func (e *Engine) getFTSShadowHandles(vt *vtabSchema) (*ftsShadowHandles, error) {
	contentTS := e.catalog.tables[strings.ToLower(ftsContentTableName(vt.Name))]
	doclenTS := e.catalog.tables[strings.ToLower(ftsDoclenTableName(vt.Name))]
	postTS := e.catalog.tables[strings.ToLower(ftsPostingsTableName(vt.Name))]
	termIdx := e.catalog.indexes[strings.ToLower(ftsTermIdxName(vt.Name))]
	docIdx := e.catalog.indexes[strings.ToLower(ftsDocidIdxName(vt.Name))]
	if contentTS == nil || doclenTS == nil || postTS == nil || termIdx == nil || docIdx == nil {
		return nil, fmt.Errorf("%w: missing FTS shadow B-Tree tables for %s", ErrCorruptPage, vt.Name)
	}
	return &ftsShadowHandles{
		contentTS: contentTS,
		doclenTS:  doclenTS,
		postTS:    postTS,
		termIdx:   termIdx,
		docIdx:    docIdx,
	}, nil
}

func (e *Engine) insertFTSDocument(vt *vtabSchema, sh *ftsShadowHandles, docid int64, colVals []Value, nextPostID *int64) error {
	// 1. Insert into <name>_content
	contentRow := make([]Value, 1+len(vt.Columns))
	contentRow[0] = IntValue(docid)
	for i := range vt.Columns {
		if i < len(colVals) && !colVals[i].IsNull() {
			contentRow[1+i] = TextValue(colVals[i].AsString())
		} else if i < len(colVals) {
			contentRow[1+i] = NullValue()
		} else {
			contentRow[1+i] = NullValue()
		}
	}
	if _, err := e.pager.tableInsert(sh.contentTS.RootPage, docid, encodeTableRow(sh.contentTS, contentRow), false); err != nil {
		return err
	}

	// 2. Tokenize indexed columns and insert postings + doclen
	totalTokens := 0
	colLens := make([]string, len(vt.Columns))
	for colIdx, colDef := range vt.Columns {
		if colDef.Unindexed || colIdx >= len(colVals) || colVals[colIdx].IsNull() {
			colLens[colIdx] = "0"
			continue
		}
		txt := colVals[colIdx].AsString()
		toks := tokenizeFTS(txt, vt.Tokenizer)
		colLens[colIdx] = strconv.Itoa(len(toks))
		totalTokens += len(toks)
		for _, tk := range toks {
			pid := *nextPostID
			*nextPostID++
			postRow := []Value{
				IntValue(pid),
				TextValue(tk.term),
				IntValue(docid),
				IntValue(int64(colIdx)),
				IntValue(int64(tk.pos)),
			}
			if _, err := e.pager.tableInsert(sh.postTS.RootPage, pid, encodeTableRow(sh.postTS, postRow), false); err != nil {
				return err
			}
			if err := e.pager.indexInsert(
				sh.termIdx.RootPage,
				[]Value{TextValue(tk.term), IntValue(docid)},
				pid,
				false,
				sh.termIdx.Desc,
				sh.termIdx.Name,
			); err != nil {
				return err
			}
			if err := e.pager.indexInsert(
				sh.docIdx.RootPage,
				[]Value{IntValue(docid)},
				pid,
				false,
				sh.docIdx.Desc,
				sh.docIdx.Name,
			); err != nil {
				return err
			}
		}
	}

	doclenRow := []Value{
		IntValue(docid),
		IntValue(int64(totalTokens)),
		TextValue(strings.Join(colLens, ",")),
	}
	if _, err := e.pager.tableInsert(sh.doclenTS.RootPage, docid, encodeTableRow(sh.doclenTS, doclenRow), true); err != nil {
		return err
	}
	return nil
}

func (e *Engine) deleteFTSDocument(sh *ftsShadowHandles, docid int64) (bool, error) {
	_, exists, err := e.pager.tableGet(sh.contentTS.RootPage, docid)
	if err != nil || !exists {
		return false, err
	}

	var postIDs []int64
	err = e.pager.indexLookupEqual(sh.docIdx.RootPage, []Value{IntValue(docid)}, sh.docIdx.Desc, func(_ []Value, pid int64) (bool, error) {
		postIDs = append(postIDs, pid)
		return true, nil
	})
	if err != nil {
		return false, err
	}

	for _, pid := range postIDs {
		payload, ok, err := e.pager.tableGet(sh.postTS.RootPage, pid)
		if err != nil {
			return false, err
		}
		if ok {
			pvals, err := decodeTableRow(sh.postTS, pid, payload)
			if err != nil {
				return false, err
			}
			if len(pvals) >= 3 {
				_, _ = e.pager.indexDelete(sh.termIdx.RootPage, []Value{pvals[1], pvals[2]}, pid, sh.termIdx.Desc)
			}
		}
		_, _ = e.pager.indexDelete(sh.docIdx.RootPage, []Value{IntValue(docid)}, pid, sh.docIdx.Desc)
		if _, err := e.pager.tableDelete(sh.postTS.RootPage, pid); err != nil {
			return false, err
		}
	}

	_, _ = e.pager.tableDelete(sh.doclenTS.RootPage, docid)
	deleted, err := e.pager.tableDelete(sh.contentTS.RootPage, docid)
	return deleted, err
}

func (e *Engine) execInsertFTS(ctx context.Context, vt *vtabSchema, stmt *InsertStmt, params []NamedParam) (*QueryResult, error) {
	sh, err := e.getFTSShadowHandles(vt)
	if err != nil {
		return nil, err
	}

	// Special FTS5 maintenance commands: INSERT INTO <vtab>(<vtab>) VALUES ('rebuild' | 'integrity-check' | 'optimize')
	if len(stmt.Columns) == 1 && strings.EqualFold(stmt.Columns[0], vt.Name) {
		if _, isUserCol := vt.ColIndex[strings.ToLower(vt.Name)]; !isUserCol {
			if stmt.DefaultValues {
				return nil, fmt.Errorf("%w: DEFAULT VALUES cannot invoke fts5 control command on %s", ErrSyntax, vt.Name)
			}
			var cmdVals []Value
			if stmt.Select != nil {
				selEng := e.rootCoordinator()
				if e.coord != nil {
					selEng = e
				}
				qr, err := selEng.execSelectInternal(ctx, stmt.Select, params)
				if err != nil {
					return nil, err
				}
				for _, r := range qr.Rows {
					if len(r) != 1 {
						return nil, fmt.Errorf("%w: INSERT SELECT provides %d values for 1 column", ErrSyntax, len(r))
					}
					cmdVals = append(cmdVals, r[0])
				}
			} else {
				ec := &evalContext{ctx: ctx, engine: e, params: params}
				for _, rowExprs := range stmt.Values {
					if len(rowExprs) != 1 {
						return nil, fmt.Errorf("%w: %d values for 1 column", ErrSyntax, len(rowExprs))
					}
					v, err := evalExpr(ec, rowExprs[0])
					if err != nil {
						return nil, err
					}
					cmdVals = append(cmdVals, v)
				}
			}
			for _, cv := range cmdVals {
				if err := e.execFTSControlCommand(ctx, vt, sh, cv); err != nil {
					return nil, err
				}
			}
			root := e.rootCoordinator()
			e.setLastChanges(0)
			root.setLastChanges(0)
			return &QueryResult{
				LastID:   root.getLastInsertID(),
				Affected: 0,
			}, nil
		}
	}

	rowidSlot := -1 // index in stmt.Columns if explicit rowid specified
	colSlots := make([]int, 0, len(vt.Columns))
	if len(stmt.Columns) == 0 {
		for i := range vt.Columns {
			colSlots = append(colSlots, i)
		}
	} else {
		seen := make(map[int]bool, len(stmt.Columns))
		for i, cname := range stmt.Columns {
			low := strings.ToLower(cname)
			if isRowIDPseudoCol(low) {
				if rowidSlot >= 0 {
					return nil, fmt.Errorf("%w: duplicate rowid column in INSERT", ErrSyntax)
				}
				rowidSlot = i
				colSlots = append(colSlots, -1)
				continue
			}
			idx, ok := vt.ColIndex[low]
			if !ok {
				return nil, fmt.Errorf("%w: table %s has no column named %s", ErrNoSuchColumn, vt.Name, cname)
			}
			if seen[idx] {
				return nil, fmt.Errorf("%w: duplicate column %s in INSERT", ErrSyntax, cname)
			}
			seen[idx] = true
			colSlots = append(colSlots, idx)
		}
	}

	var inputTuples [][]Value
	if stmt.DefaultValues {
		inputTuples = [][]Value{make([]Value, len(colSlots))}
		for i := range inputTuples[0] {
			inputTuples[0][i] = NullValue()
		}
	} else if stmt.Select != nil {
		selEng := e.rootCoordinator()
		if e.coord != nil {
			selEng = e
		}
		qr, err := selEng.execSelectInternal(ctx, stmt.Select, params)
		if err != nil {
			return nil, err
		}
		for _, r := range qr.Rows {
			if len(r) != len(colSlots) {
				return nil, fmt.Errorf("%w: INSERT SELECT provides %d values for %d columns", ErrSyntax, len(r), len(colSlots))
			}
			inputTuples = append(inputTuples, r)
		}
	} else {
		ec := &evalContext{ctx: ctx, engine: e, params: params}
		for _, rowExprs := range stmt.Values {
			if len(rowExprs) != len(colSlots) {
				return nil, fmt.Errorf("%w: %d values for %d columns", ErrSyntax, len(rowExprs), len(colSlots))
			}
			tup := make([]Value, len(rowExprs))
			for j, ex := range rowExprs {
				v, err := evalExpr(ec, ex)
				if err != nil {
					return nil, err
				}
				tup[j] = v
			}
			inputTuples = append(inputTuples, tup)
		}
	}

	nextPostID, err := e.nextAutoRowID(sh.postTS)
	if err != nil {
		return nil, err
	}

	var affected int64
	var lastID int64

	for _, tup := range inputTuples {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		var docid int64
		hasExplicitID := false
		if rowidSlot >= 0 && !tup[rowidSlot].IsNull() {
			nv := toNumericValue(tup[rowidSlot])
			if nv.Kind() != KindInt64 {
				return nil, fmt.Errorf("%w: datatype mismatch on %s.rowid", ErrConstraint, vt.Name)
			}
			docid = nv.Int64()
			hasExplicitID = true
		}
		if !hasExplicitID {
			docid, err = e.nextAutoRowID(sh.contentTS)
			if err != nil {
				return nil, err
			}
		}

		_, exists, err := e.pager.tableGet(sh.contentTS.RootPage, docid)
		if err != nil {
			return nil, err
		}
		if exists {
			switch stmt.OrAction {
			case ConflictIgnore:
				continue
			case ConflictReplace:
				if _, err := e.deleteFTSDocument(sh, docid); err != nil {
					return nil, err
				}
			default:
				return nil, fmt.Errorf("%w: UNIQUE constraint failed: %s.rowid", ErrConstraint, vt.Name)
			}
		}

		colVals := make([]Value, len(vt.Columns))
		for i := range colVals {
			colVals[i] = NullValue()
		}
		for j, slot := range colSlots {
			if slot >= 0 {
				colVals[slot] = tup[j]
			}
		}

		if err := e.insertFTSDocument(vt, sh, docid, colVals, &nextPostID); err != nil {
			return nil, err
		}
		lastID = docid
		affected++
	}

	root := e.rootCoordinator()
	if affected > 0 {
		e.setLastInsertID(lastID)
		root.setLastInsertID(lastID)
	}
	e.setLastChanges(affected)
	root.setLastChanges(affected)

	return &QueryResult{
		LastID:   root.getLastInsertID(),
		Affected: affected,
	}, nil
}

func (e *Engine) execDeleteFTS(ctx context.Context, vt *vtabSchema, stmt *DeleteStmt, params []NamedParam) (*QueryResult, error) {
	sh, err := e.getFTSShadowHandles(vt)
	if err != nil {
		return nil, err
	}

	// Fast O(log N) rowid equality seek (e.g. DELETE FROM catalog_fts WHERE rowid = OLD.id inside a trigger!).
	if stmt.Where != nil {
		if colName, eqVal, ok, err := e.tryExtractFTSRowIDEq(ctx, vt, stmt.Where, params); err == nil && ok && isRowIDPseudoCol(strings.ToLower(colName)) {
			if eqVal.IsNull() {
				e.setLastChanges(0)
				e.rootCoordinator().setLastChanges(0)
				return &QueryResult{LastID: e.rootCoordinator().getLastInsertID(), Affected: 0}, nil
			}
			nv := toNumericValue(eqVal)
			if nv.Kind() == KindInt64 {
				del, err := e.deleteFTSDocument(sh, nv.Int64())
				if err != nil {
					return nil, err
				}
				var aff int64
				if del {
					aff = 1
				}
				e.setLastChanges(aff)
				e.rootCoordinator().setLastChanges(aff)
				return &QueryResult{LastID: e.rootCoordinator().getLastInsertID(), Affected: aff}, nil
			}
		}
	}

	binding, slices, err := e.loadFTSTableRef(ctx, vt, e.effectiveSchemaName(), stmt.Alias, stmt.Where, params)
	if err != nil {
		return nil, err
	}
	bindings := []tableBinding{binding}

	var docIDs []int64
	for _, rs := range slices {
		if stmt.Where != nil {
			ec := &evalContext{
				ctx:      ctx,
				engine:   e,
				params:   params,
				bindings: bindings,
				row:      &evalRow{slices: []rowSlice{rs}},
			}
			wv, err := evalExpr(ec, stmt.Where)
			if err != nil {
				return nil, err
			}
			if !isTruthyWhere(wv) {
				continue
			}
		}
		docIDs = append(docIDs, rs.rowid)
	}

	var affected int64
	for _, docid := range docIDs {
		del, err := e.deleteFTSDocument(sh, docid)
		if err != nil {
			return nil, err
		}
		if del {
			affected++
		}
	}

	e.setLastChanges(affected)
	e.rootCoordinator().setLastChanges(affected)
	return &QueryResult{
		LastID:   e.rootCoordinator().getLastInsertID(),
		Affected: affected,
	}, nil
}

func (e *Engine) execUpdateFTS(ctx context.Context, vt *vtabSchema, stmt *UpdateStmt, params []NamedParam) (*QueryResult, error) {
	sh, err := e.getFTSShadowHandles(vt)
	if err != nil {
		return nil, err
	}

	type ftsAssign struct {
		isRowID bool
		colIdx  int
		expr    Expr
	}
	assigns := make([]ftsAssign, len(stmt.Assignments))
	for i, a := range stmt.Assignments {
		low := strings.ToLower(a.Column)
		if isRowIDPseudoCol(low) {
			assigns[i] = ftsAssign{isRowID: true, expr: a.Expr}
			continue
		}
		idx, ok := vt.ColIndex[low]
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrNoSuchColumn, a.Column)
		}
		assigns[i] = ftsAssign{colIdx: idx, expr: a.Expr}
	}

	binding, slices, err := e.loadFTSTableRef(ctx, vt, e.effectiveSchemaName(), stmt.Alias, stmt.Where, params)
	if err != nil {
		return nil, err
	}
	bindings := []tableBinding{binding}

	type pendingFTSUpdate struct {
		oldID   int64
		newID   int64
		newVals []Value
	}
	var updates []pendingFTSUpdate

	for _, rs := range slices {
		ec := &evalContext{
			ctx:      ctx,
			engine:   e,
			params:   params,
			bindings: bindings,
			row:      &evalRow{slices: []rowSlice{rs}},
		}
		if stmt.Where != nil {
			wv, err := evalExpr(ec, stmt.Where)
			if err != nil {
				return nil, err
			}
			if !isTruthyWhere(wv) {
				continue
			}
		}

		newID := rs.rowid
		newVals := make([]Value, len(vt.Columns))
		copy(newVals, rs.values)
		for _, asg := range assigns {
			v, err := evalExpr(ec, asg.expr)
			if err != nil {
				return nil, err
			}
			if asg.isRowID {
				nv := toNumericValue(v)
				if nv.Kind() != KindInt64 {
					return nil, fmt.Errorf("%w: datatype mismatch on %s.rowid", ErrConstraint, vt.Name)
				}
				newID = nv.Int64()
			} else {
				newVals[asg.colIdx] = v
			}
		}
		updates = append(updates, pendingFTSUpdate{oldID: rs.rowid, newID: newID, newVals: newVals})
	}

	nextPostID, err := e.nextAutoRowID(sh.postTS)
	if err != nil {
		return nil, err
	}

	for _, u := range updates {
		if u.newID != u.oldID {
			_, exists, err := e.pager.tableGet(sh.contentTS.RootPage, u.newID)
			if err != nil {
				return nil, err
			}
			if exists {
				return nil, fmt.Errorf("%w: UNIQUE constraint failed: %s.rowid", ErrConstraint, vt.Name)
			}
		}
		if _, err := e.deleteFTSDocument(sh, u.oldID); err != nil {
			return nil, err
		}
		if err := e.insertFTSDocument(vt, sh, u.newID, u.newVals, &nextPostID); err != nil {
			return nil, err
		}
	}

	affected := int64(len(updates))
	e.setLastChanges(affected)
	e.rootCoordinator().setLastChanges(affected)
	return &QueryResult{
		LastID:   e.rootCoordinator().getLastInsertID(),
		Affected: affected,
	}, nil
}

func (e *Engine) tryExtractFTSRowIDEq(ctx context.Context, vt *vtabSchema, expr Expr, params []NamedParam) (string, Value, bool, error) {
	bin, ok := expr.(*BinaryExpr)
	if !ok || bin.Op != OpEq {
		return "", Value{}, false, nil
	}
	check := func(colSide, valSide Expr) (string, Value, bool, error) {
		id, ok := colSide.(*IdentExpr)
		if !ok || !isRowIDPseudoCol(strings.ToLower(id.Name)) {
			return "", Value{}, false, nil
		}
		if id.Table != "" && !strings.EqualFold(id.Table, vt.Name) {
			return "", Value{}, false, nil
		}
		if exprReferencesTargetTable(valSide, vt.Name) {
			return "", Value{}, false, nil
		}
		ec := &evalContext{ctx: ctx, engine: e, params: params}
		v, err := evalExpr(ec, valSide)
		if err != nil {
			return "", Value{}, false, err
		}
		return id.Name, v, true, nil
	}
	if col, v, ok, err := check(bin.Left, bin.Right); ok || err != nil {
		return col, v, ok, err
	}
	return check(bin.Right, bin.Left)
}

func exprReferencesTargetTable(ex Expr, tblName string) bool {
	if ex == nil {
		return false
	}
	switch v := ex.(type) {
	case *IdentExpr:
		if strings.EqualFold(v.Table, "OLD") || strings.EqualFold(v.Table, "NEW") {
			return false
		}
		if v.Table != "" && !strings.EqualFold(v.Table, tblName) {
			return false
		}
		return true
	case *BinaryExpr:
		return exprReferencesTargetTable(v.Left, tblName) || exprReferencesTargetTable(v.Right, tblName)
	case *UnaryExpr:
		return exprReferencesTargetTable(v.Expr, tblName)
	default:
		return true
	}
}

// ============================================================================
// FTS5 Query Parser (AND, OR, NOT, "exact phrase", prefix*, col:term)
// ============================================================================

type ftsQueryKind int

const (
	ftsNodeTerm ftsQueryKind = iota
	ftsNodePrefix
	ftsNodePhrase
	ftsNodeNear
	ftsNodeAnd
	ftsNodeOr
	ftsNodeAndNot
	ftsNodeUnaryNot
)

type ftsQueryNode struct {
	kind      ftsQueryKind
	leafID    int
	colFilter int             // -1 for all indexed columns, >= 0 for specific column
	anchored  bool            // '^' initial-token anchor (pos == 0)
	term      string          // ftsNodeTerm or ftsNodePrefix
	phrase    []string        // ftsNodePhrase
	nearDist  int             // ftsNodeNear maximum intervening tokens (default 10)
	nearTerms []*ftsQueryNode // ftsNodeNear child term/prefix/phrase nodes
	left      *ftsQueryNode
	right     *ftsQueryNode
}

type ftsQueryLexItem struct {
	kind   string // "WORD", "QUOTE", "LP", "RP", "COLON", "COMMA", "CARET"
	val    string
	prefix bool
}

func lexFTSQuery(q string) ([]ftsQueryLexItem, error) {
	var items []ftsQueryLexItem
	i := 0
	n := len(q)

	for i < n {
		for i < n && unicode.IsSpace(rune(q[i])) {
			i++
		}
		if i >= n {
			break
		}
		switch q[i] {
		case '(':
			items = append(items, ftsQueryLexItem{kind: "LP", val: "("})
			i++
		case ')':
			items = append(items, ftsQueryLexItem{kind: "RP", val: ")"})
			i++
		case ':':
			items = append(items, ftsQueryLexItem{kind: "COLON", val: ":"})
			i++
		case ',':
			items = append(items, ftsQueryLexItem{kind: "COMMA", val: ","})
			i++
		case '^':
			items = append(items, ftsQueryLexItem{kind: "CARET", val: "^"})
			i++
		case '"':
			i++ // skip opening '"'
			var sb strings.Builder
			closed := false
			for i < n {
				if q[i] == '"' {
					if i+1 < n && q[i+1] == '"' {
						sb.WriteByte('"')
						i += 2
						continue
					}
					i++
					closed = true
					break
				}
				sb.WriteByte(q[i])
				i++
			}
			if !closed {
				return nil, fmt.Errorf("%w: unterminated double-quoted FTS phrase", ErrSyntax)
			}
			isPref := false
			if i < n && q[i] == '*' {
				isPref = true
				i++
			}
			items = append(items, ftsQueryLexItem{kind: "QUOTE", val: sb.String(), prefix: isPref})
		default:
			start := i
			for i < n && !unicode.IsSpace(rune(q[i])) && q[i] != '(' && q[i] != ')' && q[i] != ':' && q[i] != '"' && q[i] != ',' && q[i] != '^' {
				i++
			}
			raw := q[start:i]
			isPref := false
			if strings.HasSuffix(raw, "*") && len(raw) > 1 {
				isPref = true
				raw = strings.TrimSuffix(raw, "*")
			}
			items = append(items, ftsQueryLexItem{kind: "WORD", val: raw, prefix: isPref})
		}
	}
	return items, nil
}

type ftsQueryParser struct {
	items      []ftsQueryLexItem
	pos        int
	vt         *vtabSchema
	defaultCol int
	nextID     int
}

func parseFTSMatchQuery(vt *vtabSchema, queryText string, defaultCol int) (*ftsQueryNode, error) {
	items, err := lexFTSQuery(queryText)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("%w: FTS5 syntax error: empty MATCH query", ErrSyntax)
	}
	qp := &ftsQueryParser{
		items:      items,
		vt:         vt,
		defaultCol: defaultCol,
	}
	root, err := qp.parseOr(defaultCol)
	if err != nil {
		return nil, err
	}
	if qp.pos < len(qp.items) {
		return nil, fmt.Errorf("%w: unexpected FTS5 token %q", ErrSyntax, qp.items[qp.pos].val)
	}
	return root, nil
}

func (qp *ftsQueryParser) peek() (ftsQueryLexItem, bool) {
	if qp.pos >= len(qp.items) {
		return ftsQueryLexItem{}, false
	}
	return qp.items[qp.pos], true
}

func (qp *ftsQueryParser) isKeyword(kw string) bool {
	it, ok := qp.peek()
	return ok && it.kind == "WORD" && !it.prefix && it.val == kw
}

func (qp *ftsQueryParser) isKeywordFold(kw string) bool {
	it, ok := qp.peek()
	return ok && it.kind == "WORD" && !it.prefix && strings.EqualFold(it.val, kw)
}

func (qp *ftsQueryParser) allocLeafID() int {
	id := qp.nextID
	qp.nextID++
	return id
}

func (qp *ftsQueryParser) parseOr(colScope int) (*ftsQueryNode, error) {
	left, err := qp.parseAnd(colScope)
	if err != nil {
		return nil, err
	}
	for qp.isKeywordFold("OR") {
		qp.pos++
		right, err := qp.parseAnd(colScope)
		if err != nil {
			return nil, err
		}
		left = &ftsQueryNode{kind: ftsNodeOr, left: left, right: right, colFilter: colScope}
	}
	return left, nil
}

func (qp *ftsQueryParser) parseAnd(colScope int) (*ftsQueryNode, error) {
	left, err := qp.parseUnary(colScope)
	if err != nil {
		return nil, err
	}
	for {
		it, ok := qp.peek()
		if !ok || it.kind == "RP" || it.kind == "COMMA" || qp.isKeywordFold("OR") {
			break
		}
		if qp.isKeywordFold("AND") {
			qp.pos++
			if qp.isKeywordFold("NOT") {
				qp.pos++
				right, err := qp.parsePrimary(colScope)
				if err != nil {
					return nil, err
				}
				left = &ftsQueryNode{kind: ftsNodeAndNot, left: left, right: right, colFilter: colScope}
				continue
			}
			right, err := qp.parseUnary(colScope)
			if err != nil {
				return nil, err
			}
			left = &ftsQueryNode{kind: ftsNodeAnd, left: left, right: right, colFilter: colScope}
			continue
		}
		if qp.isKeywordFold("NOT") {
			qp.pos++
			right, err := qp.parsePrimary(colScope)
			if err != nil {
				return nil, err
			}
			left = &ftsQueryNode{kind: ftsNodeAndNot, left: left, right: right, colFilter: colScope}
			continue
		}
		// Implicit AND between adjacent terms/phrases/groups
		right, err := qp.parseUnary(colScope)
		if err != nil {
			return nil, err
		}
		left = &ftsQueryNode{kind: ftsNodeAnd, left: left, right: right, colFilter: colScope}
	}
	return left, nil
}

func (qp *ftsQueryParser) parseUnary(colScope int) (*ftsQueryNode, error) {
	if qp.isKeywordFold("NOT") {
		qp.pos++
		sub, err := qp.parsePrimary(colScope)
		if err != nil {
			return nil, err
		}
		return &ftsQueryNode{kind: ftsNodeUnaryNot, left: sub, colFilter: colScope}, nil
	}
	return qp.parsePrimary(colScope)
}

func (qp *ftsQueryParser) parseTermOrPhraseLeaf(colScope int, anchored bool, allocateLeafID bool) (*ftsQueryNode, error) {
	it, ok := qp.peek()
	if !ok {
		return nil, fmt.Errorf("%w: unexpected end of FTS5 query", ErrSyntax)
	}
	alloc := func() int {
		if allocateLeafID {
			return qp.allocLeafID()
		}
		return -1
	}

	if it.kind == "QUOTE" {
		if anchored && qp.pos+1 < len(qp.items) && qp.items[qp.pos+1].kind == "COLON" {
			return nil, fmt.Errorf("%w: fts5: syntax error near \":\"", ErrSyntax)
		}
		qp.pos++
		if it.prefix {
			pref := foldQueryPrefix(it.val, qp.vt.Tokenizer)
			return &ftsQueryNode{
				kind:      ftsNodePrefix,
				leafID:    alloc(),
				colFilter: colScope,
				anchored:  anchored,
				term:      pref,
			}, nil
		}
		toks := tokenizeFTS(it.val, qp.vt.Tokenizer)
		if len(toks) == 0 {
			return &ftsQueryNode{
				kind:      ftsNodeTerm,
				leafID:    alloc(),
				colFilter: colScope,
				anchored:  anchored,
				term:      "",
			}, nil
		}
		if len(toks) == 1 {
			return &ftsQueryNode{
				kind:      ftsNodeTerm,
				leafID:    alloc(),
				colFilter: colScope,
				anchored:  anchored,
				term:      toks[0].term,
			}, nil
		}
		phraseTerms := make([]string, len(toks))
		for i, t := range toks {
			phraseTerms[i] = t.term
		}
		return &ftsQueryNode{
			kind:      ftsNodePhrase,
			leafID:    alloc(),
			colFilter: colScope,
			anchored:  anchored,
			phrase:    phraseTerms,
		}, nil
	}

	if it.kind == "WORD" {
		if anchored && qp.pos+1 < len(qp.items) && qp.items[qp.pos+1].kind == "COLON" {
			return nil, fmt.Errorf("%w: fts5: syntax error near \":\"", ErrSyntax)
		}
		if strings.EqualFold(it.val, "AND") || strings.EqualFold(it.val, "OR") || strings.EqualFold(it.val, "NOT") {
			return nil, fmt.Errorf("%w: unexpected operator %s in FTS5 query", ErrSyntax, it.val)
		}
		qp.pos++
		if it.prefix {
			pref := foldQueryPrefix(it.val, qp.vt.Tokenizer)
			return &ftsQueryNode{
				kind:      ftsNodePrefix,
				leafID:    alloc(),
				colFilter: colScope,
				anchored:  anchored,
				term:      pref,
			}, nil
		}
		toks := tokenizeFTS(it.val, qp.vt.Tokenizer)
		if len(toks) == 0 {
			return &ftsQueryNode{
				kind:      ftsNodeTerm,
				leafID:    alloc(),
				colFilter: colScope,
				anchored:  anchored,
				term:      "",
			}, nil
		}
		if len(toks) == 1 {
			return &ftsQueryNode{
				kind:      ftsNodeTerm,
				leafID:    alloc(),
				colFilter: colScope,
				anchored:  anchored,
				term:      toks[0].term,
			}, nil
		}
		phraseTerms := make([]string, len(toks))
		for i, t := range toks {
			phraseTerms[i] = t.term
		}
		return &ftsQueryNode{
			kind:      ftsNodePhrase,
			leafID:    alloc(),
			colFilter: colScope,
			anchored:  anchored,
			phrase:    phraseTerms,
		}, nil
	}

	return nil, fmt.Errorf("%w: unexpected FTS5 token %q", ErrSyntax, it.val)
}

func (qp *ftsQueryParser) parseNear(colScope int) (*ftsQueryNode, error) {
	qp.pos += 2 // consume "NEAR" and "("
	nearDist := 10
	var children []*ftsQueryNode

	for {
		it, ok := qp.peek()
		if !ok {
			return nil, fmt.Errorf("%w: unterminated NEAR(...) in FTS5 query", ErrSyntax)
		}
		if it.kind == "COMMA" || it.kind == "RP" {
			break
		}
		anchored := false
		if it.kind == "CARET" {
			qp.pos++
			anchored = true
		}
		child, err := qp.parseTermOrPhraseLeaf(colScope, anchored, false)
		if err != nil {
			return nil, err
		}
		children = append(children, child)
	}

	if len(children) < 2 {
		return nil, fmt.Errorf("%w: FTS5 NEAR(...) requires at least 2 phrases", ErrSyntax)
	}

	if it, ok := qp.peek(); ok && it.kind == "COMMA" {
		qp.pos++ // consume ","
		distTok, ok := qp.peek()
		if !ok || distTok.kind != "WORD" || distTok.prefix {
			return nil, fmt.Errorf("%w: expected integer distance after ',' in FTS5 NEAR(...)", ErrSyntax)
		}
		d, err := strconv.Atoi(distTok.val)
		if err != nil || d < 0 {
			return nil, fmt.Errorf("%w: invalid NEAR distance %q in FTS5 query", ErrSyntax, distTok.val)
		}
		nearDist = d
		qp.pos++
	}

	rp, ok := qp.peek()
	if !ok || rp.kind != "RP" {
		return nil, fmt.Errorf("%w: missing ')' after FTS5 NEAR(...)", ErrSyntax)
	}
	qp.pos++

	return &ftsQueryNode{
		kind:      ftsNodeNear,
		leafID:    qp.allocLeafID(),
		colFilter: colScope,
		nearDist:  nearDist,
		nearTerms: children,
	}, nil
}

func (qp *ftsQueryParser) parsePrimary(colScope int) (*ftsQueryNode, error) {
	it, ok := qp.peek()
	if !ok {
		return nil, fmt.Errorf("%w: unexpected end of FTS5 query", ErrSyntax)
	}

	// Proximity operator: NEAR(q1 q2 ... [, N])
	if it.kind == "WORD" && !it.prefix && it.val == "NEAR" && qp.pos+1 < len(qp.items) && qp.items[qp.pos+1].kind == "LP" {
		return qp.parseNear(colScope)
	}

	// Column-scoped filter: colName:<primary>
	if (it.kind == "WORD" || it.kind == "QUOTE") && !it.prefix && qp.pos+1 < len(qp.items) && qp.items[qp.pos+1].kind == "COLON" {
		colName := it.val
		cidx, exists := qp.vt.ColIndex[strings.ToLower(colName)]
		if !exists {
			return nil, fmt.Errorf("%w: no such column in %s: %s", ErrNoSuchColumn, qp.vt.Name, colName)
		}
		qp.pos += 2 // consume colName and ':'
		return qp.parsePrimary(cidx)
	}

	if it.kind == "LP" {
		qp.pos++
		inner, err := qp.parseOr(colScope)
		if err != nil {
			return nil, err
		}
		rp, ok := qp.peek()
		if !ok || rp.kind != "RP" {
			return nil, fmt.Errorf("%w: missing ')' in FTS5 query", ErrSyntax)
		}
		qp.pos++
		return inner, nil
	}

	if it.kind == "CARET" {
		qp.pos++
		return qp.parseTermOrPhraseLeaf(colScope, true, true)
	}

	return qp.parseTermOrPhraseLeaf(colScope, false, true)
}

// ============================================================================
// B-Tree Inverted Index Prefix Scan, Query Execution & Okapi BM25 Ranking
// ============================================================================

// indexLookupStringPrefix scans all index entries whose leading TEXT column begins with prefix in O(log N + K).
func (p *pager) indexLookupStringPrefix(rootPg uint32, prefix string, fn func(keys []Value, rowid int64) (bool, error)) error {
	minVal := TextValue(prefix)
	visited := make(map[uint32]bool)

	var search func(pgno uint32) (bool, error)
	search = func(pgno uint32) (bool, error) {
		if visited[pgno] {
			return false, fmt.Errorf("%w: cycle in index b-tree at page %d", ErrCorruptPage, pgno)
		}
		visited[pgno] = true
		pg, err := p.parseBTreePage(pgno, true)
		if err != nil {
			return false, err
		}
		switch pg.pageType {
		case PageTypeLeafIndex:
			start := sort.Search(len(pg.indexLeaf), func(i int) bool {
				return CompareValues(pg.indexLeaf[i].keys[0], minVal) >= 0
			})
			for i := start; i < len(pg.indexLeaf); i++ {
				k := pg.indexLeaf[i].keys
				if k[0].Kind() != KindText || !strings.HasPrefix(k[0].AsString(), prefix) {
					break
				}
				rowid := k[len(k)-1].Int64()
				cont, err := fn(k, rowid)
				if err != nil || !cont {
					return cont, err
				}
			}
			return true, nil

		case PageTypeInteriorIndex:
			start := sort.Search(len(pg.indexInterior), func(i int) bool {
				return CompareValues(pg.indexInterior[i].entry.keys[0], minVal) >= 0
			})
			for i := start; i < len(pg.indexInterior); i++ {
				cell := pg.indexInterior[i]
				cont, err := search(cell.leftChild)
				if err != nil || !cont {
					return cont, err
				}
				k := cell.entry.keys
				if k[0].Kind() != KindText || !strings.HasPrefix(k[0].AsString(), prefix) {
					return true, nil
				}
				rowid := k[len(k)-1].Int64()
				cont, err = fn(k, rowid)
				if err != nil || !cont {
					return cont, err
				}
			}
			return search(pg.rightChild)

		default:
			return false, fmt.Errorf("%w: unexpected page type 0x%02x in index prefix lookup", ErrCorruptPage, pg.pageType)
		}
	}

	_, err := search(rootPg)
	return err
}

type ftsPostingHit struct {
	docid int64
	col   int
	pos   int
}

func (e *Engine) lookupExactTermPostings(sh *ftsShadowHandles, term string, colFilter int) ([]ftsPostingHit, error) {
	if term == "" {
		return nil, nil
	}
	var postIDs []int64
	err := e.pager.indexLookupEqual(sh.termIdx.RootPage, []Value{TextValue(term)}, sh.termIdx.Desc, func(_ []Value, pid int64) (bool, error) {
		postIDs = append(postIDs, pid)
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	return e.resolvePostingHits(sh, postIDs, colFilter)
}

func (e *Engine) lookupPrefixPostings(sh *ftsShadowHandles, prefix string, colFilter int) ([]ftsPostingHit, error) {
	if prefix == "" {
		return nil, nil
	}
	var postIDs []int64
	err := e.pager.indexLookupStringPrefix(sh.termIdx.RootPage, prefix, func(_ []Value, pid int64) (bool, error) {
		postIDs = append(postIDs, pid)
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	return e.resolvePostingHits(sh, postIDs, colFilter)
}

func (e *Engine) resolvePostingHits(sh *ftsShadowHandles, postIDs []int64, colFilter int) ([]ftsPostingHit, error) {
	hits := make([]ftsPostingHit, 0, len(postIDs))
	for _, pid := range postIDs {
		payload, ok, err := e.pager.tableGet(sh.postTS.RootPage, pid)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		vals, err := decodeTableRow(sh.postTS, pid, payload)
		if err != nil {
			return nil, err
		}
		if len(vals) < 5 {
			continue
		}
		col := int(vals[3].Int64())
		if colFilter >= 0 && col != colFilter {
			continue
		}
		hits = append(hits, ftsPostingHit{
			docid: vals[2].Int64(),
			col:   col,
			pos:   int(vals[4].Int64()),
		})
	}
	return hits, nil
}

func (e *Engine) evalFTSNodeDocs(
	vt *vtabSchema,
	sh *ftsShadowHandles,
	node *ftsQueryNode,
	stats *ftsCorpusStats,
	allDocsCache *map[int64]bool,
) (map[int64]bool, error) {
	numCols := len(vt.Columns)

	switch node.kind {
	case ftsNodeTerm:
		if node.colFilter >= 0 && node.colFilter < numCols && vt.Columns[node.colFilter].Unindexed {
			stats.leafDocFreq[node.leafID] = 0
			stats.leafTF[node.leafID] = map[int64][]int{}
			return map[int64]bool{}, nil
		}
		hits, err := e.lookupExactTermPostings(sh, node.term, node.colFilter)
		if err != nil {
			return nil, err
		}
		docs := make(map[int64]bool)
		tfMap := make(map[int64][]int)
		for _, h := range hits {
			if h.col >= 0 && h.col < numCols && vt.Columns[h.col].Unindexed {
				continue
			}
			if node.anchored && h.pos != 0 {
				continue
			}
			docs[h.docid] = true
			if tfMap[h.docid] == nil {
				tfMap[h.docid] = make([]int, numCols)
			}
			if h.col >= 0 && h.col < numCols {
				tfMap[h.docid][h.col]++
			}
		}
		stats.leafDocFreq[node.leafID] = int64(len(docs))
		stats.leafTF[node.leafID] = tfMap
		return docs, nil

	case ftsNodePrefix:
		if node.colFilter >= 0 && node.colFilter < numCols && vt.Columns[node.colFilter].Unindexed {
			stats.leafDocFreq[node.leafID] = 0
			stats.leafTF[node.leafID] = map[int64][]int{}
			return map[int64]bool{}, nil
		}
		hits, err := e.lookupPrefixPostings(sh, node.term, node.colFilter)
		if err != nil {
			return nil, err
		}
		docs := make(map[int64]bool)
		tfMap := make(map[int64][]int)
		for _, h := range hits {
			if h.col >= 0 && h.col < numCols && vt.Columns[h.col].Unindexed {
				continue
			}
			if node.anchored && h.pos != 0 {
				continue
			}
			docs[h.docid] = true
			if tfMap[h.docid] == nil {
				tfMap[h.docid] = make([]int, numCols)
			}
			if h.col >= 0 && h.col < numCols {
				tfMap[h.docid][h.col]++
			}
		}
		stats.leafDocFreq[node.leafID] = int64(len(docs))
		stats.leafTF[node.leafID] = tfMap
		return docs, nil

	case ftsNodePhrase:
		if len(node.phrase) == 0 || (node.colFilter >= 0 && node.colFilter < numCols && vt.Columns[node.colFilter].Unindexed) {
			stats.leafDocFreq[node.leafID] = 0
			stats.leafTF[node.leafID] = map[int64][]int{}
			return map[int64]bool{}, nil
		}
		// Fetch postings for each phrase token and intersect candidate docids first.
		type docColPos struct {
			docid int64
			col   int
			pos   int
		}
		perTerm := make([][]ftsPostingHit, len(node.phrase))
		var candDocs map[int64]bool
		for ti, term := range node.phrase {
			hits, err := e.lookupExactTermPostings(sh, term, node.colFilter)
			if err != nil {
				return nil, err
			}
			if len(hits) == 0 {
				stats.leafDocFreq[node.leafID] = 0
				stats.leafTF[node.leafID] = map[int64][]int{}
				return map[int64]bool{}, nil
			}
			perTerm[ti] = hits
			termDocs := make(map[int64]bool)
			for _, h := range hits {
				if h.col >= 0 && h.col < numCols && vt.Columns[h.col].Unindexed {
					continue
				}
				if ti == 0 && node.anchored && h.pos != 0 {
					continue
				}
				if ti == 0 || candDocs[h.docid] {
					termDocs[h.docid] = true
				}
			}
			candDocs = termDocs
			if len(candDocs) == 0 {
				stats.leafDocFreq[node.leafID] = 0
				stats.leafTF[node.leafID] = map[int64][]int{}
				return map[int64]bool{}, nil
			}
		}

		// Verify consecutive token positions (col, pos + ti) in candidate documents.
		posSets := make([]map[docColPos]bool, len(node.phrase))
		for ti := 1; ti < len(node.phrase); ti++ {
			pset := make(map[docColPos]bool)
			for _, h := range perTerm[ti] {
				if candDocs[h.docid] {
					pset[docColPos{docid: h.docid, col: h.col, pos: h.pos}] = true
				}
			}
			posSets[ti] = pset
		}

		docs := make(map[int64]bool)
		tfMap := make(map[int64][]int)
		for _, h0 := range perTerm[0] {
			if !candDocs[h0.docid] {
				continue
			}
			if h0.col >= 0 && h0.col < numCols && vt.Columns[h0.col].Unindexed {
				continue
			}
			if node.anchored && h0.pos != 0 {
				continue
			}
			fullMatch := true
			for ti := 1; ti < len(node.phrase); ti++ {
				if !posSets[ti][docColPos{docid: h0.docid, col: h0.col, pos: h0.pos + ti}] {
					fullMatch = false
					break
				}
			}
			if fullMatch {
				docs[h0.docid] = true
				if tfMap[h0.docid] == nil {
					tfMap[h0.docid] = make([]int, numCols)
				}
				if h0.col >= 0 && h0.col < numCols {
					tfMap[h0.docid][h0.col]++
				}
			}
		}
		stats.leafDocFreq[node.leafID] = int64(len(docs))
		stats.leafTF[node.leafID] = tfMap
		return docs, nil

	case ftsNodeNear:
		if len(node.nearTerms) == 0 || (node.colFilter >= 0 && node.colFilter < numCols && vt.Columns[node.colFilter].Unindexed) {
			stats.leafDocFreq[node.leafID] = 0
			stats.leafTF[node.leafID] = map[int64][]int{}
			return map[int64]bool{}, nil
		}
		perChild := make([]map[ftsDocColKey][]ftsTokenSpan, len(node.nearTerms))
		var candKeys map[ftsDocColKey]bool
		for ci, child := range node.nearTerms {
			effCol := node.colFilter
			if child.colFilter >= 0 {
				effCol = child.colFilter
			}
			m, err := e.collectFTSSpansByDocCol(vt, sh, child, effCol)
			if err != nil {
				return nil, err
			}
			if len(m) == 0 {
				stats.leafDocFreq[node.leafID] = 0
				stats.leafTF[node.leafID] = map[int64][]int{}
				return map[int64]bool{}, nil
			}
			perChild[ci] = m
			nextCand := make(map[ftsDocColKey]bool, len(m))
			for k := range m {
				if ci == 0 || candKeys[k] {
					nextCand[k] = true
				}
			}
			candKeys = nextCand
			if len(candKeys) == 0 {
				stats.leafDocFreq[node.leafID] = 0
				stats.leafTF[node.leafID] = map[int64][]int{}
				return map[int64]bool{}, nil
			}
		}
		docs := make(map[int64]bool)
		tfMap := make(map[int64][]int)
		spansSlice := make([][]ftsTokenSpan, len(node.nearTerms))
		for k := range candKeys {
			for ci := range node.nearTerms {
				spansSlice[ci] = perChild[ci][k]
			}
			cnt := countNearClumpMatches(spansSlice, node.nearDist)
			if cnt > 0 {
				docs[k.docid] = true
				if tfMap[k.docid] == nil {
					tfMap[k.docid] = make([]int, numCols)
				}
				if k.col >= 0 && k.col < numCols {
					tfMap[k.docid][k.col] += cnt
				}
			}
		}
		stats.leafDocFreq[node.leafID] = int64(len(docs))
		stats.leafTF[node.leafID] = tfMap
		return docs, nil

	case ftsNodeAnd:
		ld, err := e.evalFTSNodeDocs(vt, sh, node.left, stats, allDocsCache)
		if err != nil {
			return nil, err
		}
		rd, err := e.evalFTSNodeDocs(vt, sh, node.right, stats, allDocsCache)
		if err != nil {
			return nil, err
		}
		out := make(map[int64]bool)
		for id := range ld {
			if rd[id] {
				out[id] = true
			}
		}
		return out, nil

	case ftsNodeOr:
		ld, err := e.evalFTSNodeDocs(vt, sh, node.left, stats, allDocsCache)
		if err != nil {
			return nil, err
		}
		rd, err := e.evalFTSNodeDocs(vt, sh, node.right, stats, allDocsCache)
		if err != nil {
			return nil, err
		}
		out := make(map[int64]bool, len(ld)+len(rd))
		for id := range ld {
			out[id] = true
		}
		for id := range rd {
			out[id] = true
		}
		return out, nil

	case ftsNodeAndNot:
		ld, err := e.evalFTSNodeDocs(vt, sh, node.left, stats, allDocsCache)
		if err != nil {
			return nil, err
		}
		negStats := &ftsCorpusStats{
			leafDocFreq: make(map[int]int64),
			leafTF:      make(map[int]map[int64][]int),
		}
		rd, err := e.evalFTSNodeDocs(vt, sh, node.right, negStats, allDocsCache)
		if err != nil {
			return nil, err
		}
		out := make(map[int64]bool, len(ld))
		for id := range ld {
			if !rd[id] {
				out[id] = true
			}
		}
		return out, nil

	case ftsNodeUnaryNot:
		negStats := &ftsCorpusStats{
			leafDocFreq: make(map[int]int64),
			leafTF:      make(map[int]map[int64][]int),
		}
		sub, err := e.evalFTSNodeDocs(vt, sh, node.left, negStats, allDocsCache)
		if err != nil {
			return nil, err
		}
		if *allDocsCache == nil {
			all := make(map[int64]bool)
			err := e.pager.tableScan(sh.contentTS.RootPage, func(rowid int64, _ []byte) (bool, error) {
				all[rowid] = true
				return true, nil
			})
			if err != nil {
				return nil, err
			}
			*allDocsCache = all
		}
		out := make(map[int64]bool)
		for id := range *allDocsCache {
			if !sub[id] {
				out[id] = true
			}
		}
		return out, nil
	}
	return map[int64]bool{}, nil
}

func (e *Engine) loadFTSCorpusStats(vt *vtabSchema, sh *ftsShadowHandles) (*ftsCorpusStats, error) {
	numCols := len(vt.Columns)
	stats := &ftsCorpusStats{
		avgColLen:   make([]float64, numCols),
		docColLens:  make(map[int64][]int),
		leafDocFreq: make(map[int]int64),
		leafTF:      make(map[int]map[int64][]int),
	}
	colSums := make([]int64, numCols)

	err := e.pager.tableScan(sh.doclenTS.RootPage, func(rowid int64, payload []byte) (bool, error) {
		vals, err := decodeTableRow(sh.doclenTS, rowid, payload)
		if err != nil {
			return false, err
		}
		stats.totalDocs++
		lens := make([]int, numCols)
		if len(vals) >= 3 && !vals[2].IsNull() {
			parts := strings.Split(vals[2].AsString(), ",")
			for i := 0; i < numCols && i < len(parts); i++ {
				if n, err := strconv.Atoi(parts[i]); err == nil {
					lens[i] = n
					colSums[i] += int64(n)
				}
			}
		}
		stats.docColLens[rowid] = lens
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	if stats.totalDocs > 0 {
		for i := 0; i < numCols; i++ {
			avg := float64(colSums[i]) / float64(stats.totalDocs)
			if avg <= 0 {
				avg = 1.0
			}
			stats.avgColLen[i] = avg
		}
	} else {
		for i := 0; i < numCols; i++ {
			stats.avgColLen[i] = 1.0
		}
	}
	return stats, nil
}

// computeFTSBM25 computes Okapi BM25 (k1 = 1.2, b = 0.75) multiplied by -1.0 (more negative = better match).
func computeFTSBM25(meta *ftsRowMeta, weights []float64) float64 {
	if meta == nil || meta.query == nil || meta.stats == nil || meta.stats.totalDocs == 0 {
		return 0.0
	}
	const (
		k1 = 1.2
		b  = 0.75
	)
	numCols := len(meta.vtab.Columns)
	docLens := meta.stats.docColLens[meta.docid]

	var positiveLeaves []*ftsQueryNode
	var collectPos func(n *ftsQueryNode)
	collectPos = func(n *ftsQueryNode) {
		if n == nil {
			return
		}
		switch n.kind {
		case ftsNodeTerm, ftsNodePrefix, ftsNodePhrase, ftsNodeNear:
			positiveLeaves = append(positiveLeaves, n)
		case ftsNodeAnd, ftsNodeOr:
			collectPos(n.left)
			collectPos(n.right)
		case ftsNodeAndNot:
			collectPos(n.left)
		case ftsNodeUnaryNot:
			// Negated clauses do not contribute positive BM25 score.
		}
	}
	collectPos(meta.query)

	N := float64(meta.stats.totalDocs)
	totalScore := 0.0

	for _, leaf := range positiveLeaves {
		tfsByDoc := meta.stats.leafTF[leaf.leafID]
		if tfsByDoc == nil {
			continue
		}
		colTFs := tfsByDoc[meta.docid]
		if len(colTFs) == 0 {
			continue
		}
		df := float64(meta.stats.leafDocFreq[leaf.leafID])
		idf := math.Log(1.0 + (N-df+0.5)/(df+0.5))

		for c := 0; c < numCols && c < len(colTFs); c++ {
			tf := float64(colTFs[c])
			if tf <= 0 {
				continue
			}
			w := 1.0
			if c < len(weights) {
				w = weights[c]
			}
			if w == 0 {
				continue
			}
			dl := 1.0
			if c < len(docLens) {
				dl = float64(docLens[c])
			}
			avgDL := 1.0
			if c < len(meta.stats.avgColLen) && meta.stats.avgColLen[c] > 0 {
				avgDL = meta.stats.avgColLen[c]
			}
			normTF := (tf * (k1 + 1.0)) / (tf + k1*(1.0-b+b*(dl/avgDL)))
			totalScore += idf * w * normTF
		}
	}

	if totalScore == 0 {
		return 0.0
	}
	return -totalScore
}

// extractFTSMatchForRef inspects a WHERE predicate (including across JOINs) to find an FTS MATCH
// or table-equality constraint targeting vt (as vt.Name or alias).
func (e *Engine) extractFTSMatchForRef(
	ctx context.Context,
	vt *vtabSchema,
	alias string,
	where Expr,
	params []NamedParam,
) (queryStr string, colScope int, found bool, err error) {
	qStr, scope, _, ok, err := e.extractFTSMatchForRefWithConj(ctx, vt, alias, where, params)
	return qStr, scope, ok, err
}

func (e *Engine) extractFTSMatchForRefWithConj(
	ctx context.Context,
	vt *vtabSchema,
	alias string,
	where Expr,
	params []NamedParam,
) (queryStr string, colScope int, pushedConj Expr, found bool, err error) {
	if where == nil {
		return "", -1, nil, false, nil
	}

	effName := vt.Name
	if alias != "" {
		effName = alias
	}

	matchesRef := func(tbl string) bool {
		return strings.EqualFold(tbl, effName) || (alias == "" && strings.EqualFold(tbl, vt.Name))
	}

	conjuncts := splitConjunctsFTS(where)
	for _, conj := range conjuncts {
		switch ex := conj.(type) {
		case *MatchExpr:
			if ex.Not {
				continue
			}
			id, ok := ex.Expr.(*IdentExpr)
			if !ok {
				continue
			}
			targetCol := -1
			matched := false
			if id.Table == "" {
				if matchesRef(id.Name) {
					matched = true
				} else if cidx, ok := vt.ColIndex[strings.ToLower(id.Name)]; ok {
					matched = true
					targetCol = cidx
				}
			} else if matchesRef(id.Table) {
				if strings.EqualFold(id.Name, vt.Name) || strings.EqualFold(id.Name, effName) {
					matched = true
				} else if cidx, ok := vt.ColIndex[strings.ToLower(id.Name)]; ok {
					matched = true
					targetCol = cidx
				}
			}
			if !matched {
				continue
			}
			ec := &evalContext{ctx: ctx, engine: e, params: params}
			qv, qerr := evalExpr(ec, ex.Pattern)
			if qerr != nil {
				return "", -1, nil, false, qerr
			}
			if qv.IsNull() {
				return "", targetCol, conj, true, nil
			}
			return qv.AsString(), targetCol, conj, true, nil

		case *BinaryExpr:
			if ex.Op != OpEq {
				continue
			}
			// FTS5 shorthand: WHERE <vtab> = 'query'
			if id, ok := ex.Left.(*IdentExpr); ok && id.Table == "" && matchesRef(id.Name) {
				if _, isCol := vt.ColIndex[strings.ToLower(id.Name)]; !isCol {
					ec := &evalContext{ctx: ctx, engine: e, params: params}
					qv, qerr := evalExpr(ec, ex.Right)
					if qerr == nil && !qv.IsNull() {
						return qv.AsString(), -1, conj, true, nil
					}
				}
			}
		}
	}
	return "", -1, nil, false, nil
}

func (e *Engine) tryExtractFTSRowIDEqConj(
	ctx context.Context,
	vt *vtabSchema,
	alias string,
	where Expr,
	params []NamedParam,
) (exactID int64, impossible bool, hasExact bool, err error) {
	if where == nil {
		return 0, false, false, nil
	}
	effName := vt.Name
	if alias != "" {
		effName = alias
	}
	matchesRef := func(tbl string) bool {
		return strings.EqualFold(tbl, effName) || (alias == "" && strings.EqualFold(tbl, vt.Name))
	}

	checkSide := func(colSide, valSide Expr) (int64, bool, bool, bool, error) {
		id, ok := colSide.(*IdentExpr)
		if !ok || !isRowIDPseudoCol(strings.ToLower(id.Name)) {
			return 0, false, false, false, nil
		}
		if _, shadowed := vt.ColIndex[strings.ToLower(id.Name)]; shadowed {
			return 0, false, false, false, nil
		}
		if id.Table != "" && !matchesRef(id.Table) {
			return 0, false, false, false, nil
		}
		if exprReferencesIdentCtx(ctx, valSide) {
			return 0, false, false, false, nil
		}
		ec := &evalContext{ctx: ctx, engine: e, params: params}
		v, evErr := evalExpr(ec, valSide)
		if evErr != nil {
			return 0, false, false, false, evErr
		}
		if v.IsNull() {
			return 0, true, false, true, nil
		}
		switch v.Kind() {
		case KindInt64:
			return v.Int64(), false, true, true, nil
		case KindFloat64:
			f := v.Float64()
			iv := int64(f)
			if float64(iv) == f {
				return iv, false, true, true, nil
			}
			return 0, true, false, true, nil
		default:
			return 0, false, false, false, nil
		}
	}

	for _, conj := range splitConjunctsFTS(where) {
		bin, ok := conj.(*BinaryExpr)
		if !ok || bin.Op != OpEq {
			continue
		}
		if idVal, imp, okID, matched, cErr := checkSide(bin.Left, bin.Right); cErr != nil {
			return 0, false, false, cErr
		} else if matched {
			if imp {
				return 0, true, false, nil
			}
			if okID {
				if hasExact && exactID != idVal {
					return 0, true, false, nil
				}
				exactID = idVal
				hasExact = true
			}
			continue
		}
		if idVal, imp, okID, matched, cErr := checkSide(bin.Right, bin.Left); cErr != nil {
			return 0, false, false, cErr
		} else if matched {
			if imp {
				return 0, true, false, nil
			}
			if okID {
				if hasExact && exactID != idVal {
					return 0, true, false, nil
				}
				exactID = idVal
				hasExact = true
			}
		}
	}
	return exactID, false, hasExact, nil
}

func splitConjunctsFTS(ex Expr) []Expr {
	if bin, ok := ex.(*BinaryExpr); ok && bin.Op == OpAnd {
		out := splitConjunctsFTS(bin.Left)
		out = append(out, splitConjunctsFTS(bin.Right)...)
		return out
	}
	return []Expr{ex}
}

func (e *Engine) loadFTSTableRef(
	ctx context.Context,
	vt *vtabSchema,
	schemaName string,
	alias string,
	where Expr,
	params []NamedParam,
) (tableBinding, []rowSlice, error) {
	b, slices, _, err := e.loadFTSTableRefWithConj(ctx, vt, schemaName, alias, where, params)
	return b, slices, err
}

func (e *Engine) loadFTSTableRefForSelect(
	ctx context.Context,
	vt *vtabSchema,
	schemaName string,
	alias string,
	singleWhere Expr,
	ftsPred Expr,
	params []NamedParam,
	cteScope map[string]*materializedCTE,
) (tableBinding, []rowSlice, error) {
	b, rawSlices, pushedMatchConj, err := e.loadFTSTableRefWithConj(ctx, vt, schemaName, alias, ftsPred, params)
	if err != nil || singleWhere == nil || len(rawSlices) == 0 {
		return b, rawSlices, err
	}

	var residualConjs []Expr
	for _, c := range splitConjunctsFTS(singleWhere) {
		if pushedMatchConj != nil && c == pushedMatchConj {
			continue
		}
		residualConjs = append(residualConjs, c)
	}
	residualWhere := combineConjunctSlice(residualConjs)
	if residualWhere == nil {
		return b, rawSlices, nil
	}

	filterEC := &evalContext{
		ctx:      ctx,
		engine:   e,
		params:   params,
		bindings: []tableBinding{b},
		cteScope: cteScope,
	}
	filtered := make([]rowSlice, 0, len(rawSlices))
	for _, rs := range rawSlices {
		filterEC.row = &evalRow{slices: []rowSlice{rs}}
		v, err := evalExpr(filterEC, residualWhere)
		if err != nil {
			return tableBinding{}, nil, err
		}
		if isTruthyWhere(v) {
			filtered = append(filtered, rs)
		}
	}
	return b, filtered, nil
}

func (e *Engine) loadFTSTableRefWithConj(
	ctx context.Context,
	vt *vtabSchema,
	schemaName string,
	alias string,
	where Expr,
	params []NamedParam,
) (tableBinding, []rowSlice, Expr, error) {
	sh, err := e.getFTSShadowHandles(vt)
	if err != nil {
		return tableBinding{}, nil, nil, err
	}

	b := tableBinding{
		schemaName: schemaName,
		tableName:  vt.Name,
		alias:      alias,
		colNames:   vt.ColNames,
		colIndex:   vt.ColIndex,
		isFTS:      true,
	}

	qStr, colScope, pushedConj, hasMatch, err := e.extractFTSMatchForRefWithConj(ctx, vt, alias, where, params)
	if err != nil {
		return tableBinding{}, nil, nil, err
	}

	if hasMatch {
		if strings.TrimSpace(qStr) == "" {
			return b, nil, pushedConj, nil
		}
		qNode, err := parseFTSMatchQuery(vt, qStr, colScope)
		if err != nil {
			return tableBinding{}, nil, nil, err
		}
		stats, err := e.loadFTSCorpusStats(vt, sh)
		if err != nil {
			return tableBinding{}, nil, nil, err
		}
		var allDocs map[int64]bool
		docSet, err := e.evalFTSNodeDocs(vt, sh, qNode, stats, &allDocs)
		if err != nil {
			return tableBinding{}, nil, nil, err
		}
		if len(docSet) == 0 {
			return b, nil, pushedConj, nil
		}

		docIDs := make([]int64, 0, len(docSet))
		for id := range docSet {
			docIDs = append(docIDs, id)
		}
		sort.Slice(docIDs, func(i, j int) bool { return docIDs[i] < docIDs[j] })

		slices := make([]rowSlice, 0, len(docIDs))
		for _, docid := range docIDs {
			payload, ok, err := e.pager.tableGet(sh.contentTS.RootPage, docid)
			if err != nil {
				return tableBinding{}, nil, nil, err
			}
			if !ok {
				continue
			}
			decoded, err := decodeTableRow(sh.contentTS, docid, payload)
			if err != nil {
				return tableBinding{}, nil, nil, err
			}
			vals := make([]Value, len(vt.Columns))
			colStrs := make([]string, len(vt.Columns))
			for i := range vt.Columns {
				if 1+i < len(decoded) {
					vals[i] = decoded[1+i]
					if !vals[i].IsNull() {
						colStrs[i] = vals[i].AsString()
					}
				} else {
					vals[i] = NullValue()
				}
			}
			meta := &ftsRowMeta{
				vtab:    vt,
				docid:   docid,
				colVals: colStrs,
				query:   qNode,
				stats:   stats,
			}
			meta.bm25 = computeFTSBM25(meta, nil)
			slices = append(slices, rowSlice{
				rowid:    docid,
				hasRowID: true,
				values:   vals,
				fts:      meta,
			})
		}
		return b, slices, pushedConj, nil
	}

	// Fast O(log N) point lookup on <vtab>_content when rowid = <const> is present.
	if exactID, impossible, hasExact, rErr := e.tryExtractFTSRowIDEqConj(ctx, vt, alias, where, params); rErr != nil {
		return tableBinding{}, nil, nil, rErr
	} else if impossible {
		return b, nil, nil, nil
	} else if hasExact {
		payload, ok, err := e.pager.tableGet(sh.contentTS.RootPage, exactID)
		if err != nil || !ok {
			return b, nil, nil, err
		}
		decoded, err := decodeTableRow(sh.contentTS, exactID, payload)
		if err != nil {
			return tableBinding{}, nil, nil, err
		}
		vals := make([]Value, len(vt.Columns))
		colStrs := make([]string, len(vt.Columns))
		for i := range vt.Columns {
			if 1+i < len(decoded) {
				vals[i] = decoded[1+i]
				if !vals[i].IsNull() {
					colStrs[i] = vals[i].AsString()
				}
			} else {
				vals[i] = NullValue()
			}
		}
		meta := &ftsRowMeta{
			vtab:    vt,
			docid:   exactID,
			colVals: colStrs,
		}
		return b, []rowSlice{{
			rowid:    exactID,
			hasRowID: true,
			values:   vals,
			fts:      meta,
		}}, nil, nil
	}

	// Full virtual table scan when no top-level MATCH or rowid=? pushdown applies.
	var slices []rowSlice
	err = e.pager.tableScan(sh.contentTS.RootPage, func(docid int64, payload []byte) (bool, error) {
		decoded, err := decodeTableRow(sh.contentTS, docid, payload)
		if err != nil {
			return false, err
		}
		vals := make([]Value, len(vt.Columns))
		colStrs := make([]string, len(vt.Columns))
		for i := range vt.Columns {
			if 1+i < len(decoded) {
				vals[i] = decoded[1+i]
				if !vals[i].IsNull() {
					colStrs[i] = vals[i].AsString()
				}
			} else {
				vals[i] = NullValue()
			}
		}
		meta := &ftsRowMeta{
			vtab:    vt,
			docid:   docid,
			colVals: colStrs,
		}
		slices = append(slices, rowSlice{
			rowid:    docid,
			hasRowID: true,
			values:   vals,
			fts:      meta,
		})
		return true, nil
	})
	if err != nil {
		return tableBinding{}, nil, nil, err
	}
	return b, slices, nil, nil
}

// ============================================================================
// Runtime MATCH Expression Evaluator & Auxiliary FTS Functions
// ============================================================================

func evalMatchExpr(ec *evalContext, m *MatchExpr) (Value, error) {
	if matched, handled, err := evalRTreeGeometryMatchExpr(ec, m); handled || err != nil {
		return matched, err
	}
	qv, err := evalExpr(ec, m.Pattern)
	if err != nil {
		return Value{}, err
	}
	if qv.IsNull() {
		return IntValue(0), nil
	}
	qStr := qv.AsString()
	if strings.TrimSpace(qStr) == "" {
		return IntValue(0), nil
	}

	// Check if m.Expr targets an FTS virtual table binding in the current row.
	if id, ok := m.Expr.(*IdentExpr); ok {
		if rs, colScope, found := resolveFTSBindingForExpr(ec, id); found && rs != nil && rs.fts != nil {
			qNode, err := parseFTSMatchQuery(rs.fts.vtab, qStr, colScope)
			if err != nil {
				return Value{}, err
			}
			matched := evalFTSNodeInMemory(rs.fts.vtab, rs.fts.colVals, qNode)
			if m.Not {
				matched = !matched
			} else if matched && rs.fts.query == nil {
				rs.fts.query = qNode
			}
			if matched {
				return IntValue(1), nil
			}
			return IntValue(0), nil
		}
	}

	// Fallback: evaluate m.Expr as a scalar text expression and match with unicode61 FTS semantics.
	lv, err := evalExpr(ec, m.Expr)
	if err != nil {
		return Value{}, err
	}
	if lv.IsNull() {
		return IntValue(0), nil
	}
	dummyVT := &vtabSchema{
		Name:      "_expr",
		Columns:   []VirtualColumnDef{{Name: "c0"}},
		ColNames:  []string{"c0"},
		ColIndex:  map[string]int{"c0": 0},
		Tokenizer: "unicode61",
	}
	qNode, err := parseFTSMatchQuery(dummyVT, qStr, 0)
	if err != nil {
		return Value{}, err
	}
	matched := evalFTSNodeInMemory(dummyVT, []string{lv.AsString()}, qNode)
	if m.Not {
		matched = !matched
	}
	if matched {
		return IntValue(1), nil
	}
	return IntValue(0), nil
}

func resolveFTSBindingForExpr(ec *evalContext, id *IdentExpr) (*rowSlice, int, bool) {
	row := ec.row
	if row == nil && len(ec.groupRows) > 0 {
		row = ec.groupRows[0]
	}
	if row == nil {
		return nil, -1, false
	}
	for bi, b := range ec.bindings {
		if !b.isFTS || bi >= len(row.slices) {
			continue
		}
		eff := b.tableName
		if b.alias != "" {
			eff = b.alias
		}
		if id.Table == "" {
			if strings.EqualFold(id.Name, eff) || (b.alias == "" && strings.EqualFold(id.Name, b.tableName)) {
				return &row.slices[bi], -1, true
			}
			if cidx, ok := b.colIndex[strings.ToLower(id.Name)]; ok {
				return &row.slices[bi], cidx, true
			}
		} else if strings.EqualFold(id.Table, eff) || (b.alias == "" && strings.EqualFold(id.Table, b.tableName)) {
			if strings.EqualFold(id.Name, eff) || strings.EqualFold(id.Name, b.tableName) {
				return &row.slices[bi], -1, true
			}
			if cidx, ok := b.colIndex[strings.ToLower(id.Name)]; ok {
				return &row.slices[bi], cidx, true
			}
		}
	}
	return nil, -1, false
}

func evalFTSNodeInMemory(vt *vtabSchema, colVals []string, node *ftsQueryNode) bool {
	tokCols := make([][]ftsToken, len(vt.Columns))
	for i := range vt.Columns {
		if !vt.Columns[i].Unindexed && i < len(colVals) {
			tokCols[i] = tokenizeFTS(colVals[i], vt.Tokenizer)
		}
	}

	var check func(n *ftsQueryNode) bool
	check = func(n *ftsQueryNode) bool {
		switch n.kind {
		case ftsNodeTerm:
			for c, toks := range tokCols {
				if n.colFilter >= 0 && c != n.colFilter {
					continue
				}
				for _, tk := range toks {
					if n.anchored && tk.pos != 0 {
						continue
					}
					if tk.term == n.term {
						return true
					}
				}
			}
			return false

		case ftsNodePrefix:
			for c, toks := range tokCols {
				if n.colFilter >= 0 && c != n.colFilter {
					continue
				}
				for _, tk := range toks {
					if n.anchored && tk.pos != 0 {
						continue
					}
					if strings.HasPrefix(tk.term, n.term) {
						return true
					}
				}
			}
			return false

		case ftsNodePhrase:
			if len(n.phrase) == 0 {
				return false
			}
			for c, toks := range tokCols {
				if n.colFilter >= 0 && c != n.colFilter {
					continue
				}
				for i := 0; i+len(n.phrase) <= len(toks); i++ {
					if n.anchored && toks[i].pos != 0 {
						break
					}
					ok := true
					for j, pt := range n.phrase {
						if toks[i+j].term != pt {
							ok = false
							break
						}
					}
					if ok {
						return true
					}
				}
			}
			return false

		case ftsNodeNear:
			if len(n.nearTerms) == 0 {
				return false
			}
			spansSlice := make([][]ftsTokenSpan, len(n.nearTerms))
			for c, toks := range tokCols {
				if n.colFilter >= 0 && c != n.colFilter {
					continue
				}
				if len(toks) == 0 {
					continue
				}
				possible := true
				for ci, child := range n.nearTerms {
					if child.colFilter >= 0 && child.colFilter != c {
						possible = false
						break
					}
					sp := collectInMemoryChildSpans(toks, child)
					if len(sp) == 0 {
						possible = false
						break
					}
					spansSlice[ci] = sp
				}
				if possible && countNearClumpMatches(spansSlice, n.nearDist) > 0 {
					return true
				}
			}
			return false

		case ftsNodeAnd:
			return check(n.left) && check(n.right)
		case ftsNodeOr:
			return check(n.left) || check(n.right)
		case ftsNodeAndNot:
			return check(n.left) && !check(n.right)
		case ftsNodeUnaryNot:
			return !check(n.left)
		}
		return false
	}
	return check(node)
}

func lookupFTSMetaFromFirstArg(ec *evalContext, arg0 Expr) (*ftsRowMeta, error) {
	row := ec.row
	if row == nil && len(ec.groupRows) > 0 {
		row = ec.groupRows[0]
	}
	if row == nil {
		return nil, nil
	}
	if id, ok := arg0.(*IdentExpr); ok {
		for bi, b := range ec.bindings {
			if !b.isFTS || bi >= len(row.slices) {
				continue
			}
			eff := b.tableName
			if b.alias != "" {
				eff = b.alias
			}
			if id.Table == "" && (strings.EqualFold(id.Name, eff) || strings.EqualFold(id.Name, b.tableName)) {
				return row.slices[bi].fts, nil
			}
		}
	}
	// Fallback to first FTS binding in row if only one exists.
	for bi, b := range ec.bindings {
		if b.isFTS && bi < len(row.slices) && row.slices[bi].fts != nil {
			return row.slices[bi].fts, nil
		}
	}
	return nil, fmt.Errorf("%w: unable to use function with non-FTS table", ErrSyntax)
}

func evalFTSBM25(ec *evalContext, fc *FuncCallExpr) (Value, error) {
	if len(fc.Args) < 1 {
		return Value{}, fmt.Errorf("%w: bm25() requires at least 1 argument", ErrSyntax)
	}
	meta, err := lookupFTSMetaFromFirstArg(ec, fc.Args[0])
	if err != nil {
		return Value{}, err
	}
	if meta == nil || meta.query == nil {
		return FloatValue(0), nil
	}
	if len(fc.Args) == 1 {
		return FloatValue(meta.bm25), nil
	}
	weights := make([]float64, len(fc.Args)-1)
	for i := 1; i < len(fc.Args); i++ {
		wv, err := evalExpr(ec, fc.Args[i])
		if err != nil {
			return Value{}, err
		}
		weights[i-1] = toNumericValue(wv).Float64()
	}
	return FloatValue(computeFTSBM25(meta, weights)), nil
}

func markMatchedTokenSpans(vt *vtabSchema, colIdx int, toks []ftsToken, query *ftsQueryNode) []bool {
	matched := make([]bool, len(toks))
	if query == nil || len(toks) == 0 {
		return matched
	}
	if colIdx >= 0 && colIdx < len(vt.Columns) && vt.Columns[colIdx].Unindexed {
		return matched
	}

	var visit func(n *ftsQueryNode)
	visit = func(n *ftsQueryNode) {
		if n == nil {
			return
		}
		switch n.kind {
		case ftsNodeTerm:
			if n.colFilter >= 0 && n.colFilter != colIdx {
				return
			}
			for i, tk := range toks {
				if n.anchored && tk.pos != 0 {
					continue
				}
				if tk.term == n.term {
					matched[i] = true
				}
			}
		case ftsNodePrefix:
			if n.colFilter >= 0 && n.colFilter != colIdx {
				return
			}
			for i, tk := range toks {
				if n.anchored && tk.pos != 0 {
					continue
				}
				if strings.HasPrefix(tk.term, n.term) {
					matched[i] = true
				}
			}
		case ftsNodePhrase:
			if n.colFilter >= 0 && n.colFilter != colIdx {
				return
			}
			if len(n.phrase) == 0 {
				return
			}
			for i := 0; i+len(n.phrase) <= len(toks); i++ {
				if n.anchored && toks[i].pos != 0 {
					break
				}
				ok := true
				for j, pt := range n.phrase {
					if toks[i+j].term != pt {
						ok = false
						break
					}
				}
				if ok {
					for j := range n.phrase {
						matched[i+j] = true
					}
				}
			}
		case ftsNodeNear:
			if n.colFilter >= 0 && n.colFilter != colIdx {
				return
			}
			if len(n.nearTerms) == 0 {
				return
			}
			spansSlice := make([][]ftsTokenSpan, len(n.nearTerms))
			for ci, child := range n.nearTerms {
				if child.colFilter >= 0 && child.colFilter != colIdx {
					return
				}
				sp := collectInMemoryChildSpans(toks, child)
				if len(sp) == 0 {
					return
				}
				spansSlice[ci] = sp
			}
			markNearClumpSpans(spansSlice, n.nearDist, matched)
		case ftsNodeAnd, ftsNodeOr:
			visit(n.left)
			visit(n.right)
		case ftsNodeAndNot:
			visit(n.left)
		case ftsNodeUnaryNot:
			// Do not highlight negated terms.
		}
	}
	visit(query)
	return matched
}

func renderHighlightedSlice(text string, toks []ftsToken, matched []bool, startTok, endTok int, openTag, closeTag string, fullText bool) string {
	if len(toks) == 0 || startTok >= endTok {
		if fullText {
			return text
		}
		return ""
	}
	sliceStart := 0
	sliceEnd := len(text)
	if !fullText {
		sliceStart = toks[startTok].startByte
		sliceEnd = toks[endTok-1].endByte
	}

	var b strings.Builder
	cursor := sliceStart
	for i := startTok; i < endTok; i++ {
		tk := toks[i]
		if tk.startByte > cursor {
			b.WriteString(text[cursor:tk.startByte])
		}
		if matched[i] {
			b.WriteString(openTag)
			b.WriteString(text[tk.startByte:tk.endByte])
			b.WriteString(closeTag)
		} else {
			b.WriteString(text[tk.startByte:tk.endByte])
		}
		cursor = tk.endByte
	}
	if sliceEnd > cursor {
		b.WriteString(text[cursor:sliceEnd])
	}
	return b.String()
}

func evalFTSHighlight(ec *evalContext, fc *FuncCallExpr) (Value, error) {
	if len(fc.Args) != 4 {
		return Value{}, fmt.Errorf("%w: highlight() requires 4 arguments", ErrSyntax)
	}
	meta, err := lookupFTSMetaFromFirstArg(ec, fc.Args[0])
	if err != nil {
		return Value{}, err
	}
	colVal, err := evalExpr(ec, fc.Args[1])
	if err != nil {
		return Value{}, err
	}
	openVal, err := evalExpr(ec, fc.Args[2])
	if err != nil {
		return Value{}, err
	}
	closeVal, err := evalExpr(ec, fc.Args[3])
	if err != nil {
		return Value{}, err
	}
	if meta == nil {
		return NullValue(), nil
	}
	colIdx := int(toNumericValue(colVal).Int64())
	if colIdx < 0 || colIdx >= len(meta.colVals) {
		return Value{}, fmt.Errorf("%w: highlight() column index %d out of range", ErrSyntax, colIdx)
	}
	text := meta.colVals[colIdx]
	toks := tokenizeFTS(text, meta.vtab.Tokenizer)
	matched := markMatchedTokenSpans(meta.vtab, colIdx, toks, meta.query)
	out := renderHighlightedSlice(text, toks, matched, 0, len(toks), openVal.AsString(), closeVal.AsString(), true)
	return TextValue(out), nil
}

func evalFTSSnippet(ec *evalContext, fc *FuncCallExpr) (Value, error) {
	if len(fc.Args) != 6 {
		return Value{}, fmt.Errorf("%w: snippet() requires 6 arguments", ErrSyntax)
	}
	meta, err := lookupFTSMetaFromFirstArg(ec, fc.Args[0])
	if err != nil {
		return Value{}, err
	}
	colVal, err := evalExpr(ec, fc.Args[1])
	if err != nil {
		return Value{}, err
	}
	openVal, err := evalExpr(ec, fc.Args[2])
	if err != nil {
		return Value{}, err
	}
	closeVal, err := evalExpr(ec, fc.Args[3])
	if err != nil {
		return Value{}, err
	}
	ellipVal, err := evalExpr(ec, fc.Args[4])
	if err != nil {
		return Value{}, err
	}
	maxTokVal, err := evalExpr(ec, fc.Args[5])
	if err != nil {
		return Value{}, err
	}
	if meta == nil || len(meta.colVals) == 0 {
		return NullValue(), nil
	}

	colIdx := int(toNumericValue(colVal).Int64())
	if colIdx < 0 {
		// SQLite FTS5 convention: colIdx == -1 selects the column with the highest match count.
		bestCol := 0
		bestHits := -1
		for c, txt := range meta.colVals {
			toks := tokenizeFTS(txt, meta.vtab.Tokenizer)
			m := markMatchedTokenSpans(meta.vtab, c, toks, meta.query)
			hits := 0
			for _, v := range m {
				if v {
					hits++
				}
			}
			if hits > bestHits {
				bestHits = hits
				bestCol = c
			}
		}
		colIdx = bestCol
	}
	if colIdx < 0 || colIdx >= len(meta.colVals) {
		return Value{}, fmt.Errorf("%w: snippet() column index %d out of range", ErrSyntax, colIdx)
	}

	maxTokens := int(toNumericValue(maxTokVal).Int64())
	if maxTokens <= 0 {
		maxTokens = 1
	}
	if maxTokens > 64 {
		maxTokens = 64
	}

	text := meta.colVals[colIdx]
	toks := tokenizeFTS(text, meta.vtab.Tokenizer)
	if len(toks) == 0 {
		return TextValue(text), nil
	}
	matched := markMatchedTokenSpans(meta.vtab, colIdx, toks, meta.query)
	openTag := openVal.AsString()
	closeTag := closeVal.AsString()
	ellipsis := ellipVal.AsString()

	if len(toks) <= maxTokens {
		return TextValue(renderHighlightedSlice(text, toks, matched, 0, len(toks), openTag, closeTag, true)), nil
	}

	// Find the window [startTok, startTok + maxTokens) with highest match density and best centering.
	bestStart := 0
	bestScore := -1
	for s := 0; s+maxTokens <= len(toks); s++ {
		hits := 0
		uniq := make(map[string]bool)
		firstHitOffset := -1
		for i := s; i < s+maxTokens; i++ {
			if matched[i] {
				hits++
				uniq[toks[i].term] = true
				if firstHitOffset < 0 {
					firstHitOffset = i - s
				}
			}
		}
		score := len(uniq)*1000 + hits*100
		if firstHitOffset > 0 && firstHitOffset < maxTokens-1 {
			score += 10
		}
		if score > bestScore {
			bestScore = score
			bestStart = s
		}
	}

	endTok := bestStart + maxTokens
	core := renderHighlightedSlice(text, toks, matched, bestStart, endTok, openTag, closeTag, false)
	var out strings.Builder
	if bestStart > 0 {
		out.WriteString(ellipsis)
	}
	out.WriteString(core)
	if endTok < len(toks) {
		out.WriteString(ellipsis)
	}
	return TextValue(out.String()), nil
}
