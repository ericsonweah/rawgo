// Package admin — V8 Server-Driven SPA (SDSPA), Real-Time SSE Event Hub, and Multi-Operator Edit Locks.
//
// Provenance note (AGENTS.md Independent Primitive Architecture):
// primitives/admin implements RawGo's canonical X-RawGo-SPA / data-sdspa-outlet / <template data-sdspa-oob>
// wire protocol natively using 100% Go standard library packages, maintaining zero imports of sibling
// primitives (primitives/sdspa, primitives/live, primitives/nexosjs) while remaining wire-compatible with
// both standalone net/http composition and RawGo MVC's app.SDSPA / app.LiveEngine / Nexos epoch headers.
package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Canonical SDSPA HTTP request and response headers spoken natively by Panel.
const (
	AdminSPAHeader         = "X-RawGo-SPA"
	AdminLegacySPAHeader   = "X-RawNode-SPA"
	AdminSPAOutletsHeader  = "X-RawGo-SPA-Outlets"
	AdminSPAFragmentHeader = "X-RawGo-Fragment"
	AdminSPALayoutHeader   = "X-RawGo-SPA-Layout"
	AdminSPAVersionHeader  = "X-RawGo-SPA-Version"
	AdminSPAPrefetchHeader = "X-RawGo-Prefetch"
	AdminSPAEpochHeader    = "X-RawGo-SPA-Epoch"

	AdminSPAURLHeader      = "X-RawGo-SPA-URL"
	AdminSPATitleHeader    = "X-RawGo-SPA-Title"
	AdminSPAReloadHeader   = "X-RawGo-SPA-Reload"
	AdminSPALocationHeader = "X-RawGo-SPA-Location"
	AdminSPACacheHeader    = "X-RawGo-SPA-Cache"
	AdminSPAPartialHeader  = "X-RawGo-SPA-Partial"

	AdminSPAVersionValue = "admin-v8"
	defaultEditLockTTL   = 150 * time.Second
)

// ErrCrossSiteSubrequest indicates a cross-site Fetch Metadata violation on an SDSPA/SSE subrequest.
var ErrCrossSiteSubrequest = errors.New("admin: cross-site SDSPA or SSE subrequest forbidden")

// ContentEditLock represents an active WordPress-class editorial lock (_edit_lock) on a content item.
type ContentEditLock struct {
	TenantID    string    `json:"tenant_id,omitempty"`
	ContentType string    `json:"content_type"`
	ContentID   string    `json:"content_id"`
	UserID      string    `json:"user_id"`
	UserName    string    `json:"user_name"`
	AcquiredAt  time.Time `json:"acquired_at"`
	ExpiresAt   time.Time `json:"expires_at"`
}

// AdminRealtimeEvent describes a real-time Server-Sent Event pushed to connected operators and MVC hooks.
type AdminRealtimeEvent struct {
	ID           uint64           `json:"id"`
	TenantID     string           `json:"tenant_id,omitempty"`
	Topic        string           `json:"topic"`
	Type         string           `json:"type"` // oob | invalidate | lock_updated | lock_taken_over | epoch_revoked | activity
	Target       string           `json:"target,omitempty"`
	Swap         string           `json:"swap,omitempty"` // morph | innerHTML | outerHTML
	HTML         string           `json:"html,omitempty"`
	URL          string           `json:"url,omitempty"`
	Revalidate   bool             `json:"revalidate,omitempty"`
	ContentType  string           `json:"content_type,omitempty"`
	ContentID    string           `json:"content_id,omitempty"`
	ActorID      string           `json:"actor_id,omitempty"`
	ActorName    string           `json:"actor_name,omitempty"`
	TargetUserID string           `json:"target_user_id,omitempty"`
	SessionEpoch int              `json:"session_epoch,omitempty"`
	Message      string           `json:"message,omitempty"`
	Lock         *ContentEditLock `json:"lock,omitempty"`
	Timestamp    int64            `json:"ts"`
}

// AdminSDSPAStats exposes operational telemetry for SDSPA partial navigation and real-time SSE streams.
type AdminSDSPAStats struct {
	TotalRequests      uint64 `json:"total_requests"`
	SPANavigations     uint64 `json:"spa_navigations"`
	PrefetchRequests   uint64 `json:"prefetch_requests"`
	PartialExtractions uint64 `json:"partial_extractions"`
	BytesSaved         uint64 `json:"bytes_saved"`
	CrossSiteBlocked   uint64 `json:"cross_site_blocked"`
	ActiveSSEClients   int64  `json:"active_sse_clients"`
	PublishedEvents    uint64 `json:"published_events"`
}

type adminSSEClient struct {
	id       uint64
	userID   string
	tenantID string
	topics   map[string]struct{}
	sendCh   chan []byte
	doneCh   chan struct{}
	once     sync.Once
}

func (c *adminSSEClient) close() {
	c.once.Do(func() {
		close(c.doneCh)
	})
}

type adminSSEReplayItem struct {
	id       uint64
	tenantID string
	topic    string
	frame    []byte
}

type adminRealtimeHub struct {
	mu           sync.RWMutex
	clients      map[uint64]*adminSSEClient
	locks        map[string]ContentEditLock
	replay       []adminSSEReplayItem
	hooks        []func(AdminRealtimeEvent)
	replayCap    int
	maxClients   int
	sendBufSize  int
	heartbeat    time.Duration
	nextClientID atomic.Uint64
	nextEventID  atomic.Uint64
	closed       atomic.Bool

	totalRequests      atomic.Uint64
	spaNavigations     atomic.Uint64
	prefetchRequests   atomic.Uint64
	partialExtractions atomic.Uint64
	bytesSaved         atomic.Uint64
	crossSiteBlocked   atomic.Uint64
	activeClients      atomic.Int64
	publishedEvents    atomic.Uint64
}

func newAdminRealtimeHub() *adminRealtimeHub {
	return &adminRealtimeHub{
		clients:     make(map[uint64]*adminSSEClient),
		locks:       make(map[string]ContentEditLock),
		replay:      make([]adminSSEReplayItem, 0, 128),
		replayCap:   128,
		maxClients:  512,
		sendBufSize: 32,
		heartbeat:   20 * time.Second,
	}
}

func contentLockKey(tenantID, contentType, contentID string) string {
	return strings.TrimSpace(tenantID) + "::" + Slugify(contentType) + "::" + strings.TrimSpace(contentID)
}

// SDSPAStats returns a snapshot of SDSPA navigation, byte-reduction, and SSE real-time counters.
func (p *Panel) SDSPAStats() AdminSDSPAStats {
	if p == nil || p.rtHub == nil {
		return AdminSDSPAStats{}
	}
	return AdminSDSPAStats{
		TotalRequests:      p.rtHub.totalRequests.Load(),
		SPANavigations:     p.rtHub.spaNavigations.Load(),
		PrefetchRequests:   p.rtHub.prefetchRequests.Load(),
		PartialExtractions: p.rtHub.partialExtractions.Load(),
		BytesSaved:         p.rtHub.bytesSaved.Load(),
		CrossSiteBlocked:   p.rtHub.crossSiteBlocked.Load(),
		ActiveSSEClients:   p.rtHub.activeClients.Load(),
		PublishedEvents:    p.rtHub.publishedEvents.Load(),
	}
}

// OnRealtimeEvent registers an observer invoked synchronously whenever Panel publishes a real-time event.
// MVC packs use this to bridge Admin events onto app.Events, app.SDSPA.PushOOB, and app.LiveEngine rooms.
func (p *Panel) OnRealtimeEvent(fn func(AdminRealtimeEvent)) {
	if p == nil || p.rtHub == nil || fn == nil {
		return
	}
	p.rtHub.mu.Lock()
	p.rtHub.hooks = append(p.rtHub.hooks, fn)
	p.rtHub.mu.Unlock()
}

// Shutdown gracefully closes all active Admin SSE streams.
func (p *Panel) Shutdown(_ context.Context) error {
	if p == nil || p.rtHub == nil {
		return nil
	}
	p.rtHub.closed.Store(true)
	p.rtHub.mu.Lock()
	for _, cl := range p.rtHub.clients {
		cl.close()
	}
	p.rtHub.mu.Unlock()
	return nil
}

// PublishRealtimeEvent assigns a monotonic event ID, stores the frame in the bounded replay ring,
// fans out to matching tenant-authorized SSE clients, and notifies registered MVC hooks.
func (p *Panel) PublishRealtimeEvent(ev AdminRealtimeEvent) int {
	if p == nil || p.rtHub == nil || p.rtHub.closed.Load() {
		return 0
	}
	if strings.TrimSpace(ev.Topic) == "" {
		ev.Topic = "admin"
	}
	if strings.TrimSpace(ev.Type) == "" {
		ev.Type = "activity"
	}
	id := p.rtHub.nextEventID.Add(1)
	ev.ID = id
	if ev.Timestamp == 0 {
		ev.Timestamp = time.Now().UTC().UnixMilli()
	}

	rawJSON, err := json.Marshal(ev)
	if err != nil {
		return 0
	}
	frame := formatAdminSSEFrame(id, ev.Type, rawJSON)

	p.rtHub.mu.Lock()
	if len(p.rtHub.replay) >= p.rtHub.replayCap {
		copy(p.rtHub.replay, p.rtHub.replay[1:])
		p.rtHub.replay[len(p.rtHub.replay)-1] = adminSSEReplayItem{id: id, tenantID: ev.TenantID, topic: ev.Topic, frame: frame}
	} else {
		p.rtHub.replay = append(p.rtHub.replay, adminSSEReplayItem{id: id, tenantID: ev.TenantID, topic: ev.Topic, frame: frame})
	}
	var matched []*adminSSEClient
	for _, cl := range p.rtHub.clients {
		if ev.TenantID != "" && cl.tenantID != "" && ev.TenantID != cl.tenantID {
			continue
		}
		_, okTopic := cl.topics[ev.Topic]
		_, okGlobal := cl.topics["admin"]
		if okTopic || okGlobal {
			matched = append(matched, cl)
		}
	}
	hooks := slices.Clone(p.rtHub.hooks)
	p.rtHub.mu.Unlock()

	delivered := 0
	for _, cl := range matched {
		select {
		case cl.sendCh <- frame:
			delivered++
		default:
			// Drop frame for slow consumer without blocking publisher goroutines
		}
	}
	p.rtHub.publishedEvents.Add(1)

	for _, hk := range hooks {
		hk(ev)
	}
	return delivered
}

func formatAdminSSEFrame(id uint64, eventType string, payload []byte) []byte {
	var b strings.Builder
	b.Grow(len(payload) + 48)
	b.WriteString("id: ")
	b.WriteString(strconv.FormatUint(id, 10))
	b.WriteByte('\n')
	b.WriteString("event: ")
	b.WriteString(sanitizeHeaderASCII(eventType))
	b.WriteByte('\n')
	b.WriteString("data: ")
	b.Write(payload)
	b.WriteString("\n\n")
	return []byte(b.String())
}

// --- Multi-Operator Content Edit Locks (_edit_lock Parity + Take Over) ---

// AcquireContentLock attempts to acquire or refresh an editorial lock on (tenantID, contentType, contentID).
// Returns (lock, true) when acquired/held by pr, or (holderLock, false) when held by another operator and !takeOver.
func (p *Panel) AcquireContentLock(tenantID, contentType, contentID string, pr *Principal, takeOver bool) (ContentEditLock, bool) {
	cType := Slugify(contentType)
	cID := strings.TrimSpace(contentID)
	if p == nil || p.rtHub == nil || cType == "" || cID == "" || pr == nil || strings.TrimSpace(pr.ID) == "" {
		return ContentEditLock{}, true
	}
	tid := strings.TrimSpace(tenantID)
	if tid == "" {
		tid = pr.TenantID
	}
	uName := strings.TrimSpace(pr.Name)
	if uName == "" {
		uName = pr.ID
	}
	now := time.Now().UTC()
	key := contentLockKey(tid, cType, cID)

	p.rtHub.mu.Lock()
	existing, exists := p.rtHub.locks[key]
	if exists && existing.ExpiresAt.After(now) && existing.UserID != pr.ID && !takeOver {
		p.rtHub.mu.Unlock()
		return existing, false
	}
	wasTakenOver := exists && existing.ExpiresAt.After(now) && existing.UserID != pr.ID && takeOver
	prevHolder := existing.UserID

	acquiredAt := now
	if exists && existing.UserID == pr.ID && existing.ExpiresAt.After(now) {
		acquiredAt = existing.AcquiredAt
	}
	next := ContentEditLock{
		TenantID:    tid,
		ContentType: cType,
		ContentID:   cID,
		UserID:      pr.ID,
		UserName:    uName,
		AcquiredAt:  acquiredAt,
		ExpiresAt:   now.Add(defaultEditLockTTL),
	}
	p.rtHub.locks[key] = next
	p.rtHub.mu.Unlock()

	cp := next
	evType := "lock_updated"
	msg := fmt.Sprintf("%s is editing %s", uName, cID)
	if wasTakenOver {
		evType = "lock_taken_over"
		msg = fmt.Sprintf("%s took over editing from %s", uName, prevHolder)
	}
	p.PublishRealtimeEvent(AdminRealtimeEvent{
		TenantID:     tid,
		Topic:        "admin",
		Type:         evType,
		ContentType:  cType,
		ContentID:    cID,
		ActorID:      pr.ID,
		ActorName:    uName,
		TargetUserID: prevHolder,
		Message:      msg,
		Lock:         &cp,
	})
	return next, true
}

// HeartbeatContentLock extends an existing editorial lock owned by pr, or acquires it if unlocked.
func (p *Panel) HeartbeatContentLock(tenantID, contentType, contentID string, pr *Principal) (ContentEditLock, bool) {
	return p.AcquireContentLock(tenantID, contentType, contentID, pr, false)
}

// ReleaseContentLock releases an editorial lock when held by userID (or unconditionally if userID == "").
func (p *Panel) ReleaseContentLock(tenantID, contentType, contentID, userID string) bool {
	if p == nil || p.rtHub == nil {
		return false
	}
	cType := Slugify(contentType)
	cID := strings.TrimSpace(contentID)
	tid := strings.TrimSpace(tenantID)
	key := contentLockKey(tid, cType, cID)

	p.rtHub.mu.Lock()
	cur, ok := p.rtHub.locks[key]
	if !ok {
		p.rtHub.mu.Unlock()
		return false
	}
	if userID != "" && cur.UserID != userID {
		p.rtHub.mu.Unlock()
		return false
	}
	delete(p.rtHub.locks, key)
	p.rtHub.mu.Unlock()

	p.PublishRealtimeEvent(AdminRealtimeEvent{
		TenantID:    tid,
		Topic:       "admin",
		Type:        "lock_updated",
		ContentType: cType,
		ContentID:   cID,
		ActorID:     userID,
		Lock:        nil,
	})
	return true
}

// GetContentLock returns the active unexpired ContentEditLock for (tenantID, contentType, contentID), if any.
func (p *Panel) GetContentLock(tenantID, contentType, contentID string) (ContentEditLock, bool) {
	if p == nil || p.rtHub == nil {
		return ContentEditLock{}, false
	}
	now := time.Now().UTC()
	key := contentLockKey(tenantID, contentType, contentID)
	p.rtHub.mu.RLock()
	lk, ok := p.rtHub.locks[key]
	p.rtHub.mu.RUnlock()
	if !ok || !lk.ExpiresAt.After(now) {
		return ContentEditLock{}, false
	}
	return lk, true
}

// ActiveContentLocks returns a map of contentID -> ContentEditLock for all unexpired locks of contentType in tenantID.
func (p *Panel) ActiveContentLocks(tenantID, contentType string) map[string]ContentEditLock {
	out := make(map[string]ContentEditLock)
	if p == nil || p.rtHub == nil {
		return out
	}
	tid := strings.TrimSpace(tenantID)
	cType := Slugify(contentType)
	now := time.Now().UTC()

	p.rtHub.mu.Lock()
	for k, lk := range p.rtHub.locks {
		if !lk.ExpiresAt.After(now) {
			delete(p.rtHub.locks, k)
			continue
		}
		if (tid == "" || lk.TenantID == "" || lk.TenantID == tid) && (cType == "" || lk.ContentType == cType) {
			out[lk.ContentID] = lk
		}
	}
	p.rtHub.mu.Unlock()
	return out
}

// --- Real-Time Event Triggers for Comments, CMS, Back-Office & Session Epochs ---

func (p *Panel) renderTopbarCommentsItemHTML(pendingCount int) string {
	return fmt.Sprintf(
		`<li id="wp-admin-bar-comments"><a class="ab-item" href="%s/comments" aria-label="%d comments awaiting moderation">%s<span class="ab-pending-count">%d</span></a></li>`,
		html.EscapeString(p.prefix), pendingCount, wpMenuSVG("comments"), pendingCount,
	)
}

func (p *Panel) emitModerationCounterOOB(tenantID string) {
	if p == nil || p.cfg.DisableCMS {
		return
	}
	cnt := p.countPendingCommentsForTenant(tenantID)
	p.PublishRealtimeEvent(AdminRealtimeEvent{
		TenantID: tenantID,
		Topic:    "admin",
		Type:     "oob",
		Target:   "#wp-admin-bar-comments",
		Swap:     "outerHTML",
		HTML:     p.renderTopbarCommentsItemHTML(cnt),
	})
	p.PublishRealtimeEvent(AdminRealtimeEvent{
		TenantID:   tenantID,
		Topic:      "admin",
		Type:       "invalidate",
		URL:        p.prefix + "/comments",
		Revalidate: true,
	})
}

func (p *Panel) emitRealtimeCommentSubmitted(cmt Comment) {
	p.emitModerationCounterOOB(cmt.TenantID)
	if cmt.Status != "spam" {
		p.PublishRealtimeEvent(AdminRealtimeEvent{
			TenantID:    cmt.TenantID,
			Topic:       "admin",
			Type:        "activity",
			ContentType: cmt.ContentType,
			ContentID:   cmt.ContentID,
			ActorName:   cmt.AuthorName,
			URL:         p.prefix + "/comments",
			Message:     fmt.Sprintf("New comment by %s on %q (%s)", cmt.AuthorName, cmt.ContentTitle, cmt.Status),
		})
	}
}

func (p *Panel) emitRealtimeForAudit(pr *Principal, event, resource, recordID, summary string) {
	if p == nil || p.rtHub == nil {
		return
	}
	tid := ""
	actorID := ""
	actorName := ""
	if pr != nil {
		tid = pr.TenantID
		actorID = pr.ID
		actorName = pr.Name
	}

	switch {
	case strings.HasPrefix(event, "comments.") || resource == "comments":
		p.emitModerationCounterOOB(tid)

	case strings.HasPrefix(resource, "cms:"):
		cType := strings.TrimPrefix(resource, "cms:")
		p.PublishRealtimeEvent(AdminRealtimeEvent{
			TenantID:    tid,
			Topic:       "admin",
			Type:        "invalidate",
			URL:         p.prefix + "/cms/" + cType,
			Revalidate:  true,
			ContentType: cType,
			ContentID:   recordID,
			ActorID:     actorID,
			ActorName:   actorName,
			Message:     summary,
		})

	case strings.HasPrefix(event, "resource."):
		p.PublishRealtimeEvent(AdminRealtimeEvent{
			TenantID:   tid,
			Topic:      "admin",
			Type:       "invalidate",
			URL:        p.prefix + "/resources/" + resource,
			Revalidate: true,
			ActorID:    actorID,
			ActorName:  actorName,
			Message:    summary,
		})

	case strings.HasPrefix(event, "acf."):
		p.PublishRealtimeEvent(AdminRealtimeEvent{
			TenantID:   tid,
			Topic:      "admin",
			Type:       "invalidate",
			URL:        p.prefix + "/acf",
			Revalidate: true,
			ActorID:    actorID,
			ActorName:  actorName,
			Message:    summary,
		})

	case strings.HasPrefix(event, "user.") || strings.HasPrefix(event, "users."):
		ep := 0
		if p.cms != nil && recordID != "" {
			p.cms.mu.RLock()
			if u, ok := p.cms.Users[recordID]; ok {
				ep = u.SessionEpoch
				if u.Status == "suspended" || u.Status == "disabled" {
					ep = max(ep+1, 1)
				}
			} else if strings.HasSuffix(event, ".deleted") {
				ep = 999999
			}
			p.cms.mu.RUnlock()
		}
		if strings.HasSuffix(event, ".sessions_revoked") || strings.HasSuffix(event, ".deleted") || ep > 0 {
			p.PublishRealtimeEvent(AdminRealtimeEvent{
				TenantID:     tid,
				Topic:        "admin",
				Type:         "epoch_revoked",
				TargetUserID: recordID,
				SessionEpoch: ep,
				ActorID:      actorID,
				Message:      summary,
			})
		}
		p.PublishRealtimeEvent(AdminRealtimeEvent{
			TenantID:   tid,
			Topic:      "admin",
			Type:       "invalidate",
			URL:        p.prefix + "/users",
			Revalidate: true,
		})
	}
}

// --- Real-Time SSE Endpoint & Locks JSON API ---

func (p *Panel) serveRealtimeSSE(w http.ResponseWriter, r *http.Request, pr *Principal) {
	if p.rtHub == nil || p.rtHub.closed.Load() {
		http.Error(w, "realtime hub shutting down", http.StatusServiceUnavailable)
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	tid := effectiveTenantID(pr, true)
	uid := ""
	if pr != nil {
		uid = pr.ID
	}
	topics := map[string]struct{}{"admin": {}}
	for _, raw := range r.URL.Query()["topic"] {
		for _, part := range strings.Split(raw, ",") {
			clean := strings.TrimSpace(part)
			if clean != "" && len(clean) <= 96 && !hasControlASCII(clean) {
				topics[clean] = struct{}{}
			}
		}
	}

	cl := &adminSSEClient{
		id:       p.rtHub.nextClientID.Add(1),
		userID:   uid,
		tenantID: tid,
		topics:   topics,
		sendCh:   make(chan []byte, p.rtHub.sendBufSize),
		doneCh:   make(chan struct{}),
	}

	lastIDStr := strings.TrimSpace(r.Header.Get("Last-Event-ID"))
	if lastIDStr == "" {
		lastIDStr = strings.TrimSpace(r.URL.Query().Get("lastEventId"))
	}
	lastID, hasLast := uint64(0), false
	if lastIDStr != "" {
		if parsed, err := strconv.ParseUint(lastIDStr, 10, 64); err == nil {
			lastID = parsed
			hasLast = true
		}
	}

	var replayFrames [][]byte
	p.rtHub.mu.Lock()
	if len(p.rtHub.clients) >= p.rtHub.maxClients {
		p.rtHub.mu.Unlock()
		http.Error(w, "too many active SSE clients", http.StatusServiceUnavailable)
		return
	}
	p.rtHub.clients[cl.id] = cl
	p.rtHub.activeClients.Add(1)
	if hasLast {
		for _, item := range p.rtHub.replay {
			if item.id <= lastID {
				continue
			}
			if item.tenantID != "" && tid != "" && item.tenantID != tid {
				continue
			}
			if _, okT := topics[item.topic]; okT {
				replayFrames = append(replayFrames, item.frame)
			}
		}
	}
	p.rtHub.mu.Unlock()

	defer func() {
		cl.close()
		p.rtHub.mu.Lock()
		if _, exists := p.rtHub.clients[cl.id]; exists {
			delete(p.rtHub.clients, cl.id)
			p.rtHub.activeClients.Add(-1)
		}
		p.rtHub.mu.Unlock()
	}()

	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache, no-store, must-revalidate")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	h.Set(AdminSPAEpochHeader, strconv.Itoa(principalSessionEpoch(p, pr)))
	w.WriteHeader(http.StatusOK)

	helloJSON, _ := json.Marshal(map[string]any{
		"status":        "connected",
		"user_id":       uid,
		"session_epoch": principalSessionEpoch(p, pr),
		"version":       AdminSPAVersionValue,
	})
	_, _ = w.Write([]byte("event: connected\ndata: " + string(helloJSON) + "\n\n"))
	for _, fr := range replayFrames {
		_, _ = w.Write(fr)
	}
	flusher.Flush()

	// Support immediate return in one-shot readiness probes (?once=1)
	if r.URL.Query().Get("once") == "1" {
		return
	}

	ticker := time.NewTicker(p.rtHub.heartbeat)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-cl.doneCh:
			return
		case frame := <-cl.sendCh:
			if _, err := w.Write(frame); err != nil {
				return
			}
			flusher.Flush()
		case <-ticker.C:
			if acctErr := p.enforceAccountActive(pr); acctErr != nil {
				_, _ = w.Write([]byte("event: session_expired\ndata: {\"reload\":true}\n\n"))
				flusher.Flush()
				return
			}
			if _, err := w.Write([]byte(": heartbeat\n\n")); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (p *Panel) serveV8RealtimeAndLocksAPI(w http.ResponseWriter, r *http.Request, pr *Principal, segs []string) bool {
	if len(segs) == 0 {
		return false
	}
	tid := effectiveTenantID(pr, true)

	// GET /admin/api/realtime/stats
	if len(segs) == 2 && segs[0] == "realtime" && segs[1] == "stats" && r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, map[string]any{
			"version":       AdminSPAVersionValue,
			"session_epoch": principalSessionEpoch(p, pr),
			"stats":         p.SDSPAStats(),
		})
		return true
	}

	// /admin/api/locks...
	if segs[0] != "locks" {
		return false
	}
	if len(segs) == 1 && r.Method == http.MethodGet {
		cType := r.URL.Query().Get("type")
		writeJSON(w, http.StatusOK, map[string]any{
			"locks": p.ActiveContentLocks(tid, cType),
		})
		return true
	}
	if len(segs) == 2 && r.Method == http.MethodPost {
		body, err := decodeJSONMap(w, r, p.maxReqBytes)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "INVALID_JSON", err.Error(), nil)
			return true
		}
		cType := Slugify(strOrEmpty(body["content_type"]))
		cID := strings.TrimSpace(strOrEmpty(body["content_id"]))
		if cType == "" || cID == "" {
			writeJSONError(w, http.StatusBadRequest, "MISSING_TARGET", "content_type and content_id are required", nil)
			return true
		}
		switch segs[1] {
		case "acquire", "heartbeat", "takeover":
			if !p.PrincipalHasCapability(pr, "edit_posts") && !p.PrincipalHasCapability(pr, "edit_pages") {
				writeDomainError(w, ErrForbidden)
				return true
			}
			takeOver := segs[1] == "takeover" || boolFromAny(body["take_over"], false)
			lk, acquired := p.AcquireContentLock(tid, cType, cID, pr, takeOver)
			writeJSON(w, http.StatusOK, map[string]any{
				"acquired": acquired,
				"lock":     lk,
			})
			return true
		case "release":
			uid := ""
			if pr != nil {
				uid = pr.ID
			}
			released := p.ReleaseContentLock(tid, cType, cID, uid)
			writeJSON(w, http.StatusOK, map[string]any{"released": released})
			return true
		}
	}
	return false
}

// --- SDSPA Protocol & Multi-Outlet HTML5 Fragment Extractor ---

// IsAdminSPARequest reports whether r was sent by an SDSPA-capable browser client.
func IsAdminSPARequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	return strings.TrimSpace(r.Header.Get(AdminSPAHeader)) != "" ||
		strings.TrimSpace(r.Header.Get(AdminLegacySPAHeader)) != ""
}

// IsAdminPrefetchRequest reports whether r is a speculative SDSPA prefetch GET/HEAD request.
func IsAdminPrefetchRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	if strings.TrimSpace(r.Header.Get(AdminSPAPrefetchHeader)) != "" {
		return true
	}
	return strings.Contains(strings.ToLower(r.Header.Get("Sec-Purpose")), "prefetch")
}

func validateAdminFetchMetadata(r *http.Request) error {
	if r == nil {
		return nil
	}
	site := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")))
	if site == "" {
		origin := strings.TrimSpace(r.Header.Get("Origin"))
		if origin != "" && r.Host != "" {
			u, err := url.Parse(origin)
			if err != nil || !strings.EqualFold(u.Host, r.Host) {
				return ErrCrossSiteSubrequest
			}
		}
		return nil
	}
	if site == "same-origin" || site == "none" {
		return nil
	}
	return ErrCrossSiteSubrequest
}

func principalSessionEpoch(p *Panel, pr *Principal) int {
	if pr == nil {
		return 0
	}
	if p != nil && p.cms != nil && pr.ID != "" {
		p.cms.mu.RLock()
		u, ok := p.cms.Users[pr.ID]
		p.cms.mu.RUnlock()
		if ok {
			return u.SessionEpoch
		}
	}
	if pr.Attributes != nil {
		if ep, err := strconv.Atoi(strings.TrimSpace(pr.Attributes["session_epoch"])); err == nil {
			return ep
		}
	}
	return 0
}

func writeAdminSPAForceReload(w http.ResponseWriter, targetURL string) {
	appendAdminVary(w.Header(), AdminSPAHeader, AdminLegacySPAHeader, AdminSPAOutletsHeader, AdminSPALayoutHeader, AdminSPAFragmentHeader, "Sec-Fetch-Site")
	w.Header().Set(AdminSPACacheHeader, "no-store")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set(AdminSPAReloadHeader, "1")
	w.Header().Set(AdminSPALocationHeader, sanitizeHeaderASCII(targetURL))
	w.WriteHeader(http.StatusOK)
}

func (p *Panel) checkClientSPAEpoch(r *http.Request, pr *Principal) bool {
	if !IsAdminSPARequest(r) || pr == nil {
		return true
	}
	clientEpStr := strings.TrimSpace(r.Header.Get(AdminSPAEpochHeader))
	if clientEpStr == "" {
		return true
	}
	clientEp, err := strconv.Atoi(clientEpStr)
	if err != nil {
		return false
	}
	serverEp := principalSessionEpoch(p, pr)
	return clientEp == serverEp
}

func (p *Panel) serveHTMLWithSDSPA(w http.ResponseWriter, r *http.Request, pr *Principal, rel string) {
	epoch := principalSessionEpoch(p, pr)
	appendAdminVary(w.Header(), AdminSPAHeader, AdminLegacySPAHeader, AdminSPAOutletsHeader, AdminSPALayoutHeader, AdminSPAFragmentHeader, "Sec-Fetch-Site")
	w.Header().Set(AdminSPAVersionHeader, AdminSPAVersionValue)
	w.Header().Set(AdminSPAEpochHeader, strconv.Itoa(epoch))

	if !IsAdminSPARequest(r) {
		p.serveHTML(w, r, pr, rel)
		return
	}

	w.Header().Set(AdminSPACacheHeader, "no-store")
	if cv := strings.TrimSpace(r.Header.Get(AdminSPAVersionHeader)); cv != "" && cv != AdminSPAVersionValue && !strings.HasPrefix(cv, "2026") {
		// Allow MVC SDSPA version strings (e.g. "2026.11.02" or hex hashes) while catching admin version skew if admin-v*
		if strings.HasPrefix(cv, "admin-") {
			w.Header().Set(AdminSPAReloadHeader, "version")
			p.serveHTML(w, r, pr, rel)
			return
		}
	}

	capW := &adminSPACaptureWriter{
		ResponseWriter: w,
		status:         http.StatusOK,
		maxBytes:       4 * 1024 * 1024,
	}
	p.serveHTML(capW, r, pr, rel)
	capW.finalize(p, r)
}

type adminSPACaptureWriter struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
	passthrough bool
	buf         bytes.Buffer
	maxBytes    int
}

func (c *adminSPACaptureWriter) WriteHeader(code int) {
	if c.wroteHeader {
		return
	}
	c.status = code
	c.wroteHeader = true

	if code >= 300 && code <= 399 {
		loc := strings.TrimSpace(c.Header().Get("Location"))
		// If redirecting outside /admin (e.g. /login or public site), instruct SDSPA client to perform a clean full reload!
		if loc != "" && strings.HasPrefix(loc, "/") && !strings.HasPrefix(loc, "//") {
			c.passthrough = true
			c.ResponseWriter.WriteHeader(code)
			return
		}
		c.passthrough = true
		c.ResponseWriter.WriteHeader(code)
		return
	}
	ct := strings.ToLower(c.Header().Get("Content-Type"))
	if ct != "" && !strings.Contains(ct, "text/html") {
		c.passthrough = true
		c.ResponseWriter.WriteHeader(code)
	}
}

func (c *adminSPACaptureWriter) Write(b []byte) (int, error) {
	if !c.wroteHeader {
		c.WriteHeader(http.StatusOK)
	}
	if c.passthrough {
		return c.ResponseWriter.Write(b)
	}
	if c.buf.Len()+len(b) > c.maxBytes {
		c.passthrough = true
		c.ResponseWriter.WriteHeader(c.status)
		if c.buf.Len() > 0 {
			_, _ = c.ResponseWriter.Write(c.buf.Bytes())
			c.buf.Reset()
		}
		return c.ResponseWriter.Write(b)
	}
	return c.buf.Write(b)
}

func (c *adminSPACaptureWriter) Flush() {
	if !c.passthrough && c.buf.Len() > 0 {
		c.passthrough = true
		c.ResponseWriter.WriteHeader(c.status)
		_, _ = c.ResponseWriter.Write(c.buf.Bytes())
		c.buf.Reset()
	}
	if f, ok := c.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (c *adminSPACaptureWriter) finalize(p *Panel, r *http.Request) {
	if c.passthrough {
		return
	}
	rawHTML := c.buf.String()
	fullLen := len(rawHTML)
	if r != nil && r.URL != nil {
		c.Header().Set(AdminSPAURLHeader, sanitizeHeaderASCII(r.URL.RequestURI()))
	}

	parsed := scanAdminHTMLOutlets(rawHTML)
	if parsed.title != "" {
		c.Header().Set(AdminSPATitleHeader, sanitizeHeaderASCII(parsed.title))
	}

	reqOutlets := requestedAdminOutlets(r)
	clientLayout := sanitizeHeaderASCII(strings.TrimSpace(r.Header.Get(AdminSPALayoutHeader)))
	layoutMatches := clientLayout == "" || parsed.layout == "" || clientLayout == parsed.layout

	if (c.status == http.StatusOK || c.status == http.StatusUnprocessableEntity || c.status == http.StatusConflict) &&
		parsed.isFullDoc &&
		layoutMatches &&
		len(parsed.outlets) > 0 &&
		len(reqOutlets) > 0 {
		if partial, ok := buildAdminPartialHTML(parsed, reqOutlets); ok && len(partial) < fullLen {
			c.Header().Set("Content-Type", "text/html; charset=utf-8")
			c.Header().Set(AdminSPAPartialHeader, "1")
			c.ResponseWriter.WriteHeader(c.status)
			_, _ = c.ResponseWriter.Write([]byte(partial))
			if p != nil && p.rtHub != nil {
				p.rtHub.partialExtractions.Add(1)
				p.rtHub.bytesSaved.Add(uint64(fullLen - len(partial)))
			}
			return
		}
	}

	c.ResponseWriter.WriteHeader(c.status)
	_, _ = c.ResponseWriter.Write(c.buf.Bytes())
}

func requestedAdminOutlets(r *http.Request) []string {
	if r == nil {
		return nil
	}
	raw := strings.TrimSpace(r.Header.Get(AdminSPAOutletsHeader))
	if raw == "" {
		raw = strings.TrimSpace(r.Header.Get(AdminSPAFragmentHeader))
	}
	if raw == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		clean := strings.TrimSpace(part)
		if clean != "" && len(clean) <= 96 && !hasControlASCII(clean) && !slices.Contains(out, clean) {
			out = append(out, clean)
		}
	}
	return out
}

type adminScannedOutlet struct {
	name      string
	tag       string
	outerHTML string
	innerHTML string
}

type adminScannedOOB struct {
	target    string
	swap      string
	innerHTML string
}

type adminScannedDoc struct {
	isFullDoc bool
	lang      string
	layout    string
	epochMeta string
	title     string
	outlets   map[string]adminScannedOutlet
	oob       []adminScannedOOB
}

type adminScanFrame struct {
	tag        string
	start      int
	innerStart int
	outletName string
	oobTarget  string
	oobSwap    string
}

func scanAdminHTMLOutlets(src string) adminScannedDoc {
	doc := adminScannedDoc{
		outlets: make(map[string]adminScannedOutlet, 3),
	}
	n := len(src)
	stack := make([]adminScanFrame, 0, 16)
	i := 0

	for i < n {
		lt := strings.IndexByte(src[i:], '<')
		if lt < 0 {
			break
		}
		pos := i + lt
		if pos+1 >= n {
			break
		}
		next := src[pos+1]

		// Comment <!-- ... -->
		if next == '!' && pos+3 < n && src[pos+2] == '-' && src[pos+3] == '-' {
			end := strings.Index(src[pos+4:], "-->")
			if end < 0 {
				break
			}
			i = pos + 4 + end + 3
			continue
		}
		// Declaration <!DOCTYPE ...>
		if next == '!' || next == '?' {
			end := strings.IndexByte(src[pos+2:], '>')
			if end < 0 {
				break
			}
			i = pos + 2 + end + 1
			continue
		}
		// Close tag </tag>
		if next == '/' {
			endRel := strings.IndexByte(src[pos+2:], '>')
			if endRel < 0 {
				break
			}
			tagEnd := pos + 2 + endRel + 1
			closeName := strings.ToLower(strings.TrimSpace(src[pos+2 : pos+2+endRel]))
			if closeName != "" && len(stack) > 0 {
				matchIdx := -1
				for s := len(stack) - 1; s >= 0; s-- {
					if stack[s].tag == closeName {
						matchIdx = s
						break
					}
				}
				if matchIdx >= 0 {
					fr := stack[matchIdx]
					if fr.outletName != "" {
						doc.outlets[fr.outletName] = adminScannedOutlet{
							name:      fr.outletName,
							tag:       fr.tag,
							outerHTML: src[fr.start:tagEnd],
							innerHTML: src[fr.innerStart:pos],
						}
					}
					if fr.oobTarget != "" {
						doc.oob = append(doc.oob, adminScannedOOB{
							target:    fr.oobTarget,
							swap:      fr.oobSwap,
							innerHTML: src[fr.innerStart:pos],
						})
					}
					stack = stack[:matchIdx]
				}
			}
			i = tagEnd
			continue
		}

		if !((next >= 'a' && next <= 'z') || (next >= 'A' && next <= 'Z')) {
			i = pos + 1
			continue
		}

		tagEnd, tag, selfClose, attrs := parseAdminOpenTag(src, pos)
		if tagEnd < 0 {
			i = pos + 1
			continue
		}

		switch tag {
		case "html":
			doc.isFullDoc = true
			if l := attrs["lang"]; l != "" && doc.lang == "" {
				doc.lang = l
			}
			if ly := attrs["data-sdspa-layout"]; ly != "" && doc.layout == "" {
				doc.layout = ly
			}
		case "body":
			if ly := attrs["data-sdspa-layout"]; ly != "" && doc.layout == "" {
				doc.layout = ly
			}
		case "meta":
			if attrs["name"] == "sdspa-epoch" && attrs["content"] != "" {
				doc.epochMeta = attrs["content"]
			}
		}

		if (tag == "script" || tag == "style" || tag == "textarea" || tag == "title") && !selfClose {
			innerStart := tagEnd
			innerEnd, afterClose := findAdminRawTextClose(src, innerStart, tag)
			if tag == "title" && doc.title == "" {
				doc.title = strings.TrimSpace(html.UnescapeString(src[innerStart:innerEnd]))
			}
			i = afterClose
			continue
		}

		if selfClose || isAdminVoidTag(tag) {
			i = tagEnd
			continue
		}

		outletName := strings.TrimSpace(attrs["data-sdspa-outlet"])
		oobTarget := strings.TrimSpace(attrs["data-sdspa-oob"])
		oobSwap := strings.TrimSpace(attrs["data-sdspa-swap"])
		if oobSwap == "" {
			oobSwap = "morph"
		}
		stack = append(stack, adminScanFrame{
			tag:        tag,
			start:      pos,
			innerStart: tagEnd,
			outletName: outletName,
			oobTarget:  oobTarget,
			oobSwap:    oobSwap,
		})
		i = tagEnd
	}
	return doc
}

func buildAdminPartialHTML(doc adminScannedDoc, requested []string) (string, bool) {
	var chosen []adminScannedOutlet
	for _, name := range requested {
		ot, ok := doc.outlets[name]
		if !ok {
			return "", false
		}
		chosen = append(chosen, ot)
	}
	if len(chosen) == 0 {
		return "", false
	}

	lang := doc.lang
	if lang == "" {
		lang = "en"
	}
	var b strings.Builder
	b.Grow(1024)
	b.WriteString(`<!DOCTYPE html><html data-sdspa-partial="1" lang="` + html.EscapeString(lang) + `"`)
	if doc.layout != "" {
		b.WriteString(` data-sdspa-layout="` + html.EscapeString(doc.layout) + `"`)
	}
	b.WriteString(`><head><meta charset="utf-8">`)
	if doc.title != "" {
		b.WriteString(`<title>` + html.EscapeString(doc.title) + `</title>`)
	}
	if doc.epochMeta != "" {
		b.WriteString(`<meta name="sdspa-epoch" content="` + html.EscapeString(doc.epochMeta) + `">`)
	}
	b.WriteString(`</head><body>`)
	for _, ot := range chosen {
		b.WriteString(`<div data-sdspa-outlet="` + html.EscapeString(ot.name) + `">`)
		b.WriteString(ot.innerHTML)
		b.WriteString(`</div>`)
	}
	for _, oob := range doc.oob {
		b.WriteString(`<template data-sdspa-oob="` + html.EscapeString(oob.target) + `" data-sdspa-swap="` + html.EscapeString(oob.swap) + `">`)
		b.WriteString(oob.innerHTML)
		b.WriteString(`</template>`)
	}
	b.WriteString(`</body></html>`)
	return b.String(), true
}

func isAdminVoidTag(tag string) bool {
	switch tag {
	case "area", "base", "br", "col", "embed", "hr", "img", "input", "link", "meta", "param", "source", "track", "wbr":
		return true
	default:
		return false
	}
}

func parseAdminOpenTag(src string, start int) (int, string, bool, map[string]string) {
	n := len(src)
	i := start + 1
	for i < n && src[i] > ' ' && src[i] != '>' && src[i] != '/' {
		i++
	}
	tag := strings.ToLower(src[start+1 : i])
	var attrs map[string]string

	for i < n {
		for i < n && src[i] <= ' ' {
			i++
		}
		if i >= n {
			return -1, "", false, nil
		}
		if src[i] == '>' {
			return i + 1, tag, false, attrs
		}
		if src[i] == '/' && i+1 < n && src[i+1] == '>' {
			return i + 2, tag, true, attrs
		}
		nameStart := i
		for i < n && src[i] > ' ' && src[i] != '=' && src[i] != '>' && src[i] != '/' {
			i++
		}
		if i == nameStart {
			i++
			continue
		}
		attrName := strings.ToLower(src[nameStart:i])
		for i < n && src[i] <= ' ' {
			i++
		}
		attrVal := ""
		if i < n && src[i] == '=' {
			i++
			for i < n && src[i] <= ' ' {
				i++
			}
			if i < n && (src[i] == '"' || src[i] == '\'') {
				q := src[i]
				i++
				valStart := i
				for i < n && src[i] != q {
					i++
				}
				attrVal = html.UnescapeString(src[valStart:i])
				if i < n && src[i] == q {
					i++
				}
			} else {
				valStart := i
				for i < n && src[i] > ' ' && src[i] != '>' {
					i++
				}
				attrVal = html.UnescapeString(src[valStart:i])
			}
		}
		if tag == "html" || tag == "body" || tag == "meta" || strings.HasPrefix(attrName, "data-sdspa-") {
			if attrs == nil {
				attrs = make(map[string]string, 4)
			}
			attrs[attrName] = attrVal
		}
	}
	return -1, "", false, nil
}

func findAdminRawTextClose(src string, start int, tag string) (int, int) {
	needle := "</" + tag
	idx := start
	for idx < len(src) {
		rel := strings.Index(strings.ToLower(src[idx:]), needle)
		if rel < 0 {
			return len(src), len(src)
		}
		closeStart := idx + rel
		after := closeStart + len(needle)
		if after < len(src) && (src[after] == '>' || src[after] <= ' ') {
			gt := strings.IndexByte(src[after:], '>')
			if gt < 0 {
				return closeStart, len(src)
			}
			return closeStart, after + gt + 1
		}
		idx = after
	}
	return len(src), len(src)
}

func hasControlASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func sanitizeHeaderASCII(s string) string {
	if !hasControlASCII(s) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x20 && s[i] != 0x7f {
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

func appendAdminVary(h http.Header, names ...string) {
	if h == nil || len(names) == 0 {
		return
	}
	existing := h.Values("Vary")
	seen := make(map[string]struct{}, len(existing)+len(names))
	var merged []string
	for _, raw := range existing {
		for _, part := range strings.Split(raw, ",") {
			p := strings.TrimSpace(part)
			if p == "" {
				continue
			}
			low := strings.ToLower(p)
			if _, ok := seen[low]; !ok {
				seen[low] = struct{}{}
				merged = append(merged, p)
			}
		}
	}
	for _, n := range names {
		p := strings.TrimSpace(n)
		if p == "" {
			continue
		}
		low := strings.ToLower(p)
		if _, ok := seen[low]; !ok {
			seen[low] = struct{}{}
			merged = append(merged, p)
		}
	}
	if len(merged) > 0 {
		h.Set("Vary", strings.Join(merged, ", "))
	}
}
