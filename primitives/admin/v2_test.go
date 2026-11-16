package admin_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/admin"
)

type memClusterReplicator struct {
	mu sync.RWMutex
	kv map[string][]byte
}

func (r *memClusterReplicator) ProposeAdminState(_ context.Context, key string, data []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.kv == nil {
		r.kv = make(map[string][]byte)
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	r.kv[key] = cp
	return nil
}

func (r *memClusterReplicator) LinearizableReadAdminState(_ context.Context, key string) ([]byte, bool, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	v, ok := r.kv[key]
	return v, ok, nil
}

func TestV2WorkflowsSavedViewsCustomBlocksSignedThemePreviewCollabAndReplication(t *testing.T) {
	repl := &memClusterReplicator{}
	op := &admin.Principal{ID: "op_v2", Name: "V2 Architect", TenantID: "t_v2", IsSuperAdmin: true}

	leader, err := admin.New(admin.Config{
		BrandTitle:        "RawGo Admin V2 Leader",
		ClusterReplicator: repl,
		CSRFSecret:        []byte("v2-preview-and-csrf-secret-key-32b"),
		Authenticator: admin.AuthenticatorFunc(func(r *http.Request) (*admin.Principal, error) {
			if r.Header.Get("X-Op") == "yes" {
				return op, nil
			}
			return nil, nil
		}),
	})
	if err != nil {
		t.Fatalf("leader New: %v", err)
	}
	csrf := leader.IssueCSRFToken(op)
	ctx := context.Background()

	// 1. Register Resource with SavedViews & ResourceWorkflowSpec
	err = leader.RegisterResource(admin.ResourceSpec{
		Slug:         "deployments",
		Title:        "Deployments",
		TenantScoped: true,
		Fields: []admin.FieldSpec{
			{Name: "service", Type: admin.FieldText, Required: true, Searchable: true},
			{Name: "stage", Type: admin.FieldBadge, Filterable: true, Default: "queued"},
		},
		SavedViews: []admin.SavedViewSpec{
			{Slug: "live_only", Label: "Live Rollouts", Filters: map[string]string{"stage": "live"}},
		},
		Workflow: &admin.ResourceWorkflowSpec{
			StateField: "stage",
			Initial:    "queued",
			Transitions: map[string][]string{
				"queued":  {"canary", "aborted"},
				"canary":  {"live", "rolled_back"},
				"live":    {"rolled_back"},
			},
		},
	})
	if err != nil {
		t.Fatalf("RegisterResource: %v", err)
	}

	d1, err := leader.CreateRecord(ctx, op, "deployments", map[string]any{"id": "dep_1", "service": "edge-gateway", "stage": "queued"})
	if err != nil {
		t.Fatalf("CreateRecord: %v", err)
	}
	// Illegal jump queued -> live must fail ErrInvalidTransition!
	if _, err := leader.TransitionRecord(ctx, op, "deployments", fmtSprint(d1["id"]), "live"); err == nil {
		t.Fatalf("expected queued -> live transition to be rejected")
	}
	// Valid transitions queued -> canary -> live succeed!
	if _, err := leader.TransitionRecord(ctx, op, "deployments", "dep_1", "canary"); err != nil {
		t.Fatalf("queued -> canary failed: %v", err)
	}
	if _, err := leader.TransitionRecord(ctx, op, "deployments", "dep_1", "live"); err != nil {
		t.Fatalf("canary -> live failed: %v", err)
	}

	// Verify SavedView ?view=live_only filters accurately
	svReq := httptest.NewRequest(http.MethodGet, "/admin/resources/deployments?view=live_only", nil)
	svReq.Header.Set("X-Op", "yes")
	svRec := httptest.NewRecorder()
	leader.ServeHTTP(svRec, svReq)
	if svRec.Code != http.StatusOK || !strings.Contains(svRec.Body.String(), "edge-gateway") {
		t.Fatalf("SavedView live_only failed (%d)", svRec.Code)
	}

	// 2. Custom Block Renderer with strict XSS/CSP HTML sanitization
	err = leader.RegisterCustomBlock(admin.CustomBlockSpec{
		Type:  "metric_banner",
		Label: "Metric Banner",
		Render: func(_ context.Context, blk admin.ContentBlock) (string, error) {
			// Intentionally return mixed valid HTML + malicious <script>, onclick=, style=, and javascript: href!
			return `<section class="rg-callout" onclick="evil()" style="color:red"><h3>` + blk.Text + `</h3><a href="javascript:alert(1)">Bad</a><a href="https://rawgo.example">Docs</a><script>steal()</script></section>`, nil
		},
	})
	if err != nil {
		t.Fatalf("RegisterCustomBlock: %v", err)
	}

	draft, err := leader.SaveContent(ctx, op, "post", "", admin.ContentInput{
		ID:      "post_v2_draft",
		Title:   "Unpublished Confidential Architecture Draft",
		Excerpt: "Stakeholder review draft.",
		Blocks: []admin.ContentBlock{
			{ID: "b_h1", Type: "heading", Level: 2, Text: "WASI Custom Block Demo"},
			{ID: "b_custom", Type: "metric_banner", Text: "99.999% Availability"},
		},
	})
	if err != nil {
		t.Fatalf("SaveContent with custom block: %v", err)
	}
	if strings.Contains(draft.RenderedHTML, "<script>") ||
		strings.Contains(draft.RenderedHTML, "onclick=") ||
		strings.Contains(draft.RenderedHTML, "style=") ||
		strings.Contains(draft.RenderedHTML, "javascript:") ||
		!strings.Contains(draft.RenderedHTML, "99.999% Availability") {
		t.Fatalf("SanitizeCustomBlockHTML failed to strip unsafe markup: %s", draft.RenderedHTML)
	}

	// 3. Signed Theme & Draft Preview URL (accessible WITHOUT X-Op login when token is valid; rejected when tampered/expired)
	previewTok, err := leader.IssuePreviewToken(op, "post", draft.ID, "midnight-ops", 1, 30*time.Minute)
	if err != nil {
		t.Fatalf("IssuePreviewToken: %v", err)
	}
	prevRec := httptest.NewRecorder()
	leader.ServeHTTP(prevRec, httptest.NewRequest(http.MethodGet, "/admin/preview?token="+url.QueryEscape(previewTok), nil))
	if prevRec.Code != http.StatusOK ||
		!strings.Contains(prevRec.Body.String(), `data-rg-theme="dark"`) ||
		!strings.Contains(prevRec.Body.String(), "99.999% Availability") {
		t.Fatalf("signed preview failed (%d): %s", prevRec.Code, prevRec.Body.String())
	}

	tamperedRec := httptest.NewRecorder()
	leader.ServeHTTP(tamperedRec, httptest.NewRequest(http.MethodGet, "/admin/preview?token="+url.QueryEscape(previewTok+"00"), nil))
	if tamperedRec.Code != http.StatusForbidden {
		t.Fatalf("expected tampered preview token to fail 403, got %d", tamperedRec.Code)
	}

	expiredTok, _ := leader.IssuePreviewToken(op, "post", draft.ID, "midnight-ops", 1, -5*time.Minute)
	expRec := httptest.NewRecorder()
	leader.ServeHTTP(expRec, httptest.NewRequest(http.MethodGet, "/admin/preview?token="+url.QueryEscape(expiredTok), nil))
	if expRec.Code != http.StatusForbidden {
		t.Fatalf("expected expired preview token to fail 403, got %d", expRec.Code)
	}

	// 4. Collaborative editing session API (/admin/api/cms/post/{id}/collab)
	collabPost := httptest.NewRequest(http.MethodPost, "/admin/api/cms/post/post_v2_draft/collab",
		strings.NewReader(`{"kind":"insert_text","block_id":"b_h1","index":0,"text":"Live: "}`))
	collabPost.Header.Set("X-Op", "yes")
	collabPost.Header.Set("X-CSRF-Token", csrf)
	collabPostRec := httptest.NewRecorder()
	leader.ServeHTTP(collabPostRec, collabPost)
	if collabPostRec.Code != http.StatusOK {
		t.Fatalf("POST collab op failed (%d): %s", collabPostRec.Code, collabPostRec.Body.String())
	}
	var snap admin.CollabSessionSnapshot
	_ = json.Unmarshal(collabPostRec.Body.Bytes(), &snap)
	if snap.ReplicaText["b_h1"] != "Live: " || snap.LatestSeq != 1 {
		t.Fatalf("unexpected collab snapshot: %+v", snap)
	}

	// 5. Multi-node ClusterReplicator follower sync!
	follower, err := admin.New(admin.Config{
		BrandTitle:           "RawGo Admin V2 Follower",
		ClusterReplicator:    repl,
		AllowUnauthenticated: true,
	})
	if err != nil {
		t.Fatalf("follower New: %v", err)
	}
	synced, err := follower.SyncFromClusterReplicator(ctx)
	if err != nil || !synced {
		t.Fatalf("follower SyncFromClusterReplicator failed: synced=%v err=%v", synced, err)
	}
	replicatedPost, _, err := follower.GetContent("t_v2", "post", "post_v2_draft")
	if err != nil || replicatedPost.Title != "Unpublished Confidential Architecture Draft" {
		t.Fatalf("follower failed to read replicated CMS post: err=%v post=%+v", err, replicatedPost)
	}

	// 6. V2.1 Refinements: Ordered list blocks, Word/Reading stats, Visual Revision Diff Inspector,
	//    DeleteTerm child-cycle guard, Audit CSV export, and DeleteContent!
	v2Save, err := leader.SaveContent(ctx, op, "post", "post_v2_draft", admin.ContentInput{
		Title:   "Updated Architecture Playbook",
		Excerpt: "Refined summary.",
		Blocks: []admin.ContentBlock{
			{ID: "b_h1", Type: "heading", Level: 2, Text: "Zero-Dep Architecture"},
			{ID: "b_ol", Type: "list", Ordered: true, Items: []string{"SQLite WAL", "Raft ReadIndex", "WASI Quotas"}},
		},
		Fields:     map[string]any{"seo_title": "Refined SEO"},
		ChangeNote: "Added ordered list",
	})
	if err != nil {
		t.Fatalf("SaveContent v2: %v", err)
	}
	if !strings.Contains(v2Save.RenderedHTML, "<ol><li>SQLite WAL</li>") {
		t.Fatalf("expected <ol> list rendering, got: %s", v2Save.RenderedHTML)
	}
	words, mins := admin.CountContentWords(v2Save.Blocks)
	if words < 6 || mins != 1 {
		t.Fatalf("unexpected word stats: words=%d mins=%d", words, mins)
	}

	diffHTMLRec := httptest.NewRecorder()
	diffHTMLReq := httptest.NewRequest(http.MethodGet, "/admin/cms/post/post_v2_draft?diff_from=1&diff_to=2", nil)
	diffHTMLReq.Header.Set("X-Op", "yes")
	leader.ServeHTTP(diffHTMLRec, diffHTMLReq)
	if diffHTMLRec.Code != http.StatusOK || !strings.Contains(diffHTMLRec.Body.String(), "Revision Diff (v1 &rarr; v2)") {
		t.Fatalf("expected HTML Revision Diff Inspector, got %d: %s", diffHTMLRec.Code, diffHTMLRec.Body.String())
	}

	// Term child guard: cannot delete parent category while child category references it
	parentTerm, err := leader.CreateTerm(ctx, op, "category", "Infrastructure", "infra", "", "")
	if err != nil {
		t.Fatalf("CreateTerm parent: %v", err)
	}
	childTerm, err := leader.CreateTerm(ctx, op, "category", "Consensus", "consensus", parentTerm.ID, "")
	if err != nil {
		t.Fatalf("CreateTerm child: %v", err)
	}
	if err := leader.DeleteTerm(ctx, op, parentTerm.ID); !errors.Is(err, admin.ErrConflict) {
		t.Fatalf("expected ErrConflict deleting parent term with child, got %v", err)
	}
	if err := leader.DeleteTerm(ctx, op, childTerm.ID); err != nil {
		t.Fatalf("DeleteTerm child: %v", err)
	}
	if err := leader.DeleteTerm(ctx, op, parentTerm.ID); err != nil {
		t.Fatalf("DeleteTerm parent after child deleted: %v", err)
	}

	// Formula-safe Audit CSV export
	auditCSVRec := httptest.NewRecorder()
	auditCSVReq := httptest.NewRequest(http.MethodGet, "/admin/api/audit/export.csv?resource=cms:post", nil)
	auditCSVReq.Header.Set("X-Op", "yes")
	leader.ServeHTTP(auditCSVRec, auditCSVReq)
	if auditCSVRec.Code != http.StatusOK || !strings.Contains(auditCSVRec.Body.String(), "cms.updated") {
		t.Fatalf("expected audit CSV export 200, got %d: %s", auditCSVRec.Code, auditCSVRec.Body.String())
	}

	// DeleteContent requires confirmation
	if err := leader.DeleteContent(ctx, op, "post", "post_v2_draft", false); !errors.Is(err, admin.ErrConfirmationRequired) {
		t.Fatalf("expected ErrConfirmationRequired on DeleteContent(false), got %v", err)
	}
	if err := leader.DeleteContent(ctx, op, "post", "post_v2_draft", true); err != nil {
		t.Fatalf("DeleteContent(true): %v", err)
	}
}

func fmtSprint(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}
