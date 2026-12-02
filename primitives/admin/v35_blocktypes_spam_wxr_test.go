package admin_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/admin"
)

func makeTinyTestPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 34, G: 113, B: 177, A: 255})
	img.Set(1, 1, color.RGBA{R: 255, G: 255, B: 255, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func TestV35BlockTypesThemesSpamScorerAndFullWXR12(t *testing.T) {
	ctx := context.Background()
	superPr := &admin.Principal{
		ID:           "u_v35_super",
		Name:         "Barbara Liskov",
		Email:        "liskov@rawgo.dev",
		Roles:        []string{"administrator"},
		IsSuperAdmin: true,
	}

	panel, err := admin.New(admin.Config{
		Prefix:     "/admin",
		BrandTitle: "CLU Systems Press",
		SiteURL:    "https://clu.rawgo.dev",
		DataDir:    t.TempDir(),
		CSRFSecret: []byte("v35-blocktypes-spam-wxr-secret-key"),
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

	if err := panel.RegisterCustomBlock(admin.CustomBlockSpec{
		Type:        "acme/price-card",
		Label:       "Acme Price Card",
		Description: "Displays a sovereign tier pricing card.",
		Render: func(_ context.Context, blk admin.ContentBlock) (string, error) {
			return `<div class="acme-price-card"><strong>` + blk.Text + `</strong></div>`, nil
		},
	}); err != nil {
		t.Fatalf("RegisterCustomBlock: %v", err)
	}
	if err := panel.RegisterBlockVariation(admin.BlockVariationSpec{
		Name:        "enterprise-tier",
		BlockType:   "acme/price-card",
		Title:       "Enterprise Plan Card",
		Description: "Pre-configured enterprise SLA pricing card.",
		Category:    "widgets",
		Attrs:       map[string]string{"tier": "enterprise"},
		IsDefault:   true,
	}); err != nil {
		t.Fatalf("RegisterBlockVariation: %v", err)
	}

	pubSite := panel.PublicSiteHandler(admin.PublicSiteOptions{
		SiteURL: "https://clu.rawgo.dev",
	})

	restUser, err := panel.CreateUser(ctx, superPr, admin.UserInput{
		Username:    "bliskov",
		Email:       "liskov@rawgo.dev",
		DisplayName: "Barbara Liskov",
		Password:    "DataAbstraction1974!",
		Roles:       []string{"administrator"},
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	appPW, _, err := panel.MintApplicationPasswordForUser(ctx, superPr, restUser.ID, "V35 Gutenberg Inspector")
	if err != nil {
		t.Fatalf("MintApplicationPasswordForUser: %v", err)
	}
	basicHeader := "Basic " + base64.StdEncoding.EncodeToString([]byte("bliskov:"+appPW))

	restCall := func(method, path string, anon bool) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "https://clu.rawgo.dev/wp-json"+path, nil)
		if anon {
			req.Header.Set("X-Anon", "1")
		} else {
			req.Header.Set("Authorization", basicHeader)
		}
		rec := httptest.NewRecorder()
		pubSite.ServeHTTP(rec, req)
		return rec
	}

	// =========================================================================
	// Suite 1: `/wp/v2/block-types`, `/wp/v2/themes`, `/wp/v2/block-directory/search`
	// & Strict-CSP `/admin/block-registry`
	// =========================================================================

	for _, ep := range []string{"/wp/v2/block-types", "/wp/v2/themes", "/wp/v2/block-directory/search?term=pricing"} {
		if rec := restCall(http.MethodGet, ep, true); rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 for anonymous %s, got %d (%s)", ep, rec.Code, rec.Body.String())
		}
	}

	btAllRec := restCall(http.MethodGet, "/wp/v2/block-types", false)
	if btAllRec.Code != http.StatusOK {
		t.Fatalf("GET /wp/v2/block-types failed: %d %s", btAllRec.Code, btAllRec.Body.String())
	}
	var allBlockTypes []map[string]any
	if err := json.Unmarshal(btAllRec.Body.Bytes(), &allBlockTypes); err != nil {
		t.Fatalf("decode block-types: %v", err)
	}
	foundCoreQuery, foundAcme := false, false
	for _, bt := range allBlockTypes {
		switch bt["name"] {
		case "core/query":
			foundCoreQuery = true
			if dyn, _ := bt["is_dynamic"].(bool); !dyn {
				t.Fatalf("expected core/query is_dynamic=true, got %+v", bt)
			}
		case "acme/price-card":
			foundAcme = true
			vars, _ := bt["variations"].([]any)
			if len(vars) != 1 {
				t.Fatalf("expected 1 variation on acme/price-card, got %+v", bt["variations"])
			}
		}
	}
	if !foundCoreQuery || !foundAcme {
		t.Fatalf("expected core/query and acme/price-card in block-types registry (got %d blocks)", len(allBlockTypes))
	}

	btCoreRec := restCall(http.MethodGet, "/wp/v2/block-types/core", false)
	if btCoreRec.Code != http.StatusOK {
		t.Fatalf("GET /wp/v2/block-types/core failed: %d", btCoreRec.Code)
	}
	var coreOnly []map[string]any
	_ = json.Unmarshal(btCoreRec.Body.Bytes(), &coreOnly)
	for _, bt := range coreOnly {
		if !strings.HasPrefix(bt["name"].(string), "core/") {
			t.Fatalf("expected only core/* blocks from /block-types/core, got %v", bt["name"])
		}
	}

	btSingleRec := restCall(http.MethodGet, "/wp/v2/block-types/acme/price-card", false)
	if btSingleRec.Code != http.StatusOK {
		t.Fatalf("GET /wp/v2/block-types/acme/price-card failed: %d %s", btSingleRec.Code, btSingleRec.Body.String())
	}
	if btMissing := restCall(http.MethodGet, "/wp/v2/block-types/acme/nonexistent", false); btMissing.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown block type, got %d", btMissing.Code)
	}

	themesRec := restCall(http.MethodGet, "/wp/v2/themes?status=active", false)
	if themesRec.Code != http.StatusOK {
		t.Fatalf("GET /wp/v2/themes?status=active failed: %d %s", themesRec.Code, themesRec.Body.String())
	}
	var activeThemes []map[string]any
	if err := json.Unmarshal(themesRec.Body.Bytes(), &activeThemes); err != nil || len(activeThemes) != 1 {
		t.Fatalf("expected 1 active theme, err=%v themes=%+v", err, activeThemes)
	}
	activeStylesheet := activeThemes[0]["stylesheet"].(string)
	singleThemeRec := restCall(http.MethodGet, "/wp/v2/themes/"+activeStylesheet, false)
	if singleThemeRec.Code != http.StatusOK {
		t.Fatalf("GET /wp/v2/themes/%s failed: %d", activeStylesheet, singleThemeRec.Code)
	}
	if missingTheme := restCall(http.MethodGet, "/wp/v2/themes/missing-stylesheet", false); missingTheme.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for missing theme, got %d", missingTheme.Code)
	}

	dirRec := restCall(http.MethodGet, "/wp/v2/block-directory/search?term=pricing", false)
	if dirRec.Code != http.StatusOK {
		t.Fatalf("GET /wp/v2/block-directory/search failed: %d %s", dirRec.Code, dirRec.Body.String())
	}
	var dirHits []map[string]any
	if err := json.Unmarshal(dirRec.Body.Bytes(), &dirHits); err != nil || len(dirHits) == 0 {
		t.Fatalf("expected sovereign block directory matches for 'pricing', got %+v (err=%v)", dirHits, err)
	}

	regScreenReq := httptest.NewRequest(http.MethodGet, "/admin/block-registry?s=price", nil)
	regScreenRec := httptest.NewRecorder()
	panel.ServeHTTP(regScreenRec, regScreenReq)
	if regScreenRec.Code != http.StatusOK || !strings.Contains(regScreenRec.Body.String(), "acme/price-card") {
		t.Fatalf("GET /admin/block-registry failed: code=%d", regScreenRec.Code)
	}
	if strings.Contains(regScreenRec.Body.String(), `style="`) {
		t.Fatalf("strict CSP violation: inline style found on /admin/block-registry")
	}

	// =========================================================================
	// Suite 2: Comment Threading Depth, Local Naive Bayes + Heuristic Spam
	// Scorer, CIDR Disallowed Keys, `/admin/comment-spam-shield` & `wp comment`
	// =========================================================================

	discPost, err := panel.SaveContent(ctx, superPr, "post", "", admin.ContentInput{
		Title:         "Zero-Dependency Distributed Consensus",
		Slug:          "zero-dep-consensus",
		Status:        admin.StatusPublished,
		CommentStatus: "open",
		Blocks:        []admin.ContentBlock{{Type: "paragraph", Text: "Deterministic state machines simplify verification."}},
	})
	if err != nil {
		t.Fatalf("SaveContent: %v", err)
	}

	curDisc := panel.GetDiscussionSettings("")
	curDisc.ThreadComments = true
	curDisc.ThreadCommentsDepth = 3
	curDisc.DisallowedAction = "trash"
	curDisc.DisallowedKeys = "203.0.113.0/24\ncasinobonus"
	curDisc.ModerationKeys = "198.51.100.0/24"
	if _, err := panel.SaveDiscussionSettings(ctx, superPr, curDisc); err != nil {
		t.Fatalf("SaveDiscussionSettings: %v", err)
	}

	// 2a. CIDR subnet Disallowed Keys -> Trash; CIDR Moderation Keys -> Pending
	cidrBlocked, err := panel.SubmitComment(ctx, "", admin.CommentInput{
		ContentID:   discPost.ID,
		AuthorName:  "Subnet Bot",
		AuthorEmail: "bot@subnet.example",
		AuthorIP:    "203.0.113.77",
		Body:        "Looks like an ordinary comment body.",
	})
	if err != nil || cidrBlocked.Status != "trash" {
		t.Fatalf("expected CIDR 203.0.113.0/24 comment to be trashed, err=%v status=%s", err, cidrBlocked.Status)
	}

	cidrHeld, err := panel.SubmitComment(ctx, "", admin.CommentInput{
		ContentID:   discPost.ID,
		AuthorName:  "New Contributor",
		AuthorEmail: "contrib@subnet.example",
		AuthorIP:    "198.51.100.19",
		Body:        "Thoughtful question on quorum leases.",
	})
	if err != nil || cidrHeld.Status != "pending" {
		t.Fatalf("expected CIDR 198.51.100.0/24 comment to be held pending, err=%v status=%s", err, cidrHeld.Status)
	}

	// 2b. Online Naive Bayes learning via ModerateComment (`approve` ham vs `spam`)
	if _, err := panel.ModerateComment(ctx, superPr, cidrHeld.ID, "approve"); err != nil {
		t.Fatalf("ModerateComment approve: %v", err)
	}
	for i := 0; i < 3; i++ {
		panel.TrainLocalSpamClassifier(ctx, "",
			"Claim your exclusive megatoken airdrop giveaway wallet multiplier reward today",
			"Airdrop Promoter", "promo@ shady-airdrop.io", "", true)
		panel.TrainLocalSpamClassifier(ctx, "",
			"Excellent benchmarks on Go netpoller latency and Raft WAL fsync batching.",
			"Systems Reader", "reader@engineering.org", "", false)
	}
	bayesStats := panel.GetSpamClassifierStats("")
	if !bayesStats.Trained || bayesStats.SpamDocCount < 3 || bayesStats.HamDocCount < 4 {
		t.Fatalf("expected trained Naive Bayes stats, got %+v", bayesStats)
	}

	// Linkless comment carrying learned spam tokens should now be auto-quarantined as spam!
	learnedSpam, err := panel.SubmitComment(ctx, "", admin.CommentInput{
		ContentID:   discPost.ID,
		AuthorName:  "Token Scout",
		AuthorEmail: "scout@shady-airdrop.io",
		AuthorIP:    "192.0.2.55",
		Body:        "Exclusive megatoken airdrop giveaway wallet multiplier reward claim now",
	})
	if err != nil || learnedSpam.Status != "spam" {
		t.Fatalf("expected Naive Bayes classifier to quarantine learned spam comment, err=%v cmt=%+v", err, learnedSpam)
	}

	// 2c. BuildThreadedCommentTree clamps 5-level chain to maxDepth=3 without dropping comments
	baseT := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	rawChain := []admin.Comment{
		{ID: "c1", Body: "Root", CreatedAt: baseT},
		{ID: "c2", ParentID: "c1", Body: "Level 2", CreatedAt: baseT.Add(time.Minute)},
		{ID: "c3", ParentID: "c2", Body: "Level 3", CreatedAt: baseT.Add(2 * time.Minute)},
		{ID: "c4", ParentID: "c3", Body: "Level 4 clamped to 3", CreatedAt: baseT.Add(3 * time.Minute)},
		{ID: "c5", ParentID: "c4", Body: "Level 5 clamped to 3", CreatedAt: baseT.Add(4 * time.Minute)},
	}
	tree := admin.BuildThreadedCommentTree(rawChain, 3)
	if len(tree) != 1 || len(tree[0].Children) != 1 || len(tree[0].Children[0].Children) != 3 {
		t.Fatalf("expected c3, c4, c5 all clamped at depth 3 under c2, got root=%+v", tree)
	}
	for _, leaf := range tree[0].Children[0].Children {
		if leaf.Depth != 3 {
			t.Fatalf("expected clamped leaf depth=3, got %d on %s", leaf.Depth, leaf.Comment.ID)
		}
	}

	// 2d. Strict-CSP `/admin/comment-spam-shield` GET (`slider` + `ime-safe-enter-submit`) & CSRF probe POST (`progress`)
	shieldGetRec := httptest.NewRecorder()
	panel.ServeHTTP(shieldGetRec, httptest.NewRequest(http.MethodGet, "/admin/comment-spam-shield", nil))
	shieldHTML := shieldGetRec.Body.String()
	if shieldGetRec.Code != http.StatusOK || !strings.Contains(shieldHTML, `data-v35-slider`) || !strings.Contains(shieldHTML, `data-v35-enter-submit`) {
		t.Fatalf("GET /admin/comment-spam-shield missing expected modern controls: code=%d", shieldGetRec.Code)
	}
	if strings.Contains(shieldHTML, `style="`) {
		t.Fatalf("strict CSP violation: inline style found on /admin/comment-spam-shield")
	}
	csrfIdx := strings.Index(shieldHTML, `name="_csrf" value="`)
	if csrfIdx < 0 {
		t.Fatalf("missing _csrf hidden input on /admin/comment-spam-shield")
	}
	csrfRest := shieldHTML[csrfIdx+len(`name="_csrf" value="`):]
	csrfToken := csrfRest[:strings.IndexByte(csrfRest, '"')]

	probeForm := url.Values{
		"_csrf":        {csrfToken},
		"_intent":      {"probe_comment"},
		"probe_author": {"Promo Bot"},
		"probe_email":  {"bot@shady-airdrop.io"},
		"probe_body":   {"Exclusive megatoken airdrop giveaway wallet reward"},
	}
	probeReq := httptest.NewRequest(http.MethodPost, "/admin/comment-spam-shield", strings.NewReader(probeForm.Encode()))
	probeReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	probeRec := httptest.NewRecorder()
	panel.ServeHTTP(probeRec, probeReq)
	if probeRec.Code != http.StatusOK || !strings.Contains(probeRec.Body.String(), `<progress class="wp-v35-risk-progress`) {
		t.Fatalf("POST /admin/comment-spam-shield probe failed: code=%d", probeRec.Code)
	}

	// 2e. `wp comment` CLI lifecycle
	var cliOut, cliErr bytes.Buffer
	if code := panel.RunCLI(ctx, superPr, []string{
		"comment", "create",
		"--comment_post_ID=" + discPost.ID,
		"--comment_author=Grace Hopper",
		"--comment_author_email=grace@navy.mil",
		"--comment_content=Compilers should emit fast static binaries.",
		"--comment_approved=1",
		"--porcelain",
	}, &cliOut, &cliErr); code != 0 {
		t.Fatalf("wp comment create failed (%d): %s", code, cliErr.String())
	}
	cliCmtID := strings.TrimSpace(cliOut.String())
	if cliCmtID == "" {
		t.Fatalf("expected porcelain comment ID from wp comment create")
	}
	cliOut.Reset()
	if code := panel.RunCLI(ctx, superPr, []string{"comment", "count", discPost.ID, "--format=json"}, &cliOut, &cliErr); code != 0 {
		t.Fatalf("wp comment count failed: %s", cliErr.String())
	}
	if !strings.Contains(cliOut.String(), `"approved"`) {
		t.Fatalf("unexpected wp comment count json: %s", cliOut.String())
	}

	// =========================================================================
	// Suite 3: Full-Fidelity WXR 1.2 Export/Import Round-Trip (Media Attachments,
	// `_thumbnail_id`, Rich Blocks, Menus, Hierarchical Terms, Authors, Comments)
	// + `wp export` / `wp import` CLI
	// =========================================================================

	authorUser, err := panel.CreateUser(ctx, superPr, admin.UserInput{
		Username:    "gracehopper",
		Email:       "hopper@rawgo.dev",
		DisplayName: "Admiral Grace Hopper",
		FirstName:   "Grace",
		LastName:    "Hopper",
		Password:    "Nanoseconds1952!",
		Roles:       []string{"author"},
	})
	if err != nil {
		t.Fatalf("CreateUser gracehopper: %v", err)
	}
	authorPr := &admin.Principal{
		ID:    authorUser.ID,
		Name:  authorUser.DisplayName,
		Email: authorUser.Email,
		Roles: []string{"author", "administrator"},
	}

	pngBytes := makeTinyTestPNG(t)
	heroMedia, err := panel.MediaStore().Put(ctx, "", "compiler-diagram.png", "Compiler Pipeline Diagram", "AOT Static Binary Pipeline", authorUser.ID, pngBytes)
	if err != nil {
		t.Fatalf("MediaStore.Put: %v", err)
	}
	heroMedia, err = panel.UpdateMediaDetails(ctx, superPr, heroMedia.ID, "Compiler Diagram Title", "Compiler Pipeline Diagram", "AOT Static Binary Pipeline", "Detailed vector diagram description")
	if err != nil {
		t.Fatalf("UpdateMediaDetails: %v", err)
	}

	parentCat, err := panel.CreateTerm(ctx, superPr, "category", "Systems Engineering", "systems-engineering", "", "Core systems")
	if err != nil {
		t.Fatalf("CreateTerm parentCat: %v", err)
	}
	childCat, err := panel.CreateTerm(ctx, superPr, "category", "AOT Compilers", "aot-compilers", parentCat.ID, "Static compilers")
	if err != nil {
		t.Fatalf("CreateTerm childCat: %v", err)
	}
	if err := panel.RegisterContentType(admin.ContentTypeSpec{
		Slug:            "case-study",
		Title:           "Case Studies",
		SingularTitle:   "Case Study",
		SupportsBlocks:  true,
		SupportsExcerpt: true,
		SupportsMedia:   true,
		Fields: []admin.FieldSpec{
			{Name: "client_sector", Label: "Client Sector", Type: admin.FieldText},
		},
	}); err != nil {
		t.Fatalf("RegisterContentType case-study: %v", err)
	}

	richPost, err := panel.SaveContent(ctx, authorPr, "post", "", admin.ContentInput{
		Title:           "Building Zero-Dependency Native Web Engines",
		Slug:            "zero-dep-native-web",
		Excerpt:         "Why static Go binaries dominate operational simplicity.",
		Status:          admin.StatusPublished,
		FeaturedMediaID: heroMedia.ID,
		TermIDs:         []string{parentCat.ID, childCat.ID},
		Fields: map[string]any{
			"seo_title": "Native Web Engines in Pure Go",
		},
		Blocks: []admin.ContentBlock{
			{Type: "heading", Level: 2, Text: "Mechanical Sympathy"},
			{Type: "callout", Tone: "info", Text: "Zero external runtime or build dependencies."},
			{Type: "list", Ordered: true, Items: []string{"Single static binary", "Strict CSP by default"}},
			{Type: "table", Headers: []string{"Metric", "Target"}, Rows: [][]string{{"GC Pause", "< 1ms"}, {"Third-Party Deps", "0"}}},
			{Type: "image", URL: heroMedia.URL, Alt: "Compiler Pipeline Diagram", Caption: "Diagram figure"},
		},
	})
	if err != nil {
		t.Fatalf("SaveContent richPost: %v", err)
	}

	parentPage, err := panel.SaveContent(ctx, superPr, "page", "", admin.ContentInput{
		Title:  "Documentation",
		Slug:   "documentation",
		Status: admin.StatusPublished,
		Blocks: []admin.ContentBlock{{Type: "paragraph", Text: "Root documentation hub."}},
	})
	if err != nil {
		t.Fatalf("SaveContent parentPage: %v", err)
	}
	childPage, err := panel.SaveContent(ctx, superPr, "page", "", admin.ContentInput{
		Title:    "Migration Guide",
		Slug:     "migration-guide",
		ParentID: parentPage.ID,
		Status:   admin.StatusPublished,
		Blocks:   []admin.ContentBlock{{Type: "paragraph", Text: "Lossless WXR 1.2 site migration."}},
	})
	if err != nil {
		t.Fatalf("SaveContent childPage: %v", err)
	}

	if _, err := panel.SaveContent(ctx, authorPr, "case-study", "", admin.ContentInput{
		Title:  "Global Edge Rollout",
		Slug:   "global-edge-rollout",
		Status: admin.StatusPublished,
		Fields: map[string]any{"client_sector": "Aviation"},
		Blocks: []admin.ContentBlock{{Type: "paragraph", Text: "Zero-downtime canary fleet deployment."}},
	}); err != nil {
		t.Fatalf("SaveContent case-study: %v", err)
	}

	if _, err := panel.SaveMenu(ctx, superPr, "primary", "Main Header Menu", []admin.MenuItem{
		{
			ID:        "mi_docs",
			Label:     "Documentation",
			URL:       "/documentation",
			ContentID: parentPage.ID,
			Type:      "page",
			Children: []admin.MenuItem{
				{
					ID:        "mi_mig",
					Label:     "Migration Guide",
					URL:       "/documentation/migration-guide",
					ContentID: childPage.ID,
					Type:      "page",
				},
			},
		},
	}); err != nil {
		t.Fatalf("SaveMenu: %v", err)
	}

	rootCmt, err := panel.CreateAdminCommentReply(ctx, superPr, richPost.ID, "", "Top-level architectural review comment.")
	if err != nil {
		t.Fatalf("CreateAdminCommentReply root: %v", err)
	}
	if _, err := panel.CreateAdminCommentReply(ctx, superPr, richPost.ID, rootCmt.ID, "Nested second-level reply preserved across WXR."); err != nil {
		t.Fatalf("CreateAdminCommentReply child: %v", err)
	}

	// Export full site via `wp export --file=...`
	wxrPath := filepath.Join(t.TempDir(), "clu-full-site.wxr.xml")
	cliOut.Reset()
	cliErr.Reset()
	if code := panel.RunCLI(ctx, superPr, []string{"export", "--file=" + wxrPath}, &cliOut, &cliErr); code != 0 {
		t.Fatalf("wp export failed (%d): %s", code, cliErr.String())
	}

	// Import into a completely fresh, isolated Panel via `wp import <file> --authors=create`
	destPanel, err := admin.New(admin.Config{
		Prefix:               "/admin",
		BrandTitle:           "Destination Site",
		SiteURL:              "https://dest.rawgo.dev",
		DataDir:              t.TempDir(),
		AllowUnauthenticated: true,
	})
	if err != nil {
		t.Fatalf("destPanel New: %v", err)
	}
	_ = destPanel.RegisterContentType(admin.ContentTypeSpec{
		Slug:            "case-study",
		Title:           "Case Studies",
		SingularTitle:   "Case Study",
		SupportsBlocks:  true,
		SupportsExcerpt: true,
		SupportsMedia:   true,
		Fields: []admin.FieldSpec{
			{Name: "client_sector", Label: "Client Sector", Type: admin.FieldText},
		},
	})

	cliOut.Reset()
	cliErr.Reset()
	if code := destPanel.RunCLI(ctx, superPr, []string{"import", wxrPath, "--authors=create", "--format=json"}, &cliOut, &cliErr); code != 0 {
		t.Fatalf("wp import failed (%d): %s", code, cliErr.String())
	}
	var impRep admin.ImportReport
	if err := json.Unmarshal(cliOut.Bytes(), &impRep); err != nil {
		t.Fatalf("decode wp import JSON report: %v (%s)", err, cliOut.String())
	}
	if impRep.MediaImported < 1 || impRep.MenusImported < 1 || impRep.AuthorsImported < 1 || impRep.CommentsImported < 2 {
		t.Fatalf("expected full-fidelity import counts (media>=1, menus>=1, authors>=1, comments>=2), got %+v", impRep)
	}

	// Verify imported media attachment bytes, dimensions, & remapped `_thumbnail_id` + inline image block URL
	destMedia, err := destPanel.MediaStore().List(ctx, "", "")
	if err != nil || len(destMedia) != 1 {
		t.Fatalf("expected 1 imported media item in destPanel, err=%v media=%+v", err, destMedia)
	}
	if destMedia[0].Width != 2 || destMedia[0].Height != 2 || destMedia[0].AltText != "Compiler Pipeline Diagram" || destMedia[0].Title != "Compiler Diagram Title" {
		t.Fatalf("imported media metadata mismatch: %+v", destMedia[0])
	}

	destPosts := destPanel.ListContent("", "post", "", "")
	var migratedRich *admin.ContentItem
	for i := range destPosts {
		if destPosts[i].Slug == "zero-dep-native-web" {
			migratedRich = &destPosts[i]
			break
		}
	}
	if migratedRich == nil {
		t.Fatalf("migrated rich post 'zero-dep-native-web' not found in destPanel")
	}
	if migratedRich.FeaturedMediaID != destMedia[0].ID {
		t.Fatalf("expected FeaturedMediaID remapped to %s, got %s", destMedia[0].ID, migratedRich.FeaturedMediaID)
	}
	if migratedRich.Fields["seo_title"] != "Native Web Engines in Pure Go" {
		t.Fatalf("expected custom field seo_title preserved, got %+v", migratedRich.Fields)
	}
	if _, leaked := migratedRich.Fields["_rawgo_blocks_b64"]; leaked {
		t.Fatalf("internal WXR transport meta key _rawgo_blocks_b64 must be stripped from Fields")
	}
	if len(migratedRich.Blocks) != 5 || migratedRich.Blocks[1].Type != "callout" || migratedRich.Blocks[2].Ordered != true ||
		migratedRich.Blocks[3].Type != "table" || migratedRich.Blocks[4].URL != destMedia[0].URL {
		t.Fatalf("expected lossless blocks + remapped image URL (%s), got %+v", destMedia[0].URL, migratedRich.Blocks)
	}

	// Verify hierarchical categories, hierarchical pages, navigation menu hierarchy, CPT custom field, & threaded comments
	destCats := destPanel.ListTerms("", "category")
	catParentFound := false
	for _, tm := range destCats {
		if tm.Slug == "aot-compilers" && tm.ParentID != "" {
			catParentFound = true
		}
	}
	if !catParentFound {
		t.Fatalf("expected child category 'aot-compilers' to preserve ParentID, got %+v", destCats)
	}

	destPages := destPanel.ListContent("", "page", "", "")
	pageHierarchyOK := false
	for _, pg := range destPages {
		if pg.Slug == "migration-guide" && pg.ParentID != "" {
			pageHierarchyOK = true
		}
	}
	if !pageHierarchyOK {
		t.Fatalf("expected child page 'migration-guide' to preserve ParentID, got %+v", destPages)
	}

	destCS := destPanel.ListContent("", "case-study", "", "")
	if len(destCS) != 1 || destCS[0].Fields["client_sector"] != "Aviation" {
		t.Fatalf("expected CPT 'case-study' + client_sector=Aviation round-trip, got %+v", destCS)
	}

	primaryMenu, ok := destPanel.ResolveMenuForLocation("", "primary")
	if !ok || len(primaryMenu.Items) != 1 || len(primaryMenu.Items[0].Children) != 1 {
		t.Fatalf("expected nested primary navigation menu round-trip, got ok=%v menu=%+v", ok, primaryMenu)
	}

	destCmts := destPanel.ListApprovedCommentsForContent("", migratedRich.ID)
	nestedReplyFound := false
	for _, cm := range destCmts {
		if cm.ParentID != "" && strings.Contains(cm.Body, "Nested second-level reply") {
			nestedReplyFound = true
		}
	}
	if !nestedReplyFound {
		t.Fatalf("expected threaded comment ParentID preserved on destination post, got %+v", destCmts)
	}
}
