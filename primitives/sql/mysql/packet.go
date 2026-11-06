package mysql

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

const maxSinglePacketPayload = 0xffffff // 16,777,215 bytes (24-bit MySQL packet length max)

// DriverError is a structured, secret-safe error returned by the RawGo MySQL/MariaDB driver.
// It satisfies rawgo-sql's ServerErrorer contract via standard Go structural typing
// without requiring an import cycle or shared dependency.
type DriverError struct {
	Category   string
	VendorCode int
	SQLState   string
	Uncertain  bool
	Message    string
	Cause      error
}

func newDriverError(category string, vendorCode int, sqlState string, uncertain bool, msg string, cause error) *DriverError {
	return &DriverError{
		Category:   category,
		VendorCode: vendorCode,
		SQLState:   sqlState,
		Uncertain:  uncertain,
		Message:    msg,
		Cause:      cause,
	}
}

func (e *DriverError) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.VendorCode != 0 || e.SQLState != "" {
		return fmt.Sprintf("mysql [%s] (Error %d / SQLSTATE %s): %s", e.Category, e.VendorCode, e.SQLState, e.Message)
	}
	if e.Cause != nil {
		return fmt.Sprintf("mysql [%s]: %s: %v", e.Category, e.Message, e.Cause)
	}
	return fmt.Sprintf("mysql [%s]: %s", e.Category, e.Message)
}

func (e *DriverError) Unwrap() error                { return e.Cause }
func (e *DriverError) SQLStateCode() string         { return e.SQLState }
func (e *DriverError) VendorErrorCode() int         { return e.VendorCode }
func (e *DriverError) IsUncertainWireOutcome() bool { return e.Uncertain }
func (e *DriverError) ErrorCategory() string        { return e.Category }

// readPacket reads a complete logical MySQL Protocol v10 packet (transparently reassembling
// multi-packet messages split across 0xFFFFFF boundaries) while strictly enforcing sequence
// numbers and MaxPacketBytes allocation limits BEFORE allocating payload buffers.
func (c *mysqlConn) readPacket() ([]byte, error) {
	var total []byte
	for {
		var hdr [4]byte
		if _, err := io.ReadFull(c.rd, hdr[:]); err != nil {
			c.markPoisoned()
			return nil, c.wrapIOError("failed reading packet header", err)
		}

		pktLen := int(uint32(hdr[0]) | uint32(hdr[1])<<8 | uint32(hdr[2])<<16)
		seq := hdr[3]
		if seq != c.seq {
			c.markPoisoned()
			_ = c.netConn.Close()
			return nil, newDriverError("protocol", 0, "08S01", c.bytesSentForCurrentOp,
				fmt.Sprintf("out-of-order MySQL packet sequence: got %d, expected %d", seq, c.seq), nil)
		}
		c.seq++

		if len(total)+pktLen > c.cfg.MaxPacketBytes {
			c.markPoisoned()
			_ = c.netConn.Close()
			return nil, newDriverError("protocol", 0, "08S01", c.bytesSentForCurrentOp,
				fmt.Sprintf("incoming MySQL packet (%d bytes) exceeds MaxPacketBytes (%d)", len(total)+pktLen, c.cfg.MaxPacketBytes), nil)
		}

		if pktLen == 0 {
			if total == nil {
				return []byte{}, nil
			}
			return total, nil
		}

		if total == nil && pktLen < maxSinglePacketPayload {
			buf := make([]byte, pktLen)
			if _, err := io.ReadFull(c.rd, buf); err != nil {
				c.markPoisoned()
				return nil, c.wrapIOError("failed reading packet payload", err)
			}
			return buf, nil
		}

		chunk := make([]byte, pktLen)
		if _, err := io.ReadFull(c.rd, chunk); err != nil {
			c.markPoisoned()
			return nil, c.wrapIOError("failed reading multi-packet chunk", err)
		}
		total = append(total, chunk...)
		if pktLen < maxSinglePacketPayload {
			return total, nil
		}
	}
}

// writePacket frames and writes payload as one or more MySQL Protocol v10 packets,
// enforcing MaxPacketBytes BEFORE transmitting any bytes and handling partial socket writes.
func (c *mysqlConn) writePacket(payload []byte) error {
	if len(payload) > c.cfg.MaxPacketBytes {
		return newDriverError("protocol", 0, "", false,
			fmt.Sprintf("outgoing MySQL packet (%d bytes) exceeds MaxPacketBytes (%d)", len(payload), c.cfg.MaxPacketBytes), nil)
	}

	remaining := payload
	for {
		chunkLen := min(len(remaining), maxSinglePacketPayload)
		var hdr [4]byte
		hdr[0] = byte(chunkLen)
		hdr[1] = byte(chunkLen >> 8)
		hdr[2] = byte(chunkLen >> 16)
		hdr[3] = c.seq
		c.seq++

		if err := c.writeFull(hdr[:]); err != nil {
			c.markPoisoned()
			return c.wrapIOError("failed writing packet header", err)
		}
		c.bytesSentForCurrentOp = true

		if chunkLen > 0 {
			if err := c.writeFull(remaining[:chunkLen]); err != nil {
				c.markPoisoned()
				return c.wrapIOError("failed writing packet payload", err)
			}
			remaining = remaining[chunkLen:]
		}

		if chunkLen < maxSinglePacketPayload {
			return nil
		}
		// Exact multiple of 0xFFFFFF requires one trailing zero-length packet!
		if len(remaining) == 0 {
			var zeroHdr [4]byte
			zeroHdr[3] = c.seq
			c.seq++
			if err := c.writeFull(zeroHdr[:]); err != nil {
				c.markPoisoned()
				return c.wrapIOError("failed writing multi-packet terminator", err)
			}
			return nil
		}
	}
}

func (c *mysqlConn) writeFull(b []byte) error {
	for len(b) > 0 {
		n, err := c.netConn.Write(b)
		if n > 0 {
			c.bytesSentForCurrentOp = true
			b = b[n:]
		}
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
	}
	return nil
}

func (c *mysqlConn) resetBufferedReader() {
	c.rd = bufio.NewReaderSize(c.netConn, 32*1024)
}

// parseERRPacket decodes a MySQL/MariaDB ERR_Packet (0xFF header).
func parseERRPacket(pkt []byte, category string) *DriverError {
	if len(pkt) < 3 {
		return newDriverError(category, 0, "", false, "malformed short ERR_Packet", nil)
	}
	errCode := int(binary.LittleEndian.Uint16(pkt[1:3]))
	pos := 3
	sqlState := ""
	if pos+6 <= len(pkt) && pkt[pos] == '#' {
		sqlState = string(pkt[pos+1 : pos+6])
		pos += 6
	}
	msg := string(pkt[pos:])
	if category == "" {
		if errCode == 1044 || errCode == 1045 || errCode == 1698 || errCode == 1251 || sqlState == "28000" {
			category = "auth"
		} else if errCode == 1317 || errCode == 1969 || errCode == 3024 || sqlState == "70100" {
			category = "canceled"
		} else {
			category = "server"
		}
	}
	return newDriverError(category, errCode, sqlState, false, msg, nil)
}

type okPacket struct {
	affectedRows uint64
	lastInsertID uint64
	statusFlags  uint16
	warnings     uint16
}

// parseOKPacket decodes a MySQL/MariaDB OK_Packet (0x00 header).
func parseOKPacket(pkt []byte) (okPacket, error) {
	var out okPacket
	if len(pkt) < 7 {
		return out, errors.New("short OK_Packet")
	}
	pos := 1
	aff, n, ok := readLenEncInt(pkt[pos:])
	if !ok {
		return out, errors.New("malformed affected_rows in OK_Packet")
	}
	out.affectedRows = aff
	pos += n

	lastID, n, ok := readLenEncInt(pkt[pos:])
	if !ok {
		return out, errors.New("malformed last_insert_id in OK_Packet")
	}
	out.lastInsertID = lastID
	pos += n

	if pos+4 <= len(pkt) {
		out.statusFlags = binary.LittleEndian.Uint16(pkt[pos : pos+2])
		out.warnings = binary.LittleEndian.Uint16(pkt[pos+2 : pos+4])
	}
	return out, nil
}

func isEOFPacket(pkt []byte) bool {
	return len(pkt) >= 1 && len(pkt) < 9 && pkt[0] == 0xfe
}

func parseEOFPacketStatus(pkt []byte) uint16 {
	if len(pkt) >= 5 {
		return binary.LittleEndian.Uint16(pkt[3:5])
	}
	return 0
}

// readLenEncInt decodes a MySQL length-encoded integer (`< 0xfb`, `0xfc` 2B, `0xfd` 3B, `0xfe` 8B).
func readLenEncInt(b []byte) (val uint64, consumed int, ok bool) {
	if len(b) == 0 {
		return 0, 0, false
	}
	switch b[0] {
	case 0xfb:
		return 0, 1, false // NULL marker in text resultset
	case 0xfc:
		if len(b) < 3 {
			return 0, 0, false
		}
		return uint64(binary.LittleEndian.Uint16(b[1:3])), 3, true
	case 0xfd:
		if len(b) < 4 {
			return 0, 0, false
		}
		return uint64(b[1]) | uint64(b[2])<<8 | uint64(b[3])<<16, 4, true
	case 0xfe:
		if len(b) < 9 {
			return 0, 0, false
		}
		return binary.LittleEndian.Uint64(b[1:9]), 9, true
	case 0xff:
		return 0, 0, false
	default:
		return uint64(b[0]), 1, true
	}
}

func appendLenEncInt(dst []byte, v uint64) []byte {
	switch {
	case v < 251:
		return append(dst, byte(v))
	case v < 1<<16:
		return append(dst, 0xfc, byte(v), byte(v>>8))
	case v < 1<<24:
		return append(dst, 0xfd, byte(v), byte(v>>8), byte(v>>16))
	default:
		return append(dst, 0xfe,
			byte(v), byte(v>>8), byte(v>>16), byte(v>>24),
			byte(v>>32), byte(v>>40), byte(v>>48), byte(v>>56),
		)
	}
}

// readLenEncBytes returns a freshly copied slice of a length-encoded byte string (isNull=true on 0xfb).
func readLenEncBytes(b []byte) (out []byte, isNull bool, consumed int, err error) {
	if len(b) == 0 {
		return nil, false, 0, io.ErrUnexpectedEOF
	}
	if b[0] == 0xfb {
		return nil, true, 1, nil
	}
	length, n, ok := readLenEncInt(b)
	if !ok {
		return nil, false, 0, errors.New("malformed length-encoded string length")
	}
	end := uint64(n) + length
	if end > uint64(len(b)) {
		return nil, false, 0, io.ErrUnexpectedEOF
	}
	cp := make([]byte, int(length))
	copy(cp, b[n:int(end)])
	return cp, false, int(end), nil
}
