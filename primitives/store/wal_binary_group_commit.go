package store

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"math"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	binaryWALMagic   = [4]byte{'R', 'G', 'S', 'W'}
	binaryMVCCMagic  = [4]byte{'R', 'G', 'M', 'V'}
	castagnoliCRCTab = crc32.MakeTable(crc32.Castagnoli)
)

const (
	binaryWALVersion  byte = 1
	binaryMVCCVersion byte = 1

	binaryWALHeaderSize = 14 // 4 magic + 1 ver + 1 flags + 4 len + 4 crc32c
	maxBinaryFrameBytes = 64 * 1024 * 1024

	// Checkpoint after 64 WAL commits or 512 KiB of buffered WAL bytes to avoid
	// rewriting snapshot.json on every single transaction.
	walCheckpointThresholdFrames = 64
	walCheckpointThresholdBytes  = 512 * 1024
)

const (
	binValNil byte = iota
	binValBool
	binValInt
	binValInt64
	binValUint64
	binValFloat64
	binValString
	binValBytes
	binValTime
	binValStringSlice
	binValAnySlice
	binValMap
	binValRecord
	binValFloat32
	binValInt32
	binValUint32
	binValJSONFallback byte = 255
)

var walBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 0, 4096)
		return &b
	},
}

func getWALBuf() *[]byte {
	bp := walBufPool.Get().(*[]byte)
	*bp = (*bp)[:0]
	return bp
}

func putWALBuf(bp *[]byte) {
	if bp == nil {
		return
	}
	if cap(*bp) > 4*1024*1024 {
		return
	}
	*bp = (*bp)[:0]
	walBufPool.Put(bp)
}

type walCommitTicket struct {
	txID       uint64
	walBuf     *[]byte
	mvccBuf    *[]byte
	staged     map[string]*tableData
	repFrame   *WALReplicationFrame
	dirtyNames []string
	done       chan error
}

// GroupCommitStats reports WAL group-commit batching efficiency and checkpoint activity.
type GroupCommitStats struct {
	TotalCommits     uint64
	TotalSyncBatches uint64
	TotalWALBytes    uint64
	Checkpoints      uint64
	MaxBatchSize     uint64
}

// GroupCommitStats returns a snapshot of WAL group-commit and binary-frame telemetry for db.
func (db *DB) GroupCommitStats() GroupCommitStats {
	if db == nil {
		return GroupCommitStats{}
	}
	return GroupCommitStats{
		TotalCommits:     db.gcTotalCommits.Load(),
		TotalSyncBatches: db.gcTotalBatches.Load(),
		TotalWALBytes:    db.gcTotalWALBytes.Load(),
		Checkpoints:      db.gcTotalCheckpoints.Load(),
		MaxBatchSize:     db.gcMaxBatchSize.Load(),
	}
}

func appendUvarint(dst []byte, v uint64) []byte {
	var tmp [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(tmp[:], v)
	return append(dst, tmp[:n]...)
}

func appendBinString(dst []byte, s string) []byte {
	dst = appendUvarint(dst, uint64(len(s)))
	return append(dst, s...)
}

func appendBinBytes(dst []byte, b []byte) []byte {
	dst = appendUvarint(dst, uint64(len(b)))
	return append(dst, b...)
}

func appendBinValue(dst []byte, v any) ([]byte, error) {
	switch tv := v.(type) {
	case nil:
		return append(dst, binValNil), nil
	case bool:
		if tv {
			return append(dst, binValBool, 1), nil
		}
		return append(dst, binValBool, 0), nil
	case int:
		var tmp [8]byte
		binary.LittleEndian.PutUint64(tmp[:], uint64(int64(tv)))
		dst = append(dst, binValInt)
		return append(dst, tmp[:]...), nil
	case int64:
		var tmp [8]byte
		binary.LittleEndian.PutUint64(tmp[:], uint64(tv))
		dst = append(dst, binValInt64)
		return append(dst, tmp[:]...), nil
	case uint64:
		var tmp [8]byte
		binary.LittleEndian.PutUint64(tmp[:], tv)
		dst = append(dst, binValUint64)
		return append(dst, tmp[:]...), nil
	case int32:
		var tmp [4]byte
		binary.LittleEndian.PutUint32(tmp[:], uint32(tv))
		dst = append(dst, binValInt32)
		return append(dst, tmp[:]...), nil
	case uint32:
		var tmp [4]byte
		binary.LittleEndian.PutUint32(tmp[:], tv)
		dst = append(dst, binValUint32)
		return append(dst, tmp[:]...), nil
	case float64:
		var tmp [8]byte
		binary.LittleEndian.PutUint64(tmp[:], math.Float64bits(tv))
		dst = append(dst, binValFloat64)
		return append(dst, tmp[:]...), nil
	case float32:
		var tmp [4]byte
		binary.LittleEndian.PutUint32(tmp[:], math.Float32bits(tv))
		dst = append(dst, binValFloat32)
		return append(dst, tmp[:]...), nil
	case string:
		dst = append(dst, binValString)
		return appendBinString(dst, tv), nil
	case []byte:
		dst = append(dst, binValBytes)
		return appendBinBytes(dst, tv), nil
	case time.Time:
		tb, err := tv.MarshalBinary()
		if err != nil {
			return nil, err
		}
		dst = append(dst, binValTime)
		return appendBinBytes(dst, tb), nil
	case []string:
		dst = append(dst, binValStringSlice)
		dst = appendUvarint(dst, uint64(len(tv)))
		for _, s := range tv {
			dst = appendBinString(dst, s)
		}
		return dst, nil
	case []any:
		dst = append(dst, binValAnySlice)
		dst = appendUvarint(dst, uint64(len(tv)))
		var err error
		for _, item := range tv {
			dst, err = appendBinValue(dst, item)
			if err != nil {
				return nil, err
			}
		}
		return dst, nil
	case Record:
		dst = append(dst, binValRecord)
		return appendBinRecordMap(dst, tv)
	case map[string]any:
		dst = append(dst, binValMap)
		return appendBinRecordMap(dst, tv)
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		dst = append(dst, binValJSONFallback)
		return appendBinBytes(dst, raw), nil
	}
}

func appendBinRecordMap(dst []byte, m map[string]any) ([]byte, error) {
	dst = appendUvarint(dst, uint64(len(m)))
	var err error
	for k, v := range m {
		dst = appendBinString(dst, k)
		dst, err = appendBinValue(dst, v)
		if err != nil {
			return nil, err
		}
	}
	return dst, nil
}

func appendBinTableData(dst []byte, td *tableData) ([]byte, error) {
	if td == nil {
		return append(dst, 0), nil
	}
	dst = append(dst, 1)
	dst = appendBinString(dst, td.Schema.Name)
	dst = appendUvarint(dst, uint64(len(td.Schema.Columns)))
	var err error
	for _, col := range td.Schema.Columns {
		dst = appendBinString(dst, col.Name)
		var flags byte
		if col.Required {
			flags |= 1
		}
		if col.Unique {
			flags |= 2
		}
		if col.Index {
			flags |= 4
		}
		dst = append(dst, flags)
		dst, err = appendBinValue(dst, col.Default)
		if err != nil {
			return nil, err
		}
	}
	dst = appendUvarint(dst, uint64(len(td.Records)))
	for id, rec := range td.Records {
		dst = appendBinString(dst, id)
		dst, err = appendBinRecordMap(dst, rec)
		if err != nil {
			return nil, err
		}
	}
	return dst, nil
}

// encodeBinaryWALFrame encodes txID, committedAt, and changedTables into a pooled
// "RGSW" v1 binary WAL frame with a Castagnoli CRC32C trailer checksum.
func encodeBinaryWALFrame(txID uint64, committedAt time.Time, changedTables map[string]*tableData) (*[]byte, error) {
	bp := getWALBuf()
	buf := *bp
	buf = append(buf, binaryWALMagic[:]...)
	buf = append(buf, binaryWALVersion, 0)
	var zero8 [8]byte
	buf = append(buf, zero8[:]...) // placeholder for payloadLen (4B) + crc32c (4B)

	payloadStart := len(buf)
	var hdr16 [16]byte
	binary.LittleEndian.PutUint64(hdr16[0:8], txID)
	binary.LittleEndian.PutUint64(hdr16[8:16], uint64(committedAt.UTC().UnixNano()))
	buf = append(buf, hdr16[:]...)
	buf = appendUvarint(buf, uint64(len(changedTables)))

	names := make([]string, 0, len(changedTables))
	for name := range changedTables {
		names = append(names, name)
	}
	sort.Strings(names)

	var err error
	for _, name := range names {
		buf = appendBinString(buf, name)
		buf, err = appendBinTableData(buf, changedTables[name])
		if err != nil {
			*bp = buf
			putWALBuf(bp)
			return nil, err
		}
	}

	payload := buf[payloadStart:]
	if len(payload) > maxBinaryFrameBytes {
		*bp = buf
		putWALBuf(bp)
		return nil, fmt.Errorf("store: binary WAL frame too large (%d bytes)", len(payload))
	}
	binary.LittleEndian.PutUint32(buf[6:10], uint32(len(payload)))
	sum := crc32.Checksum(payload, castagnoliCRCTab)
	binary.LittleEndian.PutUint32(buf[10:14], sum)
	*bp = buf
	return bp, nil
}

type binReader struct {
	data []byte
	pos  int
}

func (r *binReader) readByte() (byte, error) {
	if r.pos >= len(r.data) {
		return 0, io.ErrUnexpectedEOF
	}
	b := r.data[r.pos]
	r.pos++
	return b, nil
}

func (r *binReader) readUint32() (uint32, error) {
	if r.pos+4 > len(r.data) {
		return 0, io.ErrUnexpectedEOF
	}
	v := binary.LittleEndian.Uint32(r.data[r.pos : r.pos+4])
	r.pos += 4
	return v, nil
}

func (r *binReader) readUint64() (uint64, error) {
	if r.pos+8 > len(r.data) {
		return 0, io.ErrUnexpectedEOF
	}
	v := binary.LittleEndian.Uint64(r.data[r.pos : r.pos+8])
	r.pos += 8
	return v, nil
}

func (r *binReader) readUvarint() (uint64, error) {
	v, n := binary.Uvarint(r.data[r.pos:])
	if n <= 0 {
		return 0, io.ErrUnexpectedEOF
	}
	r.pos += n
	return v, nil
}

func (r *binReader) readBytes() ([]byte, error) {
	ln, err := r.readUvarint()
	if err != nil {
		return nil, err
	}
	if ln > uint64(len(r.data)-r.pos) {
		return nil, io.ErrUnexpectedEOF
	}
	out := make([]byte, int(ln))
	copy(out, r.data[r.pos:r.pos+int(ln)])
	r.pos += int(ln)
	return out, nil
}

func (r *binReader) readString() (string, error) {
	ln, err := r.readUvarint()
	if err != nil {
		return "", err
	}
	if ln > uint64(len(r.data)-r.pos) {
		return "", io.ErrUnexpectedEOF
	}
	s := string(r.data[r.pos : r.pos+int(ln)])
	r.pos += int(ln)
	return s, nil
}

func (r *binReader) readValue() (any, error) {
	tag, err := r.readByte()
	if err != nil {
		return nil, err
	}
	switch tag {
	case binValNil:
		return nil, nil
	case binValBool:
		b, err := r.readByte()
		if err != nil {
			return nil, err
		}
		return b != 0, nil
	case binValInt:
		v, err := r.readUint64()
		if err != nil {
			return nil, err
		}
		return int(int64(v)), nil
	case binValInt64:
		v, err := r.readUint64()
		if err != nil {
			return nil, err
		}
		return int64(v), nil
	case binValUint64:
		return r.readUint64()
	case binValInt32:
		v, err := r.readUint32()
		if err != nil {
			return nil, err
		}
		return int32(v), nil
	case binValUint32:
		return r.readUint32()
	case binValFloat64:
		v, err := r.readUint64()
		if err != nil {
			return nil, err
		}
		return math.Float64frombits(v), nil
	case binValFloat32:
		v, err := r.readUint32()
		if err != nil {
			return nil, err
		}
		return math.Float32frombits(v), nil
	case binValString:
		return r.readString()
	case binValBytes:
		return r.readBytes()
	case binValTime:
		raw, err := r.readBytes()
		if err != nil {
			return nil, err
		}
		var t time.Time
		if err := t.UnmarshalBinary(raw); err != nil {
			return nil, err
		}
		return t, nil
	case binValStringSlice:
		n, err := r.readUvarint()
		if err != nil {
			return nil, err
		}
		if n > uint64(len(r.data)-r.pos) {
			return nil, io.ErrUnexpectedEOF
		}
		out := make([]string, int(n))
		for i := range out {
			out[i], err = r.readString()
			if err != nil {
				return nil, err
			}
		}
		return out, nil
	case binValAnySlice:
		n, err := r.readUvarint()
		if err != nil {
			return nil, err
		}
		if n > uint64(len(r.data)-r.pos) {
			return nil, io.ErrUnexpectedEOF
		}
		out := make([]any, int(n))
		for i := range out {
			out[i], err = r.readValue()
			if err != nil {
				return nil, err
			}
		}
		return out, nil
	case binValMap:
		return r.readRecordMap()
	case binValRecord:
		m, err := r.readRecordMap()
		if err != nil {
			return nil, err
		}
		return Record(m), nil
	case binValJSONFallback:
		raw, err := r.readBytes()
		if err != nil {
			return nil, err
		}
		var out any
		if err := json.Unmarshal(raw, &out); err != nil {
			return nil, err
		}
		return out, nil
	default:
		return nil, fmt.Errorf("store: unknown binary WAL value tag %d", tag)
	}
}

func (r *binReader) readRecordMap() (map[string]any, error) {
	n, err := r.readUvarint()
	if err != nil {
		return nil, err
	}
	if n > uint64(len(r.data)-r.pos) {
		return nil, io.ErrUnexpectedEOF
	}
	out := make(map[string]any, int(n))
	for i := 0; i < int(n); i++ {
		k, err := r.readString()
		if err != nil {
			return nil, err
		}
		v, err := r.readValue()
		if err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, nil
}

func (r *binReader) readTableData() (*tableData, error) {
	present, err := r.readByte()
	if err != nil {
		return nil, err
	}
	if present == 0 {
		return nil, nil
	}
	sName, err := r.readString()
	if err != nil {
		return nil, err
	}
	colCount, err := r.readUvarint()
	if err != nil {
		return nil, err
	}
	if colCount > uint64(len(r.data)-r.pos) {
		return nil, io.ErrUnexpectedEOF
	}
	cols := make([]ColumnDef, int(colCount))
	for i := range cols {
		cName, err := r.readString()
		if err != nil {
			return nil, err
		}
		flags, err := r.readByte()
		if err != nil {
			return nil, err
		}
		def, err := r.readValue()
		if err != nil {
			return nil, err
		}
		cols[i] = ColumnDef{
			Name:     cName,
			Required: flags&1 != 0,
			Unique:   flags&2 != 0,
			Index:    flags&4 != 0,
			Default:  def,
		}
	}
	recCount, err := r.readUvarint()
	if err != nil {
		return nil, err
	}
	if recCount > uint64(len(r.data)-r.pos) {
		return nil, io.ErrUnexpectedEOF
	}
	recs := make(map[string]Record, int(recCount))
	for i := 0; i < int(recCount); i++ {
		id, err := r.readString()
		if err != nil {
			return nil, err
		}
		rm, err := r.readRecordMap()
		if err != nil {
			return nil, err
		}
		recs[id] = Record(rm)
	}
	td := &tableData{
		Schema: TableSchema{
			Name:    sName,
			Columns: cols,
		},
		Records: recs,
	}
	td.rebuildIndexes()
	return td, nil
}

func decodeBinaryWALPayload(payload []byte) (uint64, time.Time, map[string]*tableData, error) {
	r := binReader{data: payload}
	txID, err := r.readUint64()
	if err != nil {
		return 0, time.Time{}, nil, err
	}
	nano, err := r.readUint64()
	if err != nil {
		return 0, time.Time{}, nil, err
	}
	tblCount, err := r.readUvarint()
	if err != nil {
		return 0, time.Time{}, nil, err
	}
	if tblCount > uint64(len(payload)-r.pos) {
		return 0, time.Time{}, nil, io.ErrUnexpectedEOF
	}
	tables := make(map[string]*tableData, int(tblCount))
	for i := 0; i < int(tblCount); i++ {
		tName, err := r.readString()
		if err != nil {
			return 0, time.Time{}, nil, err
		}
		td, err := r.readTableData()
		if err != nil {
			return 0, time.Time{}, nil, err
		}
		tables[tName] = td
	}
	if r.pos != len(payload) {
		return 0, time.Time{}, nil, errors.New("store: trailing bytes in binary WAL payload")
	}
	return txID, time.Unix(0, int64(nano)).UTC(), tables, nil
}

// recoverWALStream replays both "RGSW" binary WAL frames and legacy JSON WAL lines
// sequentially from f, ignoring any incomplete or corrupt trailing bytes.
func (db *DB) recoverWALStream(f *os.File) (bool, error) {
	br := bufio.NewReaderSize(f, 64*1024)
	replayed := false
	for {
		peek, err := br.Peek(4)
		if err != nil && len(peek) == 0 {
			if errors.Is(err, io.EOF) {
				break
			}
			return replayed, err
		}

		if len(peek) == 4 && bytes.Equal(peek, binaryWALMagic[:]) {
			var hdr [binaryWALHeaderSize]byte
			if _, rErr := io.ReadFull(br, hdr[:]); rErr != nil {
				break
			}
			if hdr[4] != binaryWALVersion {
				break
			}
			payloadLen := binary.LittleEndian.Uint32(hdr[6:10])
			expectedCRC := binary.LittleEndian.Uint32(hdr[10:14])
			if payloadLen == 0 || payloadLen > maxBinaryFrameBytes {
				break
			}
			payload := make([]byte, int(payloadLen))
			if _, rErr := io.ReadFull(br, payload); rErr != nil {
				break
			}
			if crc32.Checksum(payload, castagnoliCRCTab) != expectedCRC {
				break
			}
			txID, _, tables, dErr := decodeBinaryWALPayload(payload)
			if dErr != nil {
				break
			}
			if txID > db.lastTxID {
				db.lastTxID = txID
				for tName, tData := range tables {
					if tData == nil {
						delete(db.tables, tName)
					} else {
						db.tables[tName] = tData
					}
				}
				replayed = true
			}
			continue
		}

		// Legacy JSON WAL line or whitespace/corrupt trailing bytes.
		line, lErr := br.ReadBytes('\n')
		trimmed := strings.TrimSpace(string(line))
		if trimmed == "" {
			if lErr != nil {
				break
			}
			continue
		}
		var frame walFrame
		if jErr := json.Unmarshal([]byte(trimmed), &frame); jErr != nil {
			break
		}
		expectedSum, cErr := computeFrameChecksum(frame.TxID, frame.Tables)
		if cErr != nil || expectedSum != frame.Checksum {
			break
		}
		if frame.TxID > db.lastTxID {
			db.lastTxID = frame.TxID
			for tName, tData := range frame.Tables {
				if tData == nil {
					delete(db.tables, tName)
				} else {
					db.tables[tName] = tData
				}
			}
			replayed = true
		}
		if lErr != nil {
			break
		}
	}
	return replayed, nil
}

// encodeBinaryMVCCEntry encodes a TxAuditEntry as a CRC32C-verified "RGMV" v1 binary frame.
func encodeBinaryMVCCEntry(entry TxAuditEntry) (*[]byte, error) {
	bp := getWALBuf()
	buf := *bp
	buf = append(buf, binaryMVCCMagic[:]...)
	buf = append(buf, binaryMVCCVersion, 0)
	var zero8 [8]byte
	buf = append(buf, zero8[:]...)

	payloadStart := len(buf)
	var hdr16 [16]byte
	binary.LittleEndian.PutUint64(hdr16[0:8], entry.TxID)
	binary.LittleEndian.PutUint64(hdr16[8:16], uint64(entry.CommittedAt.UTC().UnixNano()))
	buf = append(buf, hdr16[:]...)
	buf = appendBinString(buf, entry.NodeID)
	var tf [16]byte
	binary.LittleEndian.PutUint64(tf[0:8], entry.Term)
	binary.LittleEndian.PutUint64(tf[8:16], entry.FencingToken)
	buf = append(buf, tf[:]...)
	buf = appendBinString(buf, entry.Checksum)

	buf = appendUvarint(buf, uint64(len(entry.DirtyTables)))
	for _, dt := range entry.DirtyTables {
		buf = appendBinString(buf, dt)
	}

	buf = appendUvarint(buf, uint64(len(entry.Diffs)))
	var err error
	for _, d := range entry.Diffs {
		buf = appendBinString(buf, d.Table)
		buf = appendBinString(buf, d.RecordID)
		buf = appendBinString(buf, d.ChangeType)
		if d.Before == nil {
			buf = append(buf, 0)
		} else {
			buf = append(buf, 1)
			buf, err = appendBinRecordMap(buf, d.Before)
			if err != nil {
				*bp = buf
				putWALBuf(bp)
				return nil, err
			}
		}
		if d.After == nil {
			buf = append(buf, 0)
		} else {
			buf = append(buf, 1)
			buf, err = appendBinRecordMap(buf, d.After)
			if err != nil {
				*bp = buf
				putWALBuf(bp)
				return nil, err
			}
		}
		buf = appendUvarint(buf, uint64(len(d.DirtyColumns)))
		for _, dc := range d.DirtyColumns {
			buf = appendBinString(buf, dc)
		}
		buf = appendUvarint(buf, uint64(len(d.ColumnDiffs)))
		for col, cd := range d.ColumnDiffs {
			buf = appendBinString(buf, col)
			buf, err = appendBinValue(buf, cd.Old)
			if err != nil {
				*bp = buf
				putWALBuf(bp)
				return nil, err
			}
			buf, err = appendBinValue(buf, cd.New)
			if err != nil {
				*bp = buf
				putWALBuf(bp)
				return nil, err
			}
		}
	}

	buf = appendUvarint(buf, uint64(len(entry.Tables)))
	for tName, rtd := range entry.Tables {
		buf = appendBinString(buf, tName)
		td := rtd.toTableData()
		buf, err = appendBinTableData(buf, td)
		if err != nil {
			*bp = buf
			putWALBuf(bp)
			return nil, err
		}
	}

	payload := buf[payloadStart:]
	if len(payload) > maxBinaryFrameBytes {
		*bp = buf
		putWALBuf(bp)
		return nil, fmt.Errorf("store: binary MVCC entry too large (%d bytes)", len(payload))
	}
	binary.LittleEndian.PutUint32(buf[6:10], uint32(len(payload)))
	sum := crc32.Checksum(payload, castagnoliCRCTab)
	binary.LittleEndian.PutUint32(buf[10:14], sum)
	*bp = buf
	return bp, nil
}

func decodeBinaryMVCCPayload(payload []byte) (TxAuditEntry, error) {
	r := binReader{data: payload}
	txID, err := r.readUint64()
	if err != nil {
		return TxAuditEntry{}, err
	}
	nano, err := r.readUint64()
	if err != nil {
		return TxAuditEntry{}, err
	}
	nodeID, err := r.readString()
	if err != nil {
		return TxAuditEntry{}, err
	}
	term, err := r.readUint64()
	if err != nil {
		return TxAuditEntry{}, err
	}
	fencing, err := r.readUint64()
	if err != nil {
		return TxAuditEntry{}, err
	}
	checksum, err := r.readString()
	if err != nil {
		return TxAuditEntry{}, err
	}
	dirtyN, err := r.readUvarint()
	if err != nil {
		return TxAuditEntry{}, err
	}
	if dirtyN > uint64(len(payload)-r.pos) {
		return TxAuditEntry{}, io.ErrUnexpectedEOF
	}
	dirty := make([]string, int(dirtyN))
	for i := range dirty {
		dirty[i], err = r.readString()
		if err != nil {
			return TxAuditEntry{}, err
		}
	}
	diffN, err := r.readUvarint()
	if err != nil {
		return TxAuditEntry{}, err
	}
	if diffN > uint64(len(payload)-r.pos) {
		return TxAuditEntry{}, io.ErrUnexpectedEOF
	}
	diffs := make([]RecordDiff, int(diffN))
	for i := range diffs {
		tbl, err := r.readString()
		if err != nil {
			return TxAuditEntry{}, err
		}
		recID, err := r.readString()
		if err != nil {
			return TxAuditEntry{}, err
		}
		changeType, err := r.readString()
		if err != nil {
			return TxAuditEntry{}, err
		}
		hasBefore, err := r.readByte()
		if err != nil {
			return TxAuditEntry{}, err
		}
		var before Record
		if hasBefore != 0 {
			m, err := r.readRecordMap()
			if err != nil {
				return TxAuditEntry{}, err
			}
			before = Record(m)
		}
		hasAfter, err := r.readByte()
		if err != nil {
			return TxAuditEntry{}, err
		}
		var after Record
		if hasAfter != 0 {
			m, err := r.readRecordMap()
			if err != nil {
				return TxAuditEntry{}, err
			}
			after = Record(m)
		}
		dirtyColN, err := r.readUvarint()
		if err != nil {
			return TxAuditEntry{}, err
		}
		var dirtyCols []string
		if dirtyColN > 0 {
			if dirtyColN > uint64(len(payload)-r.pos) {
				return TxAuditEntry{}, io.ErrUnexpectedEOF
			}
			dirtyCols = make([]string, int(dirtyColN))
			for j := range dirtyCols {
				dirtyCols[j], err = r.readString()
				if err != nil {
					return TxAuditEntry{}, err
				}
			}
		}
		colDiffN, err := r.readUvarint()
		if err != nil {
			return TxAuditEntry{}, err
		}
		var colDiffs map[string]ColumnDiff
		if colDiffN > 0 {
			if colDiffN > uint64(len(payload)-r.pos) {
				return TxAuditEntry{}, io.ErrUnexpectedEOF
			}
			colDiffs = make(map[string]ColumnDiff, int(colDiffN))
			for j := 0; j < int(colDiffN); j++ {
				cName, err := r.readString()
				if err != nil {
					return TxAuditEntry{}, err
				}
				oldVal, err := r.readValue()
				if err != nil {
					return TxAuditEntry{}, err
				}
				newVal, err := r.readValue()
				if err != nil {
					return TxAuditEntry{}, err
				}
				colDiffs[cName] = ColumnDiff{Old: oldVal, New: newVal}
			}
		}
		diffs[i] = RecordDiff{
			Table:        tbl,
			RecordID:     recID,
			ChangeType:   changeType,
			Before:       before,
			After:        after,
			DirtyColumns: dirtyCols,
			ColumnDiffs:  colDiffs,
		}
	}
	tblN, err := r.readUvarint()
	if err != nil {
		return TxAuditEntry{}, err
	}
	if tblN > uint64(len(payload)-r.pos) {
		return TxAuditEntry{}, io.ErrUnexpectedEOF
	}
	tables := make(map[string]*ReplicatedTableData, int(tblN))
	for i := 0; i < int(tblN); i++ {
		tName, err := r.readString()
		if err != nil {
			return TxAuditEntry{}, err
		}
		td, err := r.readTableData()
		if err != nil {
			return TxAuditEntry{}, err
		}
		if td != nil {
			tables[tName] = tableDataToReplicated(td)
		}
	}
	if r.pos != len(payload) {
		return TxAuditEntry{}, errors.New("store: trailing bytes in binary MVCC payload")
	}
	return TxAuditEntry{
		TxID:         txID,
		CommittedAt:  time.Unix(0, int64(nano)).UTC(),
		NodeID:       nodeID,
		Term:         term,
		FencingToken: fencing,
		DirtyTables:  dirty,
		Diffs:        diffs,
		Tables:       tables,
		Checksum:     checksum,
	}, nil
}

func recoverMVCCStream(f *os.File) (map[uint64]TxAuditEntry, error) {
	byTx := make(map[uint64]TxAuditEntry)
	br := bufio.NewReaderSize(f, 64*1024)
	for {
		peek, err := br.Peek(4)
		if err != nil && len(peek) == 0 {
			if errors.Is(err, io.EOF) {
				break
			}
			return byTx, err
		}
		if len(peek) == 4 && bytes.Equal(peek, binaryMVCCMagic[:]) {
			var hdr [binaryWALHeaderSize]byte
			if _, rErr := io.ReadFull(br, hdr[:]); rErr != nil {
				break
			}
			if hdr[4] != binaryMVCCVersion {
				break
			}
			payloadLen := binary.LittleEndian.Uint32(hdr[6:10])
			expectedCRC := binary.LittleEndian.Uint32(hdr[10:14])
			if payloadLen == 0 || payloadLen > maxBinaryFrameBytes {
				break
			}
			payload := make([]byte, int(payloadLen))
			if _, rErr := io.ReadFull(br, payload); rErr != nil {
				break
			}
			if crc32.Checksum(payload, castagnoliCRCTab) != expectedCRC {
				break
			}
			entry, dErr := decodeBinaryMVCCPayload(payload)
			if dErr != nil {
				break
			}
			byTx[entry.TxID] = entry
			continue
		}

		line, lErr := br.ReadBytes('\n')
		trimmed := strings.TrimSpace(string(line))
		if trimmed == "" {
			if lErr != nil {
				break
			}
			continue
		}
		var entry TxAuditEntry
		if jErr := json.Unmarshal([]byte(trimmed), &entry); jErr != nil {
			break
		}
		if entry.Checksum != "" && len(entry.Tables) > 0 {
			if expected, cErr := ComputeSnapshotChecksum(entry.TxID, entry.Tables); cErr != nil || expected != entry.Checksum {
				break
			}
		}
		byTx[entry.TxID] = entry
		if lErr != nil {
			break
		}
	}
	return byTx, nil
}

// waitGroupCommitIdle waits until no WAL group-commit leader is active and no pending tickets remain.
func (db *DB) waitGroupCommitIdle() {
	db.gcMu.Lock()
	for db.gcRunning || len(db.gcPending) > 0 {
		if db.gcIdleCond == nil {
			db.gcIdleCond = sync.NewCond(&db.gcMu)
		}
		db.gcIdleCond.Wait()
	}
	db.gcMu.Unlock()
}

// commitOrWaitGroupCommit participates in the WAL group-commit pipeline.
// The caller must have already released db.mu.
func (db *DB) commitOrWaitGroupCommit(ticket *walCommitTicket) error {
	db.gcMu.Lock()
	if db.gcRunning {
		db.gcMu.Unlock()
		return <-ticket.done
	}
	db.gcRunning = true
	db.gcMu.Unlock()

	db.walIOMu.Lock()
	for {
		db.gcMu.Lock()
		batch := db.gcPending
		db.gcPending = nil
		if len(batch) == 0 {
			db.gcRunning = false
			if db.gcIdleCond != nil {
				db.gcIdleCond.Broadcast()
			}
			db.gcMu.Unlock()
			break
		}
		db.gcMu.Unlock()

		db.executeGroupCommitBatch(batch)
	}
	db.walIOMu.Unlock()

	return <-ticket.done
}

func (db *DB) executeGroupCommitBatch(batch []*walCommitTicket) {
	walBatchPtr := getWALBuf()
	mvccBatchPtr := getWALBuf()
	walBatch := *walBatchPtr
	mvccBatch := *mvccBatchPtr

	for _, t := range batch {
		if t.walBuf != nil {
			walBatch = append(walBatch, (*t.walBuf)...)
		}
		if t.mvccBuf != nil {
			mvccBatch = append(mvccBatch, (*t.mvccBuf)...)
		}
	}

	var ioErr error
	if db.walFile != nil && len(walBatch) > 0 {
		if _, err := db.walFile.Write(walBatch); err != nil {
			ioErr = fmt.Errorf("store: write wal: %w", err)
		} else if err := db.walFile.Sync(); err != nil {
			ioErr = fmt.Errorf("store: sync wal: %w", err)
		}
	}
	if ioErr == nil && db.mvccFile != nil && len(mvccBatch) > 0 {
		_, _ = db.mvccFile.Write(mvccBatch)
	}

	*walBatchPtr = walBatch
	*mvccBatchPtr = mvccBatch
	walBytesWritten := uint64(len(walBatch))
	putWALBuf(walBatchPtr)
	putWALBuf(mvccBatchPtr)

	for _, t := range batch {
		putWALBuf(t.walBuf)
		t.walBuf = nil
		putWALBuf(t.mvccBuf)
		t.mvccBuf = nil
	}

	db.mu.Lock()
	if ioErr != nil {
		if db.syncedTables != nil {
			db.tables = db.syncedTables
			db.lastTxID = db.syncedTxID
		}
		db.gcMu.Lock()
		extra := db.gcPending
		db.gcPending = nil
		db.gcMu.Unlock()
		db.mu.Unlock()
		for _, t := range batch {
			t.done <- ioErr
		}
		for _, t := range extra {
			putWALBuf(t.walBuf)
			t.walBuf = nil
			putWALBuf(t.mvccBuf)
			t.mvccBuf = nil
			t.done <- ioErr
		}
		return
	}

	last := batch[len(batch)-1]
	db.syncedTxID = last.txID
	db.syncedTables = last.staged
	db.walFramesSinceCkpt += len(batch)
	db.walBytesSinceCkpt += int64(walBytesWritten)

	db.gcTotalCommits.Add(uint64(len(batch)))
	db.gcTotalBatches.Add(1)
	db.gcTotalWALBytes.Add(walBytesWritten)
	for {
		prevMax := db.gcMaxBatchSize.Load()
		if uint64(len(batch)) <= prevMax || db.gcMaxBatchSize.CompareAndSwap(prevMax, uint64(len(batch))) {
			break
		}
	}

	if db.walFramesSinceCkpt >= walCheckpointThresholdFrames || db.walBytesSinceCkpt >= walCheckpointThresholdBytes {
		_ = db.writeCheckpointLocked()
	}
	db.mu.Unlock()

	for _, t := range batch {
		t.done <- nil
	}
}
