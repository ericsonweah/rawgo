package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
	_ "github.com/ericsonweah/rawgo/primitives/sql/mysql"
	_ "github.com/ericsonweah/rawgo/primitives/sql/postgres"
)

const (
	defaultMySQL84Daemon  = "/usr/local/opt/mysql@8.4/bin/mysqld"
	defaultMySQL84BaseDir = "/usr/local/opt/mysql@8.4"
	defaultMariaDBDaemon  = "/usr/local/opt/mariadb/bin/mariadbd"
	defaultMariaDBInstall = "/usr/local/opt/mariadb/bin/mariadb-install-db"
	defaultMariaDBBaseDir = "/usr/local/opt/mariadb"
)

// ephemeralServer manages an isolated local MySQL 8.4, MariaDB, or PostgreSQL server
// instance strictly for standalone demo/test lifecycle provisioning. All SQL communication
// uses RawGo's pure-Go rawgo-mysql and rawgo-pg wire drivers (zero client CLI executables).
type ephemeralServer struct {
	Dialect rawsql.Dialect
	DSN     string
	Version string
	workDir string
	cmd     *exec.Cmd
}

func startEphemeralServer() (*ephemeralServer, error) {
	if _, err := os.Stat(defaultMySQL84Daemon); err == nil {
		return startEphemeralMySQL84()
	}
	if _, err := os.Stat(defaultMariaDBDaemon); err == nil {
		return startEphemeralMariaDB()
	}
	if findPostgresBinary("postgres") != "" && findPostgresBinary("initdb") != "" {
		return startEphemeralPostgres()
	}
	return nil, fmt.Errorf("no local mysqld, mariadbd, or postgres binary found; pass --dsn or RAWGO_SQL_DSN")
}

func startEphemeralServerForDialect(dialectName string) (*ephemeralServer, error) {
	switch strings.ToLower(strings.TrimSpace(dialectName)) {
	case "postgres", "postgresql", "pg":
		return startEphemeralPostgres()
	case "mariadb":
		if _, err := os.Stat(defaultMariaDBDaemon); err == nil {
			return startEphemeralMariaDB()
		}
		return nil, fmt.Errorf("local mariadbd (%s) not found", defaultMariaDBDaemon)
	case "", "mysql":
		return startEphemeralServer()
	default:
		return nil, fmt.Errorf("unsupported dialect %q (expected mysql, mariadb, or postgres)", dialectName)
	}
}

func freeLoopbackPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port, nil
}

func startEphemeralMySQL84() (*ephemeralServer, error) {
	workDir, err := os.MkdirTemp("/tmp", "rgsql-ex-")
	if err != nil {
		return nil, err
	}
	dataDir := filepath.Join(workDir, "data")
	sockPath := filepath.Join(workDir, "s.sock")
	port, err := freeLoopbackPort()
	if err != nil {
		_ = os.RemoveAll(workDir)
		return nil, err
	}

	initCmd := exec.Command(defaultMySQL84Daemon,
		"--no-defaults",
		"--initialize-insecure",
		"--basedir="+defaultMySQL84BaseDir,
		"--datadir="+dataDir,
	)
	if out, err := initCmd.CombinedOutput(); err != nil {
		_ = os.RemoveAll(workDir)
		return nil, fmt.Errorf("mysqld --initialize-insecure: %w (%s)", err, string(out))
	}

	daemon := exec.Command(defaultMySQL84Daemon,
		"--no-defaults",
		"--basedir="+defaultMySQL84BaseDir,
		"--datadir="+dataDir,
		"--socket="+sockPath,
		fmt.Sprintf("--port=%d", port),
		"--bind-address=127.0.0.1",
		"--mysqlx=0",
		"--pid-file="+filepath.Join(workDir, "my.pid"),
		"--log-error="+filepath.Join(workDir, "mysqld.err"),
	)
	if err := daemon.Start(); err != nil {
		_ = os.RemoveAll(workDir)
		return nil, err
	}

	srv := &ephemeralServer{
		Dialect: rawsql.MySQL,
		workDir: workDir,
		cmd:     daemon,
	}
	if err := srv.bootstrapDatabase(sockPath, port, false); err != nil {
		srv.Close()
		return nil, err
	}
	return srv, nil
}

func startEphemeralMariaDB() (*ephemeralServer, error) {
	workDir, err := os.MkdirTemp("/tmp", "rgsql-ex-")
	if err != nil {
		return nil, err
	}
	dataDir := filepath.Join(workDir, "data")
	sockPath := filepath.Join(workDir, "s.sock")
	port, err := freeLoopbackPort()
	if err != nil {
		_ = os.RemoveAll(workDir)
		return nil, err
	}

	initCmd := exec.Command(defaultMariaDBInstall,
		"--no-defaults",
		"--basedir="+defaultMariaDBBaseDir,
		"--datadir="+dataDir,
		"--auth-root-authentication-method=normal",
		"--skip-test-db",
	)
	if out, err := initCmd.CombinedOutput(); err != nil {
		_ = os.RemoveAll(workDir)
		return nil, fmt.Errorf("mariadb-install-db: %w (%s)", err, string(out))
	}

	daemon := exec.Command(defaultMariaDBDaemon,
		"--no-defaults",
		"--basedir="+defaultMariaDBBaseDir,
		"--datadir="+dataDir,
		"--socket="+sockPath,
		fmt.Sprintf("--port=%d", port),
		"--bind-address=127.0.0.1",
		"--pid-file="+filepath.Join(workDir, "my.pid"),
		"--log-error="+filepath.Join(workDir, "mariadbd.err"),
	)
	if err := daemon.Start(); err != nil {
		_ = os.RemoveAll(workDir)
		return nil, err
	}

	srv := &ephemeralServer{
		Dialect: rawsql.MariaDB,
		workDir: workDir,
		cmd:     daemon,
	}
	if err := srv.bootstrapDatabase(sockPath, port, true); err != nil {
		srv.Close()
		return nil, err
	}
	return srv, nil
}

func (s *ephemeralServer) bootstrapDatabase(sockPath string, port int, isMariaDB bool) error {
	adminDSN := fmt.Sprintf("root@unix(%s)/?tls=disable", sockPath)
	db, err := sql.Open("rawgo-mysql", adminDSN)
	if err != nil {
		return err
	}
	defer db.Close()

	deadline := time.Now().Add(25 * time.Second)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		err = db.PingContext(ctx)
		cancel()
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for disposable server socket %s: %w", sockPath, err)
		}
		time.Sleep(150 * time.Millisecond)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := db.QueryRowContext(ctx, "SELECT VERSION()").Scan(&s.Version); err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx, "CREATE DATABASE IF NOT EXISTS showcase"); err != nil {
		return err
	}
	if isMariaDB {
		if _, err := db.ExecContext(ctx, "CREATE USER 'app'@'127.0.0.1' IDENTIFIED BY 'Showcase#Pass1'"); err != nil {
			return err
		}
	} else {
		if _, err := db.ExecContext(ctx, "CREATE USER 'app'@'127.0.0.1' IDENTIFIED WITH caching_sha2_password BY 'Showcase#Pass1'"); err != nil {
			return err
		}
	}
	if _, err := db.ExecContext(ctx, "GRANT ALL PRIVILEGES ON showcase.* TO 'app'@'127.0.0.1'"); err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx, "FLUSH PRIVILEGES"); err != nil {
		return err
	}

	s.DSN = fmt.Sprintf("mysql://app:Showcase%%23Pass1@127.0.0.1:%d/showcase?tls=disable&allowPublicKeyRetrieval=true", port)
	return nil
}

func startEphemeralPostgres() (*ephemeralServer, error) {
	initdbBin := findPostgresBinary("initdb")
	postgresBin := findPostgresBinary("postgres")
	if initdbBin == "" || postgresBin == "" {
		return nil, fmt.Errorf("postgres/initdb server binaries not installed on host")
	}
	if os.Geteuid() == 0 {
		return nil, fmt.Errorf("PostgreSQL server refuses to run as root")
	}

	workDir, err := os.MkdirTemp("/tmp", "rgsql-pg-")
	if err != nil {
		return nil, err
	}
	dataDir := filepath.Join(workDir, "data")
	sockDir := filepath.Join(workDir, "sock")
	if err := os.MkdirAll(sockDir, 0o700); err != nil {
		_ = os.RemoveAll(workDir)
		return nil, err
	}
	port, err := freeLoopbackPort()
	if err != nil {
		_ = os.RemoveAll(workDir)
		return nil, err
	}

	const (
		pgUser = "app"
		pgPass = "Showcase#PGv3!Pass1"
	)
	pwFile := filepath.Join(workDir, "pwfile")
	if err := os.WriteFile(pwFile, []byte(pgPass+"\n"), 0o600); err != nil {
		_ = os.RemoveAll(workDir)
		return nil, err
	}

	initCmd := exec.Command(initdbBin,
		"-D", dataDir,
		"-U", pgUser,
		"--auth=scram-sha-256",
		"--pwfile="+pwFile,
		"--encoding=UTF8",
		"--locale=C",
		"--no-sync",
	)
	if out, err := initCmd.CombinedOutput(); err != nil {
		_ = os.RemoveAll(workDir)
		return nil, fmt.Errorf("initdb: %w (%s)", err, string(out))
	}

	caPath, certPath, keyPath, err := generateEphemeralPGCerts(workDir)
	if err != nil {
		_ = os.RemoveAll(workDir)
		return nil, err
	}

	hba := "hostssl all all 127.0.0.1/32 scram-sha-256\n"
	if err := os.WriteFile(filepath.Join(dataDir, "pg_hba.conf"), []byte(hba), 0o600); err != nil {
		_ = os.RemoveAll(workDir)
		return nil, err
	}

	pgConf := fmt.Sprintf(`
listen_addresses = '127.0.0.1'
port = %d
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
`, port, sockDir, certPath, keyPath)
	f, err := os.OpenFile(filepath.Join(dataDir, "postgresql.conf"), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		_ = os.RemoveAll(workDir)
		return nil, err
	}
	_, _ = f.WriteString(pgConf)
	_ = f.Close()

	logFile, err := os.OpenFile(filepath.Join(workDir, "postgres.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		_ = os.RemoveAll(workDir)
		return nil, err
	}
	daemon := exec.Command(postgresBin, "-D", dataDir)
	daemon.Stdout = logFile
	daemon.Stderr = logFile
	if err := daemon.Start(); err != nil {
		_ = logFile.Close()
		_ = os.RemoveAll(workDir)
		return nil, err
	}
	_ = logFile.Close()

	srv := &ephemeralServer{
		Dialect: rawsql.Postgres,
		workDir: workDir,
		cmd:     daemon,
	}

	userInfo := url.UserPassword(pgUser, pgPass).String()
	adminDSN := fmt.Sprintf("postgres://%s@127.0.0.1:%d/postgres?sslmode=verify-full&sslrootcert=%s&sslservername=localhost&channel_binding=require&prefer_binary=true",
		userInfo, port, caPath)

	db, err := sql.Open("rawgo-pg", adminDSN)
	if err != nil {
		srv.Close()
		return nil, err
	}
	defer db.Close()

	deadline := time.Now().Add(15 * time.Second)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		err = db.PingContext(ctx)
		cancel()
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			srv.Close()
			return nil, fmt.Errorf("timed out waiting for disposable PostgreSQL server: %w", err)
		}
		time.Sleep(50 * time.Millisecond)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := db.QueryRowContext(ctx, "SHOW server_version").Scan(&srv.Version); err != nil {
		srv.Close()
		return nil, err
	}
	if _, err := db.ExecContext(ctx, "CREATE DATABASE showcase"); err != nil {
		srv.Close()
		return nil, err
	}

	srv.DSN = fmt.Sprintf("postgres://%s@127.0.0.1:%d/showcase?sslmode=verify-full&sslrootcert=%s&sslservername=localhost&channel_binding=require&prefer_binary=true",
		userInfo, port, caPath)
	return srv, nil
}

func findPostgresBinary(name string) string {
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

func generateEphemeralPGCerts(dir string) (caPath, certPath, keyPath string, err error) {
	caKey, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		return "", "", "", err
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "RawGo Showcase PG Root CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		SignatureAlgorithm:    x509.ECDSAWithSHA384,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		return "", "", "", err
	}
	caCert, _ := x509.ParseCertificate(caDER)

	srvKey, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		return "", "", "", err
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
	srvDER, err := x509.CreateCertificate(rand.Reader, srvTmpl, caCert, &srvKey.PublicKey, caKey)
	if err != nil {
		return "", "", "", err
	}
	keyDER, err := x509.MarshalECPrivateKey(srvKey)
	if err != nil {
		return "", "", "", err
	}

	caPath = filepath.Join(dir, "ca.crt")
	certPath = filepath.Join(dir, "server.crt")
	keyPath = filepath.Join(dir, "server.key")

	if err := os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), 0o600); err != nil {
		return "", "", "", err
	}
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srvDER}), 0o600); err != nil {
		return "", "", "", err
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		return "", "", "", err
	}
	return caPath, certPath, keyPath, nil
}

func (s *ephemeralServer) Close() {
	if s == nil {
		return
	}
	if s.cmd != nil && s.cmd.Process != nil {
		sig := syscall.SIGTERM
		if s.Dialect != nil && s.Dialect.Name() == "postgres" {
			sig = syscall.SIGINT // fast shutdown in PostgreSQL
		}
		_ = s.cmd.Process.Signal(sig)
		done := make(chan error, 1)
		go func() { done <- s.cmd.Wait() }()
		select {
		case <-done:
		case <-time.After(8 * time.Second):
			_ = s.cmd.Process.Kill()
			<-done
		}
	}
	if s.workDir != "" {
		_ = os.RemoveAll(s.workDir)
	}
}
