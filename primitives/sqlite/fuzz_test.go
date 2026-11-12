package sqlite

import (
	"bytes"
	"context"
	"encoding/binary"
	"testing"
)

func FuzzSQLite(f *testing.F) {
	f.Add([]byte("SELECT 1 + 2, UPPER('rawgo'), COALESCE(NULL, 'ok');"))
	f.Add([]byte("CREATE TABLE t (id INTEGER PRIMARY KEY, name TEXT UNIQUE); INSERT INTO t VALUES (1, 'a') ON CONFLICT(name) DO NOTHING;"))
	f.Add([]byte("SELECT * FROM sqlite_schema WHERE type = 'table' ORDER BY name DESC LIMIT 5;"))
	f.Add([]byte("WITH RECURSIVE cnt(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM cnt WHERE x < 5) SELECT x, ROW_NUMBER() OVER (ORDER BY x DESC) FROM cnt;"))
	f.Add([]byte("PRAGMA foreign_keys = ON; CREATE TABLE p(id INT PRIMARY KEY); CREATE TABLE c(id INT, pid INT REFERENCES p(id) ON DELETE CASCADE); ALTER TABLE c ADD COLUMN note TEXT DEFAULT 'x';"))
	f.Add([]byte{0x04, 0x00, 0x08, 0x09, 0x17, 'h', 'e', 'l', 'l', 'o'})
	f.Add([]byte{0x81, 0x82, 0x83, 0x84, 0x85, 0x86, 0x87, 0x88, 0xff})

	f.Fuzz(func(t *testing.T, data []byte) {
		// 1. Varint round-trip & arbitrary decode safety
		if len(data) >= 8 {
			u := binary.BigEndian.Uint64(data[:8])
			var vbuf [9]byte
			n := PutVarint(vbuf[:], u)
			got, m := GetVarint(vbuf[:n])
			if m != n || got != u {
				t.Fatalf("varint roundtrip mismatch for %d", u)
			}
		}
		_, _ = GetVarint(data)

		// 2. Serial record decode/re-encode safety
		if vals, err := DecodeRecord(data); err == nil {
			enc := EncodeRecord(vals)
			vals2, err2 := DecodeRecord(enc)
			if err2 != nil || len(vals2) != len(vals) {
				t.Fatalf("record re-encode failed: err=%v len=%d/%d", err2, len(vals2), len(vals))
			}
		}

		// 3. Header parse safety
		_, _ = ParseHeader(data)

		// 4. SQL Lexer, Parser & in-memory Engine execution safety (must never panic)
		sqlStr := string(data)
		if _, err := ParseSQL(sqlStr); err == nil {
			eng, err := OpenEngine(":memory:")
			if err == nil {
				_, _ = eng.Query(context.Background(), sqlStr)
				_ = eng.Close()
			}
		}
	})
}

func FuzzWALFrameDecoder(f *testing.F) {
	seedHdr := WALHeader{
		Magic:         WALMagicLE,
		FormatVersion: WALFormatVersion,
		PageSize:      DefaultPageSize,
		CheckpointSeq: 1,
		Salt1:         0x11223344,
		Salt2:         0x55667788,
	}
	rawSeedHdr, _ := seedHdr.MarshalBinary()
	seedPage := bytes.Repeat([]byte{0xab}, DefaultPageSize)
	seedFrame, _, _, _ := EncodeWALFrame(seedHdr, seedHdr.Checksum0, seedHdr.Checksum1, 1, 1, seedPage)

	validBlob := append(rawSeedHdr[:], seedFrame...)
	f.Add(validBlob)
	f.Add(rawSeedHdr[:])
	f.Add([]byte{0x37, 0x7f, 0x06, 0x83, 0x00, 0x2d, 0xe2, 0x18})

	f.Fuzz(func(t *testing.T, data []byte) {
		// Arbitrary input must never panic in WAL header/frame decoders.
		wh, err := ParseWALHeader(data)
		if err == nil && len(data) > WALHeaderSize {
			_, _ = ParseWALFrameHeader(data[WALHeaderSize:])
			if wh.PageSize == DefaultPageSize {
				fh, pg, decErr := DecodeWALFrame(wh, wh.Checksum0, wh.Checksum1, data[WALHeaderSize:])
				if decErr == nil {
					reEnc, s0, s1, encErr := EncodeWALFrame(wh, wh.Checksum0, wh.Checksum1, fh.PageNumber, fh.DBSizeAfterCommit, pg)
					if encErr != nil || s0 != fh.Checksum0 || s1 != fh.Checksum1 || !bytes.Equal(reEnc[:WALHeaderSize+DefaultPageSize-WALHeaderSize+WALFrameHeaderSize], data[WALHeaderSize:WALHeaderSize+WALFrameHeaderSize+DefaultPageSize]) {
						t.Fatalf("WAL frame roundtrip mismatch: encErr=%v", encErr)
					}
				}
			}
		}
		_, _ = ParseWALFrameHeader(data)
	})
}
