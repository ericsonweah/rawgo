package mysql

import (
	"bytes"
	"context"
	"database/sql/driver"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"reflect"
	"strconv"
	"time"
)

// MySQL/MariaDB column field types (Protocol::ColumnType)
const (
	fieldTypeDecimal    byte = 0x00
	fieldTypeTiny       byte = 0x01
	fieldTypeShort      byte = 0x02
	fieldTypeLong       byte = 0x03
	fieldTypeFloat      byte = 0x04
	fieldTypeDouble     byte = 0x05
	fieldTypeNULL       byte = 0x06
	fieldTypeTimestamp  byte = 0x07
	fieldTypeLongLong   byte = 0x08
	fieldTypeInt24      byte = 0x09
	fieldTypeDate       byte = 0x0a
	fieldTypeTime       byte = 0x0b
	fieldTypeDateTime   byte = 0x0c
	fieldTypeYear       byte = 0x0d
	fieldTypeVarchar    byte = 0x0f
	fieldTypeBit        byte = 0x10
	fieldTypeJSON       byte = 0xf5
	fieldTypeNewDecimal byte = 0xf6
	fieldTypeEnum       byte = 0xf7
	fieldTypeSet        byte = 0xf8
	fieldTypeTinyBlob   byte = 0xf9
	fieldTypeMediumBlob byte = 0xfa
	fieldTypeLongBlob   byte = 0xfb
	fieldTypeBlob       byte = 0xfc
	fieldTypeVarString  byte = 0xfd
	fieldTypeString     byte = 0xfe
	fieldTypeGeometry   byte = 0xff

	flagNotNull  uint16 = 1 << 0
	flagUnsigned uint16 = 1 << 5
	flagBinary   uint16 = 1 << 7

	charsetBinary           uint16 = 63
	maxEarlyCloseDrainBytes        = 64 * 1024 // Drain up to 64 KiB on early Rows.Close() before discarding connection
)

type columnDef struct {
	name      string
	charSet   uint16
	length    uint32
	fieldType byte
	flags     uint16
	decimals  byte
}

type mysqlStmt struct {
	conn      *mysqlConn
	id        uint32
	query     string
	numParams int
	closed    bool
}

var (
	_ driver.Stmt              = (*mysqlStmt)(nil)
	_ driver.StmtExecContext   = (*mysqlStmt)(nil)
	_ driver.StmtQueryContext  = (*mysqlStmt)(nil)
	_ driver.NamedValueChecker = (*mysqlStmt)(nil)
)

func (s *mysqlStmt) NumInput() int { return s.numParams }

func (s *mysqlStmt) CheckNamedValue(nv *driver.NamedValue) error {
	return s.conn.CheckNamedValue(nv)
}

func (s *mysqlStmt) Close() error {
	s.conn.mu.Lock()
	defer s.conn.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	s.conn.closeStmtBestEffortLocked(s.id)
	return nil
}

func (s *mysqlStmt) Exec(args []driver.Value) (driver.Result, error) {
	return s.ExecContext(context.Background(), valuesToNamedValues(args))
}

func (s *mysqlStmt) Query(args []driver.Value) (driver.Rows, error) {
	return s.QueryContext(context.Background(), valuesToNamedValues(args))
}

func (s *mysqlStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	s.conn.mu.Lock()
	defer s.conn.mu.Unlock()

	if s.closed {
		return nil, newDriverError("protocol", 0, "", false, "prepared statement is closed", nil)
	}
	if err := s.conn.ensureReadyBeforeWriteLocked(ctx); err != nil {
		return nil, err
	}
	res, err := s.conn.execStmtLocked(ctx, s.id, s.numParams, args)
	return res, attachCtxOutcome(ctx, true, err)
}

func (s *mysqlStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	s.conn.mu.Lock()
	defer s.conn.mu.Unlock()

	if s.closed {
		return nil, newDriverError("protocol", 0, "", false, "prepared statement is closed", nil)
	}
	if err := s.conn.ensureReadyBeforeWriteLocked(ctx); err != nil {
		return nil, err
	}
	rows, err := s.conn.queryStmtLocked(ctx, s.id, s.numParams, args, false)
	return rows, attachCtxOutcome(ctx, isLikelyMutatingSQL(s.query), err)
}

func valuesToNamedValues(args []driver.Value) []driver.NamedValue {
	nv := make([]driver.NamedValue, len(args))
	for i, v := range args {
		nv[i] = driver.NamedValue{Ordinal: i + 1, Value: v}
	}
	return nv
}

func (c *mysqlConn) buildStmtExecutePacket(stmtID uint32, numParams int, args []driver.NamedValue) ([]byte, error) {
	if len(args) != numParams {
		return nil, newDriverError("protocol", 0, "07001", false,
			fmt.Sprintf("prepared statement expects %d parameters, got %d", numParams, len(args)), nil)
	}

	var pkt bytes.Buffer
	pkt.Grow(16 + len(args)*16)
	pkt.WriteByte(comStmtExecute)
	var idBuf [4]byte
	binary.LittleEndian.PutUint32(idBuf[:], stmtID)
	pkt.Write(idBuf[:])
	pkt.WriteByte(0x00)                       // CURSOR_TYPE_NO_CURSOR
	pkt.Write([]byte{0x01, 0x00, 0x00, 0x00}) // iteration-count = 1

	if numParams > 0 {
		nullBitmap := make([]byte, (numParams+7)/8)
		var paramTypes bytes.Buffer
		var paramVals bytes.Buffer

		for i, nv := range args {
			val := nv.Value
			if val == nil {
				nullBitmap[i>>3] |= 1 << uint(i&7)
				paramTypes.WriteByte(fieldTypeNULL)
				paramTypes.WriteByte(0x00)
				continue
			}

			switch v := val.(type) {
			case int64:
				paramTypes.WriteByte(fieldTypeLongLong)
				paramTypes.WriteByte(0x00)
				var b [8]byte
				binary.LittleEndian.PutUint64(b[:], uint64(v))
				paramVals.Write(b[:])

			case uint64:
				paramTypes.WriteByte(fieldTypeLongLong)
				paramTypes.WriteByte(0x80) // unsigned flag!
				var b [8]byte
				binary.LittleEndian.PutUint64(b[:], v)
				paramVals.Write(b[:])

			case float64:
				paramTypes.WriteByte(fieldTypeDouble)
				paramTypes.WriteByte(0x00)
				var b [8]byte
				binary.LittleEndian.PutUint64(b[:], math.Float64bits(v))
				paramVals.Write(b[:])

			case bool:
				paramTypes.WriteByte(fieldTypeTiny)
				paramTypes.WriteByte(0x00)
				if v {
					paramVals.WriteByte(1)
				} else {
					paramVals.WriteByte(0)
				}

			case []byte:
				paramTypes.WriteByte(fieldTypeLongBlob)
				paramTypes.WriteByte(0x00)
				var lb []byte
				lb = appendLenEncInt(lb, uint64(len(v)))
				paramVals.Write(lb)
				paramVals.Write(v)

			case string:
				paramTypes.WriteByte(fieldTypeVarString)
				paramTypes.WriteByte(0x00)
				var lb []byte
				lb = appendLenEncInt(lb, uint64(len(v)))
				paramVals.Write(lb)
				paramVals.WriteString(v)

			case time.Time:
				paramTypes.WriteByte(fieldTypeDateTime)
				paramTypes.WriteByte(0x00)
				encodeBinaryDateTime(&paramVals, v.In(c.cfg.Loc))

			default:
				return nil, newDriverError("unsupported", 0, "0A000", false,
					fmt.Sprintf("unsupported parameter value type %T at ordinal %d", val, i+1), nil)
			}
		}

		pkt.Write(nullBitmap)
		pkt.WriteByte(0x01) // new-params-bound-flag = 1
		pkt.Write(paramTypes.Bytes())
		pkt.Write(paramVals.Bytes())
	}

	return pkt.Bytes(), nil
}

func encodeBinaryDateTime(dst *bytes.Buffer, t time.Time) {
	if t.IsZero() {
		dst.WriteByte(0)
		return
	}
	micros := uint32(t.Nanosecond() / 1000)
	if micros > 0 {
		var b [12]byte
		b[0] = 11
		binary.LittleEndian.PutUint16(b[1:3], uint16(t.Year()))
		b[3] = byte(t.Month())
		b[4] = byte(t.Day())
		b[5] = byte(t.Hour())
		b[6] = byte(t.Minute())
		b[7] = byte(t.Second())
		binary.LittleEndian.PutUint32(b[8:12], micros)
		dst.Write(b[:])
		return
	}
	var b [8]byte
	b[0] = 7
	binary.LittleEndian.PutUint16(b[1:3], uint16(t.Year()))
	b[3] = byte(t.Month())
	b[4] = byte(t.Day())
	b[5] = byte(t.Hour())
	b[6] = byte(t.Minute())
	b[7] = byte(t.Second())
	dst.Write(b[:])
}

func (c *mysqlConn) execStmtLocked(ctx context.Context, stmtID uint32, numParams int, args []driver.NamedValue) (driver.Result, error) {
	payload, err := c.buildStmtExecutePacket(stmtID, numParams, args)
	if err != nil {
		return nil, err
	}

	c.seq = 0
	c.bytesSentForCurrentOp = false
	stopWatch := c.startContextWatch(ctx, true)
	defer stopWatch()

	if err := c.writePacket(payload); err != nil {
		if !c.bytesSentForCurrentOp && !c.inTx {
			return nil, driver.ErrBadConn
		}
		return nil, err
	}

	pkt, err := c.readPacket()
	if err != nil {
		return nil, err
	}
	if len(pkt) == 0 {
		c.markPoisoned()
		return nil, newDriverError("protocol", 0, "08S01", true, "empty response to COM_STMT_EXECUTE", nil)
	}
	if pkt[0] == 0xff {
		return nil, parseERRPacket(pkt, "")
	}
	if pkt[0] == 0x00 {
		ok, err := parseOKPacket(pkt)
		if err != nil {
			c.markPoisoned()
			return nil, newDriverError("protocol", 0, "08S01", true, "malformed OK_Packet on execute", err)
		}
		c.statusFlags = ok.statusFlags
		for c.statusFlags&serverMoreResultsExists != 0 {
			if err := c.drainNextResultSetLocked(); err != nil {
				return nil, err
			}
		}
		return mysqlResult{
			affectedRows: int64(min(ok.affectedRows, uint64(math.MaxInt64))),
			insertID:     int64(min(ok.lastInsertID, uint64(math.MaxInt64))),
		}, nil
	}

	// Statement returned rows (for example MariaDB INSERT ... RETURNING invoked via Exec!): drain cleanly!
	rows, err := c.parseResultSetHeaderLocked(pkt, true, false, 0)
	if err != nil {
		return nil, err
	}
	if err := rows.closeLocked(); err != nil {
		return nil, err
	}
	return mysqlResult{}, nil
}

func (c *mysqlConn) queryStmtLocked(ctx context.Context, stmtID uint32, numParams int, args []driver.NamedValue, closeStmtOnRowsClose bool) (driver.Rows, error) {
	payload, err := c.buildStmtExecutePacket(stmtID, numParams, args)
	if err != nil {
		return nil, err
	}

	c.seq = 0
	c.bytesSentForCurrentOp = false
	stopWatch := c.startContextWatch(ctx, true)

	if err := c.writePacket(payload); err != nil {
		stopWatch()
		if !c.bytesSentForCurrentOp && !c.inTx {
			return nil, driver.ErrBadConn
		}
		return nil, err
	}

	pkt, err := c.readPacket()
	stopWatch()
	if err != nil {
		return nil, err
	}
	if len(pkt) == 0 {
		c.markPoisoned()
		return nil, newDriverError("protocol", 0, "08S01", false, "empty response to COM_STMT_EXECUTE", nil)
	}
	if pkt[0] == 0xff {
		return nil, parseERRPacket(pkt, "")
	}
	if pkt[0] == 0x00 {
		ok, err := parseOKPacket(pkt)
		if err != nil {
			c.markPoisoned()
			return nil, newDriverError("protocol", 0, "08S01", false, "malformed OK_Packet", err)
		}
		c.statusFlags = ok.statusFlags
		if closeStmtOnRowsClose {
			c.closeStmtBestEffortLocked(stmtID)
		}
		return &emptyMySQLRows{}, nil
	}
	return c.parseResultSetHeaderLocked(pkt, true, closeStmtOnRowsClose, stmtID)
}

func (c *mysqlConn) parseResultSetHeaderLocked(firstPkt []byte, binaryRows bool, closeStmtOnDone bool, oneShotStmtID uint32) (*mysqlRows, error) {
	colCount, _, ok := readLenEncInt(firstPkt)
	if !ok || colCount == 0 || colCount > 4096 {
		c.markPoisoned()
		return nil, newDriverError("protocol", 0, "08S01", false, "invalid column count in resultset header", nil)
	}

	cols := make([]columnDef, int(colCount))
	for i := range cols {
		colPkt, err := c.readPacket()
		if err != nil {
			return nil, err
		}
		cd, err := parseColumnDefinition41(colPkt)
		if err != nil {
			c.markPoisoned()
			return nil, newDriverError("protocol", 0, "08S01", false, "malformed ColumnDefinition41 packet", err)
		}
		cols[i] = cd
	}

	eofPkt, err := c.readPacket()
	if err != nil {
		return nil, err
	}
	if !isEOFPacket(eofPkt) {
		if len(eofPkt) > 0 && eofPkt[0] == 0xff {
			return nil, parseERRPacket(eofPkt, "")
		}
		c.markPoisoned()
		return nil, newDriverError("protocol", 0, "08S01", false, "expected EOF packet after column definitions", nil)
	}

	rows := &mysqlRows{
		conn:          c,
		cols:          cols,
		binary:        binaryRows,
		closeStmt:     closeStmtOnDone,
		oneShotStmtID: oneShotStmtID,
	}
	c.activeRows = rows
	return rows, nil
}

func parseColumnDefinition41(pkt []byte) (columnDef, error) {
	var cd columnDef
	pos := 0
	// Skip 4 lenenc strings: catalog, schema, table, org_table
	for skip := 0; skip < 4; skip++ {
		_, _, n, err := readLenEncBytes(pkt[pos:])
		if err != nil {
			return cd, err
		}
		pos += n
	}
	// Column alias / name
	nameBytes, _, n, err := readLenEncBytes(pkt[pos:])
	if err != nil {
		return cd, err
	}
	cd.name = string(nameBytes)
	pos += n

	// Skip org_name
	_, _, n, err = readLenEncBytes(pkt[pos:])
	if err != nil {
		return cd, err
	}
	pos += n

	// Fixed-length fields marker (0x0c = 12 bytes)
	fixedLen, nInt, ok := readLenEncInt(pkt[pos:])
	if !ok || fixedLen < 12 || pos+nInt+12 > len(pkt) {
		return cd, io.ErrUnexpectedEOF
	}
	pos += nInt
	cd.charSet = binary.LittleEndian.Uint16(pkt[pos : pos+2])
	cd.length = binary.LittleEndian.Uint32(pkt[pos+2 : pos+6])
	cd.fieldType = pkt[pos+6]
	cd.flags = binary.LittleEndian.Uint16(pkt[pos+7 : pos+9])
	cd.decimals = pkt[pos+9]
	return cd, nil
}

func (c *mysqlConn) drainNextResultSetLocked() error {
	pkt, err := c.readPacket()
	if err != nil {
		return err
	}
	if len(pkt) == 0 {
		c.markPoisoned()
		return io.ErrUnexpectedEOF
	}
	if pkt[0] == 0xff {
		c.statusFlags = 0
		return parseERRPacket(pkt, "")
	}
	if pkt[0] == 0x00 {
		ok, err := parseOKPacket(pkt)
		if err != nil {
			c.markPoisoned()
			return err
		}
		c.statusFlags = ok.statusFlags
		return nil
	}
	rows, err := c.parseResultSetHeaderLocked(pkt, false, false, 0)
	if err != nil {
		return err
	}
	return rows.closeLocked()
}

type emptyMySQLRows struct{}

func (e *emptyMySQLRows) Columns() []string           { return nil }
func (e *emptyMySQLRows) Close() error                { return nil }
func (e *emptyMySQLRows) Next(_ []driver.Value) error { return io.EOF }

// mysqlRows streams MySQL/MariaDB resultset packets incrementally on Next() without
// buffering the entire query result in memory.
type mysqlRows struct {
	conn          *mysqlConn
	cols          []columnDef
	colNames      []string
	binary        bool
	eof           bool
	closed        bool
	closeStmt     bool
	oneShotStmtID uint32
}

var (
	_ driver.Rows                           = (*mysqlRows)(nil)
	_ driver.RowsColumnTypeDatabaseTypeName = (*mysqlRows)(nil)
	_ driver.RowsColumnTypeNullable         = (*mysqlRows)(nil)
	_ driver.RowsColumnTypePrecisionScale   = (*mysqlRows)(nil)
	_ driver.RowsColumnTypeScanType         = (*mysqlRows)(nil)
)

func (r *mysqlRows) Columns() []string {
	if r.colNames == nil {
		names := make([]string, len(r.cols))
		for i, c := range r.cols {
			names[i] = c.name
		}
		r.colNames = names
	}
	return r.colNames
}

func (r *mysqlRows) ColumnTypeDatabaseTypeName(index int) string {
	if index < 0 || index >= len(r.cols) {
		return ""
	}
	c := r.cols[index]
	unsigned := c.flags&flagUnsigned != 0
	switch c.fieldType {
	case fieldTypeTiny:
		if unsigned {
			return "TINYINT UNSIGNED"
		}
		return "TINYINT"
	case fieldTypeShort:
		if unsigned {
			return "SMALLINT UNSIGNED"
		}
		return "SMALLINT"
	case fieldTypeInt24:
		if unsigned {
			return "MEDIUMINT UNSIGNED"
		}
		return "MEDIUMINT"
	case fieldTypeLong:
		if unsigned {
			return "INT UNSIGNED"
		}
		return "INT"
	case fieldTypeLongLong:
		if unsigned {
			return "BIGINT UNSIGNED"
		}
		return "BIGINT"
	case fieldTypeFloat:
		return "FLOAT"
	case fieldTypeDouble:
		return "DOUBLE"
	case fieldTypeDecimal, fieldTypeNewDecimal:
		return "DECIMAL"
	case fieldTypeDate:
		return "DATE"
	case fieldTypeDateTime:
		return "DATETIME"
	case fieldTypeTimestamp:
		return "TIMESTAMP"
	case fieldTypeTime:
		return "TIME"
	case fieldTypeYear:
		return "YEAR"
	case fieldTypeJSON:
		return "JSON"
	case fieldTypeTinyBlob, fieldTypeMediumBlob, fieldTypeLongBlob, fieldTypeBlob:
		if c.charSet == charsetBinary {
			return "BLOB"
		}
		return "TEXT"
	case fieldTypeVarString, fieldTypeString, fieldTypeVarchar:
		if c.charSet == charsetBinary {
			return "VARBINARY"
		}
		return "VARCHAR"
	default:
		return "UNKNOWN"
	}
}

func (r *mysqlRows) ColumnTypeNullable(index int) (nullable, ok bool) {
	if index < 0 || index >= len(r.cols) {
		return false, false
	}
	return r.cols[index].flags&flagNotNull == 0, true
}

func (r *mysqlRows) ColumnTypePrecisionScale(index int) (precision, scale int64, ok bool) {
	if index < 0 || index >= len(r.cols) {
		return 0, 0, false
	}
	c := r.cols[index]
	if c.fieldType == fieldTypeDecimal || c.fieldType == fieldTypeNewDecimal {
		return int64(c.length), int64(c.decimals), true
	}
	return 0, 0, false
}

func (r *mysqlRows) ColumnTypeScanType(index int) reflect.Type {
	if index < 0 || index >= len(r.cols) {
		return reflect.TypeFor[any]()
	}
	c := r.cols[index]
	unsigned := c.flags&flagUnsigned != 0
	switch c.fieldType {
	case fieldTypeTiny, fieldTypeShort, fieldTypeInt24, fieldTypeLong, fieldTypeYear:
		if unsigned {
			return reflect.TypeFor[uint64]()
		}
		return reflect.TypeFor[int64]()
	case fieldTypeLongLong:
		if unsigned {
			return reflect.TypeFor[uint64]()
		}
		return reflect.TypeFor[int64]()
	case fieldTypeFloat, fieldTypeDouble:
		return reflect.TypeFor[float64]()
	case fieldTypeDate, fieldTypeDateTime, fieldTypeTimestamp:
		return reflect.TypeFor[time.Time]()
	case fieldTypeDecimal, fieldTypeNewDecimal:
		return reflect.TypeFor[[]byte]() // Exact decimal ASCII bytes!
	default:
		if c.charSet == charsetBinary {
			return reflect.TypeFor[[]byte]()
		}
		return reflect.TypeFor[string]()
	}
}

func (r *mysqlRows) Next(dest []driver.Value) error {
	r.conn.mu.Lock()
	defer r.conn.mu.Unlock()

	if r.closed || r.eof {
		return io.EOF
	}

	pkt, err := r.conn.readPacket()
	if err != nil {
		r.eof = true
		r.finishActiveLocked()
		return err
	}
	if len(pkt) == 0 {
		r.conn.markPoisoned()
		r.eof = true
		r.finishActiveLocked()
		return newDriverError("protocol", 0, "08S01", false, "empty row packet", nil)
	}
	if pkt[0] == 0xff {
		r.eof = true
		r.finishActiveLocked()
		return parseERRPacket(pkt, "")
	}
	if isEOFPacket(pkt) {
		r.conn.statusFlags = parseEOFPacketStatus(pkt)
		for r.conn.statusFlags&serverMoreResultsExists != 0 {
			if dErr := r.conn.drainNextResultSetLocked(); dErr != nil {
				r.eof = true
				r.finishActiveLocked()
				return dErr
			}
		}
		r.eof = true
		r.finishActiveLocked()
		return io.EOF
	}

	if r.binary {
		return r.decodeBinaryRow(pkt, dest)
	}
	return r.decodeTextRow(pkt, dest)
}

func (r *mysqlRows) Close() error {
	r.conn.mu.Lock()
	defer r.conn.mu.Unlock()
	return r.closeLocked()
}

func (r *mysqlRows) closeLocked() error {
	if r.closed {
		return nil
	}
	r.closed = true

	if !r.eof && r.conn.IsValid() {
		// Bounded drain on early Rows.Close(): if remaining packets fit within maxEarlyCloseDrainBytes
		// and complete within 500ms, preserve connection reusability; otherwise poison and close
		// immediately so early Rows.Close() on huge queries NEVER blocks!
		_ = r.conn.netConn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		drainedBytes := 0
		for !r.eof {
			pkt, err := r.conn.readPacket()
			if err != nil {
				r.conn.markPoisoned()
				_ = r.conn.netConn.Close()
				break
			}
			if pkt[0] == 0xff {
				r.eof = true
				break
			}
			if isEOFPacket(pkt) {
				r.conn.statusFlags = parseEOFPacketStatus(pkt)
				r.eof = true
				break
			}
			drainedBytes += len(pkt)
			if drainedBytes > maxEarlyCloseDrainBytes {
				r.conn.markPoisoned()
				_ = r.conn.netConn.Close()
				break
			}
		}
		if r.conn.IsValid() {
			_ = r.conn.netConn.SetReadDeadline(time.Time{})
		}
	}

	r.finishActiveLocked()
	return nil
}

func (r *mysqlRows) finishActiveLocked() {
	if r.conn.activeRows == r {
		r.conn.activeRows = nil
	}
	if r.closeStmt && r.oneShotStmtID != 0 {
		id := r.oneShotStmtID
		r.oneShotStmtID = 0
		r.conn.closeStmtBestEffortLocked(id)
	}
}

func (r *mysqlRows) decodeBinaryRow(pkt []byte, dest []driver.Value) error {
	if pkt[0] != 0x00 {
		r.conn.markPoisoned()
		return newDriverError("protocol", 0, "08S01", false, fmt.Sprintf("invalid binary row header 0x%02x", pkt[0]), nil)
	}
	numCols := len(r.cols)
	bitmapLen := (numCols + 7 + 2) / 8
	if 1+bitmapLen > len(pkt) {
		r.conn.markPoisoned()
		return io.ErrUnexpectedEOF
	}
	nullBitmap := pkt[1 : 1+bitmapLen]
	pos := 1 + bitmapLen

	for i, col := range r.cols {
		if (nullBitmap[(i+2)>>3] & (1 << uint((i+2)&7))) != 0 {
			dest[i] = nil
			continue
		}
		unsigned := col.flags&flagUnsigned != 0

		switch col.fieldType {
		case fieldTypeNULL:
			dest[i] = nil

		case fieldTypeTiny:
			if pos+1 > len(pkt) {
				r.conn.markPoisoned()
				return io.ErrUnexpectedEOF
			}
			if unsigned {
				dest[i] = int64(pkt[pos])
			} else {
				dest[i] = int64(int8(pkt[pos]))
			}
			pos++

		case fieldTypeShort, fieldTypeYear:
			if pos+2 > len(pkt) {
				r.conn.markPoisoned()
				return io.ErrUnexpectedEOF
			}
			u := binary.LittleEndian.Uint16(pkt[pos : pos+2])
			pos += 2
			if unsigned || col.fieldType == fieldTypeYear {
				dest[i] = int64(u)
			} else {
				dest[i] = int64(int16(u))
			}

		case fieldTypeInt24, fieldTypeLong:
			if pos+4 > len(pkt) {
				r.conn.markPoisoned()
				return io.ErrUnexpectedEOF
			}
			u := binary.LittleEndian.Uint32(pkt[pos : pos+4])
			pos += 4
			if unsigned {
				dest[i] = int64(u)
			} else {
				dest[i] = int64(int32(u))
			}

		case fieldTypeLongLong:
			if pos+8 > len(pkt) {
				r.conn.markPoisoned()
				return io.ErrUnexpectedEOF
			}
			u := binary.LittleEndian.Uint64(pkt[pos : pos+8])
			pos += 8
			if unsigned {
				if u <= math.MaxInt64 {
					dest[i] = int64(u)
				} else {
					// Exceeds int64: return exact decimal ASCII bytes so database/sql & rawsql
					// scan uint64 [MaxInt64+1 .. MaxUint64] without overflow or error!
					dest[i] = strconv.AppendUint(nil, u, 10)
				}
			} else {
				dest[i] = int64(u)
			}

		case fieldTypeFloat:
			if pos+4 > len(pkt) {
				r.conn.markPoisoned()
				return io.ErrUnexpectedEOF
			}
			f32 := math.Float32frombits(binary.LittleEndian.Uint32(pkt[pos : pos+4]))
			pos += 4
			dest[i] = float64(f32)

		case fieldTypeDouble:
			if pos+8 > len(pkt) {
				r.conn.markPoisoned()
				return io.ErrUnexpectedEOF
			}
			dest[i] = math.Float64frombits(binary.LittleEndian.Uint64(pkt[pos : pos+8]))
			pos += 8

		case fieldTypeDate, fieldTypeDateTime, fieldTypeTimestamp:
			tm, n, err := decodeBinaryDateTime(pkt[pos:], r.conn.cfg.Loc)
			if err != nil {
				r.conn.markPoisoned()
				return err
			}
			pos += n
			dest[i] = tm

		case fieldTypeTime:
			str, n, err := decodeBinaryTime(pkt[pos:])
			if err != nil {
				r.conn.markPoisoned()
				return err
			}
			pos += n
			dest[i] = str

		case fieldTypeDecimal, fieldTypeNewDecimal:
			b, _, n, err := readLenEncBytes(pkt[pos:])
			if err != nil {
				r.conn.markPoisoned()
				return err
			}
			pos += n
			// Return exact ASCII decimal []byte (NEVER float64!)
			dest[i] = b

		default:
			b, _, n, err := readLenEncBytes(pkt[pos:])
			if err != nil {
				r.conn.markPoisoned()
				return err
			}
			pos += n
			if col.charSet == charsetBinary || col.fieldType == fieldTypeBit || col.fieldType == fieldTypeGeometry {
				dest[i] = b
			} else {
				dest[i] = string(b)
			}
		}
	}
	return nil
}

func decodeBinaryDateTime(b []byte, loc *time.Location) (time.Time, int, error) {
	if len(b) == 0 {
		return time.Time{}, 0, io.ErrUnexpectedEOF
	}
	n := int(b[0])
	if 1+n > len(b) {
		return time.Time{}, 0, io.ErrUnexpectedEOF
	}
	switch n {
	case 0:
		return time.Time{}, 1, nil
	case 4:
		y := int(binary.LittleEndian.Uint16(b[1:3]))
		return time.Date(y, time.Month(b[3]), int(b[4]), 0, 0, 0, 0, loc), 5, nil
	case 7:
		y := int(binary.LittleEndian.Uint16(b[1:3]))
		return time.Date(y, time.Month(b[3]), int(b[4]), int(b[5]), int(b[6]), int(b[7]), 0, loc), 8, nil
	case 11:
		y := int(binary.LittleEndian.Uint16(b[1:3]))
		micros := int(binary.LittleEndian.Uint32(b[8:12]))
		return time.Date(y, time.Month(b[3]), int(b[4]), int(b[5]), int(b[6]), int(b[7]), micros*1000, loc), 12, nil
	default:
		return time.Time{}, 0, fmt.Errorf("invalid binary datetime length %d", n)
	}
}

func decodeBinaryTime(b []byte) (string, int, error) {
	if len(b) == 0 {
		return "", 0, io.ErrUnexpectedEOF
	}
	n := int(b[0])
	if 1+n > len(b) {
		return "", 0, io.ErrUnexpectedEOF
	}
	if n == 0 {
		return "00:00:00", 1, nil
	}
	if n != 8 && n != 12 {
		return "", 0, fmt.Errorf("invalid binary TIME length %d", n)
	}
	sign := ""
	if b[1] == 1 {
		sign = "-"
	}
	days := binary.LittleEndian.Uint32(b[2:6])
	totalHours := uint64(days)*24 + uint64(b[6])
	mins := b[7]
	secs := b[8]
	if n == 12 {
		micros := binary.LittleEndian.Uint32(b[9:13])
		if micros > 0 {
			return fmt.Sprintf("%s%02d:%02d:%02d.%06d", sign, totalHours, mins, secs, micros), 13, nil
		}
	}
	return fmt.Sprintf("%s%02d:%02d:%02d", sign, totalHours, mins, secs), 1 + n, nil
}

func (r *mysqlRows) decodeTextRow(pkt []byte, dest []driver.Value) error {
	pos := 0
	for i, col := range r.cols {
		b, isNull, n, err := readLenEncBytes(pkt[pos:])
		if err != nil {
			r.conn.markPoisoned()
			return err
		}
		pos += n
		if isNull {
			dest[i] = nil
			continue
		}
		val, convErr := decodeTextColumn(b, col, r.conn.cfg.Loc)
		if convErr != nil {
			return convErr
		}
		dest[i] = val
	}
	return nil
}

func decodeTextColumn(b []byte, col columnDef, loc *time.Location) (driver.Value, error) {
	unsigned := col.flags&flagUnsigned != 0
	s := string(b)
	switch col.fieldType {
	case fieldTypeTiny, fieldTypeShort, fieldTypeInt24, fieldTypeLong, fieldTypeYear, fieldTypeLongLong:
		if unsigned {
			u, err := strconv.ParseUint(s, 10, 64)
			if err != nil {
				return nil, err
			}
			if u <= math.MaxInt64 {
				return int64(u), nil
			}
			// Return fresh []byte digits so uint64 scanners handle > MaxInt64 cleanly!
			return b, nil
		}
		return strconv.ParseInt(s, 10, 64)

	case fieldTypeFloat:
		f, err := strconv.ParseFloat(s, 32)
		return f, err

	case fieldTypeDouble:
		return strconv.ParseFloat(s, 64)

	case fieldTypeDate, fieldTypeDateTime, fieldTypeTimestamp:
		if s == "0000-00-00" || s == "0000-00-00 00:00:00" || s == "0000-00-00 00:00:00.000000" {
			return time.Time{}, nil
		}
		for _, layout := range []string{"2006-01-02 15:04:05.999999", "2006-01-02 15:04:05", "2006-01-02"} {
			if tm, err := time.ParseInLocation(layout, s, loc); err == nil {
				return tm, nil
			}
		}
		return nil, fmt.Errorf("invalid MySQL text timestamp %q", s)

	case fieldTypeDecimal, fieldTypeNewDecimal:
		return b, nil // Exact decimal ASCII bytes!

	default:
		if col.charSet == charsetBinary || col.fieldType == fieldTypeBit || col.fieldType == fieldTypeGeometry {
			return b, nil
		}
		return s, nil
	}
}
