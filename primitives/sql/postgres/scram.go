package postgres

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"strconv"
	"strings"
)

// ChannelBindingMode controls PostgreSQL SCRAM-SHA-256-PLUS TLS channel binding behavior.
type ChannelBindingMode string

const (
	// ChannelBindingPrefer (default) selects SCRAM-SHA-256-PLUS automatically when
	// connected over TLS and advertised by the server, falling back to SCRAM-SHA-256
	// when the server does not advertise SCRAM-SHA-256-PLUS or TLS is disabled.
	ChannelBindingPrefer ChannelBindingMode = "prefer"
	// ChannelBindingRequire enforces SCRAM-SHA-256-PLUS over TLS and fails closed if
	// TLS is inactive, the server omits SCRAM-SHA-256-PLUS, or another auth method is requested.
	ChannelBindingRequire ChannelBindingMode = "require"
	// ChannelBindingDisable uses SCRAM-SHA-256 without TLS channel binding even over TLS.
	ChannelBindingDisable ChannelBindingMode = "disable"
)

const (
	scramMechSHA256     = "SCRAM-SHA-256"
	scramMechSHA256Plus = "SCRAM-SHA-256-PLUS"

	minSCRAMIterations = 1
	maxSCRAMIterations = 1_000_000
	minSCRAMSaltBytes  = 4
	maxSCRAMSaltBytes  = 1024
)

// parseSASLMechanisms parses PostgreSQL's NUL-delimited SASL mechanism list from AuthenticationSASL (10).
func parseSASLMechanisms(mechBytes []byte) []string {
	var out []string
	pos := 0
	for pos < len(mechBytes) {
		end := bytes.IndexByte(mechBytes[pos:], 0)
		if end < 0 {
			tok := strings.TrimSpace(string(mechBytes[pos:]))
			if tok != "" {
				out = append(out, tok)
			}
			break
		}
		if end == 0 {
			pos++
			continue
		}
		tok := string(mechBytes[pos : pos+end])
		out = append(out, tok)
		pos += end + 1
	}
	return out
}

// tlsServerEndPointHash computes the RFC 5929 §4.1 tls-server-end-point digest of the leaf X.509 certificate.
//   - MD5, SHA-1, SHA-256, and Ed25519 signatures use SHA-256.
//   - SHA-384 signatures (RSA, ECDSA, RSA-PSS) use SHA-384.
//   - SHA-512 signatures (RSA, ECDSA, RSA-PSS) use SHA-512.
func tlsServerEndPointHash(leaf *x509.Certificate) ([]byte, error) {
	if leaf == nil || len(leaf.Raw) == 0 {
		return nil, newPGError("auth", "28000", false, "TLS connection state contains no server leaf certificate for SCRAM-SHA-256-PLUS", nil)
	}
	switch leaf.SignatureAlgorithm {
	case x509.SHA384WithRSA, x509.ECDSAWithSHA384, x509.SHA384WithRSAPSS:
		sum := sha512.Sum384(leaf.Raw)
		return sum[:], nil
	case x509.SHA512WithRSA, x509.ECDSAWithSHA512, x509.SHA512WithRSAPSS:
		sum := sha512.Sum512(leaf.Raw)
		return sum[:], nil
	case x509.MD2WithRSA, x509.MD5WithRSA,
		x509.SHA1WithRSA, x509.DSAWithSHA1, x509.ECDSAWithSHA1,
		x509.SHA256WithRSA, x509.DSAWithSHA256, x509.ECDSAWithSHA256, x509.SHA256WithRSAPSS,
		x509.PureEd25519:
		sum := sha256.Sum256(leaf.Raw)
		return sum[:], nil
	default:
		sum := sha256.Sum256(leaf.Raw)
		return sum[:], nil
	}
}

func (c *pgConn) extractTLSChannelBinding() ([]byte, error) {
	tlsConn, ok := c.netConn.(*tls.Conn)
	if !ok || !c.isTLS {
		return nil, newPGError("auth", "28000", false, "SCRAM-SHA-256-PLUS requires an active TLS connection", nil)
	}
	cs := tlsConn.ConnectionState()
	if len(cs.PeerCertificates) == 0 {
		return nil, newPGError("auth", "28000", false, "TLS handshake provided no peer certificates for tls-server-end-point channel binding", nil)
	}
	return tlsServerEndPointHash(cs.PeerCertificates[0])
}

// performSCRAM executes RFC 5802 / RFC 7677 SCRAM-SHA-256 or SCRAM-SHA-256-PLUS (RFC 5929
// tls-server-end-point channel binding), verifying the server's final signature in constant time.
func (c *pgConn) performSCRAM(mechBytes []byte) error {
	mechs := parseSASLMechanisms(mechBytes)
	var hasPlus, hasPlain bool
	for _, m := range mechs {
		switch m {
		case scramMechSHA256Plus:
			hasPlus = true
		case scramMechSHA256:
			hasPlain = true
		}
	}

	mode := c.cfg.ChannelBinding
	if mode == "" {
		mode = ChannelBindingPrefer
	}

	var selectedMech string
	var gs2Header string
	var cbindInput []byte

	switch mode {
	case ChannelBindingRequire:
		if !c.isTLS {
			return newPGError("auth", "28000", false, "channel_binding=require requires TLS, but sslmode=disable is active", nil)
		}
		if !hasPlus {
			return newPGError("auth", "28000", false, "channel_binding=require rejected authentication: server did not advertise SCRAM-SHA-256-PLUS", nil)
		}
		certHash, err := c.extractTLSChannelBinding()
		if err != nil {
			return err
		}
		selectedMech = scramMechSHA256Plus
		gs2Header = "p=tls-server-end-point,,"
		cbindInput = make([]byte, len(gs2Header)+len(certHash))
		copy(cbindInput, gs2Header)
		copy(cbindInput[len(gs2Header):], certHash)

	case ChannelBindingDisable:
		if !hasPlain {
			return newPGError("auth", "28000", false, "channel_binding=disable requested, but server did not advertise SCRAM-SHA-256", nil)
		}
		selectedMech = scramMechSHA256
		gs2Header = "n,,"
		cbindInput = []byte(gs2Header)

	case ChannelBindingPrefer:
		if c.isTLS && hasPlus {
			certHash, err := c.extractTLSChannelBinding()
			if err != nil {
				return err
			}
			selectedMech = scramMechSHA256Plus
			gs2Header = "p=tls-server-end-point,,"
			cbindInput = make([]byte, len(gs2Header)+len(certHash))
			copy(cbindInput, gs2Header)
			copy(cbindInput[len(gs2Header):], certHash)
		} else if hasPlain {
			selectedMech = scramMechSHA256
			gs2Header = "n,,"
			cbindInput = []byte(gs2Header)
		} else {
			return newPGError("auth", "28000", false, "server SASL mechanisms do not include SCRAM-SHA-256-PLUS or SCRAM-SHA-256", nil)
		}

	default:
		return newPGError("config", "", false, fmt.Sprintf("unsupported channel_binding mode %q", mode), nil)
	}

	var rawNonce [24]byte
	if _, err := rand.Read(rawNonce[:]); err != nil {
		return newPGError("auth", "28000", false, "failed generating cryptographic SCRAM client nonce", nil)
	}
	clientNonce := base64.StdEncoding.EncodeToString(rawNonce[:])
	clientFirstBare := "n=,r=" + clientNonce
	clientFirstMsg := gs2Header + clientFirstBare

	var initPkt bytes.Buffer
	writeCString(&initPkt, selectedMech)
	var l [4]byte
	binary.BigEndian.PutUint32(l[:], uint32(len(clientFirstMsg)))
	initPkt.Write(l[:])
	initPkt.WriteString(clientFirstMsg)
	if err := c.writeMsg('p', initPkt.Bytes()); err != nil {
		return c.scrubSecretError(err)
	}

	typ, body, err := c.readMsg()
	if err != nil {
		return c.scrubSecretError(err)
	}
	if typ == 'E' {
		return c.scrubSecretError(parsePGServerError(body, "auth"))
	}
	if typ != 'R' || len(body) < 4 || binary.BigEndian.Uint32(body[:4]) != 11 {
		return newPGError("protocol", "08P01", false, "expected AuthenticationSASLContinue (11) during SCRAM handshake", nil)
	}

	serverFirst := string(body[4:])
	combinedNonce, salt, iterations, err := parseSCRAMServerFirst(serverFirst, clientNonce)
	if err != nil {
		return err
	}

	saltedPassword := pbkdf2HMACSHA256([]byte(c.cfg.Password), salt, iterations)
	defer clear(saltedPassword)

	clientKey := hmacSum256(saltedPassword, []byte("Client Key"))
	defer clear(clientKey)

	storedKey := sha256.Sum256(clientKey)
	defer clear(storedKey[:])

	cbindB64 := base64.StdEncoding.EncodeToString(cbindInput)
	clear(cbindInput)

	clientFinalNoProof := "c=" + cbindB64 + ",r=" + combinedNonce
	authMsg := clientFirstBare + "," + serverFirst + "," + clientFinalNoProof

	clientSig := hmacSum256(storedKey[:], []byte(authMsg))
	proof := make([]byte, len(clientKey))
	for i := range clientKey {
		proof[i] = clientKey[i] ^ clientSig[i]
	}
	proofB64 := base64.StdEncoding.EncodeToString(proof)
	clear(proof)

	clientFinal := []byte(clientFinalNoProof + ",p=" + proofB64)
	err = c.writeMsg('p', clientFinal)
	clear(clientFinal)
	if err != nil {
		return c.scrubSecretError(err)
	}

	typ, body, err = c.readMsg()
	if err != nil {
		return c.scrubSecretError(err)
	}
	if typ == 'E' {
		return c.scrubSecretError(parsePGServerError(body, "auth"))
	}
	if typ != 'R' || len(body) < 4 || binary.BigEndian.Uint32(body[:4]) != 12 {
		return newPGError("protocol", "08P01", false, "expected AuthenticationSASLFinal (12) during SCRAM handshake", nil)
	}

	serverSig, err := parseSCRAMServerFinal(string(body[4:]))
	if err != nil {
		return err
	}

	serverKey := hmacSum256(saltedPassword, []byte("Server Key"))
	defer clear(serverKey)
	expectedServerSig := hmacSum256(serverKey, []byte(authMsg))

	if !hmac.Equal(serverSig, expectedServerSig) {
		return newPGError("auth", "28000", false, fmt.Sprintf("%s server signature verification failed", selectedMech), nil)
	}

	typ, body, err = c.readMsg()
	if err != nil {
		return c.scrubSecretError(err)
	}
	if typ == 'E' {
		return c.scrubSecretError(parsePGServerError(body, "auth"))
	}
	if typ != 'R' || len(body) < 4 || binary.BigEndian.Uint32(body[:4]) != 0 {
		return newPGError("protocol", "08P01", false, "expected AuthenticationOk (0) after SCRAM final verification", nil)
	}
	return nil
}

func parseSCRAMServerFirst(serverFirst, clientNonce string) (combinedNonce string, salt []byte, iterations int, err error) {
	if serverFirst == "" {
		return "", nil, 0, newPGError("auth", "28000", false, "empty SCRAM server-first-message", nil)
	}
	parts := strings.Split(serverFirst, ",")
	var saltB64 string
	var hasR, hasS, hasI bool

	for idx, part := range parts {
		if strings.HasPrefix(part, "m=") {
			return "", nil, 0, newPGError("auth", "28000", false, "unsupported mandatory SCRAM extension (m=)", nil)
		}
		switch {
		case strings.HasPrefix(part, "r="):
			if idx != 0 || hasR {
				return "", nil, 0, newPGError("auth", "28000", false, "malformed SCRAM server-first nonce attribute order", nil)
			}
			hasR = true
			combinedNonce = part[2:]
		case strings.HasPrefix(part, "s="):
			if hasS {
				return "", nil, 0, newPGError("auth", "28000", false, "duplicate SCRAM salt attribute", nil)
			}
			hasS = true
			saltB64 = part[2:]
		case strings.HasPrefix(part, "i="):
			if hasI {
				return "", nil, 0, newPGError("auth", "28000", false, "duplicate SCRAM iteration count attribute", nil)
			}
			hasI = true
			iterVal, convErr := strconv.Atoi(part[2:])
			if convErr != nil {
				return "", nil, 0, newPGError("auth", "28000", false, "non-integer SCRAM iteration count", nil)
			}
			iterations = iterVal
		}
	}

	if !hasR || !hasS || !hasI {
		return "", nil, 0, newPGError("auth", "28000", false, "incomplete SCRAM server-first-message (missing r, s, or i)", nil)
	}
	if !strings.HasPrefix(combinedNonce, clientNonce) || len(combinedNonce) <= len(clientNonce) {
		return "", nil, 0, newPGError("auth", "28000", false, "SCRAM server nonce does not extend client nonce", nil)
	}
	for i := 0; i < len(combinedNonce); i++ {
		ch := combinedNonce[i]
		if ch < 0x21 || ch > 0x7e || ch == ',' {
			return "", nil, 0, newPGError("auth", "28000", false, "SCRAM server nonce contains illegal character", nil)
		}
	}
	if iterations < minSCRAMIterations || iterations > maxSCRAMIterations {
		return "", nil, 0, newPGError("auth", "28000", false,
			fmt.Sprintf("SCRAM iteration count %d out of bounds [%d, %d]", iterations, minSCRAMIterations, maxSCRAMIterations), nil)
	}

	decodedSalt, decErr := base64.StdEncoding.DecodeString(saltB64)
	if decErr != nil || len(decodedSalt) < minSCRAMSaltBytes || len(decodedSalt) > maxSCRAMSaltBytes {
		return "", nil, 0, newPGError("auth", "28000", false, "invalid SCRAM salt encoding or length", nil)
	}
	return combinedNonce, decodedSalt, iterations, nil
}

func parseSCRAMServerFinal(serverFinal string) ([]byte, error) {
	if serverFinal == "" {
		return nil, newPGError("auth", "28000", false, "empty SCRAM server-final-message", nil)
	}
	parts := strings.Split(serverFinal, ",")
	if strings.HasPrefix(parts[0], "e=") {
		return nil, newPGError("auth", "28000", false, "SCRAM server-final-message reported authentication error", nil)
	}
	if !strings.HasPrefix(parts[0], "v=") {
		return nil, newPGError("auth", "28000", false, "missing v= verifier in SCRAM server-final-message", nil)
	}
	sig, err := base64.StdEncoding.DecodeString(parts[0][2:])
	if err != nil || len(sig) != sha256.Size {
		return nil, newPGError("auth", "28000", false, "malformed SCRAM server signature encoding", nil)
	}
	return sig, nil
}

func (c *pgConn) scrubSecretError(err error) error {
	if err == nil || c.cfg.Password == "" {
		return err
	}
	if de, ok := err.(*DriverError); ok {
		if strings.Contains(de.Message, c.cfg.Password) {
			de.Message = strings.ReplaceAll(de.Message, c.cfg.Password, "[REDACTED]")
		}
		if de.Cause != nil && strings.Contains(de.Cause.Error(), c.cfg.Password) {
			de.Cause = fmt.Errorf("%s", strings.ReplaceAll(de.Cause.Error(), c.cfg.Password, "[REDACTED]"))
		}
		return de
	}
	if strings.Contains(err.Error(), c.cfg.Password) {
		return fmt.Errorf("%s", strings.ReplaceAll(err.Error(), c.cfg.Password, "[REDACTED]"))
	}
	return err
}

func hmacSum256(key, msg []byte) []byte {
	m := hmac.New(sha256.New, key)
	m.Write(msg)
	return m.Sum(nil)
}

func pbkdf2HMACSHA256(password, salt []byte, iter int) []byte {
	m := hmac.New(sha256.New, password)
	m.Write(salt)
	m.Write([]byte{0, 0, 0, 1})
	u := m.Sum(nil)
	out := make([]byte, len(u))
	copy(out, u)
	for i := 2; i <= iter; i++ {
		m.Reset()
		m.Write(u)
		u = m.Sum(nil)
		for j := range out {
			out[j] ^= u[j]
		}
	}
	return out
}
