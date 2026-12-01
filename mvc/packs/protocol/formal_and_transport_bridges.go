package protocol

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/primitives/dijkstra"
	"github.com/ericsonweah/rawgo/primitives/disruptor"
	"github.com/ericsonweah/rawgo/primitives/fountain"
	"github.com/ericsonweah/rawgo/primitives/graphql"
	"github.com/ericsonweah/rawgo/primitives/kat"
	"github.com/ericsonweah/rawgo/primitives/ldpc"
	"github.com/ericsonweah/rawgo/primitives/netcalc"
	"github.com/ericsonweah/rawgo/primitives/polar"
	"github.com/ericsonweah/rawgo/primitives/quic"
	"github.com/ericsonweah/rawgo/primitives/stm"
	"github.com/ericsonweah/rawgo/primitives/webrtc"
)

// VerifyConsolidatedDomainPrimitives executes representative standalone graph & NetKAT primitives for the protocol pack.
func (p *Pack) VerifyConsolidatedDomainPrimitives(ctx context.Context) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rep1, err := kat.VerifyPacketPipelineNetKAT(kat.NetKATPipelineSpec{})
	if err != nil {
		return nil, err
	}
	spec2 := dijkstra.PresetDijkstraSpec("", "standalone-showcase")
	rep2, err := dijkstra.CertifyDijkstraArborescence(spec2)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"pack":          "protocol",
		"kat":           rep1,
		"dijkstra":      rep2,
		"all_certified": rep1 != nil && rep2 != nil,
	}, nil
}

// ============================================================================
// QUIC Connection Migration, 0-RTT Anti-Replay & WebTransport Datagrams
// ============================================================================

// QUICV030ProbeReport summarizes deterministic verification of QUIC RFC 9000 §9 connection migration,
// RFC 9001 0-RTT AntiReplayStrikeRegister tickets, and RFC 9221/9297 DATAGRAM frames.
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

// ProbeQUICV030MigrationZeroRTTAndDatagram exercises QUIC connection migration, 0-RTT anti-replay, and WebTransport datagrams.
func ProbeQUICV030MigrationZeroRTTAndDatagram() (*QUICV030ProbeReport, error) {
	initialPeer := &net.UDPAddr{IP: net.ParseIP("198.51.100.10"), Port: 44331}
	migratedPeer := &net.UDPAddr{IP: net.ParseIP("203.0.113.42"), Port: 55112}

	pm := quic.NewPathValidationManager(initialPeer, false)
	pm.MarkValidated(initialPeer)

	migrated, challenge := pm.OnAuthenticatedDatagram(migratedPeer, 1200)
	if !migrated || pm.MigrationCount() != 1 || pm.IsPathValidated(migratedPeer) {
		return nil, fmt.Errorf("protocol: expected unvalidated peer migration, got migrated=%v count=%d", migrated, pm.MigrationCount())
	}

	ampErr := pm.ConsumeSendBudget(migratedPeer, 3601)
	if !errors.Is(ampErr, quic.ErrAntiAmplificationLimit) {
		return nil, fmt.Errorf("protocol: expected ErrAntiAmplificationLimit, got %v", ampErr)
	}
	if err := pm.ConsumeSendBudget(migratedPeer, 1200); err != nil {
		return nil, fmt.Errorf("protocol: unexpected anti-amplification error within 3x budget: %w", err)
	}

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
	if err := pm.ConsumeSendBudget(migratedPeer, 8192); err != nil {
		return nil, fmt.Errorf("protocol: validated path rejected send budget: %w", err)
	}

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

	_, replayErr := store.AcceptZeroRTTEarlyData(earlyPkt, now.Add(3*time.Second))
	if !errors.Is(replayErr, quic.ErrZeroRTTReplayRejected) {
		return nil, fmt.Errorf("protocol: expected ErrZeroRTTReplayRejected on 0-RTT replay, got %v", replayErr)
	}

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

	tpRaw := quic.MarshalTransportParametersWithConfig(quic.TransportParameters{
		MaxIdleTimeoutMS:     30000,
		InitialMaxData:       1 << 20,
		MaxDatagramFrameSize: 1200,
	})
	parsedTP, err := quic.ParseTransportParameters(tpRaw)
	if err != nil || parsedTP.MaxDatagramFrameSize != 1200 {
		return nil, fmt.Errorf("protocol: transport parameter max_datagram_frame_size mismatch: tp=%+v err=%v", parsedTP, err)
	}

	const wtSessionStreamID uint64 = 4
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

// ============================================================================
// Systematic Raptor GF(256) FEC, Disruptor Diamond Pipeline & TL2 STM
// ============================================================================

// RaptorDisruptorSTMReport summarizes verification across fountain, disruptor, and stm.
type RaptorDisruptorSTMReport struct {
	FountainVersion                 string                     `json:"fountain_version"`
	DisruptorVersion                string                     `json:"disruptor_version"`
	STMVersion                      string                     `json:"stm_version"`
	RaptorSourceSymbolsK            int                        `json:"raptor_source_symbols_k"`
	RaptorPacketsDropped            int                        `json:"raptor_packets_dropped"`
	RaptorDecodeStats               fountain.RaptorDecodeStats `json:"raptor_decode_stats"`
	RaptorRecoveredExact            bool                       `json:"raptor_recovered_exact"`
	DiamondBatchEventsPublished     int                        `json:"diamond_batch_events_published"`
	DiamondStageOrderingVerified    bool                       `json:"diamond_stage_ordering_verified"`
	WorkPoolEventsProcessed         int64                      `json:"work_pool_events_processed"`
	STMAlwaysInvariantEnforced      bool                       `json:"stm_always_invariant_enforced"`
	STMTChanSelectAndTMapConsistent bool                       `json:"stm_tchan_select_and_tmap_consistent"`
	AllCertified                    bool                       `json:"all_certified"`
}

type diamondPacketEvent struct {
	SeqID       int64
	AmountMinor int64
	Journaled   atomic.Bool
	Replicated  atomic.Bool
}

// ProbeRaptorDisruptorAndSTMSuite runs the FEC, lock-free ring, and transactional memory suite.
func ProbeRaptorDisruptorAndSTMSuite(ctx context.Context) (*RaptorDisruptorSTMReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	payload := bytes.Repeat([]byte("RAWGO-RAPTOR-GF256-QUIC-DATAGRAM-FRAME|"), 36)
	raptorCfg := fountain.RaptorConfig{
		SymbolSize: 64,
		Seed:       20261116,
	}
	codec, err := fountain.NewSystematicRaptorCodec(payload, raptorCfg)
	if err != nil {
		return nil, fmt.Errorf("protocol/wave8: NewSystematicRaptorCodec: %w", err)
	}
	if !codec.VerifyPreCodeConstraints() {
		return nil, errors.New("protocol/wave8: Raptor pre-code matrix constraints A*C == [0; D] failed")
	}

	allPkts := codec.EncodeSourceAndRepair(codec.K)
	var surviving []fountain.RaptorPacket
	droppedSource := 0
	for i, pkt := range allPkts {
		if i < codec.K && i%2 == 1 {
			droppedSource++
			continue
		}
		surviving = append(surviving, pkt)
	}
	recovered, decStats, err := fountain.DecodeFromPacketsWithStats(surviving, codec.Config)
	if err != nil || !bytes.Equal(recovered, payload) {
		return nil, fmt.Errorf("protocol/wave8: Raptor decode failed after %d erasures: err=%v", droppedSource, err)
	}

	var orderingViolations atomic.Int64
	var businessSum atomic.Int64
	dp, err := disruptor.NewDiamondPipeline[*diamondPacketEvent](
		64,
		disruptor.ProducerSingle,
		disruptor.YieldingWaitStrategy{SpinTries: 64},
		func(ev **diamondPacketEvent, _ int64, _ bool) {
			(*ev).Journaled.Store(true)
		},
		func(ev **diamondPacketEvent, _ int64, _ bool) {
			(*ev).Replicated.Store(true)
		},
		func(ev **diamondPacketEvent, _ int64, _ bool) {
			item := *ev
			if !item.Journaled.Load() || !item.Replicated.Load() {
				orderingViolations.Add(1)
			}
			businessSum.Add(item.AmountMinor)
		},
	)
	if err != nil {
		return nil, fmt.Errorf("protocol/wave8: NewDiamondPipeline: %w", err)
	}
	dp.Start()

	const batchLen = 32
	batch := make([]*diamondPacketEvent, batchLen)
	var wantSum int64
	for i := 0; i < batchLen; i++ {
		amt := int64((i + 1) * 100)
		wantSum += amt
		batch[i] = &diamondPacketEvent{SeqID: int64(i), AmountMinor: amt}
	}
	_, hi := disruptor.PublishBatch(dp.Ring(), batch)
	dp.WaitUntilProcessed(hi)
	dp.Shutdown()

	diamondOK := orderingViolations.Load() == 0 &&
		businessSum.Load() == wantSum &&
		dp.BusinessCursor() == hi
	if !diamondOK {
		return nil, fmt.Errorf("protocol/wave8: DiamondPipeline invariant failed: violations=%d sum=%d/%d",
			orderingViolations.Load(), businessSum.Load(), wantSum)
	}

	wpRing, err := disruptor.NewRingBuffer[int64](64, disruptor.ProducerMulti, disruptor.YieldingWaitStrategy{SpinTries: 64})
	if err != nil {
		return nil, fmt.Errorf("protocol/wave8: NewRingBuffer(WorkPool): %w", err)
	}
	var wpSum atomic.Int64
	wp, err := disruptor.NewWorkPool[int64](wpRing, 3, func(ev *int64, _ int64) {
		wpSum.Add(*ev)
	})
	if err != nil {
		return nil, fmt.Errorf("protocol/wave8: NewWorkPool: %w", err)
	}
	wp.Start()
	vals := make([]int64, 24)
	var wantWPSum int64
	for i := range vals {
		vals[i] = int64(i + 1)
		wantWPSum += vals[i]
	}
	disruptor.PublishBatch(wpRing, vals)
	wp.Shutdown()
	if wp.ProcessedCount() != 24 || wpSum.Load() != wantWPSum {
		return nil, fmt.Errorf("protocol/wave8: WorkPool mismatch: processed=%d sum=%d/%d",
			wp.ProcessedCount(), wpSum.Load(), wantWPSum)
	}

	vaultA := stm.NewTVar[int64](5000)
	vaultB := stm.NewTVar[int64](5000)
	if err := stm.AlwaysInvariant(func(tx *stm.Tx) error {
		a := vaultA.Read(tx)
		b := vaultB.Read(tx)
		if a < 0 || b < 0 || a+b != 10000 {
			return errors.New("conservation or non-negativity violated")
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("protocol/wave8: AlwaysInvariant registration failed: %w", err)
	}

	_, badErr := stm.Atomically(func(tx *stm.Tx) error {
		vaultA.Write(tx, 4000)
		return nil
	})
	if !errors.Is(badErr, stm.ErrInvariantViolated) {
		return nil, fmt.Errorf("protocol/wave8: expected ErrInvariantViolated on unbalanced write, got %v", badErr)
	}

	highPrioCh := stm.NewTChan[string](4)
	lowPrioCh := stm.NewTChan[string](4)
	ledgerMap := stm.NewTMap[string, int64]()

	if _, err := stm.Atomically(func(tx *stm.Tx) error {
		vaultA.Write(tx, 3500)
		vaultB.Write(tx, 6500)
		ledgerMap.Put(tx, "ACCT-A", 3500)
		ledgerMap.Put(tx, "ACCT-B", 6500)
		return lowPrioCh.Send(tx, "SETTLED:1500")
	}); err != nil {
		return nil, fmt.Errorf("protocol/wave8: balanced STM commit failed: %w", err)
	}

	var selectedMsg string
	var mapTotal int64
	if _, err := stm.Atomically(func(tx *stm.Tx) error {
		if err := stm.OrElse(
			tx,
			func(inner *stm.Tx) error {
				msg, rErr := highPrioCh.Recv(inner)
				if rErr != nil {
					return rErr
				}
				selectedMsg = msg
				return nil
			},
			func(inner *stm.Tx) error {
				msg, rErr := lowPrioCh.Recv(inner)
				if rErr != nil {
					return rErr
				}
				selectedMsg = msg
				return nil
			},
		); err != nil {
			return err
		}
		va, okA := ledgerMap.Get(tx, "ACCT-A")
		vb, okB := ledgerMap.Get(tx, "ACCT-B")
		if !okA || !okB {
			return stm.Retry(tx)
		}
		mapTotal = va + vb
		return nil
	}); err != nil {
		return nil, fmt.Errorf("protocol/wave8: STM OrElse TChan/TMap read failed: %w", err)
	}
	stmOK := selectedMsg == "SETTLED:1500" && mapTotal == 10000
	if !stmOK {
		return nil, fmt.Errorf("protocol/wave8: unexpected STM result msg=%q total=%d", selectedMsg, mapTotal)
	}

	return &RaptorDisruptorSTMReport{
		FountainVersion:                 fountain.Version,
		DisruptorVersion:                disruptor.Version,
		STMVersion:                      stm.Version,
		RaptorSourceSymbolsK:            codec.K,
		RaptorPacketsDropped:            droppedSource,
		RaptorDecodeStats:               decStats,
		RaptorRecoveredExact:            true,
		DiamondBatchEventsPublished:     batchLen,
		DiamondStageOrderingVerified:    diamondOK,
		WorkPoolEventsProcessed:         wp.ProcessedCount(),
		STMAlwaysInvariantEnforced:      true,
		STMTChanSelectAndTMapConsistent: stmOK,
		AllCertified:                    true,
	}, nil
}

// ============================================================================
// Min-Plus Network Calculus PBOO & WebRTC STUN / ICE-Lite / DCEP DataChannels
// ============================================================================

// NetCalcWebRTCWave9Report summarizes network calculus PBOO and WebRTC DataChannel verification.
type NetCalcWebRTCWave9Report struct {
	NetCalcVersion             string  `json:"netcalc_version"`
	WebRTCVersion              string  `json:"webrtc_version"`
	TandemHopCount             int     `json:"tandem_hop_count"`
	PBOOEndToEndDelaySec       float64 `json:"pboo_end_to_end_delay_sec"`
	NaiveHopByHopDelaySec      float64 `json:"naive_hop_by_hop_delay_sec"`
	DelayReductionPct          float64 `json:"delay_reduction_pct"`
	PBOOStrictlyTighter        bool    `json:"pboo_strictly_tighter"`
	STUNIntegrityAndCRCOK      bool    `json:"stun_integrity_and_crc_ok"`
	ICELitePrflxSynthesized    bool    `json:"ice_lite_prflx_synthesized"`
	DCEPOpenRoundTripOK        bool    `json:"dcep_open_roundtrip_ok"`
	UDPDataChannelDelivered    bool    `json:"udp_datachannel_delivered"`
	UDPDataChannelMessagesRecv int     `json:"udp_datachannel_messages_recv"`
	AllCertified               bool    `json:"all_certified"`
}

// ProbeNetCalcPBOOAndWebRTCDataChannelSuite executes the network calculus & WebRTC DataChannel suite.
func ProbeNetCalcPBOOAndWebRTCDataChannelSuite(ctx context.Context) (*NetCalcWebRTCWave9Report, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	arrival, err := netcalc.NewConcaveArrivalCurve([]netcalc.AffineStage{
		{BurstB: 64_000, RateR: 1_000_000},
		{BurstB: 256_000, RateR: 400_000},
	})
	if err != nil {
		return nil, fmt.Errorf("protocol/wave9: NewConcaveArrivalCurve: %w", err)
	}
	hop1, err := netcalc.NewRateLatencyCurve(800_000, 0.004)
	if err != nil {
		return nil, err
	}
	hop2, err := netcalc.NewRateLatencyCurve(750_000, 0.005)
	if err != nil {
		return nil, err
	}
	hop3, err := netcalc.NewRateLatencyCurve(900_000, 0.003)
	if err != nil {
		return nil, err
	}
	conv12, err := netcalc.MinPlusConvolve(hop1, hop2)
	if err != nil || len(conv12.Segments) == 0 {
		return nil, fmt.Errorf("protocol/wave9: MinPlusConvolve: %w", err)
	}
	pbooRep, err := netcalc.AnalyzeTandemNetworkPBOO(arrival, []netcalc.PiecewiseLinearCurve{hop1, hop2, hop3})
	if err != nil || !pbooRep.StrictlyTighter || pbooRep.PBOOEndToEndDelay >= pbooRep.NaiveHopByHopDelay {
		return nil, fmt.Errorf("protocol/wave9: AnalyzeTandemNetworkPBOO failed: rep=%+v err=%v", pbooRep, err)
	}

	txID := [12]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}
	stunKey := []byte("ice-lite-secret-pwd-wave9")
	stunPkt, err := webrtc.EncodeSTUNBinding(webrtc.STUNBindingParams{
		MessageType:       webrtc.STUNBindingRequest,
		TransactionID:     txID,
		Username:          "srvUfrag:cliUfrag",
		MappedIP:          "203.0.113.42",
		MappedPort:        51420,
		Priority:          webrtc.ComputeCandidatePriority(webrtc.CandidateHost, 65535, 1),
		UseCandidate:      true,
		HasICEControlling: true,
		ICEControlling:    0xABCDEF0102030405,
		IntegrityKey:      stunKey,
	})
	if err != nil {
		return nil, fmt.Errorf("protocol/wave9: EncodeSTUNBinding: %w", err)
	}
	parsedSTUN, err := webrtc.ParseSTUNMessage(stunPkt, stunKey)
	if err != nil || !parsedSTUN.IntegrityOK || !parsedSTUN.FingerprintOK || parsedSTUN.MappedIP != "203.0.113.42" {
		return nil, fmt.Errorf("protocol/wave9: ParseSTUNMessage failed: parsed=%+v err=%v", parsedSTUN, err)
	}

	iceLite := webrtc.NewICELiteAgent("srvUfrag", string(stunKey), nil, nil)
	_, pair, err := iceLite.HandleConnectivityCheck(stunPkt, "198.51.100.77", 60001, time.Now())
	if err != nil || pair.Remote.Type != webrtc.CandidatePrflx {
		return nil, fmt.Errorf("protocol/wave9: ICELiteAgent.HandleConnectivityCheck failed: pair=%+v err=%v", pair, err)
	}

	dcepRaw, err := webrtc.EncodeDCEPOpen(webrtc.DCEPOpenMessage{
		ChannelType: webrtc.DCEPChannelReliable,
		Priority:    512,
		Label:       "fx-quotes-dc",
		Protocol:    "json-v1",
	})
	if err != nil {
		return nil, fmt.Errorf("protocol/wave9: EncodeDCEPOpen: %w", err)
	}
	dcepType, dcepDecoded, err := webrtc.DecodeDCEPMessage(dcepRaw)
	dcepOK := err == nil && dcepType == webrtc.DCEPMessageOpen && dcepDecoded.Label == "fx-quotes-dc" && dcepDecoded.Protocol == "json-v1"
	if !dcepOK {
		return nil, fmt.Errorf("protocol/wave9: DecodeDCEPMessage mismatch: type=%d msg=%+v err=%v", dcepType, dcepDecoded, err)
	}

	epA, err := webrtc.NewUDPDataChannelEndpoint("127.0.0.1:0", "ufragA", "pwdA-wave9-secret", 25*time.Millisecond)
	if err != nil {
		return nil, fmt.Errorf("protocol/wave9: NewUDPDataChannelEndpoint(A): %w", err)
	}
	defer func() { _ = epA.Close() }()

	epB, err := webrtc.NewUDPDataChannelEndpoint("127.0.0.1:0", "ufragB", "pwdB-wave9-secret", 25*time.Millisecond)
	if err != nil {
		return nil, fmt.Errorf("protocol/wave9: NewUDPDataChannelEndpoint(B): %w", err)
	}
	defer func() { _ = epB.Close() }()

	if _, err := epA.ConnectICE(runCtx, epB.LocalAddr(), "ufragB", "pwdB-wave9-secret"); err != nil {
		return nil, fmt.Errorf("protocol/wave9: epA.ConnectICE: %w", err)
	}
	if _, err := epB.ConnectICE(runCtx, epA.LocalAddr(), "ufragA", "pwdA-wave9-secret"); err != nil {
		return nil, fmt.Errorf("protocol/wave9: epB.ConnectICE: %w", err)
	}
	if err := epA.OpenChannel(runCtx, 1, webrtc.DCEPOpenMessage{
		ChannelType: webrtc.DCEPChannelReliable,
		Priority:    256,
		Label:       "telemetry",
		Protocol:    "rawgo-dc",
	}); err != nil {
		return nil, fmt.Errorf("protocol/wave9: epA.OpenChannel: %w", err)
	}

	msg1 := []byte("wave9-dc-ordered-1")
	msg2 := []byte("wave9-dc-ordered-2")
	deliv1, err := epA.Send(runCtx, 1, true, msg1)
	if err != nil || !deliv1 {
		return nil, fmt.Errorf("protocol/wave9: epA.Send(1): deliv=%v err=%v", deliv1, err)
	}
	deliv2, err := epA.Send(runCtx, 1, true, msg2)
	if err != nil || !deliv2 {
		return nil, fmt.Errorf("protocol/wave9: epA.Send(2): deliv=%v err=%v", deliv2, err)
	}

	var recv1, recv2 webrtc.DataChannelMessage
	select {
	case recv1 = <-epB.Messages():
	case <-runCtx.Done():
		return nil, fmt.Errorf("protocol/wave9: timeout receiving msg1: %w", runCtx.Err())
	}
	select {
	case recv2 = <-epB.Messages():
	case <-runCtx.Done():
		return nil, fmt.Errorf("protocol/wave9: timeout receiving msg2: %w", runCtx.Err())
	}
	dcOK := bytes.Equal(recv1.Data, msg1) && bytes.Equal(recv2.Data, msg2) && recv1.SSN == 0 && recv2.SSN == 1
	if !dcOK {
		return nil, fmt.Errorf("protocol/wave9: DataChannel payload mismatch: %+v / %+v", recv1, recv2)
	}

	return &NetCalcWebRTCWave9Report{
		NetCalcVersion:             "v" + netcalc.Version,
		WebRTCVersion:              "v" + webrtc.Version,
		TandemHopCount:             pbooRep.HopCount,
		PBOOEndToEndDelaySec:       pbooRep.PBOOEndToEndDelay,
		NaiveHopByHopDelaySec:      pbooRep.NaiveHopByHopDelay,
		DelayReductionPct:          pbooRep.DelayReductionPct,
		PBOOStrictlyTighter:        pbooRep.StrictlyTighter,
		STUNIntegrityAndCRCOK:      parsedSTUN.IntegrityOK && parsedSTUN.FingerprintOK,
		ICELitePrflxSynthesized:    pair.Remote.Type == webrtc.CandidatePrflx,
		DCEPOpenRoundTripOK:        dcepOK,
		UDPDataChannelDelivered:    dcOK,
		UDPDataChannelMessagesRecv: 2,
		AllCertified:               true,
	}, nil
}

// ============================================================================
// QC-LDPC Layered Min-Sum, 5G CA-SCL Polar & GraphQL APQ / @defer Security
// ============================================================================

// QCLDPCCASCLPolarGraphQLWave10Report summarizes QC-LDPC, CA-SCL Polar, and GraphQL security/APQ/@defer verification.
type QCLDPCCASCLPolarGraphQLWave10Report struct {
	LDPCVersion                   string  `json:"ldpc_version"`
	PolarVersion                  string  `json:"polar_version"`
	GraphQLVersion                string  `json:"graphql_version"`
	QCLDPCCodeLengthN             int     `json:"qc_ldpc_code_length_n"`
	QCLDPCDimensionK              int     `json:"qc_ldpc_dimension_k"`
	QCLDPCTannerGirth             int     `json:"qc_ldpc_tanner_girth"`
	QCLDPCUncodedChannelErrors    int     `json:"qc_ldpc_uncoded_channel_errors"`
	QCLDPCLayeredDecodedErrors    int     `json:"qc_ldpc_layered_decoded_errors"`
	QCLDPCLayeredSpeedupRatio     float64 `json:"qc_ldpc_layered_speedup_ratio"`
	PolarBlockLengthN             int     `json:"polar_block_length_n"`
	PolarDimensionK               int     `json:"polar_dimension_k"`
	PolarListSizeL                int     `json:"polar_list_size_l"`
	PolarCRCPassed                bool    `json:"polar_crc_passed"`
	PolarLazyClonesSaved          int     `json:"polar_lazy_clones_saved"`
	PolarRecoveredExactOK         bool    `json:"polar_recovered_exact_ok"`
	GraphQLValidComplexityCost    int     `json:"graphql_valid_complexity_cost"`
	GraphQLOverBudgetBlocked      bool    `json:"graphql_over_budget_blocked"`
	GraphQLFragmentCycleBlocked   bool    `json:"graphql_fragment_cycle_blocked"`
	GraphQLAPQMissThenHitVerified bool    `json:"graphql_apq_miss_then_hit_verified"`
	GraphQLDeferInitialHasNext    bool    `json:"graphql_defer_initial_has_next"`
	GraphQLDeferPatchCount        int     `json:"graphql_defer_patch_count"`
	AllCertified                  bool    `json:"all_certified"`
}

// ProbeQCLDPCCASCLPolarAndGraphQLSuite executes the QC-LDPC, CA-SCL Polar, and GraphQL security/APQ/@defer suite.
func ProbeQCLDPCCASCLPolarAndGraphQLSuite(ctx context.Context) (*QCLDPCCASCLPolarGraphQLWave10Report, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	ldpcCodec, err := ldpc.NewStandardQCLDPCCodec("1/2", 27)
	if err != nil {
		return nil, fmt.Errorf("protocol/wave10: NewStandardQCLDPCCodec: %w", err)
	}
	girth := ldpc.ComputeTannerGirth(ldpcCodec.ParityCheckMatrix())

	ebn0dB := 3.1
	esn0 := ldpcCodec.Rate() * math.Pow(10.0, ebn0dB/10.0)
	sigma := 1.0 / math.Sqrt(2.0*esn0)
	llrScale := 2.0 / (sigma * sigma)
	rng := rand.New(rand.NewSource(424242))

	const numFrames = 24
	uncodedErrs := 0
	layeredDecodedErrs := 0
	totalLayeredIters := 0
	totalFloodingIters := 0
	llr := make([]float64, ldpcCodec.CodeLengthN())
	msg := make([]uint8, ldpcCodec.DimensionK())

	for f := 0; f < numFrames; f++ {
		for i := range msg {
			msg[i] = uint8(rng.Intn(2))
		}
		cw, err := ldpcCodec.Encode(msg)
		if err != nil {
			return nil, fmt.Errorf("protocol/wave10: ldpc.Encode: %w", err)
		}
		if ldpcCodec.CheckSyndrome(cw) != 0 {
			return nil, fmt.Errorf("protocol/wave10: non-zero syndrome on fresh QC-LDPC codeword")
		}
		for j, bit := range cw {
			bpsk := 1.0
			if bit == 1 {
				bpsk = -1.0
			}
			y := bpsk + sigma*rng.NormFloat64()
			if (y < 0 && bit == 0) || (y >= 0 && bit == 1) {
				uncodedErrs++
			}
			llr[j] = llrScale * y
		}
		resLayered, err := ldpcCodec.DecodeLayeredMinSum(llr, 0.75, 30)
		if err != nil {
			return nil, fmt.Errorf("protocol/wave10: DecodeLayeredMinSum: %w", err)
		}
		for j := range cw {
			if resLayered.Codeword[j] != cw[j] {
				layeredDecodedErrs++
			}
		}
		resFlood, err := ldpcCodec.DecodeFloodingMinSum(llr, 0.75, 60)
		if err != nil {
			return nil, fmt.Errorf("protocol/wave10: DecodeFloodingMinSum: %w", err)
		}
		if resLayered.Converged && resFlood.Converged {
			totalLayeredIters += resLayered.Iterations
			totalFloodingIters += resFlood.Iterations
		}
	}
	speedup := 1.0
	if totalLayeredIters > 0 {
		speedup = float64(totalFloodingIters) / float64(totalLayeredIters)
	}

	polarCodec, err := polar.NewCASCLPolarCodec(polar.CASCLPolarConfig{
		N:            256,
		K:            128,
		CRCBits:      polar.CRC16,
		Construction: polar.ConstructionGA,
		DesignSNRdB:  2.5,
		Systematic:   true,
	})
	if err != nil {
		return nil, fmt.Errorf("protocol/wave10: NewCASCLPolarCodec: %w", err)
	}
	polarMsg := make([]uint8, 128)
	for i := range polarMsg {
		polarMsg[i] = uint8(rng.Intn(2))
	}
	polarCW, err := polarCodec.Encode(polarMsg)
	if err != nil {
		return nil, fmt.Errorf("protocol/wave10: polar.Encode: %w", err)
	}
	polarLLR := make([]float64, 256)
	polarSigma := 0.55
	polarScale := 2.0 / (polarSigma * polarSigma)
	for j, bit := range polarCW {
		bpsk := 1.0
		if bit == 1 {
			bpsk = -1.0
		}
		polarLLR[j] = polarScale * (bpsk + polarSigma*rng.NormFloat64())
	}
	polarRes, err := polarCodec.DecodeCASCL(polarLLR, 8)
	if err != nil {
		return nil, fmt.Errorf("protocol/wave10: DecodeCASCL: %w", err)
	}
	polarExactOK := polarRes.CRCPassed && bytes.Equal(polarRes.MessageBits, polarMsg) && bytes.Equal(polarRes.Codeword, polarCW)

	metricsType := graphql.NewObject(graphql.ObjectConfig{
		Name: "EdgeMetrics",
		Fields: graphql.FieldMap{
			"p99Micros": {Type: graphql.NewNonNull(graphql.GraphQLInt)},
			"fecGainDb": {Type: graphql.NewNonNull(graphql.GraphQLFloat)},
		},
	})
	routeType := graphql.NewObject(graphql.ObjectConfig{
		Name: "RouteNode",
		Fields: graphql.FieldMap{
			"id":     {Type: graphql.NewNonNull(graphql.GraphQLID)},
			"region": {Type: graphql.NewNonNull(graphql.GraphQLString)},
			"diagnostics": {
				Type: graphql.GraphQLString,
				Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
					src := p.Source.(map[string]any)
					return fmt.Sprintf("QUIC+QC-LDPC healthy in %v", src["region"]), nil
				},
			},
			"metrics": {
				Type: metricsType,
				Resolve: func(_ context.Context, _ graphql.ResolveParams) (any, error) {
					return map[string]any{"p99Micros": 420, "fecGainDb": 4.8}, nil
				},
			},
		},
	})
	queryType := graphql.NewObject(graphql.ObjectConfig{
		Name: "Query",
		Fields: graphql.FieldMap{
			"route": {
				Type: routeType,
				Args: graphql.ArgumentConfigMap{"id": {Type: graphql.NewNonNull(graphql.GraphQLID)}},
				Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
					return map[string]any{"id": fmt.Sprint(p.Args["id"]), "region": "us-east-va"}, nil
				},
			},
			"routes": {
				Type: graphql.NewNonNull(graphql.NewList(graphql.NewNonNull(routeType))),
				Args: graphql.ArgumentConfigMap{"first": {Type: graphql.GraphQLInt, DefaultValue: 4}},
				Resolve: func(_ context.Context, p graphql.ResolveParams) (any, error) {
					n := 2
					if f, ok := p.Args["first"].(int); ok && f > 0 && f <= 10 {
						n = f
					}
					out := make([]map[string]any, n)
					for i := 0; i < n; i++ {
						out[i] = map[string]any{"id": fmt.Sprintf("r-%d", i+1), "region": "eu-central-fra"}
					}
					return out, nil
				},
			},
		},
	})
	schema, err := graphql.NewSchema(graphql.SchemaConfig{Query: queryType, MaxDepth: 10})
	if err != nil {
		return nil, fmt.Errorf("protocol/wave10: graphql.NewSchema: %w", err)
	}

	secPolicy := graphql.QuerySecurityPolicy{
		MaxDepth:           5,
		MaxAliases:         4,
		MaxDirectives:      4,
		MaxRootFields:      3,
		MaxComplexity:      120,
		DefaultFieldWeight: 1,
		FieldWeights: map[string]int{
			"Query.routes":      3,
			"RouteNode.metrics": 5,
		},
	}
	validQuery := `query ListRoutes($n: Int = 5) { primary: routes(first: $n) { id region metrics { p99Micros } } }`
	secRep, err := graphql.AnalyzeQuerySecurity(schema, validQuery, "ListRoutes", nil, secPolicy)
	if err != nil {
		return nil, fmt.Errorf("protocol/wave10: AnalyzeQuerySecurity valid failed: %w", err)
	}
	_, overErr := graphql.AnalyzeQuerySecurity(schema, validQuery, "ListRoutes", map[string]any{"n": 40}, secPolicy)
	overBlocked := overErr != nil && strings.Contains(overErr.Error(), "MaxComplexity")

	cycleQuery := `query { route(id: "r1") { ...A } } fragment A on RouteNode { id ...B } fragment B on RouteNode { region ...A }`
	_, cycErr := graphql.AnalyzeQuerySecurity(schema, cycleQuery, "", nil, secPolicy)
	cycleBlocked := cycErr != nil && strings.Contains(cycErr.Error(), "within itself")

	apqStore := graphql.NewAPQStore(32)
	apqQuery := `query GetRoute($id: ID!) { route(id: $id) { id region } }`
	apqHash := graphql.ComputeQuerySHA256(apqQuery)
	missResp := graphql.ExecuteWithAPQ(ctx, schema, apqStore, graphql.Request{
		Variables:  map[string]any{"id": "edge-01"},
		Extensions: graphql.WithAPQExtension(apqHash),
	})
	regResp := graphql.ExecuteWithAPQ(ctx, schema, apqStore, graphql.Request{
		Query:      apqQuery,
		Variables:  map[string]any{"id": "edge-01"},
		Extensions: graphql.WithAPQExtension(apqHash),
	})
	hitResp := graphql.ExecuteWithAPQ(ctx, schema, apqStore, graphql.Request{
		Variables:  map[string]any{"id": "edge-02"},
		Extensions: graphql.WithAPQExtension(apqHash),
	})
	apqVerified := missResp.HasErrors() && !regResp.HasErrors() && !hitResp.HasErrors() && apqStore.Stats().Hits == 1

	deferQuery := `
		query StreamEdge {
			route(id: "edge-99") {
				id
				region
				... @defer(label: "diagPatch") {
					diagnostics
				}
				... @defer(label: "metricsPatch") {
					metrics { p99Micros fecGainDb }
				}
			}
		}
	`
	initPayload, patchesCh, err := graphql.ExecuteIncrementalDefer(ctx, schema, graphql.Request{
		Query:         deferQuery,
		OperationName: "StreamEdge",
	})
	if err != nil {
		return nil, fmt.Errorf("protocol/wave10: ExecuteIncrementalDefer: %w", err)
	}
	patchCount := 0
	for p := range patchesCh {
		if len(p.Errors) > 0 {
			return nil, fmt.Errorf("protocol/wave10: unexpected @defer patch error: %+v", p.Errors)
		}
		patchCount++
	}

	allOK := girth >= 6 &&
		uncodedErrs > 0 &&
		layeredDecodedErrs == 0 &&
		speedup > 1.3 &&
		polarExactOK &&
		polarRes.LazyClonesSaved > 0 &&
		overBlocked &&
		cycleBlocked &&
		apqVerified &&
		initPayload.HasNext &&
		patchCount == 2

	return &QCLDPCCASCLPolarGraphQLWave10Report{
		LDPCVersion:                   "v0.2.0",
		PolarVersion:                  "v0.2.0",
		GraphQLVersion:                "v0.3.0",
		QCLDPCCodeLengthN:             ldpcCodec.CodeLengthN(),
		QCLDPCDimensionK:              ldpcCodec.DimensionK(),
		QCLDPCTannerGirth:             girth,
		QCLDPCUncodedChannelErrors:    uncodedErrs,
		QCLDPCLayeredDecodedErrors:    layeredDecodedErrs,
		QCLDPCLayeredSpeedupRatio:     speedup,
		PolarBlockLengthN:             polarCodec.N(),
		PolarDimensionK:               polarCodec.K(),
		PolarListSizeL:                8,
		PolarCRCPassed:                polarRes.CRCPassed,
		PolarLazyClonesSaved:          polarRes.LazyClonesSaved,
		PolarRecoveredExactOK:         polarExactOK,
		GraphQLValidComplexityCost:    secRep.Complexity,
		GraphQLOverBudgetBlocked:      overBlocked,
		GraphQLFragmentCycleBlocked:   cycleBlocked,
		GraphQLAPQMissThenHitVerified: apqVerified,
		GraphQLDeferInitialHasNext:    initPayload.HasNext,
		GraphQLDeferPatchCount:        patchCount,
		AllCertified:                  allOK,
	}, nil
}
