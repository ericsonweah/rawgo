package unified

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func shortUnixSocketDir(tb testing.TB) string {
	tb.Helper()
	base := "/tmp"
	if st, err := os.Stat(base); err != nil || !st.IsDir() {
		base = ""
	}
	dir, err := os.MkdirTemp(base, "uh8-")
	if err != nil {
		tb.Fatalf("MkdirTemp: %v", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		_ = os.RemoveAll(dir)
		tb.Fatalf("Chmod 0700: %v", err)
	}
	tb.Cleanup(func() {
		_ = os.RemoveAll(dir)
	})
	return dir
}

func newHitlessTestGenServer(tb testing.TB, genLabel string) *Server {
	tb.Helper()
	srv, err := New(WithAddr("127.0.0.1:0"), WithShutdownTimeout(5*time.Second))
	if err != nil {
		tb.Fatalf("New(%s): %v", genLabel, err)
	}

	srv.HTTP().Get("/gen", func(w http.ResponseWriter, _ *http.Request) {
		_ = Text(w, http.StatusOK, genLabel)
	})

	fxtkRouter := NewTCPRouter()
	fxtkRouter.Route("FXTK :op", func(c *TCPContext) error {
		return c.Conn.SendFrame([]byte(genLabel + ":" + c.Param("op")))
	})
	if err := srv.RegisterTCPService(TCPService{
		Name:       "fxtk",
		Prefix:     []byte("FXTK "),
		Framer:     NewTCPLineFramer('\n'),
		Classifier: TCPCommandLineClassifier{},
		Router:     fxtkRouter,
	}); err != nil {
		tb.Fatalf("RegisterTCPService(%s): %v", genLabel, err)
	}

	if err := srv.RegisterUDPService(UDPService{
		Name:   "uping",
		Prefix: []byte("UPING:"),
		Handler: func(_ context.Context, pc net.PacketConn, raddr net.Addr, pkt []byte) error {
			_, wErr := pc.WriteTo([]byte(genLabel+":"+string(pkt[6:])), raddr)
			return wErr
		},
	}); err != nil {
		tb.Fatalf("RegisterUDPService(%s): %v", genLabel, err)
	}
	return srv
}

func callFXTKTCP(addr, op string) (string, error) {
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		return "", err
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))

	if _, err := conn.Write([]byte("FXTK " + op + "\n")); err != nil {
		return "", err
	}
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func TestHitlessHandoffAuthRejectionAndSocketSecurity(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix SCM_RIGHTS FD passing is unsupported on Windows")
	}
	ctx := context.Background()
	sockDir := shortUnixSocketDir(t)
	sockPath := filepath.Join(sockDir, "handoff.sock")
	validSecret := []byte("super-secret-hitless-hmac-key-v1")

	srv1 := newHitlessTestGenServer(t, "gen=1")
	if err := srv1.Start(ctx); err != nil {
		t.Fatalf("srv1.Start: %v", err)
	}
	defer srv1.Shutdown(context.Background())

	// 1. Short AuthSecret (< 16 bytes) must be rejected on coordinator startup.
	if _, err := srv1.StartHitlessHandoffCoordinator(ctx, HitlessHandoffConfig{
		SocketPath: sockPath,
		AuthSecret: []byte("too-short"),
		Generation: 1,
	}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig for short coordinator AuthSecret, got %v", err)
	}

	coord, err := srv1.StartHitlessHandoffCoordinator(ctx, DefaultHitlessHandoffConfig(sockPath, validSecret))
	if err != nil {
		t.Fatalf("StartHitlessHandoffCoordinator: %v", err)
	}
	defer coord.Close()

	// Verify 0600 permissions on Unix socket file.
	st, err := os.Lstat(sockPath)
	if err != nil {
		t.Fatalf("Lstat(%s): %v", sockPath, err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("expected Unix handoff socket mode 0600, got %04o", st.Mode().Perm())
	}

	// 2. Short AuthSecret (< 16 bytes) on client side is rejected before dialing.
	if _, err := InheritHitlessListeners(ctx, sockPath, []byte("short-secret"), 2, 2*time.Second); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig for short client AuthSecret, got %v", err)
	}

	// 3. Wrong AuthSecret (>= 16 bytes) must fail HMAC-SHA-256 verification before any FD export!
	wrongSecret := []byte("wrong-secret-hitless-hmac-key-v1")
	sess, err := InheritHitlessListeners(ctx, sockPath, wrongSecret, 2, 2*time.Second)
	if sess != nil {
		_ = sess.Close()
		t.Fatalf("expected nil session on wrong AuthSecret")
	}
	if !errors.Is(err, ErrHandoffAuthFailed) {
		t.Fatalf("expected ErrHandoffAuthFailed on wrong AuthSecret, got %v", err)
	}

	// Wait briefly for coordinator goroutine to finalize counter update if needed (RejectedAuthAttempts increments BEFORE socket close!).
	snap := coord.Snapshot()
	if snap.RejectedAuthAttempts != 1 {
		t.Fatalf("expected RejectedAuthAttempts == 1, got %+v", snap)
	}
	if snap.CompletedHandoffs != 0 || snap.AbortedHandoffs != 0 || snap.DrainingTriggered {
		t.Fatalf("unexpected handoff state after rejected auth: %+v", snap)
	}

	// Verify Gen-1 HTTP and FXTK TCP remain completely unaffected.
	resp, err := http.Get("http://" + srv1.Addr() + "/gen")
	if err != nil {
		t.Fatalf("GET /gen on srv1: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "gen=1" {
		t.Fatalf("expected gen=1 HTTP response, got %q", string(body))
	}

	tcpReply, err := callFXTKTCP(srv1.Addr(), "health")
	if err != nil || tcpReply != "gen=1:health" {
		t.Fatalf("expected gen=1:health TCP reply, got %q (%v)", tcpReply, err)
	}

	// Verify Close() removes the Unix socket file cleanly.
	if err := coord.Close(); err != nil {
		t.Fatalf("coord.Close: %v", err)
	}
	if _, err := os.Lstat(sockPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected socket file %s to be removed on Close(), stat err=%v", sockPath, err)
	}
}

func TestHitlessHandoffFailedCanaryAbortZeroDowntime(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix SCM_RIGHTS FD passing is unsupported on Windows")
	}
	ctx := context.Background()
	sockDir := shortUnixSocketDir(t)
	sockPath := filepath.Join(sockDir, "abort.sock")
	secret := []byte("canary-abort-hmac-secret-0123456789")

	srv1 := newHitlessTestGenServer(t, "gen=1")
	if err := srv1.Start(ctx); err != nil {
		t.Fatalf("srv1.Start: %v", err)
	}
	defer srv1.Shutdown(context.Background())

	coord, err := srv1.StartHitlessHandoffCoordinator(ctx, DefaultHitlessHandoffConfig(sockPath, secret))
	if err != nil {
		t.Fatalf("StartHitlessHandoffCoordinator: %v", err)
	}
	defer coord.Close()

	// Candidate Gen-2 inherits listeners, fails pre-cutover DB migration check, and calls Abort().
	sess, err := InheritHitlessListeners(ctx, sockPath, secret, 2, 3*time.Second)
	if err != nil {
		t.Fatalf("InheritHitlessListeners: %v", err)
	}
	if sess.PredecessorGeneration != 1 || sess.PredecessorAddr != srv1.Addr() || sess.PredecessorPort != srv1.Port() {
		t.Fatalf("unexpected predecessor metadata: %+v", sess)
	}
	if err := sess.Abort("canary DB migration check failed"); err != nil {
		t.Fatalf("sess.Abort: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if coord.Snapshot().AbortedHandoffs == 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	snap := coord.Snapshot()
	if snap.AbortedHandoffs != 1 || snap.CompletedHandoffs != 0 || snap.DrainingTriggered {
		t.Fatalf("expected AbortedHandoffs==1 and DrainingTriggered==false, got %+v", snap)
	}
	if snap.LastSuccessorGeneration != 2 || snap.LastAbortReason != "canary DB migration check failed" {
		t.Fatalf("unexpected abort metadata: %+v", snap)
	}

	// Also verify abrupt EOF (successor crash before verdict) increments AbortedHandoffs without affecting Gen-1.
	sessCrash, err := InheritHitlessListeners(ctx, sockPath, secret, 3, 3*time.Second)
	if err != nil {
		t.Fatalf("InheritHitlessListeners(gen=3): %v", err)
	}
	_ = sessCrash.Close()

	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if coord.Snapshot().AbortedHandoffs == 2 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if coord.Snapshot().AbortedHandoffs != 2 || !srv1.Ready() || srv1.IsDraining() {
		t.Fatalf("expected srv1 Ready() and AbortedHandoffs==2 after crash abort, snap=%+v", coord.Snapshot())
	}

	// Verify Gen-1 continues serving HTTP and FXTK TCP continuously.
	for i := 0; i < 10; i++ {
		resp, gErr := http.Get("http://" + srv1.Addr() + "/gen")
		if gErr != nil {
			t.Fatalf("HTTP request %d failed after canary abort: %v", i, gErr)
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if string(b) != "gen=1" {
			t.Fatalf("expected gen=1, got %q", string(b))
		}

		reply, tErr := callFXTKTCP(srv1.Addr(), fmt.Sprintf("iter-%d", i))
		if tErr != nil || reply != fmt.Sprintf("gen=1:iter-%d", i) {
			t.Fatalf("FXTK TCP request %d failed after canary abort: %q (%v)", i, reply, tErr)
		}
	}
}

func TestHitlessHandoffLiveUpgradeZeroDroppedHTTPAndTCP(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix SCM_RIGHTS FD passing is unsupported on Windows")
	}
	ctx := context.Background()
	sockDir := shortUnixSocketDir(t)
	sockPath := filepath.Join(sockDir, "live-upgrade.sock")
	secret := []byte("live-upgrade-hmac-secret-9876543210")

	slowEntered := make(chan struct{})
	allowSlowFinish := make(chan struct{})

	srv1 := newHitlessTestGenServer(t, "gen=1")
	srv1.HTTP().Get("/slow", func(w http.ResponseWriter, _ *http.Request) {
		close(slowEntered)
		<-allowSlowFinish
		_ = Text(w, http.StatusOK, "gen=1-slow-drained")
	})

	if err := srv1.Start(ctx); err != nil {
		t.Fatalf("srv1.Start: %v", err)
	}
	defer srv1.Shutdown(context.Background())

	sharedAddr := srv1.Addr()
	sharedPort := srv1.Port()

	coordCfg := DefaultHitlessHandoffConfig(sockPath, secret)
	coordCfg.Generation = 1
	coordCfg.DrainTimeout = 5 * time.Second
	coordCfg.AutoDrainOnReadyAck = true

	coord, err := srv1.StartHitlessHandoffCoordinator(ctx, coordCfg)
	if err != nil {
		t.Fatalf("StartHitlessHandoffCoordinator: %v", err)
	}
	defer coord.Close()

	// 1. Hold an in-flight slow HTTP request open on Gen-1 across the entire handoff!
	type slowOutcome struct {
		status int
		body   string
		err    error
	}
	slowCh := make(chan slowOutcome, 1)
	go func() {
		cli := &http.Client{Timeout: 5 * time.Second}
		resp, sErr := cli.Get("http://" + sharedAddr + "/slow")
		if sErr != nil {
			slowCh <- slowOutcome{err: sErr}
			return
		}
		b, rErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		slowCh <- slowOutcome{status: resp.StatusCode, body: string(b), err: rErr}
	}()
	<-slowEntered

	// 2. Launch continuous concurrent HTTP + framed FXTK TCP load against sharedAddr BEFORE handoff!
	stopLoad := make(chan struct{})
	var loadWG sync.WaitGroup

	var httpTotal, httpGen1, httpGen2, httpErrors atomic.Int64
	var firstHTTPErr atomic.Value

	for w := 0; w < 4; w++ {
		loadWG.Add(1)
		go func(workerID int) {
			defer loadWG.Done()
			// Exercise both keep-alive (even workers) and fresh-connection (odd workers) HTTP clients!
			cli := &http.Client{
				Timeout: 3 * time.Second,
				Transport: &http.Transport{
					DisableKeepAlives: workerID%2 == 1,
				},
			}
			defer cli.CloseIdleConnections()

			for {
				select {
				case <-stopLoad:
					return
				default:
				}
				resp, gErr := cli.Get("http://" + sharedAddr + "/gen")
				httpTotal.Add(1)
				if gErr != nil {
					httpErrors.Add(1)
					firstHTTPErr.CompareAndSwap(nil, gErr.Error())
					continue
				}
				b, rErr := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				if rErr != nil || resp.StatusCode != http.StatusOK {
					httpErrors.Add(1)
					firstHTTPErr.CompareAndSwap(nil, fmt.Sprintf("status=%d err=%v body=%q", resp.StatusCode, rErr, string(b)))
					continue
				}
				switch string(b) {
				case "gen=1":
					httpGen1.Add(1)
				case "gen=2":
					httpGen2.Add(1)
				default:
					httpErrors.Add(1)
					firstHTTPErr.CompareAndSwap(nil, fmt.Sprintf("unexpected HTTP body %q", string(b)))
				}
			}
		}(w)
	}

	var tcpTotal, tcpGen1, tcpGen2, tcpErrors atomic.Int64
	var firstTCPErr atomic.Value

	for w := 0; w < 4; w++ {
		loadWG.Add(1)
		go func() {
			defer loadWG.Done()
			for {
				select {
				case <-stopLoad:
					return
				default:
				}
				reply, tErr := callFXTKTCP(sharedAddr, "ping")
				tcpTotal.Add(1)
				if tErr != nil {
					tcpErrors.Add(1)
					firstTCPErr.CompareAndSwap(nil, tErr.Error())
					continue
				}
				switch reply {
				case "gen=1:ping":
					tcpGen1.Add(1)
				case "gen=2:ping":
					tcpGen2.Add(1)
				default:
					tcpErrors.Add(1)
					firstTCPErr.CompareAndSwap(nil, fmt.Sprintf("unexpected TCP reply %q", reply))
				}
			}
		}()
	}

	// Wait until continuous load has actively hit Gen-1 on both HTTP and FXTK TCP.
	waitGen1Deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(waitGen1Deadline) {
		if httpGen1.Load() >= 8 && tcpGen1.Load() >= 8 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if httpGen1.Load() == 0 || tcpGen1.Load() == 0 {
		close(allowSlowFinish)
		close(stopLoad)
		loadWG.Wait()
		t.Fatalf("expected pre-handoff traffic on Gen-1 (httpGen1=%d tcpGen1=%d)", httpGen1.Load(), tcpGen1.Load())
	}

	// 3. Perform authenticated SCM_RIGHTS handoff to Gen-2 while load is continuously running!
	sess, err := InheritHitlessListeners(ctx, sockPath, secret, 2, 5*time.Second)
	if err != nil {
		close(allowSlowFinish)
		close(stopLoad)
		loadWG.Wait()
		t.Fatalf("InheritHitlessListeners: %v", err)
	}
	defer sess.Close()

	srv2 := newHitlessTestGenServer(t, "gen=2")
	if err := sess.StartServer(ctx, srv2); err != nil {
		close(allowSlowFinish)
		close(stopLoad)
		loadWG.Wait()
		t.Fatalf("sess.StartServer(srv2): %v", err)
	}
	defer srv2.Shutdown(context.Background())

	if srv2.Port() != sharedPort || srv2.Addr() != sharedAddr {
		t.Fatalf("expected srv2 on identical address %s:%d, got %s:%d", sharedAddr, sharedPort, srv2.Addr(), srv2.Port())
	}

	// Commit cutover: sends "READY\n", receives "DRAINING\n", and triggers srv1 graceful drain!
	if err := sess.SignalReady(); err != nil {
		close(allowSlowFinish)
		close(stopLoad)
		loadWG.Wait()
		t.Fatalf("sess.SignalReady: %v", err)
	}

	// Release slow in-flight request mid-drain so Gen-1 drains cleanly while Gen-2 serves new traffic.
	go func() {
		time.Sleep(35 * time.Millisecond)
		close(allowSlowFinish)
	}()

	drainWaitCtx, drainWaitCancel := context.WithTimeout(ctx, 5*time.Second)
	defer drainWaitCancel()
	if err := coord.WaitDrain(drainWaitCtx); err != nil {
		close(stopLoad)
		loadWG.Wait()
		t.Fatalf("coord.WaitDrain failed: %v", err)
	}

	// Wait until Gen-2 has served substantial post-drain HTTP and FXTK TCP load.
	waitGen2Deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(waitGen2Deadline) {
		if httpGen2.Load() >= 16 && tcpGen2.Load() >= 16 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	close(stopLoad)
	loadWG.Wait()

	// 4. Verify slow Gen-1 request completed 200 OK during drain.
	slowRes := <-slowCh
	if slowRes.err != nil || slowRes.status != http.StatusOK || slowRes.body != "gen=1-slow-drained" {
		t.Fatalf("expected slow Gen-1 request to complete 200 OK ('gen=1-slow-drained'), got %+v", slowRes)
	}

	// 5. Assert ZERO failed HTTP requests and ZERO dropped TCP connections across the live cutover!
	if httpErrors.Load() != 0 {
		t.Fatalf("expected 0 HTTP errors across hitless upgrade (total=%d), got %d (first=%v)",
			httpTotal.Load(), httpErrors.Load(), firstHTTPErr.Load())
	}
	if tcpErrors.Load() != 0 {
		t.Fatalf("expected 0 FXTK TCP errors across hitless upgrade (total=%d), got %d (first=%v)",
			tcpTotal.Load(), tcpErrors.Load(), firstTCPErr.Load())
	}
	if httpGen1.Load() == 0 || httpGen2.Load() == 0 {
		t.Fatalf("expected HTTP traffic on both gen=1 (%d) and gen=2 (%d)", httpGen1.Load(), httpGen2.Load())
	}
	if tcpGen1.Load() == 0 || tcpGen2.Load() == 0 {
		t.Fatalf("expected FXTK TCP traffic on both gen=1 (%d) and gen=2 (%d)", tcpGen1.Load(), tcpGen2.Load())
	}

	// Verify UDP on sharedAddr is also served by Gen-2!
	udpConn, err := net.DialTimeout("udp", sharedAddr, 2*time.Second)
	if err != nil {
		t.Fatalf("Dial UDP: %v", err)
	}
	defer udpConn.Close()
	_ = udpConn.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := udpConn.Write([]byte("UPING:cutover")); err != nil {
		t.Fatalf("UDP Write: %v", err)
	}
	var udpBuf [64]byte
	un, err := udpConn.Read(udpBuf[:])
	if err != nil || !bytes.Equal(udpBuf[:un], []byte("gen=2:cutover")) {
		t.Fatalf("expected UDP gen=2:cutover, got %q (%v)", string(udpBuf[:un]), err)
	}

	snap := coord.Snapshot()
	if snap.CompletedHandoffs != 1 || snap.AbortedHandoffs != 0 || snap.RejectedAuthAttempts != 0 || !snap.DrainingTriggered || snap.LastSuccessorGeneration != 2 {
		t.Fatalf("unexpected final coordinator snapshot: %+v", snap)
	}
}

func BenchmarkHitlessHandoffChallengeAndFDTransfer(b *testing.B) {
	ctx := context.Background()
	sockDir := shortUnixSocketDir(b)
	sockPath := filepath.Join(sockDir, "bench.sock")
	secret := []byte("benchmark-hitless-hmac-secret-key!")

	srv, err := New(WithAddr("127.0.0.1:0"))
	if err != nil {
		b.Fatalf("New: %v", err)
	}
	if err := srv.Start(ctx); err != nil {
		b.Fatalf("Start: %v", err)
	}
	defer srv.Shutdown(context.Background())

	cfg := DefaultHitlessHandoffConfig(sockPath, secret)
	cfg.AutoDrainOnReadyAck = false // Keep predecessor open across all b.N iterations
	coord, err := srv.StartHitlessHandoffCoordinator(ctx, cfg)
	if err != nil {
		b.Fatalf("StartHitlessHandoffCoordinator: %v", err)
	}
	defer coord.Close()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sess, hErr := InheritHitlessListeners(ctx, sockPath, secret, uint64(i+2), 5*time.Second)
		if hErr != nil {
			b.Fatalf("InheritHitlessListeners iter %d: %v", i, hErr)
		}
		if rErr := sess.SignalReady(); rErr != nil {
			_ = sess.Close()
			b.Fatalf("SignalReady iter %d: %v", i, rErr)
		}
	}
}
