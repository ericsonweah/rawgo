package kernel

import (
	"bufio"
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/unified"
)

// =============================================================================
// Live Multi-Process Hitless Rolling Upgrade over Unix SCM_RIGHTS
// =============================================================================

// ServeUpgradeHandoffSocket binds a 0600-confined Unix domain socket that exports this
// Kernel's live unified TCP and UDP listener file descriptors over kernel SCM_RIGHTS
// to an authenticated Generation-2 successor OS process.
//
// Handoff sequence (zero bind gap, zero dropped connections/datagrams):
//  1. Successor connects to unixPath and sends "HANDOFF <sharedSecret>\n".
//  2. Retiring Kernel verifies secret, duplicates its live TCP+UDP sockets via
//     ExportListeners(), and sends them via unified.SendListenersUnix(SCM_RIGHTS).
//  3. Successor boots StartInherited(tcpFile, udpFile) on the exact same IP:port and
//     replies "READY\n" once its accept/packet loops and routes are live.
//  4. Only AFTER receiving "READY\n" does the retiring Kernel reply "DRAINING\n" and
//     gracefully drain via Detach(ctx) or Shutdown(ctx). If the successor fails before
//     sending "READY\n", the retiring Kernel keeps serving uninterrupted.
func (k *Kernel) ServeUpgradeHandoffSocket(
	unixPath string,
	sharedSecret string,
	detachWorkers bool,
	onDrained func(error),
) (io.Closer, error) {
	cleanPath := strings.TrimSpace(unixPath)
	if cleanPath == "" {
		return nil, errors.New("kernel: handoff unix socket path is required")
	}
	_ = os.Remove(cleanPath)
	uAddr, err := net.ResolveUnixAddr("unix", cleanPath)
	if err != nil {
		return nil, err
	}
	ln, err := net.ListenUnix("unix", uAddr)
	if err != nil {
		return nil, fmt.Errorf("kernel: listen handoff socket %q: %w", cleanPath, err)
	}
	_ = os.Chmod(cleanPath, 0o600)

	go func() {
		defer func() {
			_ = ln.Close()
			_ = os.Remove(cleanPath)
		}()
		for {
			uConn, aErr := ln.AcceptUnix()
			if aErr != nil {
				return
			}
			handedOff, drainErr := k.handleSingleUpgradeAttempt(uConn, sharedSecret, detachWorkers)
			if handedOff {
				if onDrained != nil {
					onDrained(drainErr)
				}
				return
			}
		}
	}()

	return ln, nil
}

func (k *Kernel) handleSingleUpgradeAttempt(
	uConn *net.UnixConn,
	sharedSecret string,
	detachWorkers bool,
) (bool, error) {
	defer func() { _ = uConn.Close() }()

	_ = uConn.SetReadDeadline(time.Now().Add(5 * time.Second))
	br := bufio.NewReaderSize(uConn, 512)
	line, err := br.ReadString('\n')
	if err != nil {
		return false, err
	}
	line = strings.TrimRight(line, "\r\n")
	if !strings.HasPrefix(line, "HANDOFF") {
		_, _ = io.WriteString(uConn, "ERR expected HANDOFF\n")
		return false, errors.New("invalid handoff greeting")
	}
	gotToken := strings.TrimSpace(strings.TrimPrefix(line, "HANDOFF"))
	if sharedSecret != "" && subtle.ConstantTimeCompare([]byte(gotToken), []byte(sharedSecret)) != 1 {
		_, _ = io.WriteString(uConn, "ERR unauthorized\n")
		return false, errors.New("unauthorized handoff token")
	}
	_ = uConn.SetReadDeadline(time.Time{})

	tcpFile, udpFile, expErr := k.ExportListeners()
	if expErr != nil {
		_, _ = fmt.Fprintf(uConn, "ERR %s\n", expErr.Error())
		return false, expErr
	}
	sendErr := unified.SendListenersUnix(uConn, tcpFile, udpFile)
	if tcpFile != nil {
		_ = tcpFile.Close()
	}
	if udpFile != nil {
		_ = udpFile.Close()
	}
	if sendErr != nil {
		return false, sendErr
	}

	// Wait for successor OS process to confirm its unified accept & packet loops are live!
	_ = uConn.SetReadDeadline(time.Now().Add(15 * time.Second))
	readyLine, rErr := br.ReadString('\n')
	_ = uConn.SetReadDeadline(time.Time{})
	if rErr != nil || strings.TrimSpace(readyLine) != "READY" {
		// Successor failed before READY: keep Generation-1 serving with zero downtime!
		return false, fmt.Errorf("successor did not report READY: %v", rErr)
	}

	_, _ = io.WriteString(uConn, "DRAINING\n")

	drainCtx, cancel := context.WithTimeout(context.Background(), k.cfg.ShutdownTimeout)
	defer cancel()
	if detachWorkers {
		return true, k.Detach(drainCtx)
	}
	return true, k.Shutdown(drainCtx)
}

// StartInheritedFromUnixSocket connects to a retiring Generation-1 Kernel's Unix handoff
// socket, receives the live TCP and UDP listener file descriptors via kernel SCM_RIGHTS,
// starts this Generation-2 Kernel on those exact inherited sockets, and signals "READY\n"
// so Generation-1 drains cleanly with zero dropped traffic.
func (k *Kernel) StartInheritedFromUnixSocket(
	ctx context.Context,
	unixPath string,
	sharedSecret string,
) error {
	if k.closed.Load() {
		return ErrKernelClosed
	}
	uAddr, err := net.ResolveUnixAddr("unix", strings.TrimSpace(unixPath))
	if err != nil {
		return err
	}
	uConn, err := net.DialUnix("unix", nil, uAddr)
	if err != nil {
		return fmt.Errorf("kernel: dial upgrade handoff socket %q: %w", unixPath, err)
	}
	defer func() { _ = uConn.Close() }()

	if deadline, ok := ctx.Deadline(); ok {
		_ = uConn.SetDeadline(deadline)
	} else {
		_ = uConn.SetDeadline(time.Now().Add(10 * time.Second))
	}

	if _, err := fmt.Fprintf(uConn, "HANDOFF %s\n", sharedSecret); err != nil {
		return fmt.Errorf("kernel: send HANDOFF greeting: %w", err)
	}

	tcpFile, udpFile, recvErr := unified.RecvListenersUnix(uConn)
	if recvErr != nil {
		return fmt.Errorf("kernel: receive inherited listeners over SCM_RIGHTS: %w", recvErr)
	}

	if err := k.StartInherited(ctx, tcpFile, udpFile); err != nil {
		if tcpFile != nil {
			_ = tcpFile.Close()
		}
		if udpFile != nil {
			_ = udpFile.Close()
		}
		return err
	}

	if _, err := io.WriteString(uConn, "READY\n"); err != nil {
		return fmt.Errorf("kernel: write READY ack to retiring kernel: %w", err)
	}
	br := bufio.NewReaderSize(uConn, 128)
	_, _ = br.ReadString('\n') // best-effort "DRAINING\n" confirmation
	_ = uConn.SetDeadline(time.Time{})
	return nil
}
