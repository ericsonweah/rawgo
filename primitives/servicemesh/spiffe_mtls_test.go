package servicemesh_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/servicemesh"
)

func TestSPIFFEWorloadSVIDServerOnlyEKUAndMutualTLSHandshake(t *testing.T) {
	now := time.Now().UTC()
	ca, err := servicemesh.NewMeshTrustCA("acme.mesh.rawgo", 365*24*time.Hour, now)
	if err != nil {
		t.Fatalf("NewMeshTrustCA: %v", err)
	}
	srvSVID, err := servicemesh.IssueWorkloadSVID(ca, "env_prod", "payments-api", 12*time.Hour, now)
	if err != nil {
		t.Fatalf("IssueWorkloadSVID server: %v", err)
	}
	cliSVID, err := servicemesh.IssueWorkloadSVID(ca, "env_prod", "checkout-web", 12*time.Hour, now)
	if err != nil {
		t.Fatalf("IssueWorkloadSVID client: %v", err)
	}

	gotID, _, _, err := servicemesh.VerifyWorkloadPeerCert([]byte(cliSVID.LeafCertPEM), []byte(ca.CertPEM), "acme.mesh.rawgo", now)
	if err != nil || gotID != "spiffe://acme.mesh.rawgo/env/env_prod/svc/checkout-web" {
		t.Fatalf("VerifyWorkloadPeerCert: id=%q err=%v", gotID, err)
	}

	// Server-only ExtKeyUsageServerAuth SVID must also pass VerifyWorkloadPeerCert!
	serverOnlyPEM := issueServerOnlyEKULeaf(t, ca, "spiffe://acme.mesh.rawgo/env/env_prod/svc/grpc-edge", now)
	if spiffeID, _, _, sErr := servicemesh.VerifyWorkloadPeerCert(serverOnlyPEM, []byte(ca.CertPEM), "acme.mesh.rawgo", now); sErr != nil || !strings.HasSuffix(spiffeID, "/svc/grpc-edge") {
		t.Fatalf("expected ServerAuth-only workload SVID accepted, got id=%q err=%v", spiffeID, sErr)
	}

	// Rogue CA SVID must be rejected!
	rogueCA, _ := servicemesh.NewMeshTrustCA("acme.mesh.rawgo", 24*time.Hour, now)
	rogueSVID, _ := servicemesh.IssueWorkloadSVID(rogueCA, "env_prod", "intruder", time.Hour, now)
	if _, _, _, err := servicemesh.VerifyWorkloadPeerCert([]byte(rogueSVID.LeafCertPEM), []byte(ca.CertPEM), "acme.mesh.rawgo", now); err == nil {
		t.Fatalf("expected rogue CA SVID rejected")
	}

	srvTLS, err := servicemesh.BuildMutualTLSConfig(srvSVID, "acme.mesh.rawgo")
	if err != nil {
		t.Fatalf("BuildMutualTLSConfig server: %v", err)
	}
	cliTLS, err := servicemesh.BuildMutualTLSConfig(cliSVID, "acme.mesh.rawgo")
	if err != nil {
		t.Fatalf("BuildMutualTLSConfig client: %v", err)
	}

	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
			t.Errorf("expected verified peer certificate")
		}
		_, _ = w.Write([]byte("mtls-ok"))
	}))
	ts.TLS = srvTLS
	ts.StartTLS()
	defer ts.Close()

	httpCli := &http.Client{Transport: &http.Transport{TLSClientConfig: cliTLS}}
	resp, err := httpCli.Get(ts.URL)
	if err != nil {
		t.Fatalf("mTLS GET failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "mtls-ok" {
		t.Fatalf("unexpected mTLS body %q", string(body))
	}

	// Rogue TLS client must fail handshake!
	rogueTLS, _ := servicemesh.BuildMutualTLSConfig(rogueSVID, "acme.mesh.rawgo")
	rogueTLS.RootCAs = cliTLS.RootCAs
	rogueCli := &http.Client{Transport: &http.Transport{TLSClientConfig: rogueTLS}}
	if _, err := rogueCli.Get(ts.URL); err == nil {
		t.Fatalf("expected rogue mTLS client rejected during TLS 1.3 handshake")
	}
}

func issueServerOnlyEKULeaf(t *testing.T, ca servicemesh.MeshTrustCA, spiffeRaw string, now time.Time) []byte {
	t.Helper()
	caCertBlock, _ := pem.Decode([]byte(ca.CertPEM))
	caKeyBlock, _ := pem.Decode([]byte(ca.PrivateKeyPEM))
	caCert, err := x509.ParseCertificate(caCertBlock.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	caKey, err := x509.ParseECPrivateKey(caKeyBlock.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	leafPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(spiffeRaw)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(9001),
		Subject:      pkix.Name{CommonName: "grpc-edge"},
		NotBefore:    now.Add(-time.Minute),
		NotAfter:     now.Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		URIs:         []*url.URL{u},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &leafPriv.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func TestSSEStreamingFlushDynamicHopByHopStrippingShadowDrainAndCLI(t *testing.T) {
	releaseStream := make(chan struct{})
	upstreamSSE := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Nominated-Secret") != "" {
			http.Error(w, "RFC 9110 Connection hop-by-hop leaked!", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Connection", "keep-alive, X-Upstream-Internal")
		w.Header().Set("X-Upstream-Internal", "strip-me")
		w.WriteHeader(http.StatusOK)
		fl, _ := w.(http.Flusher)
		fmt.Fprint(w, "data: chunk-1\n\n")
		fl.Flush()
		<-releaseStream
		fmt.Fprint(w, "data: chunk-2\n\n")
		fl.Flush()
	}))
	defer upstreamSSE.Close()

	shadowEntered := make(chan struct{}, 2)
	shadowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case shadowEntered <- struct{}{}:
		default:
		}
		// Hang until shadow request context cancels on SidecarProxy.Shutdown!
		<-r.Context().Done()
	}))
	defer shadowSrv.Close()

	sc := servicemesh.NewSidecarProxy("edge-sse-1")
	ack := sc.ApplySnapshot(servicemesh.ResourceSnapshot{
		Version: "sse-v1",
		Clusters: []servicemesh.ClusterSpec{
			{
				Name:      "sse-up",
				Endpoints: []servicemesh.EndpointSpec{{ID: "sse-1", Address: strings.TrimPrefix(upstreamSSE.URL, "http://"), Weight: 10}},
			},
			{
				Name:      "hanging-shadow",
				Endpoints: []servicemesh.EndpointSpec{{ID: "sh-1", Address: strings.TrimPrefix(shadowSrv.URL, "http://"), Weight: 10}},
			},
		},
		Routes: []servicemesh.RouteSpec{{
			Name:          "sse-route",
			PathPrefix:    "/events",
			Targets:       []servicemesh.WeightedClusterTarget{{Cluster: "sse-up", Weight: 100}},
			MirrorCluster: "hanging-shadow",
			Timeout:       5 * time.Second,
		}},
	})
	if !ack.ACK {
		t.Fatalf("ApplySnapshot failed: %+v", ack)
	}

	proxySrv := httptest.NewServer(sc.ProxyHandler(servicemesh.ProxyOptions{
		ExecuteShadowRequests: true,
		ShadowTimeout:         5 * time.Second,
	}))
	defer proxySrv.Close()

	req, _ := http.NewRequest(http.MethodGet, proxySrv.URL+"/events", nil)
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Connection", "keep-alive, X-Nominated-Secret")
	req.Header.Set("X-Nominated-Secret", "do-not-forward")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		close(releaseStream)
		t.Fatalf("GET /events: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		close(releaseStream)
		resp.Body.Close()
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}
	if resp.Header.Get("X-Upstream-Internal") != "" {
		close(releaseStream)
		resp.Body.Close()
		t.Fatalf("expected response Connection-nominated X-Upstream-Internal stripped!")
	}

	// Read chunk-1 BEFORE closing releaseStream: proves immediate chunk flushing!
	firstLineCh := make(chan string, 1)
	go func() {
		br := bufio.NewReader(resp.Body)
		line, _ := br.ReadString('\n')
		firstLineCh <- line
	}()

	select {
	case line := <-firstLineCh:
		if !strings.Contains(line, "chunk-1") {
			close(releaseStream)
			resp.Body.Close()
			t.Fatalf("expected streamed chunk-1 immediately, got %q", line)
		}
	case <-time.After(400 * time.Millisecond):
		close(releaseStream)
		resp.Body.Close()
		t.Fatal("SSE chunk-1 stalled inside proxy without flushing!")
	}
	close(releaseStream)
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()

	// Wait for shadow request to be in-flight and verify Shutdown cancels it immediately (<250ms instead of 5s)!
	select {
	case <-shadowEntered:
	case <-time.After(time.Second):
		t.Fatal("shadow request never entered")
	}

	t0 := time.Now()
	shutCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := sc.Shutdown(shutCtx); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	if elapsed := time.Since(t0); elapsed > 400*time.Millisecond {
		t.Fatalf("expected Shutdown to cancel hanging shadow request quickly, took %v", elapsed)
	}

	// Verify standalone CLI subcommands (validate, ca-init, self-test)
	snapFile := filepath.Join(t.TempDir(), "mesh.json")
	snapJSON, _ := json.Marshal(servicemesh.ResourceSnapshot{
		Version:  "file-v1",
		Clusters: []servicemesh.ClusterSpec{{Name: "c1", Endpoints: []servicemesh.EndpointSpec{{ID: "e1", Address: "127.0.0.1:8080", Weight: 1}}}},
		Routes:   []servicemesh.RouteSpec{{Name: "r1", PathPrefix: "/", Targets: []servicemesh.WeightedClusterTarget{{Cluster: "c1", Weight: 1}}}},
	})
	_ = os.WriteFile(snapFile, snapJSON, 0o600)

	var out, errBuf bytes.Buffer
	if code := servicemesh.RunCLI(context.Background(), []string{"validate", "--file", snapFile, "--json"}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), `"valid": true`) {
		t.Fatalf("CLI validate failed: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}
	out.Reset()
	errBuf.Reset()
	if code := servicemesh.RunCLI(context.Background(), []string{"ca-init", "--trust-domain", "prod.mesh", "--json"}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), `"spiffe_id"`) {
		t.Fatalf("CLI ca-init failed: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}
	out.Reset()
	errBuf.Reset()
	if code := servicemesh.RunCLI(context.Background(), []string{"self-test", "--json"}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), `"status": "ok"`) {
		t.Fatalf("CLI self-test failed: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}
}

func FuzzCopyProxyHeaders(f *testing.F) {
	f.Add("keep-alive, X-Secret-Token", "X-Secret-Token", "secret", "X-Request-Id", "req-1")
	f.Add("Upgrade, , trailer", "Upgrade", "websocket", "Accept", "application/json")
	f.Fuzz(func(t *testing.T, connHdr, hopKey, hopVal, safeKey, safeVal string) {
		src := make(http.Header)
		if connHdr != "" {
			src.Set("Connection", connHdr)
		}
		if strings.TrimSpace(hopKey) != "" {
			src.Set(hopKey, hopVal)
		}
		if strings.TrimSpace(safeKey) != "" {
			src.Set(safeKey, safeVal)
		}
		dst := make(http.Header)
		servicemesh.CopyProxyHeaders(dst, src)
		if dst.Get("Connection") != "" || dst.Get("Transfer-Encoding") != "" || dst.Get("Upgrade") != "" {
			t.Fatalf("standard hop-by-hop header leaked into dst: %+v", dst)
		}
	})
}

func BenchmarkProxyHandlerPooledRoundTrip(b *testing.B) {
	sc := servicemesh.NewSidecarProxy("bench-sc")
	defer sc.Close()
	sc.ApplySnapshot(servicemesh.ResourceSnapshot{
		Version: "b1",
		Clusters: []servicemesh.ClusterSpec{{
			Name:      "up",
			Endpoints: []servicemesh.EndpointSpec{{ID: "e1", Address: "127.0.0.1:8080", Weight: 10}},
		}},
		Routes: []servicemesh.RouteSpec{{
			Name:       "r1",
			PathPrefix: "/v1",
			Targets:    []servicemesh.WeightedClusterTarget{{Cluster: "up", Weight: 100}},
		}},
	})

	payload := []byte(`{"ok":true}`)
	rt := roundTripFunc(func(_ *http.Request) (*http.Response, error) {
		hdr := make(http.Header)
		hdr.Set("Content-Type", "application/json")
		return &http.Response{
			StatusCode:    http.StatusOK,
			Header:        hdr,
			ContentLength: int64(len(payload)),
			Body:          io.NopCloser(bytes.NewReader(payload)),
		}, nil
	})
	h := sc.ProxyHandler(servicemesh.ProxyOptions{
		Transport:     rt,
		FlushInterval: -1,
	})

	req := httptest.NewRequest(http.MethodGet, "http://mesh.local/v1/items", nil)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("status=%d", rec.Code)
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}
