package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/queue"
)

// TestHelperSiteIngressProxyProcess runs as a detached child OS process when spawned by
// EnsureSiteSharedStateInitialized so that the site's TCP ingress proxy survives
// independently of the Forge control-plane process.
func TestHelperSiteIngressProxyProcess(t *testing.T) {
	if os.Getenv("RAWGO_FORGE_INGRESS_PROXY") != "1" {
		return
	}
	listenAddr := os.Getenv("RAWGO_FORGE_INGRESS_LISTEN")
	upstreamFile := os.Getenv("RAWGO_FORGE_INGRESS_UPSTREAM_FILE")
	if err := RunSiteIngressProxyLoop(listenAddr, upstreamFile); err != nil {
		fmt.Fprintf(os.Stderr, "TestHelperSiteIngressProxyProcess error: %v\n", err)
		os.Exit(1)
	}
	os.Exit(0)
}

func TestRealRawPressReleaseWorkflowCutoverRollbackAndFaults(t *testing.T) {
	tc, err := DiscoverRawPressToolchain()
	if err != nil {
		t.Skipf("real RawPress toolchain not available on this host: %v", err)
	}
	t.Logf("Discovered Real RawPress Toolchain: wp=%s plugin=%s php=%s node=%s mariadbd=%s wp-cli=%s",
		tc.WordPressSource, tc.PluginSource, tc.PHPBinary, tc.NodeBinary, tc.MariaDBServerBinary, tc.WPCLIBinary)

	ctx := context.Background()
	dataDir := t.TempDir()
	forge, err := NewForgeApp(dataDir)
	if err != nil {
		t.Fatalf("NewForgeApp failed: %v", err)
	}
	site := forge.RegisterSite(ForgeSite{
		ID:               "site-rawpress-prod",
		TenantID:         "org-acme",
		ServerID:         "srv-darwin-local-1",
		Domain:           "rawpress.acme.local",
		RuntimeMode:      "rawpress",
		AllowTestProbes:  true,
		AllowRootFixture: true,
	})
	defer func() {
		_ = forge.StopSiteRuntime(site.ID)
		_ = forge.MVC.Shutdown(ctx)
	}()

	// =========================================================================
	// 1. Deploy Initial Real RawPress Release (rel-001, Schema v1)
	// =========================================================================
	deploy1Start := time.Now()
	rec1 := doForgeJSON(t, forge, http.MethodPost, "/api/forge/sites/deploy", "alice", "org-acme", "deployer", map[string]any{
		"tenant_id":                     "org-acme",
		"site_id":                       site.ID,
		"release_id":                    "rel-001",
		"commit_sha":                    "9162f36-r1",
		"runtime_mode":                  "rawpress",
		"enable_test_probes":            true,
		"schema_version":                1,
		"min_compatible_schema_version": 1,
		"migration_sql":                 "INSERT INTO wp_options (option_name, option_value, autoload) VALUES ('rawpress_forge_custom_banner', 'banner-v1', 'yes') ON DUPLICATE KEY UPDATE option_value = VALUES(option_value);",
	})
	if rec1.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted for rel-001, got %d (%s)", rec1.Code, rec1.Body.String())
	}
	var job1Snap queue.Job
	_ = json.Unmarshal(rec1.Body.Bytes(), &job1Snap)
	if _, err := forge.MVC.Queue.ProcessNext(ctx); err != nil {
		t.Fatalf("ProcessNext rel-001 failed: %v", err)
	}
	job1After, _ := forge.MVC.Queue.Get(job1Snap.ID)
	t.Logf("Deployed real RawPress release rel-001 in %s (status=%s lastErr=%q steps=%d)",
		time.Since(deploy1Start).Round(time.Millisecond), job1After.Status, job1After.LastError, len(job1After.Steps))

	state1, err := readSiteRuntimeState(site.RootDir)
	if err != nil {
		t.Fatalf("readSiteRuntimeState rel-001 failed: %v", err)
	}
	if state1.ActiveReleaseID != "rel-001" || state1.CurrentSchemaVersion != 1 || state1.IngressPort == 0 || state1.ActiveBridgePID == 0 || state1.MariaDBPID == 0 {
		t.Fatalf("unexpected runtime state after rel-001: %+v", state1)
	}
	if !state1.MariaDBSkipNetworking || state1.MariaDBTCPPort != 0 {
		t.Fatalf("expected MariaDBSkipNetworking=true and MariaDBTCPPort=0 on local Unix-socket MariaDB fixture, got skip=%v port=%d",
			state1.MariaDBSkipNetworking, state1.MariaDBTCPPort)
	}

	baseURL := fmt.Sprintf("http://127.0.0.1:%d", state1.IngressPort)
	httpClient := &http.Client{Timeout: 5 * time.Second}

	// Verify shared state permissions (0700 on shared/db and socket dir, 0600 on wp-config.php and bridge.env) and shared uploads durability
	dbDirStat, err := os.Stat(filepath.Join(site.RootDir, "shared", "db"))
	if err != nil || dbDirStat.Mode().Perm() != 0o700 {
		t.Fatalf("expected shared/db mode 0700, got stat=%v err=%v", dbDirStat, err)
	}
	sockDirStat, err := os.Stat(filepath.Dir(state1.MariaDBSocketPath))
	if err != nil || sockDirStat.Mode().Perm() != 0o700 {
		t.Fatalf("expected socket parent dir mode 0700, got stat=%v err=%v", sockDirStat, err)
	}
	wpConfigStat, err := os.Stat(filepath.Join(site.RootDir, "shared", "wp-config.php"))
	if err != nil || wpConfigStat.Mode().Perm() != 0o600 {
		t.Fatalf("expected shared/wp-config.php mode 0600, got stat=%v err=%v", wpConfigStat, err)
	}
	bridgeEnvStat, err := os.Stat(filepath.Join(site.RootDir, "shared", "bridge.env"))
	if err != nil || bridgeEnvStat.Mode().Perm() != 0o600 {
		t.Fatalf("expected shared/bridge.env mode 0600, got stat=%v err=%v", bridgeEnvStat, err)
	}
	// Write a persistent media asset (.svg) into shared/uploads and verify it is served through the release's symlinked wp-content/uploads
	uploadSVG := `<svg xmlns="http://www.w3.org/2000/svg"><text>persistent-upload-across-releases-v1</text></svg>`
	uploadPath := filepath.Join(site.RootDir, "shared", "uploads", "tenant-logo.svg")
	if err := os.WriteFile(uploadPath, []byte(uploadSVG), 0o644); err != nil {
		t.Fatalf("write shared upload failed: %v", err)
	}
	uploadResp, err := httpClient.Get(baseURL + "/wp-content/uploads/tenant-logo.svg")
	if err != nil {
		t.Fatalf("GET shared upload failed: %v", err)
	}
	uploadBody, _ := io.ReadAll(uploadResp.Body)
	_ = uploadResp.Body.Close()
	if uploadResp.StatusCode != http.StatusOK || string(uploadBody) != uploadSVG {
		t.Fatalf("expected shared upload served with 200 OK, got status=%d body=%q", uploadResp.StatusCode, string(uploadBody))
	}

	// Verify Probe 1: Server-rendered PHP/WordPress page (`GET /__forge/page`) and runtime state (`GET /__forge/db-state`)
	pageResp, err := httpClient.Get(baseURL + "/__forge/page")
	if err != nil {
		t.Fatalf("GET /__forge/page failed: %v", err)
	}
	pageBody, _ := io.ReadAll(pageResp.Body)
	_ = pageResp.Body.Close()
	if pageResp.StatusCode != http.StatusOK || pageResp.Header.Get("X-Forge-Release") != "rel-001" || !strings.Contains(string(pageBody), `data-release="rel-001"`) {
		t.Fatalf("expected 200 OK and X-Forge-Release=rel-001 on /__forge/page, got status=%d header=%q body=%s",
			pageResp.StatusCode, pageResp.Header.Get("X-Forge-Release"), string(pageBody))
	}

	dbState1Resp, err := httpClient.Get(baseURL + "/__forge/db-state")
	if err != nil {
		t.Fatalf("GET /__forge/db-state failed: %v", err)
	}
	dbState1Body, _ := io.ReadAll(dbState1Resp.Body)
	_ = dbState1Resp.Body.Close()
	var dbState1 map[string]any
	if err := json.Unmarshal(dbState1Body, &dbState1); err != nil {
		t.Fatalf("unmarshal /__forge/db-state failed: %v (%s)", err, string(dbState1Body))
	}
	if dbState1["disallow_file_mods"] != true || dbState1["auto_updater_disabled"] != true {
		t.Fatalf("expected DISALLOW_FILE_MODS=true and AUTOMATIC_UPDATER_DISABLED=true in live WordPress runtime, got %+v", dbState1)
	}
	if dbState1["opcache_validate_timestamps"] != false {
		t.Fatalf("expected opcache.validate_timestamps=false in live PHP worker, got %+v", dbState1)
	}

	// Verify Probe 2: Static asset (`GET /wp-content/plugins/rawpress/resources/assets/js/forge-release.js` & `rawpress.js`)
	assetResp, err := httpClient.Get(baseURL + "/wp-content/plugins/rawpress/resources/assets/js/forge-release.js")
	if err != nil {
		t.Fatalf("GET forge-release.js failed: %v", err)
	}
	assetBody, _ := io.ReadAll(assetResp.Body)
	_ = assetResp.Body.Close()
	if assetResp.StatusCode != http.StatusOK || !strings.Contains(string(assetBody), `window.__FORGE_RELEASE__ = "rel-001"`) {
		t.Fatalf("expected forge-release.js for rel-001, got status=%d body=%s", assetResp.StatusCode, string(assetBody))
	}
	coreAssetResp, err := httpClient.Get(baseURL + "/wp-content/plugins/rawpress/resources/assets/js/rawpress.js")
	if err != nil {
		t.Fatalf("GET rawpress.js failed: %v", err)
	}
	_, _ = io.ReadAll(coreAssetResp.Body)
	_ = coreAssetResp.Body.Close()
	if coreAssetResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK for rawpress.js, got %d", coreAssetResp.StatusCode)
	}

	// Verify Probe 3: MariaDB-backed state mutation (`POST /__forge/db-action`)
	dbActResp, err := httpClient.Post(baseURL+"/__forge/db-action", "application/json", strings.NewReader(`{"probe":"initial"}`))
	if err != nil {
		t.Fatalf("POST /__forge/db-action failed: %v", err)
	}
	dbActBody, _ := io.ReadAll(dbActResp.Body)
	_ = dbActResp.Body.Close()
	if dbActResp.StatusCode != http.StatusCreated && dbActResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 201 Created from /__forge/db-action, got %d (%s)", dbActResp.StatusCode, string(dbActBody))
	}

	// Verify Probe 4: Real-time WebSocket connection (`/ws?token=...`) and live broadcast (`GET /__forge/broadcast`).
	// Keep Pre-Cutover Client A open across the upcoming rel-001 -> rel-002 cutover so we can verify:
	// (a) pre-cutover message delivery on rel-001,
	// (b) deterministic connection drain/closure when rel-001's bridge process group is retired,
	// (c) zero remaining processes in rel-001's old bridge process group (`!isProcessGroupAlive(rel1BridgePID)`),
	// (d) post-cutover message delivery to both reconnected Client A and newly connected Client B on rel-002.
	rel1BridgePID := state1.ActiveBridgePID
	wsTokenA, err := IssueRawPressGuestSocketToken(state1.SocketSecret, baseURL, time.Hour)
	if err != nil {
		t.Fatalf("IssueRawPressGuestSocketToken failed: %v", err)
	}
	wsURLA := fmt.Sprintf("ws://127.0.0.1:%d/ws?token=%s", state1.IngressPort, url.QueryEscape(wsTokenA))
	wsClientA, err := DialRawPressWebSocket(wsURLA, baseURL, "", 3*time.Second)
	if err != nil {
		t.Fatalf("DialRawPressWebSocket Client A failed: %v", err)
	}
	defer func() {
		_ = wsClientA.Close()
	}()
	bcastResp, err := httpClient.Get(baseURL + "/__forge/broadcast")
	if err != nil {
		t.Fatalf("GET /__forge/broadcast failed: %v", err)
	}
	_, _ = io.ReadAll(bcastResp.Body)
	_ = bcastResp.Body.Close()

	var bcastFrame string
	for i := 0; i < 6; i++ {
		f, rerr := wsClientA.ReadTextFrame(3 * time.Second)
		if rerr != nil {
			err = rerr
			break
		}
		bcastFrame = f
		if strings.Contains(f, `"release_id":"rel-001"`) {
			err = nil
			break
		}
	}
	if err != nil || !strings.Contains(bcastFrame, `"release_id":"rel-001"`) {
		t.Fatalf("expected RawPress WebSocket broadcast frame for rel-001 on pre-cutover Client A, got frame=%q err=%v", bcastFrame, err)
	}

	// =========================================================================
	// 2. Cutover Under Load (rel-001 -> rel-002, Schema v2) Across All 4 Probes
	//    + Failed Release Isolation (rel-003-broken)
	// =========================================================================
	stopLoad := make(chan struct{})
	var loadWG sync.WaitGroup

	var pageReqCount, assetReqCount, dbActionReqCount atomic.Int64
	var httpErrorCount atomic.Int64
	var firstErrMsg atomic.Value
	var sawRel1Pages, sawRel2Pages, sawBrokenPages atomic.Int64
	var sawRel1Assets, sawRel2Assets atomic.Int64
	var wsConnects, wsMessages, wsReconnects atomic.Int64

	var latMu sync.Mutex
	var latencies []time.Duration
	recordLatency := func(d time.Duration) {
		latMu.Lock()
		latencies = append(latencies, d)
		latMu.Unlock()
	}
	recordError := func(msg string) {
		if httpErrorCount.Add(1) == 1 {
			firstErrMsg.Store(msg)
		}
	}

	// 2 workers polling PHP pages (`GET /__forge/page`)
	for i := 0; i < 2; i++ {
		loadWG.Add(1)
		go func() {
			defer loadWG.Done()
			c := &http.Client{Timeout: 5 * time.Second}
			for {
				select {
				case <-stopLoad:
					return
				default:
				}
				t0 := time.Now()
				resp, rerr := c.Get(baseURL + "/__forge/page")
				recordLatency(time.Since(t0))
				pageReqCount.Add(1)
				if rerr != nil {
					recordError(fmt.Sprintf("GET /__forge/page error: %v", rerr))
					continue
				}
				body, _ := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				if resp.StatusCode != http.StatusOK {
					recordError(fmt.Sprintf("GET /__forge/page status %d: %s", resp.StatusCode, string(body)))
					continue
				}
				rel := resp.Header.Get("X-Forge-Release")
				switch rel {
				case "rel-001":
					sawRel1Pages.Add(1)
				case "rel-002":
					sawRel2Pages.Add(1)
				default:
					sawBrokenPages.Add(1)
					recordError(fmt.Sprintf("unexpected release %q on /__forge/page", rel))
				}
				time.Sleep(15 * time.Millisecond)
			}
		}()
	}

	// 1 worker polling static assets (`GET /wp-content/plugins/rawpress/resources/assets/js/forge-release.js`)
	loadWG.Add(1)
	go func() {
		defer loadWG.Done()
		c := &http.Client{Timeout: 5 * time.Second}
		for {
			select {
			case <-stopLoad:
				return
			default:
			}
			t0 := time.Now()
			resp, rerr := c.Get(baseURL + "/wp-content/plugins/rawpress/resources/assets/js/forge-release.js")
			recordLatency(time.Since(t0))
			assetReqCount.Add(1)
			if rerr != nil {
				recordError(fmt.Sprintf("GET forge-release.js error: %v", rerr))
				continue
			}
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				recordError(fmt.Sprintf("GET forge-release.js status %d", resp.StatusCode))
				continue
			}
			text := string(body)
			if strings.Contains(text, `"rel-001"`) {
				sawRel1Assets.Add(1)
			} else if strings.Contains(text, `"rel-002"`) {
				sawRel2Assets.Add(1)
			} else {
				recordError(fmt.Sprintf("unexpected asset body: %s", text))
			}
			time.Sleep(15 * time.Millisecond)
		}
	}()

	// 1 worker executing MariaDB-backed actions (`POST /__forge/db-action`)
	loadWG.Add(1)
	go func() {
		defer loadWG.Done()
		c := &http.Client{Timeout: 5 * time.Second}
		for {
			select {
			case <-stopLoad:
				return
			default:
			}
			t0 := time.Now()
			resp, rerr := c.Post(baseURL+"/__forge/db-action", "application/json", strings.NewReader(`{"load":true}`))
			recordLatency(time.Since(t0))
			dbActionReqCount.Add(1)
			if rerr != nil {
				recordError(fmt.Sprintf("POST /__forge/db-action error: %v", rerr))
				continue
			}
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
				recordError(fmt.Sprintf("POST /__forge/db-action status %d: %s", resp.StatusCode, string(body)))
				continue
			}
			time.Sleep(25 * time.Millisecond)
		}
	}()

	// 1 worker maintaining a live WebSocket connection (`/ws`), receiving broadcasts and reconnecting cleanly on bridge drain
	loadWG.Add(1)
	go func() {
		defer loadWG.Done()
		c := &http.Client{Timeout: 3 * time.Second}
		for {
			select {
			case <-stopLoad:
				return
			default:
			}
			tok, _ := IssueRawPressGuestSocketToken(state1.SocketSecret, baseURL, time.Hour)
			u := fmt.Sprintf("ws://127.0.0.1:%d/ws?token=%s", state1.IngressPort, url.QueryEscape(tok))
			ws, derr := DialRawPressWebSocket(u, baseURL, "", 2*time.Second)
			if derr != nil {
				time.Sleep(20 * time.Millisecond)
				continue
			}
			wsConnects.Add(1)
			for {
				select {
				case <-stopLoad:
					_ = ws.Close()
					return
				default:
				}
				// Trigger a broadcast and read frame
				if bResp, bErr := c.Get(baseURL + "/__forge/broadcast"); bErr == nil {
					_, _ = io.ReadAll(bResp.Body)
					_ = bResp.Body.Close()
				}
				if _, rerr := ws.ReadTextFrame(1500 * time.Millisecond); rerr != nil {
					_ = ws.Close()
					wsReconnects.Add(1)
					break
				}
				wsMessages.Add(1)
				time.Sleep(40 * time.Millisecond)
			}
		}
	}()

	// Let pre-cutover traffic accumulate against rel-001
	time.Sleep(180 * time.Millisecond)
	cutoverLoadStart := time.Now()

	// Deploy rel-002 (Schema v2, backwards-compatible with v1)
	rec2 := doForgeJSON(t, forge, http.MethodPost, "/api/forge/sites/deploy", "alice", "org-acme", "deployer", map[string]any{
		"tenant_id":                     "org-acme",
		"site_id":                       site.ID,
		"release_id":                    "rel-002",
		"commit_sha":                    "9162f36-r2",
		"runtime_mode":                  "rawpress",
		"enable_test_probes":            true,
		"schema_version":                2,
		"min_compatible_schema_version": 1,
		"migration_sql":                 "INSERT INTO wp_options (option_name, option_value, autoload) VALUES ('rawpress_forge_custom_banner', 'banner-v2', 'yes') ON DUPLICATE KEY UPDATE option_value = VALUES(option_value);",
	})
	if rec2.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted for rel-002, got %d (%s)", rec2.Code, rec2.Body.String())
	}
	if _, err := forge.MVC.Queue.ProcessNext(ctx); err != nil {
		t.Fatalf("ProcessNext rel-002 failed: %v", err)
	}

	// Let post-cutover traffic accumulate against rel-002
	time.Sleep(180 * time.Millisecond)

	// Deploy broken release rel-003-broken (InjectBrokenPHPSyntax: true, EnableTestProbes: true) while load continues
	rec3 := doForgeJSON(t, forge, http.MethodPost, "/api/forge/sites/deploy", "alice", "org-acme", "deployer", map[string]any{
		"tenant_id":                "org-acme",
		"site_id":                  site.ID,
		"release_id":               "rel-003-broken",
		"commit_sha":               "badphp03",
		"runtime_mode":             "rawpress",
		"enable_test_probes":       true,
		"inject_broken_php_syntax": true,
	})
	if rec3.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted for rel-003-broken, got %d", rec3.Code)
	}
	var brokenResp map[string]any
	_ = json.Unmarshal(rec3.Body.Bytes(), &brokenResp)
	brokenJobID, _ := brokenResp["id"].(string)
	for {
		ran, perr := forge.MVC.Queue.ProcessNext(ctx)
		if perr != nil || !ran {
			break
		}
	}

	close(stopLoad)
	loadWG.Wait()
	cutoverLoadDuration := time.Since(cutoverLoadStart)

	// Compute latency percentiles
	latMu.Lock()
	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	var p50, p95, maxLat time.Duration
	if n := len(latencies); n > 0 {
		p50 = latencies[n*50/100]
		p95 = latencies[n*95/100]
		maxLat = latencies[n-1]
	}
	latMu.Unlock()

	t.Logf("Cutover Under Load Metrics: duration=%s totalReqs=%d (pages=%d assets=%d dbActions=%d) httpErrors=%d p50=%s p95=%s max=%s rel1Pages=%d rel2Pages=%d rel1Assets=%d rel2Assets=%d wsConnects=%d wsMessages=%d wsReconnects=%d",
		cutoverLoadDuration.Round(time.Millisecond),
		pageReqCount.Load()+assetReqCount.Load()+dbActionReqCount.Load(),
		pageReqCount.Load(), assetReqCount.Load(), dbActionReqCount.Load(),
		httpErrorCount.Load(),
		p50.Round(100*time.Microsecond), p95.Round(100*time.Microsecond), maxLat.Round(100*time.Microsecond),
		sawRel1Pages.Load(), sawRel2Pages.Load(), sawRel1Assets.Load(), sawRel2Assets.Load(),
		wsConnects.Load(), wsMessages.Load(), wsReconnects.Load())

	if httpErrorCount.Load() != 0 {
		t.Fatalf("expected 0 HTTP errors across real RawPress cutover and failed release, got %d (first error: %v)", httpErrorCount.Load(), firstErrMsg.Load())
	}
	if sawRel1Pages.Load() == 0 || sawRel2Pages.Load() == 0 {
		t.Fatalf("expected page pollers to observe both rel-001 (%d) and rel-002 (%d)", sawRel1Pages.Load(), sawRel2Pages.Load())
	}
	if sawRel1Assets.Load() == 0 || sawRel2Assets.Load() == 0 {
		t.Fatalf("expected asset pollers to observe both rel-001 (%d) and rel-002 (%d)", sawRel1Assets.Load(), sawRel2Assets.Load())
	}
	if sawBrokenPages.Load() != 0 {
		t.Fatalf("expected broken release rel-003-broken NEVER to be served, got %d responses", sawBrokenPages.Load())
	}

	// Verify warm OPcache proof: after `current` symlink switched to rel-002, pre-reload workers still served rel-001!
	state2, err := readSiteRuntimeState(site.RootDir)
	if err != nil {
		t.Fatalf("readSiteRuntimeState rel-002 failed: %v", err)
	}
	if state2.PreReloadObservedReleaseID != "rel-001" {
		t.Fatalf("expected PreReloadObservedReleaseID='rel-001' proving warm OPcache PHP workers still served old code after symlink switch until reload-runtime, got %q", state2.PreReloadObservedReleaseID)
	}
	t.Logf("Verified warm OPcache boundary: after switching `current` symlink to rel-002, pre-reload worker probe returned %q (worker PID %d -> %d) until explicit reload-runtime cutover",
		state2.PreReloadObservedReleaseID, state2.PreReloadObservedWorkerPID, state2.PostReloadObservedWorkerPID)

	// Verify old bridge process-group retirement and multi-client WebSocket behavior across cutover:
	// 1. Old rel-001 bridge process group (`rel1BridgePID`) must be completely retired (`!isProcessGroupAlive(rel1BridgePID)`).
	if isProcessGroupAlive(rel1BridgePID) {
		t.Fatalf("expected old rel-001 bridge process group %d (including Node & PHP workers) to be completely retired after cutover", rel1BridgePID)
	}
	// 2. Pre-cutover Client A (connected to rel-001 before cutover) must drain any buffered rel-001 frames
	// and observe connection closure/EOF when rel-001's bridge process group was retired.
	clientADrained := false
	drainDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(drainDeadline) {
		frameA, rerr := wsClientA.ReadTextFrame(300 * time.Millisecond)
		if rerr != nil {
			clientADrained = true
			break
		}
		if strings.Contains(frameA, `"release_id":"rel-002"`) {
			t.Fatalf("unexpected rel-002 frame on pre-cutover Client A connection before reconnect: %s", frameA)
		}
	}
	_ = wsClientA.Close()
	if !clientADrained {
		t.Fatalf("expected pre-cutover WebSocket Client A to observe clean drain/disconnect when rel-001 bridge process group %d retired", rel1BridgePID)
	}
	// 3. Reconnect Client A and connect a new post-cutover Client B; verify both receive broadcasts routed from rel-002!
	wsTokenAReconn, _ := IssueRawPressGuestSocketToken(state2.SocketSecret, baseURL, time.Hour)
	wsTokenB, _ := IssueRawPressGuestSocketToken(state2.SocketSecret, baseURL, time.Hour)
	wsClientAReconn, err := DialRawPressWebSocket(fmt.Sprintf("ws://127.0.0.1:%d/ws?token=%s", state2.IngressPort, url.QueryEscape(wsTokenAReconn)), baseURL, "", 3*time.Second)
	if err != nil {
		t.Fatalf("DialRawPressWebSocket reconnected Client A failed: %v", err)
	}
	defer func() { _ = wsClientAReconn.Close() }()
	wsClientB, err := DialRawPressWebSocket(fmt.Sprintf("ws://127.0.0.1:%d/ws?token=%s", state2.IngressPort, url.QueryEscape(wsTokenB)), baseURL, "", 3*time.Second)
	if err != nil {
		t.Fatalf("DialRawPressWebSocket post-cutover Client B failed: %v", err)
	}
	defer func() { _ = wsClientB.Close() }()

	bcastResp2, err := httpClient.Get(baseURL + "/__forge/broadcast")
	if err != nil {
		t.Fatalf("GET /__forge/broadcast on rel-002 failed: %v", err)
	}
	_, _ = io.ReadAll(bcastResp2.Body)
	_ = bcastResp2.Body.Close()

	readReleaseBroadcast := func(c *RawPressWSClient, wantRel string) (string, error) {
		var last string
		for i := 0; i < 6; i++ {
			f, rerr := c.ReadTextFrame(3 * time.Second)
			if rerr != nil {
				return last, rerr
			}
			last = f
			if strings.Contains(f, fmt.Sprintf(`"release_id":%q`, wantRel)) {
				return f, nil
			}
		}
		return last, fmt.Errorf("did not observe release_id=%s in %q", wantRel, last)
	}
	if fA, errA := readReleaseBroadcast(wsClientAReconn, "rel-002"); errA != nil {
		t.Fatalf("reconnected Client A did not receive rel-002 broadcast: %v (last=%q)", errA, fA)
	}
	if fB, errB := readReleaseBroadcast(wsClientB, "rel-002"); errB != nil {
		t.Fatalf("post-cutover Client B did not receive rel-002 broadcast: %v (last=%q)", errB, fB)
	}
	_ = wsClientAReconn.Close()
	_ = wsClientB.Close()
	t.Logf("Verified WebSocket cutover & old process-group retirement: oldBridgePGID=%d alive=false, Client A drained & reconnected, Client A + Client B both received rel-002 broadcast on newBridgePID=%d",
		rel1BridgePID, state2.ActiveBridgePID)

	// Verify broken release job failed in build-assets with PHP syntax error diagnostics and left rel-002 active
	brokenJob, ok := forge.MVC.Queue.Get(brokenJobID)
	if !ok || brokenJob.Status != queue.StatusFailed {
		t.Fatalf("expected rel-003-broken job StatusFailed, got %+v", brokenJob)
	}
	if !strings.Contains(brokenJob.LastError, "PHP syntax validation failed") {
		t.Fatalf("expected PHP syntax validation diagnostic in failed job LastError, got %q", brokenJob.LastError)
	}
	if state2.ActiveReleaseID != "rel-002" {
		t.Fatalf("expected ActiveReleaseID to remain rel-002 after broken release failure, got %q", state2.ActiveReleaseID)
	}

	// Verify shared upload still intact in rel-002
	uploadResp2, err := httpClient.Get(baseURL + "/wp-content/uploads/tenant-logo.svg")
	if err != nil {
		t.Fatalf("GET shared upload after rel-002 failed: %v", err)
	}
	uploadBody2, _ := io.ReadAll(uploadResp2.Body)
	_ = uploadResp2.Body.Close()
	if string(uploadBody2) != uploadSVG {
		t.Fatalf("expected shared upload preserved across rel-002, got %q", string(uploadBody2))
	}

	// =========================================================================
	// 3. Rollback & Database Migration Boundary (Safe Rollback vs Irreversible Refusal)
	// =========================================================================
	// 3a. Safe rollback from rel-002 (SchemaVersion 2, MinCompatibleSchemaVersion 1) -> rel-001 (SchemaVersion 1)
	rbRec := doForgeJSON(t, forge, http.MethodPost, "/api/forge/sites/rollback", "alice", "org-acme", "deployer", map[string]any{
		"tenant_id":         "org-acme",
		"site_id":           site.ID,
		"target_release_id": "rel-001",
	})
	if rbRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for safe code rollback to rel-001, got %d (%s)", rbRec.Code, rbRec.Body.String())
	}
	pageAfterRollback, err := httpClient.Get(baseURL + "/__forge/page")
	if err != nil {
		t.Fatalf("GET /__forge/page after rollback failed: %v", err)
	}
	_, _ = io.ReadAll(pageAfterRollback.Body)
	_ = pageAfterRollback.Body.Close()
	if pageAfterRollback.Header.Get("X-Forge-Release") != "rel-001" {
		t.Fatalf("expected live traffic to serve rel-001 after rollback, got %q", pageAfterRollback.Header.Get("X-Forge-Release"))
	}
	// Verify MariaDB schema v2 and accumulated action count were preserved across code rollback
	dbStateResp, err := httpClient.Get(baseURL + "/__forge/db-state")
	if err != nil {
		t.Fatalf("GET /__forge/db-state after rollback failed: %v", err)
	}
	var dbStateAfterRollback map[string]any
	_ = json.NewDecoder(dbStateResp.Body).Decode(&dbStateAfterRollback)
	_ = dbStateResp.Body.Close()
	if fmt.Sprint(dbStateAfterRollback["db_schema_version"]) != "2" {
		t.Fatalf("expected MariaDB db_schema_version=2 preserved after code rollback to rel-001, got %+v", dbStateAfterRollback)
	}

	// 3b. Deploy rel-004-breaking with destructive/irreversible schema boundary (SchemaVersion: 3, MinCompatibleSchemaVersion: 3)
	rec4 := doForgeJSON(t, forge, http.MethodPost, "/api/forge/sites/deploy", "alice", "org-acme", "deployer", map[string]any{
		"tenant_id":                     "org-acme",
		"site_id":                       site.ID,
		"release_id":                    "rel-004-breaking",
		"commit_sha":                    "9162f36-r4",
		"runtime_mode":                  "rawpress",
		"enable_test_probes":            true,
		"schema_version":                3,
		"min_compatible_schema_version": 3,
		"migration_sql":                 "INSERT INTO wp_options (option_name, option_value, autoload) VALUES ('rawpress_forge_schema_v3_only', 'v3-breaking', 'yes') ON DUPLICATE KEY UPDATE option_value = VALUES(option_value);",
	})
	if rec4.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted for rel-004-breaking, got %d (%s)", rec4.Code, rec4.Body.String())
	}
	if _, err := forge.MVC.Queue.ProcessNext(ctx); err != nil {
		t.Fatalf("ProcessNext rel-004-breaking failed: %v", err)
	}

	// Attempt to roll back from rel-004-breaking (MinCompatibleSchemaVersion: 3) to rel-001 (SchemaVersion: 1) -> must be refused (409 Conflict)!
	rbRefusedRec := doForgeJSON(t, forge, http.MethodPost, "/api/forge/sites/rollback", "alice", "org-acme", "deployer", map[string]any{
		"tenant_id":         "org-acme",
		"site_id":           site.ID,
		"target_release_id": "rel-001",
	})
	if rbRefusedRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict when rolling back across irreversible schema v3 -> v1, got %d (%s)", rbRefusedRec.Code, rbRefusedRec.Body.String())
	}
	var refusedPayload RollbackResult
	if err := json.Unmarshal(rbRefusedRec.Body.Bytes(), &refusedPayload); err != nil {
		t.Fatalf("unmarshal refused rollback payload failed: %v", err)
	}
	if refusedPayload.ErrorCode != "ROLLBACK_REFUSED_IRREVERSIBLE_SCHEMA" {
		t.Fatalf("expected error_code=ROLLBACK_REFUSED_IRREVERSIBLE_SCHEMA, got %+v", refusedPayload)
	}
	if refusedPayload.BackupFile == "" {
		t.Fatalf("expected backup_file in refused rollback response, got %+v", refusedPayload)
	}
	if stat, err := os.Stat(refusedPayload.BackupFile); err != nil || stat.Size() == 0 {
		t.Fatalf("expected non-empty pre-migration SQL dump at %q, got stat=%v err=%v", refusedPayload.BackupFile, stat, err)
	}
	t.Logf("Verified irreversible schema rollback refusal: error_code=%s backup=%s", refusedPayload.ErrorCode, refusedPayload.BackupFile)

	// 3c. Verify the pre-migration SQL dump restores cleanly into a separate disposable database (`rawpress_restore_verify`)
	// with expected schema v2 and synthetic data (`banner-v2`, `forge_db_action_count > 0`, no v3-breaking field),
	// while the active `rawpress_site` database remains untouched at schema v3!
	restoreVer, err := forge.VerifyBackupRestoreInDisposableDatabase(ctx, site.ID, refusedPayload.BackupFile)
	if err != nil {
		t.Fatalf("VerifyBackupRestoreInDisposableDatabase failed: %v", err)
	}
	if restoreVer.RestoredSchemaVersion != 2 || restoreVer.RestoredMinCompatibleVer != 1 {
		t.Fatalf("expected restored disposable DB schema=2 minCompat=1, got %+v", restoreVer)
	}
	if restoreVer.RestoredCustomBanner != "banner-v2" || restoreVer.RestoredDBActionCount <= 0 || restoreVer.RestoredHasV3BreakingField {
		t.Fatalf("expected restored disposable DB banner='banner-v2', actions>0, hasV3BreakingField=false, got %+v", restoreVer)
	}
	if restoreVer.ActiveDBSchemaVersion != 3 || !restoreVer.ActiveDBHasV3BreakingField {
		t.Fatalf("expected active rawpress_site DB to remain untouched at schema v3, got %+v", restoreVer)
	}
	t.Logf("Verified pre-migration SQL backup restore into disposable database %q: restoredSchema=v%d banner=%q actions=%d hasV3Field=%v (activeDBSchema=v%d)",
		restoreVer.DisposableDatabase, restoreVer.RestoredSchemaVersion, restoreVer.RestoredCustomBanner,
		restoreVer.RestoredDBActionCount, restoreVer.RestoredHasV3BreakingField, restoreVer.ActiveDBSchemaVersion)

	// =========================================================================
	// 4. Tenant Isolation & Authorization on Runtime Status and Rollback
	// =========================================================================
	crossTenantStatus := doForgeJSON(t, forge, http.MethodGet, "/api/forge/sites/runtime-status?site_id="+site.ID, "bob", "org-globex", "deployer", nil)
	if crossTenantStatus.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for cross-tenant runtime-status, got %d", crossTenantStatus.Code)
	}
	crossTenantRollback := doForgeJSON(t, forge, http.MethodPost, "/api/forge/sites/rollback", "bob", "org-globex", "deployer", map[string]any{
		"tenant_id":         "org-globex",
		"site_id":           site.ID,
		"target_release_id": "rel-002",
	})
	if crossTenantRollback.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for cross-tenant rollback, got %d", crossTenantRollback.Code)
	}
	viewerRollback := doForgeJSON(t, forge, http.MethodPost, "/api/forge/sites/rollback", "carol", "org-acme", "viewer", map[string]any{
		"tenant_id":         "org-acme",
		"site_id":           site.ID,
		"target_release_id": "rel-002",
	})
	if viewerRollback.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for viewer role on rollback, got %d", viewerRollback.Code)
	}
	globexCtx := mvc.WithOperationActor(ctx, mvc.OperationActor{
		SubjectID:  "bob",
		TenantID:   "org-globex",
		Roles:      []string{"deployer"},
		Attributes: map[string]string{"require_access_grant": "true"},
	})
	if _, err := forge.RollbackSiteRelease(globexCtx, "org-globex", site.ID, "rel-002"); !errors.Is(err, mvc.ErrOperationForbidden) {
		t.Fatalf("expected ErrOperationForbidden at direct adapter boundary for cross-tenant rollback, got %v", err)
	}

	// =========================================================================
	// 5. Ownership Handoff Fencing Between Validation and Real Activation
	// =========================================================================
	// Pause Worker 1 right after migrate-database, expire its lease, let Worker 2 claim and deploy
	// with a higher ResourceEpoch, and verify Worker 1 is fenced by VerifyResourceLease!
	worker1Paused := make(chan struct{})
	releaseWorker1 := make(chan struct{})
	var pauseOnce sync.Once
	forge.SetActivationPauseHook("pause-fenced", func(job queue.Job) {
		pauseOnce.Do(func() {
			close(worker1Paused)
			<-releaseWorker1
		})
	})

	recFenced := doForgeJSON(t, forge, http.MethodPost, "/api/forge/sites/deploy", "alice", "org-acme", "deployer", map[string]any{
		"tenant_id":                     "org-acme",
		"site_id":                       site.ID,
		"release_id":                    "rel-005-fenced",
		"commit_sha":                    "9162f36-r5",
		"runtime_mode":                  "rawpress",
		"enable_test_probes":            true,
		"schema_version":                3,
		"min_compatible_schema_version": 3,
		"pause_after_validation_key":    "pause-fenced",
	})
	if recFenced.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted for rel-005-fenced, got %d", recFenced.Code)
	}

	var worker1Err error
	worker1Done := make(chan struct{})
	go func() {
		defer close(worker1Done)
		_, worker1Err = forge.MVC.Queue.ProcessNext(ctx)
	}()

	<-worker1Paused
	// Wait 5ms so Worker 1's HeartbeatAt is older than 1ms, then reap stale running jobs so Worker 2 can claim the job
	time.Sleep(5 * time.Millisecond)
	reaped, err := forge.MVC.Queue.ReapStaleRunningJobs(ctx, 1*time.Millisecond)
	if err != nil || reaped != 1 {
		t.Fatalf("expected 1 stale running job reaped, got %d (%v)", reaped, err)
	}
	forge.SetActivationPauseHook("pause-fenced", nil)

	// Worker 2 claims and completes rel-005-fenced with higher LeaseEpoch
	if _, err := forge.MVC.Queue.ProcessNext(ctx); err != nil {
		t.Fatalf("Worker 2 ProcessNext failed: %v", err)
	}

	// Now deploy rel-006-winner on Worker 2 so that ResourceEpoch advances and if stalled Worker 1 were NOT fenced,
	// it would overwrite rel-006-winner back to rel-005-fenced!
	recWinner := doForgeJSON(t, forge, http.MethodPost, "/api/forge/sites/deploy", "alice", "org-acme", "deployer", map[string]any{
		"tenant_id":                     "org-acme",
		"site_id":                       site.ID,
		"release_id":                    "rel-006-winner",
		"commit_sha":                    "9162f36-r6",
		"runtime_mode":                  "rawpress",
		"enable_test_probes":            true,
		"schema_version":                3,
		"min_compatible_schema_version": 3,
	})
	if recWinner.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted for rel-006-winner, got %d", recWinner.Code)
	}
	if _, err := forge.MVC.Queue.ProcessNext(ctx); err != nil {
		t.Fatalf("Worker 2 ProcessNext rel-006-winner failed: %v", err)
	}

	// Resume stalled Worker 1 — VerifyResourceLease must reject it with ErrLeaseLost (and ProcessNext swallows ErrLeaseLost as a fenced no-op)!
	close(releaseWorker1)
	<-worker1Done
	if worker1Err != nil && !errors.Is(worker1Err, queue.ErrLeaseLost) {
		t.Fatalf("unexpected error from stalled Worker 1: %v", worker1Err)
	}

	// Verify live site is still serving rel-006-winner and was NOT overwritten by stalled Worker 1
	winnerPage, err := httpClient.Get(baseURL + "/__forge/page")
	if err != nil {
		t.Fatalf("GET /__forge/page after fencing test failed: %v", err)
	}
	_, _ = io.ReadAll(winnerPage.Body)
	_ = winnerPage.Body.Close()
	if winnerPage.Header.Get("X-Forge-Release") != "rel-006-winner" {
		t.Fatalf("expected live site to serve rel-006-winner after fencing stalled Worker 1, got %q", winnerPage.Header.Get("X-Forge-Release"))
	}

	// =========================================================================
	// 5b. Independent Component Failure & Recovery (`rawpress serve` vs `site-ingress-proxy`)
	// =========================================================================
	stateBeforeFaults, err := readSiteRuntimeState(site.RootDir)
	if err != nil {
		t.Fatalf("readSiteRuntimeState before component faults failed: %v", err)
	}
	origIngressPID := stateBeforeFaults.IngressPID
	origBridgePID := stateBeforeFaults.ActiveBridgePID
	origMariaDBPID := stateBeforeFaults.MariaDBPID

	// Case A: Kill child `rawpress serve` process group (`-origBridgePID`) while keeping `site-ingress-proxy` and `mariadbd` alive.
	_ = syscall.Kill(-origBridgePID, syscall.SIGKILL)
	_ = syscall.Kill(origBridgePID, syscall.SIGKILL)
	for i := 0; i < 20; i++ {
		if !isProcessGroupAlive(origBridgePID) {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !isProcessAliveWithSubstring(origIngressPID, "RAWGO_FORGE_INGRESS_PROXY") {
		t.Fatalf("expected site-ingress-proxy PID %d to remain alive when rawpress serve was killed", origIngressPID)
	}
	healBridgeRec := doForgeJSON(t, forge, http.MethodPost, "/api/forge/sites/ensure-health", "alice", "org-acme", "deployer", map[string]any{
		"tenant_id": "org-acme",
		"site_id":   site.ID,
	})
	if healBridgeRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/forge/sites/ensure-health after bridge kill, got %d (%s)", healBridgeRec.Code, healBridgeRec.Body.String())
	}
	stateAfterBridgeHeal, err := readSiteRuntimeState(site.RootDir)
	if err != nil {
		t.Fatalf("readSiteRuntimeState after bridge heal failed: %v", err)
	}
	if stateAfterBridgeHeal.ActiveBridgePID == origBridgePID || stateAfterBridgeHeal.ActiveBridgePID <= 0 {
		t.Fatalf("expected new ActiveBridgePID after bridge recovery, got %d (was %d)", stateAfterBridgeHeal.ActiveBridgePID, origBridgePID)
	}
	if stateAfterBridgeHeal.IngressPID != origIngressPID || stateAfterBridgeHeal.MariaDBPID != origMariaDBPID {
		t.Fatalf("expected healthy IngressPID (%d -> %d) and MariaDBPID (%d -> %d) NOT to be restarted during bridge recovery",
			origIngressPID, stateAfterBridgeHeal.IngressPID, origMariaDBPID, stateAfterBridgeHeal.MariaDBPID)
	}
	respAfterBridgeHeal, err := httpClient.Get(baseURL + "/__forge/page")
	if err != nil {
		t.Fatalf("GET /__forge/page after bridge recovery failed: %v", err)
	}
	_, _ = io.ReadAll(respAfterBridgeHeal.Body)
	_ = respAfterBridgeHeal.Body.Close()
	if respAfterBridgeHeal.StatusCode != http.StatusOK || respAfterBridgeHeal.Header.Get("X-Forge-Release") != "rel-006-winner" {
		t.Fatalf("expected 200 OK for rel-006-winner after bridge recovery, got status=%d rel=%q",
			respAfterBridgeHeal.StatusCode, respAfterBridgeHeal.Header.Get("X-Forge-Release"))
	}

	// Case B: Kill detached `site-ingress-proxy` process group (`-origIngressPID`) while keeping `rawpress serve` and `mariadbd` alive.
	healedBridgePID := stateAfterBridgeHeal.ActiveBridgePID
	_ = syscall.Kill(-origIngressPID, syscall.SIGKILL)
	_ = syscall.Kill(origIngressPID, syscall.SIGKILL)
	for i := 0; i < 20; i++ {
		if !isProcessGroupAlive(origIngressPID) {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !isProcessAliveWithSubstring(healedBridgePID, "rawpress") {
		t.Fatalf("expected rawpress serve PID %d to remain alive when site-ingress-proxy was killed", healedBridgePID)
	}
	healIngressRec := doForgeJSON(t, forge, http.MethodPost, "/api/forge/sites/ensure-health", "alice", "org-acme", "deployer", map[string]any{
		"tenant_id": "org-acme",
		"site_id":   site.ID,
	})
	if healIngressRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from /api/forge/sites/ensure-health after ingress proxy kill, got %d (%s)", healIngressRec.Code, healIngressRec.Body.String())
	}
	stateAfterIngressHeal, err := readSiteRuntimeState(site.RootDir)
	if err != nil {
		t.Fatalf("readSiteRuntimeState after ingress heal failed: %v", err)
	}
	if stateAfterIngressHeal.IngressPID == origIngressPID || stateAfterIngressHeal.IngressPID <= 0 {
		t.Fatalf("expected new IngressPID after ingress proxy recovery, got %d (was %d)", stateAfterIngressHeal.IngressPID, origIngressPID)
	}
	if stateAfterIngressHeal.ActiveBridgePID != healedBridgePID || stateAfterIngressHeal.MariaDBPID != origMariaDBPID {
		t.Fatalf("expected healthy ActiveBridgePID (%d -> %d) and MariaDBPID (%d -> %d) NOT to be restarted during ingress recovery",
			healedBridgePID, stateAfterIngressHeal.ActiveBridgePID, origMariaDBPID, stateAfterIngressHeal.MariaDBPID)
	}
	respAfterIngressHeal, err := httpClient.Get(baseURL + "/__forge/page")
	if err != nil {
		t.Fatalf("GET /__forge/page after ingress proxy recovery failed: %v", err)
	}
	_, _ = io.ReadAll(respAfterIngressHeal.Body)
	_ = respAfterIngressHeal.Body.Close()
	if respAfterIngressHeal.StatusCode != http.StatusOK || respAfterIngressHeal.Header.Get("X-Forge-Release") != "rel-006-winner" {
		t.Fatalf("expected 200 OK for rel-006-winner after ingress recovery, got status=%d rel=%q",
			respAfterIngressHeal.StatusCode, respAfterIngressHeal.Header.Get("X-Forge-Release"))
	}
	t.Logf("Verified independent component failure recovery: bridgePID (%d -> %d) and ingressPID (%d -> %d) recovered independently while MariaDBPID=%d stayed untouched",
		origBridgePID, healedBridgePID, origIngressPID, stateAfterIngressHeal.IngressPID, origMariaDBPID)

	// =========================================================================
	// 5c. Production-Mode Instrumentation Exclusion (`enable_test_probes: false`) & Secret Redaction
	// =========================================================================
	// 1. Verify `inject_broken_php_syntax: true` is rejected when `enable_test_probes: false`
	rejectBrokenProd := doForgeJSON(t, forge, http.MethodPost, "/api/forge/sites/deploy", "alice", "org-acme", "deployer", map[string]any{
		"tenant_id":                "org-acme",
		"site_id":                  site.ID,
		"release_id":               "rel-prod-reject-broken",
		"commit_sha":               "9162f36-reject",
		"runtime_mode":             "rawpress",
		"enable_test_probes":       false,
		"inject_broken_php_syntax": true,
	})
	if rejectBrokenProd.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 Bad Request when inject_broken_php_syntax=true and enable_test_probes=false, got %d (%s)",
			rejectBrokenProd.Code, rejectBrokenProd.Body.String())
	}

	// 2. Deploy production-hardened release `rel-008-prod-hardened` (`enable_test_probes: false` by default)
	recProd := doForgeJSON(t, forge, http.MethodPost, "/api/forge/sites/deploy", "alice", "org-acme", "deployer", map[string]any{
		"tenant_id":                     "org-acme",
		"site_id":                       site.ID,
		"release_id":                    "rel-008-prod-hardened",
		"commit_sha":                    "9162f36-r8-prod",
		"runtime_mode":                  "rawpress",
		"enable_test_probes":            false,
		"schema_version":                3,
		"min_compatible_schema_version": 3,
	})
	if recProd.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted for rel-008-prod-hardened, got %d (%s)", recProd.Code, recProd.Body.String())
	}
	var prodJob queue.Job
	_ = json.Unmarshal(recProd.Body.Bytes(), &prodJob)
	if _, err := forge.MVC.Queue.ProcessNext(ctx); err != nil {
		t.Fatalf("ProcessNext rel-008-prod-hardened failed: %v", err)
	}
	if gotProdJob, ok := forge.MVC.Queue.Get(prodJob.ID); !ok || gotProdJob.Status != queue.StatusCompleted {
		t.Fatalf("expected rel-008-prod-hardened job to complete, got ok=%v status=%s err=%q",
			ok, gotProdJob.Status, gotProdJob.LastError)
	}

	// 3. Verify `/__forge/page`, `/__forge/db-state`, `/__forge/db-action`, and `/__forge/broadcast` are NOT registered in production mode!
	for _, probeSpec := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/__forge/page"},
		{http.MethodGet, "/__forge/db-state"},
		{http.MethodPost, "/__forge/db-action"},
		{http.MethodGet, "/__forge/broadcast"},
	} {
		req, _ := http.NewRequest(probeSpec.method, baseURL+probeSpec.path, nil)
		resp, rerr := httpClient.Do(req)
		if rerr != nil {
			t.Fatalf("%s %s in production mode failed: %v", probeSpec.method, probeSpec.path, rerr)
		}
		bodyBytes, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if strings.Contains(string(bodyBytes), `id="active-release"`) ||
			strings.Contains(string(bodyBytes), `"last_migration_release"`) ||
			strings.Contains(string(bodyBytes), `"db_actions"`) {
			t.Fatalf("expected test probe %s %s to be unregistered when enable_test_probes=false, got status=%d body=%s",
				probeSpec.method, probeSpec.path, resp.StatusCode, string(bodyBytes))
		}
	}

	// 4. Verify `/__rawpress/forge-health` requires `X-Forge-Secret` (403 without secret, 200 with secret)
	unauthHealthResp, err := httpClient.Get(baseURL + "/__rawpress/forge-health")
	if err != nil {
		t.Fatalf("GET /__rawpress/forge-health unauthenticated failed: %v", err)
	}
	_, _ = io.ReadAll(unauthHealthResp.Body)
	_ = unauthHealthResp.Body.Close()
	if unauthHealthResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden on unauthenticated /__rawpress/forge-health, got %d", unauthHealthResp.StatusCode)
	}
	authHealthReq, _ := http.NewRequest(http.MethodGet, baseURL+"/__rawpress/forge-health", nil)
	authHealthReq.Header.Set("X-Forge-Secret", stateAfterIngressHeal.SocketSecret)
	authHealthResp, err := httpClient.Do(authHealthReq)
	if err != nil {
		t.Fatalf("GET /__rawpress/forge-health authenticated failed: %v", err)
	}
	authHealthBody, _ := io.ReadAll(authHealthResp.Body)
	_ = authHealthResp.Body.Close()
	if authHealthResp.StatusCode != http.StatusOK || !strings.Contains(string(authHealthBody), `"release_id":"rel-008-prod-hardened"`) {
		t.Fatalf("expected 200 OK with release_id=rel-008-prod-hardened on authenticated /__rawpress/forge-health, got status=%d body=%s",
			authHealthResp.StatusCode, string(authHealthBody))
	}

	// 5. Verify `GET /api/forge/sites/runtime-status` redacts `socket_secret`
	statusRec := doForgeJSON(t, forge, http.MethodGet, "/api/forge/sites/runtime-status?site_id="+site.ID, "alice", "org-acme", "deployer", nil)
	if statusRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on /api/forge/sites/runtime-status, got %d", statusRec.Code)
	}
	if strings.Contains(statusRec.Body.String(), "socket_secret") || strings.Contains(statusRec.Body.String(), stateAfterIngressHeal.SocketSecret) {
		t.Fatalf("expected socket_secret to be redacted from /api/forge/sites/runtime-status response, got %s", statusRec.Body.String())
	}
	t.Logf("Verified production-mode test probe exclusion (enable_test_probes=false), authenticated /__rawpress/forge-health, and SocketSecret redaction")

	// =========================================================================
	// 6. Process-Group Cleanup on Cancelled Build Subprocess Tree
	// =========================================================================
	pidFile := filepath.Join(t.TempDir(), "grandchild.pid")
	recCancelPG := doForgeJSON(t, forge, http.MethodPost, "/api/forge/sites/deploy", "alice", "org-acme", "deployer", map[string]any{
		"tenant_id":     "org-acme",
		"site_id":       site.ID,
		"release_id":    "rel-007-pgid-cancel",
		"commit_sha":    "9162f36-r7",
		"build_command": fmt.Sprintf("sleep 60 & echo $! > %s; wait", pidFile),
	})
	if recCancelPG.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted for rel-007-pgid-cancel, got %d", recCancelPG.Code)
	}
	var pgJob queue.Job
	_ = json.Unmarshal(recCancelPG.Body.Bytes(), &pgJob)

	pgWorkerDone := make(chan error, 1)
	go func() {
		_, perr := forge.MVC.Queue.ProcessNext(ctx)
		pgWorkerDone <- perr
	}()

	// Wait until grandchild PID file is written by the build command
	var grandchildPID int
	pidDeadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(pidDeadline) {
		if rawPID, rerr := os.ReadFile(pidFile); rerr == nil && len(strings.TrimSpace(string(rawPID))) > 0 {
			grandchildPID, _ = strconv.Atoi(strings.TrimSpace(string(rawPID)))
			if grandchildPID > 0 {
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	if grandchildPID <= 0 {
		t.Fatalf("timed out waiting for grandchild PID file %s", pidFile)
	}

	cancelRec := doForgeJSON(t, forge, http.MethodPost, "/api/operations/cancel", "alice", "org-acme", "deployer", map[string]string{
		"id":     pgJob.ID,
		"reason": "verify process-group cleanup on real site build",
	})
	if cancelRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from cancel endpoint, got %d (%s)", cancelRec.Code, cancelRec.Body.String())
	}
	<-pgWorkerDone
	time.Sleep(150 * time.Millisecond)
	if isProcessAliveWithSubstring(grandchildPID, "sleep") {
		t.Fatalf("expected grandchild process %d to be killed with process group on cancellation, but it is still alive", grandchildPID)
	}
}

// TestHelperRawPressCrashChild runs inside a real child OS process, deploys a real RawPress
// release (`rel-crash-real`), and pauses for SIGKILL right after `reload-runtime` switches
// the live RawPress bridge and before `CompleteExternalEffect` acknowledges completion.
func TestHelperRawPressCrashChild(t *testing.T) {
	if os.Getenv("RAWGO_FORGE_RAWPRESS_CRASH_HELPER") != "1" {
		return
	}
	dataDir := os.Getenv("RAWGO_FORGE_DATADIR")
	ctx := context.Background()
	forge, err := NewForgeApp(dataDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "child NewForgeApp failed: %v\n", err)
		os.Exit(2)
	}
	site := forge.RegisterSite(ForgeSite{
		ID:               "site-rawpress-crash",
		TenantID:         "org-acme",
		ServerID:         "srv-crash-real",
		Domain:           "crash.rawpress.local",
		RuntimeMode:      "rawpress",
		AllowTestProbes:  true,
		AllowRootFixture: true,
	})
	actorCtx := mvc.WithOperationActor(ctx, mvc.OperationActor{
		SubjectID:  "alice",
		TenantID:   "org-acme",
		Roles:      []string{"deployer"},
		Attributes: map[string]string{"require_access_grant": "true"},
	})
	crashJob, err := forge.MVC.SubmitManagedOperation(actorCtx, mvc.ManagedOperationRequest{
		JobType:        "forge.site.deploy",
		Queue:          "deployments",
		Timeout:        120 * time.Second,
		TenantID:       "org-acme",
		ResourceType:   "site",
		ResourceID:     site.ID,
		Action:         "deploy",
		ConflictPolicy: queue.ConflictReject,
		Payload: DeployReleasePayload{
			SiteID:                     site.ID,
			ReleaseID:                  "rel-crash-real",
			CommitSHA:                  "9162f36-crash",
			EnableTestProbes:           true,
			SchemaVersion:              1,
			MinCompatibleSchemaVersion: 1,
		},
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "child SubmitManagedOperation failed: %v\n", err)
		os.Exit(2)
	}
	_, perr := forge.MVC.Queue.ProcessNext(ctx)
	if got, ok := forge.MVC.Queue.Get(crashJob.ID); ok {
		fmt.Fprintf(os.Stderr, "child ProcessNext returned: perr=%v status=%s lastErr=%q\n", perr, got.Status, got.LastError)
	}
}

func TestRealRawPressSubprocessSIGKILLAfterRuntimeReloadAndIndependentSiteSurvival(t *testing.T) {
	if _, err := DiscoverRawPressToolchain(); err != nil {
		t.Skipf("real RawPress toolchain not available on this host: %v", err)
	}
	ctx := context.Background()
	dataDir := t.TempDir()

	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperRawPressCrashChild$")
	cmd.Env = append(os.Environ(),
		"RAWGO_FORGE_RAWPRESS_CRASH_HELPER=1",
		"RAWGO_FORGE_CRASH_AFTER_RUNTIME_RELOAD=1",
		"RAWGO_FORGE_DATADIR="+dataDir,
	)
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe failed: %v", err)
	}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		t.Fatalf("cmd.Start failed: %v", err)
	}

	readyCh := make(chan struct{})
	var sawReady atomic.Bool
	go func() {
		defer close(readyCh)
		buf := make([]byte, 256)
		var acc string
		for {
			n, rerr := stdoutPipe.Read(buf)
			if n > 0 {
				acc += string(buf[:n])
				if strings.Contains(acc, "FORGE_READY_FOR_SIGKILL_AFTER_RUNTIME_RELOAD") {
					sawReady.Store(true)
					return
				}
			}
			if rerr != nil {
				return
			}
		}
	}()

	select {
	case <-readyCh:
		if !sawReady.Load() {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			t.Fatalf("child exited before FORGE_READY_FOR_SIGKILL_AFTER_RUNTIME_RELOAD; stderr=%s", stderrBuf.String())
		}
	case <-time.After(90 * time.Second):
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("timed out waiting for FORGE_READY_FOR_SIGKILL_AFTER_RUNTIME_RELOAD; stderr=%s", stderrBuf.String())
	}

	// Kill the Forge worker process with SIGKILL before CompleteExternalEffect can record completion
	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("cmd.Process.Kill failed: %v", err)
	}
	_ = cmd.Wait()

	// Verify that while Forge is completely dead (no ForgeApp running at all), the deployed RawPress site
	// (`mariadbd` + `rawpress serve` + `site-ingress-proxy`) is alive and serving HTTP + MariaDB traffic!
	siteRoot := filepath.Join(dataDir, "sites", "org-acme", "site-rawpress-crash")
	stateWhileForgeDead, err := readSiteRuntimeState(siteRoot)
	if err != nil {
		t.Fatalf("readSiteRuntimeState while Forge dead failed: %v", err)
	}
	defer func() {
		forgeCleanup, err := NewForgeApp(dataDir)
		if err == nil {
			forgeCleanup.RegisterSite(ForgeSite{
				ID:               "site-rawpress-crash",
				TenantID:         "org-acme",
				ServerID:         "srv-crash-real",
				Domain:           "crash.rawpress.local",
				RuntimeMode:      "rawpress",
				AllowTestProbes:  true,
				AllowRootFixture: true,
			})
			_ = forgeCleanup.StopSiteRuntime("site-rawpress-crash")
			_ = forgeCleanup.MVC.Shutdown(ctx)
		}
	}()

	baseURL := fmt.Sprintf("http://127.0.0.1:%d", stateWhileForgeDead.IngressPort)
	httpClient := &http.Client{Timeout: 5 * time.Second}
	respWhileDead, err := httpClient.Get(baseURL + "/__forge/page")
	if err != nil {
		t.Fatalf("expected deployed RawPress site to serve traffic while Forge worker is dead, got err: %v", err)
	}
	_, _ = io.ReadAll(respWhileDead.Body)
	_ = respWhileDead.Body.Close()
	if respWhileDead.StatusCode != http.StatusOK || respWhileDead.Header.Get("X-Forge-Release") != "rel-crash-real" {
		t.Fatalf("expected 200 OK with X-Forge-Release=rel-crash-real while Forge is dead, got status=%d header=%q",
			respWhileDead.StatusCode, respWhileDead.Header.Get("X-Forge-Release"))
	}

	// Now start a fresh ForgeApp instance against dataDir and verify uncertain-effect reconciliation
	forgeRecovered, err := NewForgeApp(dataDir)
	if err != nil {
		t.Fatalf("NewForgeApp after SIGKILL failed: %v", err)
	}
	defer func() {
		_ = forgeRecovered.MVC.Shutdown(ctx)
	}()
	site := forgeRecovered.RegisterSite(ForgeSite{
		ID:               "site-rawpress-crash",
		TenantID:         "org-acme",
		ServerID:         "srv-crash-real",
		Domain:           "crash.rawpress.local",
		RuntimeMode:      "rawpress",
		AllowTestProbes:  true,
		AllowRootFixture: true,
	})

	uncertainJobs := forgeRecovered.MVC.Queue.List(queue.StatusUncertain)
	if len(uncertainJobs) != 1 {
		t.Fatalf("expected 1 StatusUncertain job after SIGKILL during reload-runtime, got %+v", uncertainJobs)
	}
	jobID := uncertainJobs[0].ID

	// ReconcileUncertainJobs probes the live RawPress runtime and re-queues the job so the final step checkpoint completes
	// without re-running migrations or spawning duplicate bridges!
	bridgePIDBefore := stateWhileForgeDead.ActiveBridgePID
	resolved, err := forgeRecovered.MVC.Queue.ReconcileUncertainJobs(ctx)
	if err != nil || resolved != 1 {
		t.Fatalf("expected 1 uncertain job reconciled, got resolved=%d err=%v", resolved, err)
	}
	if ran, err := forgeRecovered.MVC.Queue.ProcessNext(ctx); err != nil || !ran {
		t.Fatalf("expected resumed job to finish final step checkpoint after reconciliation: ran=%v err=%v", ran, err)
	}
	finalJob, ok := forgeRecovered.MVC.Queue.Get(jobID)
	if !ok || finalJob.Status != queue.StatusCompleted {
		t.Fatalf("expected finalJob StatusCompleted after reconciliation continuation, got %+v", finalJob)
	}
	stateAfterReconcile, err := readSiteRuntimeState(site.RootDir)
	if err != nil {
		t.Fatalf("readSiteRuntimeState after reconcile failed: %v", err)
	}
	if stateAfterReconcile.ActiveBridgePID != bridgePIDBefore {
		t.Fatalf("expected reconciliation to preserve healthy running bridge PID %d without duplicate restart, got %d",
			bridgePIDBefore, stateAfterReconcile.ActiveBridgePID)
	}

	// Verify SSE Last-Event-ID replay (`>=`) across restart
	token, err := forgeRecovered.IssueActorToken(mvc.OperationActor{
		SubjectID: "alice",
		TenantID:  "org-acme",
		Roles:     []string{"deployer"},
	}, time.Hour)
	if err != nil {
		t.Fatalf("IssueActorToken failed: %v", err)
	}
	sseReq := httptest.NewRequest(http.MethodGet, "/api/operations/stream?id="+jobID, nil)
	sseReq.Header.Set("Authorization", "Bearer "+token)
	sseReq.Header.Set("Last-Event-ID", "2")
	sseRec := httptest.NewRecorder()
	forgeRecovered.MVC.Router.ServeHTTP(sseRec, sseReq)
	if sseRec.Code != http.StatusOK || !strings.Contains(sseRec.Body.String(), "id: 3\n") || !strings.Contains(sseRec.Body.String(), "event: job.completed") {
		t.Fatalf("expected SSE replay after restart to include id: 3 and job.completed, got status=%d body=%s", sseRec.Code, sseRec.Body.String())
	}

	// Finally, shut down ForgeRecovered and verify the deployed RawPress site STILL serves traffic independently!
	_ = forgeRecovered.MVC.Shutdown(ctx)
	respAfterShutdown, err := httpClient.Get(baseURL + "/__forge/page")
	if err != nil {
		t.Fatalf("expected deployed RawPress site to survive ForgeApp.MVC.Shutdown, got err: %v", err)
	}
	_, _ = io.ReadAll(respAfterShutdown.Body)
	_ = respAfterShutdown.Body.Close()
	if respAfterShutdown.StatusCode != http.StatusOK || respAfterShutdown.Header.Get("X-Forge-Release") != "rel-crash-real" {
		t.Fatalf("expected 200 OK with X-Forge-Release=rel-crash-real after Forge shutdown, got status=%d header=%q",
			respAfterShutdown.StatusCode, respAfterShutdown.Header.Get("X-Forge-Release"))
	}
}

// TestFixtureVsDeployableDefaults_RootGuard_MariaDBTransport_And_ProbePolicy verifies Section 4:
// 1. Root-container execution (mariadbd --user=root, WP_CLI_ALLOW_ROOT=1) is rejected when euid==0
//    unless explicitly opted in via site.AllowRootFixture, RAWPRESS_FORGE_ALLOW_ROOT_FIXTURE=1,
//    or a dedicated non-root site.RuntimeUser.
// 2. --skip-ssl is strictly restricted to local Unix-socket MariaDB connections and rejected with
//    ErrInsecureDatabaseTransport on any TCP/network host.
// 3. Default production sites (AllowTestProbes: false) reject enable_test_probes=true and
//    inject_broken_php_syntax=true on both HTTP and direct worker submission paths.
func TestFixtureVsDeployableDefaults_RootGuard_MariaDBTransport_And_ProbePolicy(t *testing.T) {
	// 1. Verify resolveSiteRuntimeExecutionProfile separates non-root host, non-root service account, and root-container fixture
	if prof, allowRoot, user, err := resolveSiteRuntimeExecutionProfile(501, ForgeSite{ID: "s1"}, ""); err != nil || prof != "non-root-host" || allowRoot || user != "" {
		t.Fatalf("unexpected non-root profile: prof=%q allowRoot=%v user=%q err=%v", prof, allowRoot, user, err)
	}
	if _, _, _, err := resolveSiteRuntimeExecutionProfile(0, ForgeSite{ID: "s1"}, ""); !errors.Is(err, ErrRootRuntimeDisallowed) {
		t.Fatalf("expected ErrRootRuntimeDisallowed when euid==0 without AllowRootFixture or RuntimeUser, got %v", err)
	}
	if prof, allowRoot, user, err := resolveSiteRuntimeExecutionProfile(0, ForgeSite{ID: "s1", RuntimeUser: "rawpress"}, ""); err != nil || prof != "non-root-service-account" || allowRoot || user != "rawpress" {
		t.Fatalf("expected non-root-service-account with allowRoot=false for RuntimeUser=rawpress, got prof=%q allowRoot=%v user=%q err=%v", prof, allowRoot, user, err)
	}
	if prof, allowRoot, user, err := resolveSiteRuntimeExecutionProfile(0, ForgeSite{ID: "s1", AllowRootFixture: true}, ""); err != nil || prof != "root-container-fixture" || !allowRoot || user != "root" {
		t.Fatalf("expected root-container-fixture when AllowRootFixture=true, got prof=%q allowRoot=%v user=%q err=%v", prof, allowRoot, user, err)
	}
	if prof, allowRoot, user, err := resolveSiteRuntimeExecutionProfile(0, ForgeSite{ID: "s1"}, "1"); err != nil || prof != "root-container-fixture" || !allowRoot || user != "root" {
		t.Fatalf("expected root-container-fixture when RAWPRESS_FORGE_ALLOW_ROOT_FIXTURE=1, got prof=%q allowRoot=%v user=%q err=%v", prof, allowRoot, user, err)
	}

	// 2. Verify buildMariaDBClientArgs strictly isolates --skip-ssl to local Unix sockets
	unixArgs, err := buildMariaDBClientArgs("/tmp/rpfg-sock/db.sock", "", 0, true, "-u", "root")
	if err != nil {
		t.Fatalf("expected Unix socket client args to succeed, got %v", err)
	}
	joinedUnix := strings.Join(unixArgs, " ")
	if !strings.Contains(joinedUnix, "--protocol=SOCKET") || !strings.Contains(joinedUnix, "--skip-ssl") {
		t.Fatalf("expected --protocol=SOCKET and --skip-ssl for Unix socket, got %v", unixArgs)
	}
	if _, err := buildMariaDBClientArgs("", "db.internal.acme", 3306, true, "-u", "app"); !errors.Is(err, ErrInsecureDatabaseTransport) {
		t.Fatalf("expected ErrInsecureDatabaseTransport when requesting --skip-ssl on TCP host, got %v", err)
	}
	if _, err := buildMariaDBClientArgs("/tmp/rpfg-sock/db.sock", "127.0.0.1", 3306, true, "-u", "app"); !errors.Is(err, ErrInsecureDatabaseTransport) {
		t.Fatalf("expected ErrInsecureDatabaseTransport when TCP host/port is present alongside allowUnixSkipSSL=true, got %v", err)
	}
	tcpSafeArgs, err := buildMariaDBClientArgs("", "db.internal.acme", 3306, false, "-u", "app")
	if err != nil {
		t.Fatalf("expected TCP client args with allowUnixSkipSSL=false to succeed, got %v", err)
	}
	if strings.Contains(strings.Join(tcpSafeArgs, " "), "--skip-ssl") {
		t.Fatalf("TCP client args must never contain --skip-ssl: %v", tcpSafeArgs)
	}

	// 3. Verify default production site (AllowTestProbes: false) rejects enable_test_probes=true and inject_broken_php_syntax=true
	ctx := context.Background()
	forge, err := NewForgeApp(t.TempDir())
	if err != nil {
		t.Fatalf("NewForgeApp failed: %v", err)
	}
	defer func() { _ = forge.MVC.Shutdown(ctx) }()

	prodSite := forge.RegisterSite(ForgeSite{
		ID:          "site-strict-prod-defaults",
		TenantID:    "org-acme",
		ServerID:    "srv-1",
		Domain:      "strict.acme.local",
		RuntimeMode: "filesystem",
		// AllowTestProbes defaults to false
	})

	rejectProbesHTTP := doForgeJSON(t, forge, http.MethodPost, "/api/forge/sites/deploy", "alice", "org-acme", "deployer", map[string]any{
		"tenant_id":          "org-acme",
		"site_id":            prodSite.ID,
		"release_id":         "rel-disallow-probes",
		"commit_sha":         "a1b2c3d",
		"enable_test_probes": true,
	})
	if rejectProbesHTTP.Code != http.StatusBadRequest || !strings.Contains(rejectProbesHTTP.Body.String(), "AllowTestProbes") {
		t.Fatalf("expected 400 Bad Request rejecting enable_test_probes=true on default production site, got %d (%s)",
			rejectProbesHTTP.Code, rejectProbesHTTP.Body.String())
	}

	// Also verify the worker rejects direct submission if a caller bypasses the HTTP route
	actorCtx := mvc.WithOperationActor(ctx, mvc.OperationActor{
		SubjectID:  "alice",
		TenantID:   "org-acme",
		Roles:      []string{"deployer"},
		Attributes: map[string]string{"require_access_grant": "true"},
	})
	directJob, err := forge.MVC.SubmitManagedOperation(actorCtx, mvc.ManagedOperationRequest{
		JobType:        "forge.site.deploy",
		Queue:          "deployments",
		TenantID:       "org-acme",
		ResourceType:   "site",
		ResourceID:     prodSite.ID,
		Action:         "deploy",
		ConflictPolicy: queue.ConflictReject,
		Payload: DeployReleasePayload{
			SiteID:           prodSite.ID,
			ReleaseID:        "rel-disallow-probes-direct",
			CommitSHA:        "a1b2c3d",
			EnableTestProbes: true,
		},
	})
	if err != nil {
		t.Fatalf("SubmitManagedOperation failed: %v", err)
	}
	if _, err := forge.MVC.Queue.ProcessNext(ctx); err != nil {
		t.Fatalf("ProcessNext failed: %v", err)
	}
	failedSnap, _ := forge.MVC.Queue.Get(directJob.ID)
	if failedSnap.Status != queue.StatusFailed || !strings.Contains(failedSnap.LastError, ErrTestProbesDisallowed.Error()) {
		t.Fatalf("expected worker to fail permanently with ErrTestProbesDisallowed on default production site, got status=%s err=%q",
			failedSnap.Status, failedSnap.LastError)
	}
}
