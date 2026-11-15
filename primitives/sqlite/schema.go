package sqlite

import (
	"encoding/binary"
	"fmt"
	"sort"
	"strings"
)

// SchemaObject represents a row from sqlite_schema (Page 1).
type SchemaObject struct {
	RowID    int64
	Type     string // "table" or "index"
	Name     string
	TblName  string
	RootPage uint32
	SQL      string
	HasSQL   bool
}

type columnSchema struct {
	Name              string
	TypeName          string
	StrictType        string
	Collation         string
	Affinity          ColumnAffinity
	PrimaryKeyOrd     int // 0 = not PK, 1..N = 1-based position in PK
	IsRowIDAlias      bool
	AutoIncrement     bool
	NotNull           bool
	HasDefault        bool
	DefaultExpr       Expr
	DefaultRaw        string
	HasLiteralDefault bool
	DefaultVal        Value
	References        *ForeignKeyRef
	CheckExpr         Expr
	IsGenerated       bool
	GeneratedStored   bool
	GeneratedExpr     Expr
	GeneratedRaw      string
}

type indexSchema struct {
	SchemaRowID int64
	Name        string
	Table       string
	RootPage    uint32
	Unique      bool
	AutoIndex   bool
	IsPartial   bool
	Where       Expr
	HasExprs    bool
	Columns     []IndexedColumn
	ColIndices  []int
	ColExprs    []Expr
	Desc        []bool
	SQL         string
	Stat1       *stat1Stats
	Stat4       []*stat4Sample
}

type foreignKeySchema struct {
	LocalCols []int
	RefTable  string
	RefCols   []string
	OnDelete  string
	OnUpdate  string
}

type tableSchema struct {
	SchemaRowID         int64
	Name                string
	RootPage            uint32
	SQL                 string
	WithoutRowID        bool
	Strict              bool
	Columns             []columnSchema
	ColIndex            map[string]int // lowercase column name -> index
	RowIDColIdx         int            // -1 if no INTEGER PRIMARY KEY alias
	AutoIncrement       bool
	PKColIndices        []int
	PKDesc              []bool
	NonPKColIndices     []int
	ClusteredToLogical  []int
	LogicalToClustered  []int
	PhysicalColIndices  []int
	WritableColIndices  []int
	GeneratedOrder      []int
	HasGenerated        bool
	HasVirtualGenerated bool
	HasStat1            bool
	Stat1RowCount       int64
	PKStat1             *stat1Stats
	HasStat4            bool
	PKStat4             []*stat4Sample
	Indexes             []*indexSchema
	ForeignKeys         []foreignKeySchema
	Checks              []Expr
}

type catalog struct {
	objects      []SchemaObject
	tables       map[string]*tableSchema   // lowercase table name -> *tableSchema
	indexes      map[string]*indexSchema   // lowercase index name -> *indexSchema
	views        map[string]*viewSchema    // lowercase view name -> *viewSchema
	triggers     map[string]*triggerSchema // lowercase trigger name -> *triggerSchema
	triggerOrder []*triggerSchema          // triggers in sqlite_schema creation order
	vtabs        map[string]*vtabSchema    // lowercase virtual table name -> *vtabSchema
	stat1Entries []Stat1Entry
	stat4Entries []Stat4Entry
}

func newEmptyCatalog() *catalog {
	return &catalog{
		tables:   make(map[string]*tableSchema),
		indexes:  make(map[string]*indexSchema),
		views:    make(map[string]*viewSchema),
		triggers: make(map[string]*triggerSchema),
		vtabs:    make(map[string]*vtabSchema),
	}
}

func (c *catalog) getTable(name string) *tableSchema {
	low := strings.ToLower(name)
	if low == "sqlite_schema" || low == "sqlite_master" {
		return sqliteSchemaVirtualTable()
	}
	return c.tables[low]
}

func sqliteSchemaVirtualTable() *tableSchema {
	cols := []columnSchema{
		{Name: "type", TypeName: "TEXT", Affinity: AffinityText},
		{Name: "name", TypeName: "TEXT", Affinity: AffinityText},
		{Name: "tbl_name", TypeName: "TEXT", Affinity: AffinityText},
		{Name: "rootpage", TypeName: "INT", Affinity: AffinityInteger},
		{Name: "sql", TypeName: "TEXT", Affinity: AffinityText},
	}
	idx := make(map[string]int, len(cols))
	for i, col := range cols {
		idx[col.Name] = i
	}
	return &tableSchema{
		Name:        "sqlite_schema",
		RootPage:    1,
		Columns:     cols,
		ColIndex:    idx,
		RowIDColIdx: -1,
	}
}

type autoIndexSpec struct {
	seq           int
	isClusteredPK bool
	cols          []IndexedColumn
}

func buildTableSchemaFromAST(schemaRowID int64, rootPage uint32, rawSQL string, stmt *CreateTableStmt) (*tableSchema, []autoIndexSpec, error) {
	ts := &tableSchema{
		SchemaRowID:  schemaRowID,
		Name:         stmt.Name,
		RootPage:     rootPage,
		SQL:          rawSQL,
		WithoutRowID: stmt.WithoutRowID,
		Strict:       stmt.Strict,
		Columns:      make([]columnSchema, len(stmt.Columns)),
		ColIndex:     make(map[string]int, len(stmt.Columns)),
		RowIDColIdx:  -1,
	}

	var autoSpecs []autoIndexSpec
	autoIdxSeq := 0
	inlinePKIdx := -1

	for i, cd := range stmt.Columns {
		low := strings.ToLower(cd.Name)
		if _, dup := ts.ColIndex[low]; dup {
			return nil, nil, fmt.Errorf("%w: duplicate column name %q", ErrSyntax, cd.Name)
		}
		ts.ColIndex[low] = i
		if stmt.WithoutRowID && cd.AutoIncrement {
			return nil, nil, fmt.Errorf("%w: AUTOINCREMENT not allowed on WITHOUT ROWID tables", ErrSyntax)
		}
		strictType := ""
		aff := DetermineAffinity(cd.TypeName)
		if stmt.Strict {
			var err error
			strictType, aff, err = parseStrictColumnType(stmt.Name, cd.Name, cd.TypeName)
			if err != nil {
				return nil, nil, err
			}
		}
		cs := columnSchema{
			Name:            cd.Name,
			TypeName:        cd.TypeName,
			StrictType:      strictType,
			Collation:       cd.Collation,
			Affinity:        aff,
			AutoIncrement:   cd.AutoIncrement,
			NotNull:         cd.NotNull,
			HasDefault:      cd.HasDefault,
			DefaultExpr:     cd.DefaultExpr,
			DefaultRaw:      cd.DefaultRaw,
			References:      cd.References,
			CheckExpr:       cd.CheckExpr,
			IsGenerated:     cd.IsGenerated,
			GeneratedStored: cd.GeneratedStored,
			GeneratedExpr:   cd.GeneratedExpr,
			GeneratedRaw:    cd.GeneratedRaw,
		}
		if cd.HasDefault && cd.DefaultExpr != nil {
			if dv, ok := evalStaticLiteralDefault(cd.DefaultExpr, AffinityBlob); ok {
				cs.HasLiteralDefault = true
				cs.DefaultVal = applyColumnValueAffinity(cs, dv)
			}
		}
		if cd.PrimaryKey {
			inlinePKIdx = i
			cs.PrimaryKeyOrd = 1
			ts.PKColIndices = []int{i}
			ts.PKDesc = []bool{cd.PKDesc}
			if stmt.WithoutRowID {
				cs.NotNull = true
				autoIdxSeq++
				autoSpecs = append(autoSpecs, autoIndexSpec{
					seq:           autoIdxSeq,
					isClusteredPK: true,
					cols:          []IndexedColumn{{Name: cd.Name, Desc: cd.PKDesc}},
				})
			} else if strings.EqualFold(strings.TrimSpace(cd.TypeName), "INTEGER") && !cd.PKDesc {
				cs.IsRowIDAlias = true
				ts.RowIDColIdx = i
				if cd.AutoIncrement {
					ts.AutoIncrement = true
				}
			} else {
				if cd.AutoIncrement {
					return nil, nil, fmt.Errorf("%w: AUTOINCREMENT is only allowed on an INTEGER PRIMARY KEY", ErrSyntax)
				}
				if stmt.Strict {
					cs.NotNull = true
				}
				autoIdxSeq++
				autoSpecs = append(autoSpecs, autoIndexSpec{
					seq:  autoIdxSeq,
					cols: []IndexedColumn{{Name: cd.Name, Desc: cd.PKDesc}},
				})
			}
		} else if cd.AutoIncrement {
			return nil, nil, fmt.Errorf("%w: AUTOINCREMENT is only allowed on an INTEGER PRIMARY KEY", ErrSyntax)
		}
		if cd.Unique && !cd.PrimaryKey {
			autoIdxSeq++
			autoSpecs = append(autoSpecs, autoIndexSpec{
				seq:  autoIdxSeq,
				cols: []IndexedColumn{{Name: cd.Name, Desc: false}},
			})
		}
		if cd.References != nil {
			ts.ForeignKeys = append(ts.ForeignKeys, foreignKeySchema{
				LocalCols: []int{i},
				RefTable:  cd.References.Table,
				RefCols:   cd.References.Columns,
				OnDelete:  cd.References.OnDelete,
				OnUpdate:  cd.References.OnUpdate,
			})
		}
		if cd.CheckExpr != nil {
			ts.Checks = append(ts.Checks, cd.CheckExpr)
		}
		ts.Columns[i] = cs
	}

	for _, tc := range stmt.Constraints {
		switch tc.Kind {
		case ConstraintPrimaryKey:
			if inlinePKIdx >= 0 || len(ts.PKColIndices) > 0 {
				return nil, nil, fmt.Errorf("%w: table %q has more than one primary key", ErrSyntax, stmt.Name)
			}
			var pkIndices []int
			var pkDesc []bool
			seenPK := make(map[int]bool, len(tc.Columns))
			for ord, ic := range tc.Columns {
				ci, ok := ts.ColIndex[strings.ToLower(ic.Name)]
				if !ok {
					return nil, nil, fmt.Errorf("%w: %s", ErrNoSuchColumn, ic.Name)
				}
				if seenPK[ci] {
					return nil, nil, fmt.Errorf("%w: column %q appears more than once in PRIMARY KEY", ErrSyntax, ic.Name)
				}
				if ts.Columns[ci].IsGenerated {
					return nil, nil, fmt.Errorf("%w: generated columns cannot be part of the PRIMARY KEY", ErrSyntax)
				}
				seenPK[ci] = true
				ts.Columns[ci].PrimaryKeyOrd = ord + 1
				if stmt.WithoutRowID {
					ts.Columns[ci].NotNull = true
				}
				pkIndices = append(pkIndices, ci)
				pkDesc = append(pkDesc, ic.Desc)
			}
			ts.PKColIndices = pkIndices
			ts.PKDesc = pkDesc
			if stmt.WithoutRowID {
				autoIdxSeq++
				autoSpecs = append(autoSpecs, autoIndexSpec{
					seq:           autoIdxSeq,
					isClusteredPK: true,
					cols:          tc.Columns,
				})
				continue
			}
			if len(tc.Columns) == 1 && !tc.Columns[0].Desc {
				ci := pkIndices[0]
				if strings.EqualFold(strings.TrimSpace(ts.Columns[ci].TypeName), "INTEGER") {
					ts.Columns[ci].IsRowIDAlias = true
					ts.RowIDColIdx = ci
					continue
				}
			}
			if stmt.Strict {
				for _, ci := range pkIndices {
					ts.Columns[ci].NotNull = true
				}
			}
			autoIdxSeq++
			autoSpecs = append(autoSpecs, autoIndexSpec{seq: autoIdxSeq, cols: tc.Columns})

		case ConstraintUnique:
			for _, ic := range tc.Columns {
				if _, ok := ts.ColIndex[strings.ToLower(ic.Name)]; !ok {
					return nil, nil, fmt.Errorf("%w: %s", ErrNoSuchColumn, ic.Name)
				}
			}
			autoIdxSeq++
			autoSpecs = append(autoSpecs, autoIndexSpec{seq: autoIdxSeq, cols: tc.Columns})

		case ConstraintForeignKey:
			var localIdx []int
			for _, cname := range tc.LocalCols {
				ci, ok := ts.ColIndex[strings.ToLower(cname)]
				if !ok {
					return nil, nil, fmt.Errorf("%w: %s", ErrNoSuchColumn, cname)
				}
				localIdx = append(localIdx, ci)
			}
			if tc.ForeignKey != nil {
				ts.ForeignKeys = append(ts.ForeignKeys, foreignKeySchema{
					LocalCols: localIdx,
					RefTable:  tc.ForeignKey.Table,
					RefCols:   tc.ForeignKey.Columns,
					OnDelete:  tc.ForeignKey.OnDelete,
					OnUpdate:  tc.ForeignKey.OnUpdate,
				})
			}

		case ConstraintCheck:
			if tc.CheckExpr != nil {
				ts.Checks = append(ts.Checks, tc.CheckExpr)
			}
		}
	}

	if err := finalizeTableGeneratedColumns(ts); err != nil {
		return nil, nil, err
	}

	if stmt.WithoutRowID {
		if len(ts.PKColIndices) == 0 {
			return nil, nil, fmt.Errorf("%w: PRIMARY KEY missing on table %s", ErrSyntax, stmt.Name)
		}
		inPK := make([]bool, len(ts.Columns))
		for _, ci := range ts.PKColIndices {
			inPK[ci] = true
		}
		ts.ClusteredToLogical = make([]int, 0, len(ts.Columns))
		ts.ClusteredToLogical = append(ts.ClusteredToLogical, ts.PKColIndices...)
		for ci := range ts.Columns {
			if !inPK[ci] {
				if ts.Columns[ci].IsGenerated && !ts.Columns[ci].GeneratedStored {
					continue
				}
				ts.NonPKColIndices = append(ts.NonPKColIndices, ci)
				ts.ClusteredToLogical = append(ts.ClusteredToLogical, ci)
			}
		}
		ts.LogicalToClustered = make([]int, len(ts.Columns))
		for i := range ts.LogicalToClustered {
			ts.LogicalToClustered[i] = -1
		}
		for cSlot, lIdx := range ts.ClusteredToLogical {
			ts.LogicalToClustered[lIdx] = cSlot
		}
	}

	return ts, autoSpecs, nil
}

func (p *pager) loadCatalog() (*catalog, error) {
	cat := newEmptyCatalog()
	autoSpecsByTable := make(map[string][]autoIndexSpec)
	autoConsumedByTable := make(map[string]int)

	err := p.tableScan(1, func(rowid int64, payload []byte) (bool, error) {
		vals, err := DecodeRecord(payload)
		if err != nil {
			return false, err
		}
		if len(vals) < 5 {
			return false, fmt.Errorf("%w: sqlite_schema row %d has %d columns (want 5)", ErrCorruptRecord, rowid, len(vals))
		}
		obj := SchemaObject{
			RowID:    rowid,
			Type:     vals[0].AsString(),
			Name:     vals[1].AsString(),
			TblName:  vals[2].AsString(),
			RootPage: uint32(vals[3].Int64()),
			HasSQL:   !vals[4].IsNull(),
			SQL:      vals[4].AsString(),
		}
		cat.objects = append(cat.objects, obj)
		return true, nil
	})
	if err != nil {
		return nil, err
	}

	// Pass 1: Physical Tables & Virtual Tables
	for _, obj := range cat.objects {
		if !strings.EqualFold(obj.Type, "table") || obj.SQL == "" {
			continue
		}
		stmts, err := ParseSQL(obj.SQL)
		if err != nil || len(stmts) == 0 {
			return nil, fmt.Errorf("sqlite: parsing table %q schema SQL: %w", obj.Name, err)
		}
		switch st := stmts[0].(type) {
		case *CreateTableStmt:
			ts, specs, err := buildTableSchemaFromAST(obj.RowID, obj.RootPage, obj.SQL, st)
			if err != nil {
				return nil, err
			}
			low := strings.ToLower(ts.Name)
			var secondarySpecs []autoIndexSpec
			for _, s := range specs {
				if !s.isClusteredPK {
					secondarySpecs = append(secondarySpecs, s)
				}
			}
			cat.tables[low] = ts
			autoSpecsByTable[low] = secondarySpecs
		case *CreateVirtualTableStmt:
			vt, err := buildVTabSchemaFromAST(obj.RowID, obj.SQL, st)
			if err != nil {
				return nil, err
			}
			cat.vtabs[strings.ToLower(vt.Name)] = vt
		default:
			return nil, fmt.Errorf("sqlite: unexpected AST %T for table %q", stmts[0], obj.Name)
		}
	}

	// Pass 2: Indexes (both autoindexes and explicit CREATE INDEX)
	for _, obj := range cat.objects {
		if !strings.EqualFold(obj.Type, "index") {
			continue
		}
		tblLow := strings.ToLower(obj.TblName)
		ts, ok := cat.tables[tblLow]
		if !ok {
			continue
		}

		if !obj.HasSQL || strings.TrimSpace(obj.SQL) == "" {
			// sqlite_autoindex_<table>_<n>
			specs := autoSpecsByTable[tblLow]
			ord := autoConsumedByTable[tblLow]
			autoConsumedByTable[tblLow] = ord + 1
			if ord >= len(specs) {
				continue
			}
			spec := specs[ord]
			idx := buildIndexSchema(obj.RowID, obj.Name, ts, obj.RootPage, true, true, spec.cols, nil, "")
			ts.Indexes = append(ts.Indexes, idx)
			cat.indexes[strings.ToLower(idx.Name)] = idx
			continue
		}

		stmts, err := ParseSQL(obj.SQL)
		if err != nil || len(stmts) == 0 {
			return nil, fmt.Errorf("sqlite: parsing index %q schema SQL: %w", obj.Name, err)
		}
		ci, ok := stmts[0].(*CreateIndexStmt)
		if !ok {
			return nil, fmt.Errorf("sqlite: unexpected AST for index %q", obj.Name)
		}
		idx := buildIndexSchema(obj.RowID, ci.Name, ts, obj.RootPage, ci.Unique, false, ci.Columns, ci.Where, obj.SQL)
		ts.Indexes = append(ts.Indexes, idx)
		cat.indexes[strings.ToLower(idx.Name)] = idx
	}

	// Enrich loaded virtual tables with persisted <name>_meta attributes (original module & tokenizer).
	for _, vt := range cat.vtabs {
		readVTabMetaInto(p, cat, vt)
	}

	// Pass 3: Views
	for _, obj := range cat.objects {
		if !strings.EqualFold(obj.Type, "view") || obj.SQL == "" {
			continue
		}
		stmts, err := ParseSQL(obj.SQL)
		if err != nil || len(stmts) == 0 {
			return nil, fmt.Errorf("sqlite: parsing view %q schema SQL: %w", obj.Name, err)
		}
		cv, ok := stmts[0].(*CreateViewStmt)
		if !ok {
			return nil, fmt.Errorf("sqlite: unexpected AST for view %q", obj.Name)
		}
		vs := &viewSchema{
			SchemaRowID: obj.RowID,
			Name:        cv.Name,
			Columns:     cv.Columns,
			Select:      cv.Select,
			SQL:         obj.SQL,
		}
		cat.views[strings.ToLower(vs.Name)] = vs
	}

	// Pass 4: Triggers
	for _, obj := range cat.objects {
		if !strings.EqualFold(obj.Type, "trigger") || obj.SQL == "" {
			continue
		}
		stmts, err := ParseSQL(obj.SQL)
		if err != nil || len(stmts) == 0 {
			return nil, fmt.Errorf("sqlite: parsing trigger %q schema SQL: %w", obj.Name, err)
		}
		ctr, ok := stmts[0].(*CreateTriggerStmt)
		if !ok {
			return nil, fmt.Errorf("sqlite: unexpected AST for trigger %q", obj.Name)
		}
		tblName := ctr.Table
		if obj.TblName != "" {
			tblName = obj.TblName
		}
		trg := &triggerSchema{
			SchemaRowID: obj.RowID,
			Name:        ctr.Name,
			TblName:     tblName,
			Timing:      ctr.Timing,
			Event:       ctr.Event,
			UpdateCols:  ctr.UpdateCols,
			ForEachRow:  ctr.ForEachRow,
			When:        ctr.When,
			Body:        ctr.Body,
			SQL:         obj.SQL,
		}
		cat.triggers[strings.ToLower(trg.Name)] = trg
		cat.triggerOrder = append(cat.triggerOrder, trg)
	}

	p.loadStat1IntoCatalog(cat)
	p.loadStat4IntoCatalog(cat)

	return cat, nil
}

func buildIndexSchema(schemaRowID int64, name string, ts *tableSchema, rootPg uint32, unique bool, autoIdx bool, cols []IndexedColumn, whereExpr Expr, rawSQL string) *indexSchema {
	colIndices := make([]int, len(cols))
	colExprs := make([]Expr, len(cols))
	desc := make([]bool, len(cols))
	hasExprs := false
	for i, c := range cols {
		if c.Expr != nil {
			colIndices[i] = -1
			colExprs[i] = c.Expr
			hasExprs = true
		} else {
			ci, ok := ts.ColIndex[strings.ToLower(c.Name)]
			if !ok {
				ci = -1
			}
			colIndices[i] = ci
		}
		desc[i] = c.Desc
	}
	return &indexSchema{
		SchemaRowID: schemaRowID,
		Name:        name,
		Table:       ts.Name,
		RootPage:    rootPg,
		Unique:      unique,
		AutoIndex:   autoIdx,
		IsPartial:   whereExpr != nil,
		Where:       whereExpr,
		HasExprs:    hasExprs,
		Columns:     cols,
		ColIndices:  colIndices,
		ColExprs:    colExprs,
		Desc:        desc,
		SQL:         rawSQL,
	}
}

func (p *pager) insertSchemaEntry(typ, name, tblName string, rootPage uint32, sqlVal Value) (int64, error) {
	maxID, ok, err := p.tableMaxRowID(1)
	if err != nil {
		return 0, err
	}
	nextID := int64(1)
	if ok {
		nextID = maxID + 1
	}
	rec := EncodeRecord([]Value{
		TextValue(typ),
		TextValue(name),
		TextValue(tblName),
		IntValue(int64(rootPage)),
		sqlVal,
	})
	if _, err := p.tableInsert(1, nextID, rec, false); err != nil {
		return 0, err
	}
	p.txHeader.SchemaCookie++
	if p.txHeader.SchemaCookie == 0 {
		p.txHeader.SchemaCookie = 1
	}
	p.txHeader.SchemaFormat = 4
	if err := p.syncTxHeaderToPage1(); err != nil {
		return 0, err
	}
	return nextID, nil
}

func (p *pager) deleteSchemaEntry(schemaRowID int64) error {
	if _, err := p.tableDelete(1, schemaRowID); err != nil {
		return err
	}
	p.txHeader.SchemaCookie++
	if err := p.syncTxHeaderToPage1(); err != nil {
		return err
	}
	return nil
}

func (p *pager) updateSchemaEntry(schemaRowID int64, typ, name, tblName string, rootPage uint32, sqlVal Value) error {
	rec := EncodeRecord([]Value{
		TextValue(typ),
		TextValue(name),
		TextValue(tblName),
		IntValue(int64(rootPage)),
		sqlVal,
	})
	if _, err := p.tableInsert(1, schemaRowID, rec, true); err != nil {
		return err
	}
	p.txHeader.SchemaCookie++
	if p.txHeader.SchemaCookie == 0 {
		p.txHeader.SchemaCookie = 1
	}
	p.txHeader.SchemaFormat = 4
	return p.syncTxHeaderToPage1()
}

func evalStaticLiteralDefault(e Expr, aff ColumnAffinity) (Value, bool) {
	switch n := e.(type) {
	case *LiteralExpr:
		if n.Val.IsNull() {
			return NullValue(), true
		}
		return ApplyAffinity(n.Val, aff), true
	case *UnaryExpr:
		if lit, ok := n.Expr.(*LiteralExpr); ok {
			switch n.Op {
			case OpPos:
				return ApplyAffinity(lit.Val, aff), true
			case OpNeg:
				num := toNumericValue(lit.Val)
				if num.Kind() == KindInt64 {
					return ApplyAffinity(IntValue(-num.Int64()), aff), true
				}
				return ApplyAffinity(FloatValue(-num.Float64()), aff), true
			}
		}
	}
	return Value{}, false
}

func isSimpleSQLIdent(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if i == 0 {
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_') {
				return false
			}
		} else {
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_') {
				return false
			}
		}
	}
	up := strings.ToUpper(s)
	if reservedClauseKeywords[up] || isColumnConstraintKeyword(up) {
		return false
	}
	return true
}

func formatSQLIdent(s string) string {
	if isSimpleSQLIdent(s) {
		return s
	}
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

func formatReferencesSQL(fk *ForeignKeyRef) string {
	var b strings.Builder
	b.WriteString("REFERENCES ")
	b.WriteString(formatSQLIdent(fk.Table))
	if len(fk.Columns) > 0 {
		b.WriteByte('(')
		for i, c := range fk.Columns {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(formatSQLIdent(c))
		}
		b.WriteByte(')')
	}
	if fk.OnDelete != "" {
		b.WriteString(" ON DELETE ")
		b.WriteString(fk.OnDelete)
	}
	if fk.OnUpdate != "" {
		b.WriteString(" ON UPDATE ")
		b.WriteString(fk.OnUpdate)
	}
	return b.String()
}

func formatColumnDefSQL(cd ColumnDef) string {
	var b strings.Builder
	b.WriteString(formatSQLIdent(cd.Name))
	if strings.TrimSpace(cd.TypeName) != "" {
		b.WriteByte(' ')
		b.WriteString(strings.TrimSpace(cd.TypeName))
	}
	if cd.PrimaryKey {
		b.WriteString(" PRIMARY KEY")
		if cd.PKDesc {
			b.WriteString(" DESC")
		}
		if cd.AutoIncrement {
			b.WriteString(" AUTOINCREMENT")
		}
	}
	if cd.NotNull {
		b.WriteString(" NOT NULL")
	}
	if cd.Unique && !cd.PrimaryKey {
		b.WriteString(" UNIQUE")
	}
	if cd.Collation != "" {
		b.WriteString(" COLLATE ")
		b.WriteString(cd.Collation)
	}
	if cd.HasDefault {
		b.WriteString(" DEFAULT ")
		if cd.DefaultRaw != "" {
			b.WriteString(cd.DefaultRaw)
		} else if cd.DefaultExpr != nil {
			b.WriteByte('(')
			b.WriteString(formatExprSQL(cd.DefaultExpr))
			b.WriteByte(')')
		} else {
			b.WriteString("NULL")
		}
	}
	if cd.References != nil {
		b.WriteByte(' ')
		b.WriteString(formatReferencesSQL(cd.References))
	}
	if cd.CheckExpr != nil {
		b.WriteString(" CHECK (")
		b.WriteString(formatExprSQL(cd.CheckExpr))
		b.WriteByte(')')
	}
	if cd.IsGenerated && cd.GeneratedExpr != nil {
		b.WriteString(" GENERATED ALWAYS AS (")
		b.WriteString(formatExprSQL(cd.GeneratedExpr))
		if cd.GeneratedStored {
			b.WriteString(") STORED")
		} else {
			b.WriteString(") VIRTUAL")
		}
	}
	return b.String()
}

func formatTableConstraintSQL(tc TableConstraint) string {
	var b strings.Builder
	if tc.Name != "" {
		b.WriteString("CONSTRAINT ")
		b.WriteString(formatSQLIdent(tc.Name))
		b.WriteByte(' ')
	}
	switch tc.Kind {
	case ConstraintPrimaryKey:
		b.WriteString("PRIMARY KEY (")
		for i, c := range tc.Columns {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(formatSQLIdent(c.Name))
			if c.Desc {
				b.WriteString(" DESC")
			}
		}
		b.WriteByte(')')
	case ConstraintUnique:
		b.WriteString("UNIQUE (")
		for i, c := range tc.Columns {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(formatSQLIdent(c.Name))
			if c.Desc {
				b.WriteString(" DESC")
			}
		}
		b.WriteByte(')')
	case ConstraintForeignKey:
		b.WriteString("FOREIGN KEY (")
		for i, c := range tc.LocalCols {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(formatSQLIdent(c))
		}
		b.WriteString(") ")
		if tc.ForeignKey != nil {
			b.WriteString(formatReferencesSQL(tc.ForeignKey))
		}
	case ConstraintCheck:
		b.WriteString("CHECK (")
		b.WriteString(formatExprSQL(tc.CheckExpr))
		b.WriteByte(')')
	}
	return b.String()
}

func formatCreateTableSQL(ct *CreateTableStmt) string {
	var b strings.Builder
	b.WriteString("CREATE TABLE ")
	b.WriteString(formatSQLIdent(ct.Name))
	b.WriteString(" (")
	for i, cd := range ct.Columns {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(formatColumnDefSQL(cd))
	}
	for _, tc := range ct.Constraints {
		if len(ct.Columns) > 0 {
			b.WriteString(", ")
		}
		b.WriteString(formatTableConstraintSQL(tc))
	}
	b.WriteByte(')')
	if ct.WithoutRowID && ct.Strict {
		b.WriteString(" WITHOUT ROWID, STRICT")
	} else if ct.WithoutRowID {
		b.WriteString(" WITHOUT ROWID")
	} else if ct.Strict {
		b.WriteString(" STRICT")
	}
	return b.String()
}

func formatCreateIndexSQL(ci *CreateIndexStmt) string {
	var b strings.Builder
	b.WriteString("CREATE ")
	if ci.Unique {
		b.WriteString("UNIQUE ")
	}
	b.WriteString("INDEX ")
	b.WriteString(formatSQLIdent(ci.Name))
	b.WriteString(" ON ")
	b.WriteString(formatSQLIdent(ci.Table))
	b.WriteString(" (")
	for i, col := range ci.Columns {
		if i > 0 {
			b.WriteString(", ")
		}
		if col.Expr != nil {
			b.WriteString(formatIndexedColumnExprSQL(col))
		} else {
			b.WriteString(formatSQLIdent(col.Name))
		}
		if col.Collation != "" {
			b.WriteString(" COLLATE ")
			b.WriteString(col.Collation)
		}
		if col.Desc {
			b.WriteString(" DESC")
		}
	}
	b.WriteByte(')')
	if ci.Where != nil {
		b.WriteString(" WHERE ")
		b.WriteString(formatExprSQL(ci.Where))
	}
	return b.String()
}

func formatExprSQL(e Expr) string {
	if e == nil {
		return "NULL"
	}
	switch n := e.(type) {
	case *LiteralExpr:
		if n.Raw != "" {
			return n.Raw
		}
		switch n.Val.Kind() {
		case KindNull:
			return "NULL"
		case KindInt64:
			return fmt.Sprintf("%d", n.Val.Int64())
		case KindFloat64:
			return fmt.Sprintf("%g", n.Val.Float64())
		case KindText:
			return "'" + strings.ReplaceAll(n.Val.Text(), "'", "''") + "'"
		case KindBlob:
			return fmt.Sprintf("X'%X'", n.Val.Bytes())
		}
		return "NULL"
	case *IdentExpr:
		if n.Schema != "" && n.Table != "" {
			return formatSQLIdent(n.Schema) + "." + formatSQLIdent(n.Table) + "." + formatSQLIdent(n.Name)
		}
		if n.Table != "" {
			return formatSQLIdent(n.Table) + "." + formatSQLIdent(n.Name)
		}
		return formatSQLIdent(n.Name)
	case *UnaryExpr:
		switch n.Op {
		case OpNeg:
			return "-" + formatExprSQL(n.Expr)
		case OpPos:
			return "+" + formatExprSQL(n.Expr)
		case OpNot:
			return "NOT (" + formatExprSQL(n.Expr) + ")"
		}
	case *BinaryExpr:
		opStr := "="
		switch n.Op {
		case OpEq:
			opStr = "="
		case OpNeq:
			opStr = "!="
		case OpLt:
			opStr = "<"
		case OpLte:
			opStr = "<="
		case OpGt:
			opStr = ">"
		case OpGte:
			opStr = ">="
		case OpAnd:
			opStr = "AND"
		case OpOr:
			opStr = "OR"
		case OpAdd:
			opStr = "+"
		case OpSub:
			opStr = "-"
		case OpMul:
			opStr = "*"
		case OpDiv:
			opStr = "/"
		case OpMod:
			opStr = "%"
		case OpConcat:
			opStr = "||"
		case OpIs:
			opStr = "IS"
		case OpIsNot:
			opStr = "IS NOT"
		case OpJSONExtractJson:
			opStr = "->"
		case OpJSONExtractSql:
			opStr = "->>"
		}
		return "(" + formatExprSQL(n.Left) + " " + opStr + " " + formatExprSQL(n.Right) + ")"
	case *IsNullExpr:
		if n.Not {
			return "(" + formatExprSQL(n.Expr) + " IS NOT NULL)"
		}
		return "(" + formatExprSQL(n.Expr) + " IS NULL)"
	case *BetweenExpr:
		notStr := ""
		if n.Not {
			notStr = "NOT "
		}
		return "(" + formatExprSQL(n.Expr) + " " + notStr + "BETWEEN " + formatExprSQL(n.Low) + " AND " + formatExprSQL(n.High) + ")"
	case *InExpr:
		notStr := ""
		if n.Not {
			notStr = "NOT "
		}
		var parts []string
		for _, it := range n.List {
			parts = append(parts, formatExprSQL(it))
		}
		return "(" + formatExprSQL(n.Expr) + " " + notStr + "IN (" + strings.Join(parts, ", ") + "))"
	case *RowValueExpr:
		var parts []string
		for _, el := range n.Elems {
			parts = append(parts, formatExprSQL(el))
		}
		return "(" + strings.Join(parts, ", ") + ")"
	case *LikeExpr:
		notStr := ""
		if n.Not {
			notStr = "NOT "
		}
		s := "(" + formatExprSQL(n.Expr) + " " + notStr + "LIKE " + formatExprSQL(n.Pattern)
		if n.Escape != nil {
			s += " ESCAPE " + formatExprSQL(n.Escape)
		}
		return s + ")"
	case *FuncCallExpr:
		if n.Name == "CURRENT_TIMESTAMP" || n.Name == "CURRENT_DATE" || n.Name == "CURRENT_TIME" {
			if len(n.Args) == 0 && !n.Star {
				return n.Name
			}
		}
		if n.Star {
			return n.Name + "(*)"
		}
		var args []string
		for _, a := range n.Args {
			args = append(args, formatExprSQL(a))
		}
		dist := ""
		if n.Distinct {
			dist = "DISTINCT "
		}
		out := n.Name + "(" + dist + strings.Join(args, ", ") + ")"
		if len(n.WithinGroup) > 0 {
			var wgParts []string
			for _, wg := range n.WithinGroup {
				part := formatExprSQL(wg.Expr)
				if wg.Desc {
					part += " DESC"
				}
				wgParts = append(wgParts, part)
			}
			out += " WITHIN GROUP (ORDER BY " + strings.Join(wgParts, ", ") + ")"
		}
		if n.Filter != nil {
			out += " FILTER (WHERE " + formatExprSQL(n.Filter) + ")"
		}
		return out
	case *CaseExpr:
		var b strings.Builder
		b.WriteString("CASE")
		if n.Operand != nil {
			b.WriteByte(' ')
			b.WriteString(formatExprSQL(n.Operand))
		}
		for _, w := range n.Whens {
			b.WriteString(" WHEN ")
			b.WriteString(formatExprSQL(w.Cond))
			b.WriteString(" THEN ")
			b.WriteString(formatExprSQL(w.Then))
		}
		if n.Else != nil {
			b.WriteString(" ELSE ")
			b.WriteString(formatExprSQL(n.Else))
		}
		b.WriteString(" END")
		return b.String()
	case *CastExpr:
		return "CAST(" + formatExprSQL(n.Expr) + " AS " + n.TypeName + ")"
	case *MatchExpr:
		notStr := ""
		if n.Not {
			notStr = "NOT "
		}
		return "(" + formatExprSQL(n.Expr) + " " + notStr + "MATCH " + formatExprSQL(n.Pattern) + ")"
	case *RaiseExpr:
		switch n.Kind {
		case RaiseIgnore:
			return "RAISE(IGNORE)"
		case RaiseRollback:
			return "RAISE(ROLLBACK, " + formatExprSQL(n.Message) + ")"
		case RaiseFail:
			return "RAISE(FAIL, " + formatExprSQL(n.Message) + ")"
		default:
			return "RAISE(ABORT, " + formatExprSQL(n.Message) + ")"
		}
	}
	return "NULL"
}

func exprReferencesColumnName(e Expr, colName string) bool {
	if e == nil {
		return false
	}
	switch n := e.(type) {
	case *IdentExpr:
		return strings.EqualFold(n.Name, colName)
	case *UnaryExpr:
		return exprReferencesColumnName(n.Expr, colName)
	case *BinaryExpr:
		return exprReferencesColumnName(n.Left, colName) || exprReferencesColumnName(n.Right, colName)
	case *IsNullExpr:
		return exprReferencesColumnName(n.Expr, colName)
	case *BetweenExpr:
		return exprReferencesColumnName(n.Expr, colName) || exprReferencesColumnName(n.Low, colName) || exprReferencesColumnName(n.High, colName)
	case *InExpr:
		if exprReferencesColumnName(n.Expr, colName) {
			return true
		}
		for _, it := range n.List {
			if exprReferencesColumnName(it, colName) {
				return true
			}
		}
		return false
	case *RowValueExpr:
		for _, el := range n.Elems {
			if exprReferencesColumnName(el, colName) {
				return true
			}
		}
		return false
	case *LikeExpr:
		return exprReferencesColumnName(n.Expr, colName) || exprReferencesColumnName(n.Pattern, colName) || exprReferencesColumnName(n.Escape, colName)
	case *MatchExpr:
		return exprReferencesColumnName(n.Expr, colName) || exprReferencesColumnName(n.Pattern, colName)
	case *RaiseExpr:
		return exprReferencesColumnName(n.Message, colName)
	case *FuncCallExpr:
		for _, a := range n.Args {
			if exprReferencesColumnName(a, colName) {
				return true
			}
		}
		for _, wg := range n.WithinGroup {
			if exprReferencesColumnName(wg.Expr, colName) {
				return true
			}
		}
		return exprReferencesColumnName(n.Filter, colName)
	case *CaseExpr:
		if exprReferencesColumnName(n.Operand, colName) || exprReferencesColumnName(n.Else, colName) {
			return true
		}
		for _, w := range n.Whens {
			if exprReferencesColumnName(w.Cond, colName) || exprReferencesColumnName(w.Then, colName) {
				return true
			}
		}
		return false
	case *CastExpr:
		return exprReferencesColumnName(n.Expr, colName)
	}
	return false
}

func renameColumnInExpr(e Expr, oldCol, newCol string) {
	if e == nil {
		return
	}
	switch n := e.(type) {
	case *IdentExpr:
		if strings.EqualFold(n.Name, oldCol) {
			n.Name = newCol
		}
	case *UnaryExpr:
		renameColumnInExpr(n.Expr, oldCol, newCol)
	case *BinaryExpr:
		renameColumnInExpr(n.Left, oldCol, newCol)
		renameColumnInExpr(n.Right, oldCol, newCol)
	case *IsNullExpr:
		renameColumnInExpr(n.Expr, oldCol, newCol)
	case *BetweenExpr:
		renameColumnInExpr(n.Expr, oldCol, newCol)
		renameColumnInExpr(n.Low, oldCol, newCol)
		renameColumnInExpr(n.High, oldCol, newCol)
	case *InExpr:
		renameColumnInExpr(n.Expr, oldCol, newCol)
		for _, it := range n.List {
			renameColumnInExpr(it, oldCol, newCol)
		}
	case *RowValueExpr:
		for _, el := range n.Elems {
			renameColumnInExpr(el, oldCol, newCol)
		}
	case *LikeExpr:
		renameColumnInExpr(n.Expr, oldCol, newCol)
		renameColumnInExpr(n.Pattern, oldCol, newCol)
		renameColumnInExpr(n.Escape, oldCol, newCol)
	case *MatchExpr:
		renameColumnInExpr(n.Expr, oldCol, newCol)
		renameColumnInExpr(n.Pattern, oldCol, newCol)
	case *RaiseExpr:
		renameColumnInExpr(n.Message, oldCol, newCol)
	case *FuncCallExpr:
		for _, a := range n.Args {
			renameColumnInExpr(a, oldCol, newCol)
		}
		for i := range n.WithinGroup {
			renameColumnInExpr(n.WithinGroup[i].Expr, oldCol, newCol)
		}
		renameColumnInExpr(n.Filter, oldCol, newCol)
	case *CaseExpr:
		renameColumnInExpr(n.Operand, oldCol, newCol)
		for _, w := range n.Whens {
			renameColumnInExpr(w.Cond, oldCol, newCol)
			renameColumnInExpr(w.Then, oldCol, newCol)
		}
		renameColumnInExpr(n.Else, oldCol, newCol)
	case *CastExpr:
		renameColumnInExpr(n.Expr, oldCol, newCol)
	}
}

// ============================================================================
// Comprehensive SQLite3 Binary & Logical Integrity Check
// ============================================================================

func (p *pager) runIntegrityCheck() ([]string, error) {
	var issues []string
	addIssue := func(format string, args ...any) {
		issues = append(issues, fmt.Sprintf(format, args...))
	}

	hdr := p.currentHeader()
	if err := hdr.Validate(); err != nil {
		addIssue("header invalid: %v", err)
		return issues, nil
	}

	totalPages := p.currentPageCount()
	if totalPages == 0 {
		addIssue("database has 0 pages")
		return issues, nil
	}
	if hdr.DatabaseSizePages != 0 && hdr.VersionValidFor == hdr.FileChangeCounter && hdr.DatabaseSizePages != totalPages {
		addIssue("header page count %d does not match actual page count %d", hdr.DatabaseSizePages, totalPages)
	}

	visited := make([]string, totalPages+1)
	markPage := func(pgno uint32, owner string) bool {
		if pgno == 0 || pgno > totalPages {
			addIssue("page %d referenced by %s out of range (1..%d)", pgno, owner, totalPages)
			return false
		}
		if visited[pgno] != "" {
			addIssue("page %d multiply referenced by %s and %s", pgno, visited[pgno], owner)
			return false
		}
		visited[pgno] = owner
		return true
	}

	markOverflow := func(firstOvf uint32, owner string) {
		cur := firstOvf
		for cur != 0 {
			if !markPage(cur, owner+":overflow") {
				return
			}
			pg, err := p.readPage(cur)
			if err != nil {
				addIssue("overflow page %d read error: %v", cur, err)
				return
			}
			cur = binary.BigEndian.Uint32(pg[0:4])
		}
	}

	// 1. Walk freelist
	freeCount := uint32(0)
	trunk := hdr.FirstFreelistTrunkPage
	for trunk != 0 {
		if !markPage(trunk, "freelist-trunk") {
			break
		}
		freeCount++
		pg, err := p.readPage(trunk)
		if err != nil {
			addIssue("freelist trunk %d read error: %v", trunk, err)
			break
		}
		nextTrunk := binary.BigEndian.Uint32(pg[0:4])
		leafCount := binary.BigEndian.Uint32(pg[4:8])
		maxLeaves := uint32((p.usableSize() - 8) / 4)
		if leafCount > maxLeaves {
			addIssue("freelist trunk %d invalid leaf count %d", trunk, leafCount)
			break
		}
		for i := uint32(0); i < leafCount; i++ {
			pos := 8 + int(i)*4
			leafPg := binary.BigEndian.Uint32(pg[pos : pos+4])
			if markPage(leafPg, "freelist-leaf") {
				freeCount++
			}
		}
		trunk = nextTrunk
	}
	if freeCount != hdr.TotalFreelistPages {
		addIssue("freelist page count mismatch: walked %d, header says %d", freeCount, hdr.TotalFreelistPages)
	}

	// Helper to verify a Table B+Tree structurally and check strict rowid ordering.
	checkTableTree := func(rootPg uint32, name string, isRoot1 bool) map[int64][]Value {
		rows := make(map[int64][]Value)
		hasPrev := false
		var prevRowID int64

		var walk func(pgno uint32, isRoot bool, hasMin bool, minExclusive int64, hasMax bool, maxInclusive int64)
		walk = func(pgno uint32, isRoot bool, hasMin bool, minExclusive int64, hasMax bool, maxInclusive int64) {
			if !markPage(pgno, "table:"+name) {
				return
			}
			pg, err := p.parseBTreePage(pgno, false)
			if err != nil {
				addIssue("table %s page %d corrupt: %v", name, pgno, err)
				return
			}
			if !isRoot && pg.pageType == PageTypeLeafTable && len(pg.tableLeaf) == 0 {
				addIssue("table %s non-root leaf page %d has 0 cells", name, pgno)
			}
			if !isRoot && pg.pageType == PageTypeInteriorTable && len(pg.tableInterior) == 0 {
				addIssue("table %s non-root interior page %d has 0 cells", name, pgno)
			}
			switch pg.pageType {
			case PageTypeLeafTable:
				for _, c := range pg.tableLeaf {
					if hasPrev && c.rowid <= prevRowID {
						addIssue("table %s page %d rowid %d out of order after %d", name, pgno, c.rowid, prevRowID)
					}
					if hasMin && c.rowid <= minExclusive {
						addIssue("table %s page %d rowid %d <= parent lower divider %d", name, pgno, c.rowid, minExclusive)
					}
					if hasMax && c.rowid > maxInclusive {
						addIssue("table %s page %d rowid %d > parent upper divider %d", name, pgno, c.rowid, maxInclusive)
					}
					prevRowID = c.rowid
					hasPrev = true
					if c.overflowPage != 0 {
						markOverflow(c.overflowPage, "table:"+name)
					}
					full, err := p.readFullPayload(c.localPayload, c.payloadLen, c.overflowPage)
					if err != nil {
						addIssue("table %s row %d overflow error: %v", name, c.rowid, err)
						continue
					}
					vals, err := DecodeRecord(full)
					if err != nil {
						addIssue("table %s row %d record corrupt: %v", name, c.rowid, err)
						continue
					}
					rows[c.rowid] = vals
				}
			case PageTypeInteriorTable:
				curHasMin := hasMin
				curMin := minExclusive
				for _, c := range pg.tableInterior {
					walk(c.leftChild, false, curHasMin, curMin, true, c.key)
					curHasMin = true
					curMin = c.key
				}
				walk(pg.rightChild, false, curHasMin, curMin, hasMax, maxInclusive)
			default:
				addIssue("table %s page %d has non-table page type 0x%02x", name, pgno, pg.pageType)
			}
		}
		walk(rootPg, true, false, 0, false, 0)
		return rows
	}

	// 2. Verify Page 1 (sqlite_schema)
	checkTableTree(1, "sqlite_schema", true)

	cat, err := p.loadCatalog()
	if err != nil {
		addIssue("catalog parse error: %v", err)
		return issues, nil
	}

	// Sort table names for deterministic checking.
	var tblNames []string
	for k := range cat.tables {
		tblNames = append(tblNames, k)
	}
	sort.Strings(tblNames)

	// 3. Verify every user/system table and its indexes
	for _, tKey := range tblNames {
		ts := cat.tables[tKey]
		if ts.WithoutRowID {
			p.checkWithoutRowIDTableAndIndexes(ts, markPage, markOverflow, addIssue)
			continue
		}
		rawTableRows := checkTableTree(ts.RootPage, ts.Name, false)
		tableRows := make(map[int64][]Value, len(rawTableRows))
		for rowid, rawVals := range rawTableRows {
			logicalVals, derr := decodeTableLogicalValues(ts, rowid, rawVals)
			if derr != nil {
				addIssue("table %s row %d generated column decode failed: %v", ts.Name, rowid, derr)
				continue
			}
			tableRows[rowid] = logicalVals
		}

		// Verify NOT NULL & STRICT constraints on decoded rows
		for rowid, vals := range tableRows {
			for ci, col := range ts.Columns {
				v := vals[ci]
				if col.NotNull && v.IsNull() {
					addIssue("table %s row %d violates NOT NULL on column %s", ts.Name, rowid, col.Name)
				}
			}
			checkStrictTableRowIntegrity(ts, fmt.Sprintf("row %d", rowid), vals, addIssue)
		}

		// Verify all indexes on ts
		for _, idx := range ts.Indexes {
			expectedIndexRows := 0
			for rid, vals := range tableRows {
				matched, merr := indexRowMatchesWhere(ts, idx, rid, true, vals)
				if merr != nil {
					addIssue("index %s WHERE eval failed on row %d: %v", idx.Name, rid, merr)
					continue
				}
				if matched {
					expectedIndexRows++
				}
			}

			indexCount := 0
			var prevKeys []Value
			var walkIdx func(pgno uint32, isRoot bool)
			walkIdx = func(pgno uint32, isRoot bool) {
				if !markPage(pgno, "index:"+idx.Name) {
					return
				}
				pg, err := p.parseBTreePage(pgno, true)
				if err != nil {
					addIssue("index %s page %d corrupt: %v", idx.Name, pgno, err)
					return
				}
				if !isRoot && pg.pageType == PageTypeLeafIndex && len(pg.indexLeaf) == 0 {
					addIssue("index %s non-root leaf page %d has 0 cells", idx.Name, pgno)
				}
				if !isRoot && pg.pageType == PageTypeInteriorIndex && len(pg.indexInterior) == 0 {
					addIssue("index %s non-root interior page %d has 0 cells", idx.Name, pgno)
				}

				visitEntry := func(ic indexCell) {
					if ic.overflowPage != 0 {
						markOverflow(ic.overflowPage, "index:"+idx.Name)
					}
					if prevKeys != nil {
						cmp := compareIndexFull(prevKeys, ic.keys, idx.Desc)
						if cmp >= 0 {
							addIssue("index %s keys out of sort order at page %d", idx.Name, pgno)
						}
						if idx.Unique && len(idx.ColIndices) > 0 {
							allNonNull := true
							for j := 0; j < len(idx.ColIndices); j++ {
								if ic.keys[j].IsNull() || prevKeys[j].IsNull() {
									allNonNull = false
									break
								}
							}
							if allNonNull && compareIndexPrefix(ic.keys, prevKeys[:len(idx.ColIndices)], idx.Desc) == 0 {
								addIssue("unique index %s has duplicate key", idx.Name)
							}
						}
					}
					prevKeys = ic.keys
					indexCount++

					if len(ic.keys) != len(idx.ColIndices)+1 {
						addIssue("index %s entry arity %d != %d", idx.Name, len(ic.keys), len(idx.ColIndices)+1)
						return
					}
					rid := ic.keys[len(ic.keys)-1].Int64()
					tVals, exists := tableRows[rid]
					if !exists {
						addIssue("row %d missing from table %s but present in index %s", rid, ts.Name, idx.Name)
						return
					}
					if idx.IsPartial {
						matched, merr := indexRowMatchesWhere(ts, idx, rid, true, tVals)
						if merr != nil || !matched {
							addIssue("row %d in partial index %s does not satisfy WHERE predicate", rid, idx.Name)
							return
						}
					}
					wantKeys, kerr := evalIndexKeyCols(ts, idx, rid, true, tVals)
					if kerr != nil {
						addIssue("index %s row %d key eval failed: %v", idx.Name, rid, kerr)
						return
					}
					for j := range idx.ColIndices {
						if CompareValues(ic.keys[j], wantKeys[j]) != 0 {
							addIssue("index %s row %d column %d value mismatch against table %s", idx.Name, rid, j, ts.Name)
						}
					}
				}

				switch pg.pageType {
				case PageTypeLeafIndex:
					for _, ic := range pg.indexLeaf {
						visitEntry(ic)
					}
				case PageTypeInteriorIndex:
					for _, ic := range pg.indexInterior {
						walkIdx(ic.leftChild, false)
						visitEntry(ic.entry)
					}
					walkIdx(pg.rightChild, false)
				default:
					addIssue("index %s page %d has non-index page type 0x%02x", idx.Name, pgno, pg.pageType)
				}
			}
			walkIdx(idx.RootPage, true)
			if indexCount != expectedIndexRows {
				addIssue("row count mismatch between table %s (%d matching) and index %s (%d)",
					ts.Name, expectedIndexRows, idx.Name, indexCount)
			}
		}
	}

	// 4. Verify pointer-map pages if auto_vacuum != 0, and verify zero leaked / unreferenced pages
	p.validatePtrmapIntegrity(visited, addIssue)
	for pgno := uint32(1); pgno <= totalPages; pgno++ {
		if visited[pgno] == "" {
			addIssue("Page %d is never used", pgno)
		}
	}

	if len(issues) == 0 {
		return []string{"ok"}, nil
	}
	return issues, nil
}
