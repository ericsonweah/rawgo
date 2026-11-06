package main

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	rawsql "rawgo.local/primitives/sql"
	_ "rawgo.local/primitives/sql/mysql"
)

const (
	defaultMySQL84Daemon  = "/usr/local/opt/mysql@8.4/bin/mysqld"
	defaultMySQL84BaseDir = "/usr/local/opt/mysql@8.4"
	defaultMariaDBDaemon  = "/usr/local/opt/mariadb/bin/mariadbd"
	defaultMariaDBInstall = "/usr/local/opt/mariadb/bin/mariadb-install-db"
	defaultMariaDBBaseDir = "/usr/local/opt/mariadb"
)

// ephemeralServer manages an isolated local MySQL 8.4 or MariaDB server instance
// strictly for standalone demo/test lifecycle provisioning. All SQL communication
// uses RawGo's pure-Go rawgo-mysql wire driver (zero client CLI executables).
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
	return nil, fmt.Errorf("no local mysqld (%s) or mariadbd (%s) binary found; pass --dsn or RAWGO_SQL_DSN", defaultMySQL84Daemon, defaultMariaDBDaemon)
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

func (s *ephemeralServer) Close() {
	if s == nil {
		return
	}
	if s.cmd != nil && s.cmd.Process != nil {
		_ = s.cmd.Process.Signal(syscall.SIGTERM)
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
