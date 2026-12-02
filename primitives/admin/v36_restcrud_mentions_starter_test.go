package admin_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/admin"
)

func TestV36RESTUsersTaxonomiesMentionsXMLRPCAndStarterContent(t *testing.T) {
	ctx := context.Background()
	superPr := &admin.Principal{
		ID:           "u_v36_super",
		Name:         "Leslie Lamport",
		Email:        "lamport@rawgo.dev",
		Roles:        []string{"administrator"},
		IsSuperAdmin: true,
	}

	panel, err := admin.New(admin.Config{
		Prefix:     "/admin",
		BrandTitle: "Paxos Journal",
		SiteURL:    "https://paxos.rawgo.dev",
		DataDir:    t.TempDir(),
		CSRFSecret: []byte("v36-restcrud-mentions-starter-secret"),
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
		SiteURL: "https://paxos.rawgo.dev",
	})

	adminAcct, err := panel.CreateUser(ctx, superPr, admin.UserInput{
		Username:    "llamport",
		Email:       "lamport@rawgo.dev",
		DisplayName: "Leslie Lamport",
		Password:    "LogicalClocks1978!",
		Roles:       []string{"administrator"},
	})
	if err != nil {
		t.Fatalf("CreateUser llamport: %v", err)
	}
	appPW, _, err := panel.MintApplicationPasswordForUser(ctx, superPr, adminAcct.ID, "V36 REST & XML-RPC Client")
	if err != nil {
		t.Fatalf("MintApplicationPasswordForUser: %v", err)
	}
	basicHeader := "Basic " + base64.StdEncoding.EncodeToString([]byte("llamport:"+appPW))

	restJSON := func(method, path string, body any, anon bool) *httptest.ResponseRecorder {
		t.Helper()
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		req := httptest.NewRequest(method, "https://paxos.rawgo.dev/wp-json"+path, bytes.NewReader(raw))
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
	// Suite 1: Users & Custom Taxonomies Full REST CRUD + Capabilities
	// + `wp term`, `wp role`, and `wp cap` CLI
	// =========================================================================

	// 1a. `POST /wp/v2/users` creates user with capabilities & extra_capabilities maps
	createUserRec := restJSON(http.MethodPost, "/wp/v2/users", map[string]any{
		"username":    "nancylynch",
		"email":       "lynch@distributed.edu",
		"name":        "Nancy Lynch",
		"first_name":  "Nancy",
		"last_name":   "Lynch",
		"password":    "Impossibility1985!",
		"description": "Distributed algorithms pioneer.",
		"roles":       []string{"author"},
	}, false)
	if createUserRec.Code != http.StatusCreated {
		t.Fatalf("POST /wp/v2/users expected 201, got %d %s", createUserRec.Code, createUserRec.Body.String())
	}
	var createdUserMap map[string]any
	if err := json.Unmarshal(createUserRec.Body.Bytes(), &createdUserMap); err != nil {
		t.Fatalf("decode created user: %v", err)
	}
	lynchID := createdUserMap["id"].(string)
	capsMap, _ := createdUserMap["capabilities"].(map[string]any)
	if capsMap["edit_posts"] != true || capsMap["publish_posts"] != true {
		t.Fatalf("expected author capabilities in created user response, got %+v", createdUserMap["capabilities"])
	}

	// Author a post as `nancylynch` so we can verify reassignment on `DELETE /wp/v2/users/{id}`
	lynchPr := &admin.Principal{ID: lynchID, Name: "Nancy Lynch", Email: "lynch@distributed.edu", Roles: []string{"author"}}
	authoredPost, err := panel.SaveContent(ctx, lynchPr, "post", "", admin.ContentInput{
		Title:  "FLP Impossibility Proof",
		Slug:   "flp-impossibility-proof",
		Status: admin.StatusPublished,
		Blocks: []admin.ContentBlock{{Type: "paragraph", Text: "Asynchronous consensus with one faulty process."}},
	})
	if err != nil {
		t.Fatalf("SaveContent authoredPost: %v", err)
	}

	// 1b. `GET /wp/v2/users?roles=author&context=edit` & `PATCH /wp/v2/users/{id}`
	listAuthorsRec := restJSON(http.MethodGet, "/wp/v2/users?roles=author&context=edit", nil, false)
	if listAuthorsRec.Code != http.StatusOK || !strings.Contains(listAuthorsRec.Body.String(), "nancylynch") {
		t.Fatalf("GET /wp/v2/users?roles=author&context=edit failed: %d %s", listAuthorsRec.Code, listAuthorsRec.Body.String())
	}
	patchUserRec := restJSON(http.MethodPatch, "/wp/v2/users/"+lynchID, map[string]any{
		"description": "Author of Distributed Algorithms.",
		"roles":       []string{"editor"},
	}, false)
	if patchUserRec.Code != http.StatusOK || !strings.Contains(patchUserRec.Body.String(), `"editor"`) {
		t.Fatalf("PATCH /wp/v2/users/%s failed: %d %s", lynchID, patchUserRec.Code, patchUserRec.Body.String())
	}

	// 1c. `DELETE /wp/v2/users/{id}` enforces `force=true` and `reassign=<valid_user_id>`
	if noForce := restJSON(http.MethodDelete, "/wp/v2/users/"+lynchID, nil, false); noForce.Code != http.StatusBadRequest || !strings.Contains(noForce.Body.String(), "rest_trash_not_supported") {
		t.Fatalf("expected 400 rest_trash_not_supported without force=true, got %d %s", noForce.Code, noForce.Body.String())
	}
	if noReassign := restJSON(http.MethodDelete, "/wp/v2/users/"+lynchID+"?force=true", nil, false); noReassign.Code != http.StatusBadRequest || !strings.Contains(noReassign.Body.String(), "rest_missing_callback_param") {
		t.Fatalf("expected 400 rest_missing_callback_param without reassign, got %d %s", noReassign.Code, noReassign.Body.String())
	}
	if badReassign := restJSON(http.MethodDelete, "/wp/v2/users/"+lynchID+"?force=true&reassign=ghost_user", nil, false); badReassign.Code != http.StatusBadRequest || !strings.Contains(badReassign.Body.String(), "rest_user_invalid_reassign") {
		t.Fatalf("expected 400 rest_user_invalid_reassign, got %d %s", badReassign.Code, badReassign.Body.String())
	}
	delOK := restJSON(http.MethodDelete, "/wp/v2/users/"+lynchID+"?force=true&reassign="+adminAcct.ID, nil, false)
	if delOK.Code != http.StatusOK || !strings.Contains(delOK.Body.String(), `"deleted":true`) {
		t.Fatalf("DELETE /wp/v2/users/%s with valid reassign failed: %d %s", lynchID, delOK.Code, delOK.Body.String())
	}
	reassignedPost, _, err := panel.GetContent("", "post", authoredPost.ID)
	if err != nil || reassignedPost.AuthorID != adminAcct.ID {
		t.Fatalf("expected post reassigned to %s, got %s (err=%v)", adminAcct.ID, reassignedPost.AuthorID, err)
	}

	// 1d. Custom Taxonomy REST Discovery + Term CRUD + `wp term` / `wp role` / `wp cap` CLI
	if err := panel.RegisterTaxonomy(admin.TaxonomySpec{
		Slug:          "research-area",
		RewriteSlug:   "research-areas",
		Title:         "Research Areas",
		SingularTitle: "Research Area",
		Hierarchical:  true,
		ObjectTypes:   []string{"post"},
	}); err != nil {
		t.Fatalf("RegisterTaxonomy: %v", err)
	}
	taxEditRec := restJSON(http.MethodGet, "/wp/v2/taxonomies/research-area?context=edit", nil, false)
	if taxEditRec.Code != http.StatusOK || !strings.Contains(taxEditRec.Body.String(), `"manage_terms"`) || !strings.Contains(taxEditRec.Body.String(), `"research-areas"`) {
		t.Fatalf("GET /wp/v2/taxonomies/research-area?context=edit failed: %d %s", taxEditRec.Code, taxEditRec.Body.String())
	}
	createTermRec := restJSON(http.MethodPost, "/wp/v2/research-areas", map[string]any{
		"name":        "State Machine Replication",
		"slug":        "smr",
		"description": "Linearizable replicated logs.",
	}, false)
	if createTermRec.Code != http.StatusCreated {
		t.Fatalf("POST /wp/v2/research-areas failed: %d %s", createTermRec.Code, createTermRec.Body.String())
	}

	var cliOut, cliErr bytes.Buffer
	if code := panel.RunCLI(ctx, superPr, []string{"term", "create", "research-area", "Byzantine Agreement", "--slug=bft", "--porcelain"}, &cliOut, &cliErr); code != 0 {
		t.Fatalf("wp term create failed (%d): %s", code, cliErr.String())
	}
	bftTermID := strings.TrimSpace(cliOut.String())
	cliOut.Reset()
	if code := panel.RunCLI(ctx, superPr, []string{"term", "list", "research-area", "--format=count"}, &cliOut, &cliErr); code != 0 || strings.TrimSpace(cliOut.String()) != "2" {
		t.Fatalf("expected 2 terms in research-area, got %q (err=%s)", cliOut.String(), cliErr.String())
	}
	if code := panel.RunCLI(ctx, superPr, []string{"term", "delete", "research-area", bftTermID}, &cliOut, &cliErr); code != 0 {
		t.Fatalf("wp term delete failed: %s", cliErr.String())
	}

	cliOut.Reset()
	if code := panel.RunCLI(ctx, superPr, []string{"role", "create", "copy-desk", "Copy Desk Reviewer", "--clone=contributor"}, &cliOut, &cliErr); code != 0 {
		t.Fatalf("wp role create failed: %s", cliErr.String())
	}
	if code := panel.RunCLI(ctx, superPr, []string{"cap", "add", "copy-desk", "moderate_comments", "edit_others_posts"}, &cliOut, &cliErr); code != 0 {
		t.Fatalf("wp cap add failed: %s", cliErr.String())
	}
	cliOut.Reset()
	if code := panel.RunCLI(ctx, superPr, []string{"cap", "list", "copy-desk", "--format=json"}, &cliOut, &cliErr); code != 0 || !strings.Contains(cliOut.String(), "moderate_comments") {
		t.Fatalf("wp cap list missing added capability: %s", cliOut.String())
	}
	if code := panel.RunCLI(ctx, superPr, []string{"cap", "remove", "copy-desk", "moderate_comments"}, &cliOut, &cliErr); code != 0 {
		t.Fatalf("wp cap remove failed: %s", cliErr.String())
	}
	if code := panel.RunCLI(ctx, superPr, []string{"role", "delete", "copy-desk"}, &cliOut, &cliErr); code != 0 {
		t.Fatalf("wp role delete failed: %s", cliErr.String())
	}

	// =========================================================================
	// Suite 2: XML-RPC Disabled-by-Default Publishing Gate, `system.multicall`
	// Shield, SSRF-Safe W3C Webmentions & `/admin/discussion-mentions`
	// =========================================================================

	postXMLRPC := func(xmlBody string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "https://paxos.rawgo.dev/xmlrpc.php", strings.NewReader(xmlBody))
		req.Header.Set("Content-Type", "text/xml")
		req.Header.Set("X-Anon", "1")
		rec := httptest.NewRecorder()
		pubSite.ServeHTTP(rec, req)
		return rec
	}

	// 2a. `system.multicall` is permanently blocked (`faultCode 403`)
	multicallRec := postXMLRPC(`<?xml version="1.0"?><methodCall><methodName>system.multicall</methodName><params></params></methodCall>`)
	if !strings.Contains(multicallRec.Body.String(), "<int>403</int>") {
		t.Fatalf("expected faultCode 403 on system.multicall, got %s", multicallRec.Body.String())
	}

	// 2b. `wp.newPost` is disabled by default (`faultCode 405`)
	newPostXML := func(pw string) string {
		return `<?xml version="1.0"?><methodCall><methodName>wp.newPost</methodName><params>` +
			`<param><value><int>1</int></value></param>` +
			`<param><value><string>llamport</string></value></param>` +
			`<param><value><string>` + pw + `</string></value></param>` +
			`<param><value><struct>` +
			`<member><name>post_title</name><value><string>Part-Time Parliament via XML-RPC</string></value></member>` +
			`<member><name>post_status</name><value><string>publish</string></value></member>` +
			`<member><name>post_content</name><value><string>&lt;p&gt;Synod decree consensus.&lt;/p&gt;</string></value></member>` +
			`</struct></value></param></params></methodCall>`
	}
	if defBlocked := postXMLRPC(newPostXML(appPW)); !strings.Contains(defBlocked.Body.String(), "<int>405</int>") {
		t.Fatalf("expected XML-RPC publishing disabled by default (fault 405), got %s", defBlocked.Body.String())
	}

	// Enable XML-RPC publishing: primary password still rejected (`403`), scoped Application Password succeeds!
	pol := panel.GetMentionAndXMLRPCPolicy("")
	pol.EnableXMLRPCPublishing = true
	if _, err := panel.SaveMentionAndXMLRPCPolicy(ctx, superPr, pol); err != nil {
		t.Fatalf("SaveMentionAndXMLRPCPolicy: %v", err)
	}
	if primaryPWRejected := postXMLRPC(newPostXML("LogicalClocks1978!")); !strings.Contains(primaryPWRejected.Body.String(), "<int>403</int>") {
		t.Fatalf("expected primary user password rejected over XML-RPC (App Password required), got %s", primaryPWRejected.Body.String())
	}
	xmlCreatedRec := postXMLRPC(newPostXML(appPW))
	if !strings.Contains(xmlCreatedRec.Body.String(), "cnt_") {
		t.Fatalf("expected wp.newPost with Application Password to return cnt_* ID, got %s", xmlCreatedRec.Body.String())
	}

	// 2c. SSRF loopback/private/cloud-metadata IP blocking on Pingback AND W3C Webmention
	ssrfPing := postXMLRPC(`<?xml version="1.0"?><methodCall><methodName>pingback.ping</methodName><params>` +
		`<param><value><string>http://169.254.169.254/latest/meta-data/</string></value></param>` +
		`<param><value><string>https://paxos.rawgo.dev/posts/flp-impossibility-proof</string></value></param></params></methodCall>`)
	if !strings.Contains(ssrfPing.Body.String(), "<int>16</int>") {
		t.Fatalf("expected SSRF cloud-metadata pingback blocked with faultCode 16, got %s", ssrfPing.Body.String())
	}

	for _, badSrc := range []string{"http://127.0.0.1:9000/secret", "http://10.0.0.8/admin", "http://localhost/internal"} {
		wmBad := restJSON(http.MethodPost, "/webmention/1.0/endpoint", map[string]string{
			"source": badSrc,
			"target": "https://paxos.rawgo.dev/posts/flp-impossibility-proof",
		}, true)
		if wmBad.Code != http.StatusBadRequest || !strings.Contains(wmBad.Body.String(), "invalid_source") {
			t.Fatalf("expected SSRF source %s blocked on Webmention endpoint, got %d %s", badSrc, wmBad.Code, wmBad.Body.String())
		}
	}

	// 2d. Single post Webmention `Link` header + verified W3C Webmention create (`202`) & idempotent update (`200`)
	singlePostReq := httptest.NewRequest(http.MethodGet, "https://paxos.rawgo.dev/posts/flp-impossibility-proof", nil)
	singlePostReq.Header.Set("X-Anon", "1")
	singlePostRec := httptest.NewRecorder()
	pubSite.ServeHTTP(singlePostRec, singlePostReq)
	if !strings.Contains(strings.Join(singlePostRec.Header().Values("Link"), ", "), `rel="webmention"`) ||
		!strings.Contains(singlePostRec.Body.String(), `rel="webmention"`) {
		t.Fatalf("expected W3C Webmention Link header and <link rel=\"webmention\"> on single post")
	}

	excerptText := "Initial citation of FLP impossibility."
	panel.SetWebmentionSourceVerifier(func(_ context.Context, sourceURL, targetURL string) (string, string, bool, error) {
		return "MIT Systems Reading Group", excerptText, strings.Contains(targetURL, "flp-impossibility-proof") && strings.HasPrefix(sourceURL, "https://"), nil
	})
	wmCreateRec := restJSON(http.MethodPost, "/webmention/1.0/endpoint", map[string]string{
		"source": "https://systems-club.example.edu/notes/flp",
		"target": "https://paxos.rawgo.dev/posts/flp-impossibility-proof",
	}, true)
	if wmCreateRec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted on initial Webmention, got %d %s", wmCreateRec.Code, wmCreateRec.Body.String())
	}
	excerptText = "Updated citation with TLA+ specification link."
	wmUpdateRec := restJSON(http.MethodPost, "/webmention/1.0/endpoint", map[string]string{
		"source": "https://systems-club.example.edu/notes/flp",
		"target": "https://paxos.rawgo.dev/posts/flp-impossibility-proof",
	}, true)
	if wmUpdateRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on Webmention in-place update, got %d %s", wmUpdateRec.Code, wmUpdateRec.Body.String())
	}
	if mentions := panel.ListInboundMentions(""); len(mentions) != 1 || !strings.Contains(mentions[0].Body, "TLA+") {
		t.Fatalf("expected 1 deduplicated updated Webmention, got %+v", mentions)
	}

	mentionsScreenRec := httptest.NewRecorder()
	panel.ServeHTTP(mentionsScreenRec, httptest.NewRequest(http.MethodGet, "/admin/discussion-mentions", nil))
	if mentionsScreenRec.Code != http.StatusOK || !strings.Contains(mentionsScreenRec.Body.String(), "rg-v36-gate-card") || strings.Contains(mentionsScreenRec.Body.String(), `style="`) {
		t.Fatalf("GET /admin/discussion-mentions failed or violated strict CSP: code=%d", mentionsScreenRec.Code)
	}

	// =========================================================================
	// Suite 3: Customizer Changeset UUID Previews, Global Styles Variations REST,
	// Starter Content Packs & Strict-CSP `/admin/starter-content`
	// =========================================================================

	if err := panel.RegisterThemeStyleVariation(admin.ThemeStyleVariationSpec{
		Slug:        "brutalist-paper",
		Title:       "Brutalist Paper",
		Description: "High-contrast monochrome editorial preset.",
		Styles:      map[string]any{"color": map[string]any{"background": "#ffffff", "text": "#000000"}},
	}); err != nil {
		t.Fatalf("RegisterThemeStyleVariation: %v", err)
	}
	activeTheme := panel.ActiveThemeForTenant("")
	varsRec := restJSON(http.MethodGet, "/wp/v2/global-styles/themes/"+activeTheme.ID+"/variations", nil, false)
	if varsRec.Code != http.StatusOK || !strings.Contains(varsRec.Body.String(), "brutalist-paper") || !strings.Contains(varsRec.Body.String(), "warm-parchment") {
		t.Fatalf("GET global-styles variations missing expected presets: %d %s", varsRec.Code, varsRec.Body.String())
	}

	// 3a. Shareable Draft Changeset UUID (`?customize_changeset_uuid=...&cs_sig=...`)
	draftCS, err := panel.SaveCustomizerChangesetUUID(ctx, superPr, admin.CustomizerChangesetUUIDRecord{
		Title:                     "2027 Conference Edition",
		Status:                    "draft",
		AllowUnauthenticatedShare: true,
		SiteTitle:                 "Paxos Journal — 2027 Special Issue",
		PrimaryColor:              "#9a3412",
	})
	if err != nil {
		t.Fatalf("SaveCustomizerChangesetUUID: %v", err)
	}
	csSig := panel.IssueChangesetShareToken("", draftCS.UUID)

	// Live anonymous `/` still shows original title `"Paxos Journal"` (and NOT `"2027 Special Issue"`)
	liveHomeReq := httptest.NewRequest(http.MethodGet, "https://paxos.rawgo.dev/", nil)
	liveHomeReq.Header.Set("X-Anon", "1")
	liveHomeRec := httptest.NewRecorder()
	pubSite.ServeHTTP(liveHomeRec, liveHomeReq)
	if strings.Contains(liveHomeRec.Body.String(), "2027 Special Issue") {
		t.Fatalf("draft changeset must not leak onto live public home page")
	}

	// Unsigned `?customize_changeset_uuid=` for anonymous visitor must NOT expose draft changeset
	unsignedReq := httptest.NewRequest(http.MethodGet, "https://paxos.rawgo.dev/?customize_changeset_uuid="+url.QueryEscape(draftCS.UUID), nil)
	unsignedReq.Header.Set("X-Anon", "1")
	unsignedRec := httptest.NewRecorder()
	pubSite.ServeHTTP(unsignedRec, unsignedReq)
	if strings.Contains(unsignedRec.Body.String(), "2027 Special Issue") {
		t.Fatalf("unsigned anonymous changeset preview must be rejected")
	}

	// Signed `?customize_changeset_uuid=<uuid>&cs_sig=<sig>` renders preview title & external stylesheet color with strict CSP!
	signedURL := "https://paxos.rawgo.dev/?customize_changeset_uuid=" + url.QueryEscape(draftCS.UUID) + "&cs_sig=" + url.QueryEscape(csSig)
	signedReq := httptest.NewRequest(http.MethodGet, signedURL, nil)
	signedReq.Header.Set("X-Anon", "1")
	signedRec := httptest.NewRecorder()
	pubSite.ServeHTTP(signedRec, signedReq)
	if signedRec.Code != http.StatusOK || !strings.Contains(signedRec.Body.String(), "2027 Special Issue") || strings.Contains(signedRec.Body.String(), `style="`) {
		t.Fatalf("signed changeset preview failed or violated strict CSP: %d", signedRec.Code)
	}
	cssReq := httptest.NewRequest(http.MethodGet, "https://paxos.rawgo.dev/assets/theme.css?theme="+activeTheme.ID+"&customize_changeset_uuid="+url.QueryEscape(draftCS.UUID)+"&cs_sig="+url.QueryEscape(csSig), nil)
	cssReq.Header.Set("X-Anon", "1")
	cssRec := httptest.NewRecorder()
	pubSite.ServeHTTP(cssRec, cssReq)
	if cssRec.Code != http.StatusOK || !strings.Contains(cssRec.Body.String(), "#9a3412") {
		t.Fatalf("expected changeset preview theme.css to include #9a3412, got %d %s", cssRec.Code, cssRec.Body.String())
	}

	// 3b. Scheduled `future` changeset with past `PublishAt` auto-publishes on next public evaluation
	pastTime := time.Now().UTC().Add(-2 * time.Minute)
	if _, err := panel.SaveCustomizerChangesetUUID(ctx, superPr, admin.CustomizerChangesetUUIDRecord{
		Title:     "Scheduled Masthead Update",
		Status:    "future",
		PublishAt: &pastTime,
		Tagline:   "Linearizable Publishing Since 1998",
	}); err != nil {
		t.Fatalf("SaveCustomizerChangesetUUID future: %v", err)
	}
	afterSchedReq := httptest.NewRequest(http.MethodGet, "https://paxos.rawgo.dev/", nil)
	afterSchedReq.Header.Set("X-Anon", "1")
	afterSchedRec := httptest.NewRecorder()
	pubSite.ServeHTTP(afterSchedRec, afterSchedReq)
	if !strings.Contains(afterSchedRec.Body.String(), "Linearizable Publishing Since 1998") {
		t.Fatalf("expected scheduled changeset tagline to auto-publish onto live home page")
	}

	// 3c. Starter Content Pack dry-run, idempotent apply (`wp starter-content`), and strict-CSP `/admin/starter-content`
	drySC, err := panel.ApplyStarterContentPack(ctx, superPr, "company-handbook", true)
	if err != nil || !drySC.DryRun || drySC.PagesCreated != 3 {
		t.Fatalf("ApplyStarterContentPack dry-run failed: err=%v rep=%+v", err, drySC)
	}
	cliOut.Reset()
	if code := panel.RunCLI(ctx, superPr, []string{"starter-content", "apply", "company-handbook", "--format=json"}, &cliOut, &cliErr); code != 0 {
		t.Fatalf("wp starter-content apply failed: %s", cliErr.String())
	}
	secondSC, err := panel.ApplyStarterContentPack(ctx, superPr, "company-handbook", false)
	if err != nil || secondSC.PagesCreated != 0 || secondSC.SkippedExists < 3 {
		t.Fatalf("expected second ApplyStarterContentPack to skip existing items idempotently, got %+v (err=%v)", secondSC, err)
	}

	scScreenRec := httptest.NewRecorder()
	panel.ServeHTTP(scScreenRec, httptest.NewRequest(http.MethodGet, "/admin/starter-content", nil))
	scHTML := scScreenRec.Body.String()
	if scScreenRec.Code != http.StatusOK || !strings.Contains(scHTML, "rg-v36-choice-card") || !strings.Contains(scHTML, "rg-v36-changeset-card") || strings.Contains(scHTML, `style="`) {
		t.Fatalf("GET /admin/starter-content failed or violated strict CSP: code=%d", scScreenRec.Code)
	}
}
