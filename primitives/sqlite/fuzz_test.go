package sqlite

import (
	"context"
	"encoding/binary"
	"testing"
)

func FuzzSQLite(f *testing.F) {
	f.Add([]byte("SELECT 1 + 2, UPPER('rawgo'), COALESCE(NULL, 'ok');"))
	f.Add([]byte("CREATE TABLE t (id INTEGER PRIMARY KEY, name TEXT UNIQUE); INSERT INTO t VALUES (1, 'a') ON CONFLICT(name) DO NOTHING;"))
	f.Add([]byte("SELECT * FROM sqlite_schema WHERE type = 'table' ORDER BY name DESC LIMIT 5;"))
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
