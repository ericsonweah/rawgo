package sqlite

import (
	"encoding/binary"
	"os"
	"sort"
)

// ColumnReport summarizes a table column discovered when inspecting a SQLite3 database file.
type ColumnReport struct {
	Name       string
	Type       string
	NotNull    bool
	PrimaryKey bool
	Default    string
}

// TableReport summarizes a user or system table discovered in sqlite_schema.
type TableReport struct {
	Name     string
	RootPage uint32
	RowCount int64
	SQL      string
	Columns  []ColumnReport
}

// IndexReport summarizes an explicit or automatic B-Tree index in sqlite_schema.
type IndexReport struct {
	Name      string
	Table     string
	RootPage  uint32
	Unique    bool
	AutoIndex bool
	SQL       string
}

// PageBreakdown counts each physical page role in the database file.
type PageBreakdown struct {
	TableLeafPages     uint32
	TableInteriorPages uint32
	IndexLeafPages     uint32
	IndexInteriorPages uint32
	OverflowPages      uint32
	FreelistPages      uint32
}

// FileReport contains full binary format metadata, schema objects, page statistics,
// and integrity verification results for an on-disk SQLite3 file.
type FileReport struct {
	Path              string
	FileSizeBytes     int64
	Header            Header
	PageCount         uint32
	Schema            []SchemaObject
	Tables            []TableReport
	Indexes           []IndexReport
	Pages             PageBreakdown
	IntegrityOK       bool
	IntegrityMessages []string
}

// InspectFile opens an on-disk SQLite3 database file in read-only mode, decodes its
// 100-byte v3 header, enumerates sqlite_schema tables and indexes, classifies B-Tree pages,
// and runs a complete IntegrityCheck.
func InspectFile(path string) (*FileReport, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}

	p, err := openPager(path, true)
	if err != nil {
		return nil, err
	}
	defer p.close()

	cat, err := p.loadCatalog()
	if err != nil {
		return nil, err
	}

	msgs, err := p.runIntegrityCheck()
	if err != nil {
		return nil, err
	}
	ok := len(msgs) == 1 && msgs[0] == "ok"

	var breakdown PageBreakdown
	countTreePages(p, 1, &breakdown)

	var tblKeys []string
	for k := range cat.tables {
		tblKeys = append(tblKeys, k)
	}
	sort.Strings(tblKeys)

	var tables []TableReport
	var indexes []IndexReport

	for _, k := range tblKeys {
		ts := cat.tables[k]
		countTreePages(p, ts.RootPage, &breakdown)

		var rowCount int64
		_ = p.tableScan(ts.RootPage, func(_ int64, _ []byte) (bool, error) {
			rowCount++
			return true, nil
		})

		cols := make([]ColumnReport, len(ts.Columns))
		for i, c := range ts.Columns {
			cols[i] = ColumnReport{
				Name:       c.Name,
				Type:       c.TypeName,
				NotNull:    c.NotNull,
				PrimaryKey: c.PrimaryKeyOrd > 0,
				Default:    c.DefaultRaw,
			}
		}
		tables = append(tables, TableReport{
			Name:     ts.Name,
			RootPage: ts.RootPage,
			RowCount: rowCount,
			SQL:      ts.SQL,
			Columns:  cols,
		})

		for _, idx := range ts.Indexes {
			countTreePages(p, idx.RootPage, &breakdown)
			indexes = append(indexes, IndexReport{
				Name:      idx.Name,
				Table:     idx.Table,
				RootPage:  idx.RootPage,
				Unique:    idx.Unique,
				AutoIndex: idx.AutoIndex,
				SQL:       idx.SQL,
			})
		}
	}

	breakdown.FreelistPages = p.header.TotalFreelistPages

	schemaCopy := make([]SchemaObject, len(cat.objects))
	copy(schemaCopy, cat.objects)

	return &FileReport{
		Path:              path,
		FileSizeBytes:     st.Size(),
		Header:            p.header,
		PageCount:         p.pageCount,
		Schema:            schemaCopy,
		Tables:            tables,
		Indexes:           indexes,
		Pages:             breakdown,
		IntegrityOK:       ok,
		IntegrityMessages: msgs,
	}, nil
}

func countTreePages(p *pager, rootPg uint32, stats *PageBreakdown) {
	visited := make(map[uint32]bool)
	countOverflow := func(ovf uint32) {
		cur := ovf
		for cur != 0 && !visited[cur] {
			visited[cur] = true
			stats.OverflowPages++
			pg, err := p.readPage(cur)
			if err != nil {
				return
			}
			cur = binary.BigEndian.Uint32(pg[0:4])
		}
	}
	var walk func(pgno uint32)
	walk = func(pgno uint32) {
		if pgno == 0 || visited[pgno] {
			return
		}
		visited[pgno] = true
		pg, err := p.parseBTreePage(pgno, false)
		if err != nil {
			return
		}
		switch pg.pageType {
		case PageTypeLeafTable:
			stats.TableLeafPages++
			for _, c := range pg.tableLeaf {
				if c.overflowPage != 0 {
					countOverflow(c.overflowPage)
				}
			}
		case PageTypeInteriorTable:
			stats.TableInteriorPages++
			for _, c := range pg.tableInterior {
				walk(c.leftChild)
			}
			walk(pg.rightChild)
		case PageTypeLeafIndex:
			stats.IndexLeafPages++
			for _, c := range pg.indexLeaf {
				if c.overflowPage != 0 {
					countOverflow(c.overflowPage)
				}
			}
		case PageTypeInteriorIndex:
			stats.IndexInteriorPages++
			for _, c := range pg.indexInterior {
				if c.entry.overflowPage != 0 {
					countOverflow(c.entry.overflowPage)
				}
				walk(c.leftChild)
			}
			walk(pg.rightChild)
		}
	}
	walk(rootPg)
}
