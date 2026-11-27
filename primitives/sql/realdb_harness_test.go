package rawsql_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
	"github.com/ericsonweah/rawgo/primitives/sql/mysql"
)

const (
	mysql84DaemonPath    = "/usr/local/opt/mysql@8.4/bin/mysqld"
	mysql84BaseDir       = "/usr/local/opt/mysql@8.4"
	mariadb12DaemonPath  = "/usr/local/opt/mariadb/bin/mariadbd"
	mariadb12InstallPath = "/usr/local/opt/mariadb/bin/mariadb-install-db"
	mariadb12BaseDir     = "/usr/local/opt/mariadb"
)

type pkiBundle struct {
	caFile         string
	wrongCAFile    string
	serverCertFile string
	serverKeyFile  string
	clientCertFile string
	clientKeyFile  string
}

type disposableServer struct {
	kind             string // "mysql" or "mariadb"
	dialect          rawsql.Dialect
	baseDir          string
	workDir          string
	dataDir          string
	socketPath       string
	port             int
	tcpAddr          string
	pki              pkiBundle
	serverPubKeyFile string
	cmd              *exec.Cmd
	version          string
}

func allocateEphemeralLoopbackPort(t testing.TB) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed allocating ephemeral port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func generateServerAndClientPKI(t testing.TB, dir string) pkiBundle {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir pki: %v", err)
	}

	writeKeyAndCert := func(stem string, key *rsa.PrivateKey, der []byte) (string, string) {
		certPath := filepath.Join(dir, stem+"-cert.pem")
		keyPath := filepath.Join(dir, stem+"-key.pem")
		certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
		keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
		if err := os.WriteFile(certPath, certPEM, 0o644); err != nil {
			t.Fatalf("write %s: %v", certPath, err)
		}
		if err := os.WriteFile(keyPath, keyPEM, 0o600); err != nil {
			t.Fatalf("write %s: %v", keyPath, err)
		}
		return certPath, keyPath
	}

	// 1. Trusted Root CA
	caKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa ca key: %v", err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(100),
		Subject:               pkix.Name{CommonName: "RawGo SQL Disposable Test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create ca cert: %v", err)
	}
	caCert, _ := x509.ParseCertificate(caDER)
	caFile, _ := writeKeyAndCert("ca", caKey, caDER)

	// 2. Unrelated Wrong CA (to prove TLSModeVerifyCA / TLSModeVerifyFull reject untrusted roots!)
	wrongKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	wrongTmpl := *caTmpl
	wrongTmpl.SerialNumber = big.NewInt(999)
	wrongTmpl.Subject = pkix.Name{CommonName: "Untrusted Rogue CA"}
	wrongDER, _ := x509.CreateCertificate(rand.Reader, &wrongTmpl, &wrongTmpl, &wrongKey.PublicKey, wrongKey)
	wrongCAFile, _ := writeKeyAndCert("wrong-ca", wrongKey, wrongDER)

	// 3. Server Certificate signed by CA (SANs: DNS localhost + IP 127.0.0.1)
	srvKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	srvTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(101),
		Subject:      pkix.Name{CommonName: "localhost"},
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	srvDER, err := x509.CreateCertificate(rand.Reader, srvTmpl, caCert, &srvKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create server cert: %v", err)
	}
	serverCertFile, serverKeyFile := writeKeyAndCert("server", srvKey, srvDER)

	// 4. Client mTLS Certificate signed by CA
	cliKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	cliTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(102),
		Subject:      pkix.Name{CommonName: "rawgo_mtls_client"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	cliDER, err := x509.CreateCertificate(rand.Reader, cliTmpl, caCert, &cliKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create client cert: %v", err)
	}
	clientCertFile, clientKeyFile := writeKeyAndCert("client", cliKey, cliDER)

	return pkiBundle{
		caFile:         caFile,
		wrongCAFile:    wrongCAFile,
		serverCertFile: serverCertFile,
		serverKeyFile:  serverKeyFile,
		clientCertFile: clientCertFile,
		clientKeyFile:  clientKeyFile,
	}
}

func startDisposableMySQL84(t testing.TB) *disposableServer {
	t.Helper()
	if _, err := os.Stat(mysql84DaemonPath); err != nil {
		t.Skipf("UNVERIFIED: Oracle MySQL 8.4 daemon not installed at %s: %v", mysql84DaemonPath, err)
	}

	// Short /tmp prefix so Unix socket path stays well under macOS 104-byte sockaddr_un limit!
	workDir, err := os.MkdirTemp("/tmp", "rgsql-my84-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	dataDir := filepath.Join(workDir, "data")
	pki := generateServerAndClientPKI(t, filepath.Join(workDir, "pki"))
	sockPath := filepath.Join(workDir, "s.sock")
	port := allocateEphemeralLoopbackPort(t)

	initCmd := exec.Command(mysql84DaemonPath,
		"--no-defaults",
		"--initialize-insecure",
		"--basedir="+mysql84BaseDir,
		"--datadir="+dataDir,
	)
	if out, err := initCmd.CombinedOutput(); err != nil {
		_ = os.RemoveAll(workDir)
		t.Fatalf("mysqld --initialize-insecure failed: %v\n%s", err, string(out))
	}

	errLog := filepath.Join(workDir, "mysqld.err")
	daemon := exec.Command(mysql84DaemonPath,
		"--no-defaults",
		"--basedir="+mysql84BaseDir,
		"--datadir="+dataDir,
		"--socket="+sockPath,
		fmt.Sprintf("--port=%d", port),
		"--bind-address=127.0.0.1",
		"--mysqlx=0",
		"--mysql-native-password=ON",
		"--ssl-ca="+pki.caFile,
		"--ssl-cert="+pki.serverCertFile,
		"--ssl-key="+pki.serverKeyFile,
		"--pid-file="+filepath.Join(workDir, "my.pid"),
		"--log-error="+errLog,
	)
	if err := daemon.Start(); err != nil {
		_ = os.RemoveAll(workDir)
		t.Fatalf("mysqld start failed: %v", err)
	}

	srv := &disposableServer{
		kind:             "mysql",
		dialect:          rawsql.MySQL,
		baseDir:          mysql84BaseDir,
		workDir:          workDir,
		dataDir:          dataDir,
		socketPath:       sockPath,
		port:             port,
		tcpAddr:          fmt.Sprintf("127.0.0.1:%d", port),
		pki:              pki,
		serverPubKeyFile: filepath.Join(dataDir, "public_key.pem"),
		cmd:              daemon,
	}
	t.Cleanup(func() { srv.shutdown() })
	srv.waitReadyAndProvision(t)
	return srv
}

func startDisposableMariaDB12(t testing.TB) *disposableServer {
	t.Helper()
	if _, err := os.Stat(mariadb12DaemonPath); err != nil {
		t.Skipf("UNVERIFIED: MariaDB daemon not installed at %s: %v", mariadb12DaemonPath, err)
	}

	workDir, err := os.MkdirTemp("/tmp", "rgsql-ma12-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	dataDir := filepath.Join(workDir, "data")
	pki := generateServerAndClientPKI(t, filepath.Join(workDir, "pki"))
	sockPath := filepath.Join(workDir, "s.sock")
	port := allocateEphemeralLoopbackPort(t)

	initCmd := exec.Command(mariadb12InstallPath,
		"--no-defaults",
		"--basedir="+mariadb12BaseDir,
		"--datadir="+dataDir,
		"--auth-root-authentication-method=normal",
		"--skip-test-db",
	)
	if out, err := initCmd.CombinedOutput(); err != nil {
		_ = os.RemoveAll(workDir)
		t.Fatalf("mariadb-install-db failed: %v\n%s", err, string(out))
	}

	errLog := filepath.Join(workDir, "mariadbd.err")
	daemon := exec.Command(mariadb12DaemonPath,
		"--no-defaults",
		"--basedir="+mariadb12BaseDir,
		"--datadir="+dataDir,
		"--socket="+sockPath,
		fmt.Sprintf("--port=%d", port),
		"--bind-address=127.0.0.1",
		"--ssl-ca="+pki.caFile,
		"--ssl-cert="+pki.serverCertFile,
		"--ssl-key="+pki.serverKeyFile,
		"--pid-file="+filepath.Join(workDir, "ma.pid"),
		"--log-error="+errLog,
	)
	if err := daemon.Start(); err != nil {
		_ = os.RemoveAll(workDir)
		t.Fatalf("mariadbd start failed: %v", err)
	}

	srv := &disposableServer{
		kind:       "mariadb",
		dialect:    rawsql.MariaDB,
		baseDir:    mariadb12BaseDir,
		workDir:    workDir,
		dataDir:    dataDir,
		socketPath: sockPath,
		port:       port,
		tcpAddr:    fmt.Sprintf("127.0.0.1:%d", port),
		pki:        pki,
		cmd:        daemon,
	}
	t.Cleanup(func() { srv.shutdown() })
	srv.waitReadyAndProvision(t)
	return srv
}

func (s *disposableServer) shutdown() {
	if s.cmd != nil && s.cmd.Process != nil {
		_ = s.cmd.Process.Signal(syscall.SIGTERM)
		done := make(chan error, 1)
		go func() { done <- s.cmd.Wait() }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			_ = s.cmd.Process.Kill()
			<-done
		}
	}
	_ = os.RemoveAll(s.workDir)
}

// waitReadyAndProvision connects EXCLUSIVELY using RawGo's own pure-Go mysql driver over
// the disposable Unix socket (never shelling out to any mysql/mariadb client CLI!) to verify
// readiness and provision test databases and auth/TLS users.
func (s *disposableServer) waitReadyAndProvision(t testing.TB) {
	t.Helper()
	conn, err := mysql.NewConnector(mysql.Config{
		Network:        "unix",
		Addr:           s.socketPath,
		User:           "root",
		TLSMode:        mysql.TLSModeDisable,
		ConnectTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("root unix NewConnector failed: %v", err)
	}
	rootDB := sql.OpenDB(conn)
	defer rootDB.Close()

	deadline := time.Now().Add(20 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
		lastErr = rootDB.PingContext(ctx)
		cancel()
		if lastErr == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if lastErr != nil {
		logBytes, _ := os.ReadFile(filepath.Join(s.workDir, s.kind+"d.err"))
		t.Fatalf("%s server failed to become ready within 20s: %v\nlog:\n%s", s.kind, lastErr, string(logBytes))
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := rootDB.QueryRowContext(ctx, "SELECT VERSION()").Scan(&s.version); err != nil {
		t.Fatalf("SELECT VERSION() failed: %v", err)
	}

	setupSQL := []string{
		"CREATE DATABASE rawgo_test CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci",
		"CREATE DATABASE rawgo_mig CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci",
	}
	if s.kind == "mysql" {
		setupSQL = append(setupSQL,
			"SET GLOBAL log_bin_trust_function_creators = 1",
			"CREATE USER 'native_u'@'127.0.0.1' IDENTIFIED WITH mysql_native_password BY 'NativePass#2026'",
			"CREATE USER 'native_u'@'localhost' IDENTIFIED WITH mysql_native_password BY 'NativePass#2026'",
			"GRANT ALL PRIVILEGES ON rawgo_test.* TO 'native_u'@'127.0.0.1'",
			"GRANT ALL PRIVILEGES ON rawgo_mig.* TO 'native_u'@'127.0.0.1'",
			"GRANT ALL PRIVILEGES ON rawgo_test.* TO 'native_u'@'localhost'",
			"CREATE USER 'sha2_u'@'127.0.0.1' IDENTIFIED WITH caching_sha2_password BY 'Sha2Secret!2026'",
			"GRANT ALL PRIVILEGES ON rawgo_test.* TO 'sha2_u'@'127.0.0.1'",
			"GRANT ALL PRIVILEGES ON rawgo_mig.* TO 'sha2_u'@'127.0.0.1'",
			"CREATE USER 'mtls_u'@'127.0.0.1' IDENTIFIED WITH caching_sha2_password BY 'MtlsSecret!2026' REQUIRE X509",
			"GRANT ALL PRIVILEGES ON rawgo_test.* TO 'mtls_u'@'127.0.0.1'",
		)
	} else {
		setupSQL = append(setupSQL,
			"CREATE USER 'native_u'@'127.0.0.1' IDENTIFIED VIA mysql_native_password USING PASSWORD('NativePass#2026')",
			"CREATE USER 'native_u'@'localhost' IDENTIFIED VIA mysql_native_password USING PASSWORD('NativePass#2026')",
			"GRANT ALL PRIVILEGES ON rawgo_test.* TO 'native_u'@'127.0.0.1'",
			"GRANT ALL PRIVILEGES ON rawgo_mig.* TO 'native_u'@'127.0.0.1'",
			"GRANT ALL PRIVILEGES ON rawgo_test.* TO 'native_u'@'localhost'",
			"CREATE USER 'mtls_u'@'127.0.0.1' IDENTIFIED VIA mysql_native_password USING PASSWORD('MtlsSecret!2026') REQUIRE X509",
			"GRANT ALL PRIVILEGES ON rawgo_test.* TO 'mtls_u'@'127.0.0.1'",
		)
	}
	setupSQL = append(setupSQL, "FLUSH PRIVILEGES")

	for _, stmt := range setupSQL {
		if _, err := rootDB.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("provision %q on %s (%s) failed: %v", stmt, s.kind, s.version, err)
		}
	}
}

func (s *disposableServer) defaultAppConfig(dbName string) mysql.Config {
	user, pass := "native_u", "NativePass#2026"
	if s.kind == "mysql" {
		user, pass = "sha2_u", "Sha2Secret!2026"
	}
	return mysql.Config{
		Network:        "tcp",
		Addr:           s.tcpAddr,
		User:           user,
		Password:       pass,
		Database:       dbName,
		TLSMode:        mysql.TLSModeVerifyFull,
		CAFile:         s.pki.caFile,
		ServerName:     "localhost",
		ConnectTimeout: 5 * time.Second,
	}
}
