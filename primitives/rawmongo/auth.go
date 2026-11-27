package rawmongo

import (
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"hash"
	"strconv"
	"strings"
)

// roundTripFunc executes a single command document on a connection during handshake/auth.
type roundTripFunc func(db string, cmd D) (Raw, error)

// pbkdf2Key derives a key of length keyLen using PBKDF2 (RFC 2898 / RFC 8018) with the
// supplied standard-library hash constructor (sha256.New or sha1.New).
func pbkdf2Key(password, salt []byte, iter, keyLen int, h func() hash.Hash) []byte {
	prf := hmac.New(h, password)
	hashLen := prf.Size()
	numBlocks := (keyLen + hashLen - 1) / hashLen

	var buf [4]byte
	dk := make([]byte, 0, numBlocks*hashLen)
	u := make([]byte, hashLen)

	for block := 1; block <= numBlocks; block++ {
		prf.Reset()
		prf.Write(salt)
		binary.BigEndian.PutUint32(buf[:], uint32(block))
		prf.Write(buf[:])
		dk = prf.Sum(dk)
		t := dk[len(dk)-hashLen:]
		copy(u, t)

		for n := 2; n <= iter; n++ {
			prf.Reset()
			prf.Write(u)
			u = u[:0]
			u = prf.Sum(u)
			for x := range u {
				t[x] ^= u[x]
			}
		}
	}
	return dk[:keyLen]
}

func computeHMAC(h func() hash.Hash, key, data []byte) []byte {
	mac := hmac.New(h, key)
	mac.Write(data)
	return mac.Sum(nil)
}

func computeHash(h func() hash.Hash, data []byte) []byte {
	dig := h()
	dig.Write(data)
	return dig.Sum(nil)
}

func xorBytes(a, b []byte) []byte {
	out := make([]byte, len(a))
	for i := range a {
		out[i] = a[i] ^ b[i]
	}
	return out
}

func escapeSASLName(s string) string {
	r := strings.NewReplacer("=", "=3D", ",", "=2C")
	return r.Replace(s)
}

func mongoSCRAMSHA1PasswordDigest(username, password string) string {
	sum := md5.Sum([]byte(username + ":mongo:" + password))
	return hex.EncodeToString(sum[:])
}

// authenticateConnection performs the configured MongoDB authentication conversation over rt.
func authenticateConnection(cred *Credential, negotiatedMechs []string, rt roundTripFunc) error {
	if cred == nil || (cred.Username == "" && cred.AuthMechanism != AuthMongoDBX509) {
		return nil
	}
	authSource := cred.AuthSource
	if authSource == "" {
		authSource = "admin"
	}
	mech := cred.AuthMechanism
	if mech == "" {
		// Default to SCRAM-SHA-256 if negotiated or if no mechanism list returned, per MongoDB Auth Spec.
		mech = AuthSCRAMSHA256
		if len(negotiatedMechs) > 0 {
			has256 := false
			has1 := false
			for _, m := range negotiatedMechs {
				if m == string(AuthSCRAMSHA256) {
					has256 = true
				}
				if m == string(AuthSCRAMSHA1) {
					has1 = true
				}
			}
			if !has256 && has1 {
				mech = AuthSCRAMSHA1
			}
		}
	}

	switch mech {
	case AuthSCRAMSHA256:
		return authenticateSCRAM(cred, authSource, AuthSCRAMSHA256, sha256.New, 32, 4096, rt)
	case AuthSCRAMSHA1:
		return authenticateSCRAM(cred, authSource, AuthSCRAMSHA1, sha1.New, 20, 4096, rt)
	case AuthPlain:
		return authenticatePlain(cred, authSource, rt)
	case AuthMongoDBX509:
		return authenticateX509(cred, rt)
	default:
		return &AuthError{
			Mechanism:  mech,
			AuthSource: authSource,
			Username:   cred.Username,
			Reason:     "unsupported authentication mechanism",
		}
	}
}

func authenticateSCRAM(
	cred *Credential,
	authSource string,
	mech AuthMechanism,
	hashCtor func() hash.Hash,
	keyLen int,
	minIterations int,
	rt roundTripFunc,
) error {
	var rawNonce [24]byte
	if _, err := rand.Read(rawNonce[:]); err != nil {
		return &AuthError{Mechanism: mech, AuthSource: authSource, Username: cred.Username, Reason: "CSPRNG failure"}
	}
	clientNonce := base64.StdEncoding.EncodeToString(rawNonce[:])
	clientFirstBare := fmt.Sprintf("n=%s,r=%s", escapeSASLName(cred.Username), clientNonce)
	clientFirstMsg := "n,," + clientFirstBare

	startCmd := D{
		{Key: "saslStart", Value: int32(1)},
		{Key: "mechanism", Value: string(mech)},
		{Key: "payload", Value: Binary{Subtype: SubtypeGeneric, Data: []byte(clientFirstMsg)}},
		{Key: "autoAuthorize", Value: int32(1)},
		{Key: "options", Value: D{{Key: "skipEmptyExchange", Value: true}}},
	}
	startReply, err := rt(authSource, startCmd)
	if err != nil {
		return &AuthError{
			Mechanism:  mech,
			AuthSource: authSource,
			Username:   cred.Username,
			Reason:     "saslStart failed",
		}
	}

	convID, serverFirstBytes, _, err := extractSASLStep(startReply)
	if err != nil {
		return &AuthError{Mechanism: mech, AuthSource: authSource, Username: cred.Username, Reason: err.Error()}
	}
	serverFirst := string(serverFirstBytes)
	rNonce, saltBytes, iterations, err := parseSCRAMServerFirst(serverFirst)
	if err != nil {
		return &AuthError{Mechanism: mech, AuthSource: authSource, Username: cred.Username, Reason: err.Error()}
	}
	if !strings.HasPrefix(rNonce, clientNonce) {
		return &AuthError{Mechanism: mech, AuthSource: authSource, Username: cred.Username, Reason: "server nonce prefix mismatch"}
	}
	if iterations < minIterations {
		return &AuthError{
			Mechanism:  mech,
			AuthSource: authSource,
			Username:   cred.Username,
			Reason:     fmt.Sprintf("server iteration count %d below minimum %d", iterations, minIterations),
		}
	}

	passInput := cred.Password
	if mech == AuthSCRAMSHA1 {
		passInput = mongoSCRAMSHA1PasswordDigest(cred.Username, cred.Password)
	}

	saltedPassword := pbkdf2Key([]byte(passInput), saltBytes, iterations, keyLen, hashCtor)
	clientKey := computeHMAC(hashCtor, saltedPassword, []byte("Client Key"))
	storedKey := computeHash(hashCtor, clientKey)
	serverKey := computeHMAC(hashCtor, saltedPassword, []byte("Server Key"))

	clientFinalWithoutProof := "c=biws,r=" + rNonce
	authMessage := clientFirstBare + "," + serverFirst + "," + clientFinalWithoutProof

	clientSignature := computeHMAC(hashCtor, storedKey, []byte(authMessage))
	clientProof := xorBytes(clientKey, clientSignature)
	expectedServerSignature := computeHMAC(hashCtor, serverKey, []byte(authMessage))

	clientFinalMsg := fmt.Sprintf("%s,p=%s", clientFinalWithoutProof, base64.StdEncoding.EncodeToString(clientProof))
	contCmd := D{
		{Key: "saslContinue", Value: int32(1)},
		{Key: "conversationId", Value: convID},
		{Key: "payload", Value: Binary{Subtype: SubtypeGeneric, Data: []byte(clientFinalMsg)}},
	}
	contReply, err := rt(authSource, contCmd)
	if err != nil {
		return &AuthError{
			Mechanism:  mech,
			AuthSource: authSource,
			Username:   cred.Username,
			Reason:     "saslContinue rejected credentials",
		}
	}

	convID, serverFinalBytes, done, err := extractSASLStep(contReply)
	if err != nil {
		return &AuthError{Mechanism: mech, AuthSource: authSource, Username: cred.Username, Reason: err.Error()}
	}
	serverSig, err := parseSCRAMServerFinal(string(serverFinalBytes))
	if err != nil {
		return &AuthError{Mechanism: mech, AuthSource: authSource, Username: cred.Username, Reason: err.Error()}
	}
	if subtle.ConstantTimeCompare(serverSig, expectedServerSignature) != 1 {
		return &AuthError{
			Mechanism:  mech,
			AuthSource: authSource,
			Username:   cred.Username,
			Reason:     "server signature verification failed",
		}
	}

	if !done {
		finalCmd := D{
			{Key: "saslContinue", Value: int32(1)},
			{Key: "conversationId", Value: convID},
			{Key: "payload", Value: Binary{Subtype: SubtypeGeneric, Data: []byte{}}},
		}
		if _, err := rt(authSource, finalCmd); err != nil {
			return &AuthError{
				Mechanism:  mech,
				AuthSource: authSource,
				Username:   cred.Username,
				Reason:     "final saslContinue step failed",
			}
		}
	}
	return nil
}

func authenticatePlain(cred *Credential, authSource string, rt roundTripFunc) error {
	payload := fmt.Sprintf("\x00%s\x00%s", cred.Username, cred.Password)
	cmd := D{
		{Key: "saslStart", Value: int32(1)},
		{Key: "mechanism", Value: string(AuthPlain)},
		{Key: "payload", Value: Binary{Subtype: SubtypeGeneric, Data: []byte(payload)}},
		{Key: "autoAuthorize", Value: int32(1)},
	}
	if _, err := rt(authSource, cmd); err != nil {
		return &AuthError{
			Mechanism:  AuthPlain,
			AuthSource: authSource,
			Username:   cred.Username,
			Reason:     "PLAIN authentication failed",
		}
	}
	return nil
}

func authenticateX509(cred *Credential, rt roundTripFunc) error {
	cmd := D{
		{Key: "authenticate", Value: int32(1)},
		{Key: "mechanism", Value: string(AuthMongoDBX509)},
	}
	if cred.Username != "" {
		cmd = append(cmd, E{Key: "user", Value: cred.Username})
	}
	if _, err := rt("$external", cmd); err != nil {
		return &AuthError{
			Mechanism:  AuthMongoDBX509,
			AuthSource: "$external",
			Username:   cred.Username,
			Reason:     "X.509 certificate authentication failed",
		}
	}
	return nil
}

func extractSASLStep(reply Raw) (int32, []byte, bool, error) {
	convRV, err := reply.Lookup("conversationId")
	if err != nil {
		return 0, nil, false, fmt.Errorf("missing conversationId in SASL response")
	}
	convID, err := convRV.AsInt64()
	if err != nil {
		return 0, nil, false, fmt.Errorf("invalid conversationId in SASL response")
	}
	payRV, err := reply.Lookup("payload")
	if err != nil {
		return 0, nil, false, fmt.Errorf("missing payload in SASL response")
	}
	var payload []byte
	if payRV.Type == TypeBinary {
		bin, err := payRV.Binary()
		if err != nil {
			return 0, nil, false, err
		}
		payload = bin.Data
	} else if s, ok := payRV.StringValueOK(); ok {
		payload = []byte(s)
	}
	done := false
	if doneRV, err := reply.Lookup("done"); err == nil {
		if b, err := doneRV.Boolean(); err == nil {
			done = b
		}
	}
	return int32(convID), payload, done, nil
}

func parseSCRAMServerFirst(msg string) (nonce string, salt []byte, iterations int, err error) {
	parts := strings.Split(msg, ",")
	for _, p := range parts {
		switch {
		case strings.HasPrefix(p, "r="):
			nonce = p[2:]
		case strings.HasPrefix(p, "s="):
			salt, err = base64.StdEncoding.DecodeString(p[2:])
			if err != nil {
				return "", nil, 0, fmt.Errorf("invalid base64 salt in SCRAM server-first")
			}
		case strings.HasPrefix(p, "i="):
			iterations, err = strconv.Atoi(p[2:])
			if err != nil {
				return "", nil, 0, fmt.Errorf("invalid iteration count in SCRAM server-first")
			}
		case strings.HasPrefix(p, "m="):
			return "", nil, 0, fmt.Errorf("unsupported mandatory SCRAM extension m=")
		}
	}
	if nonce == "" || len(salt) == 0 || iterations <= 0 {
		return "", nil, 0, fmt.Errorf("incomplete SCRAM server-first attributes")
	}
	return nonce, salt, iterations, nil
}

func parseSCRAMServerFinal(msg string) ([]byte, error) {
	parts := strings.Split(msg, ",")
	for _, p := range parts {
		if strings.HasPrefix(p, "e=") {
			return nil, fmt.Errorf("SCRAM server error: %s", p[2:])
		}
		if strings.HasPrefix(p, "v=") {
			sig, err := base64.StdEncoding.DecodeString(p[2:])
			if err != nil {
				return nil, fmt.Errorf("invalid base64 server signature")
			}
			return sig, nil
		}
	}
	return nil, fmt.Errorf("missing v= signature in SCRAM server-final")
}
