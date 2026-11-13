package mesh

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"math/bits"
	"net"
	"sync"
	"time"
)

var (
	// ErrUnknownPeer is returned when a peer ID is not registered in the trusted mesh roster.
	ErrUnknownPeer = errors.New("mesh: unknown or untrusted peer")
	// ErrHandshakeFailed is returned when mutual signature or DH verification fails.
	ErrHandshakeFailed = errors.New("mesh: noise handshake verification failed")
	// ErrSessionNotFound is returned when sealing or opening packets for an unestablished session.
	ErrSessionNotFound = errors.New("mesh: active peer session not found")
	// ErrReplayDetected is returned when a packet counter has already been accepted.
	ErrReplayDetected = errors.New("mesh: packet replay detected")
	// ErrCounterTooOld is returned when a packet counter falls behind the 64-packet sliding window.
	ErrCounterTooOld = errors.New("mesh: packet counter older than sliding replay window")
	// ErrAuthFailed is returned when ChaCha20-Poly1305 AEAD tag verification fails.
	ErrAuthFailed = errors.New("mesh: packet authentication tag verification failed")
	// ErrInvalidPacket is returned when binary packet framing is malformed.
	ErrInvalidPacket = errors.New("mesh: malformed binary packet frame")
)

const (
	// ReplayWindowSize is the bit width of the sliding anti-replay window.
	ReplayWindowSize = 64
	// DefaultRekeyAfterMessages triggers automatic session key rotation after N sent packets.
	DefaultRekeyAfterMessages = 1024
	// DefaultRekeyAfterDuration triggers automatic session key rotation after a time interval.
	DefaultRekeyAfterDuration = 10 * time.Minute
)

// ReplayWindow implements a WireGuard/IPsec-style 64-bit sliding bitmap anti-replay window.
type ReplayWindow struct {
	mu      sync.Mutex
	highest uint64
	bitmap  uint64
	seenAny bool
}

// NewReplayWindow creates an initialized 64-bit sliding anti-replay window.
func NewReplayWindow() *ReplayWindow {
	return &ReplayWindow{}
}

// CheckAndAccept checks whether counter is valid and not replayed, updating the sliding bitmap.
func (w *ReplayWindow) CheckAndAccept(counter uint64) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if !w.seenAny {
		w.seenAny = true
		w.highest = counter
		w.bitmap = 1
		return nil
	}

	if counter > w.highest {
		shift := counter - w.highest
		if shift >= ReplayWindowSize {
			w.bitmap = 1
		} else {
			w.bitmap = (w.bitmap << shift) | 1
		}
		w.highest = counter
		return nil
	}

	diff := w.highest - counter
	if diff >= ReplayWindowSize {
		return ErrCounterTooOld
	}
	mask := uint64(1) << diff
	if (w.bitmap & mask) != 0 {
		return ErrReplayDetected
	}
	w.bitmap |= mask
	return nil
}

// Highest returns the highest counter accepted so far.
func (w *ReplayWindow) Highest() uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.highest
}

// PeerIdentity holds a mesh node's X25519 static keypair and Ed25519 signing identity.
type PeerIdentity struct {
	NodeID            string `json:"node_id"`
	Endpoint          string `json:"endpoint"`
	StaticPrivateHex  string `json:"static_private_hex,omitempty"`
	StaticPublicHex   string `json:"static_public_hex"`
	SigningPrivateHex string `json:"signing_private_hex,omitempty"`
	SigningPublicHex  string `json:"signing_public_hex"`
	CertPEM           string `json:"cert_pem,omitempty"`
	KeyPEM            string `json:"key_pem,omitempty"`
}

// PublicPeerInfo returns the shareable public identity of a peer (stripping private keys).
func (p PeerIdentity) PublicPeerInfo() PeerIdentity {
	return PeerIdentity{
		NodeID:           p.NodeID,
		Endpoint:         p.Endpoint,
		StaticPublicHex:  p.StaticPublicHex,
		SigningPublicHex: p.SigningPublicHex,
		CertPEM:          p.CertPEM,
	}
}

// GeneratePeerIdentity generates a new X25519 + Ed25519 + X.509 mTLS identity for a mesh node.
func GeneratePeerIdentity(nodeID, endpoint string) (PeerIdentity, error) {
	if nodeID == "" {
		return PeerIdentity{}, errors.New("mesh: node_id is required")
	}
	curve := ecdh.X25519()
	staticPriv, err := curve.GenerateKey(rand.Reader)
	if err != nil {
		return PeerIdentity{}, err
	}
	pubSign, privSign, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return PeerIdentity{}, err
	}

	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	if err != nil {
		return PeerIdentity{}, err
	}
	now := time.Now().UTC()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   nodeID,
			Organization: []string{"RawGo Zero-Trust Mesh"},
		},
		NotBefore:             now.Add(-1 * time.Hour),
		NotAfter:              now.Add(365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		DNSNames:              []string{nodeID, "localhost"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
	}
	derBytes, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pubSign, privSign)
	if err != nil {
		return PeerIdentity{}, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: derBytes})
	privBytes, err := x509.MarshalPKCS8PrivateKey(privSign)
	if err != nil {
		return PeerIdentity{}, err
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privBytes})

	return PeerIdentity{
		NodeID:            nodeID,
		Endpoint:          endpoint,
		StaticPrivateHex:  hex.EncodeToString(staticPriv.Bytes()),
		StaticPublicHex:   hex.EncodeToString(staticPriv.PublicKey().Bytes()),
		SigningPrivateHex: hex.EncodeToString(privSign),
		SigningPublicHex:  hex.EncodeToString(pubSign),
		CertPEM:           string(certPEM),
		KeyPEM:            string(keyPEM),
	}, nil
}

// HandshakeInitMessage is sent by the initiator in a Noise-IK/XX mutual handshake.
type HandshakeInitMessage struct {
	ProtocolName      string `json:"protocol_name"`
	InitiatorID       string `json:"initiator_id"`
	ResponderID       string `json:"responder_id"`
	EphemeralPubHex   string `json:"ephemeral_pub_hex"`
	StaticPubHex      string `json:"static_pub_hex"`
	TimestampUnixNano int64  `json:"timestamp_unix_nano"`
	TranscriptHashHex string `json:"transcript_hash_hex"`
	SignatureHex      string `json:"signature_hex"`
}

// HandshakeRespMessage is returned by the responder to complete mutual authentication.
type HandshakeRespMessage struct {
	SessionID         string `json:"session_id"`
	InitiatorID       string `json:"initiator_id"`
	ResponderID       string `json:"responder_id"`
	EphemeralPubHex   string `json:"ephemeral_pub_hex"`
	StaticPubHex      string `json:"static_pub_hex"`
	TimestampUnixNano int64  `json:"timestamp_unix_nano"`
	TranscriptHashHex string `json:"transcript_hash_hex"`
	SignatureHex      string `json:"signature_hex"`
}

// Packet represents an encrypted multiprotocol frame traversing the mesh tunnel.
type Packet struct {
	Version        uint8  `json:"version"`
	Protocol       string `json:"protocol"` // e.g., "http", "ws", "tcp", "udp", "raft", "cluster"
	SessionID      string `json:"session_id"`
	KeyEpoch       uint32 `json:"key_epoch"`
	SenderID       string `json:"sender_id"`
	ReceiverID     string `json:"receiver_id"`
	Counter        uint64 `json:"counter"`
	Ciphertext     []byte `json:"ciphertext"`
	SentAtUnixNano int64  `json:"sent_at_unix_nano"`
}

// HeaderAAD serializes the packet header metadata used as Additional Authenticated Data (AAD).
func (p Packet) HeaderAAD() []byte {
	var buf bytes.Buffer
	buf.WriteByte(p.Version)
	writeString(&buf, p.Protocol)
	writeString(&buf, p.SessionID)
	_ = binary.Write(&buf, binary.BigEndian, p.KeyEpoch)
	writeString(&buf, p.SenderID)
	writeString(&buf, p.ReceiverID)
	_ = binary.Write(&buf, binary.BigEndian, p.Counter)
	return buf.Bytes()
}

// EncodePacket encodes a Packet into a compact binary wire frame prefixed with "RGMS".
func EncodePacket(p Packet) []byte {
	var buf bytes.Buffer
	buf.WriteString("RGMS")
	buf.WriteByte(p.Version)
	writeString(&buf, p.Protocol)
	writeString(&buf, p.SessionID)
	_ = binary.Write(&buf, binary.BigEndian, p.KeyEpoch)
	writeString(&buf, p.SenderID)
	writeString(&buf, p.ReceiverID)
	_ = binary.Write(&buf, binary.BigEndian, p.Counter)
	_ = binary.Write(&buf, binary.BigEndian, p.SentAtUnixNano)
	_ = binary.Write(&buf, binary.BigEndian, uint32(len(p.Ciphertext)))
	buf.Write(p.Ciphertext)
	return buf.Bytes()
}

// DecodePacket parses a binary wire frame produced by EncodePacket.
func DecodePacket(raw []byte) (Packet, error) {
	if len(raw) < 25 || string(raw[:4]) != "RGMS" {
		return Packet{}, ErrInvalidPacket
	}
	r := bytes.NewReader(raw[4:])
	ver, err := r.ReadByte()
	if err != nil {
		return Packet{}, ErrInvalidPacket
	}
	protocol, err := readString(r)
	if err != nil {
		return Packet{}, err
	}
	sessionID, err := readString(r)
	if err != nil {
		return Packet{}, err
	}
	var keyEpoch uint32
	if err := binary.Read(r, binary.BigEndian, &keyEpoch); err != nil {
		return Packet{}, ErrInvalidPacket
	}
	senderID, err := readString(r)
	if err != nil {
		return Packet{}, err
	}
	receiverID, err := readString(r)
	if err != nil {
		return Packet{}, err
	}
	var counter uint64
	if err := binary.Read(r, binary.BigEndian, &counter); err != nil {
		return Packet{}, ErrInvalidPacket
	}
	var sentAt int64
	if err := binary.Read(r, binary.BigEndian, &sentAt); err != nil {
		return Packet{}, ErrInvalidPacket
	}
	var ctLen uint32
	if err := binary.Read(r, binary.BigEndian, &ctLen); err != nil || int(ctLen) > r.Len() {
		return Packet{}, ErrInvalidPacket
	}
	ct := make([]byte, ctLen)
	if _, err := r.Read(ct); err != nil {
		return Packet{}, ErrInvalidPacket
	}
	return Packet{
		Version:        ver,
		Protocol:       protocol,
		SessionID:      sessionID,
		KeyEpoch:       keyEpoch,
		SenderID:       senderID,
		ReceiverID:     receiverID,
		Counter:        counter,
		Ciphertext:     ct,
		SentAtUnixNano: sentAt,
	}, nil
}

func writeString(buf *bytes.Buffer, s string) {
	_ = binary.Write(buf, binary.BigEndian, uint16(len(s)))
	buf.WriteString(s)
}

func readString(r *bytes.Reader) (string, error) {
	var n uint16
	if err := binary.Read(r, binary.BigEndian, &n); err != nil {
		return "", ErrInvalidPacket
	}
	if int(n) > r.Len() {
		return "", ErrInvalidPacket
	}
	b := make([]byte, n)
	if _, err := r.Read(b); err != nil {
		return "", ErrInvalidPacket
	}
	return string(b), nil
}

// PeerSession represents an established Noise-authenticated encrypted tunnel with a peer.
type PeerSession struct {
	mu            sync.Mutex
	SessionID     string
	LocalID       string
	PeerID        string
	Initiator     bool
	KeyEpoch      uint32
	ChainingKey   [32]byte
	SendKey       [32]byte
	RecvKey       [32]byte
	PrevSendKey   [32]byte
	PrevRecvKey   [32]byte
	HasPrevEpoch  bool
	SendCounter   uint64
	EstablishedAt time.Time
	LastRotatedAt time.Time
	SentPackets   uint64
	RecvPackets   uint64
	Replay        *ReplayWindow
}

// SessionInfo is a diagnostic summary of an active peer tunnel session.
type SessionInfo struct {
	SessionID     string    `json:"session_id"`
	LocalID       string    `json:"local_id"`
	PeerID        string    `json:"peer_id"`
	Initiator     bool      `json:"initiator"`
	KeyEpoch      uint32    `json:"key_epoch"`
	SendCounter   uint64    `json:"send_counter"`
	HighestRecv   uint64    `json:"highest_recv"`
	SentPackets   uint64    `json:"sent_packets"`
	RecvPackets   uint64    `json:"recv_packets"`
	EstablishedAt time.Time `json:"established_at"`
	LastRotatedAt time.Time `json:"last_rotated_at"`
}

type pendingInitiation struct {
	peerID        string
	ephemeralPriv *ecdh.PrivateKey
	chainingKey   [32]byte
	transcript    [32]byte
}

// Config configures a Node's session rotation and replay enforcement.
type Config struct {
	Identity           PeerIdentity
	RekeyAfterMessages uint64
	RekeyAfterDuration time.Duration
}

// Node manages Noise protocol handshakes, ChaCha20-Poly1305 packet tunnels, anti-replay windows,
// automatic session key rotation, and mutual-TLS configurations.
type Node struct {
	mu                 sync.RWMutex
	identity           PeerIdentity
	staticPriv         *ecdh.PrivateKey
	signingPriv        ed25519.PrivateKey
	peers              map[string]PeerIdentity
	pending            map[string]pendingInitiation
	sessions           map[string]*PeerSession // peerID -> active session
	rekeyAfterMessages uint64
	rekeyAfterDuration time.Duration
}

// NewNode initializes a Mesh Node with the given PeerIdentity and Config.
func NewNode(cfg Config) (*Node, error) {
	if cfg.Identity.NodeID == "" {
		return nil, errors.New("mesh: Identity.NodeID is required")
	}
	privBytes, err := hex.DecodeString(cfg.Identity.StaticPrivateHex)
	if err != nil {
		return nil, fmt.Errorf("mesh: invalid StaticPrivateHex: %w", err)
	}
	staticPriv, err := ecdh.X25519().NewPrivateKey(privBytes)
	if err != nil {
		return nil, fmt.Errorf("mesh: invalid X25519 private key: %w", err)
	}
	signBytes, err := hex.DecodeString(cfg.Identity.SigningPrivateHex)
	if err != nil || len(signBytes) != ed25519.PrivateKeySize {
		return nil, errors.New("mesh: invalid Ed25519 SigningPrivateHex")
	}
	rekeyMsgs := cfg.RekeyAfterMessages
	if rekeyMsgs == 0 {
		rekeyMsgs = DefaultRekeyAfterMessages
	}
	rekeyDur := cfg.RekeyAfterDuration
	if rekeyDur <= 0 {
		rekeyDur = DefaultRekeyAfterDuration
	}
	return &Node{
		identity:           cfg.Identity,
		staticPriv:         staticPriv,
		signingPriv:        ed25519.PrivateKey(signBytes),
		peers:              make(map[string]PeerIdentity),
		pending:            make(map[string]pendingInitiation),
		sessions:           make(map[string]*PeerSession),
		rekeyAfterMessages: rekeyMsgs,
		rekeyAfterDuration: rekeyDur,
	}, nil
}

// Identity returns the local node's public PeerIdentity.
func (n *Node) Identity() PeerIdentity {
	return n.identity.PublicPeerInfo()
}

// RegisterPeer adds or updates a trusted remote peer in the node's roster.
func (n *Node) RegisterPeer(peer PeerIdentity) error {
	if peer.NodeID == "" || peer.StaticPublicHex == "" || peer.SigningPublicHex == "" {
		return errors.New("mesh: peer requires node_id, static_public_hex, and signing_public_hex")
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.peers[peer.NodeID] = peer.PublicPeerInfo()
	return nil
}

// Peers returns all registered trusted peers.
func (n *Node) Peers() []PeerIdentity {
	n.mu.RLock()
	defer n.mu.RUnlock()
	out := make([]PeerIdentity, 0, len(n.peers))
	for _, p := range n.peers {
		out = append(out, p)
	}
	return out
}

const noiseProtocolLabel = "Noise_IK_25519_ChaChaPoly_SHA256"

// InitiateHandshake constructs a signed Noise-IK handshake initiation message for peerID.
func (n *Node) InitiateHandshake(peerID string) (HandshakeInitMessage, error) {
	n.mu.Lock()
	defer n.mu.Unlock()

	peer, ok := n.peers[peerID]
	if !ok {
		return HandshakeInitMessage{}, fmt.Errorf("%w: %s", ErrUnknownPeer, peerID)
	}
	peerStaticBytes, err := hex.DecodeString(peer.StaticPublicHex)
	if err != nil {
		return HandshakeInitMessage{}, err
	}
	peerStaticPub, err := ecdh.X25519().NewPublicKey(peerStaticBytes)
	if err != nil {
		return HandshakeInitMessage{}, err
	}

	ephPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return HandshakeInitMessage{}, err
	}
	ephPubHex := hex.EncodeToString(ephPriv.PublicKey().Bytes())

	// Perform es = ECDH(e_i, s_r) and ss = ECDH(s_i, s_r)
	esSecret, err := ephPriv.ECDH(peerStaticPub)
	if err != nil {
		return HandshakeInitMessage{}, err
	}
	ssSecret, err := n.staticPriv.ECDH(peerStaticPub)
	if err != nil {
		return HandshakeInitMessage{}, err
	}

	ck0 := sha256.Sum256([]byte(noiseProtocolLabel))
	ck1, _ := noiseHKDF2(ck0[:], esSecret)
	ck2, _ := noiseHKDF2(ck1[:], ssSecret)

	nowNano := time.Now().UTC().UnixNano()
	th := computeInitTranscriptHash(n.identity.NodeID, peerID, ephPubHex, n.identity.StaticPublicHex, nowNano, ck2)
	sig := ed25519.Sign(n.signingPriv, th[:])

	n.pending[peerID] = pendingInitiation{
		peerID:        peerID,
		ephemeralPriv: ephPriv,
		chainingKey:   ck2,
		transcript:    th,
	}

	return HandshakeInitMessage{
		ProtocolName:      noiseProtocolLabel,
		InitiatorID:       n.identity.NodeID,
		ResponderID:       peerID,
		EphemeralPubHex:   ephPubHex,
		StaticPubHex:      n.identity.StaticPublicHex,
		TimestampUnixNano: nowNano,
		TranscriptHashHex: hex.EncodeToString(th[:]),
		SignatureHex:      hex.EncodeToString(sig),
	}, nil
}

// RespondHandshake verifies an incoming HandshakeInitMessage, establishes the responder's
// PeerSession, and returns a signed HandshakeRespMessage.
func (n *Node) RespondHandshake(initMsg HandshakeInitMessage) (HandshakeRespMessage, *PeerSession, error) {
	n.mu.Lock()
	defer n.mu.Unlock()

	if initMsg.ResponderID != n.identity.NodeID {
		return HandshakeRespMessage{}, nil, fmt.Errorf("%w: responder mismatch", ErrHandshakeFailed)
	}
	peer, ok := n.peers[initMsg.InitiatorID]
	if !ok {
		return HandshakeRespMessage{}, nil, fmt.Errorf("%w: %s", ErrUnknownPeer, initMsg.InitiatorID)
	}
	if peer.StaticPublicHex != initMsg.StaticPubHex {
		return HandshakeRespMessage{}, nil, fmt.Errorf("%w: static key mismatch for %s", ErrHandshakeFailed, initMsg.InitiatorID)
	}

	peerSignBytes, err := hex.DecodeString(peer.SigningPublicHex)
	if err != nil || len(peerSignBytes) != ed25519.PublicKeySize {
		return HandshakeRespMessage{}, nil, ErrHandshakeFailed
	}
	initEphBytes, err := hex.DecodeString(initMsg.EphemeralPubHex)
	if err != nil {
		return HandshakeRespMessage{}, nil, ErrHandshakeFailed
	}
	initEphPub, err := ecdh.X25519().NewPublicKey(initEphBytes)
	if err != nil {
		return HandshakeRespMessage{}, nil, ErrHandshakeFailed
	}
	initStaticBytes, err := hex.DecodeString(initMsg.StaticPubHex)
	if err != nil {
		return HandshakeRespMessage{}, nil, ErrHandshakeFailed
	}
	initStaticPub, err := ecdh.X25519().NewPublicKey(initStaticBytes)
	if err != nil {
		return HandshakeRespMessage{}, nil, ErrHandshakeFailed
	}

	esSecret, err := n.staticPriv.ECDH(initEphPub)
	if err != nil {
		return HandshakeRespMessage{}, nil, ErrHandshakeFailed
	}
	ssSecret, err := n.staticPriv.ECDH(initStaticPub)
	if err != nil {
		return HandshakeRespMessage{}, nil, ErrHandshakeFailed
	}

	ck0 := sha256.Sum256([]byte(noiseProtocolLabel))
	ck1, _ := noiseHKDF2(ck0[:], esSecret)
	ck2, _ := noiseHKDF2(ck1[:], ssSecret)

	expectedTH := computeInitTranscriptHash(initMsg.InitiatorID, initMsg.ResponderID, initMsg.EphemeralPubHex, initMsg.StaticPubHex, initMsg.TimestampUnixNano, ck2)
	if hex.EncodeToString(expectedTH[:]) != initMsg.TranscriptHashHex {
		return HandshakeRespMessage{}, nil, fmt.Errorf("%w: transcript hash mismatch", ErrHandshakeFailed)
	}
	sigBytes, err := hex.DecodeString(initMsg.SignatureHex)
	if err != nil || !ed25519.Verify(ed25519.PublicKey(peerSignBytes), expectedTH[:], sigBytes) {
		return HandshakeRespMessage{}, nil, fmt.Errorf("%w: initiator signature invalid", ErrHandshakeFailed)
	}

	// Generate responder ephemeral keypair and compute ee = ECDH(e_r, e_i) and se = ECDH(e_r, s_i)
	respEphPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return HandshakeRespMessage{}, nil, err
	}
	respEphPubHex := hex.EncodeToString(respEphPriv.PublicKey().Bytes())

	eeSecret, err := respEphPriv.ECDH(initEphPub)
	if err != nil {
		return HandshakeRespMessage{}, nil, err
	}
	seSecret, err := respEphPriv.ECDH(initStaticPub)
	if err != nil {
		return HandshakeRespMessage{}, nil, err
	}

	ck3, _ := noiseHKDF2(ck2[:], eeSecret)
	ckFinal, initSendKey, respSendKey := noiseHKDF3(ck3[:], seSecret)

	sessionHash := sha256.Sum256(append(expectedTH[:], ckFinal[:]...))
	sessionID := "msess-" + hex.EncodeToString(sessionHash[:8])
	now := time.Now().UTC()
	respTH := computeRespTranscriptHash(sessionID, initMsg.InitiatorID, n.identity.NodeID, respEphPubHex, n.identity.StaticPublicHex, now.UnixNano(), ckFinal)
	respSig := ed25519.Sign(n.signingPriv, respTH[:])

	sess := &PeerSession{
		SessionID:     sessionID,
		LocalID:       n.identity.NodeID,
		PeerID:        initMsg.InitiatorID,
		Initiator:     false,
		KeyEpoch:      1,
		ChainingKey:   ckFinal,
		SendKey:       respSendKey,
		RecvKey:       initSendKey,
		EstablishedAt: now,
		LastRotatedAt: now,
		Replay:        NewReplayWindow(),
	}
	n.sessions[initMsg.InitiatorID] = sess

	return HandshakeRespMessage{
		SessionID:         sessionID,
		InitiatorID:       initMsg.InitiatorID,
		ResponderID:       n.identity.NodeID,
		EphemeralPubHex:   respEphPubHex,
		StaticPubHex:      n.identity.StaticPublicHex,
		TimestampUnixNano: now.UnixNano(),
		TranscriptHashHex: hex.EncodeToString(respTH[:]),
		SignatureHex:      hex.EncodeToString(respSig),
	}, sess, nil
}

// FinalizeHandshake verifies the responder's HandshakeRespMessage and activates the initiator's PeerSession.
func (n *Node) FinalizeHandshake(respMsg HandshakeRespMessage) (*PeerSession, error) {
	n.mu.Lock()
	defer n.mu.Unlock()

	pend, ok := n.pending[respMsg.ResponderID]
	if !ok {
		return nil, fmt.Errorf("%w: no pending initiation for %s", ErrHandshakeFailed, respMsg.ResponderID)
	}
	peer, ok := n.peers[respMsg.ResponderID]
	if !ok {
		return nil, ErrUnknownPeer
	}
	if peer.StaticPublicHex != respMsg.StaticPubHex {
		return nil, ErrHandshakeFailed
	}
	peerSignBytes, err := hex.DecodeString(peer.SigningPublicHex)
	if err != nil || len(peerSignBytes) != ed25519.PublicKeySize {
		return nil, ErrHandshakeFailed
	}
	respEphBytes, err := hex.DecodeString(respMsg.EphemeralPubHex)
	if err != nil {
		return nil, ErrHandshakeFailed
	}
	respEphPub, err := ecdh.X25519().NewPublicKey(respEphBytes)
	if err != nil {
		return nil, ErrHandshakeFailed
	}

	eeSecret, err := pend.ephemeralPriv.ECDH(respEphPub)
	if err != nil {
		return nil, ErrHandshakeFailed
	}
	seSecret, err := n.staticPriv.ECDH(respEphPub)
	if err != nil {
		return nil, ErrHandshakeFailed
	}

	ck3, _ := noiseHKDF2(pend.chainingKey[:], eeSecret)
	ckFinal, initSendKey, respSendKey := noiseHKDF3(ck3[:], seSecret)

	expectedTH := computeRespTranscriptHash(respMsg.SessionID, n.identity.NodeID, respMsg.ResponderID, respMsg.EphemeralPubHex, respMsg.StaticPubHex, respMsg.TimestampUnixNano, ckFinal)
	if hex.EncodeToString(expectedTH[:]) != respMsg.TranscriptHashHex {
		return nil, fmt.Errorf("%w: responder transcript hash mismatch", ErrHandshakeFailed)
	}
	sigBytes, err := hex.DecodeString(respMsg.SignatureHex)
	if err != nil || !ed25519.Verify(ed25519.PublicKey(peerSignBytes), expectedTH[:], sigBytes) {
		return nil, fmt.Errorf("%w: responder signature invalid", ErrHandshakeFailed)
	}

	delete(n.pending, respMsg.ResponderID)
	now := time.Now().UTC()
	sess := &PeerSession{
		SessionID:     respMsg.SessionID,
		LocalID:       n.identity.NodeID,
		PeerID:        respMsg.ResponderID,
		Initiator:     true,
		KeyEpoch:      1,
		ChainingKey:   ckFinal,
		SendKey:       initSendKey,
		RecvKey:       respSendKey,
		EstablishedAt: now,
		LastRotatedAt: now,
		Replay:        NewReplayWindow(),
	}
	n.sessions[respMsg.ResponderID] = sess
	return sess, nil
}

// RotateSessionKeys deterministically ratchets the session keys for peerID to KeyEpoch+1
// while retaining the previous epoch keys for in-flight packets.
func (n *Node) RotateSessionKeys(peerID string) (uint32, error) {
	n.mu.RLock()
	sess, ok := n.sessions[peerID]
	n.mu.RUnlock()
	if !ok {
		return 0, fmt.Errorf("%w: %s", ErrSessionNotFound, peerID)
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return n.rotateSessionLocked(sess), nil
}

func (n *Node) rotateSessionLocked(sess *PeerSession) uint32 {
	sess.PrevSendKey = sess.SendKey
	sess.PrevRecvKey = sess.RecvKey
	sess.HasPrevEpoch = true

	nextCK, k1, k2 := noiseHKDF3(sess.ChainingKey[:], []byte("rawgo-mesh-rekey-ratchet"))
	sess.ChainingKey = nextCK
	if sess.Initiator {
		sess.SendKey = k1
		sess.RecvKey = k2
	} else {
		sess.SendKey = k2
		sess.RecvKey = k1
	}
	sess.KeyEpoch++
	sess.LastRotatedAt = time.Now().UTC()
	return sess.KeyEpoch
}

// SealPacket encrypts plaintext for peerID under protocol ("http", "ws", "tcp", "udp", "raft", "cluster")
// using ChaCha20-Poly1305 and increments the monotonic counter, automatically rotating keys when configured thresholds are reached.
func (n *Node) SealPacket(peerID, protocol string, plaintext []byte) (Packet, error) {
	n.mu.RLock()
	sess, ok := n.sessions[peerID]
	rekeyMsgs := n.rekeyAfterMessages
	rekeyDur := n.rekeyAfterDuration
	n.mu.RUnlock()
	if !ok {
		return Packet{}, fmt.Errorf("%w: %s", ErrSessionNotFound, peerID)
	}

	sess.mu.Lock()
	defer sess.mu.Unlock()

	if (rekeyMsgs > 0 && sess.SentPackets > 0 && sess.SentPackets%rekeyMsgs == 0) ||
		(rekeyDur > 0 && time.Since(sess.LastRotatedAt) >= rekeyDur) {
		n.rotateSessionLocked(sess)
	}

	sess.SendCounter++
	counter := sess.SendCounter
	sess.SentPackets++
	epoch := sess.KeyEpoch
	sendKey := sess.SendKey

	pkt := Packet{
		Version:        1,
		Protocol:       protocol,
		SessionID:      sess.SessionID,
		KeyEpoch:       epoch,
		SenderID:       n.identity.NodeID,
		ReceiverID:     peerID,
		Counter:        counter,
		SentAtUnixNano: time.Now().UTC().UnixNano(),
	}
	nonce := encodeCounterNonce(counter)
	pkt.Ciphertext = chacha20Poly1305Seal(sendKey[:], nonce[:], plaintext, pkt.HeaderAAD())
	return pkt, nil
}

// OpenPacket verifies the anti-replay window and decrypts a ChaCha20-Poly1305 Packet from a peer.
// If the peer has ratcheted to KeyEpoch+1, OpenPacket automatically advances the local session keys.
func (n *Node) OpenPacket(pkt Packet) ([]byte, error) {
	n.mu.RLock()
	sess, ok := n.sessions[pkt.SenderID]
	n.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrSessionNotFound, pkt.SenderID)
	}

	sess.mu.Lock()
	defer sess.mu.Unlock()

	if pkt.SessionID != sess.SessionID {
		return nil, fmt.Errorf("%w: session id mismatch", ErrAuthFailed)
	}

	// Determine which recvKey applies before mutating replay state so tampered packets cannot advance the window.
	var recvKey [32]byte
	rotatedNow := false
	switch {
	case pkt.KeyEpoch == sess.KeyEpoch:
		recvKey = sess.RecvKey
	case pkt.KeyEpoch == sess.KeyEpoch+1:
		// Peer rotated session keys; derive next epoch keys to verify authenticity first.
		nextCK, k1, k2 := noiseHKDF3(sess.ChainingKey[:], []byte("rawgo-mesh-rekey-ratchet"))
		if sess.Initiator {
			recvKey = k2
		} else {
			recvKey = k1
		}
		nonce := encodeCounterNonce(pkt.Counter)
		pt, err := chacha20Poly1305Open(recvKey[:], nonce[:], pkt.Ciphertext, pkt.HeaderAAD())
		if err != nil {
			return nil, err
		}
		if err := sess.Replay.CheckAndAccept(pkt.Counter); err != nil {
			return nil, err
		}
		sess.PrevSendKey = sess.SendKey
		sess.PrevRecvKey = sess.RecvKey
		sess.HasPrevEpoch = true
		sess.ChainingKey = nextCK
		if sess.Initiator {
			sess.SendKey = k1
			sess.RecvKey = k2
		} else {
			sess.SendKey = k2
			sess.RecvKey = k1
		}
		sess.KeyEpoch = pkt.KeyEpoch
		sess.LastRotatedAt = time.Now().UTC()
		sess.RecvPackets++
		return pt, nil
	case pkt.KeyEpoch+1 == sess.KeyEpoch && sess.HasPrevEpoch:
		recvKey = sess.PrevRecvKey
	default:
		return nil, fmt.Errorf("%w: unsupported key epoch %d (current %d)", ErrAuthFailed, pkt.KeyEpoch, sess.KeyEpoch)
	}
	_ = rotatedNow

	nonce := encodeCounterNonce(pkt.Counter)
	pt, err := chacha20Poly1305Open(recvKey[:], nonce[:], pkt.Ciphertext, pkt.HeaderAAD())
	if err != nil {
		return nil, err
	}
	if err := sess.Replay.CheckAndAccept(pkt.Counter); err != nil {
		return nil, err
	}
	sess.RecvPackets++
	return pt, nil
}

// Sessions returns diagnostic snapshots for all active peer sessions.
func (n *Node) Sessions() []SessionInfo {
	n.mu.RLock()
	defer n.mu.RUnlock()
	out := make([]SessionInfo, 0, len(n.sessions))
	for _, s := range n.sessions {
		s.mu.Lock()
		out = append(out, SessionInfo{
			SessionID:     s.SessionID,
			LocalID:       s.LocalID,
			PeerID:        s.PeerID,
			Initiator:     s.Initiator,
			KeyEpoch:      s.KeyEpoch,
			SendCounter:   s.SendCounter,
			HighestRecv:   s.Replay.Highest(),
			SentPackets:   s.SentPackets,
			RecvPackets:   s.RecvPackets,
			EstablishedAt: s.EstablishedAt,
			LastRotatedAt: s.LastRotatedAt,
		})
		s.mu.Unlock()
	}
	return out
}

// NewMutualTLSConfig builds a zero-trust TLS 1.3 mutual-TLS (*tls.Config) using the local
// node's X.509 certificate and a RootCAs / ClientCAs pool populated from all registered peers.
func (n *Node) NewMutualTLSConfig() (*tls.Config, error) {
	n.mu.RLock()
	defer n.mu.RUnlock()

	cert, err := tls.X509KeyPair([]byte(n.identity.CertPEM), []byte(n.identity.KeyPEM))
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if n.identity.CertPEM != "" {
		pool.AppendCertsFromPEM([]byte(n.identity.CertPEM))
	}
	for _, p := range n.peers {
		if p.CertPEM != "" {
			pool.AppendCertsFromPEM([]byte(p.CertPEM))
		}
	}
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		RootCAs:      pool,
		ClientCAs:    pool,
		ClientAuth:   tls.RequireAndVerifyClientCert,
	}, nil
}

func computeInitTranscriptHash(initiatorID, responderID, ephPubHex, staticPubHex string, ts int64, ck [32]byte) [32]byte {
	h := sha256.New()
	h.Write([]byte(noiseProtocolLabel))
	h.Write([]byte("|init|"))
	h.Write([]byte(initiatorID))
	h.Write([]byte("|"))
	h.Write([]byte(responderID))
	h.Write([]byte("|"))
	h.Write([]byte(ephPubHex))
	h.Write([]byte("|"))
	h.Write([]byte(staticPubHex))
	var tsBuf [8]byte
	binary.BigEndian.PutUint64(tsBuf[:], uint64(ts))
	h.Write(tsBuf[:])
	h.Write(ck[:])
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

func computeRespTranscriptHash(sessionID, initiatorID, responderID, ephPubHex, staticPubHex string, ts int64, ck [32]byte) [32]byte {
	h := sha256.New()
	h.Write([]byte(noiseProtocolLabel))
	h.Write([]byte("|resp|"))
	h.Write([]byte(sessionID))
	h.Write([]byte("|"))
	h.Write([]byte(initiatorID))
	h.Write([]byte("|"))
	h.Write([]byte(responderID))
	h.Write([]byte("|"))
	h.Write([]byte(ephPubHex))
	h.Write([]byte("|"))
	h.Write([]byte(staticPubHex))
	var tsBuf [8]byte
	binary.BigEndian.PutUint64(tsBuf[:], uint64(ts))
	h.Write(tsBuf[:])
	h.Write(ck[:])
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

// -----------------------------------------------------------------------------
// Native RFC 8439 ChaCha20-Poly1305 & Noise HKDF-SHA256
// (Origin: github.com/ericsonweah/rawgo/primitives/crypto/chacha20poly1305.go & noise_kdf.go)
// -----------------------------------------------------------------------------

func noiseHKDF2(chainingKey, inputKeyMaterial []byte) (ck, k1 [32]byte) {
	prkMac := hmac.New(sha256.New, chainingKey)
	_, _ = prkMac.Write(inputKeyMaterial)
	prk := prkMac.Sum(nil)

	t1Mac := hmac.New(sha256.New, prk)
	_, _ = t1Mac.Write([]byte{0x01})
	t1 := t1Mac.Sum(nil)
	copy(ck[:], t1)

	t2Mac := hmac.New(sha256.New, prk)
	_, _ = t2Mac.Write(t1)
	_, _ = t2Mac.Write([]byte{0x02})
	t2 := t2Mac.Sum(nil)
	copy(k1[:], t2)
	return ck, k1
}

func noiseHKDF3(chainingKey, inputKeyMaterial []byte) (ck, k1, k2 [32]byte) {
	prkMac := hmac.New(sha256.New, chainingKey)
	_, _ = prkMac.Write(inputKeyMaterial)
	prk := prkMac.Sum(nil)

	t1Mac := hmac.New(sha256.New, prk)
	_, _ = t1Mac.Write([]byte{0x01})
	t1 := t1Mac.Sum(nil)
	copy(ck[:], t1)

	t2Mac := hmac.New(sha256.New, prk)
	_, _ = t2Mac.Write(t1)
	_, _ = t2Mac.Write([]byte{0x02})
	t2 := t2Mac.Sum(nil)
	copy(k1[:], t2)

	t3Mac := hmac.New(sha256.New, prk)
	_, _ = t3Mac.Write(t2)
	_, _ = t3Mac.Write([]byte{0x03})
	t3 := t3Mac.Sum(nil)
	copy(k2[:], t3)
	return ck, k1, k2
}

func encodeCounterNonce(counter uint64) [12]byte {
	var nonce [12]byte
	binary.LittleEndian.PutUint64(nonce[4:12], counter)
	return nonce
}

func quarterRound(a, b, c, d *uint32) {
	*a += *b
	*d = bits.RotateLeft32(*d^*a, 16)
	*c += *d
	*b = bits.RotateLeft32(*b^*c, 12)
	*a += *b
	*d = bits.RotateLeft32(*d^*a, 8)
	*c += *d
	*b = bits.RotateLeft32(*b^*c, 7)
}

func chacha20Block(key []byte, counter uint32, nonce []byte, out *[64]byte) {
	var s [16]uint32
	s[0] = 0x61707865
	s[1] = 0x3320646e
	s[2] = 0x79622d32
	s[3] = 0x6b206574
	for i := 0; i < 8; i++ {
		s[4+i] = binary.LittleEndian.Uint32(key[i*4 : (i+1)*4])
	}
	s[12] = counter
	s[13] = binary.LittleEndian.Uint32(nonce[0:4])
	s[14] = binary.LittleEndian.Uint32(nonce[4:8])
	s[15] = binary.LittleEndian.Uint32(nonce[8:12])

	w := s
	for i := 0; i < 10; i++ {
		quarterRound(&w[0], &w[4], &w[8], &w[12])
		quarterRound(&w[1], &w[5], &w[9], &w[13])
		quarterRound(&w[2], &w[6], &w[10], &w[14])
		quarterRound(&w[3], &w[7], &w[11], &w[15])
		quarterRound(&w[0], &w[5], &w[10], &w[15])
		quarterRound(&w[1], &w[6], &w[11], &w[12])
		quarterRound(&w[2], &w[7], &w[8], &w[13])
		quarterRound(&w[3], &w[4], &w[9], &w[14])
	}
	for i := 0; i < 16; i++ {
		binary.LittleEndian.PutUint32(out[i*4:(i+1)*4], w[i]+s[i])
	}
}

func chacha20XORKeyStream(dst, src, key, nonce []byte, initialCounter uint32) {
	var block [64]byte
	counter := initialCounter
	offset := 0
	for offset < len(src) {
		chacha20Block(key, counter, nonce, &block)
		counter++
		n := len(src) - offset
		if n > 64 {
			n = 64
		}
		for i := 0; i < n; i++ {
			dst[offset+i] = src[offset+i] ^ block[i]
		}
		offset += n
	}
}

func poly1305Sum(msg []byte, key *[32]byte) [16]byte {
	r0 := (binary.LittleEndian.Uint32(key[0:4])) & 0x3ffffff
	r1 := (binary.LittleEndian.Uint32(key[3:7]) >> 2) & 0x3ffff03
	r2 := (binary.LittleEndian.Uint32(key[6:10]) >> 4) & 0x3ffc0ff
	r3 := (binary.LittleEndian.Uint32(key[9:13]) >> 6) & 0x3f03fff
	r4 := (binary.LittleEndian.Uint32(key[12:16]) >> 8) & 0x00fffff

	s1, s2, s3, s4 := r1*5, r2*5, r3*5, r4*5
	var h0, h1, h2, h3, h4 uint32

	offset := 0
	for offset < len(msg) {
		var block [17]byte
		rem := len(msg) - offset
		if rem >= 16 {
			copy(block[:16], msg[offset:offset+16])
			block[16] = 1
			offset += 16
		} else {
			copy(block[:rem], msg[offset:])
			block[rem] = 1
			offset += rem
		}
		t0 := binary.LittleEndian.Uint32(block[0:4])
		t1 := binary.LittleEndian.Uint32(block[3:7]) >> 2
		t2 := binary.LittleEndian.Uint32(block[6:10]) >> 4
		t3 := binary.LittleEndian.Uint32(block[9:13]) >> 6
		t4 := (binary.LittleEndian.Uint32(block[12:16]) >> 8) | (uint32(block[16]) << 24)

		h0 += t0 & 0x3ffffff
		h1 += t1 & 0x3ffffff
		h2 += t2 & 0x3ffffff
		h3 += t3 & 0x3ffffff
		h4 += t4

		d0 := uint64(h0)*uint64(r0) + uint64(h1)*uint64(s4) + uint64(h2)*uint64(s3) + uint64(h3)*uint64(s2) + uint64(h4)*uint64(s1)
		d1 := uint64(h0)*uint64(r1) + uint64(h1)*uint64(r0) + uint64(h2)*uint64(s4) + uint64(h3)*uint64(s3) + uint64(h4)*uint64(s2)
		d2 := uint64(h0)*uint64(r2) + uint64(h1)*uint64(r1) + uint64(h2)*uint64(r0) + uint64(h3)*uint64(s4) + uint64(h4)*uint64(s3)
		d3 := uint64(h0)*uint64(r3) + uint64(h1)*uint64(r2) + uint64(h2)*uint64(r1) + uint64(h3)*uint64(r0) + uint64(h4)*uint64(s4)
		d4 := uint64(h0)*uint64(r4) + uint64(h1)*uint64(r3) + uint64(h2)*uint64(r2) + uint64(h3)*uint64(r1) + uint64(h4)*uint64(r0)

		c := uint32(d0 >> 26)
		h0 = uint32(d0) & 0x3ffffff
		d1 += uint64(c)
		c = uint32(d1 >> 26)
		h1 = uint32(d1) & 0x3ffffff
		d2 += uint64(c)
		c = uint32(d2 >> 26)
		h2 = uint32(d2) & 0x3ffffff
		d3 += uint64(c)
		c = uint32(d3 >> 26)
		h3 = uint32(d3) & 0x3ffffff
		d4 += uint64(c)
		c = uint32(d4 >> 26)
		h4 = uint32(d4) & 0x3ffffff
		h0 += c * 5
		c = h0 >> 26
		h0 &= 0x3ffffff
		h1 += c
	}

	c := h1 >> 26
	h1 &= 0x3ffffff
	h2 += c
	c = h2 >> 26
	h2 &= 0x3ffffff
	h3 += c
	c = h3 >> 26
	h3 &= 0x3ffffff
	h4 += c
	c = h4 >> 26
	h4 &= 0x3ffffff
	h0 += c * 5
	c = h0 >> 26
	h0 &= 0x3ffffff
	h1 += c

	g0 := h0 + 5
	c = g0 >> 26
	g0 &= 0x3ffffff
	g1 := h1 + c
	c = g1 >> 26
	g1 &= 0x3ffffff
	g2 := h2 + c
	c = g2 >> 26
	g2 &= 0x3ffffff
	g3 := h3 + c
	c = g3 >> 26
	g3 &= 0x3ffffff
	g4 := h4 + c - (1 << 26)

	mask := (g4 >> 31) - 1
	g0 &= mask
	g1 &= mask
	g2 &= mask
	g3 &= mask
	g4 &= mask
	invMask := ^mask
	h0 = (h0 & invMask) | g0
	h1 = (h1 & invMask) | g1
	h2 = (h2 & invMask) | g2
	h3 = (h3 & invMask) | g3
	h4 = (h4 & invMask) | g4

	w0 := uint64(h0) | (uint64(h1) << 26)
	w1 := (w0 >> 32) | (uint64(h2) << 20)
	w2 := (w1 >> 32) | (uint64(h3) << 14)
	w3 := (w2 >> 32) | (uint64(h4) << 8)

	f := uint64(uint32(w0)) + uint64(binary.LittleEndian.Uint32(key[16:20]))
	mac0 := uint32(f)
	f = uint64(uint32(w1)) + uint64(binary.LittleEndian.Uint32(key[20:24])) + (f >> 32)
	mac1 := uint32(f)
	f = uint64(uint32(w2)) + uint64(binary.LittleEndian.Uint32(key[24:28])) + (f >> 32)
	mac2 := uint32(f)
	f = uint64(uint32(w3)) + uint64(binary.LittleEndian.Uint32(key[28:32])) + (f >> 32)
	mac3 := uint32(f)

	var out [16]byte
	binary.LittleEndian.PutUint32(out[0:4], mac0)
	binary.LittleEndian.PutUint32(out[4:8], mac1)
	binary.LittleEndian.PutUint32(out[8:12], mac2)
	binary.LittleEndian.PutUint32(out[12:16], mac3)
	return out
}

func computePoly1305Tag(polyKey *[32]byte, aad, ciphertext []byte) [16]byte {
	aadPad := (16 - (len(aad) % 16)) % 16
	ctPad := (16 - (len(ciphertext) % 16)) % 16
	buf := make([]byte, 0, len(aad)+aadPad+len(ciphertext)+ctPad+16)
	buf = append(buf, aad...)
	if aadPad > 0 {
		buf = append(buf, make([]byte, aadPad)...)
	}
	buf = append(buf, ciphertext...)
	if ctPad > 0 {
		buf = append(buf, make([]byte, ctPad)...)
	}
	var lengths [16]byte
	binary.LittleEndian.PutUint64(lengths[0:8], uint64(len(aad)))
	binary.LittleEndian.PutUint64(lengths[8:16], uint64(len(ciphertext)))
	buf = append(buf, lengths[:]...)
	return poly1305Sum(buf, polyKey)
}

func chacha20Poly1305Seal(key, nonce, plaintext, aad []byte) []byte {
	var block0 [64]byte
	chacha20Block(key, 0, nonce, &block0)
	var polyKey [32]byte
	copy(polyKey[:], block0[:32])

	out := make([]byte, len(plaintext)+16)
	ct := out[:len(plaintext)]
	tagOut := out[len(plaintext):]
	chacha20XORKeyStream(ct, plaintext, key, nonce, 1)
	tag := computePoly1305Tag(&polyKey, aad, ct)
	copy(tagOut, tag[:])
	return out
}

func chacha20Poly1305Open(key, nonce, ciphertext, aad []byte) ([]byte, error) {
	if len(ciphertext) < 16 {
		return nil, ErrAuthFailed
	}
	ct := ciphertext[:len(ciphertext)-16]
	tag := ciphertext[len(ciphertext)-16:]

	var block0 [64]byte
	chacha20Block(key, 0, nonce, &block0)
	var polyKey [32]byte
	copy(polyKey[:], block0[:32])

	expectedTag := computePoly1305Tag(&polyKey, aad, ct)
	if subtle.ConstantTimeCompare(expectedTag[:], tag) != 1 {
		return nil, ErrAuthFailed
	}
	out := make([]byte, len(ct))
	chacha20XORKeyStream(out, ct, key, nonce, 1)
	return out, nil
}
