package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"time"

	"github.com/ericsonweah/rawgo/primitives/gossip"
	"github.com/ericsonweah/rawgo/primitives/netcalc"
	"github.com/ericsonweah/rawgo/primitives/phone"
	"github.com/ericsonweah/rawgo/primitives/quic"
	"github.com/ericsonweah/rawgo/primitives/router"
	"github.com/ericsonweah/rawgo/primitives/servicemesh"
	"github.com/ericsonweah/rawgo/primitives/sharding"
	"github.com/ericsonweah/rawgo/primitives/view"
)

// TelcoSliceTelemetry summarizes a 5G/6G Network Slice QoS and Min-Plus Network Calculus evaluation.
type TelcoSliceTelemetry struct {
	SliceID            string   `json:"slice_id"`
	SST                string   `json:"sst"`
	PBOOEndToEndMs     float64  `json:"pboo_end_to_end_ms"`
	HopByHopDelayMs    float64  `json:"hop_by_hop_delay_ms"`
	DelayReductionPct  float64  `json:"delay_reduction_pct"`
	MaxBacklogKB       float64  `json:"max_backlog_kb"`
	WFQDispatchOrder   []string `json:"wfq_dispatch_order"`
	URLLCServedFirst   bool     `json:"urllc_served_first"`
}

// TelcoAuditReport captures the complete verification of the Sovereign 5G/6G Core Network,
// E.164 Numbering Intelligence, QUIC 1-RTT Packet Protection & xDS Service Mesh Platform.
type TelcoAuditReport struct {
	CoreNetworkID             string              `json:"core_network_id"`
	E164NormalizedMSISDN      string              `json:"e164_normalized_msisdn"`
	E164Region                string              `json:"e164_region"`
	E164CountryName           string              `json:"e164_country_name"`
	EmergencyDetected         bool                `json:"emergency_detected"`
	OTPChallengeID            string              `json:"otp_challenge_id"`
	OTPVerified               bool                `json:"otp_verified"`
	AttestationTokenValid     bool                `json:"attestation_token_valid"`
	QUICVarIntRoundTrip       bool                `json:"quic_varint_round_trip"`
	QUIC1RTTSealedBytes       int                 `json:"quic_1rtt_sealed_bytes"`
	QUIC1RTTDecryptedMatch    bool                `json:"quic_1rtt_decrypted_match"`
	QUICRecoveredPacketNumber uint64              `json:"quic_recovered_packet_number"`
	MeshXDSVersion            string              `json:"mesh_xds_version"`
	MeshSelectedUPFEndpoint   string              `json:"mesh_selected_upf_endpoint"`
	MeshOutlierEjectedNode    string              `json:"mesh_outlier_ejected_node"`
	MeshShadowMirroredCount   int                 `json:"mesh_shadow_mirrored_count"`
	SliceQoS                  TelcoSliceTelemetry `json:"slice_qos"`
	GossipPhiAccrual          float64             `json:"gossip_phi_accrual"`
	GossipRefutedIncarnation  uint64              `json:"gossip_refuted_incarnation"`
	GossipMerkleConverged     bool                `json:"gossip_merkle_converged"`
	AssignedAMFShard          string              `json:"assigned_amf_shard"`
	ImportMapCSPHash          string              `json:"import_map_csp_hash"`
}

// TelcoCoreEngine orchestrates the 5G/6G Core Network subsystems.
type TelcoCoreEngine struct {
	CoreNetworkID     string
	TelephonyProvider *phone.MemoryTelephonyProvider
	Verifier          *phone.VerificationService
	ControlPlane      *servicemesh.ControlPlane
	Sidecar           *servicemesh.SidecarProxy
	AMFRing           *sharding.ConsistentRing
}

// NewTelcoCoreEngine initializes the 5G/6G Core Network with E.164 intelligence, xDS Service Mesh, and AMF consistent ring.
func NewTelcoCoreEngine() (*TelcoCoreEngine, error) {
	mem := phone.NewMemoryTelephonyProvider()
	verifier := phone.NewVerificationService(phone.VerificationConfig{
		CodeLength:    6,
		TTL:           5 * time.Minute,
		Cooldown:      30 * time.Second,
		SigningSecret: []byte("rawgo-sovereign-telco-5g-udm-ausf-secret-2026"),
		AppName:       "RawGo5GCoreAUSF",
		SMS:           mem,
		Voice:         mem,
	})

	cp := servicemesh.NewControlPlane()
	sidecar := servicemesh.NewSidecarProxy("smf-sidecar-eu-central-1")
	cp.RegisterSidecar(sidecar)

	ring := sharding.NewConsistentRing(32)
	ring.AddNode("amf-eu-frankfurt-01")
	ring.AddNode("amf-eu-zurich-02")
	ring.AddNode("amf-us-ashburn-03")
	ring.AddNode("amf-ap-tokyo-04")

	return &TelcoCoreEngine{
		CoreNetworkID:     "RAWGO-5G-SA-CORE-v2026.11",
		TelephonyProvider: mem,
		Verifier:          verifier,
		ControlPlane:      cp,
		Sidecar:           sidecar,
		AMFRing:           ring,
	}, nil
}

// RunAudit executes the end-to-end 5G/6G Core Network verification suite.
func (e *TelcoCoreEngine) RunAudit() (TelcoAuditReport, error) {
	ctx := context.Background()

	// 1. E.164 Subscriber MSISDN Parsing, Emergency Detection, OTP AUSF Challenge & HMAC Attestation (`primitives/phone`)
	parsed, err := phone.Parse("(415) 555-2671", "US")
	if err != nil {
		return TelcoAuditReport{}, fmt.Errorf("phone parse: %w", err)
	}
	emergRes, emergOK := phone.ValidateSpecialService("911", "US")
	if !emergOK || !emergRes.IsEmergency {
		return TelcoAuditReport{}, fmt.Errorf("expected 911 emergency detection")
	}

	ch, err := e.Verifier.StartVerification(ctx, phone.StartVerificationRequest{
		RawPhone:       parsed.E164,
		DefaultRegion:  "US",
		Channel:        phone.ChannelSMS,
		ClientIP:       "198.51.100.50",
		Purpose:        "5g-sim-esim-provisioning",
		ConsentGranted: true,
	})
	if err != nil {
		return TelcoAuditReport{}, fmt.Errorf("start verification: %w", err)
	}
	otpCode, ok := e.TelephonyProvider.LastOTPCodeFor(ch.Phone.E164)
	if !ok {
		return TelcoAuditReport{}, fmt.Errorf("missing OTP code for %s", ch.Phone.E164)
	}
	att, valRes, err := e.Verifier.CheckVerification(phone.CheckVerificationRequest{
		ChallengeID:   ch.ChallengeID,
		RawPhone:      parsed.E164,
		DefaultRegion: "US",
		Code:          otpCode,
	})
	if err != nil || !valRes.OwnershipVerified {
		return TelcoAuditReport{}, fmt.Errorf("check verification failed: %v", err)
	}
	attErr := e.Verifier.VerifyAttestation(att)

	// 2. QUIC 1-RTT N3/N9 Control-Plane Frame Encoding, HoL-Free Stream Multiplexing & Packet Sealing (`primitives/quic`)
	varIntBuf := quic.EncodeVarInt(nil, 15293)
	decodedVarInt, nVar, err := quic.DecodeVarInt(varIntBuf)
	if err != nil || nVar != len(varIntBuf) || decodedVarInt != 15293 {
		return TelcoAuditReport{}, fmt.Errorf("quic varint mismatch")
	}

	quicSecret := []byte("rawgo-5g-quic-1rtt-aead-key-2026")
	quicMux := quic.NewMultiplexer(quicSecret, 1200)
	now := time.Date(2026, 11, 9, 16, 0, 0, 0, time.UTC)

	pfcpPayload := []byte("PFCP-SESSION-ESTABLISHMENT-REQ|DNN=urllc.industrial.5g|QFI=1")
	pkt := quic.Packet{
		Header: quic.PacketHeader{
			Type:         quic.PacketTypeOneRTT,
			DestConnID:   0xdeadbeef01020304,
			SrcConnID:    0xCAFEBABE00000001,
			PacketNumber: 1024,
		},
		Frames: []quic.Frame{
			{
				Type: quic.FrameTypeStream,
				Stream: &quic.StreamFrame{
					StreamID: 4,
					Offset:   0,
					Fin:      true,
					Data:     pfcpPayload,
				},
			},
		},
	}
	sealedPkt := quic.SealPacket(pkt, quicSecret)
	quicMux.Congestion().OnPacketSent(1024, len(sealedPkt), now)
	quicMux.Congestion().OnAckReceived(quic.AckFrame{
		LargestAcked: 1024,
		AckDelay:     250 * time.Microsecond,
		Ranges:       []quic.AckRange{{Smallest: 1024, Largest: 1024}},
	}, now.Add(4*time.Millisecond))

	openedPkt, deliveredStreams, err := quicMux.IngestPacket(sealedPkt, now)
	if err != nil {
		return TelcoAuditReport{}, fmt.Errorf("quic ingest: %w", err)
	}

	// 3. xDS Service Mesh Control Plane, P2C + Peak-EWMA UPF Selection, Outlier Ejection & Shadow Mirroring (`primitives/servicemesh`)
	resps := e.ControlPlane.PublishSnapshot(servicemesh.ResourceSnapshot{
		Version: "2026.11.5g-upf-v1",
		Clusters: []servicemesh.ClusterSpec{
			{
				Name: "upf-n3-core",
				Endpoints: []servicemesh.EndpointSpec{
					{ID: "upf-eu-frankfurt-a", Address: "10.250.1.10:8805", Weight: 70},
					{ID: "upf-eu-frankfurt-b", Address: "10.250.1.11:8805", Weight: 30},
					{ID: "upf-eu-frankfurt-degraded", Address: "10.250.1.99:8805", Weight: 10},
				},
				OutlierPolicy: servicemesh.OutlierPolicy{
					Consecutive5xx:   2,
					BaseEjectionTime: 30 * time.Second,
					MaxEjectionTime:  120 * time.Second,
				},
			},
			{
				Name: "upf-shadow-telemetry-tap",
				Endpoints: []servicemesh.EndpointSpec{
					{ID: "upf-shadow-tap-01", Address: "10.250.9.90:8805", Weight: 100},
				},
			},
		},
		Routes: []servicemesh.RouteSpec{
			{
				Name:          "nnrf-upf-selection",
				PathPrefix:    "/nnrf-disc/v1/nf-instances",
				Targets:       []servicemesh.WeightedClusterTarget{{Cluster: "upf-n3-core", Weight: 100}},
				MirrorCluster: "upf-shadow-telemetry-tap",
			},
		},
	})
	if len(resps) == 0 || !resps[0].ACK {
		return TelcoAuditReport{}, fmt.Errorf("expected xDS ACK")
	}

	// Record Peak-EWMA latencies and trigger consecutive 5xx outlier ejection on degraded UPF node
	e.Sidecar.RecordOutcome("upf-n3-core", "upf-eu-frankfurt-a", 200, 1*time.Millisecond, now)
	e.Sidecar.RecordOutcome("upf-n3-core", "upf-eu-frankfurt-b", 200, 9*time.Millisecond, now)
	e.Sidecar.RecordOutcome("upf-n3-core", "upf-eu-frankfurt-degraded", 503, 95*time.Millisecond, now)
	e.Sidecar.RecordOutcome("upf-n3-core", "upf-eu-frankfurt-degraded", 503, 98*time.Millisecond, now)

	meshHTTPReq := httptest.NewRequest(http.MethodPost, "/nnrf-disc/v1/nf-instances/upf", nil)
	routeDec, err := e.Sidecar.RouteRequest(meshHTTPReq, now.Add(time.Second))
	if err != nil {
		return TelcoAuditReport{}, fmt.Errorf("servicemesh route: %w", err)
	}

	// 4. 5G Network Slice QoS: Min-Plus Network Calculus PBOO & Parekh-Gallager WFQ (`primitives/netcalc`)
	pboo, err := netcalc.ComparePayBurstsOnlyOnce(
		netcalc.ArrivalCurve{BurstSigma: 32_000, RateRho: 2_500_000},
		[]netcalc.ServiceCurve{
			{RateR: 25_000_000, LatencyT: 0.0004}, // gNodeB DU/CU
			{RateR: 40_000_000, LatencyT: 0.0003}, // Xn Transport Backhaul
			{RateR: 25_000_000, LatencyT: 0.0005}, // UPF N6 Edge Breakout
		},
	)
	if err != nil {
		return TelcoAuditReport{}, fmt.Errorf("netcalc pboo: %w", err)
	}
	wfq := netcalc.NewWFQScheduler()
	wfq.RegisterFlow("slice-mmtc-iot", 1.0)
	wfq.RegisterFlow("slice-embb-video", 4.0)
	wfq.RegisterFlow("slice-urllc-robotics", 20.0)

	wfq.Enqueue("pkt-mmtc-1", "slice-mmtc-iot", 512, 0.0)
	wfq.Enqueue("pkt-embb-1", "slice-embb-video", 1200, 0.0)
	wfq.Enqueue("pkt-urllc-1", "slice-urllc-robotics", 256, 0.0)

	var dispatchOrder []string
	for {
		pkt, ok := wfq.Dequeue()
		if !ok {
			break
		}
		dispatchOrder = append(dispatchOrder, pkt.PacketID)
	}

	// 5. Gossip Hayashibara Phi-Accrual gNodeB Heartbeat & 16-Bucket Merkle Anti-Entropy (`primitives/gossip`)
	det := gossip.NewPhiAccrualDetector(16, 8.0)
	for i := int64(0); i <= 10; i++ {
		det.RecordHeartbeat("gnodeb-frankfurt-sector-07", i*100)
	}
	phiVal := det.Phi("gnodeb-frankfurt-sector-07", 1450)

	swim := gossip.NewSWIMNode("amf-eu-frankfurt-01", "10.250.0.10:7946", 2)
	swim.ApplyUpdate(gossip.GossipUpdate{
		NodeID:      "amf-eu-frankfurt-01",
		Addr:        "10.250.0.10:7946",
		Status:      gossip.StatusSuspect,
		Incarnation: 1,
	})
	refutedInc := swim.Members()[0].Incarnation

	udmA := gossip.NewAntiEntropyStore("udm-eu-a")
	udmB := gossip.NewAntiEntropyStore("udm-eu-b")
	udmA.Put("imsi:"+parsed.E164, "slice=urllc-01;amf=amf-eu-frankfurt-01", 500)
	udmB.Put("imsi:"+parsed.E164, "slice=embb-default;amf=stale", 200)
	diffBuckets := udmA.DiffBuckets(udmB.ComputeDigest())
	udmB.Merge(udmA.EntriesForBuckets(diffBuckets))
	merkleConverged := udmA.ComputeDigest().RootHash == udmB.ComputeDigest().RootHash

	// 6. Bounded-Load Consistent Hash Ring for Subscriber IMSI -> AMF Shard Assignment (`primitives/sharding`)
	amfShard := e.AMFRing.LocateBounded("imsi:"+parsed.E164, map[string]int{
		"amf-eu-frankfurt-01": 12,
		"amf-eu-zurich-02":    9,
		"amf-us-ashburn-03":   15,
		"amf-ap-tokyo-04":     7,
	}, 1.25)
	if amfShard == "" {
		return TelcoAuditReport{}, fmt.Errorf("sharding locate returned empty shard")
	}

	return TelcoAuditReport{
		CoreNetworkID:             e.CoreNetworkID,
		E164NormalizedMSISDN:      parsed.E164,
		E164Region:                parsed.RegionISO2,
		E164CountryName:           parsed.CountryName,
		EmergencyDetected:         emergRes.IsEmergency,
		OTPChallengeID:            ch.ChallengeID,
		OTPVerified:               valRes.OwnershipVerified,
		AttestationTokenValid:     attErr == nil,
		QUICVarIntRoundTrip:       decodedVarInt == 15293,
		QUIC1RTTSealedBytes:       len(sealedPkt),
		QUIC1RTTDecryptedMatch:    bytes.Equal(deliveredStreams[4], pfcpPayload),
		QUICRecoveredPacketNumber: openedPkt.Header.PacketNumber,
		MeshXDSVersion:            e.Sidecar.ActiveVersion(),
		MeshSelectedUPFEndpoint:   routeDec.Endpoint.ID,
		MeshOutlierEjectedNode:    "upf-eu-frankfurt-degraded",
		MeshShadowMirroredCount:   len(e.Sidecar.MirroredEvents()),
		SliceQoS: TelcoSliceTelemetry{
			SliceID:           "S-NSSAI-01-URLLC-INDUSTRIAL",
			SST:               "URLLC (SST=2)",
			PBOOEndToEndMs:    pboo.PBOOEndToEndDelay * 1000.0,
			HopByHopDelayMs:   pboo.HopByHopDelaySec * 1000.0,
			DelayReductionPct: pboo.DelayReductionPct,
			MaxBacklogKB:      pboo.MaxEndToEndBacklog / 1000.0,
			WFQDispatchOrder:  dispatchOrder,
			URLLCServedFirst:  len(dispatchOrder) > 0 && dispatchOrder[0] == "pkt-urllc-1",
		},
		GossipPhiAccrual:         phiVal,
		GossipRefutedIncarnation: refutedInc,
		GossipMerkleConverged:    merkleConverged,
		AssignedAMFShard:         amfShard,
		ImportMapCSPHash:         view.FrontendImportMapCSPHash("/_frontend"),
	}, nil
}

// NewHTTPHandler wires the Sovereign 5G/6G Core Network routes using `primitives/router` and `primitives/view`.
func (e *TelcoCoreEngine) NewHTTPHandler() http.Handler {
	r := router.New()

	r.Get("/healthz", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":          "ok",
			"service":         "sovereign-telco-5g",
			"core_network_id": e.CoreNetworkID,
		})
	})

	r.Get("/api/telco/audit", func(w http.ResponseWriter, req *http.Request) {
		rep, err := e.RunAudit()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(rep)
	})

	r.Get("/api/telco/e164/:msisdn", func(w http.ResponseWriter, req *http.Request) {
		rawMSISDN := router.Param(req, "msisdn")
		region := req.URL.Query().Get("region")
		if region == "" {
			region = "US"
		}
		parsed, err := phone.Parse(rawMSISDN, strings.ToUpper(region))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		shard := e.AMFRing.LocateBounded("imsi:"+parsed.E164, map[string]int{
			"amf-eu-frankfurt-01": 10,
			"amf-eu-zurich-02":    10,
		}, 1.25)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"parsed":            parsed,
			"assigned_amf_node": shard,
			"quic_pn_sample":    hex.EncodeToString(quic.EncodeVarInt(nil, 4096)),
		})
	})

	r.Get("/", func(w http.ResponseWriter, req *http.Request) {
		rep, err := e.RunAudit()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		cspHash := view.FrontendImportMapCSPHash("/_frontend")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", fmt.Sprintf("default-src 'self'; script-src 'self' '%s'; style-src 'self' 'unsafe-inline'", cspHash))
		_, _ = fmt.Fprintf(w, `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <title>Sovereign 5G/6G Core Network, E.164 Intelligence, QUIC 1-RTT &amp; Service Mesh</title>
  %s
  <style>
    body { font-family: system-ui, -apple-system, sans-serif; background: #070b14; color: #e2e8f0; margin: 2rem; }
    .grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(320px, 1fr)); gap: 1.25rem; }
    .card { background: #111827; border: 1px solid #1f2937; border-radius: 10px; padding: 1.25rem; }
    .badge { display: inline-block; background: #065f46; color: #6ee7b7; padding: 0.2rem 0.6rem; border-radius: 999px; font-size: 0.78rem; font-weight: 600; }
    code { color: #38bdf8; }
  </style>
</head>
<body>
  <h1>Sovereign 5G/6G Core Network &amp; Service Mesh Platform</h1>
  <p><span class="badge">3GPP Rel-18 SA Core</span> <code>%s</code> | Subscriber E.164: <code>%s</code> | AMF Shard: <code>%s</code></p>
  <div class="grid">
    <section class="card">
      <h2>AUSF / UDM E.164 &amp; OTP Attestation</h2>
      <p>MSISDN: <code>%s</code> (%s)</p>
      <p>OTP Verified: <code>%v</code> | HMAC Attestation Valid: <code>%v</code></p>
      <p>Emergency Service Detection (911): <code>%v</code></p>
    </section>
    <section class="card">
      <h2>QUIC 1-RTT N3/N9 Packet Protection</h2>
      <p>Sealed Packet Size: <code>%d bytes</code> | Recovered PN: <code>%d</code></p>
      <p>AEAD + Header Protection Verified: <code>%v</code></p>
    </section>
    <section class="card">
      <h2>xDS Service Mesh &amp; Network Slice QoS</h2>
      <p>Selected UPF: <code>%s</code> (xDS %s, Shadow Mirrored: %d)</p>
      <p>PBOO Delay: <code>%.2f ms</code> vs Hop-by-Hop <code>%.2f ms</code> (<code>%.1f%%</code> reduction)</p>
      <p>WFQ URLLC First: <code>%v</code> (Order: <code>%s</code>)</p>
    </section>
  </div>
</body>
</html>`,
			view.FrontendImportMap("/_frontend"),
			html.EscapeString(rep.CoreNetworkID),
			html.EscapeString(rep.E164NormalizedMSISDN),
			html.EscapeString(rep.AssignedAMFShard),
			html.EscapeString(rep.E164NormalizedMSISDN),
			html.EscapeString(rep.E164Region),
			rep.OTPVerified,
			rep.AttestationTokenValid,
			rep.EmergencyDetected,
			rep.QUIC1RTTSealedBytes,
			rep.QUICRecoveredPacketNumber,
			rep.QUIC1RTTDecryptedMatch,
			html.EscapeString(rep.MeshSelectedUPFEndpoint),
			html.EscapeString(rep.MeshXDSVersion),
			rep.MeshShadowMirroredCount,
			rep.SliceQoS.PBOOEndToEndMs,
			rep.SliceQoS.HopByHopDelayMs,
			rep.SliceQoS.DelayReductionPct,
			rep.SliceQoS.URLLCServedFirst,
			html.EscapeString(strings.Join(rep.SliceQoS.WFQDispatchOrder, " -> ")),
		)
	})

	r.MustCompile()
	return r
}

func main() {
	eng, err := NewTelcoCoreEngine()
	if err != nil {
		panic(err)
	}
	if addr := os.Getenv("LISTEN_ADDR"); addr != "" {
		fmt.Printf("sovereign-telco-5g listening on %s\n", addr)
		if err := http.ListenAndServe(addr, eng.NewHTTPHandler()); err != nil {
			panic(err)
		}
		return
	}
	rep, err := eng.RunAudit()
	if err != nil {
		panic(err)
	}
	out, _ := json.MarshalIndent(rep, "", "  ")
	fmt.Println(string(out))
}
