package postgres_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	rawsql "rawgo.local/primitives/sql"
	"rawgo.local/primitives/sql/postgres"
)

func pbkdf2SHA256Stdlib(password, salt []byte, iter int) []byte {
	prf := func(key, data []byte) []byte {
		mac := hmac.New(sha256.New, key)
		mac.Write(data)
		return mac.Sum(nil)
	}
	var block [4]byte
	binary.BigEndian.PutUint32(block[:], 1)
	u := prf(password, append(append([]byte(nil), salt...), block[:]...))
	out := append([]byte(nil), u...)
	for i := 2; i <= iter; i++ {
		u = prf(password, u)
		for j := range out {
			out[j] ^= u[j]
		}
	}
	return out
}

func writePGMsg(w io.Writer, msgType byte, body []byte) error {
	var hdr [5]byte
	hdr[0] = msgType
	binary.BigEndian.PutUint32(hdr[1:5], uint32(len(body)+4))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if len(body) > 0 {
		_, err := w.Write(body)
		return err
	}
	return nil
}

func readPGStartup(r io.Reader) (uint32, []byte, error) {
	var hdr [8]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	totalLen := int(binary.BigEndian.Uint32(hdr[0:4]))
	code := binary.BigEndian.Uint32(hdr[4:8])
	if totalLen > 8 {
		rest := make([]byte, totalLen-8)
		if _, err := io.ReadFull(r, rest); err != nil {
			return 0, nil, err
		}
		return code, rest, nil
	}
	return code, nil, nil
}

func readPGFrontendMsg(r io.Reader) (byte, []byte, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	n := int(binary.BigEndian.Uint32(hdr[1:5])) - 4
	body := make([]byte, n)
	if n > 0 {
		if _, err := io.ReadFull(r, body); err != nil {
			return hdr[0], nil, err
		}
	}
	return hdr[0], body, nil
}

func generateTestPKI(t *testing.T) (caPath string, serverTLS *tls.Config) {
	t.Helper()
	caKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa key: %v", err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "RawGo Test PG Root CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create ca: %v", err)
	}
	caCert, _ := x509.ParseCertificate(caDER)
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	caPath = filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caPath, caPEM, 0o600); err != nil {
		t.Fatalf("write ca.pem: %v", err)
	}

	srvKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	srvTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "localhost"},
		DNSNames:     []string{"localhost"},
		IPAddresses:  []ipSliceHelper{net.ParseIP("127.0.0.1")}[0:1],
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	srvDER, err := x509.CreateCertificate(rand.Reader, srvTmpl, caCert, &srvKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create srv cert: %v", err)
	}
	srvCert := tls.Certificate{
		Certificate: [][]byte{srvDER},
		PrivateKey:  srvKey,
	}
	return caPath, &tls.Config{Certificates: []tls.Certificate{srvCert}, MinVersion: tls.VersionTLS12}
}

type ipSliceHelper = net.IP

func TestPostgresExtendedQuerySCRAMTLSNumericAndCancelProtocol(t *testing.T) {
	t.Parallel()

	// Reject sslmode=prefer to prevent silent TLS downgrade
	if _, err := postgres.ParseDSN("postgres://u:p@127.0.0.1:5432/db?sslmode=prefer"); err == nil {
		t.Fatal("expected ParseDSN to reject sslmode=prefer")
	}

	caFile, srvTLS := generateTestPKI(t)
	const expectedPassword = "pg-scram-secret-password"
	var cancelReceived atomic.Bool
	var sawParseMessage atomic.Bool
	var sawBindMessage atomic.Bool

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			rawConn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(nc net.Conn) {
				defer nc.Close()
				code, rest, err := readPGStartup(nc)
				if err != nil {
					return
				}
				// Check for out-of-band CancelRequest (80877102)
				if code == 80877102 && len(rest) == 8 {
					pid := binary.BigEndian.Uint32(rest[0:4])
					secret := binary.BigEndian.Uint32(rest[4:8])
					if pid == 4242 && secret == 9999 {
						cancelReceived.Store(true)
					}
					return
				}
				// Expect SSLRequest (80877103)
				if code != 80877103 {
					return
				}
				if _, err := nc.Write([]byte{'S'}); err != nil {
					return
				}
				tlsConn := tls.Server(nc, srvTLS)
				if err := tlsConn.Handshake(); err != nil {
					return
				}
				defer tlsConn.Close()

				// Read StartupMessage v3.0 (196608)
				vCode, _, err := readPGStartup(tlsConn)
				if err != nil || vCode != 196608 {
					return
				}

				// Perform full RFC 5802 SCRAM-SHA-256 handshake!
				var authSASL bytes.Buffer
				binary.Write(&authSASL, binary.BigEndian, int32(10))
				authSASL.WriteString("SCRAM-SHA-256\x00\x00")
				_ = writePGMsg(tlsConn, 'R', authSASL.Bytes())

				mType, saslInit, err := readPGFrontendMsg(tlsConn)
				if err != nil || mType != 'p' {
					return
				}
				// Extract client-first-message after mechanism\0 + int32 len
				nulIdx := bytes.IndexByte(saslInit, 0)
				clientFirst := string(saslInit[nulIdx+5:]) // e.g., "n,,n=,r=<cNonce>"
				bareClientFirst := strings.TrimPrefix(clientFirst, "n,,")
				parts := strings.Split(bareClientFirst, ",")
				cNonce := strings.TrimPrefix(parts[1], "r=")
				fullNonce := cNonce + "srvNonceXYZ"
				salt := []byte("0123456789abcdef")
				iters := 4096
				serverFirst := "r=" + fullNonce + ",s=" + base64.StdEncoding.EncodeToString(salt) + ",i=4096"

				var authCont bytes.Buffer
				binary.Write(&authCont, binary.BigEndian, int32(11))
				authCont.WriteString(serverFirst)
				_ = writePGMsg(tlsConn, 'R', authCont.Bytes())

				mType, saslFinal, err := readPGFrontendMsg(tlsConn)
				if err != nil || mType != 'p' {
					return
				}
				clientFinal := string(saslFinal)
				proofIdx := strings.LastIndex(clientFinal, ",p=")
				withoutProof := clientFinal[:proofIdx]
				authMessage := bareClientFirst + "," + serverFirst + "," + withoutProof

				saltedPw := pbkdf2SHA256Stdlib([]byte(expectedPassword), salt, iters)
				macSrv := hmac.New(sha256.New, saltedPw)
				macSrv.Write([]byte("Server Key"))
				serverKey := macSrv.Sum(nil)
				macSig := hmac.New(sha256.New, serverKey)
				macSig.Write([]byte(authMessage))
				serverSig := macSig.Sum(nil)

				var authFinal bytes.Buffer
				binary.Write(&authFinal, binary.BigEndian, int32(12))
				authFinal.WriteString("v=" + base64.StdEncoding.EncodeToString(serverSig))
				_ = writePGMsg(tlsConn, 'R', authFinal.Bytes())

				// AuthenticationOk + BackendKeyData (pid=4242, secret=9999) + ReadyForQuery('I')
				_ = writePGMsg(tlsConn, 'R', []byte{0, 0, 0, 0})
				var bkd [8]byte
				binary.BigEndian.PutUint32(bkd[0:4], 4242)
				binary.BigEndian.PutUint32(bkd[4:8], 9999)
				_ = writePGMsg(tlsConn, 'K', bkd[:])
				_ = writePGMsg(tlsConn, 'Z', []byte{'I'})

				var lastSQL string
				for {
					ft, body, err := readPGFrontendMsg(tlsConn)
					if err != nil {
						return
					}
					switch ft {
					case 'P': // Parse
						sawParseMessage.Store(true)
						nul1 := bytes.IndexByte(body, 0)
						nul2 := bytes.IndexByte(body[nul1+1:], 0)
						lastSQL = string(body[nul1+1 : nul1+1+nul2])
						_ = writePGMsg(tlsConn, '1', nil) // ParseComplete
					case 'B': // Bind
						sawBindMessage.Store(true)
						_ = writePGMsg(tlsConn, '2', nil) // BindComplete
					case 'D': // Describe
						if len(body) > 0 && body[0] == 'P' {
							if strings.Contains(lastSQL, "pg_sleep") {
								// Block until CancelRequest arrives!
								deadline := time.Now().Add(2 * time.Second)
								for !cancelReceived.Load() && time.Now().Before(deadline) {
									time.Sleep(10 * time.Millisecond)
								}
								// Return SQLSTATE 57014 query_canceled ErrorResponse
								var errBuf bytes.Buffer
								errBuf.WriteString("SERROR\x00C57014\x00Mcanceling statement due to user request\x00\x00")
								_ = writePGMsg(tlsConn, 'E', errBuf.Bytes())
							} else {
								// RowDescription: 1 column "amount" OID 1700 (NUMERIC)
								var rd bytes.Buffer
								binary.Write(&rd, binary.BigEndian, int16(1))
								rd.WriteString("amount\x00")
								binary.Write(&rd, binary.BigEndian, uint32(0))    // tableOID
								binary.Write(&rd, binary.BigEndian, int16(0))     // attrNum
								binary.Write(&rd, binary.BigEndian, uint32(1700)) // NUMERICOID
								binary.Write(&rd, binary.BigEndian, int16(-1))    // size
								binary.Write(&rd, binary.BigEndian, int32(-1))    // mod
								binary.Write(&rd, binary.BigEndian, int16(0))     // text format
								_ = writePGMsg(tlsConn, 'T', rd.Bytes())
							}
						} else {
							// ParameterDescription (1 param) + NoData
							var pd bytes.Buffer
							binary.Write(&pd, binary.BigEndian, int16(1))
							binary.Write(&pd, binary.BigEndian, uint32(0))
							_ = writePGMsg(tlsConn, 't', pd.Bytes())
							_ = writePGMsg(tlsConn, 'n', nil)
						}
					case 'E': // Execute
						if !strings.Contains(lastSQL, "pg_sleep") {
							val := "98765432109876543210.123456789012345678"
							var dr bytes.Buffer
							binary.Write(&dr, binary.BigEndian, int16(1))
							binary.Write(&dr, binary.BigEndian, int32(len(val)))
							dr.WriteString(val)
							_ = writePGMsg(tlsConn, 'D', dr.Bytes())
							_ = writePGMsg(tlsConn, 'C', []byte("SELECT 1\x00"))
						}
					case 'S': // Sync
						_ = writePGMsg(tlsConn, 'Z', []byte{'I'})
					case 'C': // Close
						_ = writePGMsg(tlsConn, '3', nil)
					case 'Q': // Simple Query (for Ping / BEGIN / COMMIT)
						_ = writePGMsg(tlsConn, 'C', []byte("OK\x00"))
						_ = writePGMsg(tlsConn, 'Z', []byte{'I'})
					case 'X':
						return
					}
				}
			}(rawConn)
		}
	}()

	host, port, _ := net.SplitHostPort(ln.Addr().String())
	connector, err := postgres.NewConnector(postgres.Config{
		Host:       host,
		Port:       port,
		User:       "app",
		Password:   expectedPassword,
		Database:   "ledger",
		SSLMode:    postgres.SSLModeVerifyFull,
		CAFile:     caFile,
		ServerName: "localhost",
	})
	if err != nil {
		t.Fatalf("postgres.NewConnector failed: %v", err)
	}

	db, err := rawsql.OpenAndVerify(context.Background(), rawsql.Config{
		Dialect:   rawsql.Postgres,
		Connector: connector,
	})
	if err != nil {
		t.Fatalf("OpenAndVerify against PG Extended Query TLS+SCRAM server failed: %v", err)
	}
	defer db.Close()

	// 1. Verify Extended Query ('P'+'B'+'D'+'E'+'S') parameter binding + exact NUMERIC -> rawsql.Decimal (zero float64 loss!)
	gotDec, err := rawsql.SelectScalar[rawsql.Decimal](context.Background(), db, "SELECT amount FROM accounts WHERE owner = ?", "alice'; DROP TABLE accounts; --")
	if err != nil {
		t.Fatalf("SelectScalar[Decimal] failed: %v", err)
	}
	if gotDec.String() != "98765432109876543210.123456789012345678" {
		t.Fatalf("NUMERIC exactness lost: got %s", gotDec.String())
	}
	if !sawParseMessage.Load() || !sawBindMessage.Load() {
		t.Fatal("driver did not use Extended Query Protocol Parse/Bind parameter binding!")
	}

	// 2. Verify out-of-band CancelRequest (80877102) on context cancellation
	cCtx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	_, cancelErr := db.Query(cCtx, "SELECT pg_sleep(?)", 10)
	if cancelErr == nil || (!errors.Is(cancelErr, context.DeadlineExceeded) && rawsql.ClassifyKind(cancelErr) != rawsql.KindCanceled) {
		t.Fatalf("expected canceled/deadline error, got %v", cancelErr)
	}
	waitDeadline := time.Now().Add(500 * time.Millisecond)
	for !cancelReceived.Load() && time.Now().Before(waitDeadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !cancelReceived.Load() {
		t.Fatal("out-of-band PostgreSQL CancelRequest (80877102) was not delivered!")
	}
}

func TestLivePostgresIntegration(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("RAWGO_SQL_TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("UNVERIFIED: RAWGO_SQL_TEST_POSTGRES_DSN is not set and no PostgreSQL server binary is installed on this host; PostgreSQL remains protocol-verified only on this machine.")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	db, err := rawsql.OpenAndVerify(ctx, rawsql.Config{
		Dialect:    rawsql.Postgres,
		DriverName: "rawgo-pg",
		DSN:        dsn,
	})
	if err != nil {
		t.Fatalf("live PostgreSQL OpenAndVerify failed: %v", err)
	}
	defer db.Close()
}
