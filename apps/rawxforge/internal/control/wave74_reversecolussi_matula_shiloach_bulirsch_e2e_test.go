package control_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
)

func TestWave74ReverseColussiMatulaShiloachVishkinAndBulirschStoer(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"wave74-520@firstprinciplelab.test",
		"Wave 74 520-Primitive Architect",
		"FirstPrinciple#2026!",
		"First Principle Wave 74 520 Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "wave74-host-520", "us-east", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil || srv.State != domain.ServerOnline {
		t.Fatalf("EnrollBYOSServer: srv=%+v err=%v", srv, err)
	}

	proj, _ := svc.CreateProject(ctx, admin, org.OrgID, "Wave 74 520 Primitives", "ReverseColussi (517th) + Matula (518th) + Shiloach-Vishkin (519th) + Bulirsch-Stoer (520th)")
	appSvc, _ := svc.CreateService(ctx, admin, domain.Service{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, Name: "wave74-520-service", Framework: domain.FrameworkRawGo, CompositionMode: "mvc",
	})
	_, _ = svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID: org.OrgID, ProjectID: proj.ProjectID, ServiceID: appSvc.ServiceID, ServerID: srv.ServerID,
		Name: "Wave 74 Prod", Kind: "production", Domain: "era520.wave74.internal",
	})

	_, apiTok, err := svc.MintAPIToken(ctx, admin, org.OrgID, "wave74-cli-tok", domain.RoleOperator, 7)
	if err != nil {
		t.Fatalf("MintAPIToken: %v", err)
	}

	cliBin := filepath.Join(baseDir, "rawxforge-w74-cli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", cliBin, "./cmd/rawxforge")
	buildCmd.Dir = svc.AppRoot
	if out, berr := buildCmd.CombinedOutput(); berr != nil {
		t.Fatalf("go build rawxforge CLI: %v\n%s", berr, string(out))
	}

	baseURL := "http://" + svc.Addr()
	runCLI := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, cliBin, args...)
		out, cerr := cmd.CombinedOutput()
		if cerr != nil {
			t.Fatalf("CLI %v failed: %v\n%s", args, cerr, string(out))
		}
		return string(out)
	}

	// 1. 517th Primitive CLI: Colussi (1994) Reverse Colussi Two-Phase Scanner (/servers + HostAgent RPC)
	outRcClean := runCLI("reversecolussi-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-517th-reversecolussi-v78")
	if !strings.Contains(outRcClean, `"CERTIFIED_REVERSECOLUSSI_TWO_PHASE_CLEAN"`) || !strings.Contains(outRcClean, `"host_agent_verified": true`) || !strings.Contains(outRcClean, `"primitive_ordinal": 517`) || !strings.Contains(outRcClean, `"linear_worst_case_2n_ok": true`) {
		t.Fatalf("unexpected reversecolussi-certify output: %s", outRcClean)
	}
	outRcWarn := runCLI("reversecolussi-warn-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "warn-517th-reversecolussi")
	if !strings.Contains(outRcWarn, `"WARN_REVERSECOLUSSI_DRIFT"`) {
		t.Fatalf("unexpected reversecolussi-warn-drill output: %s", outRcWarn)
	}
	outRcBreach := runCLI("reversecolussi-breach-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "breach-517th-reversecolussi")
	if !strings.Contains(outRcBreach, `"CRITICAL_REVERSECOLUSSI_BREACH"`) {
		t.Fatalf("unexpected reversecolussi-breach-drill output: %s", outRcBreach)
	}
	outRcList := runCLI("reversecolussi-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outRcList, `"prod-517th-reversecolussi-v78"`) {
		t.Fatalf("unexpected reversecolussi-list output: %s", outRcList)
	}

	// 2. 518th Primitive CLI: Matula (1993) (2+epsilon) Edge-Connectivity (/networking + HostAgent RPC)
	outMatOpt := runCLI("matula-certify", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "prod-518th-matula-v78")
	if !strings.Contains(outMatOpt, `"CERTIFIED_MATULA_EDGE_CONNECTIVITY"`) || !strings.Contains(outMatOpt, `"host_agent_verified": true`) || !strings.Contains(outMatOpt, `"primitive_ordinal": 518`) || !strings.Contains(outMatOpt, `"two_plus_epsilon_bound_verified_ok": true`) {
		t.Fatalf("unexpected matula-certify output: %s", outMatOpt)
	}
	outMatWarn := runCLI("matula-margin-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "warn-518th-matula")
	if !strings.Contains(outMatWarn, `"WARN_MATULA_CONNECTIVITY_MARGIN"`) {
		t.Fatalf("unexpected matula-margin-drill output: %s", outMatWarn)
	}
	outMatChoke := runCLI("matula-choke-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--server-id", srv.ServerID, "--name", "choke-518th-matula")
	if !strings.Contains(outMatChoke, `"CRITICAL_MATULA_PARTITION_RISK"`) {
		t.Fatalf("unexpected matula-choke-drill output: %s", outMatChoke)
	}
	outMatList := runCLI("matula-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outMatList, `"prod-518th-matula-v78"`) {
		t.Fatalf("unexpected matula-list output: %s", outMatList)
	}

	// 3. 519th Primitive CLI: Shiloach-Vishkin (1981) Circular Ring Duel Canonizer (/observability)
	outSvClean := runCLI("shiloachvishkin-scan", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-519th-shiloach-v78")
	if !strings.Contains(outSvClean, `"CERTIFIED_SHILOACHVISHKIN_CANONICAL_CLEAN"`) || !strings.Contains(outSvClean, `"primitive_ordinal": 519`) || !strings.Contains(outSvClean, `"circular_equivalence_proven_ok": true`) {
		t.Fatalf("unexpected shiloachvishkin-scan output: %s", outSvClean)
	}
	outSvWarn := runCLI("shiloachvishkin-drift-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "warn-519th-shiloach")
	if !strings.Contains(outSvWarn, `"WARN_SHILOACHVISHKIN_CYCLIC_DRIFT"`) {
		t.Fatalf("unexpected shiloachvishkin-drift-drill output: %s", outSvWarn)
	}
	outSvStorm := runCLI("shiloachvishkin-storm-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "storm-519th-shiloach")
	if !strings.Contains(outSvStorm, `"CRITICAL_SHILOACHVISHKIN_PHASE_STORM"`) {
		t.Fatalf("unexpected shiloachvishkin-storm-drill output: %s", outSvStorm)
	}
	outSvList := runCLI("shiloachvishkin-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outSvList, `"prod-519th-shiloach-v78"`) {
		t.Fatalf("unexpected shiloachvishkin-list output: %s", outSvList)
	}

	// 4. 520th Primitive CLI (Milestone!): Bulirsch-Stoer (1964) Diagonal Rational Tariffs (/billing)
	outBsOpt := runCLI("bulirschstoer-solve", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "prod-520th-bulirsch-v78")
	if !strings.Contains(outBsOpt, `"CERTIFIED_BULIRSCHSTOER_DIAGONAL_OPTIMAL"`) || !strings.Contains(outBsOpt, `"primitive_ordinal": 520`) || !strings.Contains(outBsOpt, `"diagonal_tableau_pole_free_ok": true`) || !strings.Contains(outBsOpt, `"rational_outperforms_neville": true`) {
		t.Fatalf("unexpected bulirschstoer-solve output: %s", outBsOpt)
	}
	outBsWarn := runCLI("bulirschstoer-margin-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "warn-520th-bulirsch")
	if !strings.Contains(outBsWarn, `"WARN_BULIRSCHSTOER_BUDGET_MARGIN"`) {
		t.Fatalf("unexpected bulirschstoer-margin-drill output: %s", outBsWarn)
	}
	outBsOvercap := runCLI("bulirschstoer-overcap-drill", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID, "--name", "overcap-520th-bulirsch")
	if !strings.Contains(outBsOvercap, `"CRITICAL_BULIRSCHSTOER_BUDGET_EXCEEDED"`) {
		t.Fatalf("unexpected bulirschstoer-overcap-drill output: %s", outBsOvercap)
	}
	outBsList := runCLI("bulirschstoer-list", "--server", baseURL, "--token", apiTok, "--org-id", org.OrgID)
	if !strings.Contains(outBsList, `"prod-520th-bulirsch-v78"`) {
		t.Fatalf("unexpected bulirschstoer-list output: %s", outBsList)
	}

	// Verify Schema v78 .rfdr Disaster Recovery Snapshot & Restore round-trip across all 4 tables!
	snapBytes, _, err := svc.ExportControlPlaneSnapshot(ctx, admin, "Wave74#520PrimitivesDRPassphrase!")
	if err != nil {
		t.Fatalf("ExportControlPlaneSnapshot: %v", err)
	}
	restoredDir := filepath.Join(baseDir, "restored-v78-data")
	repDR, err := control.RestoreControlPlaneSnapshot(ctx, restoredDir, snapBytes, "Wave74#520PrimitivesDRPassphrase!")
	if err != nil {
		t.Fatalf("RestoreControlPlaneSnapshot: %v", err)
	}
	for _, tbl := range []string{
		domain.TableReverseColussiProofs,
		domain.TableMatulaProofs,
		domain.TableShiloachVishkinScans,
		domain.TableBulirschStoerPlans,
	} {
		if repDR.TableRowCounts[tbl] != 3 {
			t.Fatalf("expected 3 restored rows in %s, got %d", tbl, repDR.TableRowCounts[tbl])
		}
	}

	// Viewer RBAC check on mutating API
	_, viewerTok, _ := svc.MintAPIToken(ctx, admin, org.OrgID, "wave74-viewer", domain.RoleViewer, 1)
	reqDeny, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/v1/bulirschstoer-plans/solve", strings.NewReader(`{"org_id":"`+org.OrgID+`","planner_name":"deny","preset":"certified_bulirsch_optimal"}`))
	reqDeny.Header.Set("Authorization", "Bearer "+viewerTok)
	reqDeny.Header.Set("Content-Type", "application/json")
	respDeny, err := http.DefaultClient.Do(reqDeny)
	if err != nil || respDeny.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for viewer mutation, got %v err=%v", respDeny, err)
	}
	_ = respDeny.Body.Close()

	// =========================================================================
	// REAL-CHROME VISUAL & MODERN-WEB-GUIDANCE VERIFICATION (1440x900 & 390x844)
	// Verifying `responsive-table` + `sortable-table` + `single-line-overflow`
	// =========================================================================
	cdp, closeChrome := startRealChromeCDP(t)
	defer closeChrome()

	shotDir := strings.TrimSpace(os.Getenv("RAWXFORGE_SCREENSHOT_DIR"))
	saveShot := func(name string) {
		if shotDir == "" {
			return
		}
		_ = os.MkdirAll(shotDir, 0o755)
		res := cdp.call(t, "Page.captureScreenshot", map[string]any{"format": "png", "captureBeyondViewport": false})
		var parsed struct {
			Data string `json:"data"`
		}
		if json.Unmarshal(res, &parsed) == nil && parsed.Data != "" {
			if raw, err := base64.StdEncoding.DecodeString(parsed.Data); err == nil {
				_ = os.WriteFile(filepath.Join(shotDir, name), raw, 0o644)
			}
		}
	}

	assertNoOverflowAndNoBackticks := func(label string) {
		t.Helper()
		ok := cdp.evalString(t, `String(document.documentElement.scrollWidth <= window.innerWidth + 1 && !document.body.innerText.includes('`+"`"+`'))`)
		if ok != "true" {
			t.Fatalf("horizontal overflow or raw backtick detected on %s", label)
		}
	}

	scrollSection := func(id string) {
		t.Helper()
		cdp.evalString(t, `(() => {
			window.scrollTo({ top: document.documentElement.scrollHeight, behavior: 'instant' });
			void document.body.offsetHeight;
			const el = document.getElementById('`+id+`');
			if (!el) return '';
			const nav = document.querySelector('.rf-navbar, header');
			const navH = (nav ? nav.getBoundingClientRect().height : 72) + 20;
			const top = el.getBoundingClientRect().top + window.scrollY - navH;
			window.scrollTo({ top: Math.max(0, top), behavior: 'instant' });
			return '';
		})()`)
		time.Sleep(120 * time.Millisecond)
		cdp.evalString(t, `(() => {
			const el = document.getElementById('`+id+`');
			if (!el) return '';
			const nav = document.querySelector('.rf-navbar, header');
			const navH = (nav ? nav.getBoundingClientRect().height : 72) + 20;
			const top = el.getBoundingClientRect().top + window.scrollY - navH;
			window.scrollTo({ top: Math.max(0, top), behavior: 'instant' });
			return '';
		})()`)
	}

	verifyWave74Section := func(secID, wantVerdict string, isDesktop bool) {
		t.Helper()
		baseCheck := cdp.evalString(t, `(() => {
			const sec = document.getElementById('`+secID+`');
			if (!sec) return JSON.stringify({ err: 'missing_section' });
			const wrap = sec.querySelector('.rf-w74-table-wrapper');
			const tbl = sec.querySelector('table.rf-w74-table');
			const cap = tbl ? tbl.querySelector('caption') : null;
			const statusEl = sec.querySelector('.rf-w74-visually-hidden[role="status"]');
			const oneline = sec.querySelector('.rf-w74-oneline');
			const tailKeep = sec.querySelector('.rf-w74-tail-keep');
			if (!wrap || !tbl || !cap || !statusEl || !oneline || !tailKeep) {
				return JSON.stringify({ err: 'missing_w74_nodes' });
			}
			const ths = [...tbl.tHead.rows[0].cells];
			const sortBtns = [...tbl.tHead.querySelectorAll('button.rf-w74-sort-btn')];
			const plainTh = ths[ths.length - 1];
			const wrapStyle = getComputedStyle(wrap);
			const oneStyle = getComputedStyle(oneline);
			const statusStyle = getComputedStyle(statusEl);
			const theadStyle = getComputedStyle(tbl.tHead);
			const row0Style = getComputedStyle(tbl.tBodies[0].rows[0]);

			return JSON.stringify({
				hasVerdict: sec.innerText.includes('`+wantVerdict+`'),
				wrapKeyboardRegion: wrap.getAttribute('tabindex') === '0' && wrap.getAttribute('role') === 'region' && wrap.getAttribute('aria-labelledby') === cap.id,
				wrapContainerType: wrapStyle.containerType.includes('inline-size'),
				noTableAriaLive: !tbl.hasAttribute('aria-live'),
				sortBtnsCountOk: sortBtns.length === 4 && !plainTh.querySelector('button'),
				noInitialAriaSort: ths.every((h) => !h.hasAttribute('aria-sort')) && sortBtns.every((b) => !b.hasAttribute('aria-sort')),
				thWithBtnZeroPad: parseFloat(getComputedStyle(ths[0]).paddingInlineStart) === 0,
				btnMin24: sortBtns.every((b) => parseFloat(getComputedStyle(b).minInlineSize) >= 24 && parseFloat(getComputedStyle(b).minBlockSize) >= 24),
				onelineHiddenNotClip: oneStyle.overflowX === 'hidden' && oneStyle.whiteSpace === 'nowrap',
				digestFull64InDOM: (tailKeep.textContent || '').trim().length === 64,
				statusNotDisplayNone: statusStyle.display !== 'none',
				theadDisplay: theadStyle.display,
				rowDisplay: row0Style.display,
			});
		})()`)

		for _, want := range []string{
			`"hasVerdict":true`,
			`"wrapKeyboardRegion":true`,
			`"wrapContainerType":true`,
			`"noTableAriaLive":true`,
			`"sortBtnsCountOk":true`,
			`"noInitialAriaSort":true`,
			`"thWithBtnZeroPad":true`,
			`"btnMin24":true`,
			`"onelineHiddenNotClip":true`,
			`"digestFull64InDOM":true`,
			`"statusNotDisplayNone":true`,
		} {
			if !strings.Contains(baseCheck, want) {
				t.Fatalf("section %s failed Wave 74 baseline check (%s): %s", secID, want, baseCheck)
			}
		}

		if isDesktop {
			// Verify sortable-table ascending + descending reorder preserving existing <tr> node identity!
			sortRes := cdp.evalString(t, `(() => {
				const sec = document.getElementById('`+secID+`');
				const tbl = sec.querySelector('table.rf-w74-table');
				const statusEl = sec.querySelector('.rf-w74-visually-hidden[role="status"]');
				const tbody = tbl.tBodies[0];
				const origRows = [...tbody.rows];
				origRows.forEach((r, i) => { r.__w74Identity = 'row_' + i; });

				// Click column 3 (numeric metric/utilization at index 3)
				const numTh = tbl.tHead.rows[0].cells[3];
				const numBtn = numTh.querySelector('button');
				numBtn.click();
				const ascSortAttr = numTh.getAttribute('aria-sort');
				const onlyOneSortedAsc = [...tbl.tHead.rows[0].cells].filter((h) => h.hasAttribute('aria-sort')).length === 1;
				const ascVals = [...tbody.rows].map((r) => Number(r.cells[3].dataset.value));
				const ascOrdered = ascVals.every((v, i) => i === 0 || ascVals[i - 1] <= v);
				const ascPreservedIdentity = [...tbody.rows].every((r) => Boolean(r.__w74Identity));
				const statusAsc = statusEl.textContent;

				// Second click -> descending
				numBtn.click();
				const descSortAttr = numTh.getAttribute('aria-sort');
				const descVals = [...tbody.rows].map((r) => Number(r.cells[3].dataset.value));
				const descOrdered = descVals.every((v, i) => i === 0 || descVals[i - 1] >= v);
				const descPreservedIdentity = [...tbody.rows].every((r) => Boolean(r.__w74Identity));
				const statusDesc = statusEl.textContent;

				return JSON.stringify({
					ascSortAttr,
					onlyOneSortedAsc,
					ascOrdered,
					ascPreservedIdentity,
					hasSortedAscAnnouncement: statusAsc.includes('ascending') && statusAsc.includes('3 rows'),
					descSortAttr,
					descOrdered,
					descPreservedIdentity,
					hasSortedDescAnnouncement: statusDesc.includes('descending') && statusDesc.includes('3 rows'),
				});
			})()`)
			for _, want := range []string{
				`"ascSortAttr":"ascending"`,
				`"onlyOneSortedAsc":true`,
				`"ascOrdered":true`,
				`"ascPreservedIdentity":true`,
				`"hasSortedAscAnnouncement":true`,
				`"descSortAttr":"descending"`,
				`"descOrdered":true`,
				`"descPreservedIdentity":true`,
				`"hasSortedDescAnnouncement":true`,
			} {
				if !strings.Contains(sortRes, want) {
					t.Fatalf("section %s failed sortable-table check (%s): %s", secID, want, sortRes)
				}
			}
		} else {
			// Mobile 390x844: container query (< 520px) hides thead and stacks rows as block cards!
			if !strings.Contains(baseCheck, `"theadDisplay":"none"`) || !strings.Contains(baseCheck, `"rowDisplay":"block"`) {
				t.Fatalf("section %s expected mobile container-query stacked layout (thead=none, tr=block): %s", secID, baseCheck)
			}
			// Scroll directly to the stacked ledger card so mobile screenshots capture the stacked cards cleanly
			cdp.evalString(t, `(() => {
				const wrap = document.querySelector('#`+secID+` .rf-w74-table-wrapper');
				if (!wrap) return '';
				const nav = document.querySelector('.rf-navbar, header');
				const navH = (nav ? nav.getBoundingClientRect().height : 72) + 64;
				const top = wrap.getBoundingClientRect().top + window.scrollY - navH;
				window.scrollTo({ top: Math.max(0, top), behavior: 'instant' });
				return '';
			})()`)
			time.Sleep(80 * time.Millisecond)
		}
	}

	cdp.setViewport(t, 1440, 900, false)
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'wave74-520@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.getElementById('rf-signin-form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("reversecolussi-section")
	verifyWave74Section("reversecolussi-section", "CRITICAL_REVERSECOLUSSI_BREACH", true)
	saveShot("after-wave74-servers-reversecolussi-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /servers reversecolussi")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("matula-connectivity-section")
	verifyWave74Section("matula-connectivity-section", "CRITICAL_MATULA_PARTITION_RISK", true)
	saveShot("after-wave74-networking-matula-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /networking matula")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("shiloachvishkin-ring-section")
	verifyWave74Section("shiloachvishkin-ring-section", "CRITICAL_SHILOACHVISHKIN_PHASE_STORM", true)
	saveShot("after-wave74-observability-shiloachvishkin-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /observability shiloachvishkin")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("bulirschstoer-tariff-section")
	verifyWave74Section("bulirschstoer-tariff-section", "CRITICAL_BULIRSCHSTOER_BUDGET_EXCEEDED", true)
	saveShot("after-wave74-billing-bulirschstoer-1440x900.png")
	assertNoOverflowAndNoBackticks("desktop /billing bulirschstoer")

	cdp.setViewport(t, 390, 844, true)

	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org.OrgID)
	scrollSection("reversecolussi-section")
	verifyWave74Section("reversecolussi-section", "WARN_REVERSECOLUSSI_DRIFT", false)
	saveShot("after-wave74-servers-reversecolussi-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /servers reversecolussi")

	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	scrollSection("matula-connectivity-section")
	verifyWave74Section("matula-connectivity-section", "WARN_MATULA_CONNECTIVITY_MARGIN", false)
	saveShot("after-wave74-networking-matula-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /networking matula")

	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	scrollSection("shiloachvishkin-ring-section")
	verifyWave74Section("shiloachvishkin-ring-section", "WARN_SHILOACHVISHKIN_CYCLIC_DRIFT", false)
	saveShot("after-wave74-observability-shiloachvishkin-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /observability shiloachvishkin")

	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	scrollSection("bulirschstoer-tariff-section")
	verifyWave74Section("bulirschstoer-tariff-section", "WARN_BULIRSCHSTOER_BUDGET_MARGIN", false)
	saveShot("after-wave74-billing-bulirschstoer-390x844.png")
	assertNoOverflowAndNoBackticks("mobile /billing bulirschstoer")
}
