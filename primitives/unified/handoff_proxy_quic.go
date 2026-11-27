package unified

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
)

var (
	proxyV1Prefix = []byte("PROXY ")
	proxyV2Sig    = []byte{0x0D, 0x0A, 0x0D, 0x0A, 0x00, 0x0D, 0x0A, 0x51, 0x55, 0x49, 0x54, 0x0A}
)

// =============================================================================
// 1. Hitless Listener File-Descriptor Export & Inheritance
// =============================================================================

// ExportListenerFiles duplicates and returns the underlying OS file descriptors for the
// active TCP listener and UDP packet endpoint so a successor server or process can inherit
// the exact same bound TCP+UDP port for hitless zero-downtime upgrades.
// Callers own the returned *os.File handles and must Close them after passing or inheriting.
func (s *Server) ExportListenerFiles() (tcpFile *os.File, udpFile *os.File, err error) {
	s.mu.RLock()
	tcpLn := s.tcpLn
	udpPC := s.udpPC
	s.mu.RUnlock()

	if tcpLn == nil && udpPC == nil {
		return nil, nil, &UnifiedError{
			Code:    ErrCodeInvalidConfig,
			Message: "ExportListenerFiles called before Server listeners are bound",
		}
	}

	if tcpLn != nil {
		if dupFile, handled, dupErr := dupSocketFileNonblockPlatform(tcpLn, "unified-exported-tcp"); handled {
			if dupErr != nil {
				return nil, nil, &UnifiedError{
					Code:      ErrCodeBindFailed,
					Transport: "tcp",
					Message:   "failed duplicating TCP listener file descriptor",
					Cause:     dupErr,
				}
			}
			tcpFile = dupFile
		} else {
			filer, ok := tcpLn.(interface{ File() (*os.File, error) })
			if !ok {
				return nil, nil, &UnifiedError{
					Code:      ErrCodeInvalidConfig,
					Transport: "tcp",
					Message:   fmt.Sprintf("TCP listener %T does not support File() export", tcpLn),
				}
			}
			tcpFile, err = filer.File()
			if err != nil {
				return nil, nil, &UnifiedError{
					Code:      ErrCodeBindFailed,
					Transport: "tcp",
					Message:   "failed duplicating TCP listener file descriptor",
					Cause:     err,
				}
			}
			ensureNonblockFilePlatform(tcpFile)
		}
	}

	if udpPC != nil {
		if dupFile, handled, dupErr := dupSocketFileNonblockPlatform(udpPC, "unified-exported-udp"); handled {
			if dupErr != nil {
				if tcpFile != nil {
					_ = tcpFile.Close()
				}
				return nil, nil, &UnifiedError{
					Code:      ErrCodeBindFailed,
					Transport: "udp",
					Message:   "failed duplicating UDP socket file descriptor",
					Cause:     dupErr,
				}
			}
			udpFile = dupFile
		} else {
			filer, ok := udpPC.(interface{ File() (*os.File, error) })
			if !ok {
				if tcpFile != nil {
					_ = tcpFile.Close()
				}
				return nil, nil, &UnifiedError{
					Code:      ErrCodeInvalidConfig,
					Transport: "udp",
					Message:   fmt.Sprintf("UDP PacketConn %T does not support File() export", udpPC),
				}
			}
			udpFile, err = filer.File()
			if err != nil {
				if tcpFile != nil {
					_ = tcpFile.Close()
				}
				return nil, nil, &UnifiedError{
					Code:      ErrCodeBindFailed,
					Transport: "udp",
					Message:   "failed duplicating UDP socket file descriptor",
					Cause:     err,
				}
			}
			ensureNonblockFilePlatform(udpFile)
		}
	}

	return tcpFile, udpFile, nil
}

// StartInheritedFiles reconstructs net.Listener and net.PacketConn from inherited OS file
// descriptors (such as ExtraFiles or Unix SCM_RIGHTS sockets), starts all enabled unified
// protocol engines in the background, and returns once Ready().
func (s *Server) StartInheritedFiles(ctx context.Context, tcpFile, udpFile *os.File, ownSockets bool) error {
	if s.closed.Load() || s.draining.Load() {
		return ErrServerClosed
	}
	if !s.started.CompareAndSwap(false, true) {
		return ErrAlreadyRunning
	}

	var (
		tcpLn net.Listener
		udpPC net.PacketConn
		err   error
	)
	if tcpFile != nil {
		tcpLn, err = net.FileListener(tcpFile)
		if err != nil {
			s.started.Store(false)
			return &UnifiedError{Code: ErrCodeBindFailed, Transport: "tcp", Message: "net.FileListener failed on inherited FD", Cause: err}
		}
	}
	if udpFile != nil {
		udpPC, err = net.FilePacketConn(udpFile)
		if err != nil {
			if tcpLn != nil {
				_ = tcpLn.Close()
			}
			s.started.Store(false)
			return &UnifiedError{Code: ErrCodeBindFailed, Transport: "udp", Message: "net.FilePacketConn failed on inherited FD", Cause: err}
		}
	}

	s.mu.RLock()
	needTCP := s.needsTCPLocked()
	needUDP := s.needsUDPLocked()
	s.mu.RUnlock()

	if (needTCP && tcpLn == nil) || (needUDP && udpPC == nil) {
		if tcpLn != nil {
			_ = tcpLn.Close()
		}
		if udpPC != nil {
			_ = udpPC.Close()
		}
		s.started.Store(false)
		return &UnifiedError{Code: ErrCodeInvalidConfig, Message: "inherited listener files missing required TCP or UDP descriptor"}
	}

	var resolvedAddr string
	var resolvedPort int
	if tcpLn != nil && udpPC != nil {
		tp := extractPort(tcpLn.Addr())
		up := extractPort(udpPC.LocalAddr())
		if tp != up {
			_ = tcpLn.Close()
			_ = udpPC.Close()
			s.started.Store(false)
			return &UnifiedError{
				Code:      ErrCodePortMismatch,
				Transport: "tcp+udp",
				Message:   fmt.Sprintf("inherited TCP port (%d) != inherited UDP port (%d)", tp, up),
			}
		}
		resolvedAddr = tcpLn.Addr().String()
		resolvedPort = tp
	} else if tcpLn != nil {
		resolvedAddr = tcpLn.Addr().String()
		resolvedPort = extractPort(tcpLn.Addr())
	} else if udpPC != nil {
		resolvedAddr = udpPC.LocalAddr().String()
		resolvedPort = extractPort(udpPC.LocalAddr())
	}

	if err := s.prepareRuntimeLocked(); err != nil {
		if ownSockets {
			if tcpLn != nil {
				_ = tcpLn.Close()
			}
			if udpPC != nil {
				_ = udpPC.Close()
			}
		}
		s.started.Store(false)
		return err
	}
	return s.startWithEndpoints(ctx, tcpLn, udpPC, ownSockets, resolvedAddr, resolvedPort)
}

// ServeInheritedFiles starts the Server from inherited listener files and blocks until ctx
// expires or Shutdown completes.
func (s *Server) ServeInheritedFiles(ctx context.Context, tcpFile, udpFile *os.File, ownSockets bool) error {
	if err := s.StartInheritedFiles(ctx, tcpFile, udpFile, ownSockets); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), s.cfg.ShutdownTimeout)
		defer cancel()
		return s.Shutdown(shutCtx)
	case <-s.serveDoneCh:
		return nil
	}
}

// =============================================================================
// 2. Trusted PROXY Protocol v1 & v2 Unwrapping + Wire Encoders
// =============================================================================

type proxyAddrConn struct {
	net.Conn
	remote net.Addr
	local  net.Addr
}

func (p *proxyAddrConn) RemoteAddr() net.Addr {
	if p.remote != nil {
		return p.remote
	}
	return p.Conn.RemoteAddr()
}

func (p *proxyAddrConn) LocalAddr() net.Addr {
	if p.local != nil {
		return p.local
	}
	return p.Conn.LocalAddr()
}

func (p *proxyAddrConn) Unwrap() net.Conn { return p.Conn }

func (p *proxyAddrConn) CloseWrite() error {
	if cw, ok := p.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	if uw, ok := p.Conn.(interface{ Unwrap() net.Conn }); ok {
		if cw, ok2 := uw.Unwrap().(interface{ CloseWrite() error }); ok2 {
			return cw.CloseWrite()
		}
	}
	return errors.New("unified: underlying connection does not support CloseWrite")
}

func (p *proxyAddrConn) CloseRead() error {
	if cr, ok := p.Conn.(interface{ CloseRead() error }); ok {
		return cr.CloseRead()
	}
	if uw, ok := p.Conn.(interface{ Unwrap() net.Conn }); ok {
		if cr, ok2 := uw.Unwrap().(interface{ CloseRead() error }); ok2 {
			return cr.CloseRead()
		}
	}
	return errors.New("unified: underlying connection does not support CloseRead")
}

func (p *proxyAddrConn) TLSConnectionState() (tls.ConnectionState, bool) {
	if tp, ok := p.Conn.(interface{ TLSConnectionState() (tls.ConnectionState, bool) }); ok {
		return tp.TLSConnectionState()
	}
	return tls.ConnectionState{}, false
}

func (s *Server) compileTrustedProxyCIDRs() {
	for _, raw := range s.cfg.ProxyProtocol.TrustedCIDRs {
		clean := strings.TrimSpace(raw)
		if clean == "" {
			continue
		}
		if _, cidr, err := net.ParseCIDR(clean); err == nil && cidr != nil {
			s.trustedProxyNets = append(s.trustedProxyNets, cidr)
		} else if ip := net.ParseIP(clean); ip != nil {
			s.trustedProxyIPs = append(s.trustedProxyIPs, ip)
		}
	}
}

func (s *Server) isTrustedProxyPeer(addr net.Addr) bool {
	if addr == nil {
		return false
	}
	host := addr.String()
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	if ip == nil {
		return false
	}
	for _, allowed := range s.trustedProxyIPs {
		if allowed.Equal(ip) {
			return true
		}
	}
	for _, cidr := range s.trustedProxyNets {
		if cidr.Contains(ip) {
			return true
		}
	}
	return false
}

func (s *Server) unwrapProxyProtocol(rawConn net.Conn, remoteAddr string) (net.Conn, string, error) {
	timeout := s.cfg.ProxyProtocol.HeaderTimeout
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	trusted := s.isTrustedProxyPeer(rawConn.RemoteAddr())

	if !trusted {
		if !s.cfg.ProxyProtocol.AllowDirectUntrusted {
			s.metrics.ProxyRejectedConns.Add(1)
			s.emitDiagnostic(DiagnosticEvent{
				Type:       EventSecurityRejected,
				Transport:  "tcp",
				RemoteAddr: remoteAddr,
				ErrorCode:  ErrCodeUntrustedProxyProtocol,
				Error:      ErrUntrustedProxyProtocol.Error(),
			})
			return nil, "", ErrUntrustedProxyProtocol
		}
		// Direct untrusted connections are allowed ONLY if they do NOT forge a PROXY v1/v2 header.
		_ = rawConn.SetReadDeadline(time.Now().Add(timeout))
		defer func() { _ = rawConn.SetReadDeadline(time.Time{}) }()

		buf := make([]byte, 0, 12)
		var one [12]byte
		for len(buf) < 12 {
			n, err := rawConn.Read(one[:12-len(buf)])
			if n > 0 {
				buf = append(buf, one[:n]...)
				couldBeV1 := len(buf) <= len(proxyV1Prefix) && bytes.Equal(buf, proxyV1Prefix[:len(buf)]) ||
					(len(buf) > len(proxyV1Prefix) && bytes.HasPrefix(buf, proxyV1Prefix))
				couldBeV2 := bytes.Equal(buf, proxyV2Sig[:len(buf)])
				if (len(buf) >= len(proxyV1Prefix) && bytes.HasPrefix(buf, proxyV1Prefix)) ||
					(len(buf) == len(proxyV2Sig) && bytes.Equal(buf, proxyV2Sig)) {
					s.metrics.ProxyRejectedConns.Add(1)
					s.emitDiagnostic(DiagnosticEvent{
						Type:       EventSecurityRejected,
						Transport:  "tcp",
						RemoteAddr: remoteAddr,
						ErrorCode:  ErrCodeUntrustedProxyProtocol,
						Error:      "forged PROXY header from untrusted peer rejected",
					})
					return nil, "", ErrUntrustedProxyProtocol
				}
				if !couldBeV1 && !couldBeV2 {
					return NewPrebufferedConn(rawConn, buf, nil, ""), remoteAddr, nil
				}
			}
			if err != nil {
				// Return buffered bytes to normal classifier (e.g. ServerFirst or short prefix).
				return NewPrebufferedConn(rawConn, buf, nil, ""), remoteAddr, nil
			}
		}
		return NewPrebufferedConn(rawConn, buf, nil, ""), remoteAddr, nil
	}

	// Trusted load-balancer peer: parse PROXY v1 or PROXY v2 header deterministically.
	_ = rawConn.SetReadDeadline(time.Now().Add(timeout))
	defer func() { _ = rawConn.SetReadDeadline(time.Time{}) }()

	const maxProxyHeaderRead = 536
	buf := make([]byte, 0, 128)
	var scratch [64]byte

	for len(buf) < maxProxyHeaderRead {
		n, err := rawConn.Read(scratch[:])
		if n > 0 {
			buf = append(buf, scratch[:n]...)
			// Check PROXY v1 ("PROXY ...\r\n", max 107 bytes per spec)
			if len(buf) >= len(proxyV1Prefix) && bytes.HasPrefix(buf, proxyV1Prefix) {
				idx := bytes.Index(buf, []byte("\r\n"))
				if idx >= 0 {
					if idx+2 > 108 {
						return s.rejectMalformedProxy(remoteAddr, "PROXY v1 header exceeds 107-byte limit")
					}
					srcAddr, dstAddr, parseErr := parseProxyV1Line(string(buf[:idx]))
					if parseErr != nil {
						return s.rejectMalformedProxy(remoteAddr, parseErr.Error())
					}
					rem := buf[idx+2:]
					wrapped := &proxyAddrConn{
						Conn:   NewPrebufferedConn(rawConn, rem, nil, ""),
						remote: srcAddr,
						local:  dstAddr,
					}
					s.metrics.ProxyAcceptedConns.Add(1)
					resolved := remoteAddr
					if srcAddr != nil {
						resolved = srcAddr.String()
					}
					return wrapped, resolved, nil
				}
				if len(buf) > 108 {
					return s.rejectMalformedProxy(remoteAddr, "PROXY v1 line missing CRLF within 108 bytes")
				}
			} else if len(buf) >= 12 && bytes.HasPrefix(buf, proxyV2Sig) {
				if len(buf) >= 16 {
					verCmd := buf[12]
					famProto := buf[13]
					addrLen := int(binary.BigEndian.Uint16(buf[14:16]))
					if verCmd>>4 != 0x02 {
						return s.rejectMalformedProxy(remoteAddr, "unsupported PROXY v2 version nibble")
					}
					if 16+addrLen > maxProxyHeaderRead {
						return s.rejectMalformedProxy(remoteAddr, "PROXY v2 payload exceeds bound")
					}
					if len(buf) >= 16+addrLen {
						srcAddr, dstAddr, parseErr := parseProxyV2Payload(verCmd&0x0F, famProto, buf[16:16+addrLen])
						if parseErr != nil {
							return s.rejectMalformedProxy(remoteAddr, parseErr.Error())
						}
						rem := buf[16+addrLen:]
						wrapped := &proxyAddrConn{
							Conn:   NewPrebufferedConn(rawConn, rem, nil, ""),
							remote: srcAddr,
							local:  dstAddr,
						}
						s.metrics.ProxyAcceptedConns.Add(1)
						resolved := remoteAddr
						if srcAddr != nil {
							resolved = srcAddr.String()
						}
						return wrapped, resolved, nil
					}
				}
			} else if len(buf) >= 12 ||
				(!bytes.Equal(buf, proxyV1Prefix[:minInt(len(buf), len(proxyV1Prefix))]) &&
					!bytes.Equal(buf, proxyV2Sig[:minInt(len(buf), len(proxyV2Sig))])) {
				return s.rejectMalformedProxy(remoteAddr, "missing expected PROXY v1/v2 signature from trusted proxy")
			}
		}
		if err != nil {
			return s.rejectMalformedProxy(remoteAddr, err.Error())
		}
	}
	return s.rejectMalformedProxy(remoteAddr, "PROXY header read limit exceeded")
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func (s *Server) rejectMalformedProxy(remoteAddr, detail string) (net.Conn, string, error) {
	s.metrics.ProxyRejectedConns.Add(1)
	s.emitDiagnostic(DiagnosticEvent{
		Type:       EventSecurityRejected,
		Transport:  "tcp",
		RemoteAddr: remoteAddr,
		ErrorCode:  ErrCodeMalformedProxyProtocol,
		Error:      detail,
	})
	return nil, "", &UnifiedError{
		Code:      ErrCodeMalformedProxyProtocol,
		Transport: "tcp",
		Message:   detail,
	}
}

func parseProxyV1Line(line string) (net.Addr, net.Addr, error) {
	parts := strings.Split(line, " ")
	if len(parts) < 2 || parts[0] != "PROXY" {
		return nil, nil, errors.New("invalid PROXY v1 prefix")
	}
	if parts[1] == "UNKNOWN" {
		return nil, nil, nil
	}
	if len(parts) != 6 {
		return nil, nil, errors.New("PROXY v1 requires 6 fields")
	}
	proto := parts[1]
	srcIP := net.ParseIP(parts[2])
	dstIP := net.ParseIP(parts[3])
	srcPort, err1 := strconv.Atoi(parts[4])
	dstPort, err2 := strconv.Atoi(parts[5])
	if srcIP == nil || dstIP == nil || err1 != nil || err2 != nil || srcPort < 0 || srcPort > 65535 || dstPort < 0 || dstPort > 65535 {
		return nil, nil, errors.New("invalid PROXY v1 IP or port")
	}
	switch proto {
	case "TCP4":
		if srcIP.To4() == nil || dstIP.To4() == nil {
			return nil, nil, errors.New("PROXY TCP4 requires IPv4 addresses")
		}
	case "TCP6":
		if srcIP.To16() == nil || dstIP.To16() == nil {
			return nil, nil, errors.New("PROXY TCP6 requires IPv6 addresses")
		}
	default:
		return nil, nil, fmt.Errorf("unsupported PROXY v1 family %q", proto)
	}
	return &net.TCPAddr{IP: srcIP, Port: srcPort}, &net.TCPAddr{IP: dstIP, Port: dstPort}, nil
}

func parseProxyV2Payload(cmd, famProto byte, payload []byte) (net.Addr, net.Addr, error) {
	switch cmd {
	case 0x00: // LOCAL (health check from load balancer itself)
		return nil, nil, nil
	case 0x01: // PROXY
	default:
		return nil, nil, fmt.Errorf("unsupported PROXY v2 command 0x%02x", cmd)
	}
	fam := famProto >> 4
	switch fam {
	case 0x00: // AF_UNSPEC
		return nil, nil, nil
	case 0x01: // AF_INET (12 bytes: 4 src + 4 dst + 2 sport + 2 dport, optional TLVs follow)
		if len(payload) < 12 {
			return nil, nil, io.ErrUnexpectedEOF
		}
		srcIP := net.IP(append([]byte(nil), payload[0:4]...))
		dstIP := net.IP(append([]byte(nil), payload[4:8]...))
		sport := int(binary.BigEndian.Uint16(payload[8:10]))
		dport := int(binary.BigEndian.Uint16(payload[10:12]))
		return &net.TCPAddr{IP: srcIP, Port: sport}, &net.TCPAddr{IP: dstIP, Port: dport}, nil
	case 0x02: // AF_INET6 (36 bytes: 16 src + 16 dst + 2 sport + 2 dport, optional TLVs follow)
		if len(payload) < 36 {
			return nil, nil, io.ErrUnexpectedEOF
		}
		srcIP := net.IP(append([]byte(nil), payload[0:16]...))
		dstIP := net.IP(append([]byte(nil), payload[16:32]...))
		sport := int(binary.BigEndian.Uint16(payload[32:34]))
		dport := int(binary.BigEndian.Uint16(payload[34:36]))
		return &net.TCPAddr{IP: srcIP, Port: sport}, &net.TCPAddr{IP: dstIP, Port: dport}, nil
	default:
		return nil, nil, fmt.Errorf("unsupported PROXY v2 address family 0x%x", fam)
	}
}

// EncodeProxyV1Header formats a standard ASCII PROXY protocol v1 header for TCP4 or TCP6.
func EncodeProxyV1Header(src, dst *net.TCPAddr) ([]byte, error) {
	if src == nil || dst == nil {
		return []byte("PROXY UNKNOWN\r\n"), nil
	}
	if s4, d4 := src.IP.To4(), dst.IP.To4(); s4 != nil && d4 != nil {
		return []byte(fmt.Sprintf("PROXY TCP4 %s %s %d %d\r\n", s4.String(), d4.String(), src.Port, dst.Port)), nil
	}
	s16, d16 := src.IP.To16(), dst.IP.To16()
	if s16 == nil || d16 == nil {
		return nil, errors.New("unified: invalid TCPAddr IP in EncodeProxyV1Header")
	}
	return []byte(fmt.Sprintf("PROXY TCP6 %s %s %d %d\r\n", s16.String(), d16.String(), src.Port, dst.Port)), nil
}

// EncodeProxyV2Header formats a binary PROXY protocol v2 header for TCP over IPv4 or IPv6.
func EncodeProxyV2Header(src, dst *net.TCPAddr) ([]byte, error) {
	if src == nil || dst == nil {
		out := make([]byte, 16)
		copy(out[0:12], proxyV2Sig)
		out[12] = 0x20 // v2 + LOCAL
		out[13] = 0x00 // AF_UNSPEC
		return out, nil
	}
	if s4, d4 := src.IP.To4(), dst.IP.To4(); s4 != nil && d4 != nil {
		out := make([]byte, 16+12)
		copy(out[0:12], proxyV2Sig)
		out[12] = 0x21 // v2 + PROXY
		out[13] = 0x11 // AF_INET + STREAM
		binary.BigEndian.PutUint16(out[14:16], 12)
		copy(out[16:20], s4)
		copy(out[20:24], d4)
		binary.BigEndian.PutUint16(out[24:26], uint16(src.Port))
		binary.BigEndian.PutUint16(out[26:28], uint16(dst.Port))
		return out, nil
	}
	s16, d16 := src.IP.To16(), dst.IP.To16()
	if s16 == nil || d16 == nil {
		return nil, errors.New("unified: invalid TCPAddr IP in EncodeProxyV2Header")
	}
	out := make([]byte, 16+36)
	copy(out[0:12], proxyV2Sig)
	out[12] = 0x21 // v2 + PROXY
	out[13] = 0x21 // AF_INET6 + STREAM
	binary.BigEndian.PutUint16(out[14:16], 36)
	copy(out[16:32], s16)
	copy(out[32:48], d16)
	binary.BigEndian.PutUint16(out[48:50], uint16(src.Port))
	binary.BigEndian.PutUint16(out[50:52], uint16(dst.Port))
	return out, nil
}

// =============================================================================
// 3. Shared-UDP-Port QUIC Datagram Demultiplexing
// =============================================================================

// QUICPacketMatcher deterministically identifies RawGo-QUIC wire packets (type 0x01..0x04,
// length >= 42 bytes) and IETF RFC 9000 QUIC Long Header packets (Header Form=1 + Fixed Bit=1,
// 0xC0..0xFF, length >= 20 bytes) without colliding with RawGo UDP Envelope v1 ('RU\x01' = 0x52 0x55 0x01)
// or printable ASCII custom UDP prefixes (0x20..0x7E).
func QUICPacketMatcher(packet []byte) bool {
	if len(packet) == 0 {
		return false
	}
	b0 := packet[0]
	// RawGo-QUIC (primitives/quic) AEAD wire frame: [Type 0x01..0x04][ConnID:8][PktNum:8][Nonce:8][Cipher+Tag:>=17]
	if b0 >= 0x01 && b0 <= 0x04 && len(packet) >= 42 {
		return true
	}
	// IETF RFC 9000 QUIC Long Header: bit 7 (Header Form = 1) and bit 6 (Fixed Bit = 1) set -> 0xC0..0xFF
	if (b0&0xC0) == 0xC0 && len(packet) >= 20 {
		return true
	}
	return false
}

// RegisterQUICService mounts a QUIC datagram handler onto the shared unified UDP port
// alongside RawGo UDP Envelope v1 and any other non-overlapping custom UDP services.
func (s *Server) RegisterQUICService(
	handler func(ctx context.Context, pc net.PacketConn, remoteAddr net.Addr, packet []byte) error,
	maxInFlight int,
) error {
	if handler == nil {
		return &UnifiedError{Code: ErrCodeInvalidConfig, Transport: "udp", Message: "RegisterQUICService requires a non-nil handler"}
	}
	return s.RegisterUDPService(UDPService{
		Name:        "quic",
		Matcher:     QUICPacketMatcher,
		MaxInFlight: maxInFlight,
		Handler: func(ctx context.Context, pc net.PacketConn, remoteAddr net.Addr, packet []byte) error {
			s.metrics.QUICPacketsHandled.Add(1)
			return handler(ctx, pc, remoteAddr, packet)
		},
	})
}
