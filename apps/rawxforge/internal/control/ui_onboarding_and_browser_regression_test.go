package control_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/control"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/profiles"
)

func TestAcceptanceRealChromeOnboardingShellSDSPAAndReleaseUX(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)
	cdp, closeChrome := startRealChromeCDP(t)
	defer closeChrome()

	baseURL := "http://" + svc.Addr()
	shotDir := strings.TrimSpace(os.Getenv("RAWXFORGE_SCREENSHOT_DIR"))
	saveScreenshotIfConfigured := func(name string) {
		if shotDir == "" {
			return
		}
		res := cdp.call(t, "Page.captureScreenshot", map[string]any{"format": "png"})
		var parsed struct {
			Data string `json:"data"`
		}
		if json.Unmarshal(res, &parsed) == nil && parsed.Data != "" {
			if raw, err := base64.StdEncoding.DecodeString(parsed.Data); err == nil {
				_ = os.WriteFile(filepath.Join(shotDir, name), raw, 0o644)
			}
		}
	}

	// Helper to wait until an operation reaches a terminal state via service API
	waitOp := func(orgID, opID string) domain.Operation {
		t.Helper()
		wctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		op, err := svc.WaitForOperation(wctx, orgID, opID)
		if err != nil {
			t.Fatalf("WaitForOperation(%s): %v", opID, err)
		}
		return op
	}

	// -------------------------------------------------------------------------
	// 1. BOOTSTRAP FRESH ORGANIZATION ("First Principle Lab") & VERIFY SHELL GEOMETRY
	// -------------------------------------------------------------------------
	admin, org1, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"ops@firstprinciplelab.test",
		"Ericson Operator",
		"FirstPrinciple#2026!",
		"First Principle Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	// Sign in via real Chrome browser
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'ops@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.querySelector('form[action="/login"]').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// Verify desktop geometry at BOTH 1440x900 and shorter 1280x720 (sidebar expanded AND collapsed)
	assertDesktopShellGeometry := func(vpLabel string) {
		t.Helper()
		rawGeom := cdp.evalString(t, `JSON.stringify((() => {
			window.scrollTo(0, 0);
			const nav = document.querySelector('header.layout-navbar').getBoundingClientRect();
			const h1 = document.getElementById('page-heading').getBoundingClientRect();
			const primaryBtn = document.querySelector('[data-rf-primary-action]').getBoundingClientRect();
			const deployBtn = document.querySelector('[data-rf-discover-deploy]').getBoundingClientRect();
			const setupCard = document.querySelector('.rf-setup-card').getBoundingClientRect();
			const kpiCard = document.querySelector('[data-rf-profiles-kpi]').getBoundingClientRect();
			const activeLink = document.querySelector('#layout-menu .menu-item.active > .menu-link');
			const cs = getComputedStyle(activeLink);
			return {
				vw: window.innerWidth,
				vh: window.innerHeight,
				scrollW: document.documentElement.scrollWidth,
				navBottom: nav.bottom,
				navRight: nav.right,
				h1Top: h1.top,
				h1Bottom: h1.bottom,
				primaryTop: primaryBtn.top,
				primaryBottom: primaryBtn.bottom,
				primaryRight: primaryBtn.right,
				deployTop: deployBtn.top,
				deployRight: deployBtn.right,
				gapHeaderToSetup: setupCard.top - Math.max(h1.bottom, primaryBtn.bottom),
				gapSetupToKPI: kpiCard.top - setupCard.bottom,
				activeColor: cs.color,
				activeBg: cs.backgroundColor,
				primaryActionAttr: document.querySelector('[data-rf-primary-action]').getAttribute('data-rf-primary-action')
			};
		})())`)
		var g struct {
			VW               float64 `json:"vw"`
			VH               float64 `json:"vh"`
			ScrollW          float64 `json:"scrollW"`
			NavBottom        float64 `json:"navBottom"`
			NavRight         float64 `json:"navRight"`
			H1Top            float64 `json:"h1Top"`
			H1Bottom         float64 `json:"h1Bottom"`
			PrimaryTop       float64 `json:"primaryTop"`
			PrimaryBottom    float64 `json:"primaryBottom"`
			PrimaryRight     float64 `json:"primaryRight"`
			DeployTop        float64 `json:"deployTop"`
			DeployRight      float64 `json:"deployRight"`
			GapHeaderToSetup float64 `json:"gapHeaderToSetup"`
			GapSetupToKPI    float64 `json:"gapSetupToKPI"`
			ActiveColor      string  `json:"activeColor"`
			ActiveBg         string  `json:"activeBg"`
			PrimaryAction    string  `json:"primaryActionAttr"`
		}
		if err := json.Unmarshal([]byte(rawGeom), &g); err != nil {
			t.Fatalf("[%s] parse geometry: %v (%s)", vpLabel, err, rawGeom)
		}
		if g.ScrollW > g.VW+1 {
			t.Fatalf("[%s] horizontal overflow detected: scrollWidth=%.1f > innerWidth=%.1f", vpLabel, g.ScrollW, g.VW)
		}
		if g.NavRight > g.VW+1 {
			t.Fatalf("[%s] top navbar overflows right edge: navRight=%.1f > innerWidth=%.1f", vpLabel, g.NavRight, g.VW)
		}
		if g.H1Top < g.NavBottom-1 || g.H1Bottom > g.VH {
			t.Fatalf("[%s] page heading obscured or clipped at scroll-top: navBottom=%.1f h1Top=%.1f h1Bottom=%.1f vh=%.1f", vpLabel, g.NavBottom, g.H1Top, g.H1Bottom, g.VH)
		}
		if g.PrimaryTop < g.NavBottom-1 || g.PrimaryBottom > g.VH || g.PrimaryRight > g.VW {
			t.Fatalf("[%s] primary action clipped at scroll-top: navBottom=%.1f primaryTop=%.1f primaryRight=%.1f", vpLabel, g.NavBottom, g.PrimaryTop, g.PrimaryRight)
		}
		if g.DeployTop < g.NavBottom-1 || g.DeployRight > g.VW {
			t.Fatalf("[%s] discoverable New Deployment button clipped: navBottom=%.1f deployTop=%.1f deployRight=%.1f", vpLabel, g.NavBottom, g.DeployTop, g.DeployRight)
		}
		if g.GapHeaderToSetup > 80 || g.GapSetupToKPI > 60 {
			t.Fatalf("[%s] excessive vertical layout gap detected: header->setup=%.1f setup->kpi=%.1f", vpLabel, g.GapHeaderToSetup, g.GapSetupToKPI)
		}
		if g.PrimaryAction != "enroll-server" {
			t.Fatalf("[%s] expected Enroll Server to be primary action on fresh org, got %q", vpLabel, g.PrimaryAction)
		}
		if g.ActiveColor != "rgb(255, 255, 255)" || g.ActiveColor == g.ActiveBg {
			t.Fatalf("[%s] expected high-contrast white text on dark indigo active sidebar link, got color=%s bg=%s", vpLabel, g.ActiveColor, g.ActiveBg)
		}
	}

	assertDesktopShellGeometry("1440x900-expanded")
	saveScreenshotIfConfigured("after-dashboard-onboarding-1440x900.png")

	// Verify skip-link target (#page-heading), <main> has no tabindex="-1", aria-current="step", and role="list"
	a11yCheck := cdp.evalString(t, `[
		document.querySelector('a.skip-link')?.getAttribute('href'),
		document.getElementById('main-content')?.hasAttribute('tabindex'),
		document.querySelector('.rf-step-grid')?.getAttribute('role'),
		document.querySelector('[data-rf-setup-step="server"]')?.getAttribute('aria-current')
	].join('|')`)
	if a11yCheck != "#page-heading|false|list|step" {
		t.Fatalf("expected #page-heading skip link, no main tabindex, role=list, and aria-current=step, got %s", a11yCheck)
	}

	// Verify prefers-reduced-motion: reduce disables spatial sidebar transition
	cdp.call(t, "Emulation.setEmulatedMedia", map[string]any{
		"features": []map[string]any{{"name": "prefers-reduced-motion", "value": "reduce"}},
	})
	if transDur := cdp.evalString(t, `getComputedStyle(document.getElementById('layout-menu')).transitionDuration`); transDur != "0s" {
		t.Fatalf("expected transitionDuration=0s under prefers-reduced-motion: reduce, got %q", transDur)
	}
	cdp.call(t, "Emulation.setEmulatedMedia", map[string]any{"features": []map[string]any{}})

	// Collapse desktop sidebar -> verify geometry & reachability at 1440x900 and 1280x720
	cdp.evalString(t, `document.querySelector('[data-rf-collapse-sidebar]').click(); ''`)
	if collapsed := cdp.evalString(t, `document.body.classList.contains('rf-sidebar-collapsed') + ':' + document.querySelector('[data-rf-collapse-sidebar]').getAttribute('aria-expanded')`); collapsed != "true:false" {
		t.Fatalf("expected desktop sidebar collapse toggle to set rf-sidebar-collapsed and aria-expanded=false, got %s", collapsed)
	}
	assertDesktopShellGeometry("1440x900-collapsed")

	cdp.setViewport(t, 1280, 720, false)
	assertDesktopShellGeometry("1280x720-collapsed")

	// Expand sidebar again at 1280x720 -> verify still unclipped!
	cdp.evalString(t, `document.querySelector('[data-rf-collapse-sidebar]').click(); ''`)
	assertDesktopShellGeometry("1280x720-expanded")
	saveScreenshotIfConfigured("after-dashboard-onboarding-1280x720.png")

	// Verify narrow mobile viewport (375x812) & 200% browser zoom have ZERO horizontal overflow & accessible drawer
	cdp.setViewport(t, 375, 812, true)
	if noOverflow := cdp.evalString(t, `String(document.documentElement.scrollWidth <= window.innerWidth + 1)`); noOverflow != "true" {
		t.Fatalf("horizontal overflow at 375x812 mobile dashboard")
	}
	// Open mobile drawer -> verify .rf-layout-page becomes inert -> press Escape -> verify closed & focus returned
	cdp.evalString(t, `document.querySelector('[data-rf-toggle-menu]').click(); ''`)
	if drawerOpen := cdp.evalString(t, `document.body.classList.contains('rf-menu-expanded') + ':' + document.querySelector('.rf-layout-page').hasAttribute('inert')`); drawerOpen != "true:true" {
		t.Fatalf("expected open mobile drawer to mark background .rf-layout-page inert, got %s", drawerOpen)
	}
	cdp.evalString(t, `document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })); ''`)
	if drawerClosed := cdp.evalString(t, `document.body.classList.contains('rf-menu-expanded') + ':' + document.querySelector('.rf-layout-page').hasAttribute('inert')`); drawerClosed != "false:false" {
		t.Fatalf("expected Escape to dismiss mobile drawer and clear inert, got %s", drawerClosed)
	}

	// Emulate 200% zoom (640x360 effective CSS viewport) -> verify zero horizontal overflow
	cdp.setViewport(t, 640, 360, false)
	if zoomOK := cdp.evalString(t, `String(document.documentElement.scrollWidth <= window.innerWidth + 1)`); zoomOK != "true" {
		t.Fatalf("horizontal overflow at 200%% zoom (640x360 viewport)")
	}
	cdp.setViewport(t, 1440, 900, false)

	// -------------------------------------------------------------------------
	// 2. PREREQUISITE ROUTING, PENDING SERVER VERIFICATION & SAFE FORM DRAFT RETENTION
	// -------------------------------------------------------------------------
	// Clicking discoverable "New Deployment" before server enrollment shows clear Step 1 prerequisite & direct link
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org1.OrgID)
	prereqInfo := cdp.evalString(t, `(() => {
		const box = document.querySelector('[data-rf-deploy-prereq]');
		if (!box) return 'missing';
		const link = box.querySelector('a.btn')?.getAttribute('href') || '';
		return box.innerText.includes('Step 1 of 4') + '|' + link.includes('/servers?');
	})()`)
	if prereqInfo != "true|true" {
		t.Fatalf("expected /deployments prerequisite callout to explain Step 1 and link to /servers, got %s", prereqInfo)
	}

	// Step 1A: Register server WITHOUT RPC address -> must show "Pending verification" (never Ready!)
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org1.OrgID)
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('srv-name').value = 'fpl-hostinger-vps';
		document.getElementById('srv-rpc').value = '';
		document.querySelector('form[action^="/servers/enroll"]').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	cdp.navigateAndWait(t, baseURL+"/?org_id="+org1.OrgID)
	step1Pending := cdp.evalString(t, `document.querySelector('[data-rf-setup-step="server"]')?.innerText || ''`)
	if !strings.Contains(step1Pending, "Pending verification") || strings.Contains(step1Pending, "verified online") {
		t.Fatalf("expected pending_enrollment server to show 'Pending verification' in Step 1, got: %s", step1Pending)
	}

	// Step 1B: Verify server readiness via /servers/:id/verify modal form -> Step 1 becomes "Ready"!
	cdp.navigateAndWait(t, baseURL+"/servers?org_id="+org1.OrgID)
	cdp.drainLoadEvents()
	verifyJS := fmt.Sprintf(`(() => {
		const dlg = document.querySelector('dialog[id^="verify-dlg-"]');
		dlg.showModal();
		dlg.querySelector('input[name="rpc_addr"]').value = %q;
		dlg.querySelector('input[name="raw_token"]').value = %q;
		dlg.querySelector('textarea[name="cert_pem"]').value = %q;
		dlg.querySelector('form').requestSubmit();
		return '';
	})()`, ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	cdp.evalString(t, verifyJS)
	cdp.waitForLoad(t)

	// Test recoverable error input retention AND secret scrubbing on Git source form
	secretPAT := "ghp_NeverEchoSecretCredential998877"
	cdp.drainLoadEvents()
	cdp.evalString(t, fmt.Sprintf(`(() => {
		document.getElementById('repo-full').value = 'firstprinciplelab/nexosjs-docs';
		document.getElementById('repo-url').value = 'http://user:%s@169.254.169.254/latest/meta-data';
		document.getElementById('repo-branch').value = 'staging-main';
		document.getElementById('repo-pat').value = %q;
		document.querySelector('form[action^="/repositories"]').requestSubmit();
		return '';
	})()`, secretPAT, secretPAT))
	cdp.waitForLoad(t)

	draftAndScrub := cdp.evalString(t, fmt.Sprintf(`[
		document.getElementById('repo-full').value,
		document.getElementById('repo-branch').value,
		document.getElementById('repo-pat').value,
		document.documentElement.outerHTML.includes(%q),
		window.location.href.includes(%q)
	].join('|')`, secretPAT, secretPAT))
	if draftAndScrub != "firstprinciplelab/nexosjs-docs|staging-main||false|false" {
		t.Fatalf("expected non-secret draft retention and 100%% secret scrubbing, got: %s", draftAndScrub)
	}

	// -------------------------------------------------------------------------
	// 3. MATERIALIZE REAL LOCAL GIT FIXTURES FOR NEXOSJS & RAWNODE DOCS SITES
	// -------------------------------------------------------------------------
	nexosRepoDir := filepath.Join(baseDir, "git-fixtures", "nexosjs-docs")
	nexosV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkNexosJS, "enterprise", nexosRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(nexosjs): %v", err)
	}
	rawnodeRepoDir := filepath.Join(baseDir, "git-fixtures", "rawnode-docs")
	rawnodeV1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", rawnodeRepoDir, svc.HostEnvironment())
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo(rawnode): %v", err)
	}

	// Connect NexosJs & RawNode Git fixtures via UI form
	for _, item := range []struct {
		full string
		dir  string
	}{
		{"firstprinciplelab/nexosjs-docs", nexosRepoDir},
		{"firstprinciplelab/rawnode-docs", rawnodeRepoDir},
	} {
		cdp.drainLoadEvents()
		cdp.evalString(t, fmt.Sprintf(`(() => {
			document.getElementById('repo-full').value = %q;
			document.getElementById('repo-url').value = %q;
			document.getElementById('repo-branch').value = 'main';
			document.querySelector('form[action^="/repositories"]').requestSubmit();
			return '';
		})()`, item.full, item.dir))
		cdp.waitForLoad(t)
	}

	// Reload Dashboard -> verify partial setup progress (Steps 1 & 2 Complete, Step 3 Next step)
	cdp.navigateAndWait(t, baseURL+"/?org_id="+org1.OrgID)
	partialState := cdp.evalString(t, `[
		document.querySelector('[data-rf-setup-step="server"] .rf-badge')?.textContent.trim(),
		document.querySelector('[data-rf-setup-step="git"] .rf-badge')?.textContent.trim(),
		document.querySelector('[data-rf-setup-step="project"] .rf-badge')?.textContent.trim(),
		document.querySelector('[data-rf-setup-step="deploy"] .rf-badge')?.textContent.trim()
	].join('|')`)
	if partialState != "Ready|Connected|Next step|Pending" {
		t.Fatalf("expected partial setup state Ready|Connected|Next step|Pending after Steps 1-2, got %s", partialState)
	}

	// -------------------------------------------------------------------------
	// 4. CROSS-ORGANIZATION ISOLATION, LONG ORG NAME WRAPPING & VIEWER RBAC
	// -------------------------------------------------------------------------
	longOrgName := "Isolated Tenant Two With A Very Long Multi-Region Infrastructure Operations Organization Heading"
	org2, err := svc.CreateOrganization(ctx, admin, longOrgName, "ops2@firstprinciplelab.test", "starter")
	if err != nil {
		t.Fatalf("CreateOrganization(org2): %v", err)
	}

	// Switch to Org 2 -> must have 0/4 setup steps ready (Org 1's server & Git sources never leak!) and zero horizontal overflow!
	cdp.navigateAndWait(t, baseURL+"/?org_id="+org2.OrgID)
	org2Check := cdp.evalString(t, `[
		document.querySelector('[data-rf-primary-action]')?.getAttribute('data-rf-primary-action'),
		document.querySelector('.rf-setup-card')?.innerText.includes('0 / 4 ready'),
		document.documentElement.scrollWidth <= window.innerWidth + 1
	].join('|')`)
	if org2Check != "enroll-server|true|true" {
		t.Fatalf("expected Org 2 to be completely isolated (0/4 ready, enroll-server primary, zero overflow with long name), got %s", org2Check)
	}

	// Switch back to Org 1 -> saved progress (2 / 4 ready) resumes cleanly!
	cdp.navigateAndWait(t, baseURL+"/?org_id="+org1.OrgID)
	if resumed := cdp.evalString(t, `document.querySelector('.rf-setup-card')?.innerText.includes('2 / 4 ready')`); resumed != "true" {
		t.Fatalf("expected Org 1 saved setup progress (2 / 4 ready) to resume after org switch")
	}

	// Create Project + Services (NexosJs Docs & RawNode Docs) + Staging Environments in Org 1
	cdp.navigateAndWait(t, baseURL+"/projects?org_id="+org1.OrgID)
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('proj-name').value = 'Official Documentation Sites';
		document.getElementById('proj-desc').value = 'NexosJs and RawNode staging docs';
		document.querySelector('form[method="post"][action^="/projects"]').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// Add NexosJs service bound to firstprinciplelab/nexosjs-docs
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('svc-name').value = 'nexosjs-docs';
		document.getElementById('svc-fw').value = 'nexosjs';
		const repoSel = document.getElementById('svc-repo');
		for (const opt of repoSel.options) {
			if (opt.text.includes('nexosjs-docs')) { repoSel.value = opt.value; break; }
		}
		document.querySelector('form[method="post"][action^="/services"]').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// Create Staging environment for nexosjs-docs
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('env-name').value = 'Staging';
		document.getElementById('env-kind').value = 'staging';
		document.getElementById('env-dom').value = 'nexos-docs.staging.fpl.local';
		document.querySelector('form[method="post"][action^="/environments"]').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// Add RawNode service (selecting composition_mode=mvc via #svc-mode!) + Staging environment too
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('svc-name').value = 'rawnode-docs';
		const fwSel = document.getElementById('svc-fw');
		fwSel.value = 'rawnode';
		fwSel.dispatchEvent(new Event('change', { bubbles: true }));
		const modeSel = document.getElementById('svc-mode');
		if (Array.from(modeSel.options).some(o => o.value === 'mvc')) {
			modeSel.value = 'mvc';
		}
		const repoSel = document.getElementById('svc-repo');
		for (const opt of repoSel.options) {
			if (opt.text.includes('rawnode-docs')) { repoSel.value = opt.value; break; }
		}
		document.querySelector('form[method="post"][action^="/services"]').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		const svcSel = document.getElementById('env-svc');
		for (const opt of svcSel.options) {
			if (opt.text.includes('rawnode-docs')) { svcSel.value = opt.value; break; }
		}
		document.getElementById('env-name').value = 'RawNode Staging';
		document.getElementById('env-kind').value = 'staging';
		document.getElementById('env-dom').value = 'rawnode-docs.staging.fpl.local';
		document.querySelector('form[method="post"][action^="/environments"]').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// Connect an unassigned third repository in Org 1 to prove unrelated projects STILL do not auto-claim unassigned repos!
	if _, err := svc.ConnectRepository(ctx, admin, org1.OrgID, "local_git", "extra-unassigned", "firstprinciplelab/extra-unassigned", nexosRepoDir, "main", "", "", false); err != nil {
		t.Fatalf("ConnectRepository(extra-unassigned): %v", err)
	}

	// Verify Unrelated Project Isolation within Org 1:
	// Creating an empty second project in Org 1 must NOT have its Server, Git, Project, or Deploy steps completed by Official Documentation Sites or unassigned repos!
	unrelatedProj, err := svc.CreateProject(ctx, admin, org1.OrgID, "Unrelated Internal Tool", "Empty second project")
	if err != nil {
		t.Fatalf("CreateProject(unrelated): %v", err)
	}
	cdp.navigateAndWait(t, baseURL+"/?org_id="+org1.OrgID+"&setup=open&setup_project_id="+unrelatedProj.ProjectID)
	unrelatedSteps := cdp.evalString(t, `[
		document.querySelector('[data-rf-setup-step="server"] .rf-badge')?.textContent.trim(),
		document.querySelector('[data-rf-setup-step="git"] .rf-badge')?.textContent.trim(),
		document.querySelector('[data-rf-setup-step="project"] .rf-badge')?.textContent.trim(),
		document.querySelector('[data-rf-setup-step="deploy"] .rf-badge')?.textContent.trim()
	].join('|')`)
	if strings.Contains(unrelatedSteps, "Ready|") || strings.Contains(unrelatedSteps, "|Connected|") || strings.Contains(unrelatedSteps, "Healthy release live") {
		t.Fatalf("unrelated project must NOT inherit another project's server, Git repo, or release completion, got %s", unrelatedSteps)
	}

	// Switch setup scope back to Project 1 ("Official Documentation Sites")
	allProjsResp := cdp.evalString(t, `(() => {
		const sel = document.getElementById('setup-proj-select');
		for (const opt of sel.options) {
			if (opt.text.includes('Official Documentation Sites')) return opt.value;
		}
		return '';
	})()`)
	cdp.navigateAndWait(t, baseURL+"/?org_id="+org1.OrgID+"&setup_project_id="+allProjsResp)

	// -------------------------------------------------------------------------
	// 5. STAGING DEPLOYMENT (QUEUED/RUNNING -> HEALTHY V1 -> V2 UPDATE -> FAILED V3 -> V1 ROLLBACK)
	// -------------------------------------------------------------------------
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org1.OrgID)

	// Deploy NexosJs Staging v1 via UI form & confirm accepted operation starts as queued/running before cutover!
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		const sel = document.getElementById('dep-env');
		for (const opt of sel.options) {
			if (opt.text.includes('nexosjs-docs')) { sel.value = opt.value; break; }
		}
		document.querySelector('form[action^="/deployments/trigger"]').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	initialOpState := cdp.evalString(t, `document.getElementById('rf-live-op-state')?.textContent.trim()`)
	if initialOpState != "queued" && initialOpState != "running" && initialOpState != "succeeded" {
		t.Fatalf("unexpected initial operation state on /operations/:id: %q", initialOpState)
	}
	if initialOpState != "succeeded" {
		// While queued/running, UI must NOT falsely claim a healthy serving release yet!
		prematureServing := cdp.evalString(t, `document.querySelector('.rf-op-env-banner')?.innerText.includes('Currently serving commit')`)
		if prematureServing == "true" {
			t.Fatalf("UI falsely showed a healthy serving commit before first deployment succeeded!")
		}
	}
	nexosOp1ID := strings.TrimPrefix(cdp.evalString(t, "window.location.pathname"), "/operations/")
	if opRes := waitOp(org1.OrgID, nexosOp1ID); opRes.State != domain.OpSucceeded {
		t.Fatalf("expected NexosJs v1 staging deploy to succeed, got %s (%s)", opRes.State, opRes.ErrorMessage)
	}

	// Also deploy RawNode Staging v1 via UI form so BOTH initial launch targets are live in staging!
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org1.OrgID)
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		const sel = document.getElementById('dep-env');
		for (const opt of sel.options) {
			if (opt.text.includes('rawnode-docs')) { sel.value = opt.value; break; }
		}
		document.querySelector('form[action^="/deployments/trigger"]').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)
	rawnodeOp1ID := strings.TrimPrefix(cdp.evalString(t, "window.location.pathname"), "/operations/")
	if opRes := waitOp(org1.OrgID, rawnodeOp1ID); opRes.State != domain.OpSucceeded {
		t.Fatalf("expected RawNode v1 staging deploy to succeed, got %s (%s)", opRes.State, opRes.ErrorMessage)
	}

	// Verify live HTTP traffic on HostAgent serves BOTH NexosJs and RawNode staging sites!
	httpCli := &http.Client{Timeout: 5 * time.Second}
	for _, hostHdr := range []string{"nexos-docs.staging.fpl.local", "rawnode-docs.staging.fpl.local"} {
		req, _ := http.NewRequest(http.MethodGet, "http://"+ha.HTTPAddr+"/", nil)
		req.Host = hostHdr
		resp, gerr := httpCli.Do(req)
		if gerr != nil {
			t.Fatalf("GET live workload %s: %v", hostHdr, gerr)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "v1.0.0") {
			t.Fatalf("expected %s to serve v1.0.0 200 OK, got %d (%s)", hostHdr, resp.StatusCode, string(body))
		}
	}

	// Verify Dashboard transitions to Day-to-Day Operations prominently (setup collapsed into <details class="rf-setup-drawer">)
	cdp.navigateAndWait(t, baseURL+"/?org_id="+org1.OrgID)
	dayToDay := cdp.evalString(t, `[
		Boolean(document.querySelector('.rf-setup-card')),
		Boolean(document.querySelector('details.rf-setup-drawer')),
		document.body.innerText.includes(`+"`"+nexosV1SHA[:8]+"`"+`),
		document.body.innerText.includes(`+"`"+rawnodeV1SHA[:8]+"`"+`)
	].join('|')`)
	if dayToDay != "false|true|true|true" {
		t.Fatalf("expected day-to-day dashboard with collapsible setup drawer and both live commits (%s, %s), got %s", nexosV1SHA[:8], rawnodeV1SHA[:8], dayToDay)
	}
	saveScreenshotIfConfigured("after-dashboard-day-to-day-1440x900.png")

	// Commit & deploy healthy NexosJs v2.0.0 update
	nexosV2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkNexosJS, nexosRepoDir, "v2.0.0", false, 1, 1)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(v2): %v", err)
	}
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org1.OrgID)
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		const sel = document.getElementById('dep-env');
		for (const opt of sel.options) {
			if (opt.text.includes('nexosjs-docs')) { sel.value = opt.value; break; }
		}
		document.querySelector('form[action^="/deployments/trigger"]').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)
	nexosOp2ID := strings.TrimPrefix(cdp.evalString(t, "window.location.pathname"), "/operations/")
	if opRes := waitOp(org1.OrgID, nexosOp2ID); opRes.State != domain.OpSucceeded {
		t.Fatalf("expected NexosJs v2 update to succeed, got %s (%s)", opRes.State, opRes.ErrorMessage)
	}

	// Commit & deploy UNHEALTHY NexosJs v3.0.0 update -> must FAIL pre-cutover while keeping v2 serving!
	_, err = profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkNexosJS, nexosRepoDir, "v3.0.0-broken", true, 1, 1)
	if err != nil {
		t.Fatalf("CommitRepoReleaseVariant(v3-broken): %v", err)
	}
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org1.OrgID)
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		const sel = document.getElementById('dep-env');
		for (const opt of sel.options) {
			if (opt.text.includes('nexosjs-docs')) { sel.value = opt.value; break; }
		}
		document.querySelector('form[action^="/deployments/trigger"]').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)
	nexosOp3ID := strings.TrimPrefix(cdp.evalString(t, "window.location.pathname"), "/operations/")
	if opRes := waitOp(org1.OrgID, nexosOp3ID); opRes.State != domain.OpFailed {
		t.Fatalf("expected unhealthy NexosJs v3 update to fail pre-cutover, got %s", opRes.State)
	}

	// Inspect /deployments after failed v3 update:
	//  - Which commit is live? -> nexosV2SHA[:8] MUST remain serving!
	//  - Which step failed & what to do next? -> Candidate health verification (stage_and_verify) + guidance + Retry Deployment!
	//  - Rejected v3 release MUST NOT have a Rollback Here button; superseded v1 release MUST have Rollback Here!
	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org1.OrgID)
	failedUpdateCheck := cdp.evalString(t, fmt.Sprintf(`(() => {
		const txt = document.body.innerText;
		const rows = Array.from(document.querySelectorAll('#releases-table-heading ~ * tbody tr, .rf-table tbody tr'));
		const v3Row = rows.find((r) => r.innerText.includes('rel-v3-'));
		const v1Row = rows.find((r) => r.innerText.includes('rel-v1-') && r.innerText.includes('nexosjs'));
		return [
			txt.includes('Serving commit ' + %q),
			txt.includes('Candidate health verification (stage_and_verify)'),
			txt.includes('Retry Deployment'),
			Boolean(v3Row && !v3Row.querySelector('[data-rf-open-dialog]')),
			Boolean(v1Row && v1Row.querySelector('[data-rf-open-dialog]'))
		].join('|');
	})()`, nexosV2SHA[:8]))
	if failedUpdateCheck != "true|true|true|true|true" {
		t.Fatalf("failed-update operator UX check mismatch (expected v2 still serving, failed step + retry shown, v3 rollback blocked, v1 rollback eligible): got %s", failedUpdateCheck)
	}
	saveScreenshotIfConfigured("after-deployments-failed-update-1440x900.png")

	// Trigger eligible Rollback from v2 -> v1 via confirmation dialog; verify serving release changes ONLY after rollback succeeds!
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		const rows = Array.from(document.querySelectorAll('.rf-table tbody tr'));
		const v1Row = rows.find((r) => r.innerText.includes('rel-v1-') && r.innerText.includes('nexosjs'));
		const btn = v1Row.querySelector('[data-rf-open-dialog]');
		btn.click();
		const dlg = document.getElementById(btn.getAttribute('data-rf-open-dialog'));
		dlg.querySelector('form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)
	rbOpID := strings.TrimPrefix(cdp.evalString(t, "window.location.pathname"), "/operations/")
	if opRes := waitOp(org1.OrgID, rbOpID); opRes.State != domain.OpSucceeded {
		t.Fatalf("expected rollback to v1 to succeed, got %s (%s)", opRes.State, opRes.ErrorMessage)
	}

	cdp.navigateAndWait(t, baseURL+"/deployments?org_id="+org1.OrgID)
	if afterRb := cdp.evalString(t, fmt.Sprintf(`document.body.innerText.includes('Serving commit ' + %q)`, nexosV1SHA[:8])); afterRb != "true" {
		t.Fatalf("expected serving commit to switch back to v1 (%s) after rollback succeeded", nexosV1SHA[:8])
	}
	reqV1, _ := http.NewRequest(http.MethodGet, "http://"+ha.HTTPAddr+"/", nil)
	reqV1.Host = "nexos-docs.staging.fpl.local"
	if resp, err := httpCli.Do(reqV1); err == nil {
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if !strings.Contains(string(b), "v1.0.0") {
			t.Fatalf("expected live HostAgent workload to serve v1.0.0 after rollback, got: %s", string(b))
		}
	}

	// -------------------------------------------------------------------------
	// 6. EVIDENCE-BASED PROFILE COUNT, FIXTURE MUTATION & DETAIL RECORD LINKS
	// -------------------------------------------------------------------------
	// Verify /profiles/nexosjs detail page shows BOTH recorded qualification evidence AND separate workspace runs!
	cdp.navigateAndWait(t, baseURL+"/profiles/nexosjs?org_id="+org1.OrgID)
	detailCheck := cdp.evalString(t, `[
		document.querySelector('[data-rf-detail-evidence-badge]')?.textContent.trim(),
		document.body.innerText.includes('2026-11-17'),
		document.body.innerText.includes('3e2c3c50caf4'),
		['build', 'start', 'health', 'update', 'rollback'].every((st) => document.body.innerText.includes(st)),
		document.body.innerText.includes('Workspace & Fixture Deployment Runs'),
		document.body.innerText.includes('rel-v1-')
	].join('|')`)
	if detailCheck != "Qualified|true|true|true|true|true" {
		t.Fatalf("expected /profiles/nexosjs detail view to display Qualified badge, date/rev, all 5 stages, and separate workspace runs, got %s", detailCheck)
	}
	saveScreenshotIfConfigured("after-profile-detail-nexosjs-1440x900.png")

	cdp.navigateAndWait(t, baseURL+"/profiles?org_id="+org1.OrgID)
	saveScreenshotIfConfigured("after-profiles-evidence-1440x900.png")

	// Switch evaluated target to linux/amd64 and linux/arm64 -> both backed by recorded 5-stage Linux execution evidence ("Qualified")!
	cdp.navigateAndWait(t, baseURL+"/profiles/nexosjs?org_id="+org1.OrgID+"&target=linux/amd64")
	if linuxAmdBadge := cdp.evalString(t, `document.querySelector('[data-rf-detail-evidence-badge]')?.textContent.trim()`); linuxAmdBadge != "Qualified" {
		t.Fatalf("expected linux/amd64 target to show 'Qualified', got %q", linuxAmdBadge)
	}
	cdp.navigateAndWait(t, baseURL+"/profiles/nexosjs?org_id="+org1.OrgID+"&target=linux/arm64")
	if linuxArmBadge := cdp.evalString(t, `document.querySelector('[data-rf-detail-evidence-badge]')?.textContent.trim()`); linuxArmBadge != "Qualified" {
		t.Fatalf("expected linux/arm64 target to show 'Qualified', got %q", linuxArmBadge)
	}
	// Switch evaluated target to unexecuted darwin/arm64 -> must honestly show "Qualification pending"!
	cdp.navigateAndWait(t, baseURL+"/profiles/nexosjs?org_id="+org1.OrgID+"&target=darwin/arm64")
	if darwinArmBadge := cdp.evalString(t, `document.querySelector('[data-rf-detail-evidence-badge]')?.textContent.trim()`); darwinArmBadge != "Qualification pending" {
		t.Fatalf("expected unexecuted darwin/arm64 target to show 'Qualification pending', got %q", darwinArmBadge)
	}

	// Dynamically restrict enabled profiles (3 of 8) & swap qualification fixture -> verify Dashboard & /profiles follow it!
	customQualPath := filepath.Join(baseDir, "custom_qual.json")
	customQual := profiles.QualificationManifest{
		SchemaVersion:   "rawx.qualification/v1",
		ReportReference: "fixture/custom_qual.json",
		Records: []profiles.QualificationRecord{
			{
				RecordID:         "qual_custom_nexos",
				Framework:        domain.FrameworkNexosJS,
				ProfileName:      profiles.ProfileNexosJSV1,
				ProfileSchema:    "rawx.profile/v1",
				TargetOS:         "darwin",
				TargetArch:       "amd64",
				TestedTarget:     "darwin/amd64",
				EvidenceKind:     profiles.EvidenceRealQualification,
				Result:           "passed",
				FrameworkVersion: "nexosjs 0.1.0-r1.2",
				RuntimeVersion:   "Node.js v24.21.0",
				VerifiedAt:       "2026-11-17",
				GitRevision:      "fixture-rev-01",
				Checks: []profiles.QualificationCheck{
					{Stage: "build", Status: "passed", Summary: "ok"},
					{Stage: "start", Status: "passed", Summary: "ok"},
					{Stage: "health", Status: "passed", Summary: "ok"},
					{Stage: "update", Status: "passed", Summary: "ok"},
					{Stage: "rollback", Status: "passed", Summary: "ok"},
				},
			},
			{
				RecordID:      "qual_custom_rawgo_fixture",
				Framework:     domain.FrameworkRawGo,
				ProfileName:   profiles.ProfileRawGoV1,
				ProfileSchema: "rawx.profile/v1",
				TargetOS:      "darwin",
				TargetArch:    "amd64",
				TestedTarget:  "darwin/amd64",
				EvidenceKind:  profiles.EvidenceFixtureOnly,
				Result:        "passed",
			},
		},
	}
	rawCustomQual, _ := json.Marshal(customQual)
	_ = os.WriteFile(customQualPath, rawCustomQual, 0o600)

	svc.SetEnabledProfiles([]string{"nexosjs", "rawnode", "rawgo"}, true)
	svc.SetQualificationPath(customQualPath)

	cdp.navigateAndWait(t, baseURL+"/?org_id="+org1.OrgID)
	kpiCardText := cdp.evalString(t, `(() => {
		const el = document.querySelector('[data-rf-profiles-kpi]');
		return (el?.getAttribute('href') || '') + '|' + (el?.innerText.replace(/\s+/g, ' ').trim() || '');
	})()`)
	if !strings.Contains(kpiCardText, "/profiles?") || !strings.Contains(kpiCardText, "Deployment profiles available") || !strings.Contains(kpiCardText, "3 / 8") || !strings.Contains(kpiCardText, "1 qualified") {
		t.Fatalf("expected Dashboard KPI card to show 'Deployment profiles available 3 / 8' and '1 qualified' with /profiles link, got: %s", kpiCardText)
	}

	cdp.navigateAndWait(t, baseURL+"/profiles?org_id="+org1.OrgID)
	profileBadges := cdp.evalString(t, `[
		document.querySelector('[data-rf-profile-row="nexosjs"]')?.innerText.includes('Qualified'),
		document.querySelector('[data-rf-profile-row="rawnode"]')?.innerText.includes('Qualification pending'),
		document.querySelector('[data-rf-profile-row="rawgo"]')?.innerText.includes('Fixture-only'),
		document.querySelector('[data-rf-profile-row="rawpy"]')?.innerText.includes('Not enabled')
	].join('|')`)
	if profileBadges != "true|true|true|true" {
		t.Fatalf("expected dynamic profile & evidence badges (Qualified, Qualification pending, Fixture-only, Not enabled), got %s", profileBadges)
	}

	// Restore default 8/8 profiles & manifest
	svc.SetEnabledProfiles(nil, false)
	svc.SetQualificationPath(filepath.Join(svc.AppRoot, "config", "qualification_evidence.v1.json"))

	// Verify setup_framework preselection on /projects & accessible Invoker Command copy controls on /
	cdp.navigateAndWait(t, baseURL+"/projects?org_id="+org1.OrgID+"&setup_framework=rawnode#create-service")
	fwPreselect := cdp.evalString(t, `[
		document.getElementById('svc-fw')?.value,
		Array.from(document.getElementById('svc-mode')?.options || []).some(o => o.value === 'mvc')
	].join('|')`)
	if fwPreselect != "rawnode|true" {
		t.Fatalf("expected setup_framework=rawnode to pre-select rawnode and populate mvc composition mode, got %s", fwPreselect)
	}

	cdp.navigateAndWait(t, baseURL+"/?org_id="+org1.OrgID)
	copyCheck := cdp.evalString(t, `(() => {
		const btn = document.querySelector('button[command="--copy"]');
		if (!btn) return 'missing';
		const tip = btn.nextElementSibling;
		return [
			btn.getAttribute('type'),
			Boolean(btn.getAttribute('aria-label')),
			tip?.getAttribute('role'),
			Boolean(document.getElementById(btn.getAttribute('commandfor') || ''))
		].join('|');
	})()`)
	if copyCheck != "button|true|status|true" {
		t.Fatalf("expected accessible Invoker Command copy button with sibling role=status tip, got %s", copyCheck)
	}

	// -------------------------------------------------------------------------
	// 7. SDSPA PROGRESSIVE NAVIGATION, HISTORY, ANCHORS, IDEMPOTENCY, VIEWER ROLE & JS-DISABLED
	// -------------------------------------------------------------------------
	cdp.navigateAndWait(t, baseURL+"/?org_id="+org1.OrgID)

	// Wait briefly for SSE EventSource to open and verify #rf-sse-status-badge shows "Connected"
	sseReadyDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(sseReadyDeadline) {
		if st := cdp.evalString(t, `document.getElementById('rf-sse-status-badge')?.textContent.trim()`); st == "Connected" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if st := cdp.evalString(t, `document.getElementById('rf-sse-status-badge')?.textContent.trim()`); st != "Connected" {
		t.Fatalf("expected #rf-sse-status-badge to report Connected once EventSource opens, got %q", st)
	}

	// Click sidebar link to /servers via SDSPA (no full page reload; data-sdspa-navigations increments!)
	cdp.evalString(t, `document.querySelector('#layout-menu a[href^="/servers"]').click(); ''`)
	sdspaDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(sdspaDeadline) {
		if navCnt := cdp.evalString(t, `document.documentElement.getAttribute('data-sdspa-navigations')`); navCnt == "1" {
			break
		}
		time.Sleep(60 * time.Millisecond)
	}
	sdspaCheck1 := cdp.evalString(t, `[
		document.documentElement.getAttribute('data-sdspa-navigations'),
		window.location.pathname,
		document.querySelector('#layout-menu a[href^="/servers"]')?.getAttribute('aria-current'),
		document.activeElement?.id
	].join('|')`)
	if sdspaCheck1 != "1|/servers|page|page-heading" {
		t.Fatalf("expected SDSPA click to update URL, aria-current=page, and focus #page-heading without reload, got %s", sdspaCheck1)
	}

	// Click sidebar link to /profiles via SDSPA -> navigations == 2
	cdp.evalString(t, `document.querySelector('#layout-menu a[href^="/profiles"]').click(); ''`)
	for time.Now().Before(time.Now().Add(5 * time.Second)) {
		if cdp.evalString(t, `document.documentElement.getAttribute('data-sdspa-navigations')`) == "2" {
			break
		}
		time.Sleep(60 * time.Millisecond)
	}

	// Browser history.back() -> returns to /servers cleanly (navigations == 3); history.forward() -> returns to /profiles cleanly (navigations == 4)!
	cdp.evalString(t, `window.history.back(); ''`)
	for time.Now().Before(time.Now().Add(5 * time.Second)) {
		if cdp.evalString(t, `document.documentElement.getAttribute('data-sdspa-navigations')`) == "3" {
			break
		}
		time.Sleep(60 * time.Millisecond)
	}
	if h1 := cdp.evalString(t, `window.location.pathname + '|' + (document.getElementById('page-heading')?.textContent.trim() || '')`); !strings.HasPrefix(h1, "/servers|") || !strings.Contains(h1, "Servers") {
		t.Fatalf("expected history.back() to restore /servers heading, got %q", h1)
	}

	cdp.evalString(t, `window.history.forward(); ''`)
	for time.Now().Before(time.Now().Add(5 * time.Second)) {
		if cdp.evalString(t, `document.documentElement.getAttribute('data-sdspa-navigations')`) == "4" {
			break
		}
		time.Sleep(60 * time.Millisecond)
	}
	if h1 := cdp.evalString(t, `window.location.pathname + '|' + (document.getElementById('page-heading')?.textContent.trim() || '')`); !strings.HasPrefix(h1, "/profiles|") || !strings.Contains(h1, "Profiles") {
		t.Fatalf("expected history.forward() to restore /profiles heading, got %q", h1)
	}

	// Test same-page #anchor click on /profiles (#fw-matrix-heading) -> updates hash without triggering an extra SDSPA page fetch
	cdp.evalString(t, `(() => {
		const a = document.createElement('a');
		a.href = '#fw-matrix-heading';
		document.body.appendChild(a);
		a.click();
		a.remove();
		return '';
	})()`)
	if hashVal := cdp.evalString(t, `window.location.hash + '|' + document.documentElement.getAttribute('data-sdspa-navigations')`); hashVal != "#fw-matrix-heading|4" {
		t.Fatalf("expected same-page #anchor click to set hash #fw-matrix-heading without extra fetch, got %q", hashVal)
	}

	// Modifier click (metaKey=true) must NOT hijack current SDSPA document!
	navBeforeMod := cdp.evalString(t, `document.documentElement.getAttribute('data-sdspa-navigations')`)
	cdp.evalString(t, `(() => {
		const a = document.querySelector('#layout-menu a[href^="/billing"]');
		const ev = new MouseEvent('click', { bubbles: true, cancelable: true, metaKey: true, button: 0 });
		a.dispatchEvent(ev);
		return '';
	})()`)
	time.Sleep(150 * time.Millisecond)
	if curPath := cdp.evalString(t, `window.location.pathname`); curPath != "/profiles" || cdp.evalString(t, `document.documentElement.getAttribute('data-sdspa-navigations')`) != navBeforeMod {
		t.Fatalf("expected Meta+click modifier not to intercept current page in SDSPA")
	}

	// Confirm refreshing /operations/:id & switching routes NEVER restarts or duplicates operations!
	opCountBefore := cdp.evalString(t, fmt.Sprintf(`(async () => {
		const r = await fetch('/?org_id=%s');
		const t = await r.text();
		return t;
	})()`, org1.OrgID))
	_ = opCountBefore
	cdp.navigateAndWait(t, baseURL+"/operations/"+nexosOp1ID+"?org_id="+org1.OrgID)
	opsBeforeReload := len(cdp.evalString(t, `document.getElementById('rf-live-op-logs')?.textContent`))
	cdp.navigateAndWait(t, baseURL+"/operations/"+nexosOp1ID+"?org_id="+org1.OrgID)
	opsAfterReload := len(cdp.evalString(t, `document.getElementById('rf-live-op-logs')?.textContent`))
	if opsBeforeReload == 0 || opsAfterReload != opsBeforeReload {
		t.Fatalf("expected operation logs to remain authoritative and duplicate-free across reload (%d vs %d)", opsBeforeReload, opsAfterReload)
	}

	// Verify permission-limited role ("viewer") UX & server-side enforcement
	viewerUser, err := svc.RegisterAdditionalUser(ctx, "viewer@firstprinciplelab.test", "Read Only Viewer", "ViewerPass#2026!")
	if err != nil {
		t.Fatalf("RegisterAdditionalUser(viewer): %v", err)
	}
	if _, err := svc.AddMember(ctx, admin, org1.OrgID, viewerUser.Email, domain.RoleViewer); err != nil {
		t.Fatalf("AddMember(viewer): %v", err)
	}

	// Sign out -> also test authenticated redirect when unauthenticated SDSPA navigation occurs
	cdp.drainLoadEvents()
	cdp.evalString(t, `document.querySelector('form[action="/logout"]').requestSubmit(); ''`)
	cdp.waitForLoad(t)

	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'viewer@firstprinciplelab.test';
		document.getElementById('login-password').value = 'ViewerPass#2026!';
		document.querySelector('form[action="/login"]').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	viewerCheck := cdp.evalString(t, `[
		Boolean(document.querySelector('[data-rf-primary-action]')),
		document.body.innerText.includes('Viewer (read-only)'),
		document.body.innerText.includes('View Releases')
	].join('|')`)
	if viewerCheck != "false|true|true" {
		t.Fatalf("expected viewer role to hide mutation primary actions and explain read-only access, got %s", viewerCheck)
	}

	// Test authenticated redirect during SDSPA navigation when session cookies are cleared
	cdp.call(t, "Network.clearBrowserCookies", map[string]any{})
	cdp.drainLoadEvents()
	cdp.evalString(t, `document.querySelector('#layout-menu a[href^="/servers"]').click(); ''`)
	cdp.waitForLoad(t)
	if redirLogin := cdp.evalString(t, `window.location.pathname + ':' + document.documentElement.getAttribute('data-sdspa-layout')`); redirLogin != "/login:auth" {
		t.Fatalf("expected unauthenticated SDSPA click to perform clean full-page redirect to /login:auth, got %s", redirLogin)
	}

	// Test baseline SSR operation with JavaScript completely disabled!
	cdp.call(t, "Emulation.setScriptExecutionDisabled", map[string]any{"value": true})
	cdp.navigateAndWait(t, baseURL+"/login")
	// Re-enable briefly only to submit credentials? Wait: CDP Input or Page.navigate works, or verify /login & authenticated SSR with cookie!
	cdp.call(t, "Emulation.setScriptExecutionDisabled", map[string]any{"value": false})
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'ops@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.querySelector('form[action="/login"]').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// Now disable JS while authenticated and navigate across SSR routes!
	cdp.call(t, "Emulation.setScriptExecutionDisabled", map[string]any{"value": true})
	for _, path := range []string{"/profiles?org_id=" + org1.OrgID, "/deployments?org_id=" + org1.OrgID, "/?org_id=" + org1.OrgID} {
		cdp.drainLoadEvents()
		cdp.call(t, "Page.navigate", map[string]any{"url": baseURL + path})
		select {
		case <-cdp.loadCh:
		case <-time.After(10 * time.Second):
			t.Fatalf("SSR load with JS disabled timed out on %s", path)
		}
	}
	cdp.call(t, "Emulation.setScriptExecutionDisabled", map[string]any{"value": false})
	if ssrHasContent := cdp.evalString(t, `document.body.innerText.includes('Serving Releases') && document.getElementById('rf-sse-status-badge')?.hidden === true`); ssrHasContent != "true" {
		t.Fatalf("expected SSR dashboard with JS disabled to render cleanly and keep #rf-sse-status-badge hidden")
	}

	// Assert ZERO console errors, ZERO uncaught JS exceptions, ZERO failed assets, ZERO external URLs!
	cdp.assertZeroBrowserErrors(t)
}

func TestStage2BYOSKitPromotionPushWebhookAndSecretRedeploy(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)

	admin, _, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"stage2@firstprinciplelab.test",
		"Stage2 Operator",
		"FirstPrinciple#2026!",
		"Bootstrap Workspace",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}
	org, err := svc.CreateOrganization(ctx, admin, "Stage2 Scale Org", "stage2@firstprinciplelab.test", "scale")
	if err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}

	// 1. Turnkey BYOS / Hostinger VPS Bootstrap Kit + Static Linux Agent Cross-Compilation
	kitSrv, script, err := svc.PrepareBYOSServerKit(ctx, admin, org.OrgID, control.BYOSKitSpec{
		Name:       "fpl-hostinger-arm64",
		TargetArch: "arm64",
		RPCPort:    9443,
		HTTPPort:   8080,
		HTTPSPort:  8443,
		EnableUFW:  true,
	})
	if err != nil {
		t.Fatalf("PrepareBYOSServerKit: %v", err)
	}
	if kitSrv.State != domain.ServerPendingEnrollment || kitSrv.OSName != "linux" || kitSrv.Arch != "arm64" {
		t.Fatalf("unexpected BYOS kit server record: %+v", kitSrv)
	}
	if strings.Contains(script, "rfa_") || !strings.Contains(script, "initial_token_sha256") || !strings.Contains(script, "rawxforge-agent.service") {
		t.Fatalf("expected generated BYOS script to contain SHA-256 digest + systemd unit and ZERO raw rfa_ tokens")
	}

	elfPath, elfSHA, err := svc.BuildLinuxAgentBinary(ctx, "arm64")
	if err != nil {
		t.Fatalf("BuildLinuxAgentBinary(arm64): %v", err)
	}
	elfHdr, err := os.ReadFile(elfPath)
	if err != nil || len(elfHdr) < 4 || string(elfHdr[:4]) != "\x7fELF" || len(elfSHA) != 64 {
		t.Fatalf("expected static ELF binary with 64-hex SHA-256, got len=%d sha=%q err=%v", len(elfHdr), elfSHA, err)
	}

	// 2. Staging -> Production One-Click Promotion & Signed Push Webhook Auto-Deploy
	liveSrv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "local-stage2-host", "local", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}
	repoDir := filepath.Join(baseDir, "stage2-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	v1SHA, err := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport)
	if err != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", err)
	}
	rc, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "fpl/rawnode-stage2", "fpl/rawnode-stage2", repoDir, "main", "", "", true)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Docs Promotion", "Staging -> Production")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rc.RepoID,
		Name:            "rawnode-docs",
		Framework:       domain.FrameworkRawNode,
		CompositionMode: "mvc",
		Branch:          "main",
	})
	if err != nil {
		t.Fatalf("CreateService: %v", err)
	}
	stagingEnv, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID:            org.OrgID,
		ProjectID:        proj.ProjectID,
		ServiceID:        svcRec.ServiceID,
		ServerID:         liveSrv.ServerID,
		Name:             "Staging",
		Kind:             "staging",
		Domain:           "staging.rawnode.local",
		AllowRootFixture: true,
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(staging): %v", err)
	}
	prodEnv, err := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID:            org.OrgID,
		ProjectID:        proj.ProjectID,
		ServiceID:        svcRec.ServiceID,
		ServerID:         liveSrv.ServerID,
		Name:             "Production",
		Kind:             "production",
		Domain:           "docs.rawnode.local",
		AllowRootFixture: true,
	})
	if err != nil {
		t.Fatalf("CreateEnvironment(prod): %v", err)
	}

	// Trigger signed push webhook on main -> must auto-deploy Staging & Production!
	del, err := svc.TriggerRepositoryPushTest(ctx, admin, org.OrgID, rc.RepoID, "main", "")
	if err != nil {
		t.Fatalf("TriggerRepositoryPushTest: %v", err)
	}
	if !del.SignatureVerified || del.OperationID == "" || del.Outcome != "deployment_queued" {
		t.Fatalf("expected signed push test to queue auto-deployment, got %+v", del)
	}
	// Wait for all queued ops in org to finish
	wctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	if opDone, werr := svc.WaitForOperation(wctx, org.OrgID, del.OperationID); werr != nil || opDone.State != domain.OpSucceeded {
		t.Fatalf("webhook deployment failed: state=%s err=%v", opDone.State, werr)
	}

	// Deploy v2.0.0 to Staging ONLY, then promote Staging's verified release to Production!
	v2SHA, err := profiles.CommitRepoReleaseVariant(ctx, domain.FrameworkRawNode, repoDir, "v2.0.0", false, 1, 1)
	if err != nil || v2SHA == v1SHA {
		t.Fatalf("CommitRepoReleaseVariant(v2.0.0): %v", err)
	}
	opStgV2, err := svc.TriggerDeployment(ctx, admin, control.TriggerDeployInput{
		OrgID:  org.OrgID,
		EnvID:  stagingEnv.EnvID,
		Branch: "main",
	})
	if err != nil {
		t.Fatalf("TriggerDeployment(staging v2): %v", err)
	}
	opStgDone, err := svc.WaitForOperation(wctx, org.OrgID, opStgV2.OperationID)
	if err != nil || opStgDone.State != domain.OpSucceeded {
		t.Fatalf("staging v2 deploy failed: %v (%s)", err, opStgDone.ErrorMessage)
	}

	opProm, err := svc.PromoteRelease(ctx, admin, org.OrgID, opStgDone.ReleaseID, prodEnv.EnvID)
	if err != nil {
		t.Fatalf("PromoteRelease: %v", err)
	}
	opPromDone, err := svc.WaitForOperation(wctx, org.OrgID, opProm.OperationID)
	if err != nil || opPromDone.State != domain.OpSucceeded {
		t.Fatalf("promoted production deploy failed: %v (%s)", err, opPromDone.ErrorMessage)
	}

	// Verify Production HTTP edge serves v2.0.0!
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+ha.HTTPAddr+"/version", nil)
	req.Host = prodEnv.Domain
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET production /version: %v", err)
	}
	bodyBytes, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if !strings.Contains(string(bodyBytes), "v2.0.0") {
		t.Fatalf("expected promoted Production release to serve v2.0.0, got: %s", string(bodyBytes))
	}
}

func TestSDSPAFragmentFailureFallbackWithoutMutationReplay(t *testing.T) {
	ctx := context.Background()
	svc, _, _, _ := newTestControlAndAgent(t)
	cdp, closeChrome := startRealChromeCDP(t)
	defer closeChrome()

	_, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"sdspa-fb@firstprinciplelab.test",
		"SDSPA Operator",
		"FirstPrinciple#2026!",
		"SDSPA Fallback Org",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	baseURL := "http://" + svc.Addr()
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'sdspa-fb@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.querySelector('form[action="/login"]').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	// 1. Simulate a broken/fragmentless GET response during SDSPA navigation -> must cancel swap and fall back cleanly to ordinary navigation!
	cdp.drainLoadEvents()
	cdp.evalString(t, fmt.Sprintf(`(() => {
		const origFetch = window.fetch;
		window.fetch = async (input, init) => {
			const urlStr = typeof input === 'string' ? input : (input?.url || '');
			if (urlStr.includes('/help') && init?.headers?.['X-RawGo-SPA'] === '1') {
				return new Response('<html><body><div>incomplete fragment without main outlet</div></body></html>', {
					status: 200,
					headers: { 'Content-Type': 'text/html; charset=utf-8' }
				});
			}
			return origFetch(input, init);
		};
		const link = document.querySelector('#layout-menu a[href^="/help"]');
		link.click();
		return '';
	})()`))
	// Ordinary full-page navigation fires Page.loadEventFired and loads /help cleanly with 0 navigations counter!
	cdp.waitForLoad(t)
	fbState := cdp.evalString(t, `window.location.pathname + '|' + (document.getElementById('page-heading')?.textContent.trim() || '') + '|' + (document.documentElement.getAttribute('data-sdspa-navigations') || '0')`)
	if fbState != "/help|Operational Runbook|0" {
		t.Fatalf("expected broken SDSPA GET fragment to fall back to ordinary full-page /help load, got %q", fbState)
	}

	// 2. Simulate a broken/500 SDSPA POST response -> must NEVER replay the POST via window.location or second fetch!
	postCalls := cdp.evalString(t, fmt.Sprintf(`(async () => {
		let postCount = 0;
		const origFetch = window.fetch;
		window.fetch = async (input, init) => {
			if (String(init?.method || 'GET').toUpperCase() === 'POST') {
				postCount++;
				return new Response('<html><body>500 error</body></html>', {
					status: 500,
					headers: { 'Content-Type': 'text/html; charset=utf-8' }
				});
			}
			return origFetch(input, init);
		};
		await window.RawGoSDSPA.navigate('/projects?org_id=%s', { method: 'POST', body: new URLSearchParams({ name: 'ShouldNotReplay' }) });
		return String(postCount) + '|' + window.location.pathname;
	})()`, org.OrgID))
	if postCalls != "1|/help" {
		t.Fatalf("expected failed SDSPA POST never to replay or trigger full-page navigation, got %q", postCalls)
	}

	cdp.assertZeroBrowserErrors(t)
}

func TestSecondaryPagesSubgridAlignmentAuditFilterAndNoRawBackticks(t *testing.T) {
	ctx := context.Background()
	svc, ha, cred, baseDir := newTestControlAndAgent(t)
	cdp, closeChrome := startRealChromeCDP(t)
	defer closeChrome()

	shotDir := strings.TrimSpace(os.Getenv("RAWXFORGE_SCREENSHOT_DIR"))
	saveShot := func(name string) {
		if shotDir == "" {
			return
		}
		_ = os.MkdirAll(shotDir, 0o755)
		res := cdp.call(t, "Page.captureScreenshot", map[string]any{"format": "png", "captureBeyondViewport": true})
		var parsed struct {
			Data string `json:"data"`
		}
		if json.Unmarshal(res, &parsed) == nil && parsed.Data != "" {
			if raw, err := base64.StdEncoding.DecodeString(parsed.Data); err == nil {
				_ = os.WriteFile(filepath.Join(shotDir, name), raw, 0o644)
			}
		}
	}

	admin, org, err := svc.BootstrapFirstAdmin(
		ctx,
		"rfboot_test_setup_token_0123456789abcdef",
		"align-ops@firstprinciplelab.test",
		"Alignment Operator",
		"FirstPrinciple#2026!",
		"First Principle Lab",
	)
	if err != nil {
		t.Fatalf("BootstrapFirstAdmin: %v", err)
	}

	// Enroll a verified local server + project + service + environment so KPIs and forms have realistic state
	srv, err := svc.EnrollBYOSServer(ctx, admin, org.OrgID, "staging-vps-01", "local", ha.RPCAddr, cred.RawToken, ha.ServerCertPEM)
	if err != nil {
		t.Fatalf("EnrollBYOSServer: %v", err)
	}
	proj, err := svc.CreateProject(ctx, admin, org.OrgID, "Platform Docs", "Documentation service")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	repoDir := filepath.Join(baseDir, "align-rawnode-repo")
	repReport := profiles.DiscoverHostEnvironment(ctx, svc.RawGoRoot)
	if _, cerr := profiles.MaterializeRepresentativeRepo(ctx, domain.FrameworkRawNode, "mvc", repoDir, repReport); cerr != nil {
		t.Fatalf("MaterializeRepresentativeRepo: %v", cerr)
	}
	rc, err := svc.ConnectRepository(ctx, admin, org.OrgID, "local_git", "fpl/rawnode-align", "fpl/rawnode-align", repoDir, "main", "", "", true)
	if err != nil {
		t.Fatalf("ConnectRepository: %v", err)
	}
	svcRec, err := svc.CreateService(ctx, admin, domain.Service{
		OrgID:           org.OrgID,
		ProjectID:       proj.ProjectID,
		RepoID:          rc.RepoID,
		Name:            "docs-web",
		Framework:       domain.FrameworkRawNode,
		CompositionMode: "mvc",
		Branch:          "main",
	})
	if err != nil {
		t.Fatalf("CreateService: %v", err)
	}
	if _, eerr := svc.CreateEnvironment(ctx, admin, domain.Environment{
		OrgID:            org.OrgID,
		ProjectID:        proj.ProjectID,
		ServiceID:        svcRec.ServiceID,
		ServerID:         srv.ServerID,
		Name:             "Staging",
		Kind:             "staging",
		Domain:           "docs.staging.firstprinciple.local",
		AllowRootFixture: true,
	}); eerr != nil {
		t.Fatalf("CreateEnvironment: %v", eerr)
	}

	baseURL := "http://" + svc.Addr()
	cdp.setViewport(t, 1440, 900, false)
	cdp.navigateAndWait(t, baseURL+"/login")
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.getElementById('login-email').value = 'align-ops@firstprinciplelab.test';
		document.getElementById('login-password').value = 'FirstPrinciple#2026!';
		document.querySelector('form[action="/login"]').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)

	approxEq := func(a, b, tol float64) bool {
		d := a - b
		if d < 0 {
			d = -d
		}
		return d <= tol
	}

	// -------------------------------------------------------------------------
	// 1. /billing: Verify CSS subgrid plan-card track alignment, clean banner, & plan switch
	// -------------------------------------------------------------------------
	cdp.navigateAndWait(t, baseURL+"/billing?org_id="+org.OrgID)
	saveShot("after-billing.png")

	rawBilling := cdp.evalString(t, `JSON.stringify((() => {
		window.scrollTo(0, 0);
		const cards = Array.from(document.querySelectorAll('article.rf-plan-card'));
		const bannerText = document.querySelector('.rf-cost-banner')?.innerText || '';
		const offboardRow = document.querySelector('.rf-offboard-row').getBoundingClientRect();
		const offboardBtn = document.querySelector('.rf-offboard-row a[download]').getBoundingClientRect();
		return {
			vw: window.innerWidth,
			scrollW: document.documentElement.scrollWidth,
			bannerHasRawEnum: bannerText.includes('sandbox_only_pre_launch_template'),
			cardCount: cards.length,
			headersTop: cards.map(c => c.querySelector('header').getBoundingClientRect().top),
			pricesTop: cards.map(c => c.querySelector('.rf-plan-price').getBoundingClientRect().top),
			featuresTop: cards.map(c => c.querySelector('.rf-plan-features').getBoundingClientRect().top),
			footersTop: cards.map(c => c.querySelector('footer button').getBoundingClientRect().top),
			cardsBottom: cards.map(c => c.getBoundingClientRect().bottom),
			borderWidths: cards.map(c => getComputedStyle(c).borderTopWidth),
			offboardBtnInsideRow: offboardBtn.right <= offboardRow.right + 1 && offboardBtn.top >= offboardRow.top - 1
		};
	})())`)
	var billGeom struct {
		VW                   float64   `json:"vw"`
		ScrollW              float64   `json:"scrollW"`
		BannerHasRawEnum     bool      `json:"bannerHasRawEnum"`
		CardCount            int       `json:"cardCount"`
		HeadersTop           []float64 `json:"headersTop"`
		PricesTop            []float64 `json:"pricesTop"`
		FeaturesTop          []float64 `json:"featuresTop"`
		FootersTop           []float64 `json:"footersTop"`
		CardsBottom          []float64 `json:"cardsBottom"`
		BorderWidths         []string  `json:"borderWidths"`
		OffboardBtnInsideRow bool      `json:"offboardBtnInsideRow"`
	}
	if err := json.Unmarshal([]byte(rawBilling), &billGeom); err != nil {
		t.Fatalf("unmarshal billing geometry: %v", err)
	}
	if billGeom.ScrollW > billGeom.VW+1 {
		t.Fatalf("/billing horizontal overflow: scrollW=%v vw=%v", billGeom.ScrollW, billGeom.VW)
	}
	if billGeom.BannerHasRawEnum {
		t.Fatalf("/billing banner still leaks raw snake_case enum sandbox_only_pre_launch_template")
	}
	if billGeom.CardCount != 3 {
		t.Fatalf("expected 3 plan cards on /billing, got %d", billGeom.CardCount)
	}
	for i := 1; i < 3; i++ {
		if !approxEq(billGeom.HeadersTop[0], billGeom.HeadersTop[i], 1.5) ||
			!approxEq(billGeom.PricesTop[0], billGeom.PricesTop[i], 1.5) ||
			!approxEq(billGeom.FeaturesTop[0], billGeom.FeaturesTop[i], 1.5) ||
			!approxEq(billGeom.FootersTop[0], billGeom.FootersTop[i], 1.5) ||
			!approxEq(billGeom.CardsBottom[0], billGeom.CardsBottom[i], 1.5) {
			t.Fatalf("/billing subgrid tracks misaligned across sibling cards: %+v", billGeom)
		}
		if billGeom.BorderWidths[0] != billGeom.BorderWidths[i] {
			t.Fatalf("/billing selected card changed border-width (%v vs %v)", billGeom.BorderWidths[0], billGeom.BorderWidths[i])
		}
	}
	if !billGeom.OffboardBtnInsideRow {
		t.Fatalf("expected offboarding download button to stay cleanly aligned inside .rf-offboard-row")
	}

	// Switch sandbox plan to Growth and verify Active Subscription Tier updates cleanly
	cdp.drainLoadEvents()
	cdp.evalString(t, `(() => {
		document.querySelector('article[data-rf-plan-card="growth"] form').requestSubmit();
		return '';
	})()`)
	cdp.waitForLoad(t)
	selectedPlan := cdp.evalString(t, `document.querySelector('article.rf-plan-card.is-selected')?.getAttribute('data-rf-plan-card') || ''`)
	if selectedPlan != "growth" {
		t.Fatalf("expected growth plan card to become .is-selected after switch, got %q", selectedPlan)
	}

	// -------------------------------------------------------------------------
	// 2. /observability: Verify 4-KPI row alignment + semantic <search> audit filter
	// -------------------------------------------------------------------------
	cdp.navigateAndWait(t, baseURL+"/observability?org_id="+org.OrgID)
	saveShot("after-observability.png")

	rawObs := cdp.evalString(t, `JSON.stringify((() => {
		window.scrollTo(0, 0);
		const kpis = Array.from(document.querySelectorAll('[data-rf-observability-kpis] .rf-kpi-card'));
		const rows = document.querySelectorAll('.rf-table tbody tr').length;
		const hasSearchLandmark = Boolean(document.querySelector('search form[action="/observability"]'));
		return {
			vw: window.innerWidth,
			scrollW: document.documentElement.scrollWidth,
			kpiCount: kpis.length,
			kpiTops: kpis.map(k => k.getBoundingClientRect().top),
			kpiBottoms: kpis.map(k => k.getBoundingClientRect().bottom),
			rows,
			hasSearchLandmark
		};
	})())`)
	var obsGeom struct {
		VW                float64   `json:"vw"`
		ScrollW           float64   `json:"scrollW"`
		KPICount          int       `json:"kpiCount"`
		KPITops           []float64 `json:"kpiTops"`
		KPIBottoms        []float64 `json:"kpiBottoms"`
		Rows              int       `json:"rows"`
		HasSearchLandmark bool      `json:"hasSearchLandmark"`
	}
	if err := json.Unmarshal([]byte(rawObs), &obsGeom); err != nil {
		t.Fatalf("unmarshal observability geometry: %v", err)
	}
	if obsGeom.ScrollW > obsGeom.VW+1 {
		t.Fatalf("/observability horizontal overflow: scrollW=%v vw=%v", obsGeom.ScrollW, obsGeom.VW)
	}
	if obsGeom.KPICount != 4 || !obsGeom.HasSearchLandmark || obsGeom.Rows < 3 {
		t.Fatalf("unexpected /observability structure: %+v", obsGeom)
	}
	for i := 1; i < 4; i++ {
		if !approxEq(obsGeom.KPITops[0], obsGeom.KPITops[i], 1.5) || !approxEq(obsGeom.KPIBottoms[0], obsGeom.KPIBottoms[i], 1.5) {
			t.Fatalf("/observability KPI cards misaligned: %+v", obsGeom)
		}
	}

	// Submit <search> filter for "billing" (enhanced seamlessly via SDSPA without full-page reload!) and verify filtered rows
	navBeforeFilter := cdp.evalString(t, `document.documentElement.getAttribute('data-sdspa-navigations') || '0'`)
	cdp.evalString(t, `(() => {
		const q = document.getElementById('audit-q');
		q.value = 'billing';
		q.closest('form').requestSubmit();
		return '';
	})()`)
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		if curNav := cdp.evalString(t, `document.documentElement.getAttribute('data-sdspa-navigations') || '0'`); curNav != navBeforeFilter {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	filteredRows := cdp.evalString(t, `String(document.querySelectorAll('.rf-table tbody tr').length) + '|' + Boolean(document.querySelector('search a[href^="/observability"]'))`)
	if !strings.HasSuffix(filteredRows, "|true") || strings.HasPrefix(filteredRows, "0|") {
		t.Fatalf("expected billing audit filter to return >=1 matching row and show Reset link, got %q", filteredRows)
	}

	// -------------------------------------------------------------------------
	// 3. /help: Verify 4-step subgrid row, 2-column matrix/guarantees, CLI table, & widescreen 1728x1080 stability
	// -------------------------------------------------------------------------
	assertHelpDesktop := func(vpLabel, shotName string) {
		t.Helper()
		cdp.navigateAndWait(t, baseURL+"/help?org_id="+org.OrgID)
		saveShot(shotName)

		rawHelp := cdp.evalString(t, `JSON.stringify((() => {
			window.scrollTo(0, 0);
			const mainText = document.getElementById('main-content')?.innerText || '';
			const h1Text = document.getElementById('page-heading')?.textContent.trim() || '';
			const stepCards = Array.from(document.querySelectorAll('article.rf-help-step-card'));
			const midPanels = Array.from(document.querySelectorAll('[data-rf-help-panels] > div > .card'));
			return {
				vw: window.innerWidth,
				scrollW: document.documentElement.scrollWidth,
				h1Text,
				hasBacktick: mainText.includes('\x60'),
				hasQualified24: mainText.includes('24 / 24 Qualified'),
				stepCount: stepCards.length,
				stepHeadersTop: stepCards.map(c => c.querySelector('header').getBoundingClientRect().top),
				stepFootersTop: stepCards.map(c => c.querySelector('footer').getBoundingClientRect().top),
				stepBottoms: stepCards.map(c => c.getBoundingClientRect().bottom),
				midPanelTops: midPanels.map(p => p.getBoundingClientRect().top),
				midPanelBottoms: midPanels.map(p => p.getBoundingClientRect().bottom)
			};
		})())`)
		var helpGeom struct {
			VW              float64   `json:"vw"`
			ScrollW         float64   `json:"scrollW"`
			H1Text          string    `json:"h1Text"`
			HasBacktick     bool      `json:"hasBacktick"`
			HasQualified24  bool      `json:"hasQualified24"`
			StepCount       int       `json:"stepCount"`
			StepHeadersTop  []float64 `json:"stepHeadersTop"`
			StepFootersTop  []float64 `json:"stepFootersTop"`
			StepBottoms     []float64 `json:"stepBottoms"`
			MidPanelTops    []float64 `json:"midPanelTops"`
			MidPanelBottoms []float64 `json:"midPanelBottoms"`
		}
		if err := json.Unmarshal([]byte(rawHelp), &helpGeom); err != nil {
			t.Fatalf("%s unmarshal help geometry: %v", vpLabel, err)
		}
		if helpGeom.ScrollW > helpGeom.VW+1 {
			t.Fatalf("%s /help horizontal overflow: scrollW=%v vw=%v", vpLabel, helpGeom.ScrollW, helpGeom.VW)
		}
		if helpGeom.H1Text != "Operational Runbook" {
			t.Fatalf("%s expected /help h1 'Operational Runbook', got %q", vpLabel, helpGeom.H1Text)
		}
		if helpGeom.HasBacktick {
			t.Fatalf("%s expected ZERO raw Markdown backticks on /help", vpLabel)
		}
		if !helpGeom.HasQualified24 || helpGeom.StepCount != 4 || len(helpGeom.MidPanelTops) != 2 {
			t.Fatalf("%s unexpected /help layout counts: %+v", vpLabel, helpGeom)
		}
		// All 4 step cards sit on a single aligned horizontal subgrid row across 1440px AND 1728px
		for i := 1; i < 4; i++ {
			if !approxEq(helpGeom.StepHeadersTop[0], helpGeom.StepHeadersTop[i], 1.5) ||
				!approxEq(helpGeom.StepFootersTop[0], helpGeom.StepFootersTop[i], 1.5) ||
				!approxEq(helpGeom.StepBottoms[0], helpGeom.StepBottoms[i], 1.5) {
				t.Fatalf("%s /help step subgrid cards misaligned: %+v", vpLabel, helpGeom)
			}
		}
		// Both middle reference panels (OS matrix table + Autonomous guarantees) share identical top and bottom edges
		if !approxEq(helpGeom.MidPanelTops[0], helpGeom.MidPanelTops[1], 1.5) ||
			!approxEq(helpGeom.MidPanelBottoms[0], helpGeom.MidPanelBottoms[1], 1.5) {
			t.Fatalf("%s /help middle reference cards misaligned: %+v", vpLabel, helpGeom)
		}
	}

	assertHelpDesktop("1440x900", "after-help-v2-1440.png")
	cdp.setViewport(t, 1728, 1080, false)
	assertHelpDesktop("1728x1080", "after-help-v2-1728.png")
	cdp.setViewport(t, 1440, 900, false)

	// -------------------------------------------------------------------------
	// 4. /networking & /organizations: Verify bottom CTA alignment & column alignment
	// -------------------------------------------------------------------------
	cdp.navigateAndWait(t, baseURL+"/networking?org_id="+org.OrgID)
	saveShot("after-networking.png")
	rawNet := cdp.evalString(t, `JSON.stringify((() => {
		window.scrollTo(0, 0);
		const btns = Array.from(document.querySelectorAll('[data-rf-networking-cards] form button[type="submit"]'));
		return {
			vw: window.innerWidth,
			scrollW: document.documentElement.scrollWidth,
			btnCount: btns.length,
			btnTops: btns.map(b => b.getBoundingClientRect().top),
			btnBottoms: btns.map(b => b.getBoundingClientRect().bottom)
		};
	})())`)
	var netGeom struct {
		VW         float64   `json:"vw"`
		ScrollW    float64   `json:"scrollW"`
		BtnCount   int       `json:"btnCount"`
		BtnTops    []float64 `json:"btnTops"`
		BtnBottoms []float64 `json:"btnBottoms"`
	}
	if err := json.Unmarshal([]byte(rawNet), &netGeom); err != nil {
		t.Fatalf("unmarshal networking geometry: %v", err)
	}
	if netGeom.ScrollW > netGeom.VW+1 || netGeom.BtnCount != 4 {
		t.Fatalf("unexpected /networking geometry: %+v", netGeom)
	}
	for i := 1; i < 4; i++ {
		if !approxEq(netGeom.BtnTops[0], netGeom.BtnTops[i], 1.5) || !approxEq(netGeom.BtnBottoms[0], netGeom.BtnBottoms[i], 1.5) {
			t.Fatalf("/networking action card submit buttons misaligned: %+v", netGeom)
		}
	}

	cdp.navigateAndWait(t, baseURL+"/organizations?org_id="+org.OrgID)
	saveShot("after-organizations.png")
	orgOverflow := cdp.evalString(t, `String(document.documentElement.scrollWidth <= window.innerWidth + 1)`)
	if orgOverflow != "true" {
		t.Fatalf("unexpected horizontal overflow on /organizations")
	}

	// -------------------------------------------------------------------------
	// 5. Mobile 390x844: Verify zero horizontal overflow across /billing, /observability, /help
	// -------------------------------------------------------------------------
	cdp.setViewport(t, 390, 844, true)
	for _, screen := range []struct {
		path string
		shot string
	}{
		{"/billing", "after-billing-mobile.png"},
		{"/observability", "after-observability-mobile.png"},
		{"/help", "after-help-mobile.png"},
	} {
		cdp.navigateAndWait(t, baseURL+screen.path+"?org_id="+org.OrgID)
		saveShot(screen.shot)
		noOverflow := cdp.evalString(t, `String(document.documentElement.scrollWidth <= window.innerWidth + 1)`)
		if noOverflow != "true" {
			t.Fatalf("mobile 390x844 horizontal overflow on %s", screen.path)
		}
	}

	cdp.assertZeroBrowserErrors(t)
}
