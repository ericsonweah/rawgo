//go:build unix

package unified

import (
	"errors"
	"fmt"
	"net"
	"os"
	"runtime"
	"syscall"
)

func dupSocketFileNonblockPlatform(sock any, name string) (*os.File, bool, error) {
	sc, ok := sock.(syscall.Conn)
	if !ok {
		return nil, false, nil
	}
	rc, err := sc.SyscallConn()
	if err != nil {
		return nil, false, nil
	}
	dupFD := -1
	var dupErr error
	ctrlErr := rc.Control(func(fd uintptr) {
		syscall.ForkLock.RLock()
		dupFD, dupErr = syscall.Dup(int(fd))
		if dupErr == nil {
			syscall.CloseOnExec(dupFD)
		}
		syscall.ForkLock.RUnlock()
		if dupErr == nil {
			_ = syscall.SetNonblock(dupFD, true)
		}
	})
	if ctrlErr != nil {
		return nil, true, ctrlErr
	}
	if dupErr != nil {
		return nil, true, dupErr
	}
	f := os.NewFile(uintptr(dupFD), name)
	if f == nil {
		_ = syscall.Close(dupFD)
		return nil, true, errors.New("unified: os.NewFile returned nil for duplicated socket FD")
	}
	return f, true, nil
}

func ensureNonblockFilePlatform(f *os.File) {
	if f == nil {
		return
	}
	if rc, err := f.SyscallConn(); err == nil && rc != nil {
		_ = rc.Control(func(fd uintptr) {
			_ = syscall.SetNonblock(int(fd), true)
		})
		return
	}
	if fd := int(f.Fd()); fd >= 0 {
		_ = syscall.SetNonblock(fd, true)
	}
}

func extractFileFDNonblock(f *os.File) (int, error) {
	if f == nil {
		return -1, errors.New("unified: nil *os.File")
	}
	if rc, err := f.SyscallConn(); err == nil && rc != nil {
		rawFD := -1
		if cErr := rc.Control(func(fd uintptr) {
			rawFD = int(fd)
			_ = syscall.SetNonblock(rawFD, true)
		}); cErr == nil && rawFD >= 0 {
			return rawFD, nil
		}
	}
	rawFD := int(f.Fd())
	if rawFD < 0 {
		return -1, errors.New("unified: closed or invalid *os.File descriptor")
	}
	_ = syscall.SetNonblock(rawFD, true)
	return rawFD, nil
}

// SendListenersUnix transmits duplicated TCP and/or UDP listener file descriptors over a
// connected Unix domain socket using kernel SCM_RIGHTS ancillary control messages.
func SendListenersUnix(unixConn *net.UnixConn, tcpFile, udpFile *os.File) error {
	if unixConn == nil {
		return &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "unix", Message: "nil UnixConn in SendListenersUnix"}
	}
	if tcpFile == nil && udpFile == nil {
		return &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "unix", Message: "at least one listener *os.File is required"}
	}
	var fds []int
	tag := byte(0)
	if tcpFile != nil {
		fd, err := extractFileFDNonblock(tcpFile)
		if err != nil {
			return &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "unix", Message: "invalid tcpFile in SendListenersUnix", Cause: err}
		}
		fds = append(fds, fd)
		tag |= 0x01
	}
	if udpFile != nil {
		fd, err := extractFileFDNonblock(udpFile)
		if err != nil {
			return &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "unix", Message: "invalid udpFile in SendListenersUnix", Cause: err}
		}
		fds = append(fds, fd)
		tag |= 0x02
	}
	rights := syscall.UnixRights(fds...)
	n, oobn, err := unixConn.WriteMsgUnix([]byte{tag}, rights, nil)
	runtime.KeepAlive(tcpFile)
	runtime.KeepAlive(udpFile)
	if err != nil {
		return &UnifiedError{Code: ErrCodeBindFailed, Transport: "unix", Message: "SCM_RIGHTS WriteMsgUnix failed", Cause: err}
	}
	if n != 1 || oobn != len(rights) {
		return &UnifiedError{Code: ErrCodeBindFailed, Transport: "unix", Message: fmt.Sprintf("short SCM_RIGHTS write (n=%d oob=%d)", n, oobn)}
	}
	return nil
}

// RecvListenersUnix receives TCP and/or UDP listener file descriptors transmitted by
// SendListenersUnix over a connected Unix domain socket.
func RecvListenersUnix(unixConn *net.UnixConn) (tcpFile *os.File, udpFile *os.File, err error) {
	if unixConn == nil {
		return nil, nil, &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "unix", Message: "nil UnixConn in RecvListenersUnix"}
	}
	var payload [8]byte
	oob := make([]byte, syscall.CmsgSpace(2*4))
	n, oobn, _, _, err := unixConn.ReadMsgUnix(payload[:], oob)
	if err != nil {
		return nil, nil, &UnifiedError{Code: ErrCodeBindFailed, Transport: "unix", Message: "SCM_RIGHTS ReadMsgUnix failed", Cause: err}
	}
	if n < 1 || oobn == 0 {
		return nil, nil, &UnifiedError{Code: ErrCodeBindFailed, Transport: "unix", Message: "missing SCM_RIGHTS control payload"}
	}
	msgs, err := syscall.ParseSocketControlMessage(oob[:oobn])
	if err != nil {
		return nil, nil, &UnifiedError{Code: ErrCodeBindFailed, Transport: "unix", Message: "ParseSocketControlMessage failed", Cause: err}
	}
	var fds []int
	for _, m := range msgs {
		parsed, pErr := syscall.ParseUnixRights(&m)
		if pErr != nil {
			return nil, nil, &UnifiedError{Code: ErrCodeBindFailed, Transport: "unix", Message: "ParseUnixRights failed", Cause: pErr}
		}
		fds = append(fds, parsed...)
	}
	tag := payload[0]
	idx := 0
	if tag&0x01 != 0 {
		if idx >= len(fds) {
			return nil, nil, errors.New("unified: missing expected TCP FD in SCM_RIGHTS")
		}
		tcpFile = os.NewFile(uintptr(fds[idx]), "unified-inherited-tcp")
		idx++
	}
	if tag&0x02 != 0 {
		if idx >= len(fds) {
			if tcpFile != nil {
				_ = tcpFile.Close()
			}
			return nil, nil, errors.New("unified: missing expected UDP FD in SCM_RIGHTS")
		}
		udpFile = os.NewFile(uintptr(fds[idx]), "unified-inherited-udp")
		idx++
	}
	return tcpFile, udpFile, nil
}

func isOwnedDirectoryPlatform(dir string) bool {
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() {
		return false
	}
	if st.Mode().Perm()&0o002 != 0 {
		// World-writable shared directory (such as /tmp without owned subdir) is not exclusively owned.
		return false
	}
	raw, ok := st.Sys().(*syscall.Stat_t)
	if !ok || raw == nil {
		return false
	}
	return int(raw.Uid) == os.Geteuid()
}
