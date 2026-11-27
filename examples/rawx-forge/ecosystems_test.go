package rawxforge_test

import (
	"context"
	"crypto/tls"
	"io"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/examples/rawx-forge/agent"
	"github.com/ericsonweah/rawgo/examples/rawx-forge/control"
	"github.com/ericsonweah/rawgo/primitives/deploy"
	"github.com/ericsonweah/rawgo/primitives/queue"
)

func TestRawXForge_MultiEcosystemProfiles_StaticEdge_And_NodeSSR(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()

	profiles := control.SupportedEcosystemProfiles()
	if len(profiles) < 9 {
		t.Fatalf("expected at least 9 versioned rawx.profile/v1 presets, got %d", len(profiles))
	}

	tmpDir := t.TempDir()
	svc, err := control.Open(ctx, control.Options{
		DataDir: filepath.Join(tmpDir, "forge-control"),
	})
	if err != nil {
		t.Fatalf("control.Open: %v", err)
	}
	defer func() { _ = svc.App.Shutdown(context.Background()) }()

	const (
		tenantID = "acme-ecosystems"
		actorID  = "ops-lead"
		hostID   = "host-eco-1"
	)
	if err := svc.BootstrapOperator(ctx, tenantID, actorID); err != nil {
		t.Fatalf("BootstrapOperator: %v", err)
	}

	ha, err := agent.Start(ctx, agent.Options{
		HostID:               hostID,
		HostDir:              filepath.Join(tmpDir, "host-agent"),
		TrustedBuilderPubKey: svc.TrustedBuilderPub,
		DomainNames:          []string{"docs.forge.local", "ssr.forge.local"},
	})
	if err != nil {
		t.Fatalf("agent.Start: %v", err)
	}
	defer func() { _ = ha.Shutdown(context.Background()) }()

	if _, err := svc.EnrollHost(ctx, tenantID, actorID, hostID, ha.RPCAddr, ha.RootCAPool, ha.SetAuthorizedTokenHashes); err != nil {
		t.Fatalf("EnrollHost: %v", err)
	}
	if _, err := svc.StartWorkers(ctx, 2); err != nil {
		t.Fatalf("StartWorkers: %v", err)
	}

	waitJobDone := func(jobID string) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			j, ok := svc.App.Queue.Get(jobID)
			if ok && j.Status == queue.StatusCompleted {
				return
			}
			if ok && (j.Status == queue.StatusFailed || j.Status == queue.StatusUncertain) {
				t.Fatalf("job %s failed (%s): %s", jobID, j.Status, j.LastError)
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for job %s", jobID)
	}

	// 1. Deploy static-edge/v1 v1 -> promote v2 -> rollback to v1 over HTTP & HTTPS
	if _, err := svc.RegisterEnvironment(ctx, tenantID, actorID, "docs-proj", "docs-prod", hostID, "docs.forge.local", nil); err != nil {
		t.Fatalf("RegisterEnvironment docs-prod: %v", err)
	}
	rel1, err := svc.BuildAndAttestEcosystemRelease(ctx, control.BuildEcosystemReleaseRequest{
		TenantID:       tenantID,
		ActorID:        actorID,
		ProjectID:      "docs-proj",
		ReleaseID:      "docs-v1",
		ProfileName:    deploy.ProfileStaticEdgeV1,
		SourceRevision: "sha-docs-1",
		BundleFiles: map[string][]byte{
			"public/index.html":          []byte("<!doctype html><h1>Docs Release v1</h1>"),
			"public/main.11223344aa.css": []byte("body{color:#111}"),
		},
	})
	if err != nil {
		t.Fatalf("BuildAndAttestEcosystemRelease docs-v1: %v", err)
	}
	if _, hasSRI := rel1.Files["sri-manifest.json"]; !hasSRI {
		t.Fatalf("expected sri-manifest.json in static-edge/v1 release artifact")
	}

	j1, err := svc.TriggerDeploy(ctx, control.DeployRequest{
		TenantID: tenantID, ActorID: actorID, EnvID: "docs-prod", ReleaseID: "docs-v1", IdempotencyKey: "idem-docs-v1",
	})
	if err != nil {
		t.Fatalf("TriggerDeploy docs-v1: %v", err)
	}
	waitJobDone(j1.ID)

	tlsCli := &http.Client{
		Timeout: 3 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				RootCAs:    ha.RootCAPool,
				ServerName: "docs.forge.local",
			},
		},
	}
	getHTTPS := func(host, path string) (*http.Response, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+ha.HTTPSAddr+path, nil)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		req.Host = host
		resp, err := tlsCli.Do(req)
		if err != nil {
			t.Fatalf("HTTPS GET %s%s: %v", host, path, err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return resp, string(raw)
	}

	respV1, bodyV1 := getHTTPS("docs.forge.local", "/")
	if respV1.StatusCode != http.StatusOK || !strings.Contains(bodyV1, "Docs Release v1") {
		t.Fatalf("expected Docs Release v1, got %d: %q", respV1.StatusCode, bodyV1)
	}
	respCSS, _ := getHTTPS("docs.forge.local", "/main.11223344aa.css")
	if cc := respCSS.Header.Get("Cache-Control"); cc != "public, max-age=31536000, immutable" {
		t.Fatalf("expected immutable Cache-Control on fingerprinted CSS, got %q", cc)
	}

	// Promote docs-v2
	if _, err := svc.BuildAndAttestEcosystemRelease(ctx, control.BuildEcosystemReleaseRequest{
		TenantID:       tenantID,
		ActorID:        actorID,
		ProjectID:      "docs-proj",
		ReleaseID:      "docs-v2",
		ProfileName:    deploy.ProfileStaticEdgeV1,
		SourceRevision: "sha-docs-2",
		BundleFiles: map[string][]byte{
			"public/index.html": []byte("<!doctype html><h1>Docs Release v2</h1>"),
		},
	}); err != nil {
		t.Fatalf("BuildAndAttestEcosystemRelease docs-v2: %v", err)
	}
	j2, err := svc.TriggerDeploy(ctx, control.DeployRequest{
		TenantID: tenantID, ActorID: actorID, EnvID: "docs-prod", ReleaseID: "docs-v2", IdempotencyKey: "idem-docs-v2",
	})
	if err != nil {
		t.Fatalf("TriggerDeploy docs-v2: %v", err)
	}
	waitJobDone(j2.ID)
	_, bodyV2 := getHTTPS("docs.forge.local", "/")
	if !strings.Contains(bodyV2, "Docs Release v2") {
		t.Fatalf("expected Docs Release v2 after promotion, got %q", bodyV2)
	}

	// Rollback docs-prod to docs-v1
	jRB, err := svc.TriggerRollback(ctx, control.RollbackRequest{
		TenantID: tenantID, ActorID: actorID, EnvID: "docs-prod", TargetReleaseID: "docs-v1",
	})
	if err != nil {
		t.Fatalf("TriggerRollback docs-v1: %v", err)
	}
	waitJobDone(jRB.ID)
	_, bodyAfterRB := getHTTPS("docs.forge.local", "/")
	if !strings.Contains(bodyAfterRB, "Docs Release v1") {
		t.Fatalf("expected Docs Release v1 after rollback, got %q", bodyAfterRB)
	}

	// Verify Ed25519 build + attestation of polyglot rawpress-fcgi/v1 and rawpy-bridge/v1 releases!
	if _, err := svc.BuildAndAttestEcosystemRelease(ctx, control.BuildEcosystemReleaseRequest{
		TenantID:       tenantID,
		ActorID:        actorID,
		ProjectID:      "rawpress-site",
		ReleaseID:      "rp-fcgi-v1",
		ProfileName:    deploy.ProfileRawPressFCGIV1,
		SourceRevision: "sha-rp-fcgi-1",
		BundleFiles: map[string][]byte{
			"public/index.php": []byte("<?php echo json_encode(['ok' => true, 'sapi' => PHP_SAPI]);\n"),
		},
	}); err != nil {
		t.Fatalf("BuildAndAttestEcosystemRelease rawpress-fcgi/v1: %v", err)
	}
	if _, err := svc.BuildAndAttestEcosystemRelease(ctx, control.BuildEcosystemReleaseRequest{
		TenantID:       tenantID,
		ActorID:        actorID,
		ProjectID:      "rawpy-worker",
		ReleaseID:      "rpy-v1",
		ProfileName:    deploy.ProfileRawPyBridgeV1,
		SourceRevision: "sha-rpy-1",
		BundleFiles: map[string][]byte{
			"worker.py": []byte("print('rawpy-bridge/v1 ready')\n"),
		},
	}); err != nil {
		t.Fatalf("BuildAndAttestEcosystemRelease rawpy-bridge/v1: %v", err)
	}

	// 2. If host has `node` toolchain installed, exercise real node-ssr/v1 deployment end-to-end!
	if _, err := exec.LookPath("node"); err == nil {
		if _, err := svc.RegisterEnvironment(ctx, tenantID, actorID, "ssr-proj", "ssr-prod", hostID, "ssr.forge.local", nil); err != nil {
			t.Fatalf("RegisterEnvironment ssr-prod: %v", err)
		}
		nodeMJS := `import http from 'node:http';
const addr = process.env.WORKLOAD_HTTP_ADDR || ('127.0.0.1:' + (process.env.PORT || '3000'));
const [host, portStr] = addr.split(':');
const srv = http.createServer((req, res) => {
  if (req.url === '/healthz') {
    res.writeHead(200, {'Content-Type': 'application/json'});
    res.end(JSON.stringify({ok: true, profile: 'node-ssr/v1'}));
    return;
  }
  res.writeHead(200, {'Content-Type': 'application/json'});
  res.end(JSON.stringify({ecosystem: 'node-ssr/v1', release: process.env.WORKLOAD_RELEASE_VERSION}));
});
srv.listen(Number(portStr), host);
process.on('SIGTERM', () => srv.close(() => process.exit(0)));
`
		if _, err := svc.BuildAndAttestEcosystemRelease(ctx, control.BuildEcosystemReleaseRequest{
			TenantID:                 tenantID,
			ActorID:                  actorID,
			ProjectID:                "ssr-proj",
			ReleaseID:                "ssr-v1",
			ProfileName:              deploy.ProfileNodeSSRV1,
			SourceRevision:           "sha-node-1",
			NetworkProtocolsOverride: []string{"http"},
			BundleFiles: map[string][]byte{
				"server.mjs": []byte(nodeMJS),
			},
		}); err != nil {
			t.Fatalf("BuildAndAttestEcosystemRelease node-ssr/v1: %v", err)
		}

		jNode, err := svc.TriggerDeploy(ctx, control.DeployRequest{
			TenantID: tenantID, ActorID: actorID, EnvID: "ssr-prod", ReleaseID: "ssr-v1", IdempotencyKey: "idem-ssr-v1",
		})
		if err != nil {
			t.Fatalf("TriggerDeploy ssr-v1: %v", err)
		}
		waitJobDone(jNode.ID)

		httpCli := &http.Client{Timeout: 3 * time.Second}
		reqNode, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+ha.HTTPAddr+"/render", nil)
		reqNode.Host = "ssr.forge.local"
		respNode, err := httpCli.Do(reqNode)
		if err != nil {
			t.Fatalf("GET ssr.forge.local: %v", err)
		}
		rawNode, _ := io.ReadAll(respNode.Body)
		_ = respNode.Body.Close()
		if respNode.StatusCode != http.StatusOK || !strings.Contains(string(rawNode), `"ecosystem":"node-ssr/v1"`) {
			t.Fatalf("unexpected node-ssr/v1 response %d: %s", respNode.StatusCode, string(rawNode))
		}
	}
}
