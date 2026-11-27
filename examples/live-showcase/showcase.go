// Package showcase demonstrates RawGo Live (github.com/ericsonweah/rawgo/primitives/live) used directly
// inside an ordinary net/http Go application with zero MVC or sibling primitive dependencies.
package showcase

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ericsonweah/rawgo/primitives/live"
)

// --- 1. Live Counter + Nested Child Badge Component ---

// StatBadgeComponent is a nested child component composed inside CounterComponent.
type StatBadgeComponent struct {
	live.ComponentBase `live:"-"`
	Label              string `live:"label"`
	Value              int    `live:"value"`
	Pinned             bool   `live:"pinned"`
}

func (b *StatBadgeComponent) Name() string { return "stat-badge" }

func (b *StatBadgeComponent) Mount(_ context.Context, p live.Params) error {
	b.Label = p.String("label")
	b.Value = p.Int("value", 0)
	return nil
}

func (b *StatBadgeComponent) Hydrate(_ context.Context) error {
	p := b.Props()
	if lbl := p.String("label"); lbl != "" {
		b.Label = lbl
	}
	b.Value = p.Int("value", b.Value)
	return nil
}

func (b *StatBadgeComponent) TogglePin() {
	b.Pinned = !b.Pinned
}

func (b *StatBadgeComponent) Render(_ context.Context) (live.HTML, error) {
	pinLabel := "Pin"
	if b.Pinned {
		pinLabel = "Pinned"
	}
	return live.RenderTemplate("stat-badge", `<div class="badge" data-badge-pinned="{{.Pinned}}">
  <strong>{{.Label}}:</strong> <span data-badge-val>{{.Value}}</span>
  <button type="button" live:click="TogglePin">{{if .Pinned}}Pinned{{else}}Pin{{end}}</button>
</div>`, map[string]any{
		"Label":  b.Label,
		"Value":  b.Value,
		"Pinned": b.Pinned,
		"PinTxt": pinLabel,
	})
}

// CounterComponent demonstrates stateful actions, targeted subtree updates, and nested composition.
type CounterComponent struct {
	live.ComponentBase `live:"-"`
	Count              int `live:"count"`
	Step               int `live:"step"`
}

func (c *CounterComponent) Name() string { return "live-counter" }

func (c *CounterComponent) Mount(_ context.Context, p live.Params) error {
	c.Count = p.Int("initial", 0)
	c.Step = p.Int("step", 1)
	if c.Step <= 0 {
		c.Step = 1
	}
	return nil
}

func (c *CounterComponent) Increment() {
	c.Count += c.Step
	c.Emit("counter:changed", map[string]any{"count": c.Count})
}

func (c *CounterComponent) Decrement() {
	c.Count -= c.Step
	c.Emit("counter:changed", map[string]any{"count": c.Count})
}

func (c *CounterComponent) Add(delta int) {
	c.Count += delta
}

func (c *CounterComponent) Reset() {
	c.Count = 0
	c.Announce("Counter reset to zero.", false)
}

func (c *CounterComponent) Render(ctx context.Context) (live.HTML, error) {
	badge, err := c.RenderChild(ctx, "milestone", "stat-badge", live.Params{
		"label": "Abs Magnitude",
		"value": absInt(c.Count),
	})
	if err != nil {
		return "", err
	}
	return live.RenderTemplate("live-counter", `<section aria-labelledby="counter-heading">
  <h2 id="counter-heading">Live Counter</h2>
  <p data-counter-value="{{.Count}}">Current Count: <strong>{{.Count}}</strong> (step {{.Step}})</p>
  <div>
    <button type="button" live:click="Decrement">-{{.Step}}</button>
    <button type="button" live:click="Increment">+{{.Step}}</button>
    <button type="button" live:click="Add(5)">+5</button>
    <button type="button" live:click="Reset">Reset</button>
  </div>
  {{.Badge}}
</section>`, map[string]any{
		"Count": c.Count,
		"Step":  c.Step,
		"Badge": badge,
	})
}

// --- 2. Live Form (Reactive Validation, File Upload, Modal, Toast & Non-JS Fallback) ---

type SupportTicketForm struct {
	live.ComponentBase `live:"-"`
	FullName           string `live:"fullName"`
	Email              string `live:"email"`
	Priority           string `live:"priority"`
	Summary            string `live:"summary"`
	AttachmentRef      string `live:"attachmentRef"`
	AttachmentName     string `live:"attachmentName"`
	Submitted          bool   `live:"submitted"`
	TicketID           string `live:"ticketId"`
	ModalOpen          bool   `live:"modalOpen"`
}

func (f *SupportTicketForm) Name() string { return "live-form" }

func (f *SupportTicketForm) Mount(_ context.Context, _ live.Params) error {
	if f.Priority == "" {
		f.Priority = "normal"
	}
	return nil
}

func (f *SupportTicketForm) Updating(_ context.Context, _ string, _ any) error { return nil }

func (f *SupportTicketForm) Updated(_ context.Context, field string, _ any) error {
	if field == "attachmentRef" && f.AttachmentRef != "" {
		if uf, ok := f.PeekUpload(f.AttachmentRef); ok {
			f.AttachmentName = fmt.Sprintf("%s (%d bytes)", uf.SafeName, uf.Size)
		}
	}
	// Inline single-field validation feedback on reactive blur/input
	_ = f.validateFields()
	return nil
}

func (f *SupportTicketForm) PreviewModal() {
	f.ModalOpen = true
	f.OpenModal("ticket-preview-dialog")
}

func (f *SupportTicketForm) DismissModal() {
	f.ModalOpen = false
	f.CloseModal("ticket-preview-dialog")
}

func (f *SupportTicketForm) Submit(_ context.Context, params map[string]any) error {
	if v, ok := params["fullName"].(string); ok {
		f.FullName = v
	}
	if v, ok := params["email"].(string); ok {
		f.Email = v
	}
	if v, ok := params["priority"].(string); ok && v != "" {
		f.Priority = v
	}
	if v, ok := params["summary"].(string); ok {
		f.Summary = v
	}
	if err := f.validateFields(); err != nil {
		f.Submitted = false
		return err
	}
	if f.AttachmentRef != "" {
		if uf, ok := f.ConsumeUpload(f.AttachmentRef); ok {
			f.AttachmentName = uf.SafeName
		}
	}
	f.Submitted = true
	f.TicketID = fmt.Sprintf("TKT-%04d", f.Revision()+100)
	f.PushToast(live.Toast{
		Title:     "Ticket Created",
		Message:   "Support ticket " + f.TicketID + " submitted.",
		Tone:      "success",
		DismissMs: 5000,
	})
	f.Announce("Support ticket "+f.TicketID+" submitted.", false)
	return nil
}

func (f *SupportTicketForm) validateFields() error {
	v := f.Validate()
	v.Required("fullName", f.FullName, "Full name").MinLen("fullName", f.FullName, 2, "Full name")
	v.Required("email", f.Email, "Email address").Email("email", f.Email, "Email address")
	v.OneOf("priority", f.Priority, []string{"low", "normal", "high", "critical"}, "Priority")
	v.Required("summary", f.Summary, "Issue summary").MinLen("summary", f.Summary, 10, "Issue summary")
	return v.Err("Please fix the highlighted errors before submitting.")
}

func (f *SupportTicketForm) Render(_ context.Context) (live.HTML, error) {
	bag := f.Errors()
	modalState := "closed"
	if f.ModalOpen {
		modalState = "open"
	}
	return live.RenderTemplate("live-form", `<section aria-labelledby="ticket-form-title">
  <h2 id="ticket-form-title">Live Support Form</h2>
  {{if .Submitted}}
    <div role="status" data-ticket-confirmed="{{.TicketID}}">
      <strong>Submitted!</strong> Ticket ID: {{.TicketID}} ({{.FullName}} — {{.Priority}})
      {{if .AttachmentName}}<span>Attachment: {{.AttachmentName}}</span>{{end}}
    </div>
  {{end}}
  <form method="POST" action="/_live/action" live:submit="Submit" novalidate>
    {{.Fallback}}
    <div>
      <label for="f-name">Full name</label>
      <input id="f-name" name="fullName" type="text" autocomplete="name" required
             value="{{.FullName}}" live:model.blur="fullName"
             {{ariaInvalid (.Bag.Has "fullName")}}
             {{if .Bag.Has "fullName"}}aria-describedby="err-fullName"{{end}}>
      {{if .Bag.Has "fullName"}}<p id="err-fullName" class="live-field-error">{{.Bag.First "fullName"}}</p>{{end}}
    </div>
    <div>
      <label for="f-email">Work email</label>
      <input id="f-email" name="email" type="email" autocomplete="email" required
             value="{{.Email}}" live:model.blur="email"
             {{ariaInvalid (.Bag.Has "email")}}
             {{if .Bag.Has "email"}}aria-describedby="err-email"{{end}}>
      {{if .Bag.Has "email"}}<p id="err-email" class="live-field-error">{{.Bag.First "email"}}</p>{{end}}
    </div>
    <div>
      <label for="f-priority">Priority</label>
      <select id="f-priority" name="priority" live:model="priority">
        <option value="low" {{if eq .Priority "low"}}selected{{end}}>Low</option>
        <option value="normal" {{if eq .Priority "normal"}}selected{{end}}>Normal</option>
        <option value="high" {{if eq .Priority "high"}}selected{{end}}>High</option>
        <option value="critical" {{if eq .Priority "critical"}}selected{{end}}>Critical</option>
      </select>
    </div>
    <div>
      <label for="f-summary">Issue summary</label>
      <span id="summary-hint">Describe impact in at least 10 characters.</span>
      <textarea id="f-summary" name="summary" rows="3" required
                aria-describedby="summary-hint{{if .Bag.Has "summary"}} err-summary{{end}}"
                live:model.debounce.250ms="summary"
                {{ariaInvalid (.Bag.Has "summary")}}>{{.Summary}}</textarea>
      {{if .Bag.Has "summary"}}<p id="err-summary" class="live-field-error">{{.Bag.First "summary"}}</p>{{end}}
    </div>
    <div>
      <label for="f-file">Diagnostic log (optional)</label>
      <input id="f-file" type="file" live:upload="attachmentRef">
      {{if .AttachmentName}}<small data-upload-name>{{.AttachmentName}}</small>{{end}}
    </div>
    <div>
      <button type="button" live:click="PreviewModal">Preview</button>
      <button type="submit">Submit Ticket</button>
      <span data-live-loading><progress aria-label="Submitting ticket"></progress> Saving…</span>
    </div>
  </form>
  <dialog id="ticket-preview-dialog" class="live-dialog" closedby="any" data-live-modal="{{.ModalState}}" aria-labelledby="dlg-title">
    <h3 id="dlg-title">Ticket Preview</h3>
    <p><strong>{{.FullName}}</strong> ({{.Priority}}): {{.Summary}}</p>
    <button type="button" live:click="DismissModal">Close</button>
  </dialog>
</section>`, map[string]any{
		"FullName":       f.FullName,
		"Email":          f.Email,
		"Priority":       f.Priority,
		"Summary":        f.Summary,
		"AttachmentName": f.AttachmentName,
		"Submitted":      f.Submitted,
		"TicketID":       f.TicketID,
		"ModalState":     modalState,
		"Bag":            bag,
		"Fallback":       f.FallbackInputs("Submit", "/"),
	})
}

// --- 3. Live Search (Debounced Input, Async Results & Stale-Response Handling) ---

type SearchEntry struct {
	Code     string
	Title    string
	Category string
}

var catalogEntries = []SearchEntry{
	{Code: "DOC-01", Title: "Zero-Dependency HTTP Router", Category: "Network"},
	{Code: "DOC-02", Title: "Live Component Keyed DOM Morphing", Category: "UI"},
	{Code: "DOC-03", Title: "AES-256-GCM Sealed Snapshots", Category: "Security"},
	{Code: "DOC-04", Title: "Server-Sent Events Replay Stream", Category: "Realtime"},
	{Code: "DOC-05", Title: "Progressive Non-JS Form Enhancement", Category: "Accessibility"},
	{Code: "DOC-06", Title: "Scoped Room Presence & Backpressure", Category: "Realtime"},
}

type SearchComponent struct {
	live.ComponentBase `live:"-"`
	Query              string `live:"query"`
	SelectedCode       string `live:"selectedCode"`
}

func (s *SearchComponent) Name() string { return "live-search" }

func (s *SearchComponent) SelectResult(code string) {
	s.SelectedCode = code
}

func (s *SearchComponent) ClearSearch() {
	s.Query = ""
	s.SelectedCode = ""
}

func (s *SearchComponent) Render(_ context.Context) (live.HTML, error) {
	q := strings.ToLower(strings.TrimSpace(s.Query))
	var matches []SearchEntry
	for _, item := range catalogEntries {
		if q == "" || strings.Contains(strings.ToLower(item.Title), q) || strings.Contains(strings.ToLower(item.Category), q) || strings.Contains(strings.ToLower(item.Code), q) {
			matches = append(matches, item)
		}
	}
	return live.RenderTemplate("live-search", `<section aria-labelledby="search-heading">
  <h2 id="search-heading">Live Instant Search</h2>
  <label for="live-search-input">Search documentation</label>
  <input id="live-search-input" name="query" type="search" value="{{.Query}}"
         placeholder="Try 'security' or 'morphing'"
         live:model.debounce.150ms="query" live:keydown.escape="ClearSearch">
  <p data-search-count="{{len .Matches}}">{{len .Matches}} result(s){{if .SelectedCode}} — Selected: <strong>{{.SelectedCode}}</strong>{{end}}</p>
  <ul role="listbox" aria-label="Search matches">
    {{range .Matches}}
      <li role="option" id="res-{{.Code}}" data-live-key="{{.Code}}" aria-selected="{{eq $.SelectedCode .Code}}">
        <button type="button" live:click="SelectResult('{{.Code}}')">[{{.Code}}] {{.Title}} ({{.Category}})</button>
      </li>
    {{else}}
      <li data-empty-search>No matching capabilities found for "{{.Query}}".</li>
    {{end}}
  </ul>
</section>`, map[string]any{
		"Query":        s.Query,
		"Matches":      matches,
		"SelectedCode": s.SelectedCode,
	})
}

// --- 4. Live Data Table (Pagination, Sorting, Filtering & Responsive Sticky Markup) ---

type ServiceRow struct {
	ID        string
	Service   string
	Region    string
	Status    string
	LatencyMs int
}

var initialServiceRows = []ServiceRow{
	{ID: "svc-auth", Service: "Auth Edge", Region: "us-east", Status: "healthy", LatencyMs: 4},
	{ID: "svc-live", Service: "Live Hub", Region: "us-west", Status: "healthy", LatencyMs: 2},
	{ID: "svc-store", Service: "WAL Store", Region: "eu-central", Status: "degraded", LatencyMs: 19},
	{ID: "svc-mail", Service: "SMTP Relay", Region: "us-east", Status: "healthy", LatencyMs: 11},
	{ID: "svc-cache", Service: "TinyLFU Cache", Region: "ap-south", Status: "healthy", LatencyMs: 1},
	{ID: "svc-queue", Service: "Job Worker", Region: "eu-central", Status: "maintenance", LatencyMs: 28},
	{ID: "svc-fs", Service: "CAS Storage", Region: "us-west", Status: "healthy", LatencyMs: 6},
}

type DataTableComponent struct {
	live.ComponentBase `live:"-"`
	Table              live.DataTableState `live:"table"`
	StatusFilter       string              `live:"statusFilter"`
}

func (d *DataTableComponent) Name() string { return "live-table" }

func (d *DataTableComponent) Mount(_ context.Context, p live.Params) error {
	d.Table.Normalize("service", p.Int("pageSize", 3))
	return nil
}

func (d *DataTableComponent) Sort(col string) {
	d.Table.ToggleSort(col)
}

func (d *DataTableComponent) NextPage() {
	d.Table.Page++
}

func (d *DataTableComponent) PrevPage() {
	if d.Table.Page > 1 {
		d.Table.Page--
	}
}

func (d *DataTableComponent) FilterStatus(status string) {
	d.StatusFilter = status
	d.Table.Page = 1
}

func (d *DataTableComponent) Render(_ context.Context) (live.HTML, error) {
	page := live.QueryTable(
		initialServiceRows,
		&d.Table,
		func(row ServiceRow, st live.DataTableState) bool {
			if d.StatusFilter != "" && row.Status != d.StatusFilter {
				return false
			}
			q := strings.ToLower(strings.TrimSpace(st.Query))
			if q == "" {
				return true
			}
			return strings.Contains(strings.ToLower(row.Service), q) || strings.Contains(strings.ToLower(row.Region), q)
		},
		func(a, b ServiceRow, sortBy string) int {
			switch sortBy {
			case "latency":
				return a.LatencyMs - b.LatencyMs
			case "region":
				return strings.Compare(a.Region, b.Region)
			default:
				return strings.Compare(a.Service, b.Service)
			}
		},
	)

	return live.RenderTemplate("live-table", `<section aria-labelledby="svc-table-caption">
  <div style="display:flex;gap:0.75rem;align-items:center;margin-block-end:0.75rem;flex-wrap:wrap">
    <label for="tbl-q">Filter:</label>
    <input id="tbl-q" type="search" value="{{.Table.Query}}" live:model.debounce.150ms="table.query" placeholder="Filter services…">
    <button type="button" live:click="FilterStatus('')">All</button>
    <button type="button" live:click="FilterStatus('healthy')">Healthy</button>
    <button type="button" live:click="FilterStatus('degraded')">Degraded</button>
  </div>
  <div tabindex="0" role="region" aria-labelledby="svc-table-caption" class="live-table-wrapper">
    <table>
      <caption id="svc-table-caption">Fleet Service Health ({{.Page.TotalItems}} services)</caption>
      <thead>
        <tr>
          <th scope="col" aria-sort="{{.Table.AriaSort "service"}}"><button type="button" live:click="Sort('service')">Service</button></th>
          <th scope="col" aria-sort="{{.Table.AriaSort "region"}}"><button type="button" live:click="Sort('region')">Region</button></th>
          <th scope="col">Status</th>
          <th scope="col" aria-sort="{{.Table.AriaSort "latency"}}"><button type="button" live:click="Sort('latency')">p95 (ms)</button></th>
        </tr>
      </thead>
      <tbody>
        {{range .Page.Items}}
          <tr id="row-{{.ID}}" data-live-key="{{.ID}}">
            <th scope="row">{{.Service}}</th>
            <td data-label="Region">{{.Region}}</td>
            <td data-label="Status">{{.Status}}</td>
            <td data-label="p95 (ms)" data-latency="{{.LatencyMs}}">{{.LatencyMs}} ms</td>
          </tr>
        {{else}}
          <tr><td colspan="4">No services match the active filter.</td></tr>
        {{end}}
      </tbody>
    </table>
  </div>
  <nav aria-label="Table pagination" data-page="{{.Page.Page}}" data-total-pages="{{.Page.TotalPages}}">
    <button type="button" live:click="PrevPage" {{if le .Page.Page 1}}disabled{{end}}>Previous</button>
    <span>Page {{.Page.Page}} of {{.Page.TotalPages}}</span>
    <button type="button" live:click="NextPage" {{if ge .Page.Page .Page.TotalPages}}disabled{{end}}>Next</button>
  </nav>
</section>`, map[string]any{
		"Table": d.Table,
		"Page":  page,
	})
}

// --- 5. Real-Time Dashboard (Server-Pushed Multi-Client Telemetry) ---

type TelemetryFeed struct {
	mu          sync.RWMutex
	RequestsSec int
	ActiveNodes int
	AlertBanner string
	Ticks       uint64
}

func (tf *TelemetryFeed) Update(reqSec, nodes int, banner string) {
	tf.mu.Lock()
	tf.RequestsSec = reqSec
	tf.ActiveNodes = nodes
	tf.AlertBanner = banner
	tf.Ticks++
	tf.mu.Unlock()
}

func (tf *TelemetryFeed) Snapshot() (int, int, string, uint64) {
	tf.mu.RLock()
	defer tf.mu.RUnlock()
	return tf.RequestsSec, tf.ActiveNodes, tf.AlertBanner, tf.Ticks
}

type DashboardComponent struct {
	live.ComponentBase `live:"-"`
	feed               *TelemetryFeed
	PinnedMetric       string `live:"pinnedMetric"`
}

func NewDashboardComponent(feed *TelemetryFeed) *DashboardComponent {
	return &DashboardComponent{feed: feed}
}

func (d *DashboardComponent) Name() string { return "live-dashboard" }

func (d *DashboardComponent) Rooms() []string { return []string{"public:dashboard"} }

func (d *DashboardComponent) PinMetric(metric string) {
	d.PinnedMetric = metric
}

func (d *DashboardComponent) Render(_ context.Context) (live.HTML, error) {
	rps, nodes, banner, ticks := d.feed.Snapshot()
	return live.RenderTemplate("live-dashboard", `<section aria-labelledby="dash-title" data-ticks="{{.Ticks}}">
  <h2 id="dash-title">Real-Time Fleet Dashboard</h2>
  {{if .Banner}}<div role="alert" data-alert-banner>{{.Banner}}</div>{{end}}
  <div style="display:grid;grid-template-columns:repeat(auto-fit,minmax(12rem,1fr));gap:1rem">
    <article data-live-key="card-rps">
      <h3>Throughput</h3>
      <p data-rps>{{.RPS}} req/s</p>
      <button type="button" live:click="PinMetric('rps')">Pin Throughput</button>
    </article>
    <article data-live-key="card-nodes">
      <h3>Healthy Nodes</h3>
      <p data-nodes>{{.Nodes}}</p>
      <button type="button" live:click="PinMetric('nodes')">Pin Nodes</button>
    </article>
  </div>
  {{if .Pinned}}<p data-pinned-metric>Pinned: {{.Pinned}}</p>{{end}}
</section>`, map[string]any{
		"RPS":    rps,
		"Nodes":  nodes,
		"Banner": banner,
		"Ticks":  ticks,
		"Pinned": d.PinnedMetric,
	})
}

// --- 6. Multi-User Scoped Collaboration Board (Authorized Rooms, Presence & Isolation) ---

type BoardMessage struct {
	ID     int
	Author string
	Room   string
	Body   string
}

type TeamBoardStore struct {
	mu   sync.RWMutex
	seq  int
	msgs map[string][]BoardMessage
}

func NewTeamBoardStore() *TeamBoardStore {
	return &TeamBoardStore{msgs: make(map[string][]BoardMessage)}
}

func (s *TeamBoardStore) Append(room, author, body string) BoardMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	m := BoardMessage{ID: s.seq, Author: author, Room: room, Body: body}
	s.msgs[room] = append(s.msgs[room], m)
	return m
}

func (s *TeamBoardStore) List(room string) []BoardMessage {
	s.mu.RLock()
	defer s.mu.RUnlock()
	src := s.msgs[room]
	out := make([]BoardMessage, len(src))
	copy(out, src)
	return out
}

type CollaborationBoardComponent struct {
	live.ComponentBase `live:"-"`
	store              *TeamBoardStore
	eng                *live.Engine
	Room               string `live:"room"`
	DraftNote          string `live:"draftNote"` // Private per-user/per-session state — NEVER leaked across users!
}

func NewCollaborationBoardComponent(store *TeamBoardStore, eng *live.Engine) *CollaborationBoardComponent {
	return &CollaborationBoardComponent{store: store, eng: eng}
}

func (b *CollaborationBoardComponent) Name() string { return "collab-board" }

func (b *CollaborationBoardComponent) Mount(_ context.Context, p live.Params) error {
	b.Room = p.String("room")
	if b.Room == "" {
		b.Room = "team:alpha"
	}
	return nil
}

func (b *CollaborationBoardComponent) Rooms() []string {
	if b.Room == "" {
		return nil
	}
	return []string{b.Room}
}

func (b *CollaborationBoardComponent) AuthorizeAction(ctx context.Context, action string, _ map[string]any) error {
	p := b.Principal()
	if p.UserID == "" {
		return errors.New("authentication required")
	}
	if action == "ClearBoard" {
		for _, r := range p.Roles {
			if r == "lead" || r == "admin" {
				return nil
			}
		}
		return errors.New("lead role required to clear board")
	}
	// Verify tenant/team membership matches b.Room
	wantTenant := strings.TrimPrefix(b.Room, "team:")
	if p.TenantID != "" && p.TenantID != wantTenant {
		return errors.New("cross-tenant room access denied")
	}
	return nil
}

func (b *CollaborationBoardComponent) PostMessage(ctx context.Context, params map[string]any) error {
	text, _ := params["text"].(string)
	text = strings.TrimSpace(text)
	if text == "" {
		text = strings.TrimSpace(b.DraftNote)
	}
	if text == "" {
		return live.NewPublicError("Message cannot be empty.")
	}
	author := b.Principal().UserID
	b.store.Append(b.Room, author, text)
	b.DraftNote = ""
	if b.eng != nil {
		b.eng.BroadcastRoomRefresh(ctx, b.Room, "collab-board")
	}
	return nil
}

func (b *CollaborationBoardComponent) ClearBoard(ctx context.Context) {
	b.store.mu.Lock()
	delete(b.store.msgs, b.Room)
	b.store.mu.Unlock()
	if b.eng != nil {
		b.eng.BroadcastRoomRefresh(ctx, b.Room, "collab-board")
	}
}

func (b *CollaborationBoardComponent) Render(_ context.Context) (live.HTML, error) {
	msgs := b.store.List(b.Room)
	var online []live.PresenceMember
	if b.eng != nil {
		online = b.eng.Presence().List(b.Room)
	}
	return live.RenderTemplate("collab-board", `<section aria-labelledby="board-title" data-room="{{.Room}}" data-viewer="{{.Viewer}}">
  <h2 id="board-title">Workspace Channel: {{.Room}}</h2>
  <p data-online-count="{{len .Online}}">Online participants: {{len .Online}}</p>
  <label for="draft-note">Private Scratchpad ({{.Viewer}} only)</label>
  <input id="draft-note" name="draftNote" type="text" value="{{.DraftNote}}" live:model="draftNote">
  <ul data-board-messages>
    {{range .Messages}}
      <li data-live-key="msg-{{.ID}}"><strong>{{.Author}}:</strong> {{.Body}}</li>
    {{end}}
  </ul>
  <button type="button" live:click="PostMessage">Send Scratchpad to Room</button>
</section>`, map[string]any{
		"Room":      b.Room,
		"Viewer":    b.Principal().UserID,
		"DraftNote": b.DraftNote,
		"Messages":  msgs,
		"Online":    online,
	})
}

// --- 7. Disconnect / Reconnect & Recovery Probe Component ---

type ReconnectProbeComponent struct {
	live.ComponentBase `live:"-"`
	StepCount          int    `live:"stepCount"`
	LastCheckpoint     string `live:"lastCheckpoint"`
	unmountCount       *atomic.Int64
}

func NewReconnectProbeComponent(unmounts *atomic.Int64) *ReconnectProbeComponent {
	return &ReconnectProbeComponent{unmountCount: unmounts}
}

func (r *ReconnectProbeComponent) Name() string { return "reconnect-probe" }

func (r *ReconnectProbeComponent) Advance(label string) {
	r.StepCount++
	if label == "" {
		label = fmt.Sprintf("step-%d", r.StepCount)
	}
	r.LastCheckpoint = label
}

func (r *ReconnectProbeComponent) Unmount(_ context.Context) {
	if r.unmountCount != nil {
		r.unmountCount.Add(1)
	}
}

func (r *ReconnectProbeComponent) Render(_ context.Context) (live.HTML, error) {
	return live.RenderTemplate("reconnect-probe", `<section data-step="{{.StepCount}}" data-checkpoint="{{.LastCheckpoint}}">
  <h2>Connection Recovery Probe</h2>
  <p>Completed steps: <strong>{{.StepCount}}</strong> ({{.LastCheckpoint}})</p>
  <button type="button" live:click="Advance('manual')">Advance Step</button>
</section>`, r)
}

// --- 8. Skyline v0.3 Interactive Control Deck (LiveStream[T], Chunked Upload, Time-Travel & 60fps Token Deltas) ---

type SkylineTelemetryItem struct {
	ID       string
	Node     string
	Event    string
	Duration string
}

type SkylineControlDeckComponent struct {
	live.ComponentBase `live:"-"`
	eng                *live.Engine
	Stage              int                     `live:"stage"`
	StageLabel         string                  `live:"stageLabel"`
	StreamSeq          int                     `live:"streamSeq"`
	VirtualOffset      int                     `live:"virtualOffset"`
	LastChunkedFile    string                  `live:"lastChunkedFile"`
	LastPrompt         string                  `live:"lastPrompt"`
	PaletteQuery       string                  `live:"paletteQuery"`
	LastPaletteCommand string                  `live:"lastPaletteCommand"`
	SplitPane          *live.SplitPane         `live:"splitPane"`
	TreeInspector      *live.TreeInspector     `live:"treeInspector"`
	TreeGrid           *live.TreeGridInspector `live:"treeGrid"`
	WorkbenchTabs      *live.WorkbenchTabs     `live:"workbenchTabs"`
}

func defaultMagnetosphereTreeGrid() *live.TreeGridInspector {
	return live.NewTreeGridInspector(live.TreeGridSpec{
		ID:      "skyline-magnetosphere-treegrid",
		Caption: "Magnetosphere v1.1 Hierarchical Multi-Column Quorum & SLA TreeGrid",
		Columns: []live.TreeGridColumn{
			{Key: "subsystem", Label: "Subsystem / Shard"},
			{Key: "latency", Label: "P99 Latency", Align: "end"},
			{Key: "verdict", Label: "Quorum State", Align: "center"},
		},
		Rows: []live.TreeGridRowSpec{
			{
				ID:       "tg-control-plane",
				Cells:    []string{"Global Control Plane", "1.18 ms", "HEALTHY"},
				Badge:    "LEADER",
				Expanded: true,
				Children: []live.TreeGridRowSpec{
					{ID: "tg-us-east", Cells: []string{"US-East Primary Ring", "0.94 ms", "SYNCED"}},
					{
						ID:       "tg-eu-sovereign",
						Cells:    []string{"EU-Central Sovereign Ring", "1.42 ms", "GUARDED"},
						Badge:    "GDPR",
						Expanded: false,
						Children: []live.TreeGridRowSpec{
							{ID: "tg-fra-az1", Cells: []string{"Frankfurt AZ-1 Voter", "1.39 ms", "VOTING"}},
						},
					},
				},
			},
		},
	})
}

func defaultExobaseTreeInspector() *live.TreeInspector {
	return live.NewTreeInspector(live.TreeInspectorSpec{
		ID:    "skyline-exobase-tree",
		Label: "Exobase v1.0 ClusterMesh & Sovereign DAG Topology",
		Roots: []live.TreeNodeSpec{
			{
				ID:       "mesh-root",
				Label:    "Control-Plane Quorum",
				Badge:    "RAFT_OK",
				Expanded: true,
				Children: []live.TreeNodeSpec{
					{ID: "region-us-east", Label: "US-East Primary Hub", Badge: "P99=1.4ms"},
					{
						ID:       "region-eu-central",
						Label:    "EU-Central Sovereign Shard",
						Badge:    "EU_ONLY",
						Expanded: false,
						Children: []live.TreeNodeSpec{
							{ID: "replica-fra-1", Label: "Frankfurt Replica #1", Badge: "SYNC"},
						},
					},
				},
			},
		},
		CrossEdges: []live.DAGEdgeSpec{
			{From: "region-us-east", To: "region-eu-central", Label: "gossip-merkle-sync"},
		},
	})
}

func defaultHeliosphereWorkbenchTabs() *live.WorkbenchTabs {
	return live.NewWorkbenchTabs(live.WorkbenchTabsSpec{
		ID:             "skyline-heliosphere-tabs",
		Label:          "Heliosphere v1.2 Multi-View Telemetry Workbench",
		SelectedID:     "sankey-flow",
		ActivationMode: "auto",
		Tabs: []live.WorkbenchTabSpec{
			{ID: "sankey-flow", Label: "Conservation Sankey", Badge: "FLOW"},
			{ID: "quorum-audit", Label: "Quorum Diagnostics", Badge: "RAFT"},
			{ID: "search-archive", Label: "Until-Found Deep Ledger", Badge: "SEARCH"},
		},
	})
}

func NewSkylineControlDeckComponent(eng *live.Engine) *SkylineControlDeckComponent {
	return &SkylineControlDeckComponent{
		eng:           eng,
		Stage:         1,
		StageLabel:    "Stage 1: Baseline Zero-Dependency Core",
		TreeInspector: defaultExobaseTreeInspector(),
		TreeGrid:      defaultMagnetosphereTreeGrid(),
		WorkbenchTabs: defaultHeliosphereWorkbenchTabs(),
		SplitPane: live.NewSplitPane(live.SplitPaneSpec{
			ID:           "skyline-thermo-split",
			Label:        "Resize telemetry sparkline and Thermosphere 2D heatmap",
			Orientation:  "horizontal",
			InitialRatio: 50,
			MinRatio:     25,
			MaxRatio:     75,
		}),
	}
}

func (s *SkylineControlDeckComponent) Name() string { return "skyline-deck" }

func (s *SkylineControlDeckComponent) Mount(_ context.Context, _ live.Params) error {
	if s.Stage <= 0 {
		s.Stage = 1
	}
	if s.StageLabel == "" {
		s.StageLabel = "Stage 1: Baseline Zero-Dependency Core"
	}
	return nil
}

func (s *SkylineControlDeckComponent) telemetryStream() *live.LiveStream[SkylineTelemetryItem] {
	return live.NewLiveStream[SkylineTelemetryItem](
		"#skyline-telemetry-stream",
		func(item SkylineTelemetryItem) string { return item.ID },
		func(item SkylineTelemetryItem) live.HTML {
			return live.HTML(fmt.Sprintf(
				`<li id="skyline-item-%s" data-live-stream-item="%s" style="padding:0.35rem 0.5rem;border-bottom:1px solid #e2e8f0;font-family:monospace;font-size:0.85rem;"><strong>[%s]</strong> %s <span style="color:#0f766e;">(%s)</span></li>`,
				live.Escape(item.ID),
				live.Escape(item.ID),
				live.Escape(item.Node),
				live.Escape(item.Event),
				live.Escape(item.Duration),
			))
		},
		6,
	)
}

func (s *SkylineControlDeckComponent) AdvanceArchitectureStage() {
	s.Stage++
	s.WithViewTransition("skyline-stage", "stage-advance")
	labels := map[int]string{
		1: "Stage 1: Baseline Zero-Dependency Core",
		2: "Stage 2: Active-Active ClusterMesh Replicated",
		3: "Stage 3: 60fps AI Token Deltas & O(1) LiveStream",
		4: "Stage 4: Full Skyline v0.3 Production Flight Deck",
	}
	if lbl, ok := labels[s.Stage]; ok {
		s.StageLabel = lbl
	} else {
		s.StageLabel = fmt.Sprintf("Stage %d: Autonomous Skyline Orbit", s.Stage)
	}
}

func (s *SkylineControlDeckComponent) StreamBurst() {
	st := s.telemetryStream()
	nodes := []string{"node-us-east-1", "node-eu-central-1", "node-ap-south-1"}
	for i := 0; i < 3; i++ {
		s.StreamSeq++
		id := fmt.Sprintf("ev-%d", s.StreamSeq)
		item := SkylineTelemetryItem{
			ID:       id,
			Node:     nodes[s.StreamSeq%len(nodes)],
			Event:    fmt.Sprintf("Keyed O(1) LiveStream frame #%d committed", s.StreamSeq),
			Duration: fmt.Sprintf("%d.%dms", (s.StreamSeq%3)+1, (s.StreamSeq*7)%9),
		}
		st.Insert(&s.ComponentBase, item, live.StreamInsertOptions{Prepend: true, Limit: 6})
	}
}

func (s *SkylineControlDeckComponent) StreamClear() {
	s.telemetryStream().Reset(&s.ComponentBase, nil, 6)
}

func (s *SkylineControlDeckComponent) TeleportSummaryPortal() {
	s.Teleport("#skyline-portal-host", "skyline-live-portal", live.HTML(fmt.Sprintf(
		`<div role="status" data-testid="skyline-teleported-banner" style="padding:0.65rem 1rem;background:#0f172a;color:#5eead4;border-radius:0.5rem;margin-top:0.75rem;display:flex;justify-content:space-between;align-items:center;">
		  <span><strong>Teleported Portal Active:</strong> %s · %d stream events emitted</span>
		  <button type="button" live:click="CloseSummaryPortal" style="background:#1e293b;color:#f8fafc;border:1px solid #475569;border-radius:0.375rem;padding:0.25rem 0.6rem;">Dismiss Portal</button>
		</div>`,
		live.Escape(s.StageLabel),
		s.StreamSeq,
	)))
}

func (s *SkylineControlDeckComponent) CloseSummaryPortal() {
	s.RemoveTeleport("#skyline-portal-host", "skyline-live-portal")
}

func (s *SkylineControlDeckComponent) ExportTelemetryCSV() {
	csvData := fmt.Sprintf("stage,label,stream_seq,virtual_offset\n%d,%q,%d,%d\n", s.Stage, s.StageLabel, s.StreamSeq, s.VirtualOffset)
	s.TriggerDownload("skyline-telemetry.csv", "text/csv; charset=utf-8", []byte(csvData))
}

func (s *SkylineControlDeckComponent) JumpVirtualRow(row int) {
	if row < 0 {
		row = 0
	}
	if row > 99990 {
		row = 99990
	}
	s.VirtualOffset = row
}

func (s *SkylineControlDeckComponent) ResizeThermoSplit(params map[string]any) {
	if s.SplitPane == nil {
		s.SplitPane = live.NewSplitPane(live.SplitPaneSpec{ID: "skyline-thermo-split", InitialRatio: 50, MinRatio: 25, MaxRatio: 75})
	}
	if tog, ok := params["toggleCollapse"].(bool); ok && tog {
		s.SplitPane.ToggleCollapse()
		return
	}
	switch r := params["ratio"].(type) {
	case float64:
		s.SplitPane.SetRatio(r)
	case int:
		s.SplitPane.SetRatio(float64(r))
	}
}

func (s *SkylineControlDeckComponent) SelectTreeNode(params map[string]any) {
	if s.TreeInspector == nil {
		s.TreeInspector = defaultExobaseTreeInspector()
	}
	if nid, ok := params["nodeId"].(string); ok {
		s.TreeInspector.Select(nid)
	}
}

func (s *SkylineControlDeckComponent) ToggleTreeNode(params map[string]any) {
	if s.TreeInspector == nil {
		s.TreeInspector = defaultExobaseTreeInspector()
	}
	if nid, ok := params["nodeId"].(string); ok {
		s.TreeInspector.ToggleExpand(nid)
	}
}

func (s *SkylineControlDeckComponent) SelectTreeGridCell(params map[string]any) {
	if s.TreeGrid == nil {
		s.TreeGrid = defaultMagnetosphereTreeGrid()
	}
	rowID, _ := params["rowId"].(string)
	colIdx := 0
	switch v := params["colIndex"].(type) {
	case float64:
		colIdx = int(v)
	case int:
		colIdx = v
	}
	if rowID != "" {
		s.TreeGrid.SelectCell(rowID, colIdx)
	}
}

func (s *SkylineControlDeckComponent) ToggleTreeGridRow(params map[string]any) {
	if s.TreeGrid == nil {
		s.TreeGrid = defaultMagnetosphereTreeGrid()
	}
	rowID, _ := params["rowId"].(string)
	if rowID == "" {
		rowID, _ = params["rowid"].(string)
	}
	if rowID != "" {
		s.TreeGrid.ToggleExpand(rowID)
	}
}

func (s *SkylineControlDeckComponent) FilterPaletteCommands(params map[string]any) {
	if q, ok := params["value"].(string); ok {
		s.PaletteQuery = q
	}
}

func (s *SkylineControlDeckComponent) ExecutePaletteCommand(params map[string]any) {
	cmd, _ := params["command"].(string)
	s.LastPaletteCommand = cmd
	switch cmd {
	case "advance-stage":
		s.AdvanceArchitectureStage()
	case "burst-stream":
		s.StreamBurst()
	}
}

func (s *SkylineControlDeckComponent) SelectHelioTab(params map[string]any) {
	if s.WorkbenchTabs == nil {
		s.WorkbenchTabs = defaultHeliosphereWorkbenchTabs()
	}
	tabID, _ := params["tabId"].(string)
	if tabID == "" {
		tabID, _ = params["tab-id"].(string)
	}
	if tabID != "" {
		s.WorkbenchTabs.SelectTab(tabID)
	}
}

func (s *SkylineControlDeckComponent) RunAISynthesis(ctx context.Context, prompt string) {
	p := strings.TrimSpace(prompt)
	if p == "" {
		p = "Synthesize RawGo Live Skyline v0.3 architecture telemetry"
	}
	s.LastPrompt = p
	tokens := []string{
		"[Skyline AI] ",
		"Analyzing ",
		p + " -> ",
		"O(1) LiveStream[T] verified, ",
		"Active-Active ClusterMesh online, ",
		"FlightRecorder ready for time-travel.",
	}
	for i, tok := range tokens {
		done := i == len(tokens)-1
		if s.eng != nil {
			s.eng.BroadcastTokenDelta(ctx, "", s.ID(), `[data-live-stream-id="skyline-ai-output"]`, "skyline-ai-output", tok, done, map[string]any{
				"tokenIndex": i,
			})
		} else {
			s.PushTokenDelta(`[data-live-stream-id="skyline-ai-output"]`, "skyline-ai-output", tok, done, nil)
		}
	}
}

func (s *SkylineControlDeckComponent) AttachChunkedArtifact(ref string) error {
	uf, ok := s.ConsumeUpload(strings.TrimSpace(ref))
	if !ok {
		return live.NewPublicError("Chunked upload reference not found or already consumed.")
	}
	s.LastChunkedFile = fmt.Sprintf("%s (%d bytes, verified SHA-256)", uf.OriginalName, uf.Size)
	st := s.telemetryStream()
	s.StreamSeq++
	st.Insert(&s.ComponentBase, SkylineTelemetryItem{
		ID:       fmt.Sprintf("upload-%d", s.StreamSeq),
		Node:     "chunk-verifier",
		Event:    "Promoted chunked upload " + uf.OriginalName,
		Duration: fmt.Sprintf("%d B", uf.Size),
	}, live.StreamInsertOptions{Prepend: true, Limit: 6})
	return nil
}

func (s *SkylineControlDeckComponent) Render(_ context.Context) (live.HTML, error) {
	vp := live.NewLiveVirtualViewport[string](100_000, 32, 5, 2, func(start, count int) []string {
		out := make([]string, count)
		for i := 0; i < count; i++ {
			idx := start + i + 1
			out[i] = fmt.Sprintf("AuditFrame #%06d · stage=%d · node-cluster-ok", idx, s.Stage)
		}
		return out
	})
	virtualGrid := vp.RenderGridHTML("skyline-virtual-grid", "100,000-Row Virtualized Audit Log", s.VirtualOffset, func(_ int, item string) live.HTML {
		return live.HTML(`<span style="font-family:monospace;font-size:0.8rem;color:#0f172a;">` + live.Escape(item) + `</span>`)
	})
	sparkSVG := live.RenderSparklineSVG(live.SparklineSpec{
		ID:          "skyline-live-spark",
		Title:       "Real-Time Telemetry Throughput Sparkline",
		Description: "Server-rendered SVG sparkline morphing in-place at 60fps",
		Width:       280,
		Height:      68,
		Points: []live.ChartPoint{
			{Key: "p1", Label: "T-4", Value: float64(1100 + s.Stage*80)},
			{Key: "p2", Label: "T-3", Value: float64(1250 + s.StreamSeq*40)},
			{Key: "p3", Label: "T-2", Value: float64(1180 + s.Stage*110)},
			{Key: "p4", Label: "T-1", Value: float64(1420 + s.StreamSeq*65)},
			{Key: "p5", Label: "Now", Value: float64(1600 + s.Stage*150 + s.StreamSeq*90)},
		},
	})
	heatmapSVG := live.RenderHeatmapSVG(live.HeatmapSpec{
		ID:          "skyline-thermo-heatmap",
		Title:       "Thermosphere v0.9 Cluster Latency Heatmap",
		Description: "Server-rendered 2D SVG scalar heatmap across regions and quantiles",
		Width:       280,
		Height:      120,
		Palette:     "viridis",
		RowLabels:   []string{"US-E", "EU-C", "AP-S"},
		ColLabels:   []string{"P50", "P90", "P99"},
		Matrix: [][]float64{
			{1.2 + float64(s.Stage)*0.1, 2.4 + float64(s.StreamSeq)*0.05, 4.1 + float64(s.Stage)*0.2},
			{1.5 + float64(s.Stage)*0.1, 2.8 + float64(s.StreamSeq)*0.06, 4.8 + float64(s.Stage)*0.2},
			{1.9 + float64(s.Stage)*0.1, 3.2 + float64(s.StreamSeq)*0.07, 5.4 + float64(s.Stage)*0.2},
		},
		ShowLegend: true,
	})
	if s.SplitPane == nil {
		s.SplitPane = live.NewSplitPane(live.SplitPaneSpec{
			ID:           "skyline-thermo-split",
			Label:        "Resize telemetry sparkline and Thermosphere 2D heatmap",
			Orientation:  "horizontal",
			InitialRatio: 50,
			MinRatio:     25,
			MaxRatio:     75,
		})
	}
	thermoSplitHTML := s.SplitPane.RenderSplitPaneHTML("ResizeThermoSplit", sparkSVG, heatmapSVG)
	advShortcut := live.ShortcutAttrs(live.ShortcutSpec{Key: "Alt+A", Action: "AdvanceArchitectureStage", PreventDefault: true})
	if s.TreeInspector == nil {
		s.TreeInspector = defaultExobaseTreeInspector()
	}
	treeHTML := s.TreeInspector.RenderTreeInspectorHTML("SelectTreeNode", "ToggleTreeNode")
	vectorSVG := live.RenderVectorFieldSVG(live.VectorFieldSpec{
		ID:          "skyline-exobase-quiver",
		Title:       "Exobase v1.0 Inter-Region Replication Flow Field",
		Description: "2D directional throughput vectors across sovereign cluster shards",
		Width:       300,
		Height:      150,
		Palette:     "ocean",
		ShowLegend:  true,
		Vectors: []live.VectorSample{
			{Key: "q-us-eu", Label: "US->EU", X: 0.2, Y: 0.8, U: 1.0 + float64(s.Stage)*0.2, V: -0.3},
			{Key: "q-eu-ap", Label: "EU->AP", X: 0.5, Y: 0.5, U: 0.8, V: -0.6 - float64(s.StreamSeq)*0.05},
			{Key: "q-ap-us", Label: "AP->US", X: 0.8, Y: 0.2, U: -0.9, V: 0.7 + float64(s.Stage)*0.1},
		},
	})
	var presenceHTML live.HTML
	if s.eng != nil {
		presenceHTML = s.eng.RenderRoomPresenceHTML("skyline-presence-bar", "comp:"+s.ID(), "Flight Deck Operators")
	} else {
		presenceHTML = live.RenderPresenceBarHTML(live.PresenceBarSpec{ID: "skyline-presence-bar", Room: "comp:" + s.ID(), Label: "Flight Deck Operators"})
	}

	// Magnetosphere v1.1: Marching-Squares Contour SVG + WAI-ARIA TreeGrid + Native Command Palette <dialog>
	contourGrid := make([][]float64, 7)
	for r := 0; r < 7; r++ {
		contourGrid[r] = make([]float64, 7)
		y := -1.0 + 2.0*float64(r)/6.0
		for c := 0; c < 7; c++ {
			x := -1.0 + 2.0*float64(c)/6.0
			contourGrid[r][c] = math.Exp(-(x*x+y*y))*(1.0+0.12*float64(s.Stage)) + 0.18*x*y + 0.04*float64(s.StreamSeq)
		}
	}
	contourSVG := live.RenderContourSVG(live.ContourSpec{
		ID:           "skyline-magnetosphere-contour",
		Title:        "Magnetosphere v1.1 Scalar Potential Contour Isolines",
		Description:  "2D Marching-Squares isolines across cluster load potential",
		Width:        300,
		Height:       165,
		Palette:      "plasma",
		Grid:         contourGrid,
		NumLevels:    4,
		ShowGridFill: true,
		ShowLegend:   true,
	})
	if s.TreeGrid == nil {
		s.TreeGrid = defaultMagnetosphereTreeGrid()
	}
	treeGridHTML := s.TreeGrid.RenderTreeGridHTML("SelectTreeGridCell", "ToggleTreeGridRow")
	cmdDialogHTML := live.RenderCommandDialogHTML(live.CommandDialogSpec{
		ID:            "skyline-command-palette",
		TriggerLabel:  "Command Palette (⌘K)",
		Title:         "Magnetosphere v1.1 Flight Command Palette",
		Description:   "Invoke declarative native <dialog closedby=\"any\"> actions.",
		FilterLabel:   "Filter flight deck commands",
		FilterQuery:   s.PaletteQuery,
		FilterAction:  "FilterPaletteCommands",
		ExecuteAction: "ExecutePaletteCommand",
		Items: []live.CommandPaletteItem{
			{ID: "advance-stage", Label: "Advance Architecture Stage", Shortcut: "Alt+A", Description: "Promote orbit stage and record snapshot"},
			{ID: "burst-stream", Label: "Emit 3 O(1) Telemetry Frames", Shortcut: "Alt+B", Description: "Push bounded LiveStream[T] burst"},
		},
	})

	// Heliosphere v1.2: Conservation Sankey SVG + Non-Modal <dialog popover> Inspector + Workbench Tabs
	sankeyHTML := live.RenderSankeySVG(live.SankeySpec{
		ID:          "skyline-heliosphere-sankey",
		Title:       "Heliosphere v1.2 Multi-Region Conservation Flow",
		Description: "Directed ingress-to-quorum packet conservation ribbons",
		Width:       420,
		Height:      185,
		Palette:     "ocean",
		Unit:        "Gbps",
		AutoLayer:   true,
		ShowLegend:  true,
		Nodes: []live.SankeyNode{
			{ID: "ing-us", Label: "US Ingress"},
			{ID: "ing-eu", Label: "EU Ingress"},
			{ID: "raft-core", Label: "Raft Core"},
			{ID: "wal-tier", Label: "Durable WAL"},
			{ID: "edge-cdn", Label: "Edge Read"},
		},
		Links: []live.SankeyLink{
			{Source: "ing-us", Target: "raft-core", Value: 48.0 + float64(s.Stage)*4.0},
			{Source: "ing-eu", Target: "raft-core", Value: 32.0 + float64(s.StreamSeq)*2.0},
			{Source: "raft-core", Target: "wal-tier", Value: 45.0 + float64(s.Stage)*3.0},
			{Source: "raft-core", Target: "edge-cdn", Value: 35.0 + float64(s.Stage)*1.0 + float64(s.StreamSeq)*2.0},
		},
	})
	inspectorPopHTML := live.RenderInspectorPopoverHTML(live.InspectorPopoverSpec{
		ID:           "skyline-heliosphere-inspector",
		TriggerLabel: "Shard Inspector (Popover)",
		Title:        "Heliosphere v1.2 Non-Modal Shard Inspector",
		Subtitle:     "Top-layer <dialog popover=\"auto\"> keeps Flight Deck controls live.",
		Mode:         "auto",
		Fields: []live.InspectorPopoverField{
			{Label: "Orbit Stage", Value: fmt.Sprintf("%d", s.Stage)},
			{Label: "Stream Seq", Value: fmt.Sprintf("%d", s.StreamSeq)},
			{Label: "Anchor Fallback", Value: "flip-block / flip-inline"},
		},
		Actions: []live.InspectorPopoverAction{
			{ID: "pop-burst", Label: "Burst 3 Frames", Action: "StreamBurst"},
		},
	})
	if s.WorkbenchTabs == nil {
		s.WorkbenchTabs = defaultHeliosphereWorkbenchTabs()
	}
	s.WorkbenchTabs.SetTabs([]live.WorkbenchTabSpec{
		{ID: "sankey-flow", Label: "Conservation Sankey", Badge: "FLOW", Content: sankeyHTML},
		{ID: "quorum-audit", Label: "Quorum Diagnostics", Badge: "RAFT", Content: live.HTML(fmt.Sprintf(`<p style="margin:0;font-size:0.88rem;">Active Quorum Stage <strong>%d</strong> (%s) — zero packet loss verified.</p>`, s.Stage, live.Escape(s.StageLabel)))},
		{ID: "search-archive", Label: "Until-Found Deep Ledger", Badge: "SEARCH", Content: live.HTML(`<p style="margin:0;font-size:0.88rem;">HeliosphereDeepSearchToken-9942: discoverable via browser Find-in-Page while hidden="until-found".</p>`)},
	})
	helioTabsHTML := s.WorkbenchTabs.RenderWorkbenchTabsHTML("SelectHelioTab")

	return live.RenderTemplate("skyline-deck", `<section aria-labelledby="skyline-deck-heading" data-skyline-stage="{{.Stage}}" style="border:2px solid #0f766e;border-radius:0.75rem;padding:1.25rem;background:#f8fafc;margin-block:1rem;">
  <header style="display:flex;justify-content:space-between;align-items:center;flex-wrap:wrap;gap:0.75rem;">
    <div>
      <h2 id="skyline-deck-heading" style="margin:0;color:#0f766e;">Skyline v0.3 Interactive Flight Deck (Zenith · Apex · Horizon · Stratosphere · Exosphere · Thermosphere · Exobase v1.0 · Magnetosphere v1.1 · Heliosphere v1.2)</h2>
      <p style="margin:0.25rem 0 0 0;font-size:0.9rem;color:#334155;">
        Current State: <strong data-skyline-label>{{.StageLabel}}</strong> · Stream Events Emitted: <strong data-skyline-seq>{{.StreamSeq}}</strong>
        {{if .LastChunkedFile}} · Last Chunked Artifact: <strong data-skyline-upload>{{.LastChunkedFile}}</strong>{{end}}
        {{if .LastPaletteCommand}} · Last Command: <strong data-skyline-cmd>{{.LastPaletteCommand}}</strong>{{end}}
      </p>
    </div>
    <div style="display:flex;gap:0.5rem;flex-wrap:wrap;align-items:center;">
      {{.CmdDialogHTML}}
      {{.InspectorPopHTML}}
      <button type="button" live:click="AdvanceArchitectureStage" {{.AdvShortcut}} data-testid="btn-advance-stage">Advance Stage (Record Flight Snapshot)</button>
      <button type="button" live:click="StreamBurst" data-testid="btn-stream-burst">Stream 3 O(1) Telemetry Frames</button>
      <button type="button" live:click="StreamClear" data-testid="btn-stream-clear">Clear Stream</button>
      <button type="button" live:click="RunAISynthesis('Skyline Cluster Health')" data-testid="btn-ai-stream">Stream 60fps AI Synthesis</button>
      <button type="button" live:click="TeleportSummaryPortal" data-testid="btn-teleport-portal">Teleport Summary Portal</button>
      <button type="button" live:click="ExportTelemetryCSV" data-testid="btn-export-csv">Signed CSV Download</button>
    </div>
  </header>
  <div id="skyline-portal-host"></div>

  <div style="display:grid;grid-template-columns:repeat(auto-fit,minmax(18rem,1fr));gap:1rem;margin-top:1rem;">
    <div style="background:#fff;border:1px solid #cbd5e1;border-radius:0.5rem;padding:0.85rem;">
      <h3 style="margin-top:0;font-size:1rem;">1. O(1) Memory-Bounded <code>LiveStream[T]</code> (Limit: 6 DOM rows)</h3>
      <ul id="skyline-telemetry-stream" data-live-stream="skyline-telemetry" style="list-style:none;padding:0;margin:0;min-height:4rem;"></ul>
    </div>

    <div style="background:#fff;border:1px solid #cbd5e1;border-radius:0.5rem;padding:0.85rem;">
      <h3 style="margin-top:0;font-size:1rem;">2. 60fps Token-by-Token AI Delta Stream</h3>
      <div data-live-stream-id="skyline-ai-output" data-testid="skyline-ai-output" style="min-height:3.5rem;padding:0.6rem;background:#0f172a;color:#38bdf8;border-radius:0.375rem;font-family:monospace;font-size:0.875rem;">Click "Stream 60fps AI Synthesis" to stream token deltas...</div>
      <div style="margin-top:0.75rem;display:flex;gap:0.5rem;flex-wrap:wrap;align-items:center;">
        <button type="button" onclick="if(window.RawGoLive && window.RawGoLive.devtools){ window.RawGoLive.devtools.timeTravel('{{.CompID}}', 1); }" data-testid="btn-time-travel-r1">Time-Travel Back to Revision 1</button>
        <a href="/_live/devtools?componentId={{.CompID}}" target="_blank" rel="noopener" style="font-size:0.85rem;color:#0f766e;">Inspect Flight Recorder JSON ↗</a>
        <a href="/_live/a11y?componentId={{.CompID}}" target="_blank" rel="noopener" style="font-size:0.85rem;color:#2563eb;">Inspect WCAG 2.2 AA Audit JSON ↗</a>
        <a href="/_live/metrics" target="_blank" rel="noopener" style="font-size:0.85rem;color:#7c3aed;">Prometheus Metrics ↗</a>
      </div>
      <div data-live-cursors="comp:{{.CompID}}" style="margin-top:0.5rem;min-height:1.25rem;"></div>
    </div>

    <div style="background:#fff;border:1px solid #cbd5e1;border-radius:0.5rem;padding:0.85rem;">
      <div style="display:flex;justify-content:space-between;align-items:center;margin-bottom:0.5rem;flex-wrap:wrap;gap:0.4rem;">
        <h3 style="margin:0;font-size:1rem;">3. 100,000-Row Virtualized Grid (Row {{.VirtualOffset}})</h3>
        <div style="display:flex;gap:0.35rem;">
          <button type="button" live:click="JumpVirtualRow(0)" style="font-size:0.75rem;padding:0.2rem 0.45rem;">Row 1</button>
          <button type="button" live:click="JumpVirtualRow(50000)" data-testid="btn-jump-50k" style="font-size:0.75rem;padding:0.2rem 0.45rem;">Row 50,000</button>
          <button type="button" live:click="JumpVirtualRow(99990)" style="font-size:0.75rem;padding:0.2rem 0.45rem;">Row 99,990</button>
        </div>
      </div>
      {{.VirtualGrid}}
    </div>

    <div style="background:#fff;border:1px solid #cbd5e1;border-radius:0.5rem;padding:0.85rem;grid-column:1 / -1;">
      <h3 style="margin-top:0;font-size:1rem;">4. Zero-JS Reactive Split-Pane: Sparkline + 2D Heatmap (<code>Stratosphere v0.7 · Thermosphere v0.9</code>)</h3>
      {{.ThermoSplitHTML}}
    </div>

    <div style="background:#fff;border:1px solid #cbd5e1;border-radius:0.5rem;padding:0.85rem;grid-column:1 / -1;">
      <h3 style="margin-top:0;font-size:1rem;">5. Exobase v1.0 Vector-Field Quiver, WAI-ARIA Tree/DAG Inspector &amp; Collaborator Presence</h3>
      {{.PresenceHTML}}
      <div style="display:grid;grid-template-columns:repeat(auto-fit,minmax(16rem,1fr));gap:0.85rem;margin-top:0.75rem;">
        <div>{{.VectorSVG}}</div>
        <div>{{.TreeHTML}}</div>
      </div>
    </div>

    <div style="background:#fff;border:1px solid #cbd5e1;border-radius:0.5rem;padding:0.85rem;grid-column:1 / -1;">
      <h3 style="margin-top:0;font-size:1rem;">6. Magnetosphere v1.1 Marching-Squares Contour SVG &amp; 2D Spatial WAI-ARIA <code>treegrid</code></h3>
      <div style="display:grid;grid-template-columns:repeat(auto-fit,minmax(18rem,1fr));gap:0.85rem;">
        <div>{{.ContourSVG}}</div>
        <div>{{.TreeGridHTML}}</div>
      </div>
    </div>

    <div style="background:#fff;border:1px solid #cbd5e1;border-radius:0.5rem;padding:0.85rem;grid-column:1 / -1;">
      <h3 style="margin-top:0;font-size:1rem;">7. Heliosphere v1.2 Conservation Sankey SVG, Non-Modal <code>&lt;dialog popover&gt;</code> &amp; <code>until-found</code> Workbench Tabs</h3>
      {{.HelioTabsHTML}}
    </div>
  </div>
</section>`, map[string]any{
		"CompID":             s.ID(),
		"Stage":              s.Stage,
		"StageLabel":         s.StageLabel,
		"StreamSeq":          s.StreamSeq,
		"VirtualOffset":      s.VirtualOffset,
		"VirtualGrid":        virtualGrid,
		"ThermoSplitHTML":    thermoSplitHTML,
		"VectorSVG":          vectorSVG,
		"TreeHTML":           treeHTML,
		"PresenceHTML":       presenceHTML,
		"ContourSVG":         contourSVG,
		"TreeGridHTML":       treeGridHTML,
		"CmdDialogHTML":      cmdDialogHTML,
		"InspectorPopHTML":   inspectorPopHTML,
		"HelioTabsHTML":      helioTabsHTML,
		"AdvShortcut":        advShortcut,
		"LastChunkedFile":    s.LastChunkedFile,
		"LastPaletteCommand": s.LastPaletteCommand,
		"LastPrompt":         s.LastPrompt,
	})
}

// --- Complete Standalone HTTP Application Wiring ---

// ShowcaseApp bundles the standalone HTTP mux, Live Engine, and domain stores.
type ShowcaseApp struct {
	Engine         *live.Engine
	Feed           *TelemetryFeed
	BoardStore     *TeamBoardStore
	WorkspaceStore *live.DurableDocumentStore
	ProbeUnmounts  atomic.Int64
	Mux            *http.ServeMux
}

// NewShowcaseApp builds a complete multi-demo server using only net/http and github.com/ericsonweah/rawgo/primitives/live.
func NewShowcaseApp(secret []byte) (*ShowcaseApp, error) {
	if len(secret) == 0 {
		secret = []byte("rawgo-live-standalone-showcase-secret-32b!")
	}
	wsStore, err := live.NewDurableDocumentStore("")
	if err != nil {
		return nil, err
	}
	app := &ShowcaseApp{
		Feed:           &TelemetryFeed{RequestsSec: 1240, ActiveNodes: 12},
		BoardStore:     NewTeamBoardStore(),
		WorkspaceStore: wsStore,
		Mux:            http.NewServeMux(),
	}

	eng, err := live.NewEngine(live.Config{
		Secret:            secret,
		Endpoint:          "/_live",
		EncryptSnapshots:  true,
		HeartbeatInterval: 15 * time.Second,
		StateStore:        wsStore,
		ActionStore:       wsStore,
		PrincipalExtractor: func(r *http.Request) live.Principal {
			// Demo header/query auth extractor for multi-user tests; session ID falls back to signed HttpOnly _live_sid cookie
			uid := strings.TrimSpace(r.Header.Get("X-Demo-User"))
			if uid == "" {
				uid = strings.TrimSpace(r.URL.Query().Get("as_user"))
			}
			tid := strings.TrimSpace(r.Header.Get("X-Demo-Tenant"))
			if tid == "" {
				tid = strings.TrimSpace(r.URL.Query().Get("tenant"))
			}
			var roles []string
			if roleHdr := strings.TrimSpace(r.Header.Get("X-Demo-Role")); roleHdr != "" {
				roles = strings.Split(roleHdr, ",")
			}
			return live.Principal{
				UserID:   uid,
				TenantID: tid,
				Roles:    roles,
			}
		},
		RoomAuthorizer: func(_ context.Context, p live.Principal, room string) error {
			if strings.HasPrefix(room, "public:") {
				return nil
			}
			if strings.HasPrefix(room, "tenant:") {
				return live.AuthorizeWorkspaceRoom(p, room)
			}
			if strings.HasPrefix(room, "team:") {
				wantTenant := strings.TrimPrefix(room, "team:")
				if p.UserID == "" || p.TenantID != wantTenant {
					return errors.New("unauthorized team channel")
				}
				return nil
			}
			return errors.New("unknown channel")
		},
	})
	if err != nil {
		return nil, err
	}
	app.Engine = eng

	eng.Register("stat-badge", func() live.Component { return &StatBadgeComponent{} })
	eng.Register("live-counter", func() live.Component { return &CounterComponent{} })
	eng.Register("live-form", func() live.Component { return &SupportTicketForm{} })
	eng.Register("live-search", func() live.Component { return &SearchComponent{} })
	eng.Register("live-table", func() live.Component { return &DataTableComponent{} })
	eng.Register("live-dashboard", func() live.Component { return NewDashboardComponent(app.Feed) })
	eng.Register("collab-board", func() live.Component { return NewCollaborationBoardComponent(app.BoardStore, eng) })
	eng.Register("reconnect-probe", func() live.Component { return NewReconnectProbeComponent(&app.ProbeUnmounts) })
	eng.Register("workspace-editor", live.NewWorkspaceEditorFactory(wsStore, eng))
	eng.Register("skyline-deck", func() live.Component { return NewSkylineControlDeckComponent(eng) })

	app.Mux.Handle("/_live", eng.Handler())
	app.Mux.Handle("/_live/", eng.Handler())

	navBar := `<nav aria-label="Showcase" data-live-permanent="showcase-nav" style="display:flex;gap:1rem;flex-wrap:wrap;padding:0.75rem 1rem;background:#0f172a;color:#f8fafc;border-radius:0.5rem;margin-block-end:1.25rem;font-size:0.9rem;">
  <strong style="color:#38bdf8;">RawGo Live v1.0 Exobase · v1.1 Magnetosphere · v1.2 Heliosphere</strong>
  <a href="/" live:navigate style="color:#e2e8f0;">All Interactive Demos</a>
  <a href="/skyline" live:navigate style="color:#5eead4;">Skyline / Zenith / Apex Flight Deck</a>
  <a href="/workspace?doc_id=doc-standalone-1&as_user=user-alice&tenant=acme" style="color:#e2e8f0;">Workspace Editor (Alice)</a>
  <a href="/workspace?doc_id=doc-standalone-1&as_user=user-bob&tenant=acme" style="color:#e2e8f0;">Workspace Editor (Bob)</a>
  <a href="/collab?room=team:alpha&as_user=user-alice&tenant=alpha" style="color:#e2e8f0;">Team Collaboration Room</a>
  <a href="/_live/devtools?componentId=demo-skyline" target="_blank" rel="noopener" style="color:#fde047;">Flight Recorder JSON ↗</a>
  <a href="/_live/a11y?componentId=demo-skyline" target="_blank" rel="noopener" style="color:#93c5fd;">WCAG 2.2 AA Audit JSON ↗</a>
  <a href="/_live/metrics" target="_blank" rel="noopener" style="color:#86efac;">Prometheus OpenMetrics ↗</a>
</nav>`

	app.Mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		ctx := r.Context()
		c1, err := eng.MountHTML(ctx, w, r, "live-counter", "demo-counter", live.Params{"initial": 0, "step": 1})
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		c2, _ := eng.MountHTML(ctx, w, r, "live-form", "demo-form", nil)
		c3, _ := eng.MountHTML(ctx, w, r, "live-search", "demo-search", nil)
		c4, _ := eng.MountHTML(ctx, w, r, "live-table", "demo-table", live.Params{"pageSize": 3})
		c5, _ := eng.MountHTML(ctx, w, r, "live-dashboard", "demo-dashboard", nil)
		c6, _ := eng.MountHTML(ctx, w, r, "skyline-deck", "demo-skyline", nil)

		body := live.HTML(navBar + "<h1>RawGo Live — Standalone Interactive Showcase</h1>" +
			string(c6) + "<hr>" + string(c1) + "<hr>" + string(c2) + "<hr>" + string(c3) + "<hr>" + string(c4) + "<hr>" + string(c5))
		live.WriteStandalonePage(w, r, eng, "RawGo Live Showcase", body, http.StatusOK)
	})

	app.Mux.HandleFunc("/skyline", func(w http.ResponseWriter, r *http.Request) {
		deck, err := eng.MountHTML(r.Context(), w, r, "skyline-deck", "demo-skyline", nil)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		body := live.HTML(navBar + "<h1>RawGo Live — Skyline v0.3 Flight Deck</h1>" + string(deck))
		live.WriteStandalonePage(w, r, eng, "Skyline v0.3 Flight Deck", body, http.StatusOK)
	})

	app.Mux.HandleFunc("/collab", func(w http.ResponseWriter, r *http.Request) {
		room := r.URL.Query().Get("room")
		if room == "" {
			room = "team:alpha"
		}
		board, err := eng.MountHTML(r.Context(), w, r, "collab-board", "board-"+room, live.Params{"room": room})
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		live.WriteStandalonePage(w, r, eng, "Collaboration Board", board, http.StatusOK)
	})

	app.Mux.HandleFunc("/probe", func(w http.ResponseWriter, r *http.Request) {
		probe, err := eng.MountHTML(r.Context(), w, r, "reconnect-probe", "probe-1", nil)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		live.WriteStandalonePage(w, r, eng, "Recovery Probe", probe, http.StatusOK)
	})

	app.Mux.HandleFunc("/workspace", func(w http.ResponseWriter, r *http.Request) {
		docID := strings.TrimSpace(r.URL.Query().Get("doc_id"))
		if docID == "" {
			docID = strings.TrimSpace(r.URL.Query().Get("doc"))
		}
		if docID == "" {
			docID = "doc-standalone-1"
		}
		editorHTML, err := eng.MountHTML(r.Context(), w, r, "workspace-editor", "editor-"+docID, live.Params{"doc_id": docID})
		if err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		live.WriteStandalonePage(w, r, eng, "Standalone Workspace Editor", editorHTML, http.StatusOK)
	})

	return app, nil
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
