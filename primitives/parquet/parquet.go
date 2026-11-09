package parquet

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/crc32"
)

var (
	ErrInvalidFile     = errors.New("parquet: invalid RGPQ magic header or footer")
	ErrChecksumFailed  = errors.New("parquet: RGPQ footer CRC32 checksum mismatch")
	ErrSchemaMismatch  = errors.New("parquet: column type or row count mismatch")
)

// ColumnType identifies the physical data type of a columnar chunk.
type ColumnType string

const (
	ColInt64  ColumnType = "INT64"
	ColString ColumnType = "STRING"
)

// ColumnSchema defines a column in a columnar table.
type ColumnSchema struct {
	Name string     `json:"name"`
	Type ColumnType `json:"type"`
}

// ZoneMap stores per-RowGroup column statistics for predicate pushdown.
type ZoneMap struct {
	MinInt int64  `json:"min_int,omitempty"`
	MaxInt int64  `json:"max_int,omitempty"`
	MinStr string `json:"min_str,omitempty"`
	MaxStr string `json:"max_str,omitempty"`
}

// ColumnChunkMeta describes a compressed column page inside a RowGroup.
type ColumnChunkMeta struct {
	Name     string     `json:"name"`
	Type     ColumnType `json:"type"`
	Encoding string     `json:"encoding"`
	Offset   int        `json:"offset"`
	Length   int        `json:"length"`
	Zone     ZoneMap    `json:"zone"`
}

// RowGroupMeta describes a horizontal partition of rows stored in columnar chunks.
type RowGroupMeta struct {
	NumRows int               `json:"num_rows"`
	Columns []ColumnChunkMeta `json:"columns"`
}

// FileFooter is serialized at the end of an RGPQ columnar file.
type FileFooter struct {
	Schema    []ColumnSchema `json:"schema"`
	RowGroups []RowGroupMeta `json:"row_groups"`
}

// EncodeDeltaZigZag encodes a slice of int64 values using first-order delta + ZigZag Uvarint compression.
func EncodeDeltaZigZag(vals []int64) ([]byte, ZoneMap) {
	if len(vals) == 0 {
		return nil, ZoneMap{}
	}
	var buf []byte
	var tmp [binary.MaxVarintLen64]byte
	n := binary.PutVarint(tmp[:], vals[0])
	buf = append(buf, tmp[:n]...)

	minV, maxV := vals[0], vals[0]
	prev := vals[0]
	for _, v := range vals[1:] {
		if v < minV {
			minV = v
		}
		if v > maxV {
			maxV = v
		}
		delta := v - prev
		prev = v
		n := binary.PutVarint(tmp[:], delta)
		buf = append(buf, tmp[:n]...)
	}
	return buf, ZoneMap{MinInt: minV, MaxInt: maxV}
}

// DecodeDeltaZigZag decompresses count int64 values from a Delta-ZigZag-VarInt byte slice.
func DecodeDeltaZigZag(data []byte, count int) ([]int64, error) {
	if count == 0 {
		return nil, nil
	}
	out := make([]int64, count)
	r := bytes.NewReader(data)
	first, err := binary.ReadVarint(r)
	if err != nil {
		return nil, err
	}
	out[0] = first
	prev := first
	for i := 1; i < count; i++ {
		delta, err := binary.ReadVarint(r)
		if err != nil {
			return nil, err
		}
		prev += delta
		out[i] = prev
	}
	return out, nil
}

// EncodeDictionaryRLE compresses a string column using a deduplicated dictionary + Run-Length Encoding.
func EncodeDictionaryRLE(vals []string) ([]byte, ZoneMap) {
	if len(vals) == 0 {
		return nil, ZoneMap{}
	}
	dictMap := make(map[string]uint32)
	var dict []string
	ordinals := make([]uint32, len(vals))
	minS, maxS := vals[0], vals[0]

	for i, s := range vals {
		if s < minS {
			minS = s
		}
		if s > maxS {
			maxS = s
		}
		idx, ok := dictMap[s]
		if !ok {
			idx = uint32(len(dict))
			dictMap[s] = idx
			dict = append(dict, s)
		}
		ordinals[i] = idx
	}

	var buf bytes.Buffer
	var tmp [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(tmp[:], uint64(len(dict)))
	buf.Write(tmp[:n])
	for _, entry := range dict {
		n := binary.PutUvarint(tmp[:], uint64(len(entry)))
		buf.Write(tmp[:n])
		buf.WriteString(entry)
	}

	// RLE over ordinals: pairs of (runLength, dictIndex)
	runOrd := ordinals[0]
	runLen := uint64(1)
	var runs [][2]uint64
	for _, ord := range ordinals[1:] {
		if ord == runOrd {
			runLen++
		} else {
			runs = append(runs, [2]uint64{runLen, uint64(runOrd)})
			runOrd = ord
			runLen = 1
		}
	}
	runs = append(runs, [2]uint64{runLen, uint64(runOrd)})

	n = binary.PutUvarint(tmp[:], uint64(len(runs)))
	buf.Write(tmp[:n])
	for _, r := range runs {
		n1 := binary.PutUvarint(tmp[:], r[0])
		buf.Write(tmp[:n1])
		n2 := binary.PutUvarint(tmp[:], r[1])
		buf.Write(tmp[:n2])
	}
	return buf.Bytes(), ZoneMap{MinStr: minS, MaxStr: maxS}
}

// DecodeDictionaryRLE decompresses a Dictionary+RLE string column chunk.
func DecodeDictionaryRLE(data []byte, count int) ([]string, error) {
	if count == 0 {
		return nil, nil
	}
	r := bytes.NewReader(data)
	dictLen, err := binary.ReadUvarint(r)
	if err != nil {
		return nil, err
	}
	dict := make([]string, dictLen)
	for i := uint64(0); i < dictLen; i++ {
		sLen, err := binary.ReadUvarint(r)
		if err != nil {
			return nil, err
		}
		b := make([]byte, sLen)
		if _, err := r.Read(b); err != nil {
			return nil, err
		}
		dict[i] = string(b)
	}
	numRuns, err := binary.ReadUvarint(r)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, count)
	for i := uint64(0); i < numRuns; i++ {
		runLen, err := binary.ReadUvarint(r)
		if err != nil {
			return nil, err
		}
		ord, err := binary.ReadUvarint(r)
		if err != nil || ord >= uint64(len(dict)) {
			return nil, ErrInvalidFile
		}
		val := dict[ord]
		for j := uint64(0); j < runLen; j++ {
			out = append(out, val)
		}
	}
	return out, nil
}

// Writer builds an RGPQ columnar file across one or more RowGroups.
type Writer struct {
	schema []ColumnSchema
	buf    bytes.Buffer
	footer FileFooter
}

// NewWriter creates a columnar RGPQ file writer with the given schema.
func NewWriter(schema []ColumnSchema) *Writer {
	w := &Writer{
		schema: schema,
		footer: FileFooter{Schema: schema},
	}
	w.buf.WriteString("RGPQ")
	return w
}

// WriteRowGroup appends a horizontal batch of rows partitioned into compressed column chunks.
func (w *Writer) WriteRowGroup(intCols map[string][]int64, strCols map[string][]string, numRows int) error {
	if numRows <= 0 {
		return nil
	}
	var rg RowGroupMeta
	rg.NumRows = numRows

	for _, col := range w.schema {
		offset := w.buf.Len()
		switch col.Type {
		case ColInt64:
			vals := intCols[col.Name]
			if len(vals) != numRows {
				return ErrSchemaMismatch
			}
			encoded, zone := EncodeDeltaZigZag(vals)
			w.buf.Write(encoded)
			rg.Columns = append(rg.Columns, ColumnChunkMeta{
				Name:     col.Name,
				Type:     ColInt64,
				Encoding: "DELTA_ZIGZAG_VARINT",
				Offset:   offset,
				Length:   len(encoded),
				Zone:     zone,
			})
		case ColString:
			vals := strCols[col.Name]
			if len(vals) != numRows {
				return ErrSchemaMismatch
			}
			encoded, zone := EncodeDictionaryRLE(vals)
			w.buf.Write(encoded)
			rg.Columns = append(rg.Columns, ColumnChunkMeta{
				Name:     col.Name,
				Type:     ColString,
				Encoding: "DICT_RLE",
				Offset:   offset,
				Length:   len(encoded),
				Zone:     zone,
			})
		}
	}
	w.footer.RowGroups = append(w.footer.RowGroups, rg)
	return nil
}

// Bytes finalizes the RGPQ file with a JSON FileFooter, 4-byte footer length, 4-byte CRC32, and trailing "RGPQ" magic.
func (w *Writer) Bytes() ([]byte, error) {
	footerBytes, err := json.Marshal(w.footer)
	if err != nil {
		return nil, err
	}
	out := make([]byte, w.buf.Len())
	copy(out, w.buf.Bytes())
	out = append(out, footerBytes...)

	var tail [12]byte
	binary.LittleEndian.PutUint32(tail[0:4], uint32(len(footerBytes)))
	binary.LittleEndian.PutUint32(tail[4:8], crc32.ChecksumIEEE(footerBytes))
	copy(tail[8:12], "RGPQ")
	out = append(out, tail[:]...)
	return out, nil
}

// Predicate specifies an optional Zone-Map pushdown filter on an INT64 column `[MinInt, MaxInt]` and/or STRING equality.
type Predicate struct {
	IntColumn string
	MinInt    int64
	MaxInt    int64
	StrColumn string
	StrEquals string
}

// ScanResult reports the materialized rows and how many RowGroups were pruned via Zone-Map pushdown.
type ScanResult struct {
	Rows              []map[string]any `json:"rows"`
	RowGroupsScanned  int              `json:"row_groups_scanned"`
	RowGroupsPruned   int              `json:"row_groups_pruned"`
}

// ScanWithFilter reads an RGPQ columnar file, prunes RowGroups whose Zone-Maps cannot satisfy pred,
// and materializes matching rows.
func ScanWithFilter(raw []byte, pred *Predicate) (ScanResult, error) {
	if len(raw) < 16 || string(raw[:4]) != "RGPQ" || string(raw[len(raw)-4:]) != "RGPQ" {
		return ScanResult{}, ErrInvalidFile
	}
	footerLen := int(binary.LittleEndian.Uint32(raw[len(raw)-12 : len(raw)-8]))
	expectedCRC := binary.LittleEndian.Uint32(raw[len(raw)-8 : len(raw)-4])
	footerStart := len(raw) - 12 - footerLen
	if footerStart < 4 {
		return ScanResult{}, ErrInvalidFile
	}
	footerBytes := raw[footerStart : len(raw)-12]
	if crc32.ChecksumIEEE(footerBytes) != expectedCRC {
		return ScanResult{}, ErrChecksumFailed
	}

	var footer FileFooter
	if err := json.Unmarshal(footerBytes, &footer); err != nil {
		return ScanResult{}, err
	}

	var res ScanResult
	for _, rg := range footer.RowGroups {
		if pred != nil && canPruneRowGroup(rg, *pred) {
			res.RowGroupsPruned++
			continue
		}
		res.RowGroupsScanned++

		intData := make(map[string][]int64)
		strData := make(map[string][]string)
		for _, chunk := range rg.Columns {
			page := raw[chunk.Offset : chunk.Offset+chunk.Length]
			switch chunk.Type {
			case ColInt64:
				vals, err := DecodeDeltaZigZag(page, rg.NumRows)
				if err != nil {
					return ScanResult{}, err
				}
				intData[chunk.Name] = vals
			case ColString:
				vals, err := DecodeDictionaryRLE(page, rg.NumRows)
				if err != nil {
					return ScanResult{}, err
				}
				strData[chunk.Name] = vals
			}
		}

		for r := 0; r < rg.NumRows; r++ {
			if pred != nil {
				if pred.IntColumn != "" {
					v := intData[pred.IntColumn][r]
					if v < pred.MinInt || v > pred.MaxInt {
						continue
					}
				}
				if pred.StrColumn != "" {
					if strData[pred.StrColumn][r] != pred.StrEquals {
						continue
					}
				}
			}
			row := make(map[string]any, len(footer.Schema))
			for _, col := range footer.Schema {
				if col.Type == ColInt64 {
					row[col.Name] = intData[col.Name][r]
				} else {
					row[col.Name] = strData[col.Name][r]
				}
			}
			res.Rows = append(res.Rows, row)
		}
	}
	return res, nil
}

func canPruneRowGroup(rg RowGroupMeta, pred Predicate) bool {
	for _, c := range rg.Columns {
		if pred.IntColumn != "" && c.Name == pred.IntColumn && c.Type == ColInt64 {
			if c.Zone.MaxInt < pred.MinInt || c.Zone.MinInt > pred.MaxInt {
				return true
			}
		}
		if pred.StrColumn != "" && c.Name == pred.StrColumn && c.Type == ColString {
			if pred.StrEquals < c.Zone.MinStr || pred.StrEquals > c.Zone.MaxStr {
				return true
			}
		}
	}
	return false
}
