// Package showcase demonstrates RawGo Live (rawgo.local/primitives/live) used directly
// inside an ordinary net/http Go application with zero MVC or sibling primitive dependencies.
package showcase

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"rawgo.local/primitives/live"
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

// --- Complete Standalone HTTP Application Wiring ---

// ShowcaseApp bundles the standalone HTTP mux, Live Engine, and domain stores.
type ShowcaseApp struct {
	Engine        *live.Engine
	Feed          *TelemetryFeed
	BoardStore    *TeamBoardStore
	ProbeUnmounts atomic.Int64
	Mux           *http.ServeMux
}

// NewShowcaseApp builds a complete multi-demo server using only net/http and rawgo.local/primitives/live.
func NewShowcaseApp(secret []byte) (*ShowcaseApp, error) {
	if len(secret) == 0 {
		secret = []byte("rawgo-live-standalone-showcase-secret-32b!")
	}
	app := &ShowcaseApp{
		Feed:       &TelemetryFeed{RequestsSec: 1240, ActiveNodes: 12},
		BoardStore: NewTeamBoardStore(),
		Mux:        http.NewServeMux(),
	}

	eng, err := live.NewEngine(live.Config{
		Secret:            secret,
		Endpoint:          "/_live",
		EncryptSnapshots:  true,
		HeartbeatInterval: 15 * time.Second,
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

	app.Mux.Handle("/_live", eng.Handler())
	app.Mux.Handle("/_live/", eng.Handler())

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

		body := live.HTML("<h1>RawGo Live — Standalone Interactive Showcase</h1>" +
			string(c1) + "<hr>" + string(c2) + "<hr>" + string(c3) + "<hr>" + string(c4) + "<hr>" + string(c5))
		live.WriteStandalonePage(w, r, eng, "RawGo Live Showcase", body, http.StatusOK)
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

	return app, nil
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
