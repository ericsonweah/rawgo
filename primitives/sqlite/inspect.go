package sqlite

import (
	"encoding/binary"
	"io"
	"os"
	"sort"
	"strings"
)

// Version is the semantic version of RawGo's standalone SQLite3 engine primitive.
const Version = "v0.10.0"

// GeneratedColumnReport summarizes a GENERATED ALWAYS AS (<expr>) [VIRTUAL | STORED] column.
type GeneratedColumnReport struct {
	Name   string
	Type   string
	Expr   string
	Stored bool
}

// Stat1Entry represents a row persisted by ANALYZE in sqlite_stat1(tbl, idx, stat).
type Stat1Entry struct {
	Table string
	Index string
	Stat  string
}

// Stat4Entry represents a multi-column histogram/sample row persisted by ANALYZE
// in sqlite_stat4(tbl, idx, neq, nlt, ndlt, sample).
type Stat4Entry struct {
	Table        string
	Index        string
	NEq          []int64
	NLt          []int64
	NDLt         []int64
	SampleValues []Value
}

// ColumnReport summarizes a table column discovered when inspecting a SQLite3 database file.
type ColumnReport struct {
	Name            string
	Type            string
	NotNull         bool
	PrimaryKey      bool
	Default         string
	Generated       bool
	GeneratedStored bool
	GeneratedExpr   string
}

// TableReport summarizes a user or system table discovered in sqlite_schema.
type TableReport struct {
	Name             string
	RootPage         uint32
	WithoutRowID     bool
	RowCount         int64
	SQL              string
	Columns          []ColumnReport
	GeneratedColumns []GeneratedColumnReport
	Stat1Entries     []Stat1Entry
	Stat4Entries     []Stat4Entry
}

// IndexReport summarizes an explicit or automatic B-Tree index in sqlite_schema.
type IndexReport struct {
	Name      string
	Table     string
	RootPage  uint32
	Unique    bool
	AutoIndex bool
	Partial   bool
	WhereSQL  string
	SQL       string
}

// TriggerReport summarizes a SQLite trigger persisted in sqlite_schema.
type TriggerReport struct {
	Name  string
	Table string
	SQL   string
}

// ViewReport summarizes a SQLite view persisted in sqlite_schema.
type ViewReport struct {
	Name string
	SQL  string
}

// VirtualTableReport summarizes an FTS or R-Tree virtual table persisted in sqlite_schema.
type VirtualTableReport struct {
	Name             string
	Module           string
	Columns          []string
	UnindexedColumns []string
	RowCount         int64
	SQL              string
}

// PageBreakdown counts each physical page role in the database file.
type PageBreakdown struct {
	TableLeafPages     uint32
	TableInteriorPages uint32
	IndexLeafPages     uint32
	IndexInteriorPages uint32
	OverflowPages      uint32
	FreelistPages      uint32
	PointerMapPages    uint32
}

// WALSummary reports the on-disk Write-Ahead Log (<path>-wal) state when inspecting a database file.
type WALSummary struct {
	Enabled           bool
	FileExists        bool
	Path              string
	FileSizeBytes     int64
	Magic             uint32
	CheckpointSeq     uint32
	Salt1             uint32
	Salt2             uint32
	TotalFrames       uint32
	CommittedFrames   uint32
	UncommittedFrames uint32
}

// FileReport contains full binary format metadata, schema objects, page statistics,
// WAL status, and integrity verification results for an on-disk SQLite3 file.
type FileReport struct {
	Path              string
	FileSizeBytes     int64
	Header            Header
	PageCount         uint32
	AutoVacuumMode    string
	FreelistCount     uint32
	JournalMode       string
	WALEnabled        bool
	WALFrameCount     uint32
	WAL               WALSummary
	Schema            []SchemaObject
	Tables            []TableReport
	Indexes           []IndexReport
	Triggers          []TriggerReport
	Views             []ViewReport
	VirtualTables     []VirtualTableReport
	Stat1Entries      []Stat1Entry
	Stat4Entries      []Stat4Entry
	Pages             PageBreakdown
	IntegrityOK       bool
	IntegrityMessages []string
}

// DatabaseSummary is an alias for FileReport providing database and WAL inspection metadata.
type DatabaseSummary = FileReport

// InspectFile opens an on-disk SQLite3 database file in read-only mode, decodes its
// 100-byte v3 header (and any active <path>-wal Write-Ahead Log), enumerates sqlite_schema
// tables and indexes, classifies B-Tree pages, and runs a complete IntegrityCheck.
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

	walPath := path + "-wal"
	walSummary := WALSummary{
		Enabled: p.journalMode == "wal" || p.header.WriteVersion == 2 || p.header.ReadVersion == 2,
		Path:    walPath,
	}
	if walSt, werr := os.Stat(walPath); werr == nil {
		walSummary.FileExists = true
		walSummary.FileSizeBytes = walSt.Size()
		if walSt.Size() >= WALHeaderSize {
			if wf, ferr := os.Open(walPath); ferr == nil {
				var rawHdr [WALHeaderSize]byte
				if _, rerr := io.ReadFull(wf, rawHdr[:]); rerr == nil {
					if whdr, perr := ParseWALHeader(rawHdr[:]); perr == nil && whdr.PageSize > 0 {
						walSummary.Enabled = true
						walSummary.Magic = whdr.Magic
						walSummary.CheckpointSeq = whdr.CheckpointSeq
						walSummary.Salt1 = whdr.Salt1
						walSummary.Salt2 = whdr.Salt2
						frameBytes := int64(WALFrameHeaderSize) + int64(whdr.PageSize)
						walSummary.TotalFrames = uint32((walSt.Size() - WALHeaderSize) / frameBytes)
					}
				}
				_ = wf.Close()
			}
		}
	}
	if p.wal != nil {
		maxF, totalF, ckptSeq, _, _ := p.wal.currentCommittedState()
		walSummary.Enabled = true
		walSummary.CommittedFrames = maxF
		if walSummary.CheckpointSeq == 0 && ckptSeq != 0 {
			walSummary.CheckpointSeq = ckptSeq
		}
		if totalF > walSummary.TotalFrames {
			walSummary.TotalFrames = totalF
		}
		if walSummary.TotalFrames >= maxF {
			walSummary.UncommittedFrames = walSummary.TotalFrames - maxF
		}
	}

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
		isShadow := isVirtualShadowTable(cat, ts.Name)

		if !isShadow {
			var rowCount int64
			if ts.WithoutRowID {
				rowCount, _ = p.clusteredCount(ts.RootPage)
			} else {
				_ = p.tableScan(ts.RootPage, func(_ int64, _ []byte) (bool, error) {
					rowCount++
					return true, nil
				})
			}

			cols := make([]ColumnReport, len(ts.Columns))
			var genCols []GeneratedColumnReport
			for i, c := range ts.Columns {
				genExpr := ""
				if c.IsGenerated {
					if c.GeneratedRaw != "" {
						genExpr = c.GeneratedRaw
					} else if c.GeneratedExpr != nil {
						genExpr = formatExprSQL(c.GeneratedExpr)
					}
					genCols = append(genCols, GeneratedColumnReport{
						Name:   c.Name,
						Type:   c.TypeName,
						Expr:   genExpr,
						Stored: c.GeneratedStored,
					})
				}
				cols[i] = ColumnReport{
					Name:            c.Name,
					Type:            c.TypeName,
					NotNull:         c.NotNull,
					PrimaryKey:      c.PrimaryKeyOrd > 0,
					Default:         c.DefaultRaw,
					Generated:       c.IsGenerated,
					GeneratedStored: c.GeneratedStored,
					GeneratedExpr:   genExpr,
				}
			}
			var tblStats []Stat1Entry
			for _, se := range cat.stat1Entries {
				if strings.EqualFold(se.Table, ts.Name) {
					tblStats = append(tblStats, se)
				}
			}
			var tblStat4 []Stat4Entry
			for _, s4 := range cat.stat4Entries {
				if strings.EqualFold(s4.Table, ts.Name) {
					tblStat4 = append(tblStat4, cloneStat4Entry(s4))
				}
			}
			tables = append(tables, TableReport{
				Name:             ts.Name,
				RootPage:         ts.RootPage,
				WithoutRowID:     ts.WithoutRowID,
				RowCount:         rowCount,
				SQL:              ts.SQL,
				Columns:          cols,
				GeneratedColumns: genCols,
				Stat1Entries:     tblStats,
				Stat4Entries:     tblStat4,
			})
		}

		for _, idx := range ts.Indexes {
			countTreePages(p, idx.RootPage, &breakdown)
			if !isShadow {
				indexes = append(indexes, IndexReport{
					Name:      idx.Name,
					Table:     idx.Table,
					RootPage:  idx.RootPage,
					Unique:    idx.Unique,
					AutoIndex: idx.AutoIndex,
					Partial:   idx.IsPartial,
					WhereSQL:  extractIndexWhereSQL(idx),
					SQL:       idx.SQL,
				})
			}
		}
	}

	var triggers []TriggerReport
	for _, trg := range cat.triggerOrder {
		triggers = append(triggers, TriggerReport{
			Name:  trg.Name,
			Table: trg.TblName,
			SQL:   trg.SQL,
		})
	}

	var viewKeys []string
	for k := range cat.views {
		viewKeys = append(viewKeys, k)
	}
	sort.Strings(viewKeys)
	var views []ViewReport
	for _, k := range viewKeys {
		vs := cat.views[k]
		views = append(views, ViewReport{
			Name: vs.Name,
			SQL:  vs.SQL,
		})
	}

	var vtabKeys []string
	for k := range cat.vtabs {
		vtabKeys = append(vtabKeys, k)
	}
	sort.Strings(vtabKeys)
	var vtabs []VirtualTableReport
	for _, k := range vtabKeys {
		vt := cat.vtabs[k]
		rc, _ := countVTabRows(p, cat, vt)
		colsCopy := make([]string, len(vt.ColNames))
		copy(colsCopy, vt.ColNames)
		var unindexedCols []string
		for _, c := range vt.Columns {
			if c.Unindexed {
				unindexedCols = append(unindexedCols, c.Name)
			}
		}
		mod := vt.OriginalModule
		if mod == "" {
			mod = vt.Module
		}
		vtabs = append(vtabs, VirtualTableReport{
			Name:             vt.Name,
			Module:           mod,
			Columns:          colsCopy,
			UnindexedColumns: unindexedCols,
			RowCount:         rc,
			SQL:              vt.SQL,
		})
	}

	curHdr := p.currentHeader()
	curPages := p.currentPageCount()
	breakdown.FreelistPages = curHdr.TotalFreelistPages
	if curHdr.LargestRootPage > 0 {
		for pgno := uint32(2); pgno <= curPages; pgno++ {
			if p.isPtrmapPage(pgno) {
				breakdown.PointerMapPages++
			}
		}
	}
	autoVacMode := "none"
	if curHdr.LargestRootPage > 0 {
		if curHdr.IncrementalVacuum != 0 {
			autoVacMode = "incremental"
		} else {
			autoVacMode = "full"
		}
	}

	schemaCopy := make([]SchemaObject, len(cat.objects))
	copy(schemaCopy, cat.objects)

	stat1Copy := make([]Stat1Entry, len(cat.stat1Entries))
	copy(stat1Copy, cat.stat1Entries)
	stat4Copy := cloneStat4Entries(cat.stat4Entries)

	return &FileReport{
		Path:              path,
		FileSizeBytes:     st.Size(),
		Header:            curHdr,
		PageCount:         curPages,
		AutoVacuumMode:    autoVacMode,
		FreelistCount:     curHdr.TotalFreelistPages,
		JournalMode:       p.journalMode,
		WALEnabled:        walSummary.Enabled,
		WALFrameCount:     walSummary.CommittedFrames,
		WAL:               walSummary,
		Schema:            schemaCopy,
		Tables:            tables,
		Indexes:           indexes,
		Triggers:          triggers,
		Views:             views,
		VirtualTables:     vtabs,
		Stat1Entries:      stat1Copy,
		Stat4Entries:      stat4Copy,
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
