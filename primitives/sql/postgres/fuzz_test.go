package postgres_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/sql/postgres"
)

func FuzzPostgresWireProtocol(f *testing.F) {
	// Seed 1: AuthOk + BackendKeyData + ReadyForQuery + ParseComplete + RowDescription + DataRow + CommandComplete + ReadyForQuery
	var validStream bytes.Buffer
	writePGMsg(&validStream, 'R', []byte{0, 0, 0, 0})
	writePGMsg(&validStream, 'K', []byte{0, 0, 1, 1, 0, 0, 2, 2})
	writePGMsg(&validStream, 'A', []byte{0, 0, 0, 99, 'c', 'h', 0, 'p', 'l', 0})
	writePGMsg(&validStream, 'Z', []byte{'I'})
	writePGMsg(&validStream, '1', nil)
	writePGMsg(&validStream, 't', []byte{0, 1, 0, 0, 0, 20})
	writePGMsg(&validStream, 'T', buildRowDescBytes([]string{"v"}, []uint32{postgres.OIDInt8}, []uint16{1}))
	writePGMsg(&validStream, 'Z', []byte{'I'})
	writePGMsg(&validStream, '2', nil)
	writePGMsg(&validStream, 'T', buildRowDescBytes([]string{"v"}, []uint32{postgres.OIDInt8}, []uint16{1}))
	writePGMsg(&validStream, 'D', buildDataRowBytes([][]byte{{0, 0, 0, 0, 0, 0, 0, 7}}, []bool{false}))
	writePGMsg(&validStream, 'C', []byte("SELECT 1\x00"))
	writePGMsg(&validStream, 'Z', []byte{'I'})
	f.Add(validStream.Bytes())

	// Seed 2: Malformed SASL challenge
	var saslStream bytes.Buffer
	writePGMsg(&saslStream, 'R', append([]byte{0, 0, 0, 10}, []byte("SCRAM-SHA-256\x00\x00")...))
	writePGMsg(&saslStream, 'R', append([]byte{0, 0, 0, 11}, []byte("r=bad,s=AAAA,i=99999999")...))
	f.Add(saslStream.Bytes())

	// Seed 3: Oversized header + truncated payload
	f.Add([]byte{'R', 0x7f, 0xff, 0xff, 0xff, 0, 0})
	f.Add([]byte{'E', 0, 0, 0, 20, 'S', 'F', 'A', 'T', 'A', 'L', 0, 'C', '2', '8', 'P', '0', '1', 0, 0})

	// Seed 4: CopyIn / CopyOut stream
	var copyStream bytes.Buffer
	writePGMsg(&copyStream, 'R', []byte{0, 0, 0, 0})
	writePGMsg(&copyStream, 'Z', []byte{'I'})
	writePGMsg(&copyStream, 'H', []byte{0, 0, 1, 0, 0})
	writePGMsg(&copyStream, 'd', []byte("1,hello\n"))
	writePGMsg(&copyStream, 'c', nil)
	writePGMsg(&copyStream, 'C', []byte("COPY 1\x00"))
	writePGMsg(&copyStream, 'Z', []byte{'I'})
	f.Add(copyStream.Bytes())

	f.Fuzz(func(t *testing.T, serverBytes []byte) {
		// Also fuzz ParseDSN on arbitrary input strings without panicking or leaking secrets.
		_, _ = postgres.ParseDSN(string(serverBytes))

		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return
		}
		defer ln.Close()

		done := make(chan struct{})
		go func() {
			defer close(done)
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(80 * time.Millisecond))
			// Drain client startup packet before writing fuzzed server frames.
			var startupHdr [8]byte
			if _, err := conn.Read(startupHdr[:]); err != nil {
				return
			}
			_, _ = conn.Write(serverBytes)
			// Drain any subsequent frontend messages briefly so client writes don't EPIPE prematurely.
			var sink [512]byte
			for range 4 {
				if _, err := conn.Read(sink[:]); err != nil {
					break
				}
			}
		}()

		host, port, _ := net.SplitHostPort(ln.Addr().String())
		db, err := postgres.OpenDB(postgres.Config{
			Host:            host,
			Port:            port,
			User:            "fuzz",
			Password:        "fuzzpw",
			Database:        "fuzzdb",
			SSLMode:         postgres.SSLModeDisable,
			ConnectTimeout:  60 * time.Millisecond,
			ReadTimeout:     60 * time.Millisecond,
			WriteTimeout:    60 * time.Millisecond,
			MaxMessageBytes: 64 * 1024,
		})
		if err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
			rows, qErr := db.QueryContext(ctx, "SELECT $1", int64(7))
			if qErr == nil {
				for rows.Next() {
					var v any
					_ = rows.Scan(&v)
				}
				_ = rows.Close()
			}
			var out bytes.Buffer
			_, _ = postgres.CopyOut(ctx, db, "COPY t TO STDOUT", &out)
			_, _ = postgres.CopyIn(ctx, db, "COPY t FROM STDIN", strings.NewReader("a\n"))
			cancel()
			_ = db.Close()
		}
		<-done
	})
}

func FuzzPostgresBinaryNumericAndArrays(f *testing.F) {
	n1, _ := postgres.EncodeNumericBinary("-98765432109876543210.0000123456789")
	f.Add(n1, "-98765432109876543210.0000123456789")

	_, a1, _ := postgres.EncodeBinaryArray([]string{"alpha", `quote"x`, "NULL"})
	f.Add(a1, `{"alpha","quote\"x",NULL,"NULL"}`)

	copyBytes, _ := postgres.EncodeBinaryCopyRows(
		[]uint32{postgres.OIDInt8, postgres.OIDNumeric, postgres.OIDUUID, postgres.OIDInt4Array},
		[][]any{{int64(9), "123.4500", "f47ac10b-58cc-4372-a567-0e02b2c3d479", []int32{1, -2, 3}}},
	)
	f.Add(copyBytes, "123.4500")

	// Adversarial binary headers (huge ndigits/weight/dimLen/extLen)
	badArr := make([]byte, 20)
	binary.BigEndian.PutUint32(badArr[0:4], 1)
	binary.BigEndian.PutUint32(badArr[8:12], postgres.OIDText)
	binary.BigEndian.PutUint32(badArr[12:16], 0x7fffffff)
	f.Add(badArr, "{a,b,")

	f.Fuzz(func(t *testing.T, raw []byte, text string) {
		// 1. Binary NUMERIC decode + round-trip invariant
		if decStr, err := postgres.DecodeNumericBinary(raw); err == nil {
			reenc, err := postgres.EncodeNumericBinary(decStr)
			if err != nil {
				t.Fatalf("EncodeNumericBinary failed on valid decoded string %q: %v", decStr, err)
			}
			roundTrip, err := postgres.DecodeNumericBinary(reenc)
			if err != nil || roundTrip != decStr {
				t.Fatalf("NUMERIC round-trip mismatch: %q -> %q (err=%v)", decStr, roundTrip, err)
			}
		}

		// 2. Text NUMERIC encode + decode invariant
		if bin, err := postgres.EncodeNumericBinary(text); err == nil {
			if _, err := postgres.DecodeNumericBinary(bin); err != nil {
				t.Fatalf("DecodeNumericBinary failed on EncodeNumericBinary(%q): %v", text, err)
			}
		}

		// 3. Binary 1D Array decode + FormatTextArray
		if _, elems, err := postgres.DecodeBinaryArray(raw); err == nil {
			_, _ = postgres.FormatTextArray(elems)
		}

		// 4. Text 1D Array parse + binary re-encode
		if toks, err := postgres.ParseTextArray(text); err == nil {
			vals := make([]*string, len(toks))
			for i := range toks {
				if !toks[i].Null {
					v := toks[i].Value
					vals[i] = &v
				}
			}
			if binArr, err := postgres.EncodeBinaryArrayForOID(vals, postgres.OIDTextArray); err == nil {
				_, gotElems, err := postgres.DecodeBinaryArray(binArr)
				if err != nil || len(gotElems) != len(vals) {
					t.Fatalf("1D TEXT[] binary round-trip failed: len=%d want=%d err=%v", len(gotElems), len(vals), err)
				}
			}
		}

		// 5. UUID & Binary PGCOPY decoder safety
		if u, err := postgres.ParseUUID(text); err == nil {
			u2, err := postgres.ParseUUID(u.String())
			if err != nil || u2 != u {
				t.Fatalf("UUID round-trip mismatch: %v != %v (err=%v)", u, u2, err)
			}
		}
		_, _ = postgres.DecodeBinaryCopyRows(raw, []uint32{postgres.OIDInt8, postgres.OIDNumeric, postgres.OIDTextArray})
	})
}
