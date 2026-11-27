package control_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
	rawtcp "github.com/ericsonweah/rawgo/primitives/tcp"
	rawudp "github.com/ericsonweah/rawgo/primitives/udp"
	rawws "github.com/ericsonweah/rawgo/primitives/ws"
)

// Outcome D: Real build, attestation, stage, health-gated cutover, persistent state survival,
// unhealthy v3 candidate rejection, and v1 rollback across ALL EIGHT First Principle Lab frameworks
// (including both RawNode standalone and RawNode MVC composition modes).
func TestAcceptanceAllEightRealFrameworksLifecycle(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)

	admin, _, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"architect@firstprinciple.test",
		"Principal Architect",
		"FirstPrinciple#2026!",
		"Bootstrap Workspace",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	// Create scale-plan workspace so one organization hosts all 9 framework environments simultaneously
	org, err := svc.CreateOrganization(ctx, admin, "First Principle Fleet", "architect@firstprinciple.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization(scale): %v", err)
	}

	srvRec, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "fpl-polyglot-host-1", "sfo3", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Complete 8-Framework Suite", "All 8 First Principle Lab frameworks coexisting in one project")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}

	type fwTarget struct {
		label           string
		framework       string
		compositionMode string
		domainName      string
		wantWS          bool
		wantTCP         bool
		wantUDP         bool
	}

	targets := []fwTarget{
		{label: "NexosJs-Enterprise", framework: domain.FrameworkNexosJS, compositionMode: "enterprise", domainName: "nexos.fpl.local", wantTCP: true, wantUDP: true},
		{label: "RawNode-Standalone", framework: domain.FrameworkRawNode, compositionMode: "standalone", domainName: "rawnode-sa.fpl.local", wantWS: true},
		{label: "RawNode-MVC", framework: domain.FrameworkRawNode, compositionMode: "mvc", domainName: "rawnode-mvc.fpl.local", wantWS: true},
		{label: "RawGo-MVC", framework: domain.FrameworkRawGo, compositionMode: "mvc", domainName: "rawgo.fpl.local", wantWS: true, wantTCP: true, wantUDP: true},
		{label: "RawPy-MVC", framework: domain.FrameworkRawPy, compositionMode: "mvc", domainName: "rawpy.fpl.local", wantWS: true, wantUDP: true},
		{label: "RawPHP-HttpServer", framework: domain.FrameworkRawPHP, compositionMode: "http-server-daemon", domainName: "rawphp.fpl.local"},
		{label: "RawPress-SQLite", framework: domain.FrameworkRawPress, compositionMode: "php-sapi-sqlite", domainName: "rawpress.fpl.local", wantWS: true},
		{label: "RawRust-MVC", framework: domain.FrameworkRawRust, compositionMode: "mvc", domainName: "rawrust.fpl.local", wantWS: true, wantUDP: true},
		{label: "RawCPP-MVC", framework: domain.FrameworkRawCPP, compositionMode: "mvc", domainName: "rawcpp.fpl.local", wantWS: true, wantUDP: true},
	}

	httpCli := &http.Client{Timeout: 8 * time.Second}
	edgeBase := "http://" + ha.HTTPAddr

	doEdgeJSON := func(host, method, path, body string) (int, map[string]any, string) {
		t.Helper()
		var bodyReader io.Reader
		if body != "" {
			bodyReader = strings.NewReader(body)
		}
		req, err := http.NewRequest(method, edgeBase+path, bodyReader)
		if err != nil {
			t.Fatalf("NewRequest(%s %s): %v", method, path, err)
		}
		req.Host = host
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := httpCli.Do(req)
		if err != nil {
			t.Fatalf("%s %s (Host=%s): %v", method, path, host, err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		var parsed map[string]any
		_ = json.Unmarshal(raw, &parsed)
		return resp.StatusCode, parsed, string(raw)
	}

	type deployedEnvEdges struct {
		tc      fwTarget
		tcpEdge string
		udpEdge string
	}
	var activeEdges []deployedEnvEdges

	for _, tc := range targets {
		t.Run(tc.label, func(t *testing.T) {
			tStart := time.Now()
			repoDir := filepath.Join(baseDir, "repo-"+strings.ToLower(tc.label))
			shaV1, err := profiles.MaterializeRepresentativeRepo(ctx, tc.framework, tc.compositionMode, repoDir, svc.HostEnvironment())
			if err != nil {
				t.Fatalf("MaterializeRepresentativeRepo(%s): %v", tc.label, err)
			}
			repoConn, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", tc.label, "fpl/"+strings.ToLower(tc.label), repoDir, "main", "", "", false)
			if err != nil {
				t.Fatalf("ConnectRepository(%s): %v", tc.label, err)
			}

			svcRec, err := svc.CreateService(ctx, admin, domain.Service{
				OrgID:           org.OrgID,
				ProjectID:       proj.ProjectID,
				RepoID:          repoConn.RepoID,
				Name:            tc.label,
				Framework:       tc.framework,
				CompositionMode: tc.compositionMode,
			})
			if err != nil {
				t.Fatalf("CreateService(%s): %v", tc.label, err)
			}

			envRec, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
				OrgID:            org.OrgID,
				ServiceID:        svcRec.ServiceID,
				ServerID:         srvRec.ServerID,
				Name:             "Prod-" + tc.label,
				Domain:           tc.domainName,
				TCPPortRequested: tc.wantTCP,
				UDPPortRequested: tc.wantUDP,
				AllowRootFixture: tc.framework == domain.FrameworkRawPress,
			})
			if err != nil {
				t.Fatalf("CreateEnvironment(%s): %v", tc.label, err)
			}
			if _, err := svc.PutEnvSecret(ctx, admin, org.OrgID, envRec.EnvID, "APP_SECRET", "sec_"+tc.label+"_top_secret_value"); err != nil {
				t.Fatalf("PutEnvSecret(%s): %v", tc.label, err)
			}

			// 1. Deploy v1.0.0
			opV1, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
				OrgID:     org.OrgID,
				EnvID:     envRec.EnvID,
				CommitSHA: shaV1,
				Branch:    "main",
			})
			if err != nil {
				t.Fatalf("TriggerDeployment v1 (%s): %v", tc.label, err)
			}
			waitV1Ctx, cancelV1 := context.WithTimeout(ctx, 180*time.Second)
			opV1Done, err := svc.WaitForOperation(waitV1Ctx, org.OrgID, opV1.OperationID)
			cancelV1()
			if err != nil || opV1Done.State != domain.OpSucceeded {
				t.Fatalf("v1 deploy failed (%s): state=%s code=%s msg=%s err=%v", tc.label, opV1Done.State, opV1Done.ErrorCode, opV1Done.ErrorMessage, err)
			}
			v1ElapsedMS := time.Since(tStart).Milliseconds()
			relV1ID := opV1Done.ReleaseID

			// Verify HTTP /, /version, secret injection, and framework-specific endpoints
			stHome, _, rawHome := doEdgeJSON(tc.domainName, http.MethodGet, "/", "")
			if stHome != http.StatusOK || !strings.Contains(strings.ToLower(rawHome), "<h1") {
				t.Fatalf("%s GET /: status=%d body=%s", tc.label, stHome, rawHome)
			}
			stVer, verMap, rawVer := doEdgeJSON(tc.domainName, http.MethodGet, "/version", "")
			if stVer != http.StatusOK || fmt.Sprint(verMap["framework"]) != tc.framework || fmt.Sprint(verMap["release"]) != "v1.0.0" {
				t.Fatalf("%s GET /version: status=%d body=%s", tc.label, stVer, rawVer)
			}
			if verMap["secret_configured"] != true {
				t.Fatalf("%s expected APP_SECRET to be injected at runtime: %s", tc.label, rawVer)
			}

			// Framework-specific contract & multi-protocol proofs
			switch tc.framework {
			case domain.FrameworkNexosJS:
				stDash, _, _ := doEdgeJSON(tc.domainName, http.MethodGet, "/dashboard", "")
				if stDash != http.StatusOK {
					t.Fatalf("NexosJs /dashboard expected 200, got %d", stDash)
				}
				// Management endpoint requires Bearer token (401 without, 200 with)
				unauthReq, _ := http.NewRequest(http.MethodGet, edgeBase+"/internal/nexos/overview", nil)
				unauthReq.Host = tc.domainName
				unauthResp, uerr := httpCli.Do(unauthReq)
				if uerr != nil || unauthResp.StatusCode != http.StatusUnauthorized {
					t.Fatalf("NexosJs /internal/nexos/overview expected 401 unauthorized, got %v err=%v", unauthResp, uerr)
				}
				_ = unauthResp.Body.Close()

				authReq, _ := http.NewRequest(http.MethodGet, edgeBase+"/internal/nexos/overview", nil)
				authReq.Host = tc.domainName
				authReq.Header.Set("Authorization", "Bearer nexos-forge-mgmt-token")
				authResp, aerr := httpCli.Do(authReq)
				if aerr != nil || authResp.StatusCode != http.StatusOK {
					t.Fatalf("NexosJs /internal/nexos/overview authorized expected 200, got %v err=%v", authResp, aerr)
				}
				ovRaw, _ := io.ReadAll(authResp.Body)
				_ = authResp.Body.Close()
				if !strings.Contains(string(ovRaw), "rawnode-unified") {
					t.Fatalf("NexosJs overview expected rawnode-unified listenerOwner: %s", string(ovRaw))
				}

				// Invoke NexosJs's own compiled .nexos/service/tcp-client.mjs & .nexos/device/udp-client.mjs against HostAgent edge!
				curRelDir := filepath.Join(ha.HostDir, "envs", envRec.EnvID, "current")
				nexosSrcRoot := svc.HostEnvironment().Frameworks[0].SourceRoot
				_, tcpPort, _ := net.SplitHostPort(ha.TCPEdgeAddr)
				_, udpPort, _ := net.SplitHostPort(ha.UDPEdgeAddr)
				nodeProbe := fmt.Sprintf(`
import { registerHooks } from 'node:module';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
const nmRoot = path.join(path.dirname(%q), 'node_modules');
const tcpPkgUrl = pathToFileURL(path.join(nmRoot, 'rawnode-tcp', 'index.js')).href;
const udpPkgUrl = pathToFileURL(path.join(nmRoot, 'rawnode-udp', 'index.js')).href;
registerHooks({
  resolve(specifier, context, nextResolve) {
    if (specifier === 'rawnode-tcp') return { url: tcpPkgUrl, shortCircuit: true };
    if (specifier === 'rawnode-udp') return { url: udpPkgUrl, shortCircuit: true };
    return nextResolve(specifier, context);
  }
});
const root = %q;
const tcpMod = await import(pathToFileURL(path.join(root, '.nexos/service/tcp-client.mjs')).href);
const udpMod = await import(pathToFileURL(path.join(root, '.nexos/device/udp-client.mjs')).href);
const tcp = tcpMod.createTcpServiceClient({ host: '127.0.0.1', port: Number(%q), reconnect: { enabled: false } });
const udp = udpMod.createUdpDeviceClient({ host: '127.0.0.1', port: Number(%q), codec: { mode: 'json', allowLegacyJson: true } });
await tcp.connect();
await udp.connect({ timeoutMs: 4000 });
const tRes = await tcp.call('reference.echo', { value: 'nexos-tcp-live' });
const uRes = await udp.call('reference.telemetry', { temperature: 31 });
try { udp.close(); } catch {}
try { await tcp.close(); } catch {}
if (!tRes?.ok || tRes?.data?.value !== 'nexos-tcp-live' || !uRes?.ok || uRes?.data?.temperature !== 31) {
  process.exit(2);
}
console.log('NEXOS_TCP_UDP_OK');
`, nexosSrcRoot, curRelDir, tcpPort, udpPort)
				nodeBin := svc.HostEnvironment().Frameworks[0].DetectedBinaries["node"]
				if nodeBin == "" {
					nodeBin = "node"
				}
				cmd := exec.CommandContext(ctx, nodeBin, "--input-type=module", "-e", nodeProbe)
				out, nerr := cmd.CombinedOutput()
				if nerr != nil || !strings.Contains(string(out), "NEXOS_TCP_UDP_OK") {
					t.Fatalf("NexosJs TCP/UDP client verification failed: err=%v out=%s", nerr, string(out))
				}

			case domain.FrameworkRawNode:
				if tc.compositionMode == "mvc" && verMap["mvc_loaded"] != true {
					t.Fatalf("RawNode MVC mode expected mvc_loaded=true, got %s", rawVer)
				}

			case domain.FrameworkRawPHP:
				// Verify RawPHP\Validation\Validator rejects invalid payload with 422
				stBad, _, rawBad := doEdgeJSON(tc.domainName, http.MethodPost, "/items", `{}`)
				if stBad != http.StatusUnprocessableEntity {
					t.Fatalf("RawPHP Validator expected 422 on empty item payload, got %d (%s)", stBad, rawBad)
				}

			case domain.FrameworkRawPress:
				stH, hMap, rawH := doEdgeJSON(tc.domainName, http.MethodGet, "/healthz", "")
				if stH != http.StatusOK || hMap["disallow_file_mods"] != true || fmt.Sprint(hMap["wp_version"]) == "unknown" {
					t.Fatalf("RawPress health check expected disallow_file_mods=true and authoritative wp_version: %s", rawH)
				}
			}

			// Verify WebSocket RPC over customer-host edge for all WS-capable frameworks
			if tc.wantWS {
				wsCfg := rawws.DefaultClientConfig()
				wsCfg.Headers = http.Header{"Host": []string{tc.domainName}}
				wsCli, werr := rawws.Dial(ctx, "ws://"+ha.HTTPAddr+"/ws", wsCfg)
				if werr != nil {
					t.Fatalf("%s WS dial failed: %v", tc.label, werr)
				}
				wsEnv, cerr := wsCli.Call(ctx, "ping", map[string]string{"probe": tc.label})
				_ = wsCli.Close(rawws.CloseNormalClosure, "ok")
				if cerr != nil || wsEnv.Status != 200 {
					t.Fatalf("%s WS Call(ping) failed: env=%+v err=%v", tc.label, wsEnv, cerr)
				}
			}

			// Verify raw UDP datagram edge for RawPy, RawRust, RawCPP using each environment's dedicated UDP edge address
			envTCPEdge := fmt.Sprint(opV1Done.ResultSummary["tcp_edge_addr"])
			envUDPEdge := fmt.Sprint(opV1Done.ResultSummary["udp_edge_addr"])
			if tc.wantUDP && tc.framework != domain.FrameworkNexosJS && tc.framework != domain.FrameworkRawGo {
				uConn, uerr := net.DialTimeout("udp", envUDPEdge, 3*time.Second)
				if uerr != nil {
					t.Fatalf("%s UDP dial (%s): %v", tc.label, envUDPEdge, uerr)
				}
				_ = uConn.SetDeadline(time.Now().Add(3 * time.Second))
				_, _ = uConn.Write([]byte("pulse"))
				buf := make([]byte, 1024)
				n, rerr := uConn.Read(buf)
				_ = uConn.Close()
				if rerr != nil || !strings.Contains(string(buf[:n]), tc.framework) {
					t.Fatalf("%s UDP reply failed: err=%v reply=%q", tc.label, rerr, string(buf[:max(0, n)]))
				}
			}

			// Write persistent state in v1.0.0
			persistVal := "persisted-state-" + tc.label
			stPost, _, rawPost := doEdgeJSON(tc.domainName, http.MethodPost, "/items", fmt.Sprintf(`{"key":"k1","value":%q}`, persistVal))
			if stPost != http.StatusCreated {
				t.Fatalf("%s POST /items failed: status=%d body=%s", tc.label, stPost, rawPost)
			}

			// 2. Commit & deploy v2.0.0 -> verify /version == v2.0.0 AND persistent state survives!
			shaV2, err := profiles.CommitRepoReleaseVariant(ctx, tc.framework, repoDir, "v2.0.0", false, 1, 1)
			if err != nil {
				t.Fatalf("CommitRepoReleaseVariant v2 (%s): %v", tc.label, err)
			}
			opV2, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
				OrgID:     org.OrgID,
				EnvID:     envRec.EnvID,
				CommitSHA: shaV2,
				Branch:    "main",
			})
			if err != nil {
				t.Fatalf("TriggerDeployment v2 (%s): %v", tc.label, err)
			}
			waitV2Ctx, cancelV2 := context.WithTimeout(ctx, 180*time.Second)
			opV2Done, err := svc.WaitForOperation(waitV2Ctx, org.OrgID, opV2.OperationID)
			cancelV2()
			if err != nil || opV2Done.State != domain.OpSucceeded {
				t.Fatalf("v2 deploy failed (%s): state=%s msg=%s err=%v", tc.label, opV2Done.State, opV2Done.ErrorMessage, err)
			}
			_, verV2, _ := doEdgeJSON(tc.domainName, http.MethodGet, "/version", "")
			if fmt.Sprint(verV2["release"]) != "v2.0.0" {
				t.Fatalf("%s expected v2.0.0 after upgrade, got %+v", tc.label, verV2)
			}
			_, _, itemsAfterV2 := doEdgeJSON(tc.domainName, http.MethodGet, "/items", "")
			if !strings.Contains(itemsAfterV2, persistVal) {
				t.Fatalf("%s lost persistent state across v1->v2 upgrade: %s", tc.label, itemsAfterV2)
			}

			// 3. Commit & deploy UNHEALTHY v3.0.0-bad -> must be rejected BEFORE cutover while v2.0.0 stays live!
			shaV3Bad, err := profiles.CommitRepoReleaseVariant(ctx, tc.framework, repoDir, "v3.0.0-bad", true, 1, 1)
			if err != nil {
				t.Fatalf("CommitRepoReleaseVariant v3-bad (%s): %v", tc.label, err)
			}
			opV3, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
				OrgID:     org.OrgID,
				EnvID:     envRec.EnvID,
				CommitSHA: shaV3Bad,
				Branch:    "main",
			})
			if err != nil {
				t.Fatalf("TriggerDeployment v3-bad (%s): %v", tc.label, err)
			}
			waitV3Ctx, cancelV3 := context.WithTimeout(ctx, 180*time.Second)
			opV3Done, _ := svc.WaitForOperation(waitV3Ctx, org.OrgID, opV3.OperationID)
			cancelV3()
			if opV3Done.State != domain.OpFailed || opV3Done.ErrorCode != "health_rejected" {
				t.Fatalf("%s expected unhealthy v3 candidate to fail with health_rejected, got state=%s code=%s", tc.label, opV3Done.State, opV3Done.ErrorCode)
			}
			// Live traffic MUST still serve v2.0.0!
			stStillV2, verStillV2, _ := doEdgeJSON(tc.domainName, http.MethodGet, "/version", "")
			if stStillV2 != http.StatusOK || fmt.Sprint(verStillV2["release"]) != "v2.0.0" {
				t.Fatalf("%s live traffic interrupted by unhealthy v3 candidate! status=%d ver=%+v", tc.label, stStillV2, verStillV2)
			}

			// 4. Rollback to v1.0.0 -> verify /version == v1.0.0 AND persistent state STILL preserved!
			tRb := time.Now()
			opRb, err := svc.TriggerRollback(ctx, admin, org.OrgID, envRec.EnvID, relV1ID)
			if err != nil {
				t.Fatalf("TriggerRollback(%s): %v", tc.label, err)
			}
			waitRbCtx, cancelRb := context.WithTimeout(ctx, 45*time.Second)
			opRbDone, err := svc.WaitForOperation(waitRbCtx, org.OrgID, opRb.OperationID)
			cancelRb()
			if err != nil || opRbDone.State != domain.OpSucceeded {
				t.Fatalf("rollback failed (%s): state=%s msg=%s err=%v", tc.label, opRbDone.State, opRbDone.ErrorMessage, err)
			}
			rbMS := time.Since(tRb).Milliseconds()

			_, verAfterRb, _ := doEdgeJSON(tc.domainName, http.MethodGet, "/version", "")
			if fmt.Sprint(verAfterRb["release"]) != "v1.0.0" {
				t.Fatalf("%s expected v1.0.0 after rollback, got %+v", tc.label, verAfterRb)
			}
			_, _, itemsAfterRb := doEdgeJSON(tc.domainName, http.MethodGet, "/items", "")
			if !strings.Contains(itemsAfterRb, persistVal) {
				t.Fatalf("%s lost persistent state across v2->v1 rollback: %s", tc.label, itemsAfterRb)
			}

			activeEdges = append(activeEdges, deployedEnvEdges{
				tc:      tc,
				tcpEdge: envTCPEdge,
				udpEdge: envUDPEdge,
			})
			t.Logf("FRAMEWORK_QUALIFIED label=%s profile=%s v1_deploy_ms=%d rollback_ms=%d",
				tc.label, svcRec.ProfileName, v1ElapsedMS, rbMS)
		})
	}

	// Verify ALL 9 framework environments remain simultaneously live across HTTP and dedicated L4 TCP/UDP edges!
	for _, item := range activeEdges {
		st, verMap, raw := doEdgeJSON(item.tc.domainName, http.MethodGet, "/version", "")
		if st != http.StatusOK || fmt.Sprint(verMap["release"]) != "v1.0.0" {
			t.Fatalf("simultaneous coexistence HTTP check failed for %s: status=%d body=%s", item.tc.label, st, raw)
		}
		if item.tc.wantTCP {
			if item.tc.framework == domain.FrameworkRawGo {
				tcpCfg := rawtcp.DefaultClientConfig(item.tcpEdge)
				tcpCfg.AllowInsecurePlaintext = true
				tcpCli, err := rawtcp.NewClient(tcpCfg)
				if err != nil {
					t.Fatalf("simultaneous RawGo TCP init (%s): %v", item.tcpEdge, err)
				}
				var out map[string]any
				res, err := tcpCli.CallJSON(ctx, "status", map[string]string{}, &out)
				_ = tcpCli.Close()
				if err != nil || res.Status != 200 {
					t.Fatalf("simultaneous RawGo TCP status failed (%s): %v", item.tcpEdge, err)
				}
			} else {
				c, err := net.DialTimeout("tcp", item.tcpEdge, 2*time.Second)
				if err != nil {
					t.Fatalf("simultaneous %s TCP connect failed (%s): %v", item.tc.label, item.tcpEdge, err)
				}
				_ = c.Close()
			}
		}
		if item.tc.wantUDP {
			switch item.tc.framework {
			case domain.FrameworkRawGo:
				udpCli, err := rawudp.NewClient(rawudp.DefaultClientConfig(item.udpEdge))
				if err != nil {
					t.Fatalf("simultaneous RawGo UDP init (%s): %v", item.udpEdge, err)
				}
				var out map[string]any
				res, err := udpCli.CallJSON(ctx, "ping", map[string]string{}, &out)
				_ = udpCli.Close()
				if err != nil || res.StatusCode != 200 {
					t.Fatalf("simultaneous RawGo UDP ping failed (%s): %v", item.udpEdge, err)
				}
			case domain.FrameworkRawPy, domain.FrameworkRawRust, domain.FrameworkRawCPP:
				uConn, err := net.DialTimeout("udp", item.udpEdge, 2*time.Second)
				if err != nil {
					t.Fatalf("simultaneous %s UDP dial (%s): %v", item.tc.label, item.udpEdge, err)
				}
				_ = uConn.SetDeadline(time.Now().Add(2 * time.Second))
				_, _ = uConn.Write([]byte("pulse"))
				buf := make([]byte, 1024)
				n, rerr := uConn.Read(buf)
				_ = uConn.Close()
				if rerr != nil || !strings.Contains(string(buf[:n]), item.tc.framework) {
					t.Fatalf("simultaneous %s UDP reply failed (%s): err=%v reply=%q", item.tc.label, item.udpEdge, rerr, string(buf[:max(0, n)]))
				}
			}
		}
	}
}

// ============================================================================
// Outcome J: Real Headless Google Chrome Browser Verification via CDP
// ============================================================================

type cdpSession struct {
	wsCli   *rawws.Client
	nextID  atomic.Int64
	mu      sync.Mutex
	waiters map[int64]chan json.RawMessage
	loadCh  chan struct{}

	errMu        sync.Mutex
	consoleErrs  []string
	pageExcs     []string
	failedAssets []string
	externalReqs []string
}

func startRealChromeCDP(t *testing.T) (*cdpSession, func()) {
	t.Helper()
	chromeBin := "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
	if _, err := os.Stat(chromeBin); err != nil {
		t.Fatalf("Google Chrome binary not found at %s: %v", chromeBin, err)
	}
	profileDir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())

	cmd := exec.CommandContext(
		ctx,
		chromeBin,
		"--headless=new",
		"--disable-gpu",
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-background-networking",
		"--disable-extensions",
		"--window-size=1440,900",
		"--remote-debugging-port=0",
		"--user-data-dir="+profileDir,
		"about:blank",
	)
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		cancel()
		t.Fatalf("StderrPipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatalf("start Google Chrome: %v", err)
	}

	wsBrowserURLCh := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stderrPipe)
		for sc.Scan() {
			line := sc.Text()
			if idx := strings.Index(line, "ws://127.0.0.1:"); idx >= 0 {
				select {
				case wsBrowserURLCh <- strings.TrimSpace(line[idx:]):
				default:
				}
			}
		}
	}()

	var browserWS string
	select {
	case browserWS = <-wsBrowserURLCh:
	case <-time.After(35 * time.Second):
		_ = cmd.Process.Kill()
		cancel()
		t.Fatalf("timed out waiting for Chrome DevTools listening URL")
	}

	// Extract host:port and query /json/list for the page target WebSocket URL
	trimmed := strings.TrimPrefix(browserWS, "ws://")
	hostPort := strings.SplitN(trimmed, "/", 2)[0]
	var pageWS string
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		resp, gerr := http.Get("http://" + hostPort + "/json/list")
		if gerr == nil {
			var targets []struct {
				Type                 string `json:"type"`
				WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
			}
			_ = json.NewDecoder(resp.Body).Decode(&targets)
			_ = resp.Body.Close()
			for _, tgt := range targets {
				if tgt.Type == "page" && tgt.WebSocketDebuggerURL != "" {
					pageWS = tgt.WebSocketDebuggerURL
					break
				}
			}
			if pageWS != "" {
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if pageWS == "" {
		_ = cmd.Process.Kill()
		cancel()
		t.Fatalf("failed locating Chrome page target from /json/list on %s", hostPort)
	}

	wsCfg := rawws.DefaultClientConfig()
	wsCfg.DisableReadLoop = true
	wsCfg.EnableCompression = false
	wsCli, err := rawws.Dial(ctx, pageWS, wsCfg)
	if err != nil {
		_ = cmd.Process.Kill()
		cancel()
		t.Fatalf("Dial Chrome CDP page target %s: %v", pageWS, err)
	}

	sess := &cdpSession{
		wsCli:   wsCli,
		waiters: make(map[int64]chan json.RawMessage),
		loadCh:  make(chan struct{}, 8),
	}

	go func() {
		conn := wsCli.Conn()
		for {
			_, data, rerr := conn.ReadMessage(ctx)
			if rerr != nil {
				return
			}
			var msg struct {
				ID     int64           `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
				Result json.RawMessage `json:"result"`
				Error  *struct {
					Code    int    `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}
			if json.Unmarshal(data, &msg) != nil {
				continue
			}
			if msg.ID > 0 {
				sess.mu.Lock()
				ch := sess.waiters[msg.ID]
				delete(sess.waiters, msg.ID)
				sess.mu.Unlock()
				if ch != nil {
					if msg.Error != nil {
						ch <- json.RawMessage(fmt.Sprintf(`{"__cdp_error":%q}`, msg.Error.Message))
					} else {
						ch <- msg.Result
					}
				}
				continue
			}
			switch msg.Method {
			case "Page.loadEventFired":
				select {
				case sess.loadCh <- struct{}{}:
				default:
				}
			case "Runtime.exceptionThrown":
				sess.errMu.Lock()
				sess.pageExcs = append(sess.pageExcs, string(msg.Params))
				sess.errMu.Unlock()
			case "Runtime.consoleAPICalled":
				var p struct {
					Type string `json:"type"`
				}
				_ = json.Unmarshal(msg.Params, &p)
				if p.Type == "error" {
					sess.errMu.Lock()
					sess.consoleErrs = append(sess.consoleErrs, string(msg.Params))
					sess.errMu.Unlock()
				}
			case "Log.entryAdded":
				var p struct {
					Entry struct {
						Level string `json:"level"`
						Text  string `json:"text"`
						URL   string `json:"url"`
					} `json:"entry"`
				}
				_ = json.Unmarshal(msg.Params, &p)
				if p.Entry.Level == "error" && !strings.HasSuffix(p.Entry.URL, "/favicon.ico") {
					sess.errMu.Lock()
					sess.consoleErrs = append(sess.consoleErrs, p.Entry.Text+" ("+p.Entry.URL+")")
					sess.errMu.Unlock()
				}
			case "Network.requestWillBeSent":
				var p struct {
					Request struct {
						URL string `json:"url"`
					} `json:"request"`
				}
				_ = json.Unmarshal(msg.Params, &p)
				u := p.Request.URL
				if u != "" && u != "about:blank" && !strings.HasPrefix(u, "data:") && !strings.HasPrefix(u, "http://127.0.0.1:") {
					sess.errMu.Lock()
					sess.externalReqs = append(sess.externalReqs, u)
					sess.errMu.Unlock()
				}
			case "Network.responseReceived":
				var p struct {
					Response struct {
						URL    string `json:"url"`
						Status int    `json:"status"`
					} `json:"response"`
				}
				_ = json.Unmarshal(msg.Params, &p)
				if p.Response.Status >= 400 && !strings.HasSuffix(p.Response.URL, "/favicon.ico") {
					sess.errMu.Lock()
					sess.failedAssets = append(sess.failedAssets, fmt.Sprintf("%d %s", p.Response.Status, p.Response.URL))
					sess.errMu.Unlock()
				}
			}
		}
	}()

	for _, m := range []string{"Page.enable", "Runtime.enable", "Log.enable", "Network.enable"} {
		sess.call(t, m, map[string]any{})
	}

	cleanup := func() {
		_ = wsCli.Close(rawws.CloseNormalClosure, "done")
		cancel()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}
	return sess, cleanup
}

func (s *cdpSession) call(t *testing.T, method string, params map[string]any) json.RawMessage {
	t.Helper()
	id := s.nextID.Add(1)
	ch := make(chan json.RawMessage, 1)
	s.mu.Lock()
	s.waiters[id] = ch
	s.mu.Unlock()

	payload, _ := json.Marshal(map[string]any{
		"id":     id,
		"method": method,
		"params": params,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := s.wsCli.Conn().WriteText(ctx, string(payload)); err != nil {
		t.Fatalf("CDP WriteText(%s): %v", method, err)
	}
	select {
	case res := <-ch:
		if bytes.Contains(res, []byte(`"__cdp_error"`)) {
			t.Fatalf("CDP %s error: %s", method, string(res))
		}
		return res
	case <-ctx.Done():
		t.Fatalf("CDP %s timed out", method)
		return nil
	}
}

func (s *cdpSession) drainLoadEvents() {
	for {
		select {
		case <-s.loadCh:
		default:
			return
		}
	}
}

func (s *cdpSession) navigateAndWait(t *testing.T, targetURL string) {
	t.Helper()
	s.drainLoadEvents()
	s.call(t, "Page.navigate", map[string]any{"url": targetURL})
	s.waitForLoad(t)
}

func (s *cdpSession) waitForLoad(t *testing.T) {
	t.Helper()
	select {
	case <-s.loadCh:
	case <-time.After(15 * time.Second):
		t.Fatalf("timed out waiting for Page.loadEventFired")
	}
	// Allow deferred /forge/forge.js DOMContentLoaded handlers to run
	time.Sleep(120 * time.Millisecond)
}

func (s *cdpSession) evalString(t *testing.T, expr string) string {
	t.Helper()
	res := s.call(t, "Runtime.evaluate", map[string]any{
		"expression":    expr,
		"returnByValue": true,
		"awaitPromise":  true,
	})
	var parsed struct {
		Result struct {
			Value any `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	_ = json.Unmarshal(res, &parsed)
	if parsed.ExceptionDetails != nil {
		t.Fatalf("JS exception in %q: %s", expr, parsed.ExceptionDetails.Text)
	}
	if parsed.Result.Value == nil {
		return ""
	}
	return fmt.Sprint(parsed.Result.Value)
}

func (s *cdpSession) setViewport(t *testing.T, width, height int, mobile bool) {
	t.Helper()
	s.call(t, "Emulation.setDeviceMetricsOverride", map[string]any{
		"width":             width,
		"height":            height,
		"deviceScaleFactor": 2,
		"mobile":            mobile,
	})
}

func (s *cdpSession) assertZeroBrowserErrors(t *testing.T) {
	t.Helper()
	s.errMu.Lock()
	defer s.errMu.Unlock()
	if len(s.pageExcs) > 0 {
		t.Fatalf("uncaught Chrome page exceptions: %v", s.pageExcs)
	}
	if len(s.consoleErrs) > 0 {
		t.Fatalf("Chrome console/log errors: %v", s.consoleErrs)
	}
	if len(s.failedAssets) > 0 {
		t.Fatalf("failed HTTP >= 400 browser responses: %v", s.failedAssets)
	}
	if len(s.externalReqs) > 0 {
		t.Fatalf("forbidden external/non-loopback browser asset requests detected: %v", s.externalReqs)
	}
}

func TestAcceptanceRealChromeBrowserUIAndSSE(t *testing.T) {
	svc, ha, cred, _ := newTestControlAndAgent(t)
	cdp, closeChrome := startRealChromeCDP(t)
	defer closeChrome()

	baseURL := "http://" + svc.Addr()

	// 1. Visiting "/" before bootstrap redirects to "/bootstrap"
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigateAndWait(t, baseURL+"/")
	if cur := cdp.evalString(t, "window.location.pathname"); cur != "/bootstrap" {
		t.Fatalf("expected redirect to /bootstrap, got %s", cur)
	}
	if h1 := cdp.evalString(t, "document.querySelector('h1')?.textContent.trim()"); !strings.Contains(h1, "Platform Admin Bootstrap") {
		t.Fatalf("unexpected /bootstrap h1: %q", h1)
	}

	// Verify modern-web-guidance form patterns: autocomplete="username", password reveal toggle, blur validation AFTER interaction
	if ac := cdp.evalString(t, "document.getElementById('boot-email')?.getAttribute('autocomplete')"); ac != "username" {
		t.Fatalf("expected autocomplete=username on boot-email, got %q", ac)
	}
	cdp.evalString(t, `(() => {
		const btn = document.querySelector('[data-rf-toggle-password="boot-password"]');
		btn.click();
		return '';
	})()`)
	if pwType := cdp.evalString(t, "document.getElementById('boot-password').type + ':' + document.querySelector('[data-rf-toggle-password=\"boot-password\"]').getAttribute('aria-pressed')"); pwType != "text:true" {
		t.Fatalf("expected password toggle to switch to text:true, got %q", pwType)
	}
	// Trigger blur after user types invalid email -> verify aria-invalid="true" & visible error message
	cdp.evalString(t, `(() => {
		const el = document.getElementById('boot-email');
		el.value = 'invalid-email';
		el.dispatchEvent(new Event('blur', { bubbles: true }));
		return '';
	})()`)
	if inv := cdp.evalString(t, "document.getElementById('boot-email').getAttribute('aria-invalid') + ':' + document.getElementById('boot-email-error').hidden"); inv != "true:false" {
		t.Fatalf("expected blur validation to set aria-invalid=true and unhide error, got %q", inv)
	}

	// Submit valid one-time bootstrap form in Chrome -> redirected to Vuexy vertical-menu Dashboard!
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('boot-token').value = 'rfboot_test_setup_token_0123456789abcdef';
		document.getElementById('boot-org').value = 'Browser Verified Ops';
		document.getElementById('boot-name').value = 'Chrome Operator';
		document.getElementById('boot-email').value = 'chrome@firstprinciple.test';
		document.getElementById('boot-password').value = 'ChromeStrongPass#2026!';
		document.querySelector('form[action="/bootstrap"]').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	if navLandmarks := cdp.evalString(t, `[
		Boolean(document.getElementById('layout-menu')),
		Boolean(document.querySelector('nav[aria-label="Primary"]')),
		Boolean(document.querySelector('header.layout-navbar')),
		Boolean(document.getElementById('main-content')),
		Boolean(document.querySelector('footer.content-footer')),
		Boolean(document.querySelector('a.skip-link'))
	].join(',')`); navLandmarks != "true,true,true,true,true,true" {
		t.Fatalf("missing required Vuexy / accessible landmarks on dashboard: %s", navLandmarks)
	}
	if qualText := cdp.evalString(t, "document.body.innerText.includes('8 / 8')"); qualText != "true" {
		t.Fatalf("expected 8 / 8 qualified frameworks card on dashboard")
	}

	orgID := cdp.evalString(t, "document.body.getAttribute('data-rf-sse-org')")
	if orgID == "" {
		t.Fatalf("expected data-rf-sse-org attribute on authenticated Vuexy shell")
	}

	// 2. Navigate to /servers, enroll live Customer-Host Agent via HTML form, and verify <dialog closedby="any"> modal!
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+orgID)
	cdp.drainLoadEvents()
	enrollJS := fmt.Sprintf(`(() => {
		document.getElementById('srv-name').value = 'chrome-byos-host-1';
		document.getElementById('srv-rpc').value = %q;
		document.getElementById('srv-tok').value = %q;
		document.getElementById('srv-cert').value = %q;
		document.querySelector('form[action^="/servers/enroll"]').requestSubmit();
		return '';
	})()`, ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	cdp.evalString(t, enrollJS)
	cdp.waitForLoad(t)

	if online := cdp.evalString(t, "document.body.innerText.includes('chrome-byos-host-1') && document.body.innerText.includes('online')"); online != "true" {
		t.Fatalf("expected enrolled server chrome-byos-host-1 to appear online in /servers table")
	}

	// Open and close native <dialog class="rf-modal" closedby="any"> modal
	cdp.evalString(t, `(() => {
		document.querySelector('[data-rf-open-dialog]').click();
		return '';
	})()`)
	if dlgOpen := cdp.evalString(t, "Boolean(document.querySelector('dialog.rf-modal')?.open) + ':' + document.querySelector('dialog.rf-modal')?.getAttribute('closedby')"); dlgOpen != "true:any" {
		t.Fatalf("expected native <dialog closedby='any'> to open via showModal(), got %s", dlgOpen)
	}
	cdp.evalString(t, `(() => {
		document.querySelector('dialog.rf-modal [data-rf-close-dialog]').click();
		return '';
	})()`)
	if dlgClosed := cdp.evalString(t, "Boolean(document.querySelector('dialog.rf-modal')?.open)"); dlgClosed != "false" {
		t.Fatalf("expected modal dialog to close cleanly")
	}

	// 3. Navigate to /projects and create Project -> Service (rawnode) -> Environment via HTML forms!
	cdp.navigateAndWait(t, baseURL+"/projects?org_id="+orgID)
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('proj-name').value = 'Chrome Storefront';
		document.getElementById('proj-desc').value = 'Browser E2E deployment test';
		document.querySelector('form[method="post"][action^="/projects"]').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('svc-name').value = 'rawnode-web';
		document.getElementById('svc-fw').value = 'rawnode';
		document.querySelector('form[method="post"][action^="/services"]').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('env-name').value = 'Production';
		document.getElementById('env-dom').value = 'chrome-app.fpl.local';
		document.querySelector('form[method="post"][action^="/environments"]').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 4. Navigate to /profiles, verify 8 frameworks matrix & store a write-only Vault secret (never echoed back!)
	cdp.navigateAndWait(t, baseURL+"/profiles?org_id="+orgID)
	secretPlain := "BrowserTopSecretVaultValue_998877"
	cdp.drainLoadEvents()
	cdp.evalString(t, fmt.Sprintf(`(() => {
		document.getElementById('sec-key').value = 'APP_SECRET';
		document.getElementById('sec-val').value = %q;
		document.querySelector('form[method="post"][action^="/secrets"]').requestSubmit();
		return '';
	})()`, secretPlain))
	cdp.waitForLoad(t)
	if leaked := cdp.evalString(t, fmt.Sprintf("document.documentElement.outerHTML.includes(%q)", secretPlain)); leaked != "false" {
		t.Fatalf("Vault secret plaintext leaked into /profiles DOM!")
	}
	if hasFP := cdp.evalString(t, "document.body.innerText.includes('fp_')"); hasFP != "true" {
		t.Fatalf("expected HMAC fingerprint fp_ in /profiles secret metadata table")
	}

	// 5. Navigate to /deployments, trigger live deployment, watch real-time SSE update #rf-live-op-state & #rf-live-op-logs!
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+orgID)
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.querySelector('form[action^="/deployments/trigger"]').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	if onOpPage := cdp.evalString(t, "window.location.pathname.startsWith('/operations/')"); onOpPage != "true" {
		t.Fatalf("expected redirect to /operations/<id>, got %s", cdp.evalString(t, "window.location.pathname"))
	}

	// Poll DOM in Chrome as real-time SSE updates #rf-live-op-state to "succeeded" and populates #rf-live-op-logs!
	sseDeadline := time.Now().Add(45 * time.Second)
	var finalDOMState string
	for time.Now().Before(sseDeadline) {
		finalDOMState = cdp.evalString(t, "document.getElementById('rf-live-op-state')?.textContent.trim()")
		if finalDOMState == "succeeded" || finalDOMState == "failed" {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if finalDOMState != "succeeded" {
		logsTxt := cdp.evalString(t, "document.getElementById('rf-live-op-logs')?.textContent")
		t.Fatalf("expected live SSE in Chrome to reach state=succeeded, got %q (logs=%s)", finalDOMState, logsTxt)
	}
	liveLogsBeforeReload := cdp.evalString(t, "document.getElementById('rf-live-op-logs')?.textContent")
	if !strings.Contains(liveLogsBeforeReload, "Activated release") {
		t.Fatalf("expected live SSE log stream in Chrome to contain cutover confirmation, got: %s", liveLogsBeforeReload)
	}

	// Reload /operations/<id> in Chrome -> verify resumable persisted logs render from store!
	opURL := cdp.evalString(t, "window.location.href")
	cdp.navigateAndWait(t, opURL)
	persistedLogsAfterReload := cdp.evalString(t, "document.getElementById('rf-live-op-logs')?.textContent")
	if !strings.Contains(persistedLogsAfterReload, "Activated release") {
		t.Fatalf("expected persisted operation logs after browser reload, got: %s", persistedLogsAfterReload)
	}

	// 6. Visit remaining screens (/organizations, /networking, /observability, /billing, /help)
	for _, screen := range []string{"/organizations", "/networking", "/observability", "/billing", "/help"} {
		cdp.navigateAndWait(t, baseURL+screen+"?org_id="+orgID)
		if h1 := cdp.evalString(t, "Boolean(document.querySelector('main h1'))"); h1 != "true" {
			t.Fatalf("missing main h1 on screen %s", screen)
		}
	}

	// 7. Mobile viewport (375x812): verify responsive menu toggle AND @container (width < 600px) stacked table cards!
	cdp.setViewport(t, 375, 812, true)
	cdp.navigateAndWait(t, baseURL+"/profiles?org_id="+orgID)
	cdp.evalString(t, `(() => {
		document.querySelector('[data-rf-toggle-menu]').click();
		return '';
	})()`)
	if mobMenu := cdp.evalString(t, "document.body.classList.contains('rf-menu-expanded') + ':' + document.querySelector('[data-rf-toggle-menu]').getAttribute('aria-expanded')"); mobMenu != "true:true" {
		t.Fatalf("expected mobile menu toggle to set body.rf-menu-expanded and aria-expanded=true, got %s", mobMenu)
	}
	if tdDisplay := cdp.evalString(t, "getComputedStyle(document.querySelector('.rf-table tbody td')).display"); tdDisplay != "grid" {
		t.Fatalf("expected @container (width < 600px) to switch .rf-table tbody td display to grid on 375px mobile viewport, got %q", tdDisplay)
	}

	// Assert ZERO console errors, ZERO uncaught exceptions, ZERO HTTP >= 400 asset responses across entire session!
	cdp.assertZeroBrowserErrors(t)
	_ = errors.New
}
