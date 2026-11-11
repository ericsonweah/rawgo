//go:build unix

package unified

import (
	"errors"
	"fmt"
	"net"
	"os"
	"syscall"
)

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
		fds = append(fds, int(tcpFile.Fd()))
		tag |= 0x01
	}
	if udpFile != nil {
		fds = append(fds, int(udpFile.Fd()))
		tag |= 0x02
	}
	rights := syscall.UnixRights(fds...)
	n, oobn, err := unixConn.WriteMsgUnix([]byte{tag}, rights, nil)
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
