package mysql

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/tls"
	"encoding/binary"
	"fmt"
	"strings"
)

// MySQL Protocol v10 capability & server status flags
const (
	clientLongPassword              uint32 = 1 << 0
	clientFoundRows                 uint32 = 1 << 1
	clientLongFlag                  uint32 = 1 << 2
	clientConnectWithDB             uint32 = 1 << 3
	clientProtocol41                uint32 = 1 << 9
	clientSSL                       uint32 = 1 << 11
	clientTransactions              uint32 = 1 << 13
	clientSecureConnection          uint32 = 1 << 15
	clientMultiResults              uint32 = 1 << 17
	clientPSMultiResults            uint32 = 1 << 18
	clientPluginAuth                uint32 = 1 << 19
	clientPluginAuthLenEncClientDat uint32 = 1 << 21

	serverStatusInTrans     uint16 = 0x0001
	serverMoreResultsExists uint16 = 0x0008
	charsetUTF8MB4GeneralCI byte   = 45
)

func (c *mysqlConn) performHandshake(ctx context.Context) error {
	// 1. Read Server Initial Handshake Packet (Protocol v10)
	pkt, err := c.readPacket()
	if err != nil {
		return err
	}
	if len(pkt) == 0 {
		return newDriverError("protocol", 0, "08S01", false, "empty initial server greeting", nil)
	}
	if pkt[0] == 0xff {
		return parseERRPacket(pkt, "connect")
	}
	if pkt[0] != 10 {
		return newDriverError("protocol", 0, "08S01", false, fmt.Sprintf("unsupported MySQL wire protocol version %d (expected v10)", pkt[0]), nil)
	}

	pos := 1
	verEnd := bytes.IndexByte(pkt[pos:], 0)
	if verEnd < 0 {
		return newDriverError("protocol", 0, "08S01", false, "malformed server version string in greeting", nil)
	}
	c.serverVersion = string(pkt[pos : pos+verEnd])
	c.isMariaDB = strings.Contains(strings.ToLower(c.serverVersion), "mariadb")
	pos += verEnd + 1

	if pos+13 > len(pkt) {
		return newDriverError("protocol", 0, "08S01", false, "truncated handshake v10 header", nil)
	}
	c.connectionID = binary.LittleEndian.Uint32(pkt[pos : pos+4])
	pos += 4

	scramble := make([]byte, 8, 20)
	copy(scramble, pkt[pos:pos+8])
	pos += 8

	// Skip 1-byte filler
	pos++

	capLower := binary.LittleEndian.Uint16(pkt[pos : pos+2])
	pos += 2
	serverCaps := uint32(capLower)
	pluginName := "mysql_native_password"

	if pos < len(pkt) {
		if pos+15 > len(pkt) {
			return newDriverError("protocol", 0, "08S01", false, "truncated extended handshake v10 fields", nil)
		}
		_ = pkt[pos] // server default charset
		pos++
		c.statusFlags = binary.LittleEndian.Uint16(pkt[pos : pos+2])
		pos += 2
		capUpper := binary.LittleEndian.Uint16(pkt[pos : pos+2])
		pos += 2
		serverCaps |= uint32(capUpper) << 16

		authDataLen := int(pkt[pos])
		pos++
		pos += 10 // 10 reserved bytes

		if serverCaps&clientSecureConnection != 0 {
			readLen := max(13, authDataLen-8)
			if pos+readLen > len(pkt) {
				readLen = len(pkt) - pos
			}
			part2 := pkt[pos : pos+readLen]
			pos += readLen
			part2 = bytes.TrimRight(part2, "\x00")
			scramble = append(scramble, part2...)
		}
		if serverCaps&clientPluginAuth != 0 && pos < len(pkt) {
			end := bytes.IndexByte(pkt[pos:], 0)
			if end >= 0 {
				pluginName = string(pkt[pos : pos+end])
			} else {
				pluginName = string(pkt[pos:])
			}
		}
	}

	if serverCaps&clientProtocol41 == 0 {
		return newDriverError("protocol", 0, "08S01", false, "server does not support CLIENT_PROTOCOL_41", nil)
	}

	clientFlags := clientLongPassword |
		clientLongFlag |
		clientProtocol41 |
		clientTransactions |
		clientSecureConnection |
		clientMultiResults |
		clientPSMultiResults |
		clientPluginAuth |
		clientPluginAuthLenEncClientDat

	if c.cfg.Database != "" {
		clientFlags |= clientConnectWithDB
	}

	// 2. Optional TLS Upgrade (NEVER silently downgrading if TLS was requested!)
	if c.cfg.TLSMode != TLSModeDisable {
		if serverCaps&clientSSL == 0 {
			return newDriverError("tls", 0, "08004", false,
				fmt.Sprintf("TLS mode %q requested, but server does not advertise CLIENT_SSL; refusing downgrade", c.cfg.TLSMode), nil)
		}
		tlsCfg, err := c.cfg.buildTLSConfig()
		if err != nil {
			return err
		}
		clientFlags |= clientSSL

		var sslReq [32]byte
		binary.LittleEndian.PutUint32(sslReq[0:4], clientFlags)
		binary.LittleEndian.PutUint32(sslReq[4:8], uint32(c.cfg.MaxPacketBytes))
		sslReq[8] = charsetUTF8MB4GeneralCI
		if err := c.writePacket(sslReq[:]); err != nil {
			return err
		}

		tlsConn := tls.Client(c.netConn, tlsCfg)
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			return newDriverError("tls", 0, "08006", false, "TLS handshake failed", err)
		}
		c.netConn = tlsConn
		c.isTLS = true
		c.resetBufferedReader()
	}

	// 3. Compute initial authentication response & send HandshakeResponse41
	clientPlugin, authResp, err := computeInitialAuth(pluginName, c.cfg.Password, scramble)
	if err != nil {
		return err
	}

	var resp bytes.Buffer
	var hdr32 [32]byte
	binary.LittleEndian.PutUint32(hdr32[0:4], clientFlags)
	binary.LittleEndian.PutUint32(hdr32[4:8], uint32(c.cfg.MaxPacketBytes))
	hdr32[8] = charsetUTF8MB4GeneralCI
	resp.Write(hdr32[:])
	resp.WriteString(c.cfg.User)
	resp.WriteByte(0)

	var lenEncBuf []byte
	lenEncBuf = appendLenEncInt(lenEncBuf, uint64(len(authResp)))
	resp.Write(lenEncBuf)
	resp.Write(authResp)

	if c.cfg.Database != "" {
		resp.WriteString(c.cfg.Database)
		resp.WriteByte(0)
	}
	resp.WriteString(clientPlugin)
	resp.WriteByte(0)

	if err := c.writePacket(resp.Bytes()); err != nil {
		return err
	}

	// 4. Process Authentication Continuation / AuthSwitchRequest / caching_sha2_password Full Auth
	activePlugin := clientPlugin
	activeScramble := scramble
	for {
		authPkt, err := c.readPacket()
		if err != nil {
			return err
		}
		if len(authPkt) == 0 {
			return newDriverError("auth", 0, "28000", false, "empty packet during authentication", nil)
		}

		switch authPkt[0] {
		case 0x00: // OK_Packet
			ok, err := parseOKPacket(authPkt)
			if err != nil {
				return newDriverError("protocol", 0, "08S01", false, "invalid OK_Packet after authentication", err)
			}
			c.statusFlags = ok.statusFlags
			return nil

		case 0xff: // ERR_Packet
			return parseERRPacket(authPkt, "auth")

		case 0xfe: // AuthSwitchRequest
			if len(authPkt) == 1 {
				return newDriverError("auth", 0, "28000", false,
					"server requested insecure legacy MySQL 4.0 old_password authentication; rejected", nil)
			}
			end := bytes.IndexByte(authPkt[1:], 0)
			if end < 0 {
				return newDriverError("protocol", 0, "08S01", false, "malformed AuthSwitchRequest packet", nil)
			}
			activePlugin = string(authPkt[1 : 1+end])
			newScramble := authPkt[1+end+1:]
			// Strip trailing NUL byte on scramble when present (MySQL/MariaDB terminate scramble with 0x00)
			if len(newScramble) > 0 && newScramble[len(newScramble)-1] == 0 {
				newScramble = newScramble[:len(newScramble)-1]
			}
			activeScramble = newScramble

			switchResp, err := computePluginSwitchResponse(activePlugin, c.cfg.Password, activeScramble)
			if err != nil {
				return err
			}
			if err := c.writePacket(switchResp); err != nil {
				return err
			}

		case 0x01: // AuthMoreData
			if activePlugin == "caching_sha2_password" {
				if err := c.handleCachingSHA2MoreData(authPkt[1:], activeScramble); err != nil {
					return err
				}
			} else {
				return newDriverError("auth", 0, "28000", false,
					fmt.Sprintf("unexpected AuthMoreData packet for auth plugin %q", activePlugin), nil)
			}

		default:
			return newDriverError("protocol", 0, "08S01", false,
				fmt.Sprintf("unexpected packet header 0x%02x during authentication", authPkt[0]), nil)
		}
	}
}

func computeInitialAuth(serverPlugin, password string, scramble []byte) (string, []byte, error) {
	switch serverPlugin {
	case "caching_sha2_password":
		if password == "" {
			return "caching_sha2_password", nil, nil
		}
		if len(scramble) < 20 {
			return "", nil, newDriverError("protocol", 0, "08S01", false, "short caching_sha2_password scramble", nil)
		}
		return "caching_sha2_password", cachingSHA2Hash(password, scramble[:20]), nil

	case "mysql_native_password", "":
		if password == "" {
			return "mysql_native_password", nil, nil
		}
		if len(scramble) < 20 {
			return "", nil, newDriverError("protocol", 0, "08S01", false, "short mysql_native_password scramble", nil)
		}
		return "mysql_native_password", nativePasswordHash(password, scramble[:20]), nil

	case "mysql_old_password", "mysql_clear_password":
		return "", nil, newDriverError("unsupported", 0, "0A000", false,
			fmt.Sprintf("insecure/unsupported MySQL authentication plugin %q rejected", serverPlugin), nil)

	default:
		// Advertise mysql_native_password initially so MariaDB unix_socket / mysql_native_password
		// or MySQL AuthSwitchRequest can either succeed (for empty/socket auth) or negotiate cleanly.
		if password == "" {
			return serverPlugin, nil, nil
		}
		if len(scramble) >= 20 {
			return "mysql_native_password", nativePasswordHash(password, scramble[:20]), nil
		}
		return "mysql_native_password", nil, nil
	}
}

func computePluginSwitchResponse(plugin, password string, scramble []byte) ([]byte, error) {
	switch plugin {
	case "mysql_native_password":
		if password == "" {
			return []byte{}, nil
		}
		if len(scramble) < 20 {
			return nil, newDriverError("protocol", 0, "08S01", false, "short scramble in AuthSwitchRequest for mysql_native_password", nil)
		}
		return nativePasswordHash(password, scramble[:20]), nil

	case "caching_sha2_password":
		if password == "" {
			return []byte{}, nil
		}
		if len(scramble) < 20 {
			return nil, newDriverError("protocol", 0, "08S01", false, "short scramble in AuthSwitchRequest for caching_sha2_password", nil)
		}
		return cachingSHA2Hash(password, scramble[:20]), nil

	default:
		return nil, newDriverError("unsupported", 0, "0A000", false,
			fmt.Sprintf("unsupported MySQL/MariaDB authentication plugin %q (supported: caching_sha2_password, mysql_native_password)", plugin), nil)
	}
}

func (c *mysqlConn) handleCachingSHA2MoreData(data []byte, scramble []byte) error {
	if len(data) == 1 && data[0] == 0x03 {
		// Fast authentication cache hit! Next packet in outer loop will be OK_Packet (0x00).
		return nil
	}
	if len(data) != 1 || data[0] != 0x04 {
		return newDriverError("auth", 0, "28000", false, "unexpected caching_sha2_password AuthMoreData status", nil)
	}

	// Full authentication required (0x04):
	// Case 1: Connection is encrypted via TLS -> send NUL-terminated password inside TLS tunnel.
	if c.isTLS {
		payload := make([]byte, len(c.cfg.Password)+1)
		copy(payload, c.cfg.Password)
		return c.writePacket(payload)
	}

	// Case 2: Unencrypted connection -> NEVER transmit cleartext password!
	// Use pinned RSA public key or explicit AllowPublicKeyRetrieval.
	pubKey := c.cfg.ServerPubKey
	if pubKey == nil {
		if !c.cfg.AllowPublicKeyRetrieval {
			return newDriverError("auth", 0, "28000", false,
				"caching_sha2_password full authentication over non-TLS requires TLS, ServerPubKey, or AllowPublicKeyRetrieval=true", nil)
		}
		// Request server RSA public key (0x02)
		if err := c.writePacket([]byte{0x02}); err != nil {
			return err
		}
		keyPkt, err := c.readPacket()
		if err != nil {
			return err
		}
		if len(keyPkt) > 0 && keyPkt[0] == 0xff {
			return parseERRPacket(keyPkt, "auth")
		}
		if len(keyPkt) < 2 || keyPkt[0] != 0x01 {
			return newDriverError("protocol", 0, "08S01", false, "expected AuthMoreData RSA public key packet", nil)
		}
		parsedPub, err := parseRSAPublicKeyPEM(keyPkt[1:])
		if err != nil {
			return newDriverError("auth", 0, "28000", false, "failed parsing server RSA public key", err)
		}
		pubKey = parsedPub
	}

	encrypted, err := encryptCachingSHA2Password(pubKey, c.cfg.Password, scramble)
	if err != nil {
		return newDriverError("auth", 0, "28000", false, "RSA-OAEP password encryption failed", err)
	}
	return c.writePacket(encrypted)
}

// nativePasswordHash implements MySQL's `mysql_native_password` challenge-response:
// SHA1(password) XOR SHA1(scramble[0:20] || SHA1(SHA1(password))).
func nativePasswordHash(password string, scramble20 []byte) []byte {
	stage1 := sha1.Sum([]byte(password))
	stage2 := sha1.Sum(stage1[:])

	h := sha1.New()
	h.Write(scramble20[:20])
	h.Write(stage2[:])
	scrambleHash := h.Sum(nil)

	out := make([]byte, sha1.Size)
	for i := range out {
		out[i] = stage1[i] ^ scrambleHash[i]
	}
	return out
}

// cachingSHA2Hash implements MySQL 8.0/8.4's `caching_sha2_password` fast-auth scramble:
// XOR(SHA256(password), SHA256(SHA256(SHA256(password)) || scramble[0:20])).
func cachingSHA2Hash(password string, scramble20 []byte) []byte {
	stage1 := sha256.Sum256([]byte(password))
	stage2 := sha256.Sum256(stage1[:])

	h := sha256.New()
	h.Write(stage2[:])
	h.Write(scramble20[:20])
	scrambleHash := h.Sum(nil)

	out := make([]byte, sha256.Size)
	for i := range out {
		out[i] = stage1[i] ^ scrambleHash[i]
	}
	return out
}

// encryptCachingSHA2Password XORs (password + 0x00) with repeating scramble bytes and
// encrypts with RSA-OAEP-SHA1 per MySQL 8.0/8.4 specification.
func encryptCachingSHA2Password(pub *rsa.PublicKey, password string, scramble []byte) ([]byte, error) {
	if len(scramble) == 0 {
		return nil, fmt.Errorf("empty scramble for RSA password encryption")
	}
	plain := make([]byte, len(password)+1)
	copy(plain, password)
	plain[len(password)] = 0
	for i := range plain {
		plain[i] ^= scramble[i%len(scramble)]
	}
	return rsa.EncryptOAEP(sha1.New(), rand.Reader, pub, plain, nil)
}
