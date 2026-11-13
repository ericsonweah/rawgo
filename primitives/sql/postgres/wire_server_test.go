package postgres_test

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
	"github.com/ericsonweah/rawgo/primitives/sql/postgres"
)

// ============================================================================
// Deterministic In-Process PostgreSQL v3.0 Wire Fixture Server
// ============================================================================

type wirePKIOptions struct {
	keyKind string // "rsa256", "ecdsa384", "ecdsa512", "ed25519"
}

func generateCustomPKI(t *testing.T, opts wirePKIOptions) (caPath string, leafCert *x509.Certificate, serverTLS *tls.Config) {
	t.Helper()

	var caPub, srvPub any
	var caPriv, srvPriv crypto.Signer
	var sigAlg x509.SignatureAlgorithm

	switch opts.keyKind {
	case "ecdsa384":
		ck, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
		if err != nil {
			t.Fatalf("ca p384: %v", err)
		}
		sk, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
		if err != nil {
			t.Fatalf("srv p384: %v", err)
		}
		caPub, caPriv = &ck.PublicKey, ck
		srvPub, srvPriv = &sk.PublicKey, sk
		sigAlg = x509.ECDSAWithSHA384

	case "ecdsa512":
		ck, err := ecdsa.GenerateKey(elliptic.P521(), rand.Reader)
		if err != nil {
			t.Fatalf("ca p521: %v", err)
		}
		sk, err := ecdsa.GenerateKey(elliptic.P521(), rand.Reader)
		if err != nil {
			t.Fatalf("srv p521: %v", err)
		}
		caPub, caPriv = &ck.PublicKey, ck
		srvPub, srvPriv = &sk.PublicKey, sk
		sigAlg = x509.ECDSAWithSHA512

	case "ed25519":
		cpub, cpriv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatalf("ca ed25519: %v", err)
		}
		spub, spriv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatalf("srv ed25519: %v", err)
		}
		caPub, caPriv = cpub, cpriv
		srvPub, srvPriv = spub, spriv
		sigAlg = x509.PureEd25519

	default:
		ck, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatalf("ca rsa: %v", err)
		}
		sk, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatalf("srv rsa: %v", err)
		}
		caPub, caPriv = &ck.PublicKey, ck
		srvPub, srvPriv = &sk.PublicKey, sk
		sigAlg = x509.SHA256WithRSA
	}

	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(100),
		Subject:               pkix.Name{CommonName: "RawGo PG v3 Test Root CA " + opts.keyKind},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		SignatureAlgorithm:    sigAlg,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, caPub, caPriv)
	if err != nil {
		t.Fatalf("create ca (%s): %v", opts.keyKind, err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatalf("parse ca: %v", err)
	}
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	caPath = filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caPath, caPEM, 0o600); err != nil {
		t.Fatalf("write ca.pem: %v", err)
	}

	srvTmpl := &x509.Certificate{
		SerialNumber:       big.NewInt(200),
		Subject:            pkix.Name{CommonName: "localhost"},
		DNSNames:           []string{"localhost"},
		IPAddresses:        []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:          time.Now().Add(-time.Hour),
		NotAfter:           time.Now().Add(24 * time.Hour),
		SignatureAlgorithm: sigAlg,
		KeyUsage:           x509.KeyUsageDigitalSignature,
		ExtKeyUsage:        []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	srvDER, err := x509.CreateCertificate(rand.Reader, srvTmpl, caCert, srvPub, caPriv)
	if err != nil {
		t.Fatalf("create leaf cert (%s): %v", opts.keyKind, err)
	}
	leafCert, err = x509.ParseCertificate(srvDER)
	if err != nil {
		t.Fatalf("parse leaf cert: %v", err)
	}
	tlsCert := tls.Certificate{
		Certificate: [][]byte{srvDER},
		PrivateKey:  srvPriv,
	}
	return caPath, leafCert, &tls.Config{
		Certificates: []tls.Certificate{tlsCert},
		MinVersion:   tls.VersionTLS13,
	}
}

func expectedRFC5929Digest(cert *x509.Certificate) []byte {
	switch cert.SignatureAlgorithm {
	case x509.ECDSAWithSHA384, x509.SHA384WithRSA, x509.SHA384WithRSAPSS:
		h := sha512.Sum384(cert.Raw)
		return h[:]
	case x509.ECDSAWithSHA512, x509.SHA512WithRSA, x509.SHA512WithRSAPSS:
		h := sha512.Sum512(cert.Raw)
		return h[:]
	default:
		h := sha256.Sum256(cert.Raw)
		return h[:]
	}
}

type mockStmtDef struct {
	query     string
	paramOIDs []uint32
	colNames  []string
	colOIDs   []uint32
}

type mockPortalDef struct {
	stmt          mockStmtDef
	paramFormats  []uint16
	params        [][]byte
	paramNulls    []bool
	resultFormats []uint16
}

type pgWireFixtureServer struct {
	t        *testing.T
	ln       net.Listener
	tlsCfg   *tls.Config
	leafCert *x509.Certificate

	password          string
	advertisePlus     bool
	advertisePlain    bool
	tamperServerSig   bool
	ignoreCancelReq   bool
	forceAuthCode     int // 0=SASL, 3=Cleartext, 5=MD5

	parseCount        atomic.Int64
	bindCount         atomic.Int64
	closeStmtCount    atomic.Int64
	cancelTLSCount    atomic.Int64
	cancelTCPCount    atomic.Int64
	copyFailCount     atomic.Int64
	scramPlusUsed     atomic.Int64
	scramPlainUsed    atomic.Int64
	binaryParamCount  atomic.Int64
	binaryResultCount atomic.Int64

	mu            sync.Mutex
	activeCancels map[uint32]chan struct{}
	listeners     map[string]map[*pgWireSession]struct{}
	copiedData    [][]byte
	copyOutSource []byte
	copyOutBinary bool
	nextPID       uint32
}

type pgWireSession struct {
	srv          *pgWireFixtureServer
	conn         net.Conn
	writeMu      sync.Mutex
	extBuf       bytes.Buffer
	bufferingExt bool
	pid          uint32
	secret       uint32
	txStatus     byte
	stmts        map[string]mockStmtDef
	portals      map[string]mockPortalDef
}

func startPGWireFixtureServer(t *testing.T, tlsCfg *tls.Config, leaf *x509.Certificate, password string) *pgWireFixtureServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	s := &pgWireFixtureServer{
		t:              t,
		ln:             ln,
		tlsCfg:         tlsCfg,
		leafCert:       leaf,
		password:       password,
		advertisePlus:  tlsCfg != nil,
		advertisePlain: true,
		activeCancels:  make(map[uint32]chan struct{}),
		listeners:      make(map[string]map[*pgWireSession]struct{}),
		nextPID:        5000,
	}
	t.Cleanup(func() { _ = ln.Close() })
	go s.acceptLoop()
	return s
}

func (s *pgWireFixtureServer) hostPort() (string, string) {
	h, p, _ := net.SplitHostPort(s.ln.Addr().String())
	return h, p
}

func (s *pgWireFixtureServer) sendMsg(sess *pgWireSession, typ byte, body []byte) error {
	sess.writeMu.Lock()
	defer sess.writeMu.Unlock()
	if sess.bufferingExt && typ != 'A' {
		sess.extBuf.WriteByte(typ)
		_ = binary.Write(&sess.extBuf, binary.BigEndian, int32(4+len(body)))
		sess.extBuf.Write(body)
		if sess.extBuf.Len() >= 8192 {
			_, err := sess.conn.Write(sess.extBuf.Bytes())
			sess.extBuf.Reset()
			return err
		}
		return nil
	}
	return writePGMsg(sess.conn, typ, body)
}

func (s *pgWireFixtureServer) flushExt(sess *pgWireSession) error {
	sess.writeMu.Lock()
	defer sess.writeMu.Unlock()
	sess.bufferingExt = false
	if sess.extBuf.Len() == 0 {
		return nil
	}
	_, err := sess.conn.Write(sess.extBuf.Bytes())
	sess.extBuf.Reset()
	return err
}

func (s *pgWireFixtureServer) sendError(sess *pgWireSession, sev, code, msg string) error {
	var b bytes.Buffer
	b.WriteByte('S')
	b.WriteString(sev)
	b.WriteByte(0)
	b.WriteByte('C')
	b.WriteString(code)
	b.WriteByte(0)
	b.WriteByte('M')
	b.WriteString(msg)
	b.WriteByte(0)
	b.WriteByte(0)
	return s.sendMsg(sess, 'E', b.Bytes())
}

func (s *pgWireFixtureServer) acceptLoop() {
	for {
		nc, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.handleConn(nc)
	}
}

func (s *pgWireFixtureServer) triggerCancel(pid, secret uint32, overTLS bool) {
	if secret != pid^0x5a5a5a5a {
		return
	}
	if overTLS {
		s.cancelTLSCount.Add(1)
	} else {
		s.cancelTCPCount.Add(1)
	}
	if s.ignoreCancelReq {
		return
	}
	s.mu.Lock()
	ch := s.activeCancels[pid]
	s.mu.Unlock()
	if ch != nil {
		select {
		case <-ch:
		default:
			close(ch)
		}
	}
}

func (s *pgWireFixtureServer) handleConn(rawConn net.Conn) {
	defer func() { _ = rawConn.Close() }()

	code, rest, err := readPGStartup(rawConn)
	if err != nil {
		return
	}
	if code == 80877102 && len(rest) == 8 {
		pid := binary.BigEndian.Uint32(rest[0:4])
		secret := binary.BigEndian.Uint32(rest[4:8])
		s.triggerCancel(pid, secret, false)
		return
	}

	conn := rawConn
	isTLS := false
	if code == 80877103 {
		if s.tlsCfg == nil {
			_, _ = rawConn.Write([]byte{'N'})
			code, rest, err = readPGStartup(rawConn)
			if err != nil {
				return
			}
		} else {
			if _, err := rawConn.Write([]byte{'S'}); err != nil {
				return
			}
			tlsConn := tls.Server(rawConn, s.tlsCfg)
			if err := tlsConn.Handshake(); err != nil {
				return
			}
			defer func() { _ = tlsConn.Close() }()
			conn = tlsConn
			isTLS = true
			code, rest, err = readPGStartup(conn)
			if err != nil {
				return
			}
			if code == 80877102 && len(rest) == 8 {
				pid := binary.BigEndian.Uint32(rest[0:4])
				secret := binary.BigEndian.Uint32(rest[4:8])
				s.triggerCancel(pid, secret, true)
				return
			}
		}
	}

	if code != 196608 {
		return
	}

	s.mu.Lock()
	s.nextPID++
	pid := s.nextPID
	secret := pid ^ 0x5a5a5a5a
	cancelCh := make(chan struct{})
	s.activeCancels[pid] = cancelCh
	s.mu.Unlock()

	sess := &pgWireSession{
		srv:      s,
		conn:     conn,
		pid:      pid,
		secret:   secret,
		txStatus: 'I',
		stmts:    make(map[string]mockStmtDef),
		portals:  make(map[string]mockPortalDef),
	}
	defer s.cleanupSession(sess)

	if !s.authenticateSession(sess, isTLS) {
		return
	}

	// AuthenticationOk + BackendKeyData + ReadyForQuery
	_ = s.sendMsg(sess, 'R', []byte{0, 0, 0, 0})
	var bkd [8]byte
	binary.BigEndian.PutUint32(bkd[0:4], sess.pid)
	binary.BigEndian.PutUint32(bkd[4:8], sess.secret)
	_ = s.sendMsg(sess, 'K', bkd[:])
	_ = s.sendMsg(sess, 'Z', []byte{sess.txStatus})

	s.commandLoop(sess)
}

func (s *pgWireFixtureServer) cleanupSession(sess *pgWireSession) {
	s.mu.Lock()
	delete(s.activeCancels, sess.pid)
	for _, subs := range s.listeners {
		delete(subs, sess)
	}
	s.mu.Unlock()
}

func (s *pgWireFixtureServer) resetCancelChan(pid uint32) chan struct{} {
	s.mu.Lock()
	ch := make(chan struct{})
	s.activeCancels[pid] = ch
	s.mu.Unlock()
	return ch
}

func (s *pgWireFixtureServer) authenticateSession(sess *pgWireSession, isTLS bool) bool {
	if s.forceAuthCode == 3 {
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], 3)
		_ = s.sendMsg(sess, 'R', b[:])
		ft, body, err := readPGFrontendMsg(sess.conn)
		if err != nil || ft != 'p' {
			return false
		}
		got := strings.TrimSuffix(string(body), "\x00")
		if got != s.password {
			_ = s.sendError(sess, "FATAL", "28P01", "password authentication failed")
			return false
		}
		return true
	}

	var authSASL bytes.Buffer
	_ = binary.Write(&authSASL, binary.BigEndian, int32(10))
	if s.advertisePlus {
		authSASL.WriteString("SCRAM-SHA-256-PLUS\x00")
	}
	if s.advertisePlain {
		authSASL.WriteString("SCRAM-SHA-256\x00")
	}
	authSASL.WriteByte(0)
	if err := s.sendMsg(sess, 'R', authSASL.Bytes()); err != nil {
		return false
	}

	ft, initBody, err := readPGFrontendMsg(sess.conn)
	if err != nil || ft != 'p' {
		return false
	}
	nul := bytes.IndexByte(initBody, 0)
	if nul < 0 || nul+5 > len(initBody) {
		return false
	}
	mech := string(initBody[:nul])
	msgLen := int(binary.BigEndian.Uint32(initBody[nul+1 : nul+5]))
	if nul+5+msgLen > len(initBody) {
		return false
	}
	clientFirst := string(initBody[nul+5 : nul+5+msgLen])

	var expectedGS2 string
	var expectedCBind []byte
	switch mech {
	case "SCRAM-SHA-256-PLUS":
		if !isTLS || s.leafCert == nil {
			_ = s.sendError(sess, "FATAL", "28000", "SCRAM-SHA-256-PLUS without TLS")
			return false
		}
		s.scramPlusUsed.Add(1)
		expectedGS2 = "p=tls-server-end-point,,"
		expectedCBind = append([]byte(expectedGS2), expectedRFC5929Digest(s.leafCert)...)
	case "SCRAM-SHA-256":
		s.scramPlainUsed.Add(1)
		expectedGS2 = "n,,"
		expectedCBind = []byte(expectedGS2)
	default:
		_ = s.sendError(sess, "FATAL", "28000", "unsupported SASL mechanism")
		return false
	}

	if !strings.HasPrefix(clientFirst, expectedGS2) {
		_ = s.sendError(sess, "FATAL", "28000", "GS2 header mismatch")
		return false
	}
	clientFirstBare := strings.TrimPrefix(clientFirst, expectedGS2)
	var clientNonce string
	for _, part := range strings.Split(clientFirstBare, ",") {
		if strings.HasPrefix(part, "r=") {
			clientNonce = part[2:]
		}
	}
	if clientNonce == "" {
		return false
	}

	salt := []byte("rawgo-scram-salt")
	iter := 4096
	combinedNonce := clientNonce + "-srvNonce99"
	serverFirst := fmt.Sprintf("r=%s,s=%s,i=%d", combinedNonce, base64.StdEncoding.EncodeToString(salt), iter)

	var cont bytes.Buffer
	_ = binary.Write(&cont, binary.BigEndian, int32(11))
	cont.WriteString(serverFirst)
	if err := s.sendMsg(sess, 'R', cont.Bytes()); err != nil {
		return false
	}

	ft, finalBody, err := readPGFrontendMsg(sess.conn)
	if err != nil || ft != 'p' {
		return false
	}
	clientFinal := string(finalBody)
	pIdx := strings.LastIndex(clientFinal, ",p=")
	if pIdx < 0 {
		return false
	}
	clientFinalNoProof := clientFinal[:pIdx]
	gotProof, err := base64.StdEncoding.DecodeString(clientFinal[pIdx+3:])
	if err != nil {
		return false
	}

	wantFinalNoProof := "c=" + base64.StdEncoding.EncodeToString(expectedCBind) + ",r=" + combinedNonce
	if clientFinalNoProof != wantFinalNoProof {
		_ = s.sendError(sess, "FATAL", "28000", "channel binding mismatch")
		return false
	}

	salted := pbkdf2SHA256Stdlib([]byte(s.password), salt, iter)
	macCK := hmac.New(sha256.New, salted)
	macCK.Write([]byte("Client Key"))
	clientKey := macCK.Sum(nil)
	storedKey := sha256.Sum256(clientKey)

	authMsg := clientFirstBare + "," + serverFirst + "," + clientFinalNoProof
	macCS := hmac.New(sha256.New, storedKey[:])
	macCS.Write([]byte(authMsg))
	clientSig := macCS.Sum(nil)
	wantProof := make([]byte, len(clientKey))
	for i := range clientKey {
		wantProof[i] = clientKey[i] ^ clientSig[i]
	}
	if !hmac.Equal(gotProof, wantProof) {
		_ = s.sendError(sess, "FATAL", "28P01", "password authentication failed for user")
		return false
	}

	macSK := hmac.New(sha256.New, salted)
	macSK.Write([]byte("Server Key"))
	serverKey := macSK.Sum(nil)
	macSS := hmac.New(sha256.New, serverKey)
	macSS.Write([]byte(authMsg))
	serverSig := macSS.Sum(nil)
	if s.tamperServerSig {
		serverSig[0] ^= 0xff
	}

	var fin bytes.Buffer
	_ = binary.Write(&fin, binary.BigEndian, int32(12))
	fin.WriteString("v=" + base64.StdEncoding.EncodeToString(serverSig))
	_ = s.sendMsg(sess, 'R', fin.Bytes())
	return true
}

func inferMockStmt(query string) mockStmtDef {
	u := strings.ToUpper(strings.TrimSpace(query))
	if strings.Contains(u, "ECHO_ALL_OIDS") {
		oids := []uint32{
			postgres.OIDBool, postgres.OIDBytea,
			postgres.OIDInt2, postgres.OIDInt4, postgres.OIDInt8, postgres.OIDOID,
			postgres.OIDFloat4, postgres.OIDFloat8,
			postgres.OIDText, postgres.OIDVarchar, postgres.OIDBpchar,
			postgres.OIDDate, postgres.OIDTimestamp, postgres.OIDTimestampTZ,
			postgres.OIDNumeric, postgres.OIDUUID,
			postgres.OIDJSON, postgres.OIDJSONB,
			postgres.OIDBoolArray, postgres.OIDInt2Array, postgres.OIDInt4Array,
			postgres.OIDTextArray, postgres.OIDInt8Array, postgres.OIDFloat8Array,
		}
		names := []string{
			"c_bool", "c_bytea",
			"c_int2", "c_int4", "c_int8", "c_oid",
			"c_float4", "c_float8",
			"c_text", "c_varchar", "c_bpchar",
			"c_date", "c_ts", "c_tstz",
			"c_numeric", "c_uuid",
			"c_json", "c_jsonb",
			"c_arr_bool", "c_arr_int2", "c_arr_int4",
			"c_arr_text", "c_arr_int8", "c_arr_float8",
		}
		return mockStmtDef{query: query, paramOIDs: oids, colNames: names, colOIDs: oids}
	}
	if strings.Contains(u, "PG_NOTIFY") {
		return mockStmtDef{
			query:     query,
			paramOIDs: []uint32{postgres.OIDText, postgres.OIDText},
			colNames:  []string{"pg_notify"},
			colOIDs:   []uint32{postgres.OIDText},
		}
	}
	if strings.Contains(u, "PG_SLEEP") {
		return mockStmtDef{
			query:     query,
			paramOIDs: []uint32{postgres.OIDInt4},
			colNames:  []string{"pg_sleep"},
			colOIDs:   []uint32{postgres.OIDText},
		}
	}
	if strings.HasPrefix(u, "INSERT") || strings.HasPrefix(u, "UPDATE") {
		return mockStmtDef{
			query:     query,
			paramOIDs: countDollarParams(query, postgres.OIDText),
		}
	}
	// Default scalar echo or SELECT 1
	pCount := countDollarParams(query, postgres.OIDInt8)
	return mockStmtDef{
		query:     query,
		paramOIDs: pCount,
		colNames:  []string{"val"},
		colOIDs:   []uint32{postgres.OIDInt8},
	}
}

func countDollarParams(q string, defaultOID uint32) []uint32 {
	maxIdx := 0
	for i := 0; i < len(q); i++ {
		if q[i] == '$' && i+1 < len(q) && q[i+1] >= '1' && q[i+1] <= '9' {
			j := i + 1
			for j < len(q) && q[j] >= '0' && q[j] <= '9' {
				j++
			}
			if v, err := strconv.Atoi(q[i+1 : j]); err == nil && v > maxIdx {
				maxIdx = v
			}
		}
	}
	out := make([]uint32, maxIdx)
	for i := range out {
		out[i] = defaultOID
	}
	return out
}

func (s *pgWireFixtureServer) commandLoop(sess *pgWireSession) {
	skipExtendedUntilSync := false

	for {
		ft, body, err := readPGFrontendMsg(sess.conn)
		if err != nil {
			return
		}

		if skipExtendedUntilSync && ft != 'S' && ft != 'X' {
			continue
		}

		switch ft {
		case 'X':
			return

		case 'H': // Flush
			_ = s.flushExt(sess)
			continue

		case 'S': // Sync
			skipExtendedUntilSync = false
			sess.bufferingExt = true
			_ = s.sendMsg(sess, 'Z', []byte{sess.txStatus})
			_ = s.flushExt(sess)

		case 'C': // Close Statement or Portal
			sess.bufferingExt = true
			if len(body) >= 2 {
				kind := body[0]
				name := extractNullStr(body[1:])
				if kind == 'S' {
					s.closeStmtCount.Add(1)
					delete(sess.stmts, name)
				} else if kind == 'P' {
					delete(sess.portals, name)
				}
			}
			_ = s.sendMsg(sess, '3', nil) // CloseComplete

		case 'P': // Parse
			sess.bufferingExt = true
			if sess.txStatus == 'E' {
				// Real PostgreSQL rejects ALL Extended Query messages when txStatus == 'E' (25P02)!
				_ = s.sendError(sess, "ERROR", "25P02", "current transaction is aborted, commands ignored until end of transaction block")
				skipExtendedUntilSync = true
				continue
			}
			s.parseCount.Add(1)
			stmtName, rest := readNullStr(body)
			query, _ := readNullStr(rest)
			if code, msg := checkForcedSQLState(query); code != "" && strings.Contains(query, "FAIL_ON_PARSE") {
				if sess.txStatus == 'T' {
					sess.txStatus = 'E'
				}
				_ = s.sendError(sess, "ERROR", code, msg)
				skipExtendedUntilSync = true
				continue
			}
			sess.stmts[stmtName] = inferMockStmt(query)
			_ = s.sendMsg(sess, '1', nil) // ParseComplete

		case 'D': // Describe
			sess.bufferingExt = true
			if sess.txStatus == 'E' {
				_ = s.sendError(sess, "ERROR", "25P02", "current transaction is aborted")
				skipExtendedUntilSync = true
				continue
			}
			if len(body) < 2 {
				continue
			}
			kind := body[0]
			name := extractNullStr(body[1:])
			if kind == 'S' {
				st := sess.stmts[name]
				var pd bytes.Buffer
				_ = binary.Write(&pd, binary.BigEndian, uint16(len(st.paramOIDs)))
				for _, oid := range st.paramOIDs {
					_ = binary.Write(&pd, binary.BigEndian, oid)
				}
				_ = s.sendMsg(sess, 't', pd.Bytes())
				if len(st.colOIDs) == 0 {
					_ = s.sendMsg(sess, 'n', nil)
				} else {
					_ = s.sendMsg(sess, 'T', buildRowDescBytes(st.colNames, st.colOIDs, nil))
				}
			} else if kind == 'P' {
				pt := sess.portals[name]
				if len(pt.stmt.colOIDs) == 0 {
					_ = s.sendMsg(sess, 'n', nil)
				} else {
					_ = s.sendMsg(sess, 'T', buildRowDescBytes(pt.stmt.colNames, pt.stmt.colOIDs, pt.resultFormats))
				}
			}

		case 'B': // Bind
			sess.bufferingExt = true
			if sess.txStatus == 'E' {
				_ = s.sendError(sess, "ERROR", "25P02", "current transaction is aborted")
				skipExtendedUntilSync = true
				continue
			}
			s.bindCount.Add(1)
			portal, err := parseBindBody(body, sess.stmts)
			if err != nil {
				_ = s.sendError(sess, "ERROR", "08P01", err.Error())
				skipExtendedUntilSync = true
				continue
			}
			for _, f := range portal.paramFormats {
				if f == 1 {
					s.binaryParamCount.Add(1)
				}
			}
			for _, rf := range portal.resultFormats {
				if rf == 1 {
					s.binaryResultCount.Add(1)
				}
			}
			portalName, _ := readNullStr(body)
			sess.portals[portalName] = portal
			_ = s.sendMsg(sess, '2', nil) // BindComplete

		case 'E': // Execute
			sess.bufferingExt = true
			if sess.txStatus == 'E' {
				_ = s.sendError(sess, "ERROR", "25P02", "current transaction is aborted")
				skipExtendedUntilSync = true
				continue
			}
			portalName, _ := readNullStr(body)
			pt := sess.portals[portalName]
			if !s.executePortal(sess, pt) {
				skipExtendedUntilSync = true
			}

		case 'Q': // Simple Query
			query := extractNullStr(body)
			s.handleSimpleQuery(sess, query)
		}
	}
}

func (s *pgWireFixtureServer) executePortal(sess *pgWireSession, pt mockPortalDef) bool {
	q := pt.stmt.query
	u := strings.ToUpper(strings.TrimSpace(q))

	if code, msg := checkForcedSQLState(q); code != "" {
		sev := "ERROR"
		if strings.HasPrefix(code, "08") || strings.HasPrefix(code, "57P") {
			sev = "FATAL"
		} else if sess.txStatus == 'T' {
			sess.txStatus = 'E'
		}
		_ = s.sendError(sess, sev, code, msg)
		return false
	}

	if strings.Contains(u, "MID_QUERY_NOTIFY") {
		_ = s.sendNotification(sess, sess.pid, "inline_chan", "inline_payload")
	}

	if strings.Contains(u, "PG_SLEEP") {
		cancelCh := s.resetCancelChan(sess.pid)
		select {
		case <-cancelCh:
			if sess.txStatus == 'T' {
				sess.txStatus = 'E'
			}
			_ = s.sendError(sess, "ERROR", "57014", "canceling statement due to user request")
			return false
		case <-time.After(3 * time.Second):
		}
	}

	if strings.Contains(u, "PG_NOTIFY") && len(pt.params) >= 2 {
		ch := string(pt.params[0])
		pl := string(pt.params[1])
		s.broadcastNotification(sess.pid, ch, pl)
		_ = s.sendMsg(sess, 'D', buildDataRowBytes([][]byte{[]byte("")}, []bool{false}))
		_ = s.sendMsg(sess, 'C', []byte("SELECT 1\x00"))
		return true
	}

	if strings.Contains(u, "ECHO_ALL_OIDS") {
		// Verify parameters arrived in binary format (when requested) and echo back in requested resultFormats!
		rowCols := make([][]byte, len(pt.stmt.colOIDs))
		nulls := make([]bool, len(pt.stmt.colOIDs))
		for i, oid := range pt.stmt.colOIDs {
			if i >= len(pt.params) || pt.paramNulls[i] {
				nulls[i] = true
				continue
			}
			inFmt := uint16(0)
			if i < len(pt.paramFormats) {
				inFmt = pt.paramFormats[i]
			}
			outFmt := resolveColFormat(pt.resultFormats, i)
			converted, err := transcodeMockValue(pt.params[i], oid, inFmt, outFmt)
			if err != nil {
				_ = s.sendError(sess, "ERROR", "22P03", fmt.Sprintf("col %d (OID %d): %v", i, oid, err))
				return false
			}
			rowCols[i] = converted
		}
		_ = s.sendMsg(sess, 'D', buildDataRowBytes(rowCols, nulls))
		_ = s.sendMsg(sess, 'C', []byte("SELECT 1\x00"))
		return true
	}

	if len(pt.stmt.colOIDs) == 0 {
		_ = s.sendMsg(sess, 'C', []byte("INSERT 0 1\x00"))
		return true
	}

	// Default 1-column int8 result (`SELECT 1`, `SELECT 100`, etc.)
	outFmt := resolveColFormat(pt.resultFormats, 0)
	var cell []byte
	if outFmt == 1 {
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], 42)
		cell = b[:]
	} else {
		cell = []byte("42")
	}
	_ = s.sendMsg(sess, 'D', buildDataRowBytes([][]byte{cell}, []bool{false}))
	_ = s.sendMsg(sess, 'C', []byte("SELECT 1\x00"))
	return true
}

func (s *pgWireFixtureServer) handleSimpleQuery(sess *pgWireSession, query string) {
	u := strings.ToUpper(strings.TrimSpace(query))

	switch {
	case strings.HasPrefix(u, "BEGIN") || strings.HasPrefix(u, "START"):
		sess.txStatus = 'T'
		_ = s.sendMsg(sess, 'C', []byte("BEGIN\x00"))
		_ = s.sendMsg(sess, 'Z', []byte{sess.txStatus})
		return

	case strings.HasPrefix(u, "COMMIT"):
		sess.txStatus = 'I'
		_ = s.sendMsg(sess, 'C', []byte("COMMIT\x00"))
		_ = s.sendMsg(sess, 'Z', []byte{sess.txStatus})
		return

	case strings.HasPrefix(u, "ROLLBACK TO"):
		// Savepoint rollback recovers aborted transaction state 'E' -> 'T'!
		if sess.txStatus == 'E' || sess.txStatus == 'T' {
			sess.txStatus = 'T'
		}
		_ = s.sendMsg(sess, 'C', []byte("ROLLBACK\x00"))
		_ = s.sendMsg(sess, 'Z', []byte{sess.txStatus})
		return

	case strings.HasPrefix(u, "ROLLBACK"):
		sess.txStatus = 'I'
		_ = s.sendMsg(sess, 'C', []byte("ROLLBACK\x00"))
		_ = s.sendMsg(sess, 'Z', []byte{sess.txStatus})
		return

	case strings.HasPrefix(u, "SAVEPOINT"):
		_ = s.sendMsg(sess, 'C', []byte("SAVEPOINT\x00"))
		_ = s.sendMsg(sess, 'Z', []byte{sess.txStatus})
		return

	case strings.HasPrefix(u, "RELEASE"):
		_ = s.sendMsg(sess, 'C', []byte("RELEASE\x00"))
		_ = s.sendMsg(sess, 'Z', []byte{sess.txStatus})
		return

	case strings.HasPrefix(u, "LISTEN "):
		ch := unquoteTestIdent(strings.TrimSpace(query[len("LISTEN "):]))
		s.mu.Lock()
		if s.listeners[ch] == nil {
			s.listeners[ch] = make(map[*pgWireSession]struct{})
		}
		s.listeners[ch][sess] = struct{}{}
		s.mu.Unlock()
		_ = s.sendMsg(sess, 'C', []byte("LISTEN\x00"))
		_ = s.sendMsg(sess, 'Z', []byte{sess.txStatus})
		return

	case u == "UNLISTEN *":
		s.mu.Lock()
		for _, subs := range s.listeners {
			delete(subs, sess)
		}
		s.mu.Unlock()
		_ = s.sendMsg(sess, 'C', []byte("UNLISTEN\x00"))
		_ = s.sendMsg(sess, 'Z', []byte{sess.txStatus})
		return

	case strings.HasPrefix(u, "UNLISTEN "):
		ch := unquoteTestIdent(strings.TrimSpace(query[len("UNLISTEN "):]))
		s.mu.Lock()
		if subs := s.listeners[ch]; subs != nil {
			delete(subs, sess)
		}
		s.mu.Unlock()
		_ = s.sendMsg(sess, 'C', []byte("UNLISTEN\x00"))
		_ = s.sendMsg(sess, 'Z', []byte{sess.txStatus})
		return

	case strings.HasPrefix(u, "COPY ") && strings.Contains(u, "FROM STDIN"):
		s.handleCopyIn(sess, u)
		return

	case strings.HasPrefix(u, "COPY ") && strings.Contains(u, "TO STDOUT"):
		s.handleCopyOut(sess)
		return
	}

	if code, msg := checkForcedSQLState(query); code != "" {
		if sess.txStatus == 'T' {
			sess.txStatus = 'E'
		}
		_ = s.sendError(sess, "ERROR", code, msg)
		_ = s.sendMsg(sess, 'Z', []byte{sess.txStatus})
		return
	}

	_ = s.sendMsg(sess, 'T', buildRowDescBytes([]string{"val"}, []uint32{postgres.OIDInt8}, []uint16{0}))
	_ = s.sendMsg(sess, 'D', buildDataRowBytes([][]byte{[]byte("42")}, []bool{false}))
	_ = s.sendMsg(sess, 'C', []byte("SELECT 1\x00"))
	_ = s.sendMsg(sess, 'Z', []byte{sess.txStatus})
}

func (s *pgWireFixtureServer) handleCopyIn(sess *pgWireSession, upperSQL string) {
	isBin := strings.Contains(upperSQL, "BINARY")
	var gir bytes.Buffer
	if isBin {
		gir.WriteByte(1)
	} else {
		gir.WriteByte(0)
	}
	_ = binary.Write(&gir, binary.BigEndian, int16(1))
	if isBin {
		_ = binary.Write(&gir, binary.BigEndian, int16(1))
	} else {
		_ = binary.Write(&gir, binary.BigEndian, int16(0))
	}
	if err := s.sendMsg(sess, 'G', gir.Bytes()); err != nil {
		return
	}

	var buf bytes.Buffer
	for {
		ft, body, err := readPGFrontendMsg(sess.conn)
		if err != nil {
			return
		}
		switch ft {
		case 'd':
			buf.Write(body)
		case 'c': // CopyDone
			raw := append([]byte(nil), buf.Bytes()...)
			s.mu.Lock()
			s.copiedData = append(s.copiedData, raw)
			s.mu.Unlock()

			rowCount := 0
			if isBin {
				if rows, err := postgres.DecodeBinaryCopyRows(raw, nil); err == nil {
					rowCount = len(rows)
				}
			} else if len(raw) > 0 {
				rowCount = bytes.Count(bytes.TrimRight(raw, "\n"), []byte("\n")) + 1
			}
			_ = s.sendMsg(sess, 'C', []byte(fmt.Sprintf("COPY %d\x00", rowCount)))
			_ = s.sendMsg(sess, 'Z', []byte{sess.txStatus})
			return

		case 'f': // CopyFail
			s.copyFailCount.Add(1)
			if sess.txStatus == 'T' {
				sess.txStatus = 'E'
			}
			reason := extractNullStr(body)
			_ = s.sendError(sess, "ERROR", "57014", "COPY from stdin failed: "+reason)
			_ = s.sendMsg(sess, 'Z', []byte{sess.txStatus})
			return
		}
	}
}

func (s *pgWireFixtureServer) handleCopyOut(sess *pgWireSession) {
	s.mu.Lock()
	payload := append([]byte(nil), s.copyOutSource...)
	isBin := s.copyOutBinary
	s.mu.Unlock()

	var gor bytes.Buffer
	if isBin {
		gor.WriteByte(1)
	} else {
		gor.WriteByte(0)
	}
	_ = binary.Write(&gor, binary.BigEndian, int16(1))
	_ = binary.Write(&gor, binary.BigEndian, int16(0))
	_ = s.sendMsg(sess, 'H', gor.Bytes())

	// Stream in 1024-byte CopyData ('d') chunks
	const chunk = 1024
	for off := 0; off < len(payload); off += chunk {
		end := min(off+chunk, len(payload))
		_ = s.sendMsg(sess, 'd', payload[off:end])
	}
	_ = s.sendMsg(sess, 'c', nil)

	rowCount := 0
	if isBin {
		if rows, err := postgres.DecodeBinaryCopyRows(payload, nil); err == nil {
			rowCount = len(rows)
		}
	} else if len(payload) > 0 {
		rowCount = bytes.Count(bytes.TrimRight(payload, "\n"), []byte("\n")) + 1
	}
	_ = s.sendMsg(sess, 'C', []byte(fmt.Sprintf("COPY %d\x00", rowCount)))
	_ = s.sendMsg(sess, 'Z', []byte{sess.txStatus})
}

func (s *pgWireFixtureServer) broadcastNotification(senderPID uint32, channel, payload string) {
	s.mu.Lock()
	targets := make([]*pgWireSession, 0, len(s.listeners[channel]))
	for sub := range s.listeners[channel] {
		targets = append(targets, sub)
	}
	s.mu.Unlock()

	for _, sub := range targets {
		_ = s.sendNotification(sub, senderPID, channel, payload)
	}
}

func (s *pgWireFixtureServer) sendNotification(sess *pgWireSession, pid uint32, channel, payload string) error {
	var b bytes.Buffer
	_ = binary.Write(&b, binary.BigEndian, int32(pid))
	b.WriteString(channel)
	b.WriteByte(0)
	b.WriteString(payload)
	b.WriteByte(0)
	return s.sendMsg(sess, 'A', b.Bytes())
}

func checkForcedSQLState(query string) (string, string) {
	idx := strings.Index(query, "FORCE_SQLSTATE_")
	if idx < 0 {
		return "", ""
	}
	rest := query[idx+len("FORCE_SQLSTATE_"):]
	if len(rest) < 5 {
		return "", ""
	}
	code := rest[:5]
	return code, "simulated SQLSTATE " + code
}

func unquoteTestIdent(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		return strings.ReplaceAll(s[1:len(s)-1], `""`, `"`)
	}
	return s
}

func readNullStr(b []byte) (string, []byte) {
	idx := bytes.IndexByte(b, 0)
	if idx < 0 {
		return string(b), nil
	}
	return string(b[:idx]), b[idx+1:]
}

func extractNullStr(b []byte) string {
	s, _ := readNullStr(b)
	return s
}

func buildRowDescBytes(names []string, oids []uint32, formats []uint16) []byte {
	var rd bytes.Buffer
	_ = binary.Write(&rd, binary.BigEndian, uint16(len(oids)))
	for i, oid := range oids {
		rd.WriteString(names[i])
		rd.WriteByte(0)
		_ = binary.Write(&rd, binary.BigEndian, uint32(0)) // tableOID
		_ = binary.Write(&rd, binary.BigEndian, int16(0))  // attrNum
		_ = binary.Write(&rd, binary.BigEndian, oid)       // typeOID
		_ = binary.Write(&rd, binary.BigEndian, int16(-1)) // size
		_ = binary.Write(&rd, binary.BigEndian, int32(-1)) // mod
		_ = binary.Write(&rd, binary.BigEndian, resolveColFormat(formats, i))
	}
	return rd.Bytes()
}

func resolveColFormat(formats []uint16, colIdx int) uint16 {
	if len(formats) == 0 {
		return 0
	}
	if len(formats) == 1 {
		return formats[0]
	}
	if colIdx < len(formats) {
		return formats[colIdx]
	}
	return 0
}

func buildDataRowBytes(cols [][]byte, nulls []bool) []byte {
	var dr bytes.Buffer
	_ = binary.Write(&dr, binary.BigEndian, uint16(len(cols)))
	for i, c := range cols {
		if nulls[i] {
			_ = binary.Write(&dr, binary.BigEndian, int32(-1))
			continue
		}
		_ = binary.Write(&dr, binary.BigEndian, int32(len(c)))
		dr.Write(c)
	}
	return dr.Bytes()
}

func parseBindBody(body []byte, stmts map[string]mockStmtDef) (mockPortalDef, error) {
	_, rest := readNullStr(body)
	stmtName, rest := readNullStr(rest)
	if len(rest) < 2 {
		return mockPortalDef{}, errors.New("short bind paramFormats")
	}
	nFmt := int(binary.BigEndian.Uint16(rest[0:2]))
	rest = rest[2:]
	if len(rest) < nFmt*2+2 {
		return mockPortalDef{}, errors.New("short bind paramFormats array")
	}
	pFormats := make([]uint16, nFmt)
	for i := 0; i < nFmt; i++ {
		pFormats[i] = binary.BigEndian.Uint16(rest[i*2 : (i+1)*2])
	}
	rest = rest[nFmt*2:]

	nParams := int(binary.BigEndian.Uint16(rest[0:2]))
	rest = rest[2:]
	params := make([][]byte, nParams)
	nulls := make([]bool, nParams)
	expFormats := make([]uint16, nParams)

	for i := 0; i < nParams; i++ {
		if len(pFormats) == 1 {
			expFormats[i] = pFormats[0]
		} else if i < len(pFormats) {
			expFormats[i] = pFormats[i]
		}
		if len(rest) < 4 {
			return mockPortalDef{}, errors.New("short param length")
		}
		pLen := int(int32(binary.BigEndian.Uint32(rest[0:4])))
		rest = rest[4:]
		if pLen < 0 {
			nulls[i] = true
			continue
		}
		if len(rest) < pLen {
			return mockPortalDef{}, errors.New("short param bytes")
		}
		cp := make([]byte, pLen)
		copy(cp, rest[:pLen])
		params[i] = cp
		rest = rest[pLen:]
	}

	if len(rest) < 2 {
		return mockPortalDef{}, errors.New("short resultFormats")
	}
	nResFmt := int(binary.BigEndian.Uint16(rest[0:2]))
	rest = rest[2:]
	if len(rest) < nResFmt*2 {
		return mockPortalDef{}, errors.New("short resultFormats array")
	}
	resFormats := make([]uint16, nResFmt)
	for i := 0; i < nResFmt; i++ {
		resFormats[i] = binary.BigEndian.Uint16(rest[i*2 : (i+1)*2])
	}

	return mockPortalDef{
		stmt:          stmts[stmtName],
		paramFormats:  expFormats,
		params:        params,
		paramNulls:    nulls,
		resultFormats: resFormats,
	}, nil
}

// transcodeMockValue validates wire encoding and transcodes between binary (1) and text (0) if needed.
func transcodeMockValue(raw []byte, oid uint32, inFmt, outFmt uint16) ([]byte, error) {
	if inFmt == 1 && outFmt == 1 {
		// Validate binary invariants on the server side!
		switch oid {
		case postgres.OIDJSONB:
			if len(raw) == 0 || raw[0] != 0x01 {
				return nil, errors.New("JSONB binary missing 0x01 version header")
			}
		case postgres.OIDUUID:
			if len(raw) != 16 {
				return nil, fmt.Errorf("UUID binary len=%d want 16", len(raw))
			}
		case postgres.OIDNumeric:
			if _, err := postgres.DecodeNumericBinary(raw); err != nil {
				return nil, err
			}
		case postgres.OIDBoolArray, postgres.OIDInt2Array, postgres.OIDInt4Array,
			postgres.OIDTextArray, postgres.OIDInt8Array, postgres.OIDFloat8Array:
			if _, _, err := postgres.DecodeBinaryArray(raw); err != nil {
				return nil, err
			}
		}
		return raw, nil
	}
	if inFmt == 0 && outFmt == 0 {
		if oid == postgres.OIDBytea && !bytes.HasPrefix(raw, []byte(`\x`)) {
			return append([]byte(`\x`), fmt.Sprintf("%x", raw)...), nil
		}
		return raw, nil
	}
	// If inFmt=1 (e.g. BYTEA sent binary) and outFmt=0 (text mode):
	if inFmt == 1 && outFmt == 0 && oid == postgres.OIDBytea {
		return []byte(fmt.Sprintf(`\x%x`, raw)), nil
	}
	return raw, nil
}

// ============================================================================
// 1. SCRAM-SHA-256 & SCRAM-SHA-256-PLUS TLS 1.3 Channel Binding + Hygiene Tests
// ============================================================================

func TestSCRAMSHA256PlusChannelBindingAndCredentialHygiene(t *testing.T) {
	t.Parallel()

	const secretPw = "Sup3r$ecret#PGv3!Passw0rd"

	// Verify RFC 5929 §4.1 leaf certificate hash selection across RSA-SHA256, ECDSA-SHA384, ECDSA-SHA512, and Ed25519!
	for _, alg := range []string{"rsa256", "ecdsa384", "ecdsa512", "ed25519"} {
		t.Run("TLS13_SCRAM_PLUS_"+alg, func(t *testing.T) {
			t.Parallel()
			caPath, leaf, srvTLS := generateCustomPKI(t, wirePKIOptions{keyKind: alg})
			srv := startPGWireFixtureServer(t, srvTLS, leaf, secretPw)
			host, port := srv.hostPort()

			dsn := fmt.Sprintf("postgres://%s@%s:%s/ledger?sslmode=verify-full&sslrootcert=%s&sslservername=localhost&channel_binding=require",
				url.UserPassword("app", secretPw).String(), host, port, caPath)

			cfg, err := postgres.ParseDSN(dsn)
			if err != nil {
				t.Fatalf("ParseDSN: %v", err)
			}
			if strings.Contains(cfg.RedactedDSN(), secretPw) || strings.Contains(cfg.Redacted(), secretPw) {
				t.Fatalf("RedactedDSN leaked password: %s", cfg.RedactedDSN())
			}

			db, err := rawsql.OpenAndVerify(context.Background(), rawsql.Config{
				Dialect:    rawsql.Postgres,
				DriverName: "rawgo-pg",
				DSN:        dsn,
			})
			if err != nil {
				t.Fatalf("OpenAndVerify SCRAM-SHA-256-PLUS (%s) failed: %v", alg, err)
			}
			defer db.Close()

			if srv.scramPlusUsed.Load() == 0 || srv.scramPlainUsed.Load() != 0 {
				t.Fatalf("expected SCRAM-SHA-256-PLUS exclusively, got plus=%d plain=%d",
					srv.scramPlusUsed.Load(), srv.scramPlainUsed.Load())
			}
		})
	}

	t.Run("RejectWrongPasswordAndScrubSecrets", func(t *testing.T) {
		t.Parallel()
		caPath, leaf, srvTLS := generateCustomPKI(t, wirePKIOptions{keyKind: "rsa256"})
		srv := startPGWireFixtureServer(t, srvTLS, leaf, secretPw)
		host, port := srv.hostPort()

		wrongPw := "WrongPasswordSecretValue999"
		dsn := fmt.Sprintf("postgres://app:%s@%s:%s/ledger?sslmode=verify-full&sslrootcert=%s&sslservername=localhost",
			wrongPw, host, port, caPath)
		_, err := rawsql.OpenAndVerify(context.Background(), rawsql.Config{
			Dialect:    rawsql.Postgres,
			DriverName: "rawgo-pg",
			DSN:        dsn,
		})
		if err == nil {
			t.Fatal("expected authentication failure for wrong password")
		}
		if rawsql.ClassifyKind(err) != rawsql.KindAuth {
			t.Fatalf("expected KindAuth, got %s (%v)", rawsql.ClassifyKind(err), err)
		}
		if strings.Contains(err.Error(), wrongPw) || strings.Contains(err.Error(), secretPw) {
			t.Fatalf("error leaked password material: %v", err)
		}
	})

	t.Run("RejectTamperedServerSignature", func(t *testing.T) {
		t.Parallel()
		caPath, leaf, srvTLS := generateCustomPKI(t, wirePKIOptions{keyKind: "rsa256"})
		srv := startPGWireFixtureServer(t, srvTLS, leaf, secretPw)
		srv.tamperServerSig = true
		host, port := srv.hostPort()

		dsn := fmt.Sprintf("postgres://%s@%s:%s/ledger?sslmode=verify-full&sslrootcert=%s&sslservername=localhost",
			url.UserPassword("app", secretPw).String(), host, port, caPath)
		_, err := rawsql.OpenAndVerify(context.Background(), rawsql.Config{
			Dialect:    rawsql.Postgres,
			DriverName: "rawgo-pg",
			DSN:        dsn,
		})
		if err == nil || rawsql.ClassifyKind(err) != rawsql.KindAuth {
			t.Fatalf("expected KindAuth on tampered SCRAM ServerSignature, got %v", err)
		}
	})

	t.Run("RejectChannelBindingDowngradeWhenRequired", func(t *testing.T) {
		t.Parallel()
		caPath, leaf, srvTLS := generateCustomPKI(t, wirePKIOptions{keyKind: "rsa256"})
		srv := startPGWireFixtureServer(t, srvTLS, leaf, secretPw)
		srv.advertisePlus = false // Server omits SCRAM-SHA-256-PLUS!
		host, port := srv.hostPort()

		dsn := fmt.Sprintf("postgres://%s@%s:%s/ledger?sslmode=verify-full&sslrootcert=%s&sslservername=localhost&channel_binding=require",
			url.UserPassword("app", secretPw).String(), host, port, caPath)
		_, err := rawsql.OpenAndVerify(context.Background(), rawsql.Config{
			Dialect:    rawsql.Postgres,
			DriverName: "rawgo-pg",
			DSN:        dsn,
		})
		if err == nil || rawsql.ClassifyKind(err) != rawsql.KindAuth {
			t.Fatalf("expected KindAuth when channel_binding=require and server omits PLUS, got %v", err)
		}

		// Also reject channel_binding=require + sslmode=disable at config validation!
		if _, err := postgres.ParseDSN("postgres://app:pw@127.0.0.1:5432/db?sslmode=disable&channel_binding=require"); err == nil {
			t.Fatal("expected ParseDSN to reject channel_binding=require with sslmode=disable")
		}
	})

	t.Run("ParseDSNErrorNeverEchoesSecret", func(t *testing.T) {
		t.Parallel()
		_, err := postgres.ParseDSN("host=127.0.0.1 password=" + secretPw + " broken_token_without_equals_" + secretPw)
		if err == nil {
			t.Fatal("expected ParseDSN syntax error")
		}
		if strings.Contains(err.Error(), secretPw) {
			t.Fatalf("ParseDSN error echoed secret token: %v", err)
		}
	})
}

// ============================================================================
// 2. Extended Query Binary Wire Codec (All Core OIDs + Arrays) & LRU Cache Tests
// ============================================================================

type allOIDRow struct {
	CBool      bool                     `db:"c_bool"`
	CBytea     []byte                   `db:"c_bytea"`
	CInt2      int16                    `db:"c_int2"`
	CInt4      int32                    `db:"c_int4"`
	CInt8      int64                    `db:"c_int8"`
	COID       uint32                   `db:"c_oid"`
	CFloat4    float32                  `db:"c_float4"`
	CFloat8    float64                  `db:"c_float8"`
	CText      string                   `db:"c_text"`
	CVarchar   string                   `db:"c_varchar"`
	CBpchar    string                   `db:"c_bpchar"`
	CDate      time.Time                `db:"c_date"`
	CTS        time.Time                `db:"c_ts"`
	CTSTZ      time.Time                `db:"c_tstz"`
	CNumeric   rawsql.Decimal           `db:"c_numeric"`
	CUUID      postgres.UUID            `db:"c_uuid"`
	CJSON      string                   `db:"c_json"`
	CJSONB     rawsql.JSONColumn[map[string]any] `db:"c_jsonb"`
	CArrBool   []*bool                  `db:"c_arr_bool"`
	CArrInt2   []int16                  `db:"c_arr_int2"`
	CArrInt4   []*int32                 `db:"c_arr_int4"`
	CArrText   []*string                `db:"c_arr_text"`
	CArrInt8   []int64                  `db:"c_arr_int8"`
	CArrFloat8 []float64                `db:"c_arr_float8"`
}

func TestExtendedQueryBinaryAllOIDsAndLRUStatementCache(t *testing.T) {
	t.Parallel()

	srv := startPGWireFixtureServer(t, nil, nil, "pw")
	host, port := srv.hostPort()

	connector, err := postgres.NewConnector(postgres.Config{
		Host:                 host,
		Port:                 port,
		User:                 "app",
		Password:             "pw",
		Database:             "ledger",
		SSLMode:              postgres.SSLModeDisable,
		PreferBinaryProtocol: true,
		MaxCachedStatements:  3,
	})
	if err != nil {
		t.Fatalf("NewConnector: %v", err)
	}

	// Test both direct *sql.DB (exercising pgConn's per-connection LRU statement cache)
	// AND *rawsql.DB struct mapping!
	sqlDB := sql.OpenDB(connector)
	sqlDB.SetMaxOpenConns(1)
	defer sqlDB.Close()

	db, err := rawsql.FromSQL(sqlDB, rawsql.Postgres)
	if err != nil {
		t.Fatalf("FromSQL: %v", err)
	}
	defer db.Close()

	wantUUID, err := postgres.ParseUUID("f47ac10b-58cc-4372-a567-0e02b2c3d479")
	if err != nil {
		t.Fatalf("ParseUUID: %v", err)
	}
	wantDec := rawsql.MustParseDecimal("-99999999999999999999.000012345678901234")
	wantDate := time.Date(1995, 12, 31, 0, 0, 0, 0, time.UTC) // Pre-2000 negative PG epoch days!
	wantTS := time.Date(1999, 6, 15, 23, 59, 58, 123456000, time.UTC)
	wantTSTZ := time.Date(2026, 11, 12, 16, 30, 45, 987654000, time.UTC)

	bTrue, bFalse := true, false
	i32A, i32B := int32(-42), int32(9001)
	sHello, sQuote, sNullWord := "hello", `quote"and\slash,brace{x}`, "NULL"

	query := "SELECT ECHO_ALL_OIDS($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24)"
	got, err := rawsql.SelectOne[allOIDRow](
		context.Background(),
		db,
		query,
		true,
		[]byte{0x00, 0xff, 0x10, 0x20},
		int16(-32000),
		int32(2147483000),
		int64(-9000000000000000000),
		uint32(3802),
		float32(3.25),
		float64(-123456.7890125),
		"rawgo-text-utf8",
		"varchar-val",
		"bpchar  ",
		wantDate,
		wantTS,
		wantTSTZ,
		wantDec,
		wantUUID,
		`{"kind":"json"}`,
		rawsql.NewJSONColumn(map[string]any{"engine": "postgres", "binary": true}),
		[]*bool{&bTrue, nil, &bFalse},
		[]int16{-7, 0, 32767},
		[]*int32{&i32A, nil, &i32B},
		[]*string{&sHello, nil, &sQuote, &sNullWord},
		[]int64{-10000000000, 0, 42},
		[]float64{-0.5, 0.0, 128.75},
	)
	if err != nil {
		t.Fatalf("SelectOne[allOIDRow] binary round-trip failed: %v", err)
	}

	if srv.binaryParamCount.Load() < 24 || srv.binaryResultCount.Load() == 0 {
		t.Fatalf("expected binary formatCode=1 for params & results, got binaryParams=%d binaryResults=%d",
			srv.binaryParamCount.Load(), srv.binaryResultCount.Load())
	}

	if !got.CBool || !bytes.Equal(got.CBytea, []byte{0x00, 0xff, 0x10, 0x20}) {
		t.Fatalf("BOOL/BYTEA mismatch: bool=%v bytea=%x", got.CBool, got.CBytea)
	}
	if got.CInt2 != -32000 || got.CInt4 != 2147483000 || got.CInt8 != -9000000000000000000 || got.COID != 3802 {
		t.Fatalf("INT/OID mismatch: %+v", got)
	}
	if got.CFloat4 != 3.25 || got.CFloat8 != -123456.7890125 {
		t.Fatalf("FLOAT mismatch: f4=%v f8=%v", got.CFloat4, got.CFloat8)
	}
	if got.CText != "rawgo-text-utf8" || got.CVarchar != "varchar-val" || got.CBpchar != "bpchar  " {
		t.Fatalf("TEXT mismatch: %q %q %q", got.CText, got.CVarchar, got.CBpchar)
	}
	if !got.CDate.Equal(wantDate) || !got.CTS.Equal(wantTS) || !got.CTSTZ.Equal(wantTSTZ) {
		t.Fatalf("Temporal mismatch: date=%v ts=%v tstz=%v", got.CDate, got.CTS, got.CTSTZ)
	}
	if got.CNumeric.String() != wantDec.String() {
		t.Fatalf("NUMERIC base-10000 precision lost: got %s want %s", got.CNumeric.String(), wantDec.String())
	}
	if got.CUUID != wantUUID || got.CUUID.String() != "f47ac10b-58cc-4372-a567-0e02b2c3d479" {
		t.Fatalf("UUID mismatch: got %s", got.CUUID.String())
	}
	if got.CJSON != `{"kind":"json"}` || got.CJSONB.V["engine"] != "postgres" || got.CJSONB.V["binary"] != true {
		t.Fatalf("JSON/JSONB mismatch: json=%s jsonb=%+v", got.CJSON, got.CJSONB)
	}
	if len(got.CArrBool) != 3 || *got.CArrBool[0] != true || got.CArrBool[1] != nil || *got.CArrBool[2] != false {
		t.Fatalf("_BOOL array NULL/value mismatch: %+v", got.CArrBool)
	}
	if !reflect.DeepEqual(got.CArrInt2, []int16{-7, 0, 32767}) {
		t.Fatalf("_INT2 array mismatch: %+v", got.CArrInt2)
	}
	if len(got.CArrInt4) != 3 || *got.CArrInt4[0] != -42 || got.CArrInt4[1] != nil || *got.CArrInt4[2] != 9001 {
		t.Fatalf("_INT4 array mismatch: %+v", got.CArrInt4)
	}
	if len(got.CArrText) != 4 || *got.CArrText[0] != sHello || got.CArrText[1] != nil || *got.CArrText[2] != sQuote || *got.CArrText[3] != "NULL" {
		t.Fatalf("_TEXT array quoting/NULL mismatch: %+v", got.CArrText)
	}
	if !reflect.DeepEqual(got.CArrInt8, []int64{-10000000000, 0, 42}) {
		t.Fatalf("_INT8 array mismatch: %+v", got.CArrInt8)
	}
	if !reflect.DeepEqual(got.CArrFloat8, []float64{-0.5, 0.0, 128.75}) {
		t.Fatalf("_FLOAT8 array mismatch: %+v", got.CArrFloat8)
	}

	// Verify per-connection bounded LRU statement cache (MaxCachedStatements = 3) on *sql.Conn:
	conn, err := sqlDB.Conn(context.Background())
	if err != nil {
		t.Fatalf("sqlDB.Conn: %v", err)
	}
	defer conn.Close()

	beforeParse := srv.parseCount.Load()
	beforeClose := srv.closeStmtCount.Load()

	// Note: ECHO_ALL_OIDS was already cached (1/3) on this single pooled connection.
	// Run 3 distinct queries twice: first pass = 3 Parses (evicting ECHO_ALL_OIDS via 1 'C' Close),
	// second pass = 0 Parses (100% cache hits!).
	for pass := 0; pass < 2; pass++ {
		for i := 1; i <= 3; i++ {
			var v int64
			if err := conn.QueryRowContext(context.Background(), fmt.Sprintf("SELECT %d, $1", i), int64(i)).Scan(&v); err != nil {
				t.Fatalf("cached query %d pass %d: %v", i, pass, err)
			}
		}
	}
	if gotParses := srv.parseCount.Load() - beforeParse; gotParses != 3 {
		t.Fatalf("expected 3 Parse messages across 6 executions (3 cache hits), got %d", gotParses)
	}
	if gotInitialCloses := srv.closeStmtCount.Load() - beforeClose; gotInitialCloses != 1 {
		t.Fatalf("expected 1 'C' Close eviction of ECHO_ALL_OIDS, got %d", gotInitialCloses)
	}
	cachedN, err := postgres.CachedStatementCount(conn)
	if err != nil || cachedN != 3 {
		t.Fatalf("expected CachedStatementCount=3, got %d (err=%v)", cachedN, err)
	}

	// Now execute a 4th and 5th distinct query -> must evict 2 oldest statements via 'C' Close!
	beforeEvict := srv.closeStmtCount.Load()
	for i := 4; i <= 5; i++ {
		var v int64
		if err := conn.QueryRowContext(context.Background(), fmt.Sprintf("SELECT %d, $1", i), int64(i)).Scan(&v); err != nil {
			t.Fatalf("evicting query %d: %v", i, err)
		}
	}
	if gotCloses := srv.closeStmtCount.Load() - beforeEvict; gotCloses != 2 {
		t.Fatalf("expected 2 'C' Close evictions from LRU statement cache, got %d", gotCloses)
	}
	cachedN, _ = postgres.CachedStatementCount(conn)
	if cachedN != 3 {
		t.Fatalf("expected bounded cache len=3 after evictions, got %d", cachedN)
	}
}

func TestBinaryNumericExactEdgeCases(t *testing.T) {
	t.Parallel()

	cases := []string{
		"0",
		"0.0000",
		"-0.00",
		"1",
		"-1",
		"10000",
		"100000000",
		"0.0001",
		"0.00000000123456789",
		"-0.000099990001",
		"123456789012345678901234567890.00001234500",
		"-98765432109876543210.123456789012345678",
	}
	for _, tc := range cases {
		bin, err := postgres.EncodeNumericBinary(tc)
		if err != nil {
			t.Fatalf("EncodeNumericBinary(%q): %v", tc, err)
		}
		got, err := postgres.DecodeNumericBinary(bin)
		if err != nil {
			t.Fatalf("DecodeNumericBinary(%q): %v", tc, err)
		}
		wantNorm := tc
		if tc == "-0.00" {
			wantNorm = "0.00"
		}
		if got != wantNorm {
			t.Fatalf("NUMERIC round-trip(%q): got %q want %q", tc, got, wantNorm)
		}
	}

	// Reject NaN binary NUMERIC (sign = 0xC000) without silently converting to 0 or float64!
	nanNumeric := []byte{0, 0, 0, 0, 0xc0, 0x00, 0, 0}
	if _, err := postgres.DecodeNumericBinary(nanNumeric); err == nil {
		t.Fatal("expected DecodeNumericBinary to reject PostgreSQL NUMERIC NaN (0xC000)")
	}
}

// ============================================================================
// 3. Out-of-Band CancelRequest (80877102) + Reuse & Savepoint Recovery Tests
// ============================================================================

func TestCancelRequestTLSConnectionReuseAndSavepointRecovery(t *testing.T) {
	t.Parallel()

	caPath, leaf, srvTLS := generateCustomPKI(t, wirePKIOptions{keyKind: "rsa256"})
	srv := startPGWireFixtureServer(t, srvTLS, leaf, "pw")
	host, port := srv.hostPort()

	connector, err := postgres.NewConnector(postgres.Config{
		Host:       host,
		Port:       port,
		User:       "app",
		Password:   "pw",
		Database:   "ledger",
		SSLMode:    postgres.SSLModeVerifyFull,
		CAFile:     caPath,
		ServerName: "localhost",
	})
	if err != nil {
		t.Fatalf("NewConnector: %v", err)
	}

	db, err := rawsql.OpenAndVerify(context.Background(), rawsql.Config{
		Dialect:      rawsql.Postgres,
		Connector:    connector,
		MaxOpenConns: 1, // Single connection proves zero desync & immediate reuse!
		MaxIdleConns: 1,
	})
	if err != nil {
		t.Fatalf("OpenAndVerify: %v", err)
	}
	defer db.Close()

	// 1. Trigger context timeout during PG_SLEEP -> TLS CancelRequest (80877102) -> clean ReadyForQuery drain!
	cCtx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	_, err = db.Query(cCtx, "SELECT pg_sleep(?)", 10)
	if err == nil || !errors.Is(err, context.DeadlineExceeded) || rawsql.ClassifyKind(err) != rawsql.KindCanceled {
		t.Fatalf("expected DeadlineExceeded + KindCanceled (57014), got kind=%s err=%v", rawsql.ClassifyKind(err), err)
	}
	if srv.cancelTLSCount.Load() == 0 {
		t.Fatal("expected encrypted TLS CancelRequest (80877102) to be received")
	}

	// Immediately run another query on the SAME single pooled connection (verifying zero reconnect / zero desync)!
	v, err := rawsql.SelectScalar[int64](context.Background(), db, "SELECT ?", int64(42))
	if err != nil || v != 42 {
		t.Fatalf("subsequent query after CancelRequest failed: v=%d err=%v", v, err)
	}
	if srv.scramPlusUsed.Load() != 1 {
		t.Fatalf("expected pooled connection to remain healthy without re-authenticating; handshakes=%d", srv.scramPlusUsed.Load())
	}

	// 2. Verify PostgreSQL Savepoint recovery from aborted transaction state ('E' / 25P02)!
	spCtx := context.Background()
	err = rawsql.WithTx(spCtx, db, rawsql.TxOptions{}, func(tx *rawsql.Tx) error {
		if _, err := tx.Exec(spCtx, "INSERT INTO accounts VALUES (?)", "outer_ok"); err != nil {
			return err
		}
		spErr := tx.WithSavepoint(spCtx, "sp_dup", func(spTx *rawsql.Tx) error {
			// Force 23505 unique violation -> server sets txStatus = 'E' (rejecting Extended Query Parse!)
			_, innerErr := spTx.Exec(spCtx, "INSERT INTO accounts VALUES (?) /* FORCE_SQLSTATE_23505 */", "dup_row")
			return innerErr
		})
		if spErr == nil || rawsql.ClassifyKind(spErr) != rawsql.KindConstraint {
			return fmt.Errorf("expected KindConstraint inside savepoint, got %v", spErr)
		}
		// After ROLLBACK TO SAVEPOINT via Simple Query 'Q', txStatus is restored to 'T' and Extended Query works again!
		_, afterErr := tx.Exec(spCtx, "INSERT INTO accounts VALUES (?)", "after_sp_recovered")
		return afterErr
	})
	if err != nil {
		t.Fatalf("WithSavepoint recovery from PG 'E' state failed: %v", err)
	}
}

// ============================================================================
// 4. Asynchronous LISTEN / NOTIFY Pub/Sub & Zero Goroutine Leak Tests
// ============================================================================

func TestListenNotifyPubSubAndGoroutineHygiene(t *testing.T) {
	caPath, leaf, srvTLS := generateCustomPKI(t, wirePKIOptions{keyKind: "rsa256"})
	srv := startPGWireFixtureServer(t, srvTLS, leaf, "pw")
	host, port := srv.hostPort()

	dsn := fmt.Sprintf("postgres://app:pw@%s:%s/ledger?sslmode=verify-full&sslrootcert=%s&sslservername=localhost",
		host, port, caPath)

	baselineGoroutines := runtime.NumGoroutine()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	listener, err := postgres.DialListener(ctx, dsn)
	if err != nil {
		t.Fatalf("DialListener: %v", err)
	}

	if err := listener.Listen(ctx, "ledger_events", `weird"channel`); err != nil {
		t.Fatalf("Listen: %v", err)
	}
	if err := listener.Ping(ctx); err != nil {
		t.Fatalf("Listener.Ping: %v", err)
	}

	// Publish from an ordinary *rawsql.DB pool concurrently while Listener is idle!
	pubDB, err := rawsql.OpenAndVerify(ctx, rawsql.Config{
		Dialect:      rawsql.Postgres,
		DriverName:   "rawgo-pg",
		DSN:          dsn,
		MaxOpenConns: 2,
		MaxIdleConns: 2,
	})
	if err != nil {
		t.Fatalf("OpenAndVerify publisher: %v", err)
	}
	defer pubDB.Close()

	const totalEvents = 12
	var pubWG sync.WaitGroup
	pubWG.Add(1)
	go func() {
		defer pubWG.Done()
		for i := 0; i < totalEvents; i++ {
			_, _ = pubDB.Exec(ctx, "SELECT pg_notify(?, ?)", "ledger_events", fmt.Sprintf(`{"seq":%d}`, i))
		}
	}()

	// Receive first notification via WaitForNotification, remaining via Notifications() channel
	first, err := listener.WaitForNotification(ctx)
	if err != nil {
		t.Fatalf("WaitForNotification: %v", err)
	}
	if first.Channel != "ledger_events" || first.Payload != `{"seq":0}` {
		t.Fatalf("unexpected first notification: %+v", first)
	}

	for i := 1; i < totalEvents; i++ {
		select {
		case <-ctx.Done():
			t.Fatalf("timed out waiting for notification %d", i)
		case n, ok := <-listener.Notifications():
			if !ok {
				t.Fatal("Notifications channel closed unexpectedly")
			}
			want := fmt.Sprintf(`{"seq":%d}`, i)
			if n.Channel != "ledger_events" || n.Payload != want {
				t.Fatalf("notification %d mismatch: got %+v want %s", i, n, want)
			}
		}
	}

	// Self-Notify via Listener.Notify on quoted channel, then Unlisten & UnlistenAll
	if err := listener.Notify(ctx, `weird"channel`, "hello-quoted"); err != nil {
		t.Fatalf("Listener.Notify: %v", err)
	}
	quotedNotif, err := listener.WaitForNotification(ctx)
	if err != nil || quotedNotif.Channel != `weird"channel` || quotedNotif.Payload != "hello-quoted" {
		t.Fatalf("quoted channel notification mismatch: %+v (err=%v)", quotedNotif, err)
	}

	if err := listener.Unlisten(ctx, "ledger_events"); err != nil {
		t.Fatalf("Unlisten: %v", err)
	}
	if err := listener.UnlistenAll(ctx); err != nil {
		t.Fatalf("UnlistenAll: %v", err)
	}

	// Also verify mid-query NotificationResponse ('A') buffering on a regular pinned connection!
	pinned, err := pubDB.Conn(ctx)
	if err != nil {
		t.Fatalf("pubDB.Conn: %v", err)
	}
	defer pinned.Close()

	r, err := pinned.Query(ctx, "SELECT 1 /* MID_QUERY_NOTIFY */")
	if err != nil {
		t.Fatalf("mid-query notify select: %v", err)
	}
	_ = r.Close()
	buffered, err := postgres.DrainNotifications(pinned)
	if err != nil || len(buffered) != 1 || buffered[0].Channel != "inline_chan" || buffered[0].Payload != "inline_payload" {
		t.Fatalf("expected 1 buffered mid-query notification, got %+v (err=%v)", buffered, err)
	}

	// Close listener idempotently and verify zero leaked goroutines!
	pubWG.Wait()
	if err := listener.Close(); err != nil {
		t.Fatalf("Listener.Close: %v", err)
	}
	if err := listener.Close(); err != nil {
		t.Fatalf("idempotent Listener.Close: %v", err)
	}
	_ = pinned.Close()
	_ = pubDB.Close()
	_ = srv.ln.Close()

	deadline := time.Now().Add(500 * time.Millisecond)
	for runtime.NumGoroutine() > baselineGoroutines+2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if after := runtime.NumGoroutine(); after > baselineGoroutines+2 {
		t.Fatalf("goroutine leak check: baseline=%d after=%d", baselineGoroutines, after)
	}
}

// ============================================================================
// 5. COPY IN / COPY OUT Streaming + PGCOPY Binary + Mid-Stream CopyFail Tests
// ============================================================================

type failingAfterChunkReader struct {
	prefix []byte
	sent   bool
	err    error
}

func (f *failingAfterChunkReader) Read(p []byte) (int, error) {
	if !f.sent {
		f.sent = true
		n := copy(p, f.prefix)
		return n, nil
	}
	return 0, f.err
}

func TestCopyInCopyOutStreamingBinaryPGCopyAndCopyFailRecovery(t *testing.T) {
	t.Parallel()

	srv := startPGWireFixtureServer(t, nil, nil, "pw")
	host, port := srv.hostPort()

	connector, err := postgres.NewConnector(postgres.Config{
		Host:     host,
		Port:     port,
		User:     "app",
		Password: "pw",
		Database: "ledger",
		SSLMode:  postgres.SSLModeDisable,
	})
	if err != nil {
		t.Fatalf("NewConnector: %v", err)
	}

	db, err := rawsql.OpenAndVerify(context.Background(), rawsql.Config{
		Dialect:      rawsql.Postgres,
		Connector:    connector,
		MaxOpenConns: 1, // Single connection proves CopyFail keeps connection healthy!
		MaxIdleConns: 1,
	})
	if err != nil {
		t.Fatalf("OpenAndVerify: %v", err)
	}
	defer db.Close()

	ctx := context.Background()

	// 1. Multi-chunk (>128 KiB) CSV/Text COPY IN
	var csvBuilder strings.Builder
	const csvRows = 3000
	for i := 0; i < csvRows; i++ {
		fmt.Fprintf(&csvBuilder, "%d,account_%04d,1250.75\n", i+1, i+1)
	}
	copiedN, err := postgres.CopyIn(ctx, db, "COPY ledger_entries (id, code, amount) FROM STDIN WITH (FORMAT csv)", strings.NewReader(csvBuilder.String()))
	if err != nil {
		t.Fatalf("CopyIn CSV: %v", err)
	}
	if copiedN != csvRows {
		t.Fatalf("CopyIn CSV rows: got %d want %d", copiedN, csvRows)
	}

	// 2. Binary PGCOPY EncodeBinaryCopyRows -> CopyIn -> CopyOut -> DecodeBinaryCopyRows!
	colOIDs := []uint32{
		postgres.OIDInt8,
		postgres.OIDNumeric,
		postgres.OIDUUID,
		postgres.OIDJSONB,
		postgres.OIDTimestampTZ,
		postgres.OIDTextArray,
	}
	u1, _ := postgres.ParseUUID("11111111-2222-3333-4444-555555555555")
	ts1 := time.Date(2026, 11, 12, 12, 0, 0, 500000, time.UTC)
	inputRows := [][]any{
		{int64(101), rawsql.MustParseDecimal("9876543210.012345"), u1, `{"ok":true}`, ts1, []string{"alpha", "beta"}},
		{int64(102), nil, nil, nil, nil, []*string{nil}},
	}
	pgCopyBytes, err := postgres.EncodeBinaryCopyRows(colOIDs, inputRows)
	if err != nil {
		t.Fatalf("EncodeBinaryCopyRows: %v", err)
	}

	binN, err := postgres.CopyIn(ctx, db, "COPY ledger_entries FROM STDIN WITH (FORMAT binary)", bytes.NewReader(pgCopyBytes))
	if err != nil || binN != 2 {
		t.Fatalf("CopyIn BINARY: n=%d err=%v", binN, err)
	}

	srv.mu.Lock()
	srv.copyOutSource = pgCopyBytes
	srv.copyOutBinary = true
	srv.mu.Unlock()

	var copyOutBuf bytes.Buffer
	outN, err := postgres.CopyOut(ctx, db, "COPY ledger_entries TO STDOUT WITH (FORMAT binary)", &copyOutBuf)
	if err != nil || outN != 2 {
		t.Fatalf("CopyOut BINARY: n=%d err=%v", outN, err)
	}
	decodedRows, err := postgres.DecodeBinaryCopyRows(copyOutBuf.Bytes(), colOIDs)
	if err != nil || len(decodedRows) != 2 {
		t.Fatalf("DecodeBinaryCopyRows: rows=%d err=%v", len(decodedRows), err)
	}
	if decodedRows[0][0] != int64(101) ||
		decodedRows[0][1] != "9876543210.012345" ||
		decodedRows[0][2] != u1.String() ||
		decodedRows[0][3] != `{"ok":true}` ||
		!decodedRows[0][4].(time.Time).Equal(ts1) {
		t.Fatalf("decoded PGCOPY row 0 mismatch: %+v", decodedRows[0])
	}
	if decodedRows[1][1] != nil || decodedRows[1][2] != nil || decodedRows[1][3] != nil {
		t.Fatalf("decoded PGCOPY NULLs mismatch: %+v", decodedRows[1])
	}

	// 3. Mid-stream reader failure during CopyIn -> sends CopyFail ('f'), drains ErrorResponse + ReadyForQuery,
	// and keeps the single pooled connection 100% healthy for immediate reuse!
	boom := errors.New("disk read I/O failure mid-COPY")
	_, failErr := postgres.CopyIn(ctx, db, "COPY ledger_entries FROM STDIN", &failingAfterChunkReader{
		prefix: []byte("1,partial_row\n"),
		err:    boom,
	})
	if failErr == nil || !errors.Is(failErr, boom) {
		t.Fatalf("expected reader error wrapped on CopyFail, got %v", failErr)
	}
	if srv.copyFailCount.Load() != 1 {
		t.Fatalf("expected CopyFail ('f') sent once, got %d", srv.copyFailCount.Load())
	}

	// Verify connection is immediately reusable after CopyFail!
	checkVal, err := rawsql.SelectScalar[int64](ctx, db, "SELECT ?", int64(7))
	if err != nil || checkVal != 42 {
		t.Fatalf("connection unusable after CopyFail recovery: val=%d err=%v", checkVal, err)
	}
}

// ============================================================================
// 6. PostgreSQL SQLSTATE Error Classification Parity with MySQL
// ============================================================================

func TestPostgresSQLStateErrorClassificationParity(t *testing.T) {
	t.Parallel()

	srv := startPGWireFixtureServer(t, nil, nil, "pw")
	host, port := srv.hostPort()

	connector, err := postgres.NewConnector(postgres.Config{
		Host:     host,
		Port:     port,
		User:     "app",
		Password: "pw",
		Database: "ledger",
		SSLMode:  postgres.SSLModeDisable,
	})
	if err != nil {
		t.Fatalf("NewConnector: %v", err)
	}

	db, err := rawsql.OpenAndVerify(context.Background(), rawsql.Config{
		Dialect:   rawsql.Postgres,
		Connector: connector,
	})
	if err != nil {
		t.Fatalf("OpenAndVerify: %v", err)
	}
	defer db.Close()

	cases := []struct {
		sqlState  string
		wantKind  rawsql.ErrorKind
		transient bool
	}{
		{"23505", rawsql.KindConstraint, false},    // unique_violation
		{"23503", rawsql.KindConstraint, false},    // foreign_key_violation
		{"40001", rawsql.KindSerialization, true},  // serialization_failure
		{"40P01", rawsql.KindDeadlock, true},       // deadlock_detected
		{"55P03", rawsql.KindLockTimeout, false},   // lock_not_available
		{"57014", rawsql.KindCanceled, false},      // query_canceled
		{"42601", rawsql.KindSyntax, false},        // syntax_error
		{"28P01", rawsql.KindAuth, false},          // invalid_password
		{"0A000", rawsql.KindUnsupported, false},   // feature_not_supported
		{"08006", rawsql.KindConnect, false},       // connection_failure (poisons conn, pool recovers)
	}

	for _, tc := range cases {
		_, err := db.Exec(context.Background(), "UPDATE accounts SET v = ? /* FORCE_SQLSTATE_"+tc.sqlState+" */", 1)
		if err == nil {
			t.Fatalf("SQLSTATE %s: expected error", tc.sqlState)
		}
		gotKind := rawsql.ClassifyKind(err)
		if gotKind != tc.wantKind {
			t.Fatalf("SQLSTATE %s: got kind %q, want %q (err=%v)", tc.sqlState, gotKind, tc.wantKind, err)
		}
		if gotTr := rawsql.IsTransientConflict(err); gotTr != tc.transient {
			t.Fatalf("SQLSTATE %s: IsTransientConflict=%v, want %v", tc.sqlState, gotTr, tc.transient)
		}
	}
}
