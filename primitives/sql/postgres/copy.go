package postgres

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"time"
)

// PGCopyBinarySignature is the 11-byte magic header beginning every PostgreSQL binary COPY stream.
var PGCopyBinarySignature = []byte{'P', 'G', 'C', 'O', 'P', 'Y', '\n', 0xff, '\r', '\n', 0x00}

const (
	copyChunkSize        = 64 * 1024 // 64 KiB streaming frame size
	maxPGCopyBinaryBytes = 256 * 1024 * 1024
)

type sqlDBProvider interface {
	SQLDB() *sql.DB
}

type sqlConnProvider interface {
	SQLConn() *sql.Conn
}

type rawConnRunner interface {
	Raw(func(driverConn any) error) error
}

// CopyIn streams data from r into PostgreSQL via the COPY ... FROM STDIN wire protocol
// ('Q' -> CopyInResponse 'G' -> chunked CopyData 'd' -> CopyDone 'c' -> CommandComplete 'C' + ReadyForQuery 'Z').
//
// If r returns a non-EOF error or ctx is canceled/expired mid-stream, CopyIn transmits
// CopyFail ('f') and drains ErrorResponse ('E') + ReadyForQuery ('Z') so the underlying
// connection remains synchronized and reusable.
//
// dbOrConn may be a *sql.DB, *sql.Conn, *rawsql.DB, *rawsql.Conn, or rawgo-pg driver.Conn.
func CopyIn(ctx context.Context, dbOrConn any, copySQL string, r io.Reader) (int64, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if r == nil {
		return 0, newPGError("config", "", false, "CopyIn reader must not be nil", nil)
	}
	if strings.TrimSpace(copySQL) == "" {
		return 0, newPGError("config", "42601", false, "CopyIn SQL statement must not be empty", nil)
	}

	var rowsAffected int64
	err := withPGConn(ctx, dbOrConn, func(pc *pgConn) error {
		n, copyErr := pc.copyIn(ctx, copySQL, r)
		rowsAffected = n
		return copyErr
	})
	return rowsAffected, err
}

// CopyOut streams data from PostgreSQL into w via the COPY ... TO STDOUT wire protocol
// ('Q' -> CopyOutResponse 'H' -> streaming CopyData 'd' -> CopyDone 'c' + CommandComplete 'C' + ReadyForQuery 'Z').
//
// dbOrConn may be a *sql.DB, *sql.Conn, *rawsql.DB, *rawsql.Conn, or rawgo-pg driver.Conn.
func CopyOut(ctx context.Context, dbOrConn any, copySQL string, w io.Writer) (int64, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if w == nil {
		return 0, newPGError("config", "", false, "CopyOut writer must not be nil", nil)
	}
	if strings.TrimSpace(copySQL) == "" {
		return 0, newPGError("config", "42601", false, "CopyOut SQL statement must not be empty", nil)
	}

	var rowsAffected int64
	err := withPGConn(ctx, dbOrConn, func(pc *pgConn) error {
		n, copyErr := pc.copyOut(ctx, copySQL, w)
		rowsAffected = n
		return copyErr
	})
	return rowsAffected, err
}

// DrainNotifications extracts and clears any asynchronous NotificationResponse ('A')
// frames buffered mid-query on a pinned *sql.Conn, *rawsql.Conn, or rawgo-pg driver.Conn.
func DrainNotifications(conn any) ([]Notification, error) {
	switch target := conn.(type) {
	case *pgConn:
		return target.DrainNotifications(), nil
	case sqlConnProvider:
		sc := target.SQLConn()
		if sc == nil {
			return nil, newPGError("config", "", false, "nil *sql.Conn in SQLConn() provider", nil)
		}
		var out []Notification
		err := sc.Raw(func(dc any) error {
			pc, ok := dc.(*pgConn)
			if !ok {
				return newPGError("config", "", false, fmt.Sprintf("underlying driver connection %T is not rawgo-pg", dc), nil)
			}
			out = pc.DrainNotifications()
			return nil
		})
		return out, err
	case rawConnRunner:
		var out []Notification
		err := target.Raw(func(dc any) error {
			pc, ok := dc.(*pgConn)
			if !ok {
				return newPGError("config", "", false, fmt.Sprintf("underlying driver connection %T is not rawgo-pg", dc), nil)
			}
			out = pc.DrainNotifications()
			return nil
		})
		return out, err
	default:
		return nil, newPGError("config", "", false, fmt.Sprintf("unsupported connection handle %T for DrainNotifications", conn), nil)
	}
}

func withPGConn(ctx context.Context, dbOrConn any, fn func(pc *pgConn) error) error {
	if dbOrConn == nil {
		return newPGError("config", "", false, "dbOrConn must not be nil", nil)
	}
	switch target := dbOrConn.(type) {
	case *pgConn:
		return fn(target)

	case *sql.Conn:
		return target.Raw(func(dc any) error {
			pc, ok := dc.(*pgConn)
			if !ok {
				return newPGError("config", "", false, fmt.Sprintf("underlying driver connection %T is not a rawgo-pg connection", dc), nil)
			}
			return fn(pc)
		})

	case *sql.DB:
		sc, err := target.Conn(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = sc.Close() }()
		return sc.Raw(func(dc any) error {
			pc, ok := dc.(*pgConn)
			if !ok {
				return newPGError("config", "", false, fmt.Sprintf("underlying driver connection %T is not a rawgo-pg connection", dc), nil)
			}
			return fn(pc)
		})

	case sqlConnProvider:
		sc := target.SQLConn()
		if sc == nil {
			return newPGError("config", "", false, "SQLConn() returned nil *sql.Conn", nil)
		}
		return sc.Raw(func(dc any) error {
			pc, ok := dc.(*pgConn)
			if !ok {
				return newPGError("config", "", false, fmt.Sprintf("underlying driver connection %T is not a rawgo-pg connection", dc), nil)
			}
			return fn(pc)
		})

	case sqlDBProvider:
		sdb := target.SQLDB()
		if sdb == nil {
			return newPGError("config", "", false, "SQLDB() returned nil *sql.DB", nil)
		}
		sc, err := sdb.Conn(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = sc.Close() }()
		return sc.Raw(func(dc any) error {
			pc, ok := dc.(*pgConn)
			if !ok {
				return newPGError("config", "", false, fmt.Sprintf("underlying driver connection %T is not a rawgo-pg connection", dc), nil)
			}
			return fn(pc)
		})

	case rawConnRunner:
		return target.Raw(func(dc any) error {
			pc, ok := dc.(*pgConn)
			if !ok {
				return newPGError("config", "", false, fmt.Sprintf("underlying driver connection %T is not a rawgo-pg connection", dc), nil)
			}
			return fn(pc)
		})

	default:
		return newPGError("config", "", false,
			fmt.Sprintf("unsupported handle %T for PostgreSQL COPY (expected *sql.DB, *sql.Conn, *rawsql.DB, *rawsql.Conn, or driver.Conn)", dbOrConn), nil)
	}
}

func (c *pgConn) copyIn(ctx context.Context, copySQL string, r io.Reader) (int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := c.ensureReadyLocked(ctx); err != nil {
		return 0, err
	}
	if strings.IndexByte(copySQL, 0) >= 0 {
		return 0, newPGError("protocol", "22021", false, "COPY SQL must not contain NUL byte", nil)
	}

	// Phase 1: Send Simple Query ('Q') and wait for CopyInResponse ('G').
	var qPayload bytes.Buffer
	writeCString(&qPayload, copySQL)

	c.bytesSent = false
	watch := c.startWatch(ctx, true)
	if err := c.writeMsg('Q', qPayload.Bytes()); err != nil {
		watch.stop()
		if !c.bytesSent && !c.inTx {
			return 0, driver.ErrBadConn
		}
		return 0, attachPGCtxOutcome(ctx, true, err)
	}

	var initServerErr error
	enteredCopyIn := false
	for !enteredCopyIn {
		typ, body, err := c.readMsg()
		if err != nil {
			drainedErr := c.finishWatchOrDrainLocked(ctx, watch)
			if drainedErr != nil {
				return 0, attachPGCtxOutcome(ctx, true, drainedErr)
			}
			return 0, attachPGCtxOutcome(ctx, true, err)
		}
		switch typ {
		case 'G': // CopyInResponse
			enteredCopyIn = true
		case 'H': // CopyOutResponse when CopyIn was called!
			watch.stop()
			c.poisoned.Store(true)
			_ = c.netConn.Close()
			return 0, newPGError("protocol", "08P01", false, "CopyIn received CopyOutResponse ('H'); use CopyOut for COPY ... TO STDOUT", nil)
		case 'N', 'S', 'T', 'D', 'C', 'I':
		case 'E':
			initServerErr = parsePGServerError(body, "")
		case 'Z':
			watch.stop()
			c.updateTxStatusLocked(body)
			if initServerErr != nil {
				return 0, initServerErr
			}
			return 0, newPGError("protocol", "08P01", false, "SQL statement did not initiate COPY FROM STDIN", nil)
		}
	}
	watch.stop()

	// Phase 2: Stream chunks from r as CopyData ('d') frames; abort cleanly with CopyFail ('f') on error/cancel.
	buf := make([]byte, copyChunkSize)
	var clientAbortErr error
	var earlyServerErr error

	for {
		if ctxErr := ctx.Err(); ctxErr != nil {
			clientAbortErr = ctxErr
			break
		}

		// Non-blocking check whether PostgreSQL already rejected an earlier CopyData frame.
		if c.rd.Buffered() > 0 {
			earlyServerErr = c.peekEarlyCopyErrorLocked()
			if earlyServerErr != nil {
				break
			}
		}

		n, readErr := r.Read(buf)
		if n > 0 {
			if ctxErr := ctx.Err(); ctxErr != nil {
				clientAbortErr = ctxErr
				break
			}
			if c.cfg.WriteTimeout > 0 {
				_ = c.netConn.SetWriteDeadline(time.Now().Add(c.cfg.WriteTimeout))
			}
			if wErr := c.writeMsg('d', buf[:n]); wErr != nil {
				_ = c.netConn.SetWriteDeadline(time.Time{})
				return 0, attachPGCtxOutcome(ctx, true, wErr)
			}
			if c.cfg.WriteTimeout > 0 {
				_ = c.netConn.SetWriteDeadline(time.Time{})
			}
		}

		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			clientAbortErr = readErr
			break
		}
	}

	if earlyServerErr != nil {
		// Server already emitted ErrorResponse; drain until ReadyForQuery ('Z').
		_ = c.drainToReadyLocked(2 * time.Second)
		return 0, earlyServerErr
	}

	if clientAbortErr != nil {
		return 0, c.abortCopyInLocked(ctx, clientAbortErr)
	}

	// Phase 3: Send CopyDone ('c') and read CommandComplete ('C') + ReadyForQuery ('Z').
	doneWatch := c.startWatch(ctx, true)
	if err := c.writeMsg('c', nil); err != nil {
		doneWatch.stop()
		return 0, attachPGCtxOutcome(ctx, true, err)
	}

	var rowsAffected int64
	var serverErr error
	for {
		typ, body, err := c.readMsg()
		if err != nil {
			drainedErr := c.finishWatchOrDrainLocked(ctx, doneWatch)
			if drainedErr != nil {
				return 0, attachPGCtxOutcome(ctx, true, drainedErr)
			}
			return 0, attachPGCtxOutcome(ctx, true, err)
		}
		switch typ {
		case 'C':
			rowsAffected = parseTagRows(extractCString(body))
		case 'N', 'S':
		case 'E':
			serverErr = parsePGServerError(body, "")
		case 'Z':
			doneWatch.stop()
			c.updateTxStatusLocked(body)
			if serverErr != nil {
				return 0, serverErr
			}
			return rowsAffected, nil
		}
	}
}

func (c *pgConn) abortCopyInLocked(ctx context.Context, cause error) error {
	reason := "COPY FROM STDIN aborted by client"
	if errors.Is(cause, context.Canceled) {
		reason = "COPY FROM STDIN canceled by context"
	} else if errors.Is(cause, context.DeadlineExceeded) {
		reason = "COPY FROM STDIN deadline exceeded"
	}

	var failPayload bytes.Buffer
	writeCString(&failPayload, sanitizeNoNUL(reason))

	_ = c.netConn.SetDeadline(time.Now().Add(2 * time.Second))
	if wErr := c.writeMsg('f', failPayload.Bytes()); wErr != nil {
		c.poisoned.Store(true)
		_ = c.netConn.Close()
		return fmt.Errorf("postgres [copy]: COPY IN aborted (%w) and CopyFail write failed: %w", cause, wErr)
	}

	var serverErr error
	for {
		typ, body, rErr := c.readMsg()
		if rErr != nil {
			c.poisoned.Store(true)
			_ = c.netConn.Close()
			return fmt.Errorf("postgres [copy]: COPY IN aborted (%w) and ReadyForQuery drain failed: %w", cause, rErr)
		}
		switch typ {
		case 'E':
			serverErr = parsePGServerError(body, "")
		case 'Z':
			_ = c.netConn.SetDeadline(time.Time{})
			c.updateTxStatusLocked(body)
			if ctx != nil && ctx.Err() != nil {
				if serverErr != nil {
					return attachPGCtxOutcome(ctx, true, serverErr)
				}
				return ctx.Err()
			}
			if serverErr != nil {
				serverErr.(*DriverError).Cause = errors.Join(serverErr.(*DriverError).Cause, cause)
				return serverErr
			}
			return fmt.Errorf("postgres [copy]: COPY IN reader aborted: %w", cause)
		}
	}
}

func (c *pgConn) peekEarlyCopyErrorLocked() error {
	hdr, err := c.rd.Peek(1)
	if err != nil || len(hdr) == 0 || hdr[0] != 'E' {
		return nil
	}
	typ, body, rErr := c.readMsg()
	if rErr != nil {
		return rErr
	}
	if typ == 'E' {
		return parsePGServerError(body, "")
	}
	return nil
}

func (c *pgConn) copyOut(ctx context.Context, copySQL string, w io.Writer) (int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := c.ensureReadyLocked(ctx); err != nil {
		return 0, err
	}
	if strings.IndexByte(copySQL, 0) >= 0 {
		return 0, newPGError("protocol", "22021", false, "COPY SQL must not contain NUL byte", nil)
	}

	var qPayload bytes.Buffer
	writeCString(&qPayload, copySQL)

	c.bytesSent = false
	watch := c.startWatch(ctx, true)

	if err := c.writeMsg('Q', qPayload.Bytes()); err != nil {
		watch.stop()
		if !c.bytesSent && !c.inTx {
			return 0, driver.ErrBadConn
		}
		return 0, attachPGCtxOutcome(ctx, false, err)
	}

	var rowsAffected int64
	var serverErr error
	var writerErr error
	enteredCopyOut := false

	for {
		typ, body, err := c.readMsg()
		if err != nil {
			drainedErr := c.finishWatchOrDrainLocked(ctx, watch)
			if drainedErr != nil {
				return 0, attachPGCtxOutcome(ctx, false, drainedErr)
			}
			return 0, attachPGCtxOutcome(ctx, false, err)
		}

		switch typ {
		case 'H': // CopyOutResponse
			enteredCopyOut = true

		case 'G': // CopyInResponse when CopyOut was called!
			watch.stop()
			_ = c.abortCopyInLocked(ctx, errors.New("CopyOut called with COPY FROM STDIN statement"))
			return 0, newPGError("protocol", "08P01", false, "CopyOut received CopyInResponse ('G'); use CopyIn for COPY ... FROM STDIN", nil)

		case 'd': // CopyData
			if writerErr == nil {
				if _, wErr := w.Write(body); wErr != nil {
					writerErr = wErr
					if c.backendPID != 0 {
						c.sendOutOfBandCancel(c.backendPID, c.secretKey)
					}
				}
			}

		case 'c': // CopyDone
		case 'C': // CommandComplete
			rowsAffected = parseTagRows(extractCString(body))
		case 'N', 'S':
		case 'E':
			serverErr = parsePGServerError(body, "")
		case 'Z':
			watch.stop()
			c.updateTxStatusLocked(body)
			if writerErr != nil {
				return rowsAffected, fmt.Errorf("postgres [copy]: COPY OUT writer failed: %w", writerErr)
			}
			if serverErr != nil {
				return 0, attachPGCtxOutcome(ctx, false, serverErr)
			}
			if !enteredCopyOut {
				return 0, newPGError("protocol", "08P01", false, "SQL statement did not initiate COPY TO STDOUT", nil)
			}
			return rowsAffected, nil
		}
	}
}

func extractCString(b []byte) string {
	if i := bytes.IndexByte(b, 0); i >= 0 {
		return string(b[:i])
	}
	return string(b)
}

func sanitizeNoNUL(s string) string {
	return strings.ReplaceAll(s, "\x00", "")
}

// ============================================================================
// Pure-Go Binary PGCOPY ("PGCOPY\n\xff\r\n\x00") Encoder & Decoder
// ============================================================================

// EncodeBinaryCopyRows encodes rows into PostgreSQL's binary COPY stream format
// ("PGCOPY\n\xff\r\n\x00" + 4B flags=0 + 4B extLen=0 + binary tuples + 2B int16(-1) trailer)
// according to colOIDs.
func EncodeBinaryCopyRows(colOIDs []uint32, rows [][]any) ([]byte, error) {
	var out bytes.Buffer
	out.Grow(19 + len(rows)*32 + 2)

	// 11-byte PGCOPY signature + 4-byte flags (0) + 4-byte header extension length (0)
	out.Write(PGCopyBinarySignature)
	out.Write([]byte{0, 0, 0, 0, 0, 0, 0, 0})

	numCols := len(colOIDs)
	if numCols > 32767 {
		return nil, newPGError("protocol", "54011", false, fmt.Sprintf("binary COPY column count %d exceeds int16 limit", numCols), nil)
	}

	var i16 [2]byte
	var i32 [4]byte

	for rowIdx, row := range rows {
		if len(row) != numCols {
			return nil, newPGError("config", "22P04", false,
				fmt.Sprintf("binary COPY row %d has %d values, expected %d columns", rowIdx, len(row), numCols), nil)
		}
		binary.BigEndian.PutUint16(i16[:], uint16(int16(numCols)))
		out.Write(i16[:])

		for colIdx, rawVal := range row {
			val, err := unwrapCopyValuer(rawVal)
			if err != nil {
				return nil, fmt.Errorf("row %d col %d: %w", rowIdx, colIdx, err)
			}
			if val == nil {
				binary.BigEndian.PutUint32(i32[:], 0xffffffff) // -1 NULL
				out.Write(i32[:])
				continue
			}

			oid := colOIDs[colIdx]
			var encoded []byte
			if isArrayOID(oid) {
				encoded, err = EncodeBinaryArrayForOID(val, oid)
			} else {
				encoded, err = encodePGBinaryScalar(val, oid, time.UTC)
			}
			if err != nil {
				return nil, fmt.Errorf("row %d col %d (OID %d): %w", rowIdx, colIdx, oid, err)
			}

			binary.BigEndian.PutUint32(i32[:], uint32(len(encoded)))
			out.Write(i32[:])
			out.Write(encoded)
		}
	}

	// File trailer: int16(-1)
	out.Write([]byte{0xff, 0xff})
	return out.Bytes(), nil
}

// DecodeBinaryCopyRows decodes a PostgreSQL binary COPY stream ("PGCOPY\n\xff\r\n\x00")
// into typed Go values per colOIDs:
//   - NULL -> nil
//   - OIDBool -> bool
//   - OIDBytea -> []byte
//   - OIDInt2, OIDInt4, OIDInt8, OIDOID -> int64
//   - OIDFloat4, OIDFloat8 -> float64
//   - OIDText, OIDVarchar, OIDBpchar, OIDJSON, OIDJSONB, OIDUUID -> string
//   - OIDNumeric -> string (exact base-10 decimal digits, zero float64 precision loss)
//   - OIDDate, OIDTimestamp, OIDTimestampTZ -> time.Time (UTC)
//   - 1D Array OIDs (1000, 1005, 1007, 1009, 1016, 1022) -> []any
func DecodeBinaryCopyRows(data []byte, colOIDs []uint32) ([][]any, error) {
	if len(data) < 19+2 {
		return nil, newPGError("protocol", "08P01", false,
			fmt.Sprintf("short PGCOPY binary stream (%d bytes)", len(data)), io.ErrUnexpectedEOF)
	}
	if len(data) > maxPGCopyBinaryBytes {
		return nil, newPGError("protocol", "54000", false, "PGCOPY binary payload exceeds safety cap", nil)
	}
	if !bytes.Equal(data[:11], PGCopyBinarySignature) {
		return nil, newPGError("protocol", "08P01", false, "invalid PGCOPY binary header signature", nil)
	}

	flags := binary.BigEndian.Uint32(data[11:15])
	// Bits 16-31 denote critical format extensions; bit 16 (0x00010000) is legacy row OID inclusion.
	if flags&0xfffe0000 != 0 {
		return nil, newPGError("protocol", "0A000", false,
			fmt.Sprintf("unsupported critical PGCOPY binary flags 0x%08x", flags), nil)
	}
	hasLegacyOID := (flags & 0x00010000) != 0

	extLen := int(binary.BigEndian.Uint32(data[15:19]))
	if extLen < 0 || 19+extLen > len(data)-2 {
		return nil, newPGError("protocol", "08P01", false,
			fmt.Sprintf("invalid PGCOPY header extension length %d", extLen), io.ErrUnexpectedEOF)
	}

	pos := 19 + extLen
	var rows [][]any

	for {
		if pos+2 > len(data) {
			return nil, newPGError("protocol", "08P01", false, "missing PGCOPY binary trailer (-1)", io.ErrUnexpectedEOF)
		}
		fieldCount := int(int16(binary.BigEndian.Uint16(data[pos : pos+2])))
		pos += 2

		if fieldCount == -1 {
			return rows, nil
		}
		if fieldCount < -1 {
			return nil, newPGError("protocol", "08P01", false,
				fmt.Sprintf("invalid PGCOPY tuple field count %d", fieldCount), nil)
		}
		if len(colOIDs) > 0 && fieldCount != len(colOIDs) {
			return nil, newPGError("protocol", "22P04", false,
				fmt.Sprintf("PGCOPY tuple has %d fields, expected %d", fieldCount, len(colOIDs)), nil)
		}

		if hasLegacyOID {
			if pos+4 > len(data) {
				return nil, newPGError("protocol", "08P01", false, "truncated legacy OID length in PGCOPY", io.ErrUnexpectedEOF)
			}
			oidLen := int(int32(binary.BigEndian.Uint32(data[pos : pos+4])))
			pos += 4
			if oidLen > 0 {
				if pos+oidLen > len(data) {
					return nil, newPGError("protocol", "08P01", false, "truncated legacy OID bytes in PGCOPY", io.ErrUnexpectedEOF)
				}
				pos += oidLen
			}
		}

		row := make([]any, fieldCount)
		for colIdx := 0; colIdx < fieldCount; colIdx++ {
			if pos+4 > len(data) {
				return nil, newPGError("protocol", "08P01", false, "truncated PGCOPY field length", io.ErrUnexpectedEOF)
			}
			fLen := int(int32(binary.BigEndian.Uint32(data[pos : pos+4])))
			pos += 4
			if fLen == -1 {
				row[colIdx] = nil
				continue
			}
			if fLen < -1 || pos+fLen > len(data) {
				return nil, newPGError("protocol", "08P01", false,
					fmt.Sprintf("invalid PGCOPY field length %d", fLen), io.ErrUnexpectedEOF)
			}
			rawField := data[pos : pos+fLen]
			pos += fLen

			var oid uint32
			if colIdx < len(colOIDs) {
				oid = colOIDs[colIdx]
			}
			decoded, err := decodePGCopyField(rawField, oid)
			if err != nil {
				return nil, fmt.Errorf("row %d col %d (OID %d): %w", len(rows), colIdx, oid, err)
			}
			row[colIdx] = decoded
		}
		rows = append(rows, row)
	}
}

func decodePGCopyField(raw []byte, oid uint32) (any, error) {
	if oid == 0 {
		cp := make([]byte, len(raw))
		copy(cp, raw)
		return cp, nil
	}
	if isArrayOID(oid) {
		_, elems, err := DecodeBinaryArray(raw)
		return elems, err
	}
	if oid == OIDNumeric {
		return DecodeNumericBinary(raw)
	}
	return decodePGBinaryScalar(raw, oid, time.UTC)
}

func unwrapCopyValuer(val any) (any, error) {
	if val == nil {
		return nil, nil
	}
	// Preserve UUID as [16]byte rather than converting early to string.
	if u, ok := val.(UUID); ok {
		return u, nil
	}
	rv := reflect.ValueOf(val)
	if rv.Kind() == reflect.Pointer && rv.IsNil() {
		return nil, nil
	}
	if valuer, ok := val.(driver.Valuer); ok {
		return valuer.Value()
	}
	return val, nil
}
