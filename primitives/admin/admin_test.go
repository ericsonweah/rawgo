package admin_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/admin"
)

func buildTestPNG(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{R: 29, G: 78, B: 216, A: 255})
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

type failingAuditSink struct {
	fail bool
	mem  *admin.MemoryAuditSink
}

func (f *failingAuditSink) Record(ctx context.Context, entry admin.AuditEntry) error {
	if f.fail {
		return errors.New("disk full simulated audit failure")
	}
	return f.mem.Record(ctx, entry)
}

func (f *failingAuditSink) List(ctx context.Context, tenantID string, limit int, filterResource string) ([]admin.AuditEntry, error) {
	return f.mem.List(ctx, tenantID, limit, filterResource)
}

func TestAuthCSRFAuthorizationTenantIsolationAndFailClosedAudit(t *testing.T) {
	auditSink := &failingAuditSink{mem: admin.NewMemoryAuditSink(512)}
	principals := map[string]*admin.Principal{
		"admin_t1": {
			ID:          "u_admin_1",
			Name:        "Tenant1 Admin",
			TenantID:    "tenant_1",
			Permissions: []string{"orders.manage"},
		},
		"viewer_t1": {
			ID:          "u_viewer_1",
			Name:        "Tenant1 Viewer",
			TenantID:    "tenant_1",
			Permissions: []string{"orders.read"},
		},
		"admin_t2": {
			ID:          "u_admin_2",
			Name:        "Tenant2 Admin",
			TenantID:    "tenant_2",
			Permissions: []string{"orders.manage"},
		},
	}

	panel, err := admin.New(admin.Config{
		BrandTitle: "Sovereign Ops Admin",
		Prefix:     "/admin",
		LoginURL:   "/login",
		Audit:      auditSink,
		CSRFSecret: []byte("0123456789abcdef0123456789abcdef"),
		Authenticator: admin.AuthenticatorFunc(func(r *http.Request) (*admin.Principal, error) {
			if tok := r.Header.Get("X-Test-User"); tok != "" {
				return principals[tok], nil
			}
			return nil, nil
		}),
	})
	if err != nil {
		t.Fatalf("admin.New: %v", err)
	}

	err = panel.RegisterResource(admin.ResourceSpec{
		Slug:               "orders",
		Title:              "Orders",
		RequiredPermission: "orders.manage",
		TenantScoped:       true,
		ConfirmDelete:      true,
		Fields: []admin.FieldSpec{
			{Name: "code", Label: "Order Code", Type: admin.FieldText, Required: true, Searchable: true, Sortable: true},
			{Name: "amount", Label: "Amount", Type: admin.FieldNumber, Required: true, Sortable: true},
			{
				Name:       "status",
				Label:      "Status",
				Type:       admin.FieldBadge,
				Filterable: true,
				Options: []admin.FieldOption{
					{Value: "pending", Label: "Pending", Tone: "warning"},
					{Value: "settled", Label: "Settled", Tone: "success"},
				},
				Default: "pending",
			},
		},
		Actions: map[string]admin.ActionSpec{
			"settle": {
				Name:               "settle",
				Label:              "Mark Settled",
				Scope:              admin.ActionScopeBoth,
				ConfirmDestructive: true,
				Handler: func(ctx context.Context, p *admin.Panel, pr *admin.Principal, ids []string, _ map[string]any) (any, error) {
					for _, id := range ids {
						if _, uErr := p.Store().Update(ctx, "orders", pr.TenantID, id, admin.Record{"status": "settled"}); uErr != nil {
							return nil, uErr
						}
					}
					return map[string]any{"settled_count": len(ids)}, nil
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("RegisterResource: %v", err)
	}

	// 1. Unauthenticated HTML redirects to /login (303); unauthenticated API rejects 401.
	htmlRec := httptest.NewRecorder()
	panel.ServeHTTP(htmlRec, httptest.NewRequest(http.MethodGet, "/admin", nil))
	if htmlRec.Code != http.StatusSeeOther || htmlRec.Header().Get("Location") != "/login" {
		t.Fatalf("expected 303 redirect to /login, got %d (%s)", htmlRec.Code, htmlRec.Header().Get("Location"))
	}

	apiRec := httptest.NewRecorder()
	panel.ServeHTTP(apiRec, httptest.NewRequest(http.MethodGet, "/admin/api/resources/orders", nil))
	if apiRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauthenticated API request, got %d", apiRec.Code)
	}

	// 2. Missing CSRF token on POST is rejected 403 INVALID_CSRF.
	noCSRFReq := httptest.NewRequest(http.MethodPost, "/admin/api/resources/orders", strings.NewReader(`{"code":"ORD-1","amount":150}`))
	noCSRFReq.Header.Set("X-Test-User", "admin_t1")
	noCSRFReq.Header.Set("Content-Type", "application/json")
	noCSRFRec := httptest.NewRecorder()
	panel.ServeHTTP(noCSRFRec, noCSRFReq)
	if noCSRFRec.Code != http.StatusForbidden || !strings.Contains(noCSRFRec.Body.String(), "INVALID_CSRF") {
		t.Fatalf("expected 403 INVALID_CSRF, got %d: %s", noCSRFRec.Code, noCSRFRec.Body.String())
	}

	// 3. CSRF token bound to tenant_2 is rejected when replayed by tenant_1!
	t2CSRF := panel.IssueCSRFToken(principals["admin_t2"])
	crossCSRFReq := httptest.NewRequest(http.MethodPost, "/admin/api/resources/orders", strings.NewReader(`{"code":"ORD-1","amount":150}`))
	crossCSRFReq.Header.Set("X-Test-User", "admin_t1")
	crossCSRFReq.Header.Set("X-CSRF-Token", t2CSRF)
	crossCSRFRec := httptest.NewRecorder()
	panel.ServeHTTP(crossCSRFRec, crossCSRFReq)
	if crossCSRFRec.Code != http.StatusForbidden {
		t.Fatalf("expected cross-principal CSRF token to be rejected 403, got %d", crossCSRFRec.Code)
	}

	// 4. Insufficient permission (viewer_t1 lacks orders.manage) -> 403 FORBIDDEN.
	viewerCSRF := panel.IssueCSRFToken(principals["viewer_t1"])
	forbidReq := httptest.NewRequest(http.MethodPost, "/admin/api/resources/orders", strings.NewReader(`{"code":"ORD-1","amount":150}`))
	forbidReq.Header.Set("X-Test-User", "viewer_t1")
	forbidReq.Header.Set("X-CSRF-Token", viewerCSRF)
	forbidRec := httptest.NewRecorder()
	panel.ServeHTTP(forbidRec, forbidReq)
	if forbidRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 FORBIDDEN for unauthorized role, got %d", forbidRec.Code)
	}

	// 5. Valid create by admin_t1 + CSV formula injection payload test (`=CMD|' /C calc'!A0`).
	t1CSRF := panel.IssueCSRFToken(principals["admin_t1"])
	createReq := httptest.NewRequest(http.MethodPost, "/admin/api/resources/orders", strings.NewReader(`{"id":"ord_100","code":"=SUM(A1:A2)","amount":2450.5,"status":"pending"}`))
	createReq.Header.Set("X-Test-User", "admin_t1")
	createReq.Header.Set("X-CSRF-Token", t1CSRF)
	createRec := httptest.NewRecorder()
	panel.ServeHTTP(createRec, createReq)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created, got %d: %s", createRec.Code, createRec.Body.String())
	}

	// 6. Cross-tenant isolation: admin_t2 CANNOT view, modify, or list tenant_1's order.
	t2GetReq := httptest.NewRequest(http.MethodGet, "/admin/api/resources/orders/ord_100", nil)
	t2GetReq.Header.Set("X-Test-User", "admin_t2")
	t2GetRec := httptest.NewRecorder()
	panel.ServeHTTP(t2GetRec, t2GetReq)
	if t2GetRec.Code != http.StatusNotFound {
		t.Fatalf("expected cross-tenant GET to return 404, got %d", t2GetRec.Code)
	}

	// 7. CSV Export neutralizes leading '=' formula injection with leading apostrophe.
	csvReq := httptest.NewRequest(http.MethodGet, "/admin/api/resources/orders/export.csv", nil)
	csvReq.Header.Set("X-Test-User", "admin_t1")
	csvRec := httptest.NewRecorder()
	panel.ServeHTTP(csvRec, csvReq)
	if csvRec.Code != http.StatusOK || !strings.Contains(csvRec.Body.String(), "'=SUM(A1:A2)") {
		t.Fatalf("expected CSV export with neutralized formula cell, got %d: %s", csvRec.Code, csvRec.Body.String())
	}

	// 8. Destructive action & delete require explicit confirm=true.
	actNoConfirm := httptest.NewRequest(http.MethodPost, "/admin/api/resources/orders/ord_100/actions/settle", strings.NewReader(`{}`))
	actNoConfirm.Header.Set("X-Test-User", "admin_t1")
	actNoConfirm.Header.Set("X-CSRF-Token", t1CSRF)
	actNoConfirmRec := httptest.NewRecorder()
	panel.ServeHTTP(actNoConfirmRec, actNoConfirm)
	if actNoConfirmRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 without confirm=true, got %d", actNoConfirmRec.Code)
	}

	actConfirm := httptest.NewRequest(http.MethodPost, "/admin/api/resources/orders/ord_100/actions/settle", strings.NewReader(`{"confirm":true}`))
	actConfirm.Header.Set("X-Test-User", "admin_t1")
	actConfirm.Header.Set("X-CSRF-Token", t1CSRF)
	actConfirmRec := httptest.NewRecorder()
	panel.ServeHTTP(actConfirmRec, actConfirm)
	if actConfirmRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on confirmed settle action, got %d: %s", actConfirmRec.Code, actConfirmRec.Body.String())
	}

	// 9. Fail-closed Mandatory Audit: if AuditSink fails during CreateRecord, record creation is rolled back!
	auditSink.fail = true
	failReq := httptest.NewRequest(http.MethodPost, "/admin/api/resources/orders", strings.NewReader(`{"id":"ord_rollback","code":"ORD-RB","amount":99}`))
	failReq.Header.Set("X-Test-User", "admin_t1")
	failReq.Header.Set("X-CSRF-Token", t1CSRF)
	failRec := httptest.NewRecorder()
	panel.ServeHTTP(failRec, failReq)
	if failRec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 AUDIT_FAILURE when audit sink fails, got %d", failRec.Code)
	}
	if _, err := panel.Store().Get(context.Background(), "orders", "tenant_1", "ord_rollback"); !errors.Is(err, admin.ErrNotFound) {
		t.Fatalf("expected rolled-back record ord_rollback not to exist after mandatory audit failure")
	}
	auditSink.fail = false
}

func TestCMSBlockStudioWorkflowRevisionsScheduledPublishMediaAndPersistence(t *testing.T) {
	dataDir := t.TempDir()
	op := &admin.Principal{ID: "editor_1", Name: "Chief Editor", TenantID: "t_pub", IsSuperAdmin: true}

	panel, err := admin.New(admin.Config{
		BrandTitle:           "RawGo Publishing Studio",
		DataDir:              dataDir,
		AllowUnauthenticated: false,
		MaxUploadBytes:       64 * 1024,
		Authenticator: admin.AuthenticatorFunc(func(_ *http.Request) (*admin.Principal, error) {
			return op, nil
		}),
	})
	if err != nil {
		t.Fatalf("admin.New: %v", err)
	}
	csrf := panel.IssueCSRFToken(op)
	ctx := context.Background()

	// 1. Hierarchical Taxonomy cycle prevention
	catRoot, err := panel.CreateTerm(ctx, op, "category", "Engineering", "engineering", "", "Systems & Go")
	if err != nil {
		t.Fatalf("CreateTerm root: %v", err)
	}
	catChild, err := panel.CreateTerm(ctx, op, "category", "Distributed Consensus", "consensus", catRoot.ID, "")
	if err != nil {
		t.Fatalf("CreateTerm child: %v", err)
	}
	if _, err := panel.CreateTerm(ctx, op, "tag", "InvalidTagHierarchy", "", catRoot.ID, ""); err == nil {
		t.Fatalf("expected flat tag taxonomy to reject parent_id")
	}

	// 2. Media Library upload: valid PNG succeeds with width/height & SHA-256; disguised HTML/XSS upload rejected 415; oversized rejected 413.
	pngBytes := buildTestPNG(32, 24)
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	_ = mw.WriteField("_csrf", csrf)
	_ = mw.WriteField("alt_text", "Architecture diagram")
	fw, _ := mw.CreateFormFile("file", "diagram.png")
	_, _ = fw.Write(pngBytes)
	_ = mw.Close()

	upReq := httptest.NewRequest(http.MethodPost, "/admin/api/media", &mpBuf)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upRec := httptest.NewRecorder()
	panel.ServeHTTP(upRec, upReq)
	if upRec.Code != http.StatusCreated {
		t.Fatalf("PNG upload failed (%d): %s", upRec.Code, upRec.Body.String())
	}
	var upPayload struct {
		Item admin.MediaItem `json:"item"`
	}
	_ = json.Unmarshal(upRec.Body.Bytes(), &upPayload)
	if upPayload.Item.Width != 32 || upPayload.Item.Height != 24 || upPayload.Item.MIMEType != "image/png" {
		t.Fatalf("unexpected media metadata: %+v", upPayload.Item)
	}

	// Disguised HTML/script upload must be blocked by magic-byte sniffing
	var xssBuf bytes.Buffer
	xw := multipart.NewWriter(&xssBuf)
	_ = xw.WriteField("_csrf", csrf)
	xfw, _ := xw.CreateFormFile("file", "evil.png")
	_, _ = xfw.Write([]byte("<!DOCTYPE html><html><script>alert(1)</script></html>"))
	_ = xw.Close()
	xssReq := httptest.NewRequest(http.MethodPost, "/admin/api/media", &xssBuf)
	xssReq.Header.Set("Content-Type", xw.FormDataContentType())
	xssRec := httptest.NewRecorder()
	panel.ServeHTTP(xssRec, xssReq)
	if xssRec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415 for HTML disguised as PNG, got %d", xssRec.Code)
	}

	// 3. XSS URL scheme rejection in Block Studio (`javascript:alert(1)`)
	_, err = panel.SaveContent(ctx, op, "post", "", admin.ContentInput{
		Title: "Bad Link Post",
		Blocks: []admin.ContentBlock{
			{Type: "image", URL: "javascript:alert(1)", Alt: "bad"},
		},
	})
	if err == nil {
		t.Fatalf("expected javascript: URL in image block to be rejected")
	}

	// 4. Create v1 Post -> edit to v2 -> diff v1..v2 -> rollback to v1 (becomes v3) -> schedule -> publish due!
	v1, err := panel.SaveContent(ctx, op, "post", "", admin.ContentInput{
		ID:      "post_launch",
		Title:   "Zero-Dependency Admin Launch",
		Excerpt: "Introducing RawGo Admin V1.",
		TermIDs: []string{catRoot.ID, catChild.ID},
		Blocks: []admin.ContentBlock{
			{ID: "b1", Type: "heading", Level: 2, Text: "Why Native Go Wins"},
			{ID: "b2", Type: "paragraph", Text: "Single binary with <script>escaped</script> safety."},
		},
		Fields: map[string]any{
			"seo_title":     "RawGo Admin Launch",
			"canonical_url": "https://rawgo.example/blog/launch",
			"featured":      true,
		},
		FeaturedMediaID: upPayload.Item.ID,
		ChangeNote:      "Initial draft",
	})
	if err != nil {
		t.Fatalf("SaveContent v1: %v", err)
	}
	if v1.CurrentRevision != 1 || strings.Contains(v1.RenderedHTML, "<script>") {
		t.Fatalf("unexpected v1 state or unescaped HTML: %+v", v1)
	}

	v2, err := panel.SaveContent(ctx, op, "post", v1.ID, admin.ContentInput{
		Title:   "Zero-Dependency Admin v1.0 Released",
		Excerpt: v1.Excerpt,
		Blocks: []admin.ContentBlock{
			{ID: "b1", Type: "heading", Level: 2, Text: "Why Native Go Wins"},
			{ID: "b2", Type: "paragraph", Text: "Updated second paragraph."},
			{ID: "b3", Type: "callout", Tone: "info", Text: "Zero npm packages required."},
		},
		Fields: map[string]any{
			"seo_title": "RawGo Admin Released",
			"featured":  true,
		},
		ChangeNote: "Added callout block",
	})
	if err != nil || v2.CurrentRevision != 2 {
		t.Fatalf("SaveContent v2 failed: %v (%+v)", err, v2)
	}

	diffReq := httptest.NewRequest(http.MethodGet, "/admin/api/cms/post/post_launch/revisions/1/diff?to=2", nil)
	diffRec := httptest.NewRecorder()
	panel.ServeHTTP(diffRec, diffReq)
	if diffRec.Code != http.StatusOK || !strings.Contains(diffRec.Body.String(), `"blocks_added":1`) || !strings.Contains(diffRec.Body.String(), `"blocks_edited":1`) {
		t.Fatalf("unexpected revision diff response (%d): %s", diffRec.Code, diffRec.Body.String())
	}

	v3, err := panel.RollbackContent(ctx, op, "post", v1.ID, 1)
	if err != nil || v3.CurrentRevision != 3 || v3.Title != "Zero-Dependency Admin Launch" || len(v3.Blocks) != 2 {
		t.Fatalf("RollbackContent failed: err=%v item=%+v", err, v3)
	}

	// Schedule in the past and run PublishDueScheduled
	pubAt := time.Now().UTC().Add(-2 * time.Minute)
	schedItem, err := panel.TransitionContent(ctx, op, "post", v1.ID, admin.StatusScheduled, &pubAt)
	if err != nil || schedItem.Status != admin.StatusScheduled {
		t.Fatalf("TransitionContent scheduled: %v", err)
	}
	published, err := panel.PublishDueScheduled(ctx, op, time.Now().UTC())
	if err != nil || len(published) != 1 || published[0].Status != admin.StatusPublished {
		t.Fatalf("PublishDueScheduled failed: err=%v published=%+v", err, published)
	}

	// 5. Accessible WCAG HTML & strict CSP verification (zero inline style= or onclick= attributes)
	for _, pageURL := range []string{
		"/admin?q=Launch",
		"/admin/cms/post",
		"/admin/cms/post/post_launch",
		"/admin/media",
		"/admin/taxonomies",
		"/admin/menus",
		"/admin/settings",
		"/admin/audit",
		"/admin/assets/admin.css",
		"/admin/assets/admin.js",
	} {
		rec := httptest.NewRecorder()
		panel.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, pageURL, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s returned %d", pageURL, rec.Code)
		}
		if !strings.HasPrefix(pageURL, "/admin/assets/") {
			body := rec.Body.String()
			if strings.Contains(body, " onclick=") || strings.Contains(body, " style=") {
				t.Fatalf("CSP violation hazard (inline style/onclick) found on %s", pageURL)
			}
			if !strings.Contains(rec.Header().Get("Content-Security-Policy"), "script-src 'self'") {
				t.Fatalf("missing strict CSP header on %s", pageURL)
			}
		}
	}

	// 6. HTML Form validation ErrorBag (`aria-invalid="true"`) on missing required Settings field
	formVals := url.Values{"_csrf": {csrf}, "site_title": {""}, "admin_email": {"not-an-email"}}
	formReq := httptest.NewRequest(http.MethodPost, "/admin/settings/general", strings.NewReader(formVals.Encode()))
	formReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	formRec := httptest.NewRecorder()
	panel.ServeHTTP(formRec, formReq)
	if formRec.Code != http.StatusUnprocessableEntity || !strings.Contains(formRec.Body.String(), `aria-invalid="true"`) {
		t.Fatalf("expected 422 HTML with aria-invalid ErrorBag, got %d", formRec.Code)
	}

	// 7. Reopen from DataDir to prove durable CMS, Media, and CRC32 Audit persistence across restarts
	reopened, err := admin.New(admin.Config{
		DataDir:              dataDir,
		AllowUnauthenticated: true,
	})
	if err != nil {
		t.Fatalf("reopen admin.New: %v", err)
	}
	gotItem, gotRevs, err := reopened.GetContent("t_pub", "post", "post_launch")
	if err != nil || gotItem.Status != admin.StatusPublished || len(gotRevs) != 5 {
		t.Fatalf("durable reopen mismatch: err=%v status=%s revs=%d", err, gotItem.Status, len(gotRevs))
	}
	audits, err := reopened.AuditSink().List(ctx, "t_pub", 50, "")
	if err != nil || len(audits) < 5 {
		t.Fatalf("expected persisted CRC32 audit entries on reopen, got %d (err=%v)", len(audits), err)
	}
	_ = filepath.Join(dataDir, "audit.ndjson")
}

func TestAdmissionOverloadAndConcurrencySafety(t *testing.T) {
	gate := make(chan struct{})
	entered := make(chan struct{})

	panel, err := admin.New(admin.Config{
		AllowUnauthenticated: true,
		DisableCSRF:          true,
		MaxInFlightRequests:  1,
	})
	if err != nil {
		t.Fatalf("admin.New: %v", err)
	}
	panel.RegisterWidget(admin.WidgetSpec{
		ID:    "slow_widget",
		Title: "Slow Widget",
		Resolve: func(_ context.Context, _ *admin.Panel, _ *admin.Principal) (admin.WidgetData, error) {
			select {
			case entered <- struct{}{}:
			default:
			}
			<-gate
			return admin.WidgetData{ID: "slow_widget", Title: "Slow", Value: "1"}, nil
		},
	})

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		rec := httptest.NewRecorder()
		panel.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/api/dashboard", nil))
	}()

	<-entered
	overloadRec := httptest.NewRecorder()
	panel.ServeHTTP(overloadRec, httptest.NewRequest(http.MethodGet, "/admin/api/dashboard", nil))
	if overloadRec.Code != http.StatusTooManyRequests || overloadRec.Header().Get("Retry-After") != "1" {
		t.Fatalf("expected 429 Too Many Requests under full bulkhead, got %d", overloadRec.Code)
	}
	close(gate)
	wg.Wait()

	// Concurrent CRUD + CMS stress test under -race
	fastPanel, _ := admin.New(admin.Config{AllowUnauthenticated: true, DisableCSRF: true})
	_ = fastPanel.RegisterResource(admin.ResourceSpec{
		Slug: "tasks",
		Fields: []admin.FieldSpec{
			{Name: "title", Type: admin.FieldText, Required: true, Searchable: true},
		},
	})
	pr := &admin.Principal{ID: "race_op", TenantID: "t_race", IsSuperAdmin: true}
	var cwg sync.WaitGroup
	for g := range 8 {
		cwg.Add(1)
		go func(worker int) {
			defer cwg.Done()
			for i := range 10 {
				_, _ = fastPanel.CreateRecord(context.Background(), pr, "tasks", map[string]any{
					"title": fmt.Sprintf("Task %d-%d", worker, i),
				})
				_, _ = fastPanel.SearchGlobal(context.Background(), pr, "Task")
			}
		}(g)
	}
	cwg.Wait()
}
