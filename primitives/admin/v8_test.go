package admin

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestV8SDSPAOutletsEditLocksAndRealtimeSSE(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()

	var currentPr *Principal
	panel, err := New(Config{
		BrandTitle: "RawGo V8 Studio",
		Prefix:     "/admin",
		LoginURL:   "/login",
		DataDir:    dataDir,
		CSRFSecret: []byte("rawgo-v8-sdspa-realtime-csrf-secret-2026"),
		Authenticator: AuthenticatorFunc(func(r *http.Request) (*Principal, error) {
			if hdr := r.Header.Get("X-Test-Role"); hdr == "editor" {
				return &Principal{
					ID:       "usr_editor",
					Name:     "Eli Editor",
					TenantID: "t_v8",
					Roles:    []string{"editor"},
				}, nil
			}
			return currentPr, nil
		}),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = panel.Shutdown(ctx) }()

	adminPr := &Principal{
		ID:           "usr_admin",
		Name:         "Ada Operator",
		TenantID:     "t_v8",
		Roles:        []string{"administrator"},
		IsSuperAdmin: true,
	}
	editorPr := &Principal{
		ID:       "usr_editor",
		Name:     "Eli Editor",
		TenantID: "t_v8",
		Roles:    []string{"editor"},
	}
	currentPr = adminPr

	// Create a managed UserAccount so SessionEpoch enforcement & revocation work end-to-end
	createdEditor, err := panel.CreateUser(ctx, adminPr, UserInput{
		Username:    "eli",
		Email:       "eli@rawgo.example",
		DisplayName: "Eli Editor",
		Password:    "StrongPass#2026",
		Roles:       []string{"editor"},
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	post, err := panel.SaveContent(ctx, adminPr, "post", "", ContentInput{
		Title:  "Zero-Reload SDSPA Architecture",
		Slug:   "zero-reload-sdspa-architecture",
		Status: StatusPublished,
		Blocks: []ContentBlock{{Type: "paragraph", Text: "Server-driven outlets with 0 third-party dependencies."}},
	})
	if err != nil {
		t.Fatalf("SaveContent: %v", err)
	}

	// 1. Full SSR vs Same-Layout SDSPA Multi-Outlet Partial Extraction (~75%+ wire byte savings)
	ssrRec := httptest.NewRecorder()
	panel.ServeHTTP(ssrRec, httptest.NewRequest(http.MethodGet, "/admin/cms/post", nil))
	if ssrRec.Code != http.StatusOK {
		t.Fatalf("SSR GET /admin/cms/post expected 200, got %d", ssrRec.Code)
	}
	ssrBody := ssrRec.Body.String()
	if !strings.Contains(ssrBody, `data-sdspa="true"`) ||
		!strings.Contains(ssrBody, `data-sdspa-layout="wp-admin"`) ||
		!strings.Contains(ssrBody, `data-sdspa-outlet="wpbody-content"`) ||
		!strings.Contains(ssrBody, `data-sdspa-permanent="wpadminbar"`) {
		t.Fatalf("expected SDSPA layout/outlet/permanent markers in SSR shell")
	}
	if strings.Contains(ssrBody, `style="`) || strings.Contains(ssrBody, `onclick="`) {
		t.Fatalf("strict CSP violation: inline style or onclick attribute found in SSR response")
	}

	spaReq := httptest.NewRequest(http.MethodGet, "/admin/cms/post", nil)
	spaReq.Header.Set(AdminSPAHeader, "1")
	spaReq.Header.Set(AdminSPALayoutHeader, "wp-admin")
	spaReq.Header.Set(AdminSPAOutletsHeader, "adminmenu,wpbody-content")
	spaRec := httptest.NewRecorder()
	panel.ServeHTTP(spaRec, spaReq)
	if spaRec.Code != http.StatusOK {
		t.Fatalf("SDSPA GET /admin/cms/post expected 200, got %d", spaRec.Code)
	}
	spaBody := spaRec.Body.String()
	if spaRec.Header().Get(AdminSPAPartialHeader) != "1" ||
		!strings.Contains(spaBody, `data-sdspa-partial="1"`) ||
		!strings.Contains(spaBody, `data-sdspa-outlet="wpbody-content"`) ||
		!strings.Contains(spaBody, `data-sdspa-oob="#wp-admin-bar-comments"`) ||
		len(spaBody) >= len(ssrBody) {
		t.Fatalf("expected smaller SDSPA partial fragment (SSR=%dB, SPA=%dB), headers=%v", len(ssrBody), len(spaBody), spaRec.Header())
	}
	if strings.Contains(spaBody, `id="rg-cmd-palette"`) {
		t.Fatalf("expected permanent outer shell dialogs to be omitted from SDSPA partial payload")
	}
	stats := panel.SDSPAStats()
	if stats.PartialExtractions == 0 || stats.BytesSaved == 0 || stats.SPANavigations == 0 {
		t.Fatalf("expected SDSPAStats counters to advance, got %+v", stats)
	}

	// 2. Cross-Layout SDSPA Request (wp-admin -> wp-fullscreen-editor) returns full shell cleanly
	crossLayoutReq := httptest.NewRequest(http.MethodGet, "/admin/cms/post/"+post.ID, nil)
	crossLayoutReq.Header.Set(AdminSPAHeader, "1")
	crossLayoutReq.Header.Set(AdminSPALayoutHeader, "wp-admin")
	crossLayoutReq.Header.Set(AdminSPAOutletsHeader, "adminmenu,wpbody-content")
	crossLayoutRec := httptest.NewRecorder()
	panel.ServeHTTP(crossLayoutRec, crossLayoutReq)
	if crossLayoutRec.Code != http.StatusOK ||
		crossLayoutRec.Header().Get(AdminSPAPartialHeader) == "1" ||
		!strings.Contains(crossLayoutRec.Body.String(), `data-sdspa-layout="wp-fullscreen-editor"`) {
		t.Fatalf("expected full shell response on layout transition to wp-fullscreen-editor, got code=%d partial=%q",
			crossLayoutRec.Code, crossLayoutRec.Header().Get(AdminSPAPartialHeader))
	}

	// 3. Security Guards: Prefetch POST -> 405, Cross-Site Sec-Fetch-Site -> 403, Unauth/Stale-Epoch SDSPA -> ForceReload
	prefetchPost := httptest.NewRequest(http.MethodPost, "/admin/cms/post", nil)
	prefetchPost.Header.Set(AdminSPAPrefetchHeader, "1")
	prefetchRec := httptest.NewRecorder()
	panel.ServeHTTP(prefetchRec, prefetchPost)
	if prefetchRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for mutating prefetch request, got %d", prefetchRec.Code)
	}

	crossSiteReq := httptest.NewRequest(http.MethodGet, "/admin/cms/post", nil)
	crossSiteReq.Header.Set(AdminSPAHeader, "1")
	crossSiteReq.Header.Set("Sec-Fetch-Site", "cross-site")
	crossSiteRec := httptest.NewRecorder()
	panel.ServeHTTP(crossSiteRec, crossSiteReq)
	if crossSiteRec.Code != http.StatusForbidden || panel.SDSPAStats().CrossSiteBlocked == 0 {
		t.Fatalf("expected 403 Forbidden for cross-site SDSPA subrequest, got %d", crossSiteRec.Code)
	}

	staleEpochReq := httptest.NewRequest(http.MethodGet, "/admin/cms/post", nil)
	staleEpochReq.Header.Set(AdminSPAHeader, "1")
	staleEpochReq.Header.Set(AdminSPAEpochHeader, "999")
	staleEpochRec := httptest.NewRecorder()
	panel.ServeHTTP(staleEpochRec, staleEpochReq)
	if staleEpochRec.Code != http.StatusOK ||
		staleEpochRec.Header().Get(AdminSPAReloadHeader) != "1" ||
		staleEpochRec.Header().Get(AdminSPALocationHeader) != "/login" {
		t.Fatalf("expected SDSPA ForceReload to /login on epoch mismatch, got code=%d headers=%v", staleEpochRec.Code, staleEpochRec.Header())
	}

	currentPr = nil
	unauthSPAReq := httptest.NewRequest(http.MethodGet, "/admin", nil)
	unauthSPAReq.Header.Set(AdminSPAHeader, "1")
	unauthSPARec := httptest.NewRecorder()
	panel.ServeHTTP(unauthSPARec, unauthSPAReq)
	if unauthSPARec.Code != http.StatusOK ||
		unauthSPARec.Header().Get(AdminSPAReloadHeader) != "1" ||
		unauthSPARec.Header().Get(AdminSPALocationHeader) != "/login" {
		t.Fatalf("expected unauthenticated SDSPA request to trigger ForceReload to /login, got %d %v", unauthSPARec.Code, unauthSPARec.Header())
	}
	currentPr = adminPr

	// 4. Multi-Operator Content Edit Locks (_edit_lock + .wp-list-table indicator + Take Over)
	lk, acquired := panel.AcquireContentLock("t_v8", "post", post.ID, adminPr, false)
	if !acquired || lk.UserID != adminPr.ID {
		t.Fatalf("expected admin to acquire lock, got acquired=%v lk=%+v", acquired, lk)
	}
	holderLk, editorAcquired := panel.AcquireContentLock("t_v8", "post", post.ID, editorPr, false)
	if editorAcquired || holderLk.UserID != adminPr.ID {
		t.Fatalf("expected editor lock attempt without takeOver to report admin holder, got %+v", holderLk)
	}

	// Editor viewing /admin/cms/post sees "Ada Operator is currently editing" in .wp-list-table
	editorListReq := httptest.NewRequest(http.MethodGet, "/admin/cms/post", nil)
	editorListReq.Header.Set("X-Test-Role", "editor")
	editorListRec := httptest.NewRecorder()
	panel.ServeHTTP(editorListRec, editorListReq)
	if !strings.Contains(editorListRec.Body.String(), "Ada Operator is currently editing") {
		t.Fatalf("expected .locked-info indicator for editor viewing locked post row")
	}

	// Editor opening /admin/cms/post/{id} sees .rg-post-locked-banner with Take Over form
	editorEditReq := httptest.NewRequest(http.MethodGet, "/admin/cms/post/"+post.ID, nil)
	editorEditReq.Header.Set("X-Test-Role", "editor")
	editorEditRec := httptest.NewRecorder()
	panel.ServeHTTP(editorEditRec, editorEditReq)
	if !strings.Contains(editorEditRec.Body.String(), `data-rg-lock-banner="true"`) ||
		!strings.Contains(editorEditRec.Body.String(), "Take Over") {
		t.Fatalf("expected .rg-post-locked-banner with Take Over button when locked by another operator")
	}

	// Editor takes over the lock via POST /admin/cms/post/{id}/take-over
	editorCSRF := panel.IssueCSRFToken(editorPr)
	takeOverForm := url.Values{"_csrf": {editorCSRF}}
	takeOverReq := httptest.NewRequest(http.MethodPost, "/admin/cms/post/"+post.ID+"/take-over", strings.NewReader(takeOverForm.Encode()))
	takeOverReq.Header.Set("X-Test-Role", "editor")
	takeOverReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	takeOverRec := httptest.NewRecorder()
	panel.ServeHTTP(takeOverRec, takeOverReq)
	if takeOverRec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 on POST take-over, got %d", takeOverRec.Code)
	}
	curLk, okLk := panel.GetContentLock("t_v8", "post", post.ID)
	if !okLk || curLk.UserID != editorPr.ID {
		t.Fatalf("expected editor to own lock after take-over, got ok=%v lk=%+v", okLk, curLk)
	}
	if !panel.ReleaseContentLock("t_v8", "post", post.ID, editorPr.ID) {
		t.Fatalf("expected ReleaseContentLock by owner to return true")
	}

	// 5. Real-Time SSE Stream (/admin/api/events), OOB Moderation Counter Broadcast & Last-Event-ID Replay
	var hookMu sync.Mutex
	var hookedEvents []AdminRealtimeEvent
	panel.OnRealtimeEvent(func(ev AdminRealtimeEvent) {
		hookMu.Lock()
		hookedEvents = append(hookedEvents, ev)
		hookMu.Unlock()
	})

	ts := httptest.NewServer(panel)
	defer ts.Close()

	sseCtx, sseCancel := context.WithTimeout(ctx, 5*time.Second)
	defer sseCancel()
	sseHTTPReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, ts.URL+"/admin/api/events", nil)
	sseResp, err := http.DefaultClient.Do(sseHTTPReq)
	if err != nil {
		t.Fatalf("GET /admin/api/events: %v", err)
	}
	defer sseResp.Body.Close()
	if sseResp.StatusCode != http.StatusOK || !strings.Contains(sseResp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("expected 200 text/event-stream, got %d %s", sseResp.StatusCode, sseResp.Header.Get("Content-Type"))
	}

	reader := bufio.NewReader(sseResp.Body)
	firstLine, err := reader.ReadString('\n')
	if err != nil || !strings.Contains(firstLine, "event: connected") {
		t.Fatalf("expected initial event: connected SSE frame, got %q (err=%v)", firstLine, err)
	}

	// Submitting a reader comment pushes live OOB moderation counter update + activity event over SSE!
	if _, err := panel.SubmitComment(ctx, "t_v8", CommentInput{
		ContentID:   post.ID,
		AuthorName:  "Barbara Liskov",
		AuthorEmail: "liskov@mit.example",
		AuthorIP:    "127.0.0.1",
		Body:        "Clean modular boundaries make distributed systems tractable.",
	}); err != nil {
		t.Fatalf("SubmitComment: %v", err)
	}

	sawOOB := false
	for range 20 {
		line, rErr := reader.ReadString('\n')
		if rErr != nil {
			break
		}
		if strings.HasPrefix(line, "data: ") && strings.Contains(line, `"#wp-admin-bar-comments"`) {
			var payload AdminRealtimeEvent
			if uErr := json.Unmarshal([]byte(strings.TrimPrefix(strings.TrimSpace(line), "data: ")), &payload); uErr == nil {
				if payload.Type == "oob" && strings.Contains(payload.HTML, "ab-pending-count") && !strings.Contains(payload.HTML, `style="`) {
					sawOOB = true
					break
				}
			}
		}
	}
	if !sawOOB {
		t.Fatalf("expected live SSE stream to deliver OOB #wp-admin-bar-comments update on comment submission")
	}

	// Revoking user sessions emits epoch_revoked event to OnRealtimeEvent hooks & replay ring
	if _, err := panel.RevokeUserSessions(ctx, adminPr, createdEditor.ID); err != nil {
		t.Fatalf("RevokeUserSessions: %v", err)
	}
	sawEpochRevoked := false
	hookMu.Lock()
	for _, ev := range hookedEvents {
		if ev.Type == "epoch_revoked" && ev.TargetUserID == createdEditor.ID {
			sawEpochRevoked = true
			break
		}
	}
	hookMu.Unlock()
	if !sawEpochRevoked {
		t.Fatalf("expected epoch_revoked realtime event after RevokeUserSessions, got %+v", hookedEvents)
	}

	// Verify Last-Event-ID replay on one-shot SSE reconnect (?once=1)
	replayReq := httptest.NewRequest(http.MethodGet, "/admin/api/events?once=1", nil)
	replayReq.Header.Set("Last-Event-ID", "1")
	replayRec := httptest.NewRecorder()
	panel.ServeHTTP(replayRec, replayReq)
	if replayRec.Code != http.StatusOK || !strings.Contains(replayRec.Body.String(), "event: epoch_revoked") {
		t.Fatalf("expected Last-Event-ID replay to include missed epoch_revoked frame, got:\n%s", replayRec.Body.String())
	}
}
