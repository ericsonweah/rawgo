package protocol

import (
	"bytes"
	"context"
	"fmt"
	"time"

	"github.com/ericsonweah/rawgo/primitives/netcalc"
	"github.com/ericsonweah/rawgo/primitives/webrtc"
)

// NetCalcWebRTCWave9Report summarizes Protocol Pack Wave 9 verification:
//   - netcalc v0.2.0 (Min-Plus Piecewise-Linear Concave Arrival & Rate-Latency Service Curves,
//     MinPlusConvolve, and Pay-Burst-Only-Once Tandem Network Delay Tightness)
//   - webrtc v0.2.0 (RFC 8489 STUN HMAC-SHA1/CRC-32, RFC 8445 ICE-Lite prflx discovery,
//     RFC 8832 DCEP codec, and live loopback UDP DataChannel ordered delivery)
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

// ProbeNetCalcPBOOAndWebRTCDataChannelSuite executes the Protocol Pack Wave 9 network calculus & WebRTC DataChannel suite.
func ProbeNetCalcPBOOAndWebRTCDataChannelSuite(ctx context.Context) (*NetCalcWebRTCWave9Report, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	// 1. netcalc v0.2.0: Dual-token-bucket T-SPEC arrival + 3-hop tandem rate-latency min-plus PBOO
	arrival, err := netcalc.NewConcaveArrivalCurve([]netcalc.AffineStage{
		{BurstB: 64_000, RateR: 1_000_000}, // peak shaper
		{BurstB: 256_000, RateR: 400_000},  // sustainable token bucket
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

	// 2. webrtc v0.2.0: RFC 8489 STUN + ICE-Lite prflx + RFC 8832 DCEP + Live Loopback UDP DataChannel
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
