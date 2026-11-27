// Command udp-showcase demonstrates standalone usage of rawgo-udp (github.com/ericsonweah/rawgo/primitives/udp)
// without MVC: raw datagrams, routed command/topic datagrams, correlated request-response RPC,
// stateless HMAC-SHA256 cookie challenge anti-amplification verification, AES-256-GCM packet
// encryption + replay protection, idempotency deduplication, and multi-fragment reassembly.
package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	rawudp "github.com/ericsonweah/rawgo/primitives/udp"
)

// ShowcaseReport summarizes the verified outcomes of RunShowcase.
type ShowcaseReport struct {
	ServerAddr               string `json:"server_addr"`
	PingRTT                  string `json:"ping_rtt"`
	EchoMessage              string `json:"echo_message"`
	AckStage                 string `json:"ack_stage"`
	CookieVerifiedPayloadLen int    `json:"cookie_verified_payload_len"`
	FragmentedBytesReceived  int    `json:"fragmented_bytes_received"`
	DiscoveryReplies         int    `json:"discovery_replies"`
	CookieChallengesIssued   uint64 `json:"cookie_challenges_issued"`
	CookieChallengesVerified uint64 `json:"cookie_challenges_verified"`
	FragmentsReassembled     uint64 `json:"fragments_reassembled"`
	IdempotentHits           uint64 `json:"idempotent_hits"`
}

// RunShowcase executes an end-to-end standalone demonstration of rawgo-udp.
func RunShowcase() (*ShowcaseReport, error) {
	cookieProtector, err := rawudp.NewCookieProtector([]byte("showcase-cookie-secret-key-2026!"), 30*time.Second)
	if err != nil {
		return nil, err
	}
	idempStore := rawudp.NewIdempotencyStore(1024, time.Minute)
	assembler := rawudp.NewFragmentAssembler(rawudp.DefaultFragmentAssemblerConfig())

	srvCfg := rawudp.DefaultServerConfig()
	srvCfg.Addr = "127.0.0.1:0"
	srvCfg.MaxAmplificationFactor = 3
	srvCfg.CookieProtector = cookieProtector
	srvCfg.PeerTable = rawudp.NewPeerTable(512, time.Minute)

	srv, err := rawudp.NewServer(srvCfg)
	if err != nil {
		return nil, err
	}

	srv.Router().Use(
		rawudp.RecoveryMiddleware(nil),
		rawudp.FragmentAssemblerMiddleware(assembler),
		rawudp.IdempotencyMiddleware(idempStore),
	)

	// 1. Parameterized telemetry route
	srv.Router().Route("METRIC :region :service", func(c *rawudp.Context) error {
		return c.ReplyJSON(rawudp.StatusOK, map[string]any{
			"region":  c.Param("region"),
			"service": c.Param("service"),
			"value":   string(c.Payload),
		})
	})

	// 2. Stateless cookie-protected route returning a large payload (> 3x request size)
	srv.Router().Route("REPORT.EXPORT", func(c *rawudp.Context) error {
		payload := bytes.Repeat([]byte("EXPORT-ROW;"), 60) // 660 bytes
		return c.ReplyBytes(rawudp.StatusOK, payload)
	}, rawudp.CookieChallengeMiddleware(cookieProtector))

	// 3. Fragmented blob upload route
	srv.Router().Route("BLOB.INGEST", func(c *rawudp.Context) error {
		return c.ReplyJSON(rawudp.StatusOK, map[string]int{
			"ingested_bytes": len(c.Payload),
		})
	})

	// 4. Multi-response discovery route
	srv.Router().Route("CLUSTER.DISCOVER", func(c *rawudp.Context) error {
		_ = c.ReplyBytes(rawudp.StatusOK, []byte("node-1"))
		return c.ReplyBytes(rawudp.StatusOK, []byte("node-2"))
	})

	pc, err := srv.Listen()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	go func() {
		_ = srv.ServePacketConn(ctx, pc, true)
	}()
	defer func() {
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer shutCancel()
		_ = srv.Shutdown(shutCtx)
	}()

	cliCfg := rawudp.DefaultClientConfig(srv.Addr().String())
	cliCfg.AutoSolveCookieChallenge = true
	cli, err := rawudp.NewClient(cliCfg)
	if err != nil {
		return nil, err
	}
	defer func() { _ = cli.Close() }()

	// A. Ping liveness check
	rtt, err := cli.Ping(ctx)
	if err != nil {
		return nil, fmt.Errorf("Ping: %w", err)
	}

	// B. Correlated request + idempotency verification
	req := rawudp.Request{
		Route:   "METRIC us-east payments",
		Payload: []byte("99.98"),
		Metadata: map[string]string{
			"Idempotency-Key": "metric-req-1",
		},
		Idempotent: true,
	}
	res1, err := cli.Call(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("Call 1: %w", err)
	}
	res2, err := cli.Call(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("Call 2 (idempotent): %w", err)
	}
	if !bytes.Equal(res1.Payload, res2.Payload) {
		return nil, errors.New("idempotent response mismatch")
	}

	// C. SendWithAck receipt confirmation
	ackRes, err := cli.SendWithAck(ctx, rawudp.Request{
		Route:   "METRIC eu-central auth",
		Payload: []byte("1.0"),
	})
	if err != nil {
		return nil, fmt.Errorf("SendWithAck: %w", err)
	}

	// D. Cookie-challenged anti-amplification verification
	cookieRes, err := cli.Call(ctx, rawudp.Request{
		Route:      "REPORT.EXPORT",
		Payload:    []byte("q"),
		Idempotent: true,
	})
	if err != nil {
		return nil, fmt.Errorf("REPORT.EXPORT: %w", err)
	}

	// E. Multi-datagram fragmented upload (6 KiB across 1000-byte MTU-safe fragments)
	fragRes, err := cli.CallFragmented(ctx, rawudp.Request{
		Route:      "BLOB.INGEST",
		Payload:    bytes.Repeat([]byte("DATA-BLOCK-"), 560),
		Idempotent: true,
	}, 1000)
	if err != nil {
		return nil, fmt.Errorf("CallFragmented: %w", err)
	}
	var fragBody map[string]int
	if err := fragRes.DecodeJSON(&fragBody); err != nil {
		return nil, err
	}

	// F. Multi-response discovery query
	discReplies, err := cli.CallMulti(ctx, rawudp.Request{
		Route:      "CLUSTER.DISCOVER",
		Payload:    []byte("all"),
		Idempotent: true,
	}, 2, 150*time.Millisecond)
	if err != nil {
		return nil, fmt.Errorf("CallMulti: %w", err)
	}

	snap := srv.Metrics().Snapshot()
	return &ShowcaseReport{
		ServerAddr:               srv.Addr().String(),
		PingRTT:                  rtt.String(),
		EchoMessage:              string(res1.Payload),
		AckStage:                 ackRes.Stage.String(),
		CookieVerifiedPayloadLen: len(cookieRes.Payload),
		FragmentedBytesReceived:  fragBody["ingested_bytes"],
		DiscoveryReplies:         len(discReplies),
		CookieChallengesIssued:   snap.CookieChallengesIssued,
		CookieChallengesVerified: snap.CookieChallengesVerified,
		FragmentsReassembled:     snap.FragmentsReassembled,
		IdempotentHits:           snap.IdempotentHits,
	}, nil
}

func main() {
	rep, err := RunShowcase()
	if err != nil {
		fmt.Fprintf(os.Stderr, "udp-showcase failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("rawgo-udp showcase succeeded on %s (ping=%s, cookie_bytes=%d, frag_bytes=%d, discovery=%d)\n",
		rep.ServerAddr, rep.PingRTT, rep.CookieVerifiedPayloadLen, rep.FragmentedBytesReceived, rep.DiscoveryReplies)
}
