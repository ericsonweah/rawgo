package postgres_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
	"github.com/ericsonweah/rawgo/primitives/sql/postgres"
)

type syncLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *syncLogBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *syncLogBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

type ephemeralPGCluster struct {
	rootDir  string
	port     string
	caFile   string
	user     string
	password string
	database string
	cmd      *exec.Cmd
}

func startEphemeralPostgresCluster(t *testing.T) *ephemeralPGCluster {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping live PostgreSQL cluster test in -short mode")
	}

	initdbBin := findPGBinary("initdb")
	postgresBin := findPGBinary("postgres")
	if initdbBin == "" || postgresBin == "" {
		t.Skip("postgres/initdb binaries not installed on host; skipping disposable live PostgreSQL test")
	}
	if os.Geteuid() == 0 {
		t.Skip("PostgreSQL server refuses to run as root; skipping disposable live PostgreSQL test")
	}

	// Pick a free loopback TCP port.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("allocate port: %v", err)
	}
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	_ = ln.Close()

	// Use short /tmp path so Unix socket path stays well below macOS 104-byte sun_path limit.
	rootDir, err := os.MkdirTemp("/tmp", "rgpg-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	dataDir := filepath.Join(rootDir, "data")
	sockDir := filepath.Join(rootDir, "sock")
	if err := os.MkdirAll(sockDir, 0o700); err != nil {
		_ = os.RemoveAll(rootDir)
		t.Fatalf("mkdir sock: %v", err)
	}

	const (
		dbUser = "rawgo_admin"
		dbPass = "R4wGo!LivePG#2026"
		dbName = "postgres"
	)
	pwFile := filepath.Join(rootDir, "pwfile")
	if err := os.WriteFile(pwFile, []byte(dbPass+"\n"), 0o600); err != nil {
		_ = os.RemoveAll(rootDir)
		t.Fatalf("write pwfile: %v", err)
	}

	initCtx, initCancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer initCancel()
	initCmd := exec.CommandContext(
		initCtx,
		initdbBin,
		"-D", dataDir,
		"-U", dbUser,
		"--auth=scram-sha-256",
		"--pwfile="+pwFile,
		"--encoding=UTF8",
		"--locale=C",
		"--no-sync",
	)
	if out, err := initCmd.CombinedOutput(); err != nil {
		_ = os.RemoveAll(rootDir)
		t.Fatalf("initdb failed: %v\n%s", err, string(out))
	}

	// Generate X.509 CA + server certificate (ECDSA P-384 / SHA-384 to exercise RFC 5929 SHA-384 against real OpenSSL!).
	caFile, srvCertFile, srvKeyFile := writeLivePGCerts(t, rootDir)

	// Require TLS + SCRAM-SHA-256 in pg_hba.conf.
	hba := "hostssl all all 127.0.0.1/32 scram-sha-256\nhost all all 127.0.0.1/32 scram-sha-256\n"
	if err := os.WriteFile(filepath.Join(dataDir, "pg_hba.conf"), []byte(hba), 0o600); err != nil {
		_ = os.RemoveAll(rootDir)
		t.Fatalf("write pg_hba.conf: %v", err)
	}

	pgConf := fmt.Sprintf(`
listen_addresses = '127.0.0.1'
port = %s
unix_socket_directories = '%s'
ssl = on
ssl_cert_file = '%s'
ssl_key_file = '%s'
password_encryption = 'scram-sha-256'
fsync = off
synchronous_commit = off
full_page_writes = off
max_connections = 32
shared_buffers = 16MB
`, port, sockDir, srvCertFile, srvKeyFile)
	f, err := os.OpenFile(filepath.Join(dataDir, "postgresql.conf"), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		_ = os.RemoveAll(rootDir)
		t.Fatalf("open postgresql.conf: %v", err)
	}
	_, _ = f.WriteString(pgConf)
	_ = f.Close()

	var srvLogs syncLogBuffer
	cmd := exec.Command(postgresBin, "-D", dataDir)
	cmd.Stdout = &srvLogs
	cmd.Stderr = &srvLogs
	if err := cmd.Start(); err != nil {
		_ = os.RemoveAll(rootDir)
		t.Fatalf("start postgres: %v", err)
	}

	cluster := &ephemeralPGCluster{
		rootDir:  rootDir,
		port:     port,
		caFile:   caFile,
		user:     dbUser,
		password: dbPass,
		database: dbName,
		cmd:      cmd,
	}

	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Signal(os.Interrupt)
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				_ = cmd.Process.Kill()
				<-done
			}
		}
		_ = os.RemoveAll(rootDir)
	})

	// Wait until real PostgreSQL accepts SCRAM-SHA-256-PLUS over TLS!
	dsn := cluster.tlsDSN("require", true)
	deadline := time.Now().Add(10 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		pCtx, pCancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		probe, err := rawsql.OpenAndVerify(pCtx, rawsql.Config{
			Dialect:    rawsql.Postgres,
			DriverName: "rawgo-pg",
			DSN:        dsn,
		})
		pCancel()
		if err == nil {
			_ = probe.Close()
			return cluster
		}
		lastErr = err
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("ephemeral PostgreSQL server did not become ready: %v\nlogs:\n%s", lastErr, srvLogs.String())
	return nil
}

func (c *ephemeralPGCluster) tlsDSN(channelBinding string, preferBinary bool) string {
	return fmt.Sprintf(
		"postgres://%s@127.0.0.1:%s/%s?sslmode=verify-full&sslrootcert=%s&sslservername=localhost&channel_binding=%s&prefer_binary=%t&max_cached_statements=4",
		url.UserPassword(c.user, c.password).String(), c.port, c.database, c.caFile, channelBinding, preferBinary,
	)
}

func findPGBinary(name string) string {
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	for _, dir := range []string{
		"/usr/local/bin",
		"/opt/homebrew/bin",
		"/usr/local/opt/postgresql@18/bin",
		"/usr/local/opt/postgresql@17/bin",
		"/usr/local/opt/postgresql@16/bin",
		"/opt/homebrew/opt/postgresql@18/bin",
		"/opt/homebrew/opt/postgresql@17/bin",
		"/opt/homebrew/opt/postgresql@16/bin",
	} {
		cand := filepath.Join(dir, name)
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand
		}
	}
	return ""
}

func writeLivePGCerts(t *testing.T, dir string) (caPath, certPath, keyPath string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatalf("p384 key: %v", err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "RawGo Live PG Root CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		SignatureAlgorithm:    x509.ECDSAWithSHA384,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("ca cert: %v", err)
	}
	caCert, _ := x509.ParseCertificate(caDER)

	srvKey, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatalf("srv key: %v", err)
	}
	srvTmpl := &x509.Certificate{
		SerialNumber:       big.NewInt(2),
		Subject:            pkix.Name{CommonName: "localhost"},
		DNSNames:           []string{"localhost"},
		IPAddresses:        []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:          time.Now().Add(-time.Hour),
		NotAfter:           time.Now().Add(24 * time.Hour),
		SignatureAlgorithm: x509.ECDSAWithSHA384,
		KeyUsage:           x509.KeyUsageDigitalSignature,
		ExtKeyUsage:        []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	srvDER, err := x509.CreateCertificate(rand.Reader, srvTmpl, caCert, &srvKey.PublicKey, key)
	if err != nil {
		t.Fatalf("srv cert: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(srvKey)
	if err != nil {
		t.Fatalf("marshal ec key: %v", err)
	}

	caPath = filepath.Join(dir, "ca.crt")
	certPath = filepath.Join(dir, "server.crt")
	keyPath = filepath.Join(dir, "server.key")

	_ = os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), 0o600)
	_ = os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srvDER}), 0o600)
	_ = os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600)
	return caPath, certPath, keyPath
}

func TestLivePostgres18EndToEndGraduationSuite(t *testing.T) {
	cluster := startEphemeralPostgresCluster(t)
	ctx := context.Background()

	// 1. Connect via TLS 1.3 + SCRAM-SHA-256-PLUS (ECDSA-SHA384 tls-server-end-point channel binding!)
	db, err := rawsql.OpenAndVerify(ctx, rawsql.Config{
		Dialect:      rawsql.Postgres,
		DriverName:   "rawgo-pg",
		DSN:          cluster.tlsDSN("require", true),
		MaxOpenConns: 2,
		MaxIdleConns: 2,
	})
	if err != nil {
		t.Fatalf("OpenAndVerify SCRAM-SHA-256-PLUS against live PostgreSQL failed: %v", err)
	}
	defer db.Close()

	// Multi-statement DDL via Simple Query ('Q')
	schemaSQL := `
CREATE TABLE pg_graduation_types (
	id BIGSERIAL PRIMARY KEY,
	c_bool BOOLEAN NOT NULL,
	c_bytea BYTEA NOT NULL,
	c_int2 SMALLINT NOT NULL,
	c_int4 INTEGER NOT NULL,
	c_int8 BIGINT NOT NULL,
	c_oid OID NOT NULL,
	c_float4 REAL NOT NULL,
	c_float8 DOUBLE PRECISION NOT NULL,
	c_text TEXT NOT NULL,
	c_varchar VARCHAR(64) NOT NULL,
	c_bpchar CHAR(6) NOT NULL,
	c_date DATE NOT NULL,
	c_ts TIMESTAMP NOT NULL,
	c_tstz TIMESTAMPTZ NOT NULL,
	c_numeric NUMERIC(38, 18) NOT NULL,
	c_uuid UUID NOT NULL,
	c_json JSON NOT NULL,
	c_jsonb JSONB NOT NULL,
	c_arr_bool BOOLEAN[] NOT NULL,
	c_arr_int2 SMALLINT[] NOT NULL,
	c_arr_int4 INTEGER[] NOT NULL,
	c_arr_text TEXT[] NOT NULL,
	c_arr_int8 BIGINT[] NOT NULL,
	c_arr_float8 DOUBLE PRECISION[] NOT NULL
);
CREATE TABLE pg_copy_ledger (
	id BIGINT PRIMARY KEY,
	code TEXT NOT NULL,
	amount NUMERIC(28, 8),
	ext_id UUID,
	meta JSONB
);
`
	if _, err := db.Exec(ctx, schemaSQL); err != nil {
		t.Fatalf("create live schema: %v", err)
	}

	// 2. Full Binary Format (formatCode = 1) INSERT ... RETURNING + SELECT round-trip across all OIDs!
	wantUUID, _ := postgres.ParseUUID("a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11")
	wantDec := rawsql.MustParseDecimal("-12345678901234567890.000098765432109876")
	wantDate := time.Date(1998, 7, 14, 0, 0, 0, 0, time.UTC)
	wantTS := time.Date(2001, 2, 3, 4, 5, 6, 789123000, time.UTC)
	wantTSTZ := time.Date(2026, 11, 12, 15, 4, 5, 654321000, time.UTC)
	bT, bF := true, false
	i4A, i4B := int32(-123456), int32(654321)
	sA, sB := "alpha,beta", `quote"back\slash`

	insertSQL := `
INSERT INTO pg_graduation_types (
	c_bool, c_bytea, c_int2, c_int4, c_int8, c_oid,
	c_float4, c_float8, c_text, c_varchar, c_bpchar,
	c_date, c_ts, c_tstz, c_numeric, c_uuid, c_json, c_jsonb,
	c_arr_bool, c_arr_int2, c_arr_int4, c_arr_text, c_arr_int8, c_arr_float8
) VALUES (
	?,?,?,?,?,?,
	?,?,?,?,?,
	?,?,?,?,?,?,?,
	?,?,?,?,?,?
) RETURNING
	c_bool, c_bytea, c_int2, c_int4, c_int8, c_oid,
	c_float4, c_float8, c_text, c_varchar, c_bpchar,
	c_date, c_ts, c_tstz, c_numeric, c_uuid, c_json, c_jsonb,
	c_arr_bool, c_arr_int2, c_arr_int4, c_arr_text, c_arr_int8, c_arr_float8
`
	got, err := rawsql.SelectOne[allOIDRow](
		ctx,
		db,
		insertSQL,
		true,
		[]byte{0xde, 0xad, 0xbe, 0xef, 0x00},
		int16(-12345),
		int32(123456789),
		int64(-876543210987654321),
		uint32(2950),
		float32(1.5),
		float64(-9876.125),
		"hello-pg18-binary",
		"varchar-ok",
		"abc   ",
		wantDate,
		wantTS,
		wantTSTZ,
		wantDec,
		wantUUID,
		`{"raw":1}`,
		rawsql.NewJSONColumn(map[string]any{"live": true, "ver": float64(18)}),
		[]*bool{&bT, nil, &bF},
		[]int16{-10, 0, 20},
		[]*int32{&i4A, nil, &i4B},
		[]*string{&sA, nil, &sB},
		[]int64{-9999999999, 0, 9999999999},
		[]float64{-2.5, 0.0, 42.25},
	)
	if err != nil {
		t.Fatalf("live INSERT ... RETURNING binary allOIDRow failed: %v", err)
	}
	if got.CNumeric.String() != wantDec.String() {
		t.Fatalf("live NUMERIC mismatch: got %s want %s", got.CNumeric.String(), wantDec.String())
	}
	if got.CUUID != wantUUID {
		t.Fatalf("live UUID mismatch: got %s want %s", got.CUUID, wantUUID)
	}
	if !got.CDate.Equal(wantDate) || !got.CTS.Equal(wantTS) || !got.CTSTZ.Equal(wantTSTZ) {
		t.Fatalf("live temporal mismatch: date=%v ts=%v tstz=%v", got.CDate, got.CTS, got.CTSTZ)
	}
	if !reflect.DeepEqual(got.CArrInt8, []int64{-9999999999, 0, 9999999999}) || got.CArrText[1] != nil || *got.CArrText[2] != sB {
		t.Fatalf("live 1D array mismatch: int8=%+v text=%+v", got.CArrInt8, got.CArrText)
	}
	if got.CJSONB.V["live"] != true {
		t.Fatalf("live JSONB mismatch: %+v", got.CJSONB)
	}

	// Also verify text format mode (`prefer_binary=false`) reads back the exact same row!
	textDB, err := rawsql.OpenAndVerify(ctx, rawsql.Config{
		Dialect:    rawsql.Postgres,
		DriverName: "rawgo-pg",
		DSN:        cluster.tlsDSN("prefer", false),
	})
	if err != nil {
		t.Fatalf("OpenAndVerify text mode: %v", err)
	}
	defer textDB.Close()

	gotText, err := rawsql.SelectOne[allOIDRow](ctx, textDB, `
SELECT
	c_bool, c_bytea, c_int2, c_int4, c_int8, c_oid,
	c_float4, c_float8, c_text, c_varchar, c_bpchar,
	c_date, c_ts, c_tstz, c_numeric, c_uuid, c_json, c_jsonb,
	c_arr_bool, c_arr_int2, c_arr_int4, c_arr_text, c_arr_int8, c_arr_float8
FROM pg_graduation_types WHERE id = ?`, 1)
	if err != nil {
		t.Fatalf("live text-mode SelectOne failed: %v", err)
	}
	if gotText.CNumeric.String() != wantDec.String() || gotText.CUUID != wantUUID {
		t.Fatalf("text-mode parity mismatch: dec=%s uuid=%s", gotText.CNumeric, gotText.CUUID)
	}

	// 3. Savepoint parity on live PostgreSQL (recovering from real 23505 unique violation / 25P02 aborted state)!
	err = rawsql.WithTx(ctx, db, rawsql.TxOptions{}, func(tx *rawsql.Tx) error {
		if _, err := tx.Exec(ctx, "INSERT INTO pg_copy_ledger (id, code) VALUES (?, ?)", 1, "first"); err != nil {
			return err
		}
		spErr := tx.WithSavepoint(ctx, "sp_unique_conflict", func(spTx *rawsql.Tx) error {
			_, dupErr := spTx.Exec(ctx, "INSERT INTO pg_copy_ledger (id, code) VALUES (?, ?)", 1, "duplicate")
			return dupErr
		})
		if spErr == nil || rawsql.ClassifyKind(spErr) != rawsql.KindConstraint {
			return fmt.Errorf("expected live 23505 KindConstraint, got %v", spErr)
		}
		_, err := tx.Exec(ctx, "INSERT INTO pg_copy_ledger (id, code) VALUES (?, ?)", 2, "second_after_savepoint")
		return err
	})
	if err != nil {
		t.Fatalf("live WithSavepoint failed: %v", err)
	}

	// 4. Out-of-band CancelRequest (80877102) over TLS cancelling real pg_sleep(10) + immediate connection reuse!
	singleConnDB, err := rawsql.OpenAndVerify(ctx, rawsql.Config{
		Dialect:      rawsql.Postgres,
		DriverName:   "rawgo-pg",
		DSN:          cluster.tlsDSN("require", true),
		MaxOpenConns: 1,
		MaxIdleConns: 1,
	})
	if err != nil {
		t.Fatalf("singleConnDB: %v", err)
	}
	defer singleConnDB.Close()

	sleepCtx, sleepCancel := context.WithTimeout(ctx, 80*time.Millisecond)
	defer sleepCancel()
	_, sleepErr := singleConnDB.Query(sleepCtx, "SELECT pg_sleep(?)", 10)
	if sleepErr == nil || !errors.Is(sleepErr, context.DeadlineExceeded) {
		t.Fatalf("expected live pg_sleep cancellation error, got %v", sleepErr)
	}
	alive, err := rawsql.SelectScalar[int64](ctx, singleConnDB, "SELECT COUNT(*) FROM pg_copy_ledger")
	if err != nil || alive != 2 {
		t.Fatalf("live connection reuse after CancelRequest failed: count=%d err=%v", alive, err)
	}

	// 5. Live LISTEN / NOTIFY Pub/Sub!
	lCtx, lCancel := context.WithTimeout(ctx, 5*time.Second)
	defer lCancel()
	listener, err := postgres.DialListener(lCtx, cluster.tlsDSN("require", true))
	if err != nil {
		t.Fatalf("live DialListener: %v", err)
	}
	defer listener.Close()

	if err := listener.Listen(lCtx, "live_audit"); err != nil {
		t.Fatalf("live Listen: %v", err)
	}
	if _, err := db.Query(lCtx, "SELECT pg_notify(?, ?)", "live_audit", `{"tx_id":2,"status":"settled"}`); err != nil {
		t.Fatalf("live pg_notify: %v", err)
	}
	notif, err := listener.WaitForNotification(lCtx)
	if err != nil || notif.Channel != "live_audit" || notif.Payload != `{"tx_id":2,"status":"settled"}` {
		t.Fatalf("live WaitForNotification mismatch: %+v (err=%v)", notif, err)
	}

	// 6. Live COPY IN / COPY OUT (CSV, Binary PGCOPY, and mid-stream CopyFail rollback + connection reuse)!
	csvIn := "10,csv_ten,100.25000000,,\n11,csv_eleven,200.50000000,,\n"
	nCSV, err := postgres.CopyIn(ctx, singleConnDB, "COPY pg_copy_ledger (id, code, amount, ext_id, meta) FROM STDIN WITH (FORMAT csv)", strings.NewReader(csvIn))
	if err != nil || nCSV != 2 {
		t.Fatalf("live CopyIn CSV: n=%d err=%v", nCSV, err)
	}

	// Binary PGCOPY into real PostgreSQL 18!
	copyOIDs := []uint32{postgres.OIDInt8, postgres.OIDText, postgres.OIDNumeric, postgres.OIDUUID, postgres.OIDJSONB}
	binPayload, err := postgres.EncodeBinaryCopyRows(copyOIDs, [][]any{
		{int64(20), "bin_twenty", rawsql.MustParseDecimal("9999999999.12345678"), wantUUID, `{"mode":"pgcopy_binary"}`},
		{int64(21), "bin_nulls", nil, nil, nil},
	})
	if err != nil {
		t.Fatalf("EncodeBinaryCopyRows: %v", err)
	}
	nBin, err := postgres.CopyIn(ctx, singleConnDB, "COPY pg_copy_ledger (id, code, amount, ext_id, meta) FROM STDIN WITH (FORMAT binary)", bytes.NewReader(binPayload))
	if err != nil || nBin != 2 {
		t.Fatalf("live CopyIn BINARY failed: n=%d err=%v", nBin, err)
	}

	// Mid-stream CopyFail ('f') on singleConnDB -> rolls back row 999 and keeps connection healthy!
	_, failErr := postgres.CopyIn(ctx, singleConnDB, "COPY pg_copy_ledger (id, code) FROM STDIN WITH (FORMAT csv)", &failingAfterChunkReader{
		prefix: []byte("999,should_rollback\n"),
		err:    errors.New("simulated stream abort"),
	})
	if failErr == nil {
		t.Fatal("expected mid-stream CopyIn failure")
	}

	// CopyOut BINARY from real PostgreSQL 18 and decode via DecodeBinaryCopyRows!
	var binOut bytes.Buffer
	outRowsN, err := postgres.CopyOut(ctx, singleConnDB, "COPY (SELECT id, code, amount, ext_id, meta FROM pg_copy_ledger WHERE id IN (20, 21) ORDER BY id) TO STDOUT WITH (FORMAT binary)", &binOut)
	if err != nil || outRowsN != 2 {
		t.Fatalf("live CopyOut BINARY failed: n=%d err=%v", outRowsN, err)
	}
	decoded, err := postgres.DecodeBinaryCopyRows(binOut.Bytes(), copyOIDs)
	if err != nil || len(decoded) != 2 {
		t.Fatalf("live DecodeBinaryCopyRows failed: len=%d err=%v", len(decoded), err)
	}
	if decoded[0][0] != int64(20) || decoded[0][1] != "bin_twenty" || decoded[0][2] != "9999999999.12345678" || decoded[0][3] != wantUUID.String() {
		t.Fatalf("live binary COPY round-trip row 0 mismatch: %+v", decoded[0])
	}
	if decoded[1][2] != nil || decoded[1][3] != nil || decoded[1][4] != nil {
		t.Fatalf("live binary COPY round-trip NULLs mismatch: %+v", decoded[1])
	}

	// Confirm aborted CopyIn row 999 was rolled back by PostgreSQL!
	totalRows, err := rawsql.SelectScalar[int64](ctx, singleConnDB, "SELECT COUNT(*) FROM pg_copy_ledger")
	if err != nil || totalRows != 6 {
		t.Fatalf("expected 6 committed rows in pg_copy_ledger (row 999 rolled back), got %d (err=%v)", totalRows, err)
	}
}
