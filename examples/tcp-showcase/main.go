package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"sync/atomic"
	"time"

	rawtcp "github.com/ericsonweah/rawgo/primitives/tcp"
)

// RunShowcase executes all five standalone rawgo-tcp demonstrations and returns a summary map.
func RunShowcase(ctx context.Context) (map[string]any, error) {
	results := make(map[string]any)

	// =========================================================================
	// 1. Standalone Raw-Stream TCP Server and Exclusive Client Checkout
	// =========================================================================
	rawSrvCfg := rawtcp.DefaultServerConfig()
	rawSrvCfg.RawHandler = func(ctx context.Context, conn *rawtcp.Conn) error {
		br := conn.Reader()
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				if errors.Is(err, io.EOF) {
					return nil
				}
				return err
			}
			if _, err := conn.RawConn().Write([]byte("RAW:" + line)); err != nil {
				return err
			}
		}
	}
	rawSrv, err := rawtcp.NewServer(rawSrvCfg)
	if err != nil {
		return nil, err
	}
	rawLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	go func() { _ = rawSrv.Serve(ctx, rawLn) }()
	defer func() { _ = rawSrv.Shutdown(ctx) }()

	rawClientCfg := rawtcp.DefaultClientConfig(rawLn.Addr().String())
	rawClientCfg.Framer = rawtcp.NewLineFramer('\n')
	rawClient, err := rawtcp.NewClient(rawClientCfg)
	if err != nil {
		return nil, err
	}
	defer rawClient.Close()

	exclConn, err := rawClient.AcquireExclusive(ctx)
	if err != nil {
		return nil, err
	}
	rawReply, err := exclConn.RoundTripFrame(ctx, []byte("HELLO-STREAM"))
	exclConn.Release()
	if err != nil {
		return nil, err
	}
	results["raw_stream"] = string(rawReply)

	// =========================================================================
	// 2. Framed, Routed Service with Middleware, Server Push & Structured Errors
	// =========================================================================
	appSrvCfg := rawtcp.DefaultServerConfig()
	appSrv, err := rawtcp.NewServer(appSrvCfg)
	if err != nil {
		return nil, err
	}
	idemStore := rawtcp.NewIdempotencyStore(time.Minute, 1000)
	streamAssembler := rawtcp.NewStreamAssembler(16, 1<<20, time.Minute)
	_ = appSrv.Router().Use(
		rawtcp.IdempotencyMiddleware(idemStore, appSrv.Metrics()),
		rawtcp.StreamAssemblerMiddleware(streamAssembler),
	)

	kv := make(map[string]string)
	kvGroup := appSrv.Router().Group("KV")
	kvGroup.Route("SET :ns/:key", func(c *rawtcp.Context) error {
		k := c.Param("ns") + "/" + c.Param("key")
		kv[k] = string(c.Envelope.Payload)
		_ = c.Conn.SendPush("KV.CHANGED", []byte(k), nil)
		return c.ReplyString(200, "STORED:"+k)
	})
	kvGroup.Route("GET :ns/:key", func(c *rawtcp.Context) error {
		k := c.Param("ns") + "/" + c.Param("key")
		v, ok := kv[k]
		if !ok {
			return c.ReplyError(rawtcp.ErrCodeRouteNotFound, "key not found: "+k)
		}
		return c.ReplyString(200, v)
	})

	// =========================================================================
	// 4. Cancellation, Reconnects, Uncertain Outcomes & Idempotent Replay Routes
	// =========================================================================
	var paymentCalls atomic.Int32
	appSrv.Router().Route("PAYMENT.DEBIT", func(c *rawtcp.Context) error {
		if paymentCalls.Add(1) == 1 {
			// Abruptly drop socket after receiving non-idempotent request!
			_ = c.Conn.Close()
			return nil
		}
		return c.ReplyString(200, "DEBITED")
	})

	var orderCalls atomic.Int32
	appSrv.Router().Route("ORDER.UPSERT", func(c *rawtcp.Context) error {
		n := orderCalls.Add(1)
		if n == 1 {
			// Drop socket right as 200 reply is emitted; IdempotencyMiddleware caches it.
			_ = c.Conn.Close()
		}
		return c.ReplyString(200, fmt.Sprintf("ORDER-OK-%d", n))
	})

	var streamReassembledBytes atomic.Int64
	appSrv.Router().Route("STREAM.BLOB", func(c *rawtcp.Context) error {
		streamReassembledBytes.Store(int64(len(c.Envelope.Payload)))
		return nil
	})
	appSrv.Router().Route("AUDIT.LOG", func(c *rawtcp.Context) error {
		return nil
	})

	appLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	go func() { _ = appSrv.Serve(ctx, appLn) }()
	defer func() { _ = appSrv.Shutdown(ctx) }()

	pushedCh := make(chan string, 2)
	appClientCfg := rawtcp.DefaultClientConfig(appLn.Addr().String())
	appClientCfg.RetryPolicy.RetryIdempotentOnUncertain = true
	appClientCfg.PushHandler = func(env *rawtcp.Envelope) {
		pushedCh <- env.Route + ":" + string(env.Payload)
	}
	appClient, err := rawtcp.NewClient(appClientCfg)
	if err != nil {
		return nil, err
	}
	defer appClient.Close()

	if _, err := appClient.Call(ctx, rawtcp.Request{Route: "KV SET tenants/acme", Payload: []byte("active")}); err != nil {
		return nil, err
	}
	getResp, err := appClient.Call(ctx, rawtcp.Request{Route: "KV GET tenants/acme"})
	if err != nil {
		return nil, err
	}
	results["routed_kv_get"] = string(getResp.Payload)
	results["server_push"] = <-pushedCh

	// Verify non-idempotent operation returns ErrUncertainOutcome without replay.
	_, debitErr := appClient.Call(ctx, rawtcp.Request{Route: "PAYMENT.DEBIT", Idempotent: false})
	results["uncertain_non_idempotent_blocked"] = errors.Is(debitErr, rawtcp.ErrUncertainOutcome) && paymentCalls.Load() == 1

	// Verify idempotent operation reconnects, replays, and receives deduplicated response.
	orderResp, err := appClient.Call(ctx, rawtcp.Request{
		Route:          "ORDER.UPSERT",
		Idempotent:     true,
		IdempotencyKey: "idem-order-1",
	})
	if err != nil {
		return nil, err
	}
	results["idempotent_replay"] = string(orderResp.Payload)

	// Verify protocol-level receipt acknowledgement (SendWithAck -> StageRemoteAcknowledged).
	ackResp, err := appClient.SendWithAck(ctx, rawtcp.Request{
		Route:   "AUDIT.LOG",
		Payload: []byte("audit-entry-1"),
	})
	if err != nil {
		return nil, err
	}
	results["protocol_ack_stage"] = ackResp.Stage.String()

	// Verify multi-chunk streaming reassembly via StreamAssemblerMiddleware.
	blob := bytes.Repeat([]byte("B"), 24<<10)
	if _, err := appClient.SendStream(ctx, "STREAM.BLOB", bytes.NewReader(blob), 8<<10); err != nil {
		return nil, err
	}
	_, _ = appClient.Ping(ctx)
	results["stream_reassembled_bytes"] = streamReassembledBytes.Load()

	// =========================================================================
	// 3. TLS and Mutual TLS (mTLS) with Verified Peer Identity & Authorization
	// =========================================================================
	caPEM, sCert, sKey, cCert, cKey, err := buildEphemeralPKI()
	if err != nil {
		return nil, err
	}
	mtlsSrvCfg := rawtcp.DefaultServerConfig()
	mtlsSrvCfg.ProductionMode = true
	mtlsSrvCfg.AllowInsecurePlaintext = false
	mtlsSrvCfg.TLS = &rawtcp.TLSConfig{
		CertPEM:    sCert,
		KeyPEM:     sKey,
		CAPEM:      caPEM,
		ClientAuth: tls.RequireAndVerifyClientCert,
	}
	mtlsSrv, err := rawtcp.NewServer(mtlsSrvCfg)
	if err != nil {
		return nil, err
	}
	_ = mtlsSrv.Router().Use(
		rawtcp.AuthMiddleware(nil, mtlsSrv.Metrics()),
		rawtcp.AuthorizeMiddleware(nil, mtlsSrv.Metrics()),
	)
	mtlsSrv.Router().Group("CLUSTER").WithMeta("required_role", "ops-admin").Route("STATUS", func(c *rawtcp.Context) error {
		return c.ReplyString(200, "mTLS-OK:"+c.Conn.Identity().Principal)
	})

	mtlsLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	go func() { _ = mtlsSrv.Serve(ctx, mtlsLn) }()
	defer func() { _ = mtlsSrv.Shutdown(ctx) }()

	mtlsClientCfg := rawtcp.DefaultClientConfig(mtlsLn.Addr().String())
	mtlsClientCfg.ProductionMode = true
	mtlsClientCfg.AllowInsecurePlaintext = false
	mtlsClientCfg.TLS = &rawtcp.TLSConfig{
		CertPEM:    cCert,
		KeyPEM:     cKey,
		CAPEM:      caPEM,
		ServerName: "localhost",
	}
	mtlsClient, err := rawtcp.NewClient(mtlsClientCfg)
	if err != nil {
		return nil, err
	}
	defer mtlsClient.Close()

	mtlsResp, err := mtlsClient.Call(ctx, rawtcp.Request{Route: "CLUSTER STATUS"})
	if err != nil {
		return nil, err
	}
	results["mtls_status"] = string(mtlsResp.Payload)

	// =========================================================================
	// 5. Custom Binary Protocol (LengthPrefixedFramer + OpcodeClassifier)
	// =========================================================================
	binSrvCfg := rawtcp.DefaultServerConfig()
	binSrvCfg.Framer = rawtcp.NewLengthPrefixedFramer(2)
	binSrvCfg.Classifier = rawtcp.OpcodeClassifier{Width: 2}
	binSrv, err := rawtcp.NewServer(binSrvCfg)
	if err != nil {
		return nil, err
	}
	binSrv.Router().OpcodeRoute(0x0042, func(c *rawtcp.Context) error {
		return c.Reply(200, bytes.ToUpper(c.Envelope.Payload))
	})
	binLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	go func() { _ = binSrv.Serve(ctx, binLn) }()
	defer func() { _ = binSrv.Shutdown(ctx) }()

	binClientCfg := rawtcp.DefaultClientConfig(binLn.Addr().String())
	binClientCfg.Framer = rawtcp.NewLengthPrefixedFramer(2)
	binClient, err := rawtcp.NewClient(binClientCfg)
	if err != nil {
		return nil, err
	}
	defer binClient.Close()

	binFrame := make([]byte, 2+len("binary-op"))
	binary.BigEndian.PutUint16(binFrame[:2], 0x0042)
	copy(binFrame[2:], "binary-op")
	binResp, err := binClient.Call(ctx, rawtcp.Request{Payload: binFrame})
	if err != nil {
		return nil, err
	}
	results["binary_opcode"] = string(binResp.Payload)

	return results, nil
}

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	res, err := RunShowcase(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "tcp-showcase error: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("RawGo TCP Showcase Complete: %+v\n", res)
}

func buildEphemeralPKI() (caPEM, sCert, sKey, cCert, cKey []byte, err error) {
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "RawGo Showcase CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	caCert, _ := x509.ParseCertificate(caDER)
	caPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})

	genLeaf := func(serial int64, cn, ou string, server bool) ([]byte, []byte, error) {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, nil, err
		}
		tmpl := &x509.Certificate{
			SerialNumber: big.NewInt(serial),
			Subject:      pkix.Name{CommonName: cn, OrganizationalUnit: []string{ou}},
			NotBefore:    time.Now().Add(-time.Hour),
			NotAfter:     time.Now().Add(time.Hour),
			KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
			IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
			DNSNames:     []string{"localhost"},
		}
		if server {
			tmpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
		} else {
			tmpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &k.PublicKey, caKey)
		if err != nil {
			return nil, nil, err
		}
		kDER, err := x509.MarshalECPrivateKey(k)
		if err != nil {
			return nil, nil, err
		}
		return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
			pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kDER}), nil
	}

	sCert, sKey, err = genLeaf(2, "localhost", "server", true)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	cCert, cKey, err = genLeaf(3, "node-agent-1", "ops-admin", false)
	return caPEM, sCert, sKey, cCert, cKey, err
}
