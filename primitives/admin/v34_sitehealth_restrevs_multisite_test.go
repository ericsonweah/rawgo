package admin_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ericsonweah/rawgo/primitives/admin"
)

func TestV34SiteHealthAsyncRESTRevisionsAutosavesAndMultisiteLifecycle(t *testing.T) {
	ctx := context.Background()
	superPr := &admin.Principal{
		ID:           "u_v34_super",
		Name:         "Jeff Dean",
		Email:        "dean@rawgo.dev",
		Roles:        []string{"administrator"},
		IsSuperAdmin: true,
	}

	panel, err := admin.New(admin.Config{
		Prefix:     "/admin",
		BrandTitle: "Spanner Systems Lab",
		SiteURL:    "https://spanner.rawgo.dev",
		DataDir:    t.TempDir(),
		CSRFSecret: []byte("v34-sitehealth-restrevs-multisite-secret"),
		Authenticator: admin.AuthenticatorFunc(func(r *http.Request) (*admin.Principal, error) {
			if r.Header.Get("X-Anon") == "1" {
				return nil, nil
			}
			return superPr, nil
		}),
	})
	if err != nil {
		t.Fatalf("admin.New: %v", err)
	}

	pubSite := panel.PublicSiteHandler(admin.PublicSiteOptions{
		SiteURL: "https://spanner.rawgo.dev",
	})

	restAdmin, err := panel.CreateUser(ctx, superPr, admin.UserInput{
		Username:    "jdean",
		Email:       "dean@rawgo.dev",
		DisplayName: "Jeff Dean",
		Password:    "MapReduce2004!",
		Roles:       []string{"administrator"},
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	appPW, _, err := panel.MintApplicationPasswordForUser(ctx, superPr, restAdmin.ID, "V34 Gutenberg & Site Health Client")
	if err != nil {
		t.Fatalf("MintApplicationPasswordForUser: %v", err)
	}
	basicHeader := "Basic " + base64.StdEncoding.EncodeToString([]byte("jdean:"+appPW))

	restJSON := func(method, path string, body any, anon bool) *httptest.ResponseRecorder {
		t.Helper()
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		req := httptest.NewRequest(method, "https://spanner.rawgo.dev/wp-json"+path, bytes.NewReader(raw))
		if anon {
			req.Header.Set("X-Anon", "1")
		} else {
			req.Header.Set("Authorization", basicHeader)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		pubSite.ServeHTTP(rec, req)
		return rec
	}

	// =========================================================================
	// Suite 1: WordPress `wp-site-health/v1` Async Tests, Directory Sizes,
	// Secret Redaction & Strict-CSP `/admin/site-health-diagnostics`
	// =========================================================================

	// 1a. Secret redaction scrubs DSN passwords, Bearer tokens, and secret key-value pairs
	dirtyDiag := "dsn: postgres://cms_user:UltraSecretPW!@10.0.0.5:5432/prod\nAuthorization: Bearer eyJhbGciOiJIUzI1NiJ9\napi_key=sk_live_987654321"
	redacted := admin.RedactSiteHealthDiagnosticText(dirtyDiag)
	if strings.Contains(redacted, "UltraSecretPW!") || strings.Contains(redacted, "eyJhbGciOiJIUzI1NiJ9") || strings.Contains(redacted, "sk_live_987654321") {
		t.Fatalf("expected secrets to be scrubbed from diagnostic report, got:\n%s", redacted)
	}
	if !strings.Contains(redacted, "postgres://cms_user:[REDACTED]@10.0.0.5:5432/prod") {
		t.Fatalf("expected DSN username/host preserved with [REDACTED] password, got:\n%s", redacted)
	}

	// 1b. Anonymous callers are rejected on `/wp-json/wp-site-health/v1/*`, authenticated callers receive `good` checks
	anonSH := restJSON(http.MethodGet, "/wp-site-health/v1/directory-sizes", nil, true)
	if anonSH.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on anonymous wp-site-health request, got %d", anonSH.Code)
	}

	for _, testName := range []string{
		"background-updates",
		"loopback-requests",
		"https-status",
		"dotorg-communication",
		"authorization-header",
		"page-cache",
		"object-cache",
	} {
		shRec := restJSON(http.MethodGet, "/wp-site-health/v1/tests/"+testName, nil, false)
		if shRec.Code != http.StatusOK || !strings.Contains(shRec.Body.String(), `"status":"good"`) {
			t.Fatalf("GET /wp-site-health/v1/tests/%s expected 200 good, got %d: %s", testName, shRec.Code, shRec.Body.String())
		}
	}

	dirSizesRec := restJSON(http.MethodGet, "/wp-site-health/v1/directory-sizes", nil, false)
	if dirSizesRec.Code != http.StatusOK || !strings.Contains(dirSizesRec.Body.String(), `"wordpress_size"`) || !strings.Contains(dirSizesRec.Body.String(), `"total_size"`) {
		t.Fatalf("GET /wp-site-health/v1/directory-sizes failed (%d): %s", dirSizesRec.Code, dirSizesRec.Body.String())
	}

	shUIRec := httptest.NewRecorder()
	panel.ServeHTTP(shUIRec, httptest.NewRequest(http.MethodGet, "/admin/site-health-diagnostics", nil))
	shUIHTML := shUIRec.Body.String()
	if shUIRec.Code != http.StatusOK || !strings.Contains(shUIHTML, `command="--copy"`) || !strings.Contains(shUIHTML, `command="--toggle-all"`) {
		t.Fatalf("expected 200 with declarative --copy and --toggle-all on /admin/site-health-diagnostics, got %d", shUIRec.Code)
	}

	// =========================================================================
	// Suite 2: WordPress REST `/wp/v2/statuses`, Per-Post Revisions History/
	// Restore/Delete & Per-Post Autosaves Sub-Controller
	// =========================================================================

	// 2a. `/wp/v2/statuses`: anonymous sees `publish` only; editor/admin sees `draft`, `future`, `pending`, `private`, `trash`
	anonStRec := restJSON(http.MethodGet, "/wp/v2/statuses", nil, true)
	if anonStRec.Code != http.StatusOK || !strings.Contains(anonStRec.Body.String(), `"publish"`) || strings.Contains(anonStRec.Body.String(), `"draft"`) {
		t.Fatalf("unexpected anonymous /wp/v2/statuses response (%d): %s", anonStRec.Code, anonStRec.Body.String())
	}
	authStRec := restJSON(http.MethodGet, "/wp/v2/statuses", nil, false)
	if authStRec.Code != http.StatusOK || !strings.Contains(authStRec.Body.String(), `"draft"`) || !strings.Contains(authStRec.Body.String(), `"future"`) {
		t.Fatalf("expected draft & future in authenticated /wp/v2/statuses (%d): %s", authStRec.Code, authStRec.Body.String())
	}
	draftStRec := restJSON(http.MethodGet, "/wp/v2/statuses/draft", nil, false)
	if draftStRec.Code != http.StatusOK || !strings.Contains(draftStRec.Body.String(), `"date_floating":true`) {
		t.Fatalf("GET /wp/v2/statuses/draft failed (%d): %s", draftStRec.Code, draftStRec.Body.String())
	}

	// 2b. Create post rev 1 -> update to rev 2 -> inspect `/revisions` -> restore rev 1 -> delete rev 2 (`?force=true`)
	postV1, err := panel.SaveContent(ctx, superPr, "post", "", admin.ContentInput{
		Title:  "TrueTime Clock Bounds v1",
		Slug:   "truetime-clock-bounds",
		Status: admin.StatusPublished,
		Blocks: []admin.ContentBlock{{Type: "paragraph", Text: "Bounded GPS + atomic clock uncertainty epsilon."}},
	})
	if err != nil {
		t.Fatalf("SaveContent v1: %v", err)
	}
	if _, err := panel.SaveContent(ctx, superPr, "post", postV1.ID, admin.ContentInput{
		Title:  "TrueTime Clock Bounds v2",
		Slug:   "truetime-clock-bounds",
		Status: admin.StatusPublished,
		Blocks: []admin.ContentBlock{{Type: "paragraph", Text: "Commit wait 2*epsilon guarantees external consistency."}},
	}); err != nil {
		t.Fatalf("SaveContent v2: %v", err)
	}

	revsRec := restJSON(http.MethodGet, "/wp/v2/posts/"+postV1.ID+"/revisions", nil, false)
	if revsRec.Code != http.StatusOK || revsRec.Header().Get("X-WP-Total") != "2" {
		t.Fatalf("expected 2 revisions on GET /posts/%s/revisions, got %d (X-WP-Total=%s): %s", postV1.ID, revsRec.Code, revsRec.Header().Get("X-WP-Total"), revsRec.Body.String())
	}

	restoreRec := restJSON(http.MethodPost, "/wp/v2/posts/"+postV1.ID+"/revisions/1/restore", map[string]any{}, false)
	if restoreRec.Code != http.StatusOK || !strings.Contains(restoreRec.Body.String(), "TrueTime Clock Bounds v1") {
		t.Fatalf("POST /revisions/1/restore failed (%d): %s", restoreRec.Code, restoreRec.Body.String())
	}

	noForceDel := restJSON(http.MethodDelete, "/wp/v2/posts/"+postV1.ID+"/revisions/2", nil, false)
	if noForceDel.Code != http.StatusNotImplemented {
		t.Fatalf("expected 501 rest_trash_not_supported without force=true, got %d", noForceDel.Code)
	}
	forceDel := restJSON(http.MethodDelete, "/wp/v2/posts/"+postV1.ID+"/revisions/2?force=true", nil, false)
	if forceDel.Code != http.StatusOK || !strings.Contains(forceDel.Body.String(), `"deleted":true`) {
		t.Fatalf("DELETE /revisions/2?force=true failed (%d): %s", forceDel.Code, forceDel.Body.String())
	}

	// 2c. Per-Post `/autosaves`: POST creates non-destructive autosave without mutating live published title!
	asCreateRec := restJSON(http.MethodPost, "/wp/v2/posts/"+postV1.ID+"/autosaves", map[string]any{
		"title":   "Unsaved Gutenberg Autosave v3",
		"excerpt": "Drafting Paxos group split notes",
	}, false)
	if asCreateRec.Code != http.StatusOK || !strings.Contains(asCreateRec.Body.String(), `"preview_link"`) {
		t.Fatalf("POST /posts/%s/autosaves failed (%d): %s", postV1.ID, asCreateRec.Code, asCreateRec.Body.String())
	}
	var createdAS struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(asCreateRec.Body.Bytes(), &createdAS)

	liveAfterAS, _, _ := panel.GetContent("", "post", postV1.ID)
	if liveAfterAS.Title != "TrueTime Clock Bounds v1" {
		t.Fatalf("autosave must not overwrite live published title, got %q", liveAfterAS.Title)
	}

	asGetRec := restJSON(http.MethodGet, "/wp/v2/posts/"+postV1.ID+"/autosaves/"+createdAS.ID, nil, false)
	if asGetRec.Code != http.StatusOK || !strings.Contains(asGetRec.Body.String(), "Unsaved Gutenberg Autosave v3") {
		t.Fatalf("GET /autosaves/%s failed (%d): %s", createdAS.ID, asGetRec.Code, asGetRec.Body.String())
	}

	// =========================================================================
	// Suite 3: WordPress Multisite `SwitchToBlog`, Public Sub-Site Lifecycle
	// Gate, `RemoveUserFromNetworkSite`, `EmptyNetworkSite` & `wp site` CLI
	// =========================================================================

	runCLI := func(args ...string) (int, string, string) {
		var outBuf, errBuf bytes.Buffer
		code := panel.RunCLI(ctx, superPr, args, &outBuf, &errBuf)
		return code, outBuf.String(), errBuf.String()
	}

	// 3a. Provision sub-site `research` via WP-CLI `wp site create`
	if code, _, errStr := runCLI("site", "create", "--slug=research", "--title=Research Blog", "--email=research@rawgo.dev"); code != 0 {
		t.Fatalf("wp site create failed (%d): %s", code, errStr)
	}
	if code, outStr, _ := runCLI("site", "list", "--format=json"); code != 0 || !strings.Contains(outStr, `"research"`) {
		t.Fatalf("wp site list missing research (%d): %s", code, outStr)
	}

	// 3b. Assign non-super user `subMember` to `research` -> `SwitchToBlog` succeeds; after `RemoveUserFromNetworkSite` -> `ErrForbidden`!
	subMember, err := panel.CreateUser(ctx, superPr, admin.UserInput{
		Username:    "sanjay",
		Email:       "sanjay@rawgo.dev",
		DisplayName: "Sanjay Ghemawat",
		Password:    "Bigtable2006!",
		Roles:       []string{"editor"},
	})
	if err != nil {
		t.Fatalf("CreateUser sanjay: %v", err)
	}
	sanjayPr := panel.PrincipalForUser(subMember)
	sanjayPr.IsSuperAdmin = false

	if _, _, err := panel.SwitchToBlog(sanjayPr, "research"); !errors.Is(err, admin.ErrForbidden) {
		t.Fatalf("expected ErrForbidden before AssignUserToNetworkSite, got %v", err)
	}
	if err := panel.AssignUserToNetworkSite(ctx, superPr, subMember.ID, "research", "editor"); err != nil {
		t.Fatalf("AssignUserToNetworkSite: %v", err)
	}
	switchedPr, switchedSite, err := panel.SwitchToBlog(sanjayPr, "research")
	if err != nil || switchedPr.TenantID != "research" || switchedSite.Slug != "research" {
		t.Fatalf("SwitchToBlog failed: pr=%+v site=%+v err=%v", switchedPr, switchedSite, err)
	}

	// Seed a post inside `research` tenant
	if _, err := panel.SaveContent(ctx, switchedPr, "post", "", admin.ContentInput{
		Title:  "LevelDB Compaction Notes",
		Slug:   "leveldb-compaction",
		Status: admin.StatusPublished,
	}); err != nil {
		t.Fatalf("SaveContent in sub-site research: %v", err)
	}

	// 3c. Archive `research` via `wp site archive research` -> anonymous public sub-site visitor receives `403 Site Archived`!
	subPub := panel.PublicSiteHandler(admin.PublicSiteOptions{
		SiteURL:  "https://spanner.rawgo.dev/research",
		TenantID: "research",
	})
	if code, _, errStr := runCLI("site", "archive", "research"); code != 0 {
		t.Fatalf("wp site archive failed (%d): %s", code, errStr)
	}
	archReq := httptest.NewRequest(http.MethodGet, "https://spanner.rawgo.dev/", nil)
	archReq.Header.Set("X-Anon", "1")
	archRec := httptest.NewRecorder()
	subPub.ServeHTTP(archRec, archReq)
	if archRec.Code != http.StatusForbidden || !strings.Contains(archRec.Body.String(), "Site Archived") {
		t.Fatalf("expected 403 Site Archived on archived sub-site, got %d: %s", archRec.Code, archRec.Body.String())
	}

	// Unarchive via CLI -> public sub-site serves `200 OK` again!
	if code, _, _ := runCLI("site", "unarchive", "research"); code != 0 {
		t.Fatalf("wp site unarchive failed")
	}
	liveSubReq := httptest.NewRequest(http.MethodGet, "https://spanner.rawgo.dev/", nil)
	liveSubReq.Header.Set("X-Anon", "1")
	liveSubRec := httptest.NewRecorder()
	subPub.ServeHTTP(liveSubRec, liveSubReq)
	if liveSubRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK after wp site unarchive, got %d", liveSubRec.Code)
	}

	// 3d. `wp site empty research` removes sub-site posts while keeping the sub-site registered!
	if code, _, errStr := runCLI("site", "empty", "research"); code != 0 {
		t.Fatalf("wp site empty failed (%d): %s", code, errStr)
	}
	if got := len(panel.ListContent("research", "post", "", "")); got != 0 {
		t.Fatalf("expected 0 posts in research after wp site empty, got %d", got)
	}
	if _, stillExists := panel.GetNetworkSite("research"); !stillExists {
		t.Fatalf("expected NetworkSite research to remain registered after wp site empty")
	}

	// Remove user from sub-site -> `SwitchToBlog` denies access again
	if err := panel.RemoveUserFromNetworkSite(ctx, superPr, subMember.ID, "research"); err != nil {
		t.Fatalf("RemoveUserFromNetworkSite: %v", err)
	}
	if _, _, err := panel.SwitchToBlog(sanjayPr, "research"); !errors.Is(err, admin.ErrForbidden) {
		t.Fatalf("expected ErrForbidden after RemoveUserFromNetworkSite, got %v", err)
	}

	// Verify `/admin/my-sites` renders `200 OK` under strict CSP
	mySitesRec := httptest.NewRecorder()
	panel.ServeHTTP(mySitesRec, httptest.NewRequest(http.MethodGet, "/admin/my-sites", nil))
	if mySitesRec.Code != http.StatusOK || !strings.Contains(mySitesRec.Body.String(), "My Sites") {
		t.Fatalf("expected 200 on /admin/my-sites, got %d", mySitesRec.Code)
	}
}
