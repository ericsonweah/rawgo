package servicemesh_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/servicemesh"
)

func TestSPIFFEWorloadSVIDAndMutualTLSHandshake(t *testing.T) {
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
