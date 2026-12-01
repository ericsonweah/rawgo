package acme

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

type remoteEdgeFixture struct {
	reg            *ChallengeRegistry
	httpPresented  atomic.Int64
	httpCleaned    atomic.Int64
	alpnPresented  atomic.Int64
	alpnCleaned    atomic.Int64
}

func (f *remoteEdgeFixture) PresentHTTP01(_ context.Context, _, token, keyAuth string) error {
	f.httpPresented.Add(1)
	f.reg.PresentHTTP01(token, keyAuth)
	return nil
}

func (f *remoteEdgeFixture) CleanUpHTTP01(_ context.Context, _, token string) error {
	f.httpCleaned.Add(1)
	f.reg.CleanUpHTTP01(token)
	return nil
}

func (f *remoteEdgeFixture) PresentTLSALPN01(_ context.Context, domain, keyAuth string, certPEM, keyPEM []byte) error {
	f.alpnPresented.Add(1)
	return f.reg.SetTLSALPN01CertPEM(domain, keyAuth, certPEM, keyPEM)
}

func (f *remoteEdgeFixture) CleanUpTLSALPN01(_ context.Context, domain string) error {
	f.alpnCleaned.Add(1)
	f.reg.CleanUpTLSALPN01(domain)
	return nil
}

func TestDistributedChallengeSolverHTTP01AndTLSALPN01(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	remoteReg := NewChallengeRegistry()
	fixture := &remoteEdgeFixture{reg: remoteReg}

	httpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen http: %v", err)
	}
	defer httpLn.Close()
	httpSrv := &http.Server{Handler: remoteReg.HTTP01Handler(http.NotFoundHandler())}
	go func() { _ = httpSrv.Serve(httpLn) }()
	defer httpSrv.Close()

	tlsLn, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
		MinVersion: tls.VersionTLS12,
		NextProtos: []string{ALPNProtocol, "http/1.1"},
		GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
			if c, ok := remoteReg.LookupTLSALPN01(hello.ServerName); ok {
				return c, nil
			}
			return nil, ErrChallengeNotFound
		},
	})
	if err != nil {
		t.Fatalf("listen tls: %v", err)
	}
	defer tlsLn.Close()
	tlsSrv := &http.Server{Handler: http.NotFoundHandler()}
	go func() { _ = tlsSrv.Serve(tlsLn) }()
	defer tlsSrv.Close()

	ca, err := StartLocalTestCA(LocalTestCAConfig{
		HTTP01TargetAddr:    httpLn.Addr().String(),
		TLSALPN01TargetAddr: tlsLn.Addr().String(),
	})
	if err != nil {
		t.Fatalf("StartLocalTestCA: %v", err)
	}
	defer ca.Close()

	// 1. Issue over remote HTTP-01 edge listener
	mgrHTTP, err := NewManager(ManagerConfig{
		DirectoryURL:       ca.DirectoryURL(),
		HostPolicy:         AllowDomains("edge-http.rawgo.test"),
		DistributedSolver:  fixture,
		PreferredChallenge: ChallengeHTTP01,
	})
	if err != nil {
		t.Fatalf("NewManager(HTTP-01): %v", err)
	}
	defer mgrHTTP.Shutdown(ctx)

	certHTTP, err := mgrHTTP.GetOrIssue(ctx, "edge-http.rawgo.test")
	if err != nil {
		t.Fatalf("GetOrIssue(HTTP-01): %v", err)
	}
	if certHTTP.Leaf == nil || certHTTP.Leaf.Subject.CommonName != "edge-http.rawgo.test" {
		t.Fatalf("unexpected HTTP-01 leaf: %+v", certHTTP.Leaf)
	}
	if fixture.httpPresented.Load() != 1 || fixture.httpCleaned.Load() != 1 {
		t.Fatalf("expected 1 HTTP-01 present + cleanup on remote edge, got %d/%d", fixture.httpPresented.Load(), fixture.httpCleaned.Load())
	}

	// 2. Issue over remote TLS-ALPN-01 edge listener
	mgrALPN, err := NewManager(ManagerConfig{
		DirectoryURL:       ca.DirectoryURL(),
		HostPolicy:         AllowDomains("edge-alpn.rawgo.test"),
		DistributedSolver:  fixture,
		PreferredChallenge: ChallengeTLSALPN01,
	})
	if err != nil {
		t.Fatalf("NewManager(TLS-ALPN-01): %v", err)
	}
	defer mgrALPN.Shutdown(ctx)

	certALPN, err := mgrALPN.GetOrIssue(ctx, "edge-alpn.rawgo.test")
	if err != nil {
		t.Fatalf("GetOrIssue(TLS-ALPN-01): %v", err)
	}
	if certALPN.Leaf == nil || certALPN.Leaf.Subject.CommonName != "edge-alpn.rawgo.test" {
		t.Fatalf("unexpected TLS-ALPN-01 leaf: %+v", certALPN.Leaf)
	}
	if fixture.alpnPresented.Load() != 1 || fixture.alpnCleaned.Load() != 1 {
		t.Fatalf("expected 1 TLS-ALPN-01 present + cleanup on remote edge, got %d/%d", fixture.alpnPresented.Load(), fixture.alpnCleaned.Load())
	}
}
