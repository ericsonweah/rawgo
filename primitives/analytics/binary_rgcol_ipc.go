package analytics

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strings"
	"time"
)

var (
	// ErrInvalidRGColFormat is returned when a .rgcol binary file has an invalid magic header, footer, or checksum.
	ErrInvalidRGColFormat = errors.New("analytics: invalid .rgcol binary columnar format")
	// ErrInvalidIPCStream is returned when an RGIPC binary stream frame is malformed or fails integrity verification.
	ErrInvalidIPCStream = errors.New("analytics: invalid RGIPC binary columnar stream")
)

var (
	rgcolMagic = [8]byte{'R', 'G', 'C', 'O', 'L', 0x01, 0x00, 0x00}
	rgipcMagic = [8]byte{'R', 'G', 'I', 'P', 'C', 0x01, 0x00, 0x00}
)

// RGColEncoding identifies the binary encoding used for a column chunk.
type RGColEncoding uint8

const (
	EncodingPlain          RGColEncoding = 1
	EncodingDictionaryRLE  RGColEncoding = 2
	EncodingBitPackedBool  RGColEncoding = 3
	EncodingDeltaRLEInt64  RGColEncoding = 4
)

// RGColColumnSchema describes a column in a .rgcol file or RGIPC stream, including schema evolution metadata.
type RGColColumnSchema struct {
	Name         string     `json:"name"`
	Type         ColumnType `json:"type"`
	Nullable     bool       `json:"nullable"`
	DefaultValue any        `json:"default_value,omitempty"`
	Aliases      []string   `json:"aliases,omitempty"`
}

// RGColChunkStats stores per-row-group column chunk offsets, encodings, checksums, and min/max zone-map statistics.
type RGColChunkStats struct {
	ColumnName string        `json:"column_name"`
	ColumnType ColumnType    `json:"column_type"`
	Encoding   RGColEncoding `json:"encoding"`
	ByteOffset int64         `json:"byte_offset"`
	ByteLength int64         `json:"byte_length"`
	RowCount   int           `json:"row_count"`
	NullCount  int           `json:"null_count"`
	HasMinMax  bool          `json:"has_min_max"`
	MinFloat   float64       `json:"min_float,omitempty"`
	MaxFloat   float64       `json:"max_float,omitempty"`
	MinString  string        `json:"min_string,omitempty"`
	MaxString  string        `json:"max_string,omitempty"`
	SHA256     string        `json:"sha256"`
}

// RGColRowGroupMeta describes a horizontal partition (row group) of columnar chunks inside a .rgcol file.
type RGColRowGroupMeta struct {
	Index    int               `json:"index"`
	RowCount int               `json:"row_count"`
	Pks      []string          `json:"pks"`
	Chunks   []RGColChunkStats `json:"chunks"`
}

// RGColFooter is the Parquet-style footer written at the end of a .rgcol binary file.
type RGColFooter struct {
	Version   int                 `json:"version"`
	TableName string              `json:"table_name"`
	Schema    []RGColColumnSchema `json:"schema"`
	TotalRows int                 `json:"total_rows"`
	RowGroups []RGColRowGroupMeta `json:"row_groups"`
	CreatedAt time.Time           `json:"created_at"`
}

// RGColWriteOptions configures .rgcol file generation.
type RGColWriteOptions struct {
	RowGroupSize int                 `json:"row_group_size,omitempty"`
	Schema       []RGColColumnSchema `json:"schema,omitempty"`
}

// RGColReadOptions configures predicate pushdown, column projection, and schema evolution when reading .rgcol or RGIPC data.
type RGColReadOptions struct {
	Columns      []string            `json:"columns,omitempty"`
	Where        []Filter            `json:"where,omitempty"`
	EvolveSchema []RGColColumnSchema `json:"evolve_schema,omitempty"`
	Limit        int                 `json:"limit,omitempty"`
}

// RGColStats reports compression, predicate pushdown, and I/O statistics for a .rgcol or RGIPC operation.
type RGColStats struct {
	TableName        string  `json:"table_name"`
	TotalRows        int     `json:"total_rows"`
	RowsReturned     int     `json:"rows_returned"`
	RowGroupsTotal   int     `json:"row_groups_total"`
	RowGroupsScanned int     `json:"row_groups_scanned"`
	RowGroupsPruned  int     `json:"row_groups_pruned"`
	ColumnsTotal     int     `json:"columns_total"`
	ColumnsDecoded   int     `json:"columns_decoded"`
	TotalBytes       int64   `json:"total_bytes"`
	BytesDecoded     int64   `json:"bytes_decoded"`
	DurationMs       float64 `json:"duration_ms"`
}

// ExportRGCol serializes a table from Engine into the .rgcol binary columnar format (with Dictionary + RLE + Bit-Packing and Footer ZoneMaps).
func (e *Engine) ExportRGCol(tableName string, w io.Writer, opts ...RGColWriteOptions) (*RGColStats, error) {
	start := time.Now()
	if e == nil || w == nil {
		return nil, ErrInvalidQuery
	}
	var cfg RGColWriteOptions
	if len(opts) > 0 {
		cfg = opts[0]
	}
	if cfg.RowGroupSize <= 0 {
		cfg.RowGroupSize = 1024
	}

	e.mu.RLock()
	tbl, ok := e.tables[strings.TrimSpace(tableName)]
	e.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrTableNotFound, tableName)
	}

	tbl.mu.RLock()
	defer tbl.mu.RUnlock()

	// Collect active (non-deleted) row indices
	activeRows := make([]int, 0, tbl.ActiveCount)
	for r := 0; r < tbl.TotalCount; r++ {
		if !tbl.isDeletedLocked(r) {
			activeRows = append(activeRows, r)
		}
	}

	colOrder := make([]string, len(tbl.ColumnOrder))
	copy(colOrder, tbl.ColumnOrder)
	sort.Strings(colOrder)

	schema := make([]RGColColumnSchema, 0, len(colOrder))
	for _, cName := range colOrder {
		col := tbl.Columns[cName]
		schema = append(schema, RGColColumnSchema{
			Name:     cName,
			Type:     col.Type,
			Nullable: true,
		})
	}
	if len(cfg.Schema) > 0 {
		// Merge user-provided defaults/aliases into schema
		byName := make(map[string]RGColColumnSchema, len(cfg.Schema))
		for _, s := range cfg.Schema {
			byName[s.Name] = s
		}
		for i := range schema {
			if over, ok := byName[schema[i].Name]; ok {
				schema[i].DefaultValue = over.DefaultValue
				schema[i].Aliases = over.Aliases
			}
		}
	}

	var buf bytes.Buffer
	// 1. Write leading 8-byte magic header
	buf.Write(rgcolMagic[:])

	pkCol := tbl.Columns[tbl.PrimaryKey]
	rowGroups := make([]RGColRowGroupMeta, 0, (len(activeRows)/cfg.RowGroupSize)+1)
	for rgIdx, offset := 0, 0; offset < len(activeRows); rgIdx, offset = rgIdx+1, offset+cfg.RowGroupSize {
		end := offset + cfg.RowGroupSize
		if end > len(activeRows) {
			end = len(activeRows)
		}
		rgRows := activeRows[offset:end]
		pks := make([]string, len(rgRows))
		for i, rIdx := range rgRows {
			if pkCol != nil {
				pks[i] = pkCol.stringAt(rIdx)
			}
		}

		chunks := make([]RGColChunkStats, 0, len(colOrder))
		for _, cName := range colOrder {
			col := tbl.Columns[cName]
			chunkBytes, stats := encodeRGColChunk(col, rgRows)
			byteOffset := int64(buf.Len())
			buf.Write(chunkBytes)
			stats.ByteOffset = byteOffset
			stats.ByteLength = int64(len(chunkBytes))
			chunks = append(chunks, stats)
		}

		rowGroups = append(rowGroups, RGColRowGroupMeta{
			Index:    rgIdx,
			RowCount: len(rgRows),
			Pks:      pks,
			Chunks:   chunks,
		})
	}

	footer := RGColFooter{
		Version:   1,
		TableName: tbl.Name,
		Schema:    schema,
		TotalRows: len(activeRows),
		RowGroups: rowGroups,
		CreatedAt: time.Now().UTC(),
	}
	footerBytes, err := json.Marshal(footer)
	if err != nil {
		return nil, err
	}
	buf.Write(footerBytes)

	var footerLenBuf [4]byte
	binary.LittleEndian.PutUint32(footerLenBuf[:], uint32(len(footerBytes)))
	buf.Write(footerLenBuf[:])
	buf.Write(rgcolMagic[:])

	totalBytes := int64(buf.Len())
	if _, err := w.Write(buf.Bytes()); err != nil {
		return nil, err
	}

	return &RGColStats{
		TableName:        tbl.Name,
		TotalRows:        len(activeRows),
		RowsReturned:     len(activeRows),
		RowGroupsTotal:   len(rowGroups),
		RowGroupsScanned: len(rowGroups),
		ColumnsTotal:     len(schema),
		ColumnsDecoded:   len(schema),
		TotalBytes:       totalBytes,
		BytesDecoded:     totalBytes,
		DurationMs:       float64(time.Since(start).Microseconds()) / 1000.0,
	}, nil
}

// QueryRGCol executes a columnar query directly against a .rgcol binary payload with
// row-group min/max predicate pushdown, column projection pushdown, and schema evolution.
func QueryRGCol(r io.Reader, opts RGColReadOptions) (QueryResult, *RGColStats, error) {
	start := time.Now()
	if r == nil {
		return QueryResult{}, nil, ErrInvalidRGColFormat
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return QueryResult{}, nil, err
	}
	if len(data) < 20 {
		return QueryResult{}, nil, ErrInvalidRGColFormat
	}
	if !bytes.Equal(data[:8], rgcolMagic[:]) || !bytes.Equal(data[len(data)-8:], rgcolMagic[:]) {
		return QueryResult{}, nil, ErrInvalidRGColFormat
	}
	footerLen := int(binary.LittleEndian.Uint32(data[len(data)-12 : len(data)-8]))
	footerStart := len(data) - 12 - footerLen
	if footerStart < 8 {
		return QueryResult{}, nil, ErrInvalidRGColFormat
	}

	var footer RGColFooter
	if err := json.Unmarshal(data[footerStart:len(data)-12], &footer); err != nil {
		return QueryResult{}, nil, fmt.Errorf("%w: %v", ErrInvalidRGColFormat, err)
	}

	// Build evolved schema mapping
	fileColMap := make(map[string]RGColColumnSchema, len(footer.Schema))
	aliasToFileCol := make(map[string]string)
	for _, s := range footer.Schema {
		fileColMap[s.Name] = s
		aliasToFileCol[s.Name] = s.Name
		for _, al := range s.Aliases {
			aliasToFileCol[al] = s.Name
		}
	}

	effectiveSchema := make([]RGColColumnSchema, 0, len(footer.Schema)+len(opts.EvolveSchema))
	seenCols := make(map[string]bool)
	if len(opts.EvolveSchema) > 0 {
		for _, es := range opts.EvolveSchema {
			for _, al := range es.Aliases {
				if _, ok := fileColMap[al]; ok {
					aliasToFileCol[es.Name] = al
				}
			}
			effectiveSchema = append(effectiveSchema, es)
			seenCols[es.Name] = true
		}
	}
	for _, fs := range footer.Schema {
		// Check if fs.Name was aliased to a new evolved name
		alreadyMapped := false
		for _, es := range opts.EvolveSchema {
			if aliasToFileCol[es.Name] == fs.Name {
				alreadyMapped = true
				break
			}
		}
		if !alreadyMapped && !seenCols[fs.Name] {
			effectiveSchema = append(effectiveSchema, fs)
			seenCols[fs.Name] = true
		}
	}

	// Determine needed columns (projection + filter columns)
	projectedSet := make(map[string]bool)
	if len(opts.Columns) > 0 {
		for _, c := range opts.Columns {
			projectedSet[strings.TrimSpace(c)] = true
		}
	} else {
		for _, s := range effectiveSchema {
			projectedSet[s.Name] = true
		}
	}
	neededFileCols := make(map[string]bool)
	for c := range projectedSet {
		if fc, ok := aliasToFileCol[c]; ok {
			neededFileCols[fc] = true
		}
	}
	for _, f := range opts.Where {
		if fc, ok := aliasToFileCol[f.Column]; ok {
			neededFileCols[fc] = true
		} else {
			neededFileCols[f.Column] = true
		}
	}

	stats := &RGColStats{
		TableName:      footer.TableName,
		TotalRows:      footer.TotalRows,
		RowGroupsTotal: len(footer.RowGroups),
		ColumnsTotal:   len(effectiveSchema),
		ColumnsDecoded: len(neededFileCols),
		TotalBytes:     int64(len(data)),
	}

	var rowsOut []map[string]any
	for _, rg := range footer.RowGroups {
		chunkByName := make(map[string]RGColChunkStats, len(rg.Chunks))
		for _, ch := range rg.Chunks {
			chunkByName[ch.ColumnName] = ch
		}

		// Row-Group Zone-Map Predicate Pushdown
		if canPruneRGColRowGroup(chunkByName, aliasToFileCol, effectiveSchema, opts.Where) {
			stats.RowGroupsPruned++
			continue
		}
		stats.RowGroupsScanned++

		// Decode only needed columns in this row group
		decodedCols := make(map[string][]any, len(neededFileCols))
		for fcName := range neededFileCols {
			ch, ok := chunkByName[fcName]
			if !ok {
				continue
			}
			if ch.ByteOffset < 8 || ch.ByteOffset+ch.ByteLength > int64(footerStart) {
				return QueryResult{}, nil, ErrInvalidRGColFormat
			}
			chunkBytes := data[ch.ByteOffset : ch.ByteOffset+ch.ByteLength]
			sum := sha256.Sum256(chunkBytes)
			if hex.EncodeToString(sum[:]) != ch.SHA256 {
				return QueryResult{}, nil, fmt.Errorf("%w: chunk checksum mismatch on column %s", ErrInvalidRGColFormat, fcName)
			}
			vals, err := decodeRGColChunk(ch, chunkBytes)
			if err != nil {
				return QueryResult{}, nil, err
			}
			decodedCols[fcName] = vals
			stats.BytesDecoded += ch.ByteLength
		}

		// Reconstruct rows and evaluate row-level filters + schema evolution
		for rIdx := 0; rIdx < rg.RowCount; rIdx++ {
			row := make(map[string]any, len(effectiveSchema))
			for _, colSchema := range effectiveSchema {
				fcName := aliasToFileCol[colSchema.Name]
				var val any
				if vals, ok := decodedCols[fcName]; ok && rIdx < len(vals) {
					val = vals[rIdx]
				}
				if val == nil && colSchema.DefaultValue != nil {
					val = colSchema.DefaultValue
				}
				if val != nil {
					val = coerceEvolvedValue(val, colSchema.Type)
				}
				row[colSchema.Name] = val
			}
			if !matchesRGColRowFilters(row, opts.Where) {
				continue
			}
			if len(opts.Columns) > 0 {
				projected := make(map[string]any, len(opts.Columns))
				for _, c := range opts.Columns {
					projected[c] = row[c]
				}
				rowsOut = append(rowsOut, projected)
			} else {
				rowsOut = append(rowsOut, row)
			}
			if opts.Limit > 0 && len(rowsOut) >= opts.Limit {
				break
			}
		}
		if opts.Limit > 0 && len(rowsOut) >= opts.Limit {
			break
		}
	}

	stats.RowsReturned = len(rowsOut)
	stats.DurationMs = float64(time.Since(start).Microseconds()) / 1000.0
	return QueryResult{
		Table:          footer.TableName,
		Rows:           rowsOut,
		ScannedRows:    stats.RowsReturned,
		MatchedRows:    len(rowsOut),
		PrunedSegments: stats.RowGroupsPruned,
		ElapsedMicros:  time.Since(start).Microseconds(),
	}, stats, nil
}

// ImportRGCol reads a .rgcol binary file (applying any predicate pushdown or schema evolution in opts)
// and materializes the resulting rows into tableName on Engine.
func (e *Engine) ImportRGCol(tableName string, r io.Reader, opts ...RGColReadOptions) (*RGColStats, error) {
	if e == nil {
		return nil, ErrClosed
	}
	var ro RGColReadOptions
	if len(opts) > 0 {
		ro = opts[0]
	}
	qRes, stats, err := QueryRGCol(r, ro)
	if err != nil {
		return nil, err
	}
	target := strings.TrimSpace(tableName)
	if target == "" {
		target = qRes.Table
	}
	if target == "" {
		target = "imported_rgcol"
	}
	if len(qRes.Rows) > 0 {
		if _, err := e.InsertBatch(target, qRes.Rows); err != nil {
			return nil, err
		}
	}
	stats.TableName = target
	return stats, nil
}

// =============================================================================
// Arrow-Style Streaming Binary IPC Framing (`RGIPC\x01`)
// =============================================================================

const (
	ipcFrameSchema      uint8 = 1
	ipcFrameRecordBatch uint8 = 2
	ipcFrameEOS         uint8 = 3
)

type ipcSchemaHeader struct {
	TableName string              `json:"table_name"`
	Schema    []RGColColumnSchema `json:"schema"`
}

type ipcBatchHeader struct {
	RowCount int               `json:"row_count"`
	Pks      []string          `json:"pks"`
	Chunks   []RGColChunkStats `json:"chunks"`
}

// ExportIPCStream streams a table over w as self-describing Arrow-style binary IPC frames
// (`Schema` frame -> N `RecordBatch` columnar frames -> `EOS` frame).
func (e *Engine) ExportIPCStream(tableName string, w io.Writer, batchSize int) (*RGColStats, error) {
	start := time.Now()
	if e == nil || w == nil {
		return nil, ErrInvalidQuery
	}
	if batchSize <= 0 {
		batchSize = 512
	}

	e.mu.RLock()
	tbl, ok := e.tables[strings.TrimSpace(tableName)]
	e.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrTableNotFound, tableName)
	}

	tbl.mu.RLock()
	defer tbl.mu.RUnlock()

	activeRows := make([]int, 0, tbl.ActiveCount)
	for r := 0; r < tbl.TotalCount; r++ {
		if !tbl.isDeletedLocked(r) {
			activeRows = append(activeRows, r)
		}
	}
	colOrder := make([]string, len(tbl.ColumnOrder))
	copy(colOrder, tbl.ColumnOrder)
	sort.Strings(colOrder)

	schema := make([]RGColColumnSchema, 0, len(colOrder))
	for _, cName := range colOrder {
		col := tbl.Columns[cName]
		schema = append(schema, RGColColumnSchema{
			Name:     cName,
			Type:     col.Type,
			Nullable: true,
		})
	}

	var totalBytes int64
	// 1. Write 8-byte stream magic
	n, err := w.Write(rgipcMagic[:])
	if err != nil {
		return nil, err
	}
	totalBytes += int64(n)

	// 2. Write Schema frame
	schemaPayload, _ := json.Marshal(ipcSchemaHeader{
		TableName: tbl.Name,
		Schema:    schema,
	})
	fw, err := writeIPCFrame(w, ipcFrameSchema, schemaPayload)
	if err != nil {
		return nil, err
	}
	totalBytes += fw

	// 3. Stream RecordBatch frames
	pkCol := tbl.Columns[tbl.PrimaryKey]
	batches := 0
	for offset := 0; offset < len(activeRows); offset += batchSize {
		end := offset + batchSize
		if end > len(activeRows) {
			end = len(activeRows)
		}
		batchRows := activeRows[offset:end]
		pks := make([]string, len(batchRows))
		for i, rIdx := range batchRows {
			if pkCol != nil {
				pks[i] = pkCol.stringAt(rIdx)
			}
		}

		var bodyBuf bytes.Buffer
		chunks := make([]RGColChunkStats, 0, len(colOrder))
		for _, cName := range colOrder {
			col := tbl.Columns[cName]
			cBytes, st := encodeRGColChunk(col, batchRows)
			st.ByteOffset = int64(bodyBuf.Len())
			st.ByteLength = int64(len(cBytes))
			bodyBuf.Write(cBytes)
			chunks = append(chunks, st)
		}

		hdrBytes, _ := json.Marshal(ipcBatchHeader{
			RowCount: len(batchRows),
			Pks:      pks,
			Chunks:   chunks,
		})
		var frameBuf bytes.Buffer
		var hdrLen [4]byte
		binary.LittleEndian.PutUint32(hdrLen[:], uint32(len(hdrBytes)))
		frameBuf.Write(hdrLen[:])
		frameBuf.Write(hdrBytes)
		frameBuf.Write(bodyBuf.Bytes())

		bw, err := writeIPCFrame(w, ipcFrameRecordBatch, frameBuf.Bytes())
		if err != nil {
			return nil, err
		}
		totalBytes += bw
		batches++
	}

	// 4. Write EOS frame
	ew, err := writeIPCFrame(w, ipcFrameEOS, nil)
	if err != nil {
		return nil, err
	}
	totalBytes += ew

	return &RGColStats{
		TableName:        tbl.Name,
		TotalRows:        len(activeRows),
		RowsReturned:     len(activeRows),
		RowGroupsTotal:   batches,
		RowGroupsScanned: batches,
		ColumnsTotal:     len(schema),
		ColumnsDecoded:   len(schema),
		TotalBytes:       totalBytes,
		BytesDecoded:     totalBytes,
		DurationMs:       float64(time.Since(start).Microseconds()) / 1000.0,
	}, nil
}

// ImportIPCStream reads an Arrow-style RGIPC binary stream from r (applying optional predicate pushdown
// and schema evolution) and ingests the decoded rows into tableName on Engine.
func (e *Engine) ImportIPCStream(tableName string, r io.Reader, opts ...RGColReadOptions) (*RGColStats, error) {
	start := time.Now()
	if e == nil || r == nil {
		return nil, ErrInvalidIPCStream
	}
	var ro RGColReadOptions
	if len(opts) > 0 {
		ro = opts[0]
	}

	var magic [8]byte
	if _, err := io.ReadFull(r, magic[:]); err != nil || !bytes.Equal(magic[:], rgipcMagic[:]) {
		return nil, ErrInvalidIPCStream
	}

	var schemaHdr ipcSchemaHeader
	stats := &RGColStats{TotalBytes: 8}
	var allRows []map[string]any

	for {
		fType, payload, frameBytes, err := readIPCFrame(r)
		if err != nil {
			return nil, err
		}
		stats.TotalBytes += frameBytes
		if fType == ipcFrameEOS {
			break
		}
		if fType == ipcFrameSchema {
			if err := json.Unmarshal(payload, &schemaHdr); err != nil {
				return nil, ErrInvalidIPCStream
			}
			continue
		}
		if fType != ipcFrameRecordBatch {
			return nil, ErrInvalidIPCStream
		}
		if len(payload) < 4 {
			return nil, ErrInvalidIPCStream
		}
		hdrLen := int(binary.LittleEndian.Uint32(payload[:4]))
		if 4+hdrLen > len(payload) {
			return nil, ErrInvalidIPCStream
		}
		var bHdr ipcBatchHeader
		if err := json.Unmarshal(payload[4:4+hdrLen], &bHdr); err != nil {
			return nil, ErrInvalidIPCStream
		}
		body := payload[4+hdrLen:]
		stats.TotalRows += bHdr.RowCount
		stats.RowGroupsTotal++

		// Build column map for this batch
		chunkByName := make(map[string]RGColChunkStats, len(bHdr.Chunks))
		for _, ch := range bHdr.Chunks {
			chunkByName[ch.ColumnName] = ch
		}

		aliasToFileCol := make(map[string]string)
		for _, s := range schemaHdr.Schema {
			aliasToFileCol[s.Name] = s.Name
			for _, al := range s.Aliases {
				aliasToFileCol[al] = s.Name
			}
		}
		effectiveSchema := schemaHdr.Schema
		if len(ro.EvolveSchema) > 0 {
			for _, es := range ro.EvolveSchema {
				for _, al := range es.Aliases {
					aliasToFileCol[es.Name] = al
				}
			}
			effectiveSchema = ro.EvolveSchema
		}

		if canPruneRGColRowGroup(chunkByName, aliasToFileCol, effectiveSchema, ro.Where) {
			stats.RowGroupsPruned++
			continue
		}
		stats.RowGroupsScanned++

		decodedCols := make(map[string][]any, len(bHdr.Chunks))
		for _, ch := range bHdr.Chunks {
			if ch.ByteOffset < 0 || ch.ByteOffset+ch.ByteLength > int64(len(body)) {
				return nil, ErrInvalidIPCStream
			}
			cBytes := body[ch.ByteOffset : ch.ByteOffset+ch.ByteLength]
			vals, err := decodeRGColChunk(ch, cBytes)
			if err != nil {
				return nil, err
			}
			decodedCols[ch.ColumnName] = vals
			stats.BytesDecoded += ch.ByteLength
		}

		for rIdx := 0; rIdx < bHdr.RowCount; rIdx++ {
			row := make(map[string]any, len(effectiveSchema))
			for _, colSchema := range effectiveSchema {
				fcName := aliasToFileCol[colSchema.Name]
				if fcName == "" {
					fcName = colSchema.Name
				}
				var val any
				if vals, ok := decodedCols[fcName]; ok && rIdx < len(vals) {
					val = vals[rIdx]
				}
				if val == nil && colSchema.DefaultValue != nil {
					val = colSchema.DefaultValue
				}
				if val != nil {
					val = coerceEvolvedValue(val, colSchema.Type)
				}
				row[colSchema.Name] = val
			}
			if !matchesRGColRowFilters(row, ro.Where) {
				continue
			}
			allRows = append(allRows, row)
		}
	}

	target := strings.TrimSpace(tableName)
	if target == "" {
		target = schemaHdr.TableName
	}
	if target == "" {
		target = "imported_ipc"
	}
	if len(allRows) > 0 {
		if _, err := e.InsertBatch(target, allRows); err != nil {
			return nil, err
		}
	}
	stats.TableName = target
	stats.RowsReturned = len(allRows)
	stats.ColumnsTotal = len(schemaHdr.Schema)
	stats.ColumnsDecoded = len(schemaHdr.Schema)
	stats.DurationMs = float64(time.Since(start).Microseconds()) / 1000.0
	return stats, nil
}

func writeIPCFrame(w io.Writer, frameType uint8, payload []byte) (int64, error) {
	sum := sha256.Sum256(payload)
	var hdr [1 + 4 + 32]byte
	hdr[0] = frameType
	binary.LittleEndian.PutUint32(hdr[1:5], uint32(len(payload)))
	copy(hdr[5:37], sum[:])
	if _, err := w.Write(hdr[:]); err != nil {
		return 0, err
	}
	if len(payload) > 0 {
		if _, err := w.Write(payload); err != nil {
			return int64(len(hdr)), err
		}
	}
	return int64(len(hdr) + len(payload)), nil
}

func readIPCFrame(r io.Reader) (uint8, []byte, int64, error) {
	var hdr [1 + 4 + 32]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, 0, err
	}
	fType := hdr[0]
	pLen := int(binary.LittleEndian.Uint32(hdr[1:5]))
	var payload []byte
	if pLen > 0 {
		payload = make([]byte, pLen)
		if _, err := io.ReadFull(r, payload); err != nil {
			return 0, nil, 0, err
		}
	}
	sum := sha256.Sum256(payload)
	if !bytes.Equal(sum[:], hdr[5:37]) {
		return 0, nil, 0, fmt.Errorf("%w: frame SHA-256 mismatch", ErrInvalidIPCStream)
	}
	return fType, payload, int64(len(hdr) + pLen), nil
}

// =============================================================================
// Columnar Chunk Binary Encoder / Decoder (Dictionary + RLE + Bit-Packing)
// =============================================================================

func encodeRGColChunk(col *Column, rows []int) ([]byte, RGColChunkStats) {
	rowCount := len(rows)
	nullBitmap := make([]byte, (rowCount+7)/8)
	nullCount := 0

	stats := RGColChunkStats{
		ColumnName: col.Name,
		ColumnType: col.Type,
		RowCount:   rowCount,
	}

	for i, rIdx := range rows {
		if col.IsNull(rIdx) {
			nullBitmap[i/8] |= 1 << (uint(i) % 8)
			nullCount++
		}
	}
	stats.NullCount = nullCount

	var payloadBuf bytes.Buffer
	// Write null bitmap length + bytes
	var nbLen [4]byte
	binary.LittleEndian.PutUint32(nbLen[:], uint32(len(nullBitmap)))
	payloadBuf.Write(nbLen[:])
	payloadBuf.Write(nullBitmap)

	switch col.Type {
	case TypeString:
		stats.Encoding = EncodingDictionaryRLE
		// Build local chunk dictionary + RLE runs of dictionary codes
		localDict := make([]string, 0, 16)
		localCode := make(map[string]uint32, 16)
		codes := make([]uint32, 0, rowCount-nullCount)
		for i, rIdx := range rows {
			if (nullBitmap[i/8] & (1 << (uint(i) % 8))) != 0 {
				continue
			}
			var s string
			if rIdx < len(col.Codes) && int(col.Codes[rIdx]) < len(col.Dict) {
				s = col.Dict[col.Codes[rIdx]]
			}
			if !stats.HasMinMax {
				stats.HasMinMax = true
				stats.MinString = s
				stats.MaxString = s
			} else {
				if s < stats.MinString {
					stats.MinString = s
				}
				if s > stats.MaxString {
					stats.MaxString = s
				}
			}
			code, ok := localCode[s]
			if !ok {
				code = uint32(len(localDict))
				localDict = append(localDict, s)
				localCode[s] = code
			}
			codes = append(codes, code)
		}
		// Write dictionary count + entries
		var dCount [4]byte
		binary.LittleEndian.PutUint32(dCount[:], uint32(len(localDict)))
		payloadBuf.Write(dCount[:])
		for _, s := range localDict {
			var sLen [4]byte
			binary.LittleEndian.PutUint32(sLen[:], uint32(len(s)))
			payloadBuf.Write(sLen[:])
			payloadBuf.WriteString(s)
		}
		// RLE encode codes: (runLen uint32, code uint32)
		var runs [][2]uint32
		for _, c := range codes {
			if len(runs) > 0 && runs[len(runs)-1][1] == c {
				runs[len(runs)-1][0]++
			} else {
				runs = append(runs, [2]uint32{1, c})
			}
		}
		var rCount [4]byte
		binary.LittleEndian.PutUint32(rCount[:], uint32(len(runs)))
		payloadBuf.Write(rCount[:])
		for _, run := range runs {
			var pair [8]byte
			binary.LittleEndian.PutUint32(pair[0:4], run[0])
			binary.LittleEndian.PutUint32(pair[4:8], run[1])
			payloadBuf.Write(pair[:])
		}

	case TypeBool:
		stats.Encoding = EncodingBitPackedBool
		packed := make([]byte, (rowCount+7)/8)
		for i, rIdx := range rows {
			if (nullBitmap[i/8] & (1 << (uint(i) % 8))) != 0 {
				continue
			}
			b := rIdx < len(col.BoolVals) && col.BoolVals[rIdx] != 0
			if b {
				packed[i/8] |= 1 << (uint(i) % 8)
			}
			fv := 0.0
			if b {
				fv = 1.0
			}
			updateChunkNumericStats(&stats, fv)
		}
		payloadBuf.Write(packed)

	case TypeInt64, TypeTimestamp:
		stats.Encoding = EncodingDeltaRLEInt64
		vals := make([]int64, 0, rowCount-nullCount)
		for i, rIdx := range rows {
			if (nullBitmap[i/8] & (1 << (uint(i) % 8))) != 0 {
				continue
			}
			var v int64
			if rIdx < len(col.IntVals) {
				v = col.IntVals[rIdx]
			}
			vals = append(vals, v)
			updateChunkNumericStats(&stats, float64(v))
		}
		// RLE encode consecutive identical int64 values
		type intRun struct {
			count uint32
			val   int64
		}
		var runs []intRun
		for _, v := range vals {
			if len(runs) > 0 && runs[len(runs)-1].val == v {
				runs[len(runs)-1].count++
			} else {
				runs = append(runs, intRun{count: 1, val: v})
			}
		}
		var rCount [4]byte
		binary.LittleEndian.PutUint32(rCount[:], uint32(len(runs)))
		payloadBuf.Write(rCount[:])
		for _, run := range runs {
			var entry [12]byte
			binary.LittleEndian.PutUint32(entry[0:4], run.count)
			binary.LittleEndian.PutUint64(entry[4:12], uint64(run.val))
			payloadBuf.Write(entry[:])
		}

	case TypeFloat64:
		stats.Encoding = EncodingPlain
		for i, rIdx := range rows {
			if (nullBitmap[i/8] & (1 << (uint(i) % 8))) != 0 {
				continue
			}
			var v float64
			if rIdx < len(col.FloatVals) {
				v = col.FloatVals[rIdx]
			}
			updateChunkNumericStats(&stats, v)
			var b8 [8]byte
			binary.LittleEndian.PutUint64(b8[:], math.Float64bits(v))
			payloadBuf.Write(b8[:])
		}
	}

	if !stats.HasMinMax {
		stats.MinFloat = 0
		stats.MaxFloat = 0
	}
	raw := payloadBuf.Bytes()
	sum := sha256.Sum256(raw)
	stats.SHA256 = hex.EncodeToString(sum[:])
	return raw, stats
}

func updateChunkNumericStats(st *RGColChunkStats, fv float64) {
	if !st.HasMinMax {
		st.HasMinMax = true
		st.MinFloat = fv
		st.MaxFloat = fv
		return
	}
	if fv < st.MinFloat {
		st.MinFloat = fv
	}
	if fv > st.MaxFloat {
		st.MaxFloat = fv
	}
}

func decodeRGColChunk(st RGColChunkStats, data []byte) ([]any, error) {
	if len(data) < 4 {
		return nil, ErrInvalidRGColFormat
	}
	nbLen := int(binary.LittleEndian.Uint32(data[:4]))
	if 4+nbLen > len(data) {
		return nil, ErrInvalidRGColFormat
	}
	nullBitmap := data[4 : 4+nbLen]
	pos := 4 + nbLen
	out := make([]any, st.RowCount)

	switch st.Encoding {
	case EncodingDictionaryRLE:
		if pos+4 > len(data) {
			return nil, ErrInvalidRGColFormat
		}
		dCount := int(binary.LittleEndian.Uint32(data[pos : pos+4]))
		pos += 4
		dict := make([]string, dCount)
		for i := 0; i < dCount; i++ {
			if pos+4 > len(data) {
				return nil, ErrInvalidRGColFormat
			}
			sLen := int(binary.LittleEndian.Uint32(data[pos : pos+4]))
			pos += 4
			if pos+sLen > len(data) {
				return nil, ErrInvalidRGColFormat
			}
			dict[i] = string(data[pos : pos+sLen])
			pos += sLen
		}
		if pos+4 > len(data) {
			return nil, ErrInvalidRGColFormat
		}
		rCount := int(binary.LittleEndian.Uint32(data[pos : pos+4]))
		pos += 4
		var codes []uint32
		for i := 0; i < rCount; i++ {
			if pos+8 > len(data) {
				return nil, ErrInvalidRGColFormat
			}
			cnt := int(binary.LittleEndian.Uint32(data[pos : pos+4]))
			code := binary.LittleEndian.Uint32(data[pos+4 : pos+8])
			pos += 8
			for j := 0; j < cnt; j++ {
				codes = append(codes, code)
			}
		}
		cIdx := 0
		for r := 0; r < st.RowCount; r++ {
			if (nullBitmap[r/8] & (1 << (uint(r) % 8))) != 0 {
				out[r] = nil
				continue
			}
			if cIdx < len(codes) && int(codes[cIdx]) < len(dict) {
				out[r] = dict[codes[cIdx]]
			}
			cIdx++
		}

	case EncodingBitPackedBool:
		packed := data[pos:]
		for r := 0; r < st.RowCount; r++ {
			if (nullBitmap[r/8] & (1 << (uint(r) % 8))) != 0 {
				out[r] = nil
				continue
			}
			if r/8 < len(packed) {
				out[r] = (packed[r/8] & (1 << (uint(r) % 8))) != 0
			}
		}

	case EncodingDeltaRLEInt64:
		if pos+4 > len(data) {
			return nil, ErrInvalidRGColFormat
		}
		rCount := int(binary.LittleEndian.Uint32(data[pos : pos+4]))
		pos += 4
		var vals []int64
		for i := 0; i < rCount; i++ {
			if pos+12 > len(data) {
				return nil, ErrInvalidRGColFormat
			}
			cnt := int(binary.LittleEndian.Uint32(data[pos : pos+4]))
			v := int64(binary.LittleEndian.Uint64(data[pos+4 : pos+12]))
			pos += 12
			for j := 0; j < cnt; j++ {
				vals = append(vals, v)
			}
		}
		vIdx := 0
		for r := 0; r < st.RowCount; r++ {
			if (nullBitmap[r/8] & (1 << (uint(r) % 8))) != 0 {
				out[r] = nil
				continue
			}
			if vIdx < len(vals) {
				if st.ColumnType == TypeTimestamp {
					out[r] = time.Unix(0, vals[vIdx]).UTC()
				} else {
					out[r] = vals[vIdx]
				}
			}
			vIdx++
		}

	case EncodingPlain:
		for r := 0; r < st.RowCount; r++ {
			if (nullBitmap[r/8] & (1 << (uint(r) % 8))) != 0 {
				out[r] = nil
				continue
			}
			if pos+8 > len(data) {
				return nil, ErrInvalidRGColFormat
			}
			bits := binary.LittleEndian.Uint64(data[pos : pos+8])
			pos += 8
			out[r] = math.Float64frombits(bits)
		}
	}

	return out, nil
}

func canPruneRGColRowGroup(chunks map[string]RGColChunkStats, aliasToFile map[string]string, schema []RGColColumnSchema, filters []Filter) bool {
	if len(filters) == 0 {
		return false
	}
	for _, f := range filters {
		fcName := aliasToFile[f.Column]
		if fcName == "" {
			fcName = f.Column
		}
		ch, ok := chunks[fcName]
		if !ok || !ch.HasMinMax {
			continue
		}
		op := strings.ToUpper(strings.TrimSpace(f.Operator))
		if ch.ColumnType == TypeString {
			sv := fmt.Sprint(f.Value)
			switch op {
			case "=", "==", "EQ":
				if sv < ch.MinString || sv > ch.MaxString {
					return true
				}
			case ">", "GT":
				if ch.MaxString <= sv {
					return true
				}
			case ">=", "GTE":
				if ch.MaxString < sv {
					return true
				}
			case "<", "LT":
				if ch.MinString >= sv {
					return true
				}
			case "<=", "LTE":
				if ch.MinString > sv {
					return true
				}
			}
		} else {
			fv, ok := coerceToFloat64(f.Value)
			if !ok {
				continue
			}
			switch op {
			case "=", "==", "EQ":
				if fv < ch.MinFloat || fv > ch.MaxFloat {
					return true
				}
			case ">", "GT":
				if ch.MaxFloat <= fv {
					return true
				}
			case ">=", "GTE":
				if ch.MaxFloat < fv {
					return true
				}
			case "<", "LT":
				if ch.MinFloat >= fv {
					return true
				}
			case "<=", "LTE":
				if ch.MinFloat > fv {
					return true
				}
			}
		}
	}
	return false
}

func coerceEvolvedValue(val any, target ColumnType) any {
	switch target {
	case TypeFloat64:
		if fv, ok := coerceToFloat64(val); ok {
			return fv
		}
	case TypeInt64:
		if iv, ok := coerceToInt64(val); ok {
			return iv
		}
	case TypeString:
		return fmt.Sprint(val)
	}
	return val
}

func matchesRGColRowFilters(row map[string]any, filters []Filter) bool {
	for _, f := range filters {
		val := row[f.Column]
		op := strings.ToUpper(strings.TrimSpace(f.Operator))
		switch op {
		case "=", "==", "EQ":
			if fv1, ok1 := coerceToFloat64(val); ok1 {
				if fv2, ok2 := coerceToFloat64(f.Value); ok2 {
					if fv1 != fv2 {
						return false
					}
					continue
				}
			}
			if fmt.Sprint(val) != fmt.Sprint(f.Value) {
				return false
			}
		case "!=", "<>", "NEQ":
			if fmt.Sprint(val) == fmt.Sprint(f.Value) {
				return false
			}
		case ">", "GT":
			fv1, ok1 := coerceToFloat64(val)
			fv2, ok2 := coerceToFloat64(f.Value)
			if !ok1 || !ok2 || !(fv1 > fv2) {
				return false
			}
		case ">=", "GTE":
			fv1, ok1 := coerceToFloat64(val)
			fv2, ok2 := coerceToFloat64(f.Value)
			if !ok1 || !ok2 || !(fv1 >= fv2) {
				return false
			}
		case "<", "LT":
			fv1, ok1 := coerceToFloat64(val)
			fv2, ok2 := coerceToFloat64(f.Value)
			if !ok1 || !ok2 || !(fv1 < fv2) {
				return false
			}
		case "<=", "LTE":
			fv1, ok1 := coerceToFloat64(val)
			fv2, ok2 := coerceToFloat64(f.Value)
			if !ok1 || !ok2 || !(fv1 <= fv2) {
				return false
			}
		}
	}
	return true
}
