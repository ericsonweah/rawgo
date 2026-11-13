package showcase_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	showcase "github.com/ericsonweah/rawgo/examples/live-showcase"
	"github.com/ericsonweah/rawgo/primitives/live"
)

func extractHiddenInput(htmlBody, inputName string) string {
	marker := `name="` + inputName + `" value="`
	idx := strings.Index(htmlBody, marker)
	if idx < 0 {
		return ""
	}
	sub := htmlBody[idx+len(marker):]
	end := strings.IndexByte(sub, '"')
	if end < 0 {
		return ""
	}
	return sub[:end]
}

func extractComponentSnapshot(htmlBody, compID string) string {
	marker := `data-live-id="` + compID + `"`
	idx := strings.Index(htmlBody, marker)
	if idx < 0 {
		return ""
	}
	sub := htmlBody[idx:]
	snapMarker := `data-live-snapshot="`
	sIdx := strings.Index(sub, snapMarker)
	if sIdx < 0 {
		return ""
	}
	rest := sub[sIdx+len(snapMarker):]
	end := strings.IndexByte(rest, '"')
	if end < 0 {
		return ""
	}
	return rest[:end]
}

func extractMetaContent(htmlBody, metaName string) string {
	marker := `<meta name="` + metaName + `" content="`
	idx := strings.Index(htmlBody, marker)
	if idx < 0 {
		return ""
	}
	rest := htmlBody[idx+len(marker):]
	end := strings.IndexByte(rest, '"')
	if end < 0 {
		return ""
	}
	return rest[:end]
}

// TestDemos1To4CounterFormSearchAndTable verifies:
// 1. Live Counter + Nested Child StatBadge
// 2. Live Form (Validation, File Upload, Modal/Toast effects, AND Non-JS HTML Form POST Fallback)
// 3. Live Search (Query filtering & result selection)
// 4. Live Data Table (Sorting with aria-sort, Status Filtering, and Pagination)
func TestDemos1To4CounterFormSearchAndTable(t *testing.T) {
	app, err := showcase.NewShowcaseApp([]byte("showcase-e2e-secret-key-32-bytes!!"))
	if err != nil {
		t.Fatalf("NewShowcaseApp: %v", err)
	}
	srv := httptest.NewServer(app.Mux)
	defer srv.Close()
	defer app.Engine.Shutdown(context.Background())

	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}

	// Initial SSR page load
	res, err := client.Get(srv.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	rawBody, _ := io.ReadAll(res.Body)
	res.Body.Close()
	pageHTML := string(rawBody)

	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET / status=%d", res.StatusCode)
	}
	csrf := extractMetaContent(pageHTML, "live-csrf")
	if csrf == "" {
		t.Fatalf("missing live-csrf meta tag")
	}

	// --- Demo 2A: Non-JavaScript Progressive Enhancement Form Fallback ---
	formSnap := extractHiddenInput(pageHTML, "_live_snapshot")
	formCSRF := extractHiddenInput(pageHTML, "_csrf")

	// Submit invalid empty fields without JS -> 422 Unprocessable Entity + accessible inline errors
	invalidResp, err := client.PostForm(srv.URL+"/_live/action", url.Values{
		"_live_component": {"live-form"},
		"_live_id":        {"demo-form"},
		"_live_action":    {"Submit"},
		"_live_snapshot":  {formSnap},
		"_csrf":           {formCSRF},
		"fullName":        {""},
		"email":           {"not-an-email"},
		"priority":        {"high"},
		"summary":         {"too short"},
	})
	if err != nil {
		t.Fatalf("non-JS invalid POST: %v", err)
	}
	invBytes, _ := io.ReadAll(invalidResp.Body)
	invalidResp.Body.Close()
	invHTML := string(invBytes)
	if invalidResp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 on non-JS validation failure, got %d", invalidResp.StatusCode)
	}
	if !strings.Contains(invHTML, `aria-invalid="true"`) || !strings.Contains(invHTML, "Full name is required.") {
		t.Fatalf("expected inline accessible validation errors in non-JS HTML: %s", invHTML)
	}

	// Submit valid multi-turn form using updated snapshot from the 422 HTML page!
	formSnap2 := extractHiddenInput(invHTML, "_live_snapshot")
	formCSRF2 := extractHiddenInput(invHTML, "_csrf")
	validResp, err := client.PostForm(srv.URL+"/_live/action", url.Values{
		"_live_component": {"live-form"},
		"_live_id":        {"demo-form"},
		"_live_action":    {"Submit"},
		"_live_snapshot":  {formSnap2},
		"_csrf":           {formCSRF2},
		"fullName":        {"Ada Lovelace"},
		"email":           {"ada@analytical.engine"},
		"priority":        {"critical"},
		"summary":         {"Production latency spike on primary shard."},
	})
	if err != nil {
		t.Fatalf("non-JS valid POST: %v", err)
	}
	valBytes, _ := io.ReadAll(validResp.Body)
	validResp.Body.Close()
	if validResp.StatusCode != http.StatusOK || !strings.Contains(string(valBytes), `data-ticket-confirmed="TKT-`) {
		t.Fatalf("expected 200 OK with confirmed ticket in non-JS fallback, got %d %s", validResp.StatusCode, string(valBytes))
	}

	// --- Connect WebSocket carrying the same session cookie for Demos 1, 2B, 3, 4 ---
	u, _ := url.Parse(srv.URL)
	var cookieParts []string
	for _, c := range jar.Cookies(u) {
		cookieParts = append(cookieParts, c.Name+"="+c.Value)
	}
	wsHdr := make(http.Header)
	wsHdr.Set("Cookie", strings.Join(cookieParts, "; "))
	wsURL := "ws://" + u.Host + "/_live?csrf=" + url.QueryEscape(csrf)
	ws, err := live.DialWebSocketWithOptions(wsURL, live.DialWebSocketOptions{Headers: wsHdr})
	if err != nil {
		t.Fatalf("DialWebSocket: %v", err)
	}
	defer ws.Close()
	ws.SetTimeouts(2*time.Second, 2*time.Second)

	mountOnWS := func(compID, compName string) {
		snap := extractComponentSnapshot(pageHTML, compID)
		if snap == "" {
			t.Fatalf("missing snapshot for %s", compID)
		}
		if err := ws.WriteJSON(live.Envelope{Version: 2, Type: "mount", ID: compID, Component: compName, Snapshot: snap}); err != nil {
			t.Fatalf("mount %s: %v", compID, err)
		}
		var ack live.Envelope
		if err := ws.ReadJSON(&ack); err != nil || ack.Status != "mounted" {
			t.Fatalf("mount ack %s: %+v %v", compID, ack, err)
		}
	}

	callWS := func(compID, action string, params map[string]any) (patch live.Envelope, ack live.Envelope) {
		if err := ws.WriteJSON(live.Envelope{Version: 2, Type: "action", ID: compID, Action: action, Params: params}); err != nil {
			t.Fatalf("action %s.%s: %v", compID, action, err)
		}
		for i := 0; i < 4; i++ {
			var env live.Envelope
			if err := ws.ReadJSON(&env); err != nil {
				t.Fatalf("read %s.%s: %v", compID, action, err)
			}
			if env.Type == "patch" && env.ID == compID {
				patch = env
			}
			if env.Type == "ack" && env.ID == compID {
				ack = env
				break
			}
		}
		return patch, ack
	}

	// Demo 1: Counter + Nested Child Badge
	mountOnWS("demo-counter", "live-counter")
	p, _ := callWS("demo-counter", "Add", map[string]any{"value": 5})
	if !strings.Contains(p.HTML, `data-counter-value="5"`) || !strings.Contains(p.HTML, `<span data-badge-val>5</span>`) {
		t.Fatalf("expected counter=5 and nested badge=5, got %s", p.HTML)
	}
	// Action directly on nested child component ("demo-counter:milestone")!
	childPatch, _ := callWS("demo-counter:milestone", "TogglePin", nil)
	if !strings.Contains(childPatch.HTML, `data-badge-pinned="true"`) {
		t.Fatalf("expected nested child TogglePin to set Pinned=true, got %s", childPatch.HTML)
	}

	// Demo 2B: File Upload + Modal + Toast over WebSocket
	mountOnWS("demo-form", "live-form")
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	fw, _ := mw.CreateFormFile("files", "crash-trace.txt")
	_, _ = fw.Write([]byte("goroutine 1 [running]: ok"))
	_ = mw.Close()
	upReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/_live/upload", &mpBuf)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upReq.Header.Set("X-CSRF-Token", csrf)
	upRes, err := client.Do(upReq)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	var upPayload struct {
		OK    bool                `json:"ok"`
		Files []live.UploadedFile `json:"files"`
	}
	_ = json.NewDecoder(upRes.Body).Decode(&upPayload)
	upRes.Body.Close()
	if !upPayload.OK || len(upPayload.Files) != 1 {
		t.Fatalf("expected upload success, got %+v", upPayload)
	}

	formUploadPatch, _ := callWS("demo-form", "$set", map[string]any{"field": "attachmentRef", "value": upPayload.Files[0].Ref})
	if !strings.Contains(formUploadPatch.HTML, "crash-trace.txt") {
		t.Fatalf("expected uploaded filename in live-form patch: %s", formUploadPatch.HTML)
	}
	modalPatch, _ := callWS("demo-form", "PreviewModal", nil)
	if modalPatch.Effects == nil || len(modalPatch.Effects.Modals) == 0 || modalPatch.Effects.Modals[0].Action != "open" {
		t.Fatalf("expected PreviewModal to emit native <dialog> open effect: %+v", modalPatch.Effects)
	}
	submitPatch, _ := callWS("demo-form", "Submit", map[string]any{
		"fullName": "Grace Hopper",
		"email":    "grace@navy.mil",
		"priority": "high",
		"summary":  "Compiler diagnostic trace attached.",
	})
	if submitPatch.Effects == nil || len(submitPatch.Effects.Toasts) == 0 {
		t.Fatalf("expected Submit to emit popover=manual Toast side-effect, got %+v", submitPatch.Effects)
	}

	// Demo 3: Live Search
	mountOnWS("demo-search", "live-search")
	sPatch, _ := callWS("demo-search", "$set", map[string]any{"field": "query", "value": "AES-256"})
	if !strings.Contains(sPatch.HTML, `data-search-count="1"`) || !strings.Contains(sPatch.HTML, "DOC-03") {
		t.Fatalf("expected 1 search match for AES-256 (DOC-03), got %s", sPatch.HTML)
	}
	selPatch, _ := callWS("demo-search", "SelectResult", map[string]any{"value": "DOC-03"})
	if !strings.Contains(selPatch.HTML, "Selected: <strong>DOC-03</strong>") {
		t.Fatalf("expected Selected DOC-03, got %s", selPatch.HTML)
	}

	// Demo 4: Live Data Table (Sort + Filter + Paginate)
	mountOnWS("demo-table", "live-table")
	sortPatch, _ := callWS("demo-table", "Sort", map[string]any{"value": "latency"})
	if !strings.Contains(sortPatch.HTML, `aria-sort="ascending"`) || !strings.Contains(sortPatch.HTML, `data-latency="1"`) {
		t.Fatalf("expected ascending latency sort with 1ms first, got %s", sortPatch.HTML)
	}
	page2Patch, _ := callWS("demo-table", "NextPage", nil)
	if !strings.Contains(page2Patch.HTML, `data-page="2"`) {
		t.Fatalf("expected page 2 after NextPage, got %s", page2Patch.HTML)
	}
	filtPatch, _ := callWS("demo-table", "FilterStatus", map[string]any{"value": "degraded"})
	if !strings.Contains(filtPatch.HTML, "WAL Store") || strings.Contains(filtPatch.HTML, "TinyLFU Cache") {
		t.Fatalf("expected filtered table to show only degraded WAL Store, got %s", filtPatch.HTML)
	}
}

// TestDemos5To7DashboardMultiUserIsolationPresenceAndReconnect verifies:
// 5. Real-Time Dashboard multi-client broadcast preserving per-client state
// 6. Multi-User Authorized Collaboration Board (tenant room isolation, private scratchpad isolation, presence, role auth)
// 7. Disconnect / Reconnect recovery_sync & Unmount cleanup
func TestDemos5To7DashboardMultiUserIsolationPresenceAndReconnect(t *testing.T) {
	app, err := showcase.NewShowcaseApp([]byte("showcase-multiuser-secret-32byte!"))
	if err != nil {
		t.Fatalf("NewShowcaseApp: %v", err)
	}
	srv := httptest.NewServer(app.Mux)
	defer srv.Close()
	defer app.Engine.Shutdown(context.Background())

	connectActor := func(pagePath, user, tenant, role string) (*live.WSConn, string) {
		jar, _ := cookiejar.New(nil)
		hc := &http.Client{Jar: jar}
		req, _ := http.NewRequest(http.MethodGet, srv.URL+pagePath, nil)
		req.Header.Set("X-Demo-User", user)
		req.Header.Set("X-Demo-Tenant", tenant)
		req.Header.Set("X-Demo-Role", role)
		resp, err := hc.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", pagePath, err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		htmlStr := string(b)
		csrf := extractMetaContent(htmlStr, "live-csrf")

		u, _ := url.Parse(srv.URL)
		var cookies []string
		for _, c := range jar.Cookies(u) {
			cookies = append(cookies, c.Name+"="+c.Value)
		}
		hdr := make(http.Header)
		hdr.Set("Cookie", strings.Join(cookies, "; "))
		hdr.Set("X-Demo-User", user)
		hdr.Set("X-Demo-Tenant", tenant)
		hdr.Set("X-Demo-Role", role)

		ws, err := live.DialWebSocketWithOptions("ws://"+u.Host+"/_live?csrf="+url.QueryEscape(csrf), live.DialWebSocketOptions{Headers: hdr})
		if err != nil {
			t.Fatalf("dial %s: %v", user, err)
		}
		ws.SetTimeouts(2*time.Second, 2*time.Second)
		return ws, htmlStr
	}

	// --- Demo 5: Real-Time Dashboard Pushed to Multiple Clients ---
	wsDashA, htmlDashA := connectActor("/", "alice", "alpha", "lead")
	defer wsDashA.Close()
	wsDashB, htmlDashB := connectActor("/", "bob", "alpha", "viewer")
	defer wsDashB.Close()

	_ = wsDashA.WriteJSON(live.Envelope{Version: 2, Type: "mount", ID: "demo-dashboard", Component: "live-dashboard", Snapshot: extractComponentSnapshot(htmlDashA, "demo-dashboard")})
	var ackA live.Envelope
	_ = wsDashA.ReadJSON(&ackA)

	_ = wsDashB.WriteJSON(live.Envelope{Version: 2, Type: "mount", ID: "demo-dashboard", Component: "live-dashboard", Snapshot: extractComponentSnapshot(htmlDashB, "demo-dashboard")})
	var ackB live.Envelope
	_ = wsDashB.ReadJSON(&ackB)

	// Client A pins "rps"; Client B leaves PinnedMetric empty
	_ = wsDashA.WriteJSON(live.Envelope{Version: 2, Type: "action", ID: "demo-dashboard", Action: "PinMetric", Params: map[string]any{"value": "rps"}})
	_, _, _ = wsDashA.ReadMessage()
	_, _, _ = wsDashA.ReadMessage()

	// Server updates telemetry and broadcasts refresh to all connected dashboard clients
	app.Feed.Update(18900, 24, "Canary rollout complete")
	sent := app.Engine.BroadcastComponentRefresh(context.Background(), "live-dashboard")
	if sent != 2 {
		t.Fatalf("expected BroadcastComponentRefresh to push to 2 clients, got %d", sent)
	}

	var pushA, pushB live.Envelope
	_ = wsDashA.ReadJSON(&pushA)
	_ = wsDashB.ReadJSON(&pushB)
	if !strings.Contains(pushA.HTML, "18900 req/s") || !strings.Contains(pushA.HTML, "Pinned: rps") {
		t.Fatalf("Client A missing pushed RPS or private pinned state: %s", pushA.HTML)
	}
	if !strings.Contains(pushB.HTML, "18900 req/s") || strings.Contains(pushB.HTML, "Pinned: rps") {
		t.Fatalf("Client B missing pushed RPS or leaked Client A's pinned state: %s", pushB.HTML)
	}

	// --- Demo 6: Multi-User Collaboration, Room Auth, Presence & Private State Isolation ---
	wsAlice, htmlAlice := connectActor("/collab?room=team:alpha", "alice", "alpha", "lead")
	defer wsAlice.Close()
	wsBob, htmlBob := connectActor("/collab?room=team:alpha", "bob", "alpha", "viewer")
	defer wsBob.Close()
	wsEve, _ := connectActor("/collab?room=team:beta", "eve", "beta", "viewer")
	defer wsEve.Close()

	// Eve (tenant=beta) attempts to join Alice/Bob's room "team:alpha" -> MUST BE REJECTED!
	_ = wsEve.WriteJSON(live.Envelope{Version: 2, Type: "join", Room: "team:alpha"})
	var eveAck live.Envelope
	_ = wsEve.ReadJSON(&eveAck)
	if eveAck.Status != "error" || eveAck.ErrorCode != "forbidden_room" {
		t.Fatalf("expected Eve cross-tenant join to team:alpha to fail with forbidden_room, got %+v", eveAck)
	}

	// Alice and Bob mount collab-board and join presence in team:alpha
	_ = wsAlice.WriteJSON(live.Envelope{Version: 2, Type: "mount", ID: "board-team:alpha", Component: "collab-board", Snapshot: extractComponentSnapshot(htmlAlice, "board-team:alpha")})
	_ = wsAlice.ReadJSON(&ackA)
	_ = wsAlice.WriteJSON(live.Envelope{Version: 2, Type: "join", Room: "team:alpha", Meta: map[string]string{"displayName": "Alice"}})

	_ = wsBob.WriteJSON(live.Envelope{Version: 2, Type: "mount", ID: "board-team:alpha", Component: "collab-board", Snapshot: extractComponentSnapshot(htmlBob, "board-team:alpha")})
	_ = wsBob.ReadJSON(&ackB)
	_ = wsBob.WriteJSON(live.Envelope{Version: 2, Type: "join", Room: "team:alpha", Meta: map[string]string{"displayName": "Bob"}})

	// Wait briefly for joins to process and verify PresenceTracker lists both Alice and Bob
	time.Sleep(25 * time.Millisecond)
	members := app.Engine.Presence().List("team:alpha")
	if len(members) != 2 {
		t.Fatalf("expected 2 online presence members in team:alpha, got %d (%+v)", len(members), members)
	}

	// Drain pending presence envelopes before testing private scratchpad isolation
	drainPending := func(c *live.WSConn) {
		c.SetTimeouts(30*time.Millisecond, 2*time.Second)
		for {
			if _, _, err := c.ReadMessage(); err != nil {
				break
			}
		}
		c.SetTimeouts(2*time.Second, 2*time.Second)
	}
	drainPending(wsAlice)
	drainPending(wsBob)

	// Alice updates her private scratchpad ("Top-secret incident hypothesis")
	_ = wsAlice.WriteJSON(live.Envelope{
		Version: 2,
		Type:    "action",
		ID:      "board-team:alpha",
		Action:  "$set",
		Params:  map[string]any{"field": "draftNote", "value": "Top-secret draft"},
	})
	_, _, _ = wsAlice.ReadMessage()
	_, _, _ = wsAlice.ReadMessage()

	// Alice posts a public room message; Bob receives a room refresh that shows the public message
	// WITHOUT leaking Alice's viewer identity or private draftNote!
	_ = wsAlice.WriteJSON(live.Envelope{
		Version: 2,
		Type:    "action",
		ID:      "board-team:alpha",
		Action:  "PostMessage",
		Params:  map[string]any{"text": "Database replica promoted."},
	})

	sawPublicMsgOnBob := false
	for i := 0; i < 4; i++ {
		var bEnv live.Envelope
		if err := wsBob.ReadJSON(&bEnv); err != nil {
			break
		}
		if bEnv.Type == "patch" && strings.Contains(bEnv.HTML, "Database replica promoted.") {
			if strings.Contains(bEnv.HTML, "Top-secret draft") || !strings.Contains(bEnv.HTML, `data-viewer="bob"`) {
				t.Fatalf("cross-user state leaked in Bob's patch: %s", bEnv.HTML)
			}
			sawPublicMsgOnBob = true
			break
		}
	}
	if !sawPublicMsgOnBob {
		t.Fatalf("expected Bob to receive room broadcast patch with Alice's posted message")
	}

	// Bob (viewer role) attempts ClearBoard -> forbidden_action
	_ = wsBob.WriteJSON(live.Envelope{Version: 2, Type: "action", ID: "board-team:alpha", Action: "ClearBoard"})
	var bobClearAck live.Envelope
	for i := 0; i < 4; i++ {
		_ = wsBob.ReadJSON(&bobClearAck)
		if bobClearAck.Type == "ack" {
			break
		}
	}
	if bobClearAck.ErrorCode != "forbidden_action" {
		t.Fatalf("expected Bob ClearBoard to fail with forbidden_action, got %+v", bobClearAck)
	}

	// --- Demo 7: Disconnect / Reconnect State Recovery ---
	jarP, _ := cookiejar.New(nil)
	hcP := &http.Client{Jar: jarP}
	pRes, err := hcP.Get(srv.URL + "/probe")
	if err != nil {
		t.Fatalf("GET /probe: %v", err)
	}
	pBytes, _ := io.ReadAll(pRes.Body)
	pRes.Body.Close()
	probeHTML := string(pBytes)
	probeCSRF := extractMetaContent(probeHTML, "live-csrf")
	initialSnap := extractComponentSnapshot(probeHTML, "probe-1")

	u, _ := url.Parse(srv.URL)
	var pCookies []string
	for _, c := range jarP.Cookies(u) {
		pCookies = append(pCookies, c.Name+"="+c.Value)
	}
	pHdr := make(http.Header)
	pHdr.Set("Cookie", strings.Join(pCookies, "; "))

	wsProbe1, err := live.DialWebSocketWithOptions("ws://"+u.Host+"/_live?csrf="+url.QueryEscape(probeCSRF), live.DialWebSocketOptions{Headers: pHdr, ReadTimeout: 2 * time.Second, WriteTimeout: 2 * time.Second})
	if err != nil {
		t.Fatalf("dial probe 1: %v", err)
	}
	_ = wsProbe1.WriteJSON(live.Envelope{Version: 2, Type: "mount", ID: "probe-1", Component: "reconnect-probe", Snapshot: initialSnap})
	var pAck live.Envelope
	_ = wsProbe1.ReadJSON(&pAck)

	_ = wsProbe1.WriteJSON(live.Envelope{Version: 2, Type: "action", ID: "probe-1", Action: "Advance", Params: map[string]any{"value": "phase-one"}})
	var step1Patch, step1Ack live.Envelope
	_ = wsProbe1.ReadJSON(&step1Patch)
	_ = wsProbe1.ReadJSON(&step1Ack)
	savedSnap := step1Patch.Snapshot

	// Abruptly disconnect socket 1 -> triggers server Unmount
	_ = wsProbe1.Close()
	time.Sleep(30 * time.Millisecond)
	if app.ProbeUnmounts.Load() < 1 {
		t.Fatalf("expected Unmount hook to fire upon disconnect")
	}

	// Reconnect on socket 2 using recovery_sync with savedSnap -> state seamlessly recovers at StepCount=1!
	wsProbe2, err := live.DialWebSocketWithOptions("ws://"+u.Host+"/_live?csrf="+url.QueryEscape(probeCSRF), live.DialWebSocketOptions{Headers: pHdr, ReadTimeout: 2 * time.Second, WriteTimeout: 2 * time.Second})
	if err != nil {
		t.Fatalf("dial probe 2: %v", err)
	}
	defer wsProbe2.Close()

	_ = wsProbe2.WriteJSON(live.Envelope{
		Version: 2,
		Type:    "recovery_sync",
		Components: []live.RecoveryItem{{
			ID:        "probe-1",
			Component: "reconnect-probe",
			Snapshot:  savedSnap,
			Revision:  step1Patch.Revision,
		}},
	})
	var recPatch, recAck live.Envelope
	_ = wsProbe2.ReadJSON(&recPatch)
	_ = wsProbe2.ReadJSON(&recAck)
	if !strings.Contains(recPatch.HTML, `data-step="1"`) || !strings.Contains(recPatch.HTML, `data-checkpoint="phase-one"`) {
		t.Fatalf("expected recovery_sync to restore step=1 (phase-one), got %s", recPatch.HTML)
	}

	// Continue advancing on recovered connection -> StepCount=2!
	_ = wsProbe2.WriteJSON(live.Envelope{Version: 2, Type: "action", ID: "probe-1", Action: "Advance", Params: map[string]any{"value": "phase-two"}})
	var step2Patch live.Envelope
	_ = wsProbe2.ReadJSON(&step2Patch)
	if !strings.Contains(step2Patch.HTML, `data-step="2"`) || !strings.Contains(step2Patch.HTML, `data-checkpoint="phase-two"`) {
		t.Fatalf("expected post-recovery action to advance to step=2, got %s", step2Patch.HTML)
	}
}

// TestHeadlessChromeBrowserHydrationAndAccessibility verifies real browser execution of ClientJS & ClientCSS
// when Google Chrome is available on the host machine.
func TestHeadlessChromeBrowserHydrationAndAccessibility(t *testing.T) {
	chromeBin := "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
	if _, err := os.Stat(chromeBin); err != nil {
		t.Skip("Google Chrome binary not installed at default macOS path; skipping headless DOM check")
	}

	app, err := showcase.NewShowcaseApp([]byte("headless-chrome-secret-key-32b!!"))
	if err != nil {
		t.Fatalf("NewShowcaseApp: %v", err)
	}
	srv := httptest.NewServer(app.Mux)
	defer srv.Close()
	defer app.Engine.Shutdown(context.Background())

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, chromeBin,
		"--headless=new",
		"--disable-gpu",
		"--no-first-run",
		"--no-default-browser-check",
		"--timeout=2000",
		"--virtual-time-budget=1500",
		"--dump-dom",
		srv.URL+"/",
	)
	out, err := cmd.CombinedOutput()
	dom := string(out)
	if err != nil && !strings.Contains(dom, "</html>") {
		if ctx.Err() == context.DeadlineExceeded {
			t.Skipf("skipping headless chrome DOM dump (sandbox/mach timeout): %v", err)
		}
		t.Fatalf("headless chrome failed: %v\n%s", err, dom)
	}

	// Verify ClientJS booted and injected centralized polite + assertive ARIA live regions
	if !strings.Contains(dom, `aria-live="polite"`) || !strings.Contains(dom, `role="alert"`) {
		t.Fatalf("expected ClientJS to boot and attach centralized ARIA live regions in real Chrome DOM")
	}
	// Verify all 5 components hydrated without disconnected error state
	if strings.Contains(dom, `data-live-disconnected="true"`) {
		t.Fatalf("expected real Chrome WebSocket connection to stay connected without data-live-disconnected")
	}
	if !strings.Contains(dom, "Fleet Service Health") || !strings.Contains(dom, `aria-sort="ascending"`) {
		t.Fatalf("expected accessible data table with aria-sort in Chrome DOM")
	}
}

// TestStandaloneWorkspaceEditorWorkflow verifies Demo 8: the authenticated WorkspaceEditorComponent
// running in the standalone showcase application over WebSocket with multi-tab and multi-user sync.
func TestStandaloneWorkspaceEditorWorkflow(t *testing.T) {
	app, err := showcase.NewShowcaseApp([]byte("showcase-workspace-secret-32byte!"))
	if err != nil {
		t.Fatalf("NewShowcaseApp: %v", err)
	}
	srv := httptest.NewServer(app.Mux)
	defer srv.Close()
	defer app.Engine.Shutdown(context.Background())

	connectWorkspace := func(user, tenant, role string) (*live.WSConn, string) {
		jar, _ := cookiejar.New(nil)
		hc := &http.Client{Jar: jar}
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/workspace?doc=doc-standalone", nil)
		req.Header.Set("X-Demo-User", user)
		req.Header.Set("X-Demo-Tenant", tenant)
		req.Header.Set("X-Demo-Role", role)
		resp, err := hc.Do(req)
		if err != nil {
			t.Fatalf("GET /workspace: %v", err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		htmlStr := string(b)
		csrf := extractMetaContent(htmlStr, "live-csrf")

		u, _ := url.Parse(srv.URL)
		var cookies []string
		for _, c := range jar.Cookies(u) {
			cookies = append(cookies, c.Name+"="+c.Value)
		}
		hdr := make(http.Header)
		hdr.Set("Cookie", strings.Join(cookies, "; "))
		hdr.Set("X-Demo-User", user)
		hdr.Set("X-Demo-Tenant", tenant)
		hdr.Set("X-Demo-Role", role)

		ws, err := live.DialWebSocketWithOptions("ws://"+u.Host+"/_live?csrf="+url.QueryEscape(csrf), live.DialWebSocketOptions{Headers: hdr, ReadTimeout: 2 * time.Second, WriteTimeout: 2 * time.Second})
		if err != nil {
			t.Fatalf("dial %s: %v", user, err)
		}
		return ws, htmlStr
	}

	wsAlice, htmlAlice := connectWorkspace("alice", "alpha", "lead")
	defer wsAlice.Close()
	wsBob, htmlBob := connectWorkspace("bob", "alpha", "lead")
	defer wsBob.Close()

	compID := "editor-doc-standalone"
	_ = wsAlice.WriteJSON(live.Envelope{Version: 2, Type: "mount", ID: compID, Component: "workspace-editor", Snapshot: extractComponentSnapshot(htmlAlice, compID)})
	var ackA live.Envelope
	_ = wsAlice.ReadJSON(&ackA)
	if ackA.Status != "mounted" {
		t.Fatalf("expected Alice mount ack, got %+v", ackA)
	}

	_ = wsBob.WriteJSON(live.Envelope{Version: 2, Type: "mount", ID: compID, Component: "workspace-editor", Snapshot: extractComponentSnapshot(htmlBob, compID)})
	var ackB live.Envelope
	_ = wsBob.ReadJSON(&ackB)
	if ackB.Status != "mounted" {
		t.Fatalf("expected Bob mount ack, got %+v", ackB)
	}

	// Alice submits valid SaveDocument over WebSocket
	_ = wsAlice.WriteJSON(live.Envelope{
		Version:  2,
		Type:     "action",
		ID:       compID,
		Action:   "SaveDocument",
		ActionID: "act-standalone-1",
		Revision: 1,
		Params: map[string]any{
			"title":   "Standalone Live Specification",
			"summary": "Verified standalone and MVC parity for WorkspaceEditorComponent.",
			"status":  "published",
		},
	})

	var patchB live.Envelope
	for i := 0; i < 4; i++ {
		if err := wsBob.ReadJSON(&patchB); err != nil {
			t.Fatalf("Bob read broadcast: %v", err)
		}
		if patchB.Type == "patch" && strings.Contains(patchB.HTML, "Standalone Live Specification") {
			break
		}
	}
	if !strings.Contains(patchB.HTML, "Standalone Live Specification") || !strings.Contains(patchB.HTML, `data-doc-version="2"`) {
		t.Fatalf("expected Bob to receive version 2 broadcast in standalone showcase, got: %s", patchB.HTML)
	}
}

// TestDemo9SkylineV3InteractiveFlightDeck verifies the interactive Skyline v0.3 Flight Deck
// (/skyline route, O(1) LiveStream[T] burst, 60fps AI Token Deltas, and FlightRecorder Time-Travel).
func TestDemo9SkylineV3InteractiveFlightDeck(t *testing.T) {
	app, err := showcase.NewShowcaseApp([]byte("showcase-skyline-deck-secret-32b!!"))
	if err != nil {
		t.Fatalf("NewShowcaseApp: %v", err)
	}
	srv := httptest.NewServer(app.Mux)
	defer srv.Close()
	defer app.Engine.Shutdown(context.Background())

	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}

	res, err := client.Get(srv.URL + "/skyline")
	if err != nil {
		t.Fatalf("GET /skyline: %v", err)
	}
	raw, _ := io.ReadAll(res.Body)
	res.Body.Close()
	htmlStr := string(raw)
	if res.StatusCode != http.StatusOK || !strings.Contains(htmlStr, "Skyline v0.3 Interactive Flight Deck") {
		t.Fatalf("unexpected /skyline response: %d", res.StatusCode)
	}
	if !strings.Contains(htmlStr, `data-live-chart="heatmap"`) || !strings.Contains(htmlStr, `role="separator"`) || !strings.Contains(htmlStr, `data-live-shortcut="Alt+A"`) {
		t.Fatalf("expected Thermosphere v0.9 SVG heatmap, split-pane separator, and shortcut chord in /skyline HTML")
	}

	csrf := extractMetaContent(htmlStr, "live-csrf")
	snap := extractComponentSnapshot(htmlStr, "demo-skyline")
	u, _ := url.Parse(srv.URL)
	var cookies []string
	for _, c := range jar.Cookies(u) {
		cookies = append(cookies, c.Name+"="+c.Value)
	}
	hdr := make(http.Header)
	hdr.Set("Cookie", strings.Join(cookies, "; "))

	ws, err := live.DialWebSocketWithOptions("ws://"+u.Host+"/_live?csrf="+url.QueryEscape(csrf), live.DialWebSocketOptions{
		Headers:      hdr,
		ReadTimeout:  2 * time.Second,
		WriteTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("DialWebSocket: %v", err)
	}
	defer ws.Close()

	_ = ws.WriteJSON(live.Envelope{Version: 2, Type: "mount", ID: "demo-skyline", Component: "skyline-deck", Snapshot: snap})
	var mountAck live.Envelope
	if err := ws.ReadJSON(&mountAck); err != nil || mountAck.Status != "mounted" {
		t.Fatalf("mount ack: %+v (%v)", mountAck, err)
	}

	// 1. Advance architecture stage (Revision 1 -> 2)
	_ = ws.WriteJSON(live.Envelope{Version: 2, Type: "action", ID: "demo-skyline", Action: "AdvanceArchitectureStage", ActionID: "sky-adv-1", Revision: 1})
	var stagePatch live.Envelope
	for i := 0; i < 4; i++ {
		var env live.Envelope
		if err := ws.ReadJSON(&env); err != nil {
			t.Fatalf("read stage patch: %v", err)
		}
		if env.Type == "patch" {
			stagePatch = env
		}
		if env.Type == "ack" && env.ActionID == "sky-adv-1" {
			break
		}
	}
	if !strings.Contains(stagePatch.HTML, "Stage 2: Active-Active ClusterMesh Replicated") {
		t.Fatalf("expected Stage 2 in patch HTML, got %s", stagePatch.HTML)
	}

	// 2. Trigger StreamBurst (O(1) LiveStream[T] items)
	_ = ws.WriteJSON(live.Envelope{Version: 2, Type: "action", ID: "demo-skyline", Action: "StreamBurst", ActionID: "sky-burst-1", Revision: stagePatch.Revision})
	var burstPatch live.Envelope
	for i := 0; i < 4; i++ {
		var env live.Envelope
		if err := ws.ReadJSON(&env); err != nil {
			t.Fatalf("read burst patch: %v", err)
		}
		if env.Type == "patch" {
			burstPatch = env
		}
		if env.Type == "ack" && env.ActionID == "sky-burst-1" {
			break
		}
	}
	if burstPatch.Effects == nil || len(burstPatch.Effects.Streams) != 3 {
		t.Fatalf("expected 3 LiveStream[T] effects in StreamBurst, got %+v", burstPatch.Effects)
	}

	// 3. Time-Travel back to Revision 1 via FlightRecorder
	if _, patched, err := app.Engine.TimeTravel(context.Background(), "demo-skyline", 1); err != nil || patched == 0 {
		t.Fatalf("TimeTravel to rev 1 failed: patched=%d err=%v", patched, err)
	}
	var ttPatch live.Envelope
	if err := ws.ReadJSON(&ttPatch); err != nil || !strings.Contains(ttPatch.HTML, "Stage 1: Baseline Zero-Dependency Core") {
		t.Fatalf("expected TimeTravel patch restoring Stage 1, got %+v (%v)", ttPatch, err)
	}
}

func TestDemo10ExobaseV10VectorFieldTreeAndPresence(t *testing.T) {
	app, err := showcase.NewShowcaseApp([]byte("showcase-exobase-v10-secret-32b!"))
	if err != nil {
		t.Fatalf("NewShowcaseApp: %v", err)
	}
	srv := httptest.NewServer(app.Mux)
	defer srv.Close()
	defer app.Engine.Shutdown(context.Background())

	app.Engine.Cursors().Update("comp:demo-skyline", live.CollaboratorCursor{
		ConnectionID:   "conn-ops-1",
		UserID:         "grace-hopper",
		DisplayName:    "Grace Hopper",
		Field:          "region-eu-central",
		SelectionStart: 0,
		SelectionEnd:   8,
		Typing:         true,
	})

	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	res, err := client.Get(srv.URL + "/skyline")
	if err != nil {
		t.Fatalf("GET /skyline: %v", err)
	}
	raw, _ := io.ReadAll(res.Body)
	res.Body.Close()
	htmlStr := string(raw)
	for _, want := range []string{
		`RawGo Live v1.0 Exobase`,
		`data-live-chart="vector-field"`,
		`role="tree"`,
		`data-live-presence-bar="comp:demo-skyline"`,
		`Grace Hopper`,
	} {
		if !strings.Contains(htmlStr, want) {
			t.Fatalf("expected /skyline HTML to contain %q", want)
		}
	}

	csrf := extractMetaContent(htmlStr, "live-csrf")
	snap := extractComponentSnapshot(htmlStr, "demo-skyline")
	u, _ := url.Parse(srv.URL)
	var cookies []string
	for _, c := range jar.Cookies(u) {
		cookies = append(cookies, c.Name+"="+c.Value)
	}
	hdr := make(http.Header)
	hdr.Set("Cookie", strings.Join(cookies, "; "))

	ws, err := live.DialWebSocketWithOptions("ws://"+u.Host+"/_live?csrf="+url.QueryEscape(csrf), live.DialWebSocketOptions{
		Headers:      hdr,
		ReadTimeout:  2 * time.Second,
		WriteTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("DialWebSocket: %v", err)
	}
	defer ws.Close()

	_ = ws.WriteJSON(live.Envelope{Version: 2, Type: "mount", ID: "demo-skyline", Component: "skyline-deck", Snapshot: snap})
	var mountAck live.Envelope
	if err := ws.ReadJSON(&mountAck); err != nil || mountAck.Status != "mounted" {
		t.Fatalf("mount ack: %+v (%v)", mountAck, err)
	}

	// Expand collapsed EU-Central Sovereign Shard node over WebSocket
	_ = ws.WriteJSON(live.Envelope{
		Version:  2,
		Type:     "action",
		ID:       "demo-skyline",
		Action:   "ToggleTreeNode",
		ActionID: "exo-tree-toggle-1",
		Revision: 1,
		Params:   map[string]any{"nodeId": "region-eu-central"},
	})
	var treePatch live.Envelope
	for i := 0; i < 4; i++ {
		var env live.Envelope
		if err := ws.ReadJSON(&env); err != nil {
			t.Fatalf("read tree patch: %v", err)
		}
		if env.Type == "patch" {
			treePatch = env
		}
		if env.Type == "ack" && env.ActionID == "exo-tree-toggle-1" {
			break
		}
	}
	if !strings.Contains(treePatch.HTML, `id="skyline-exobase-tree-item-region-eu-central" role="treeitem" tabindex="0"`) ||
		!strings.Contains(treePatch.HTML, `aria-expanded="true"`) {
		t.Fatalf("expected ToggleTreeNode patch to expand and focus region-eu-central, got:\n%s", treePatch.HTML)
	}
}

func TestDemo11MagnetosphereV11ContourTreeGridAndCommandDialog(t *testing.T) {
	app, err := showcase.NewShowcaseApp([]byte("showcase-magnetosphere-v11-32b!!"))
	if err != nil {
		t.Fatalf("NewShowcaseApp: %v", err)
	}
	srv := httptest.NewServer(app.Mux)
	defer srv.Close()
	defer app.Engine.Shutdown(context.Background())

	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	res, err := client.Get(srv.URL + "/skyline")
	if err != nil {
		t.Fatalf("GET /skyline: %v", err)
	}
	raw, _ := io.ReadAll(res.Body)
	res.Body.Close()
	htmlStr := string(raw)
	for _, want := range []string{
		`v1.1 Magnetosphere`,
		`data-live-chart="contour-isoline"`,
		`role="treegrid"`,
		`command="show-modal"`,
		`closedby="any"`,
	} {
		if !strings.Contains(htmlStr, want) {
			t.Fatalf("expected /skyline HTML to contain %q", want)
		}
	}

	// Verify 100/100 WCAG 2.2 AA audit on demo-skyline with Magnetosphere v1.1 widgets mounted
	audit, ok := app.Engine.AuditComponent("demo-skyline")
	if !ok || !audit.Passed || audit.Score != 100 {
		t.Fatalf("expected 100/100 WCAG 2.2 AA audit on demo-skyline, got ok=%v %+v", ok, audit)
	}

	csrf := extractMetaContent(htmlStr, "live-csrf")
	snap := extractComponentSnapshot(htmlStr, "demo-skyline")
	u, _ := url.Parse(srv.URL)
	var cookies []string
	for _, c := range jar.Cookies(u) {
		cookies = append(cookies, c.Name+"="+c.Value)
	}
	hdr := make(http.Header)
	hdr.Set("Cookie", strings.Join(cookies, "; "))

	ws, err := live.DialWebSocketWithOptions("ws://"+u.Host+"/_live?csrf="+url.QueryEscape(csrf), live.DialWebSocketOptions{
		Headers:      hdr,
		ReadTimeout:  2 * time.Second,
		WriteTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("DialWebSocket: %v", err)
	}
	defer ws.Close()

	_ = ws.WriteJSON(live.Envelope{Version: 2, Type: "mount", ID: "demo-skyline", Component: "skyline-deck", Snapshot: snap})
	var mountAck live.Envelope
	if err := ws.ReadJSON(&mountAck); err != nil || mountAck.Status != "mounted" {
		t.Fatalf("mount ack: %+v (%v)", mountAck, err)
	}

	// 1. Expand collapsed EU-Central Sovereign Ring row inside Magnetosphere TreeGrid
	_ = ws.WriteJSON(live.Envelope{
		Version:  2,
		Type:     "action",
		ID:       "demo-skyline",
		Action:   "ToggleTreeGridRow",
		ActionID: "mag-tg-1",
		Revision: 1,
		Params:   map[string]any{"rowId": "tg-eu-sovereign"},
	})
	var tgPatch live.Envelope
	for i := 0; i < 4; i++ {
		var env live.Envelope
		if err := ws.ReadJSON(&env); err != nil {
			t.Fatalf("read treegrid patch: %v", err)
		}
		if env.Type == "patch" {
			tgPatch = env
		}
		if env.Type == "ack" && env.ActionID == "mag-tg-1" {
			break
		}
	}
	if !strings.Contains(tgPatch.HTML, "Frankfurt AZ-1 Voter") {
		t.Fatalf("expected ToggleTreeGridRow patch to reveal Frankfurt AZ-1 Voter, got:\n%s", tgPatch.HTML)
	}

	// 2. Execute Command Palette action over WebSocket
	_ = ws.WriteJSON(live.Envelope{
		Version:  2,
		Type:     "action",
		ID:       "demo-skyline",
		Action:   "ExecutePaletteCommand",
		ActionID: "mag-cmd-1",
		Revision: tgPatch.Revision,
		Params:   map[string]any{"command": "advance-stage"},
	})
	var cmdPatch live.Envelope
	for i := 0; i < 4; i++ {
		var env live.Envelope
		if err := ws.ReadJSON(&env); err != nil {
			t.Fatalf("read command patch: %v", err)
		}
		if env.Type == "patch" {
			cmdPatch = env
		}
		if env.Type == "ack" && env.ActionID == "mag-cmd-1" {
			break
		}
	}
	if !strings.Contains(cmdPatch.HTML, "Stage 2: Active-Active ClusterMesh Replicated") ||
		!strings.Contains(cmdPatch.HTML, "advance-stage") {
		t.Fatalf("expected ExecutePaletteCommand to advance stage, got:\n%s", cmdPatch.HTML)
	}
}

func TestDemo12HeliosphereV12SankeyInspectorPopoverAndWorkbenchTabs(t *testing.T) {
	app, err := showcase.NewShowcaseApp([]byte("showcase-heliosphere-v12-32byte!"))
	if err != nil {
		t.Fatalf("NewShowcaseApp: %v", err)
	}
	srv := httptest.NewServer(app.Mux)
	defer srv.Close()
	defer app.Engine.Shutdown(context.Background())

	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	res, err := client.Get(srv.URL + "/skyline")
	if err != nil {
		t.Fatalf("GET /skyline: %v", err)
	}
	raw, _ := io.ReadAll(res.Body)
	res.Body.Close()
	htmlStr := string(raw)
	for _, want := range []string{
		`v1.2 Heliosphere`,
		`data-live-chart="sankey-flow"`,
		`popovertarget="skyline-heliosphere-inspector"`,
		`popover="auto"`,
		`focusgroup="tablist nomemory"`,
		`hidden="until-found"`,
		`HeliosphereDeepSearchToken-9942`,
	} {
		if !strings.Contains(htmlStr, want) {
			t.Fatalf("expected /skyline HTML to contain %q", want)
		}
	}

	audit, ok := app.Engine.AuditComponent("demo-skyline")
	if !ok || !audit.Passed || audit.Score != 100 {
		t.Fatalf("expected 100/100 WCAG 2.2 AA audit on demo-skyline with Heliosphere v1.2, got ok=%v %+v", ok, audit)
	}

	csrf := extractMetaContent(htmlStr, "live-csrf")
	snap := extractComponentSnapshot(htmlStr, "demo-skyline")
	u, _ := url.Parse(srv.URL)
	var cookies []string
	for _, c := range jar.Cookies(u) {
		cookies = append(cookies, c.Name+"="+c.Value)
	}
	hdr := make(http.Header)
	hdr.Set("Cookie", strings.Join(cookies, "; "))

	ws, err := live.DialWebSocketWithOptions("ws://"+u.Host+"/_live?csrf="+url.QueryEscape(csrf), live.DialWebSocketOptions{
		Headers:      hdr,
		ReadTimeout:  2 * time.Second,
		WriteTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("DialWebSocket: %v", err)
	}
	defer ws.Close()

	_ = ws.WriteJSON(live.Envelope{Version: 2, Type: "mount", ID: "demo-skyline", Component: "skyline-deck", Snapshot: snap})
	var mountAck live.Envelope
	if err := ws.ReadJSON(&mountAck); err != nil || mountAck.Status != "mounted" {
		t.Fatalf("mount ack: %+v (%v)", mountAck, err)
	}

	// Switch Heliosphere Workbench active tab over WebSocket
	_ = ws.WriteJSON(live.Envelope{
		Version:  2,
		Type:     "action",
		ID:       "demo-skyline",
		Action:   "SelectHelioTab",
		ActionID: "helio-tab-1",
		Revision: 1,
		Params:   map[string]any{"tabId": "search-archive"},
	})
	var tabPatch live.Envelope
	for i := 0; i < 4; i++ {
		var env live.Envelope
		if err := ws.ReadJSON(&env); err != nil {
			t.Fatalf("read heliosphere tab patch: %v", err)
		}
		if env.Type == "patch" {
			tabPatch = env
		}
		if env.Type == "ack" && env.ActionID == "helio-tab-1" {
			break
		}
	}
	if !strings.Contains(tabPatch.HTML, `data-live-tab-id="search-archive" data-live-panel-id="skyline-heliosphere-tabs-panel-search-archive" aria-selected="true" tabindex="0" focusgroupstart`) {
		t.Fatalf("expected SelectHelioTab to activate search-archive tab, got:\n%s", tabPatch.HTML)
	}
}



