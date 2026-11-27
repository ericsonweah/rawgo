package mysql_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
	"github.com/ericsonweah/rawgo/primitives/sql/mysql"
)

func buildHandshakeV10(connID uint32, capabilityFlags uint32, plugin string) []byte {
	var payload []byte
	payload = append(payload, 10) // protocol version 10
	payload = append(payload, []byte("8.4.13-sim\x00")...)
	var cid [4]byte
	binary.LittleEndian.PutUint32(cid[:], connID)
	payload = append(payload, cid[:]...)
	payload = append(payload, []byte("12345678")...) // auth-plugin-data-part-1 (8B)
	payload = append(payload, 0x00)                  // filler
	var capLow, capHigh [2]byte
	binary.LittleEndian.PutUint16(capLow[:], uint16(capabilityFlags&0xffff))
	binary.LittleEndian.PutUint16(capHigh[:], uint16(capabilityFlags>>16))
	payload = append(payload, capLow[:]...)
	payload = append(payload, 45)         // utf8mb4
	payload = append(payload, 0x02, 0x00) // SERVER_STATUS_AUTOCOMMIT
	payload = append(payload, capHigh[:]...)
	payload = append(payload, 21) // scramble length (8 + 13)
	payload = append(payload, make([]byte, 10)...)
	payload = append(payload, []byte("901234567890\x00")...) // 12B + NUL = 13B
	payload = append(payload, []byte(plugin)...)
	payload = append(payload, 0x00)
	return payload
}

func writeWirePacket(w io.Writer, seq byte, payload []byte) error {
	hdr := [4]byte{
		byte(len(payload)),
		byte(len(payload) >> 8),
		byte(len(payload) >> 16),
		seq,
	}
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		_, err := w.Write(payload)
		return err
	}
	return nil
}

func readWirePacket(r io.Reader) (byte, []byte, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	n := int(uint32(hdr[0]) | uint32(hdr[1])<<8 | uint32(hdr[2])<<16)
	buf := make([]byte, n)
	if n > 0 {
		if _, err := io.ReadFull(r, buf); err != nil {
			return hdr[3], nil, err
		}
	}
	return hdr[3], buf, nil
}

func startWireServer(t *testing.T, handler func(conn net.Conn)) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen failed: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(nc net.Conn) {
				defer nc.Close()
				handler(nc)
			}(c)
		}
	}()
	return ln.Addr().String()
}

func TestDSNSecurityAndNoSilentTLSDowngrade(t *testing.T) {
	t.Parallel()

	// 1. tls=preferred must be rejected to prevent silent downgrade
	if _, err := mysql.ParseDSN("app:s3cr3t@tcp(127.0.0.1:3306)/prod?tls=preferred"); err == nil {
		t.Fatal("expected ParseDSN to reject tls=preferred, got nil")
	}

	// 2. Redacted() must scrub password
	cfg, err := mysql.ParseDSN("mysql://admin:TopSecretPass!@127.0.0.1:3306/app?tls=disable")
	if err != nil {
		t.Fatalf("ParseDSN failed: %v", err)
	}
	if strings.Contains(cfg.Redacted(), "TopSecretPass!") {
		t.Fatalf("Config.Redacted() leaked password: %s", cfg.Redacted())
	}

	// 3. Server omits CLIENT_SSL (0x00000800) while client demands TLSModeVerifyFull -> fail closed!
	const baseCapsNoSSL uint32 = 0x00000001 | 0x00000200 | 0x00008000 | 0x00080000
	addrNoSSL := startWireServer(t, func(c net.Conn) {
		_ = writeWirePacket(c, 0, buildHandshakeV10(1, baseCapsNoSSL, "caching_sha2_password"))
	})
	connNoSSL, err := mysql.NewConnector(mysql.Config{
		Network:        "tcp",
		Addr:           addrNoSSL,
		User:           "root",
		Password:       "pw",
		TLSMode:        mysql.TLSModeVerifyFull,
		ServerName:     "localhost",
		ConnectTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewConnector failed: %v", err)
	}
	_, err = connNoSSL.Connect(context.Background())
	if err == nil || !strings.Contains(err.Error(), "TLS") {
		t.Fatalf("expected TLS capability rejection, got %v", err)
	}
}

func TestUnsupportedAndUnencryptedAuthRefusals(t *testing.T) {
	t.Parallel()
	const baseCaps uint32 = 0x00000001 | 0x00000200 | 0x00008000 | 0x00080000

	// 1. Server requests insecure legacy mysql_old_password -> rejected explicitly
	addrOld := startWireServer(t, func(c net.Conn) {
		_ = writeWirePacket(c, 0, buildHandshakeV10(1, baseCaps, "mysql_old_password"))
		_, _, _ = readWirePacket(c)
	})
	cOld, _ := mysql.NewConnector(mysql.Config{
		Network: "tcp", Addr: addrOld, User: "u", Password: "p", TLSMode: mysql.TLSModeDisable,
	})
	if _, err := cOld.Connect(context.Background()); err == nil || !strings.Contains(err.Error(), "mysql_old_password") {
		t.Fatalf("expected mysql_old_password rejection, got %v", err)
	}

	// 2. caching_sha2_password cache miss (0x01 0x04) over non-TLS TCP WITHOUT AllowPublicKeyRetrieval or ServerPubKey -> rejected!
	addrSHA2 := startWireServer(t, func(c net.Conn) {
		_ = writeWirePacket(c, 0, buildHandshakeV10(2, baseCaps, "caching_sha2_password"))
		if _, _, err := readWirePacket(c); err != nil {
			return
		}
		// Send AuthMoreData perform_full_authentication (0x01, 0x04)
		_ = writeWirePacket(c, 2, []byte{0x01, 0x04})
	})
	cSHA2, _ := mysql.NewConnector(mysql.Config{
		Network:                 "tcp",
		Addr:                    addrSHA2,
		User:                    "u",
		Password:                "secret",
		TLSMode:                 mysql.TLSModeDisable,
		AllowPublicKeyRetrieval: false,
	})
	if _, err := cSHA2.Connect(context.Background()); err == nil || !strings.Contains(err.Error(), "AllowPublicKeyRetrieval") {
		t.Fatalf("expected caching_sha2_password non-TLS protection error, got %v", err)
	}
}

func TestProtocolSequenceAndOversizedPacketLimits(t *testing.T) {
	t.Parallel()
	const baseCaps uint32 = 0x00000001 | 0x00000200 | 0x00008000 | 0x00080000

	// 1. Oversized packet header (claims 12 MiB when MaxPacketBytes = 4096) rejected before allocation
	addrOversize := startWireServer(t, func(c net.Conn) {
		// Claim 12 MiB packet length in 4-byte header without even sending 12 MiB!
		fakeLen := 12 * 1024 * 1024
		hdr := [4]byte{byte(fakeLen), byte(fakeLen >> 8), byte(fakeLen >> 16), 0}
		_, _ = c.Write(hdr[:])
	})
	cOver, _ := mysql.NewConnector(mysql.Config{
		Network:        "tcp",
		Addr:           addrOversize,
		User:           "u",
		TLSMode:        mysql.TLSModeDisable,
		MaxPacketBytes: 4096,
	})
	if _, err := cOver.Connect(context.Background()); err == nil || !strings.Contains(err.Error(), "exceeds MaxPacketBytes") {
		t.Fatalf("expected MaxPacketBytes rejection, got %v", err)
	}

	// 2. Out-of-order sequence number after handshake
	addrBadSeq := startWireServer(t, func(c net.Conn) {
		_ = writeWirePacket(c, 0, buildHandshakeV10(3, baseCaps, "mysql_native_password"))
		if _, _, err := readWirePacket(c); err != nil {
			return
		}
		// Reply with seq=7 instead of seq=2!
		_ = writeWirePacket(c, 7, []byte{0x00, 0, 0, 2, 0, 0, 0})
	})
	cSeq, _ := mysql.NewConnector(mysql.Config{
		Network: "tcp", Addr: addrBadSeq, User: "u", TLSMode: mysql.TLSModeDisable,
	})
	if _, err := cSeq.Connect(context.Background()); err == nil || !strings.Contains(err.Error(), "out-of-order") {
		t.Fatalf("expected out-of-order sequence error, got %v", err)
	}
}

func TestReplayDisciplineAndMidCommitUncertainOutcome(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const baseCaps uint32 = 0x00000001 | 0x00000200 | 0x00008000 | 0x00080000
	okPkt := []byte{0x00, 1, 0, 0x02, 0x00, 0, 0}

	// Case A: Server drops connection AFTER client transmits COMMIT!
	// Driver MUST NOT return driver.ErrBadConn (which would cause database/sql replay bugs)
	// and rawsql.WithTx MUST surface ErrUncertainCommit!
	var commitConns atomic.Int32
	addrDropCommit := startWireServer(t, func(c net.Conn) {
		id := uint32(commitConns.Add(1))
		_ = writeWirePacket(c, 0, buildHandshakeV10(id, baseCaps, "mysql_native_password"))
		if _, _, err := readWirePacket(c); err != nil {
			return
		}
		_ = writeWirePacket(c, 2, okPkt) // Auth OK

		for {
			_, cmdPkt, err := readWirePacket(c)
			if err != nil || len(cmdPkt) == 0 {
				return
			}
			sqlText := ""
			if cmdPkt[0] == 0x03 { // COM_QUERY
				sqlText = string(cmdPkt[1:])
			}
			if strings.EqualFold(sqlText, "COMMIT") {
				// Simulate TCP reset/EOF AFTER server receives COMMIT!
				_ = c.Close()
				return
			}
			_ = writeWirePacket(c, 1, okPkt)
		}
	})

	connCommit, err := mysql.NewConnector(mysql.Config{
		Network: "tcp", Addr: addrDropCommit, User: "u", TLSMode: mysql.TLSModeDisable,
	})
	if err != nil {
		t.Fatalf("NewConnector failed: %v", err)
	}
	db, err := rawsql.Open(rawsql.Config{
		Dialect:      rawsql.MySQL,
		Connector:    connCommit,
		MaxOpenConns: 2,
	})
	if err != nil {
		t.Fatalf("rawsql.Open failed: %v", err)
	}
	defer db.Close()

	txCalls := 0
	txErr := rawsql.WithTx(ctx, db, rawsql.TxOptions{}, func(tx *rawsql.Tx) error {
		txCalls++
		_, err := tx.Exec(ctx, "INSERT INTO payments VALUES (1)")
		return err
	})
	if !errors.Is(txErr, rawsql.ErrUncertainCommit) || !rawsql.IsUncertainOutcome(txErr) {
		t.Fatalf("expected ErrUncertainCommit on mid-COMMIT EOF, got %v", txErr)
	}
	if errors.Is(txErr, driver.ErrBadConn) {
		t.Fatalf("mid-COMMIT failure MUST NEVER wrap driver.ErrBadConn: %v", txErr)
	}
	if txCalls != 1 {
		t.Fatalf("tx callback ran %d times, want 1 (zero automatic replay)", txCalls)
	}

	// Next query on the pool must cleanly establish a fresh connection because the poisoned conn was discarded!
	sqlDB := sql.OpenDB(connCommit)
	defer sqlDB.Close()
	if _, err := sqlDB.ExecContext(ctx, "SELECT 1"); err != nil {
		t.Fatalf("fresh connection recovery failed: %v", err)
	}
}
