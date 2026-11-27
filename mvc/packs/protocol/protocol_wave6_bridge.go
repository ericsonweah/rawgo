package protocol

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/ericsonweah/rawgo/primitives/quic"
)

// QUICV030ProbeReport summarizes deterministic verification of QUIC v0.3.0 RFC 9000 §9
// PATH_CHALLENGE/PATH_RESPONSE connection migration & 3x anti-amplification, RFC 9001 0-RTT
// AntiReplayStrikeRegister + HKDF/AES-256-GCM tickets, and RFC 9221/9297 DATAGRAM frames.
type QUICV030ProbeReport struct {
	Version                       string `json:"version"`
	MigrationCount                int    `json:"migration_count"`
	AntiAmplificationEnforced     bool   `json:"anti_amplification_enforced"`
	PathChallengeResponseVerified bool   `json:"path_challenge_response_verified"`
	ZeroRTTFirstAccepted          bool   `json:"zero_rtt_first_accepted"`
	ZeroRTTReplayRejected         bool   `json:"zero_rtt_replay_rejected"`
	ZeroRTTUnsafeMethodRejected   bool   `json:"zero_rtt_unsafe_method_rejected"`
	NegotiatedMaxDatagramSize     uint64 `json:"negotiated_max_datagram_size"`
	WebTransportQuarterStreamID   uint64 `json:"webtransport_quarter_stream_id"`
	DatagramRoundTripVerified     bool   `json:"datagram_round_trip_verified"`
	AllVerified                   bool   `json:"all_verified"`
}

// ProbeQUICV030MigrationZeroRTTAndDatagram exercises QUIC v0.3.0 RFC 9000 §9 connection migration
// (PATH_CHALLENGE / PATH_RESPONSE + 3x anti-amplification budget), RFC 9001 0-RTT early data
// ticket sealing/opening with lock-sharded AntiReplayStrikeRegister enforcement, and RFC 9221/9297
// QUIC & WebTransport DATAGRAM frames.
func ProbeQUICV030MigrationZeroRTTAndDatagram() (*QUICV030ProbeReport, error) {
	// 1. RFC 9000 §9 Connection Migration + 3x Anti-Amplification + PATH_CHALLENGE / PATH_RESPONSE
	initialPeer := &net.UDPAddr{IP: net.ParseIP("198.51.100.10"), Port: 44331}
	migratedPeer := &net.UDPAddr{IP: net.ParseIP("203.0.113.42"), Port: 55112}

	pm := quic.NewPathValidationManager(initialPeer, false)
	pm.MarkValidated(initialPeer)

	migrated, challenge := pm.OnAuthenticatedDatagram(migratedPeer, 1200)
	if !migrated || pm.MigrationCount() != 1 || pm.IsPathValidated(migratedPeer) {
		return nil, fmt.Errorf("protocol: expected unvalidated peer migration, got migrated=%v count=%d", migrated, pm.MigrationCount())
	}

	// Unvalidated peer received 1200 bytes -> 3x budget is 3600 bytes; 3601 bytes must hit ErrAntiAmplificationLimit.
	ampErr := pm.ConsumeSendBudget(migratedPeer, 3601)
	if !errors.Is(ampErr, quic.ErrAntiAmplificationLimit) {
		return nil, fmt.Errorf("protocol: expected ErrAntiAmplificationLimit, got %v", ampErr)
	}
	if err := pm.ConsumeSendBudget(migratedPeer, 1200); err != nil {
		return nil, fmt.Errorf("protocol: unexpected anti-amplification error within 3x budget: %w", err)
	}

	// Verify wire encoding of PATH_CHALLENGE (0x1a) and PATH_RESPONSE (0x1b) frames.
	chalWire := quic.EncodeWireFrame(nil, quic.WireFrame{
		Type:     uint64(quic.FrameTypePathChallenge),
		PathData: challenge,
	})
	respWire := quic.EncodeWireFrame(nil, quic.WireFrame{
		Type:     uint64(quic.FrameTypePathResponse),
		PathData: challenge,
	})
	if len(chalWire) != 9 || chalWire[0] != byte(quic.FrameTypePathChallenge) ||
		len(respWire) != 9 || respWire[0] != byte(quic.FrameTypePathResponse) {
		return nil, fmt.Errorf("protocol: unexpected PATH_CHALLENGE/PATH_RESPONSE wire lengths %d/%d", len(chalWire), len(respWire))
	}

	if !pm.OnPathResponse(migratedPeer, challenge) || !pm.IsPathValidated(migratedPeer) {
		return nil, errors.New("protocol: PATH_RESPONSE failed to validate migrated peer address")
	}
	// Once validated, sending beyond the previous 3x limit succeeds cleanly.
	if err := pm.ConsumeSendBudget(migratedPeer, 8192); err != nil {
		return nil, fmt.Errorf("protocol: validated path rejected send budget: %w", err)
	}

	// 2. RFC 9001 0-RTT Early Data + Lock-Sharded AntiReplayStrikeRegister
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	strikeReg := quic.NewAntiReplayStrikeRegister(10*time.Minute, 4096)
	masterSecret := []byte("rawgo-quic-v030-zero-rtt-secret!")
	store, err := quic.NewZeroRTTTicketStore(masterSecret, 5*time.Minute, strikeReg)
	if err != nil {
		return nil, fmt.Errorf("protocol: NewZeroRTTTicketStore: %w", err)
	}
	ticket, err := store.IssueTicket("mvc-client-1", quic.NextProtoH3, 16384, now)
	if err != nil {
		return nil, fmt.Errorf("protocol: IssueTicket: %w", err)
	}

	dcid := []byte{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08}
	scid := []byte{0x11, 0x12, 0x13, 0x14, 0x15, 0x16, 0x17, 0x18}
	earlyPayload := []byte("GET /_packs/protocol/status")
	earlyPkt, err := quic.SealZeroRTTEarlyData(ticket, dcid, scid, 1, http.MethodGet, []quic.WireFrame{{
		Type: uint64(quic.FrameTypeStream),
		Stream: &quic.StreamFrame{
			StreamID: 0,
			Offset:   0,
			Fin:      true,
			Data:     earlyPayload,
		},
	}})
	if err != nil {
		return nil, fmt.Errorf("protocol: SealZeroRTTEarlyData: %w", err)
	}

	accepted, err := store.AcceptZeroRTTEarlyData(earlyPkt, now.Add(2*time.Second))
	if err != nil {
		return nil, fmt.Errorf("protocol: first AcceptZeroRTTEarlyData failed: %w", err)
	}
	if accepted.ClientID != "mvc-client-1" || len(accepted.Frames) != 1 || accepted.Frames[0].Stream == nil ||
		!bytes.Equal(accepted.Frames[0].Stream.Data, earlyPayload) {
		return nil, fmt.Errorf("protocol: unexpected AcceptedZeroRTTData: %+v", accepted)
	}

	// Second submission of the same 0-RTT packet MUST be rejected by AntiReplayStrikeRegister!
	_, replayErr := store.AcceptZeroRTTEarlyData(earlyPkt, now.Add(3*time.Second))
	if !errors.Is(replayErr, quic.ErrZeroRTTReplayRejected) {
		return nil, fmt.Errorf("protocol: expected ErrZeroRTTReplayRejected on 0-RTT replay, got %v", replayErr)
	}

	// Non-idempotent POST in 0-RTT MUST be rejected with ErrUnsafeZeroRTTMethod!
	ticket2, err := store.IssueTicket("mvc-client-2", quic.NextProtoH3, 16384, now)
	if err != nil {
		return nil, fmt.Errorf("protocol: IssueTicket 2: %w", err)
	}
	unsafePkt, err := quic.SealZeroRTTEarlyData(ticket2, dcid, scid, 1, http.MethodPost, []quic.WireFrame{{
		Type:     uint64(quic.FrameTypeDatagramLen),
		Datagram: []byte("mutating-early-write"),
	}})
	if err != nil {
		return nil, fmt.Errorf("protocol: SealZeroRTTEarlyData unsafe: %w", err)
	}
	_, unsafeErr := store.AcceptZeroRTTEarlyData(unsafePkt, now.Add(2*time.Second))
	if !errors.Is(unsafeErr, quic.ErrUnsafeZeroRTTMethod) {
		return nil, fmt.Errorf("protocol: expected ErrUnsafeZeroRTTMethod for 0-RTT POST, got %v", unsafeErr)
	}

	// 3. RFC 9221 QUIC DATAGRAM Transport Parameters + RFC 9297 WebTransport Quarter-Stream-ID Datagrams
	tpRaw := quic.MarshalTransportParametersWithConfig(quic.TransportParameters{
		MaxIdleTimeoutMS:     30000,
		InitialMaxData:       1 << 20,
		MaxDatagramFrameSize: 1200,
	})
	parsedTP, err := quic.ParseTransportParameters(tpRaw)
	if err != nil || parsedTP.MaxDatagramFrameSize != 1200 {
		return nil, fmt.Errorf("protocol: transport parameter max_datagram_frame_size mismatch: tp=%+v err=%v", parsedTP, err)
	}

	const wtSessionStreamID uint64 = 4 // bidirectional client-initiated CONNECT stream 4 => Quarter-Stream-ID 1
	appDgram := []byte("rawgo-wt-datagram-v030")
	wtEncoded := quic.EncodeWebTransportDatagram(wtSessionStreamID, appDgram)
	wireDgram := quic.EncodeWireFrame(nil, quic.WireFrame{
		Type:     uint64(quic.FrameTypeDatagramLen),
		Datagram: wtEncoded,
	})
	if len(wireDgram) == 0 || wireDgram[0] != byte(quic.FrameTypeDatagramLen) {
		return nil, fmt.Errorf("protocol: invalid RFC 9221 DATAGRAM_LEN wire frame: %x", wireDgram)
	}
	decodedSID, decodedPayload, err := quic.DecodeWebTransportDatagram(wtEncoded)
	if err != nil || decodedSID != wtSessionStreamID || !bytes.Equal(decodedPayload, appDgram) {
		return nil, fmt.Errorf("protocol: WebTransport datagram round-trip mismatch: sid=%d payload=%q err=%v", decodedSID, string(decodedPayload), err)
	}

	return &QUICV030ProbeReport{
		Version:                       quic.Version,
		MigrationCount:                pm.MigrationCount(),
		AntiAmplificationEnforced:     true,
		PathChallengeResponseVerified: true,
		ZeroRTTFirstAccepted:          true,
		ZeroRTTReplayRejected:         true,
		ZeroRTTUnsafeMethodRejected:   true,
		NegotiatedMaxDatagramSize:     parsedTP.MaxDatagramFrameSize,
		WebTransportQuarterStreamID:   wtSessionStreamID / 4,
		DatagramRoundTripVerified:     true,
		AllVerified:                   true,
	}, nil
}
