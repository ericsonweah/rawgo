package admin

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// SavedViewSpec defines a 1-click preset filter & sort tab on a Resource index table.
type SavedViewSpec struct {
	Slug      string            `json:"slug"`
	Label     string            `json:"label"`
	Filters   map[string]string `json:"filters,omitempty"`
	SortField string            `json:"sort_field,omitempty"`
	SortDesc  bool              `json:"sort_desc,omitempty"`
}

// ResourceWorkflowSpec attaches a typed state machine to any Back-Office ResourceSpec
// (e.g., orders, tickets, deployments, approvals).
type ResourceWorkflowSpec struct {
	StateField  string              `json:"state_field"`
	Initial     string              `json:"initial"`
	States      []FieldOption       `json:"states,omitempty"`
	Transitions map[string][]string `json:"transitions"` // fromState -> allowed toStates
}

// CanTransition reports whether moving from -> to is permitted by w.
func (w *ResourceWorkflowSpec) CanTransition(from, to string) bool {
	if w == nil || to == "" {
		return false
	}
	if from == "" {
		from = w.Initial
	}
	if from == to {
		return true
	}
	allowed := w.Transitions[from]
	return slices.Contains(allowed, to)
}

// CustomBlockRenderer renders a custom structured ContentBlock into HTML prior to strict sanitization.
type CustomBlockRenderer func(ctx context.Context, block ContentBlock) (string, error)

// CustomBlockSpec registers an extensible block type (such as a WASI-sandboxed widget or pricing card)
// into Block Studio.
type CustomBlockSpec struct {
	Type        string              `json:"type"`
	Label       string              `json:"label"`
	Description string              `json:"description,omitempty"`
	Render      CustomBlockRenderer `json:"-"`
}

var (
	dangerousBlockPairRe = regexp.MustCompile(`(?is)<(script|iframe|object|embed|style|form|meta|link)\b[^>]*>.*?</(script|iframe|object|embed|style|form|meta|link)>`)
	dangerousSelfTagRe   = regexp.MustCompile(`(?is)</?(script|iframe|object|embed|style|form|input|button|meta|link)\b[^>]*>`)
	anyHTMLTagRe         = regexp.MustCompile(`(?s)<(/?)([a-zA-Z0-9]+)((?:\s+[^>]*?)?)>`)
	safeAttrPairRe       = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9_-]*)\s*=\s*"([^"]*)"`)
)

var allowedCustomBlockTags = map[string]bool{
	"div": true, "section": true, "article": true, "aside": true,
	"header": true, "footer": true, "p": true, "span": true,
	"strong": true, "em": true, "code": true, "pre": true,
	"ul": true, "ol": true, "li": true, "dl": true, "dt": true, "dd": true,
	"h2": true, "h3": true, "h4": true, "blockquote": true,
	"table": true, "thead": true, "tbody": true, "tr": true, "th": true, "td": true,
	"a": true, "img": true, "figure": true, "figcaption": true, "hr": true, "br": true,
}

var allowedCustomBlockAttrs = map[string]bool{
	"class": true, "role": true, "aria-label": true, "href": true, "src": true, "alt": true, "title": true, "scope": true,
}

// SanitizeCustomBlockHTML enforces an allowlist of semantic HTML tags and attributes,
// stripping <script>, <iframe>, inline style= (for strict CSP compliance), on*= event handlers,
// and unsafe URL schemes (javascript:/data:).
func SanitizeCustomBlockHTML(raw string) string {
	cleaned := dangerousBlockPairRe.ReplaceAllString(raw, "")
	cleaned = dangerousSelfTagRe.ReplaceAllString(cleaned, "")

	var out strings.Builder
	last := 0
	for _, loc := range anyHTMLTagRe.FindAllStringSubmatchIndex(cleaned, -1) {
		out.WriteString(html.EscapeString(cleaned[last:loc[0]]))
		slash := cleaned[loc[2]:loc[3]]
		tag := strings.ToLower(cleaned[loc[4]:loc[5]])
		attrChunk := cleaned[loc[6]:loc[7]]
		last = loc[1]

		if !allowedCustomBlockTags[tag] {
			continue
		}
		if slash == "/" {
			if tag != "hr" && tag != "br" && tag != "img" {
				out.WriteString("</" + tag + ">")
			}
			continue
		}
		out.WriteString("<" + tag)
		for _, m := range safeAttrPairRe.FindAllStringSubmatch(attrChunk, -1) {
			attrName := strings.ToLower(m[1])
			attrVal := m[2]
			if strings.HasPrefix(attrName, "on") || !allowedCustomBlockAttrs[attrName] {
				continue
			}
			if (attrName == "href" || attrName == "src") && !IsSafeHrefOrSrc(attrVal) {
				continue
			}
			fmt.Fprintf(&out, " %s=%q", attrName, html.EscapeString(attrVal))
		}
		out.WriteString(">")
	}
	out.WriteString(html.EscapeString(cleaned[last:]))
	return out.String()
}

// ThemeSpec defines a visual presentation theme for CMS previews and public rendering.
type ThemeSpec struct {
	ID          string            `json:"id"`
	Title       string            `json:"title"`
	Description string            `json:"description,omitempty"`
	PaletteTone string            `json:"palette_tone"` // light | dark | warm
	FontStack   string            `json:"font_stack,omitempty"`
	Templates   []string          `json:"templates,omitempty"`
	Meta        map[string]string `json:"meta,omitempty"`
}

// DefaultThemes returns the built-in WCAG-compliant publishing themes.
func DefaultThemes() []ThemeSpec {
	return []ThemeSpec{
		{
			ID:          "default-editorial",
			Title:       "Default Clean Editorial",
			Description: "Crisp high-contrast sans-serif technical & product publishing theme.",
			PaletteTone: "light",
			Templates:   []string{"default", "landing", "docs"},
		},
		{
			ID:          "midnight-ops",
			Title:       "Midnight Sovereign Ops",
			Description: "Deep slate dark-mode engineering & status observatory theme.",
			PaletteTone: "dark",
			Templates:   []string{"default", "landing", "docs"},
		},
		{
			ID:          "warm-paper",
			Title:       "Warm Archival Paper",
			Description: "Long-form essay and research monograph reading experience.",
			PaletteTone: "warm",
			Templates:   []string{"default", "essay"},
		},
	}
}

// PreviewClaims represents the signed parameters inside a stateless Theme/Draft Preview token.
type PreviewClaims struct {
	ContentType string `json:"ct"`
	ContentID   string `json:"cid"`
	ThemeID     string `json:"thm"`
	Revision    int    `json:"rev,omitempty"`
	TenantID    string `json:"tid,omitempty"`
	ExpiresUnix int64  `json:"exp"`
}

func signPreviewToken(secret []byte, claims PreviewClaims) (string, error) {
	raw, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	b64 := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("rawgo-admin-preview-v2|" + b64))
	return b64 + "." + hex.EncodeToString(mac.Sum(nil)), nil
}

func verifyPreviewToken(secret []byte, token string, now time.Time) (PreviewClaims, bool) {
	b64, sigHex, ok := strings.Cut(strings.TrimSpace(token), ".")
	if !ok || b64 == "" || sigHex == "" {
		return PreviewClaims{}, false
	}
	gotSig, err := hex.DecodeString(sigHex)
	if err != nil {
		return PreviewClaims{}, false
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("rawgo-admin-preview-v2|" + b64))
	if !hmac.Equal(gotSig, mac.Sum(nil)) {
		return PreviewClaims{}, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(b64)
	if err != nil {
		return PreviewClaims{}, false
	}
	var claims PreviewClaims
	if err := json.Unmarshal(raw, &claims); err != nil {
		return PreviewClaims{}, false
	}
	if claims.ExpiresUnix < now.UTC().Unix() {
		return PreviewClaims{}, false
	}
	return claims, true
}

// CollabPeer represents an active collaborative operator inside a CMS Studio document session.
type CollabPeer struct {
	ActorID   string    `json:"actor_id"`
	Name      string    `json:"name"`
	BlockID   string    `json:"block_id,omitempty"`
	Offset    int       `json:"offset,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// CollabOperation represents a collaborative rich-text or block-move operation.
type CollabOperation struct {
	Seq       uint64         `json:"seq"`
	ActorID   string         `json:"actor_id"`
	Kind      string         `json:"kind"` // insert_text | delete_text | add_mark | move_block | update_block
	BlockID   string         `json:"block_id,omitempty"`
	ParentID  string         `json:"parent_id,omitempty"`
	Index     int            `json:"index,omitempty"`
	Length    int            `json:"length,omitempty"`
	Text      string         `json:"text,omitempty"`
	MarkType  string         `json:"mark_type,omitempty"`
	Meta      map[string]any `json:"meta,omitempty"`
	Timestamp time.Time      `json:"timestamp"`
}

// CollabSessionSnapshot summarizes the converged state of a collaborative CMS editing room.
type CollabSessionSnapshot struct {
	DocumentKey   string            `json:"document_key"`
	ReplicaText   map[string]string `json:"replica_text,omitempty"` // blockID -> converged plain text
	BlockOrder    []string          `json:"block_order,omitempty"`
	Peers         []CollabPeer      `json:"peers"`
	Operations    []CollabOperation `json:"operations"`
	LatestSeq     uint64            `json:"latest_seq"`
}

// CollabEngine coordinates real-time multi-author editing sessions (defaulting to in-memory
// op log & presence, and upgraded in mvc/packs/admin with PeritextRichText + MoveTree CRDTs).
type CollabEngine interface {
	Heartbeat(ctx context.Context, docKey string, peer CollabPeer) ([]CollabPeer, error)
	ApplyOp(ctx context.Context, docKey string, op CollabOperation) (CollabSessionSnapshot, error)
	Snapshot(ctx context.Context, docKey string, sinceSeq uint64) (CollabSessionSnapshot, error)
}

// MemoryCollabEngine provides a zero-dependency standalone CollabEngine with presence TTL pruning.
type MemoryCollabEngine struct {
	mu       sync.Mutex
	peerTTL  time.Duration
	sessions map[string]*memCollabRoom
}

type memCollabRoom struct {
	seq        uint64
	peers      map[string]CollabPeer
	blockTexts map[string]string
	blockOrder []string
	ops        []CollabOperation
}

// NewMemoryCollabEngine creates a standalone collaborative session coordinator.
func NewMemoryCollabEngine(peerTTL time.Duration) *MemoryCollabEngine {
	if peerTTL <= 0 {
		peerTTL = 2 * time.Minute
	}
	return &MemoryCollabEngine{
		peerTTL:  peerTTL,
		sessions: make(map[string]*memCollabRoom),
	}
}

func (e *MemoryCollabEngine) getOrCreateLocked(docKey string) *memCollabRoom {
	rm, ok := e.sessions[docKey]
	if !ok {
		rm = &memCollabRoom{
			peers:      make(map[string]CollabPeer),
			blockTexts: make(map[string]string),
		}
		e.sessions[docKey] = rm
	}
	return rm
}

func (e *MemoryCollabEngine) prunePeersLocked(rm *memCollabRoom, now time.Time) []CollabPeer {
	var out []CollabPeer
	for id, p := range rm.peers {
		if now.Sub(p.UpdatedAt) > e.peerTTL {
			delete(rm.peers, id)
			continue
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ActorID < out[j].ActorID })
	return out
}

func (e *MemoryCollabEngine) Heartbeat(_ context.Context, docKey string, peer CollabPeer) ([]CollabPeer, error) {
	now := time.Now().UTC()
	peer.UpdatedAt = now
	e.mu.Lock()
	defer e.mu.Unlock()
	rm := e.getOrCreateLocked(docKey)
	rm.peers[peer.ActorID] = peer
	return e.prunePeersLocked(rm, now), nil
}

func (e *MemoryCollabEngine) ApplyOp(_ context.Context, docKey string, op CollabOperation) (CollabSessionSnapshot, error) {
	now := time.Now().UTC()
	e.mu.Lock()
	defer e.mu.Unlock()
	rm := e.getOrCreateLocked(docKey)
	rm.seq++
	op.Seq = rm.seq
	op.Timestamp = now

	if op.BlockID != "" {
		if !slices.Contains(rm.blockOrder, op.BlockID) {
			rm.blockOrder = append(rm.blockOrder, op.BlockID)
		}
		cur := rm.blockTexts[op.BlockID]
		runes := []rune(cur)
		switch op.Kind {
		case "insert_text":
			idx := max(0, min(len(runes), op.Index))
			ins := []rune(op.Text)
			next := make([]rune, 0, len(runes)+len(ins))
			next = append(next, runes[:idx]...)
			next = append(next, ins...)
			next = append(next, runes[idx:]...)
			rm.blockTexts[op.BlockID] = string(next)
		case "delete_text":
			start := max(0, min(len(runes), op.Index))
			end := max(start, min(len(runes), start+max(0, op.Length)))
			rm.blockTexts[op.BlockID] = string(append(runes[:start], runes[end:]...))
		case "update_block":
			rm.blockTexts[op.BlockID] = op.Text
		case "move_block":
			if curIdx := slices.Index(rm.blockOrder, op.BlockID); curIdx >= 0 {
				rm.blockOrder = slices.Delete(rm.blockOrder, curIdx, curIdx+1)
				to := max(0, min(len(rm.blockOrder), op.Index))
				rm.blockOrder = slices.Insert(rm.blockOrder, to, op.BlockID)
			}
		}
	}
	if len(rm.ops) >= 512 {
		rm.ops = append(rm.ops[1:], op)
	} else {
		rm.ops = append(rm.ops, op)
	}
	if op.ActorID != "" {
		p := rm.peers[op.ActorID]
		p.ActorID = op.ActorID
		if p.Name == "" {
			p.Name = op.ActorID
		}
		p.BlockID = op.BlockID
		p.UpdatedAt = now
		rm.peers[op.ActorID] = p
	}
	return e.snapshotLocked(docKey, rm, 0, now), nil
}

func (e *MemoryCollabEngine) Snapshot(_ context.Context, docKey string, sinceSeq uint64) (CollabSessionSnapshot, error) {
	now := time.Now().UTC()
	e.mu.Lock()
	defer e.mu.Unlock()
	rm := e.getOrCreateLocked(docKey)
	return e.snapshotLocked(docKey, rm, sinceSeq, now), nil
}

func (e *MemoryCollabEngine) snapshotLocked(docKey string, rm *memCollabRoom, sinceSeq uint64, now time.Time) CollabSessionSnapshot {
	texts := make(map[string]string, len(rm.blockTexts))
	for k, v := range rm.blockTexts {
		texts[k] = v
	}
	var ops []CollabOperation
	for _, o := range rm.ops {
		if o.Seq > sinceSeq {
			ops = append(ops, o)
		}
	}
	return CollabSessionSnapshot{
		DocumentKey: docKey,
		ReplicaText: texts,
		BlockOrder:  slices.Clone(rm.blockOrder),
		Peers:       e.prunePeersLocked(rm, now),
		Operations:  ops,
		LatestSeq:   rm.seq,
	}
}

// CMSBackend persists structured CMS entities into a relational SQL database (SQLite/PostgreSQL/MySQL)
// or distributed state store, lifting the single-node local JSON file constraint.
type CMSBackend interface {
	LoadCMSState(ctx context.Context, dst *CMSState) error
	PersistCMSState(ctx context.Context, src *CMSState) error
}

// ClusterReplicator enables multi-node linearizable consensus replication (e.g., via primitives/raft)
// without coupling primitives/admin to any sibling primitive.
type ClusterReplicator interface {
	ProposeAdminState(ctx context.Context, key string, data []byte) error
	LinearizableReadAdminState(ctx context.Context, key string) ([]byte, bool, error)
}

// SQLCMSBackend stores structured CMS content, revisions, terms, menus, and settings in relational SQL tables.
type SQLCMSBackend struct {
	db      *sql.DB
	dialect SQLDialect
}

// NewSQLCMSBackend initializes relational CMS tables on db (`?` for SQLite/MySQL, `$1` for PostgreSQL).
func NewSQLCMSBackend(ctx context.Context, db *sql.DB, dialect SQLDialect) (*SQLCMSBackend, error) {
	if db == nil {
		return nil, errors.New("admin: nil *sql.DB for SQLCMSBackend")
	}
	if dialect == "" {
		dialect = SQLDialectQuestion
	}
	b := &SQLCMSBackend{db: db, dialect: dialect}
	ddls := []string{
		`CREATE TABLE IF NOT EXISTS admin_cms_content (
			id TEXT PRIMARY KEY,
			content_type TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			slug TEXT NOT NULL,
			status TEXT NOT NULL,
			current_revision INTEGER NOT NULL,
			updated_at TEXT NOT NULL,
			payload_json TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS admin_cms_revisions (
			content_id TEXT NOT NULL,
			revision INTEGER NOT NULL,
			author_id TEXT NOT NULL,
			created_at TEXT NOT NULL,
			payload_json TEXT NOT NULL,
			PRIMARY KEY (content_id, revision)
		)`,
		`CREATE TABLE IF NOT EXISTS admin_cms_kv (
			bucket TEXT NOT NULL,
			item_key TEXT NOT NULL,
			payload_json TEXT NOT NULL,
			PRIMARY KEY (bucket, item_key)
		)`,
	}
	for _, ddl := range ddls {
		if _, err := db.ExecContext(ctx, ddl); err != nil {
			return nil, err
		}
	}
	return b, nil
}

func (b *SQLCMSBackend) bind(idx int) string {
	if b.dialect == SQLDialectDollar {
		return "$" + strconv.Itoa(idx)
	}
	return "?"
}

func (b *SQLCMSBackend) LoadCMSState(ctx context.Context, dst *CMSState) error {
	rows, err := b.db.QueryContext(ctx, "SELECT id, payload_json FROM admin_cms_content")
	if err != nil {
		return err
	}
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			_ = rows.Close()
			return err
		}
		var it ContentItem
		if err := json.Unmarshal([]byte(raw), &it); err == nil {
			dst.Content[id] = it
		}
	}
	_ = rows.Close()

	revRows, err := b.db.QueryContext(ctx, "SELECT content_id, payload_json FROM admin_cms_revisions ORDER BY revision ASC")
	if err != nil {
		return err
	}
	dst.Revisions = make(map[string][]ContentRevision)
	for revRows.Next() {
		var cid, raw string
		if err := revRows.Scan(&cid, &raw); err != nil {
			_ = revRows.Close()
			return err
		}
		var rv ContentRevision
		if err := json.Unmarshal([]byte(raw), &rv); err == nil {
			dst.Revisions[cid] = append(dst.Revisions[cid], rv)
		}
	}
	_ = revRows.Close()

	kvRows, err := b.db.QueryContext(ctx, "SELECT bucket, item_key, payload_json FROM admin_cms_kv")
	if err != nil {
		return err
	}
	defer kvRows.Close()
	for kvRows.Next() {
		var bucket, key, raw string
		if err := kvRows.Scan(&bucket, &key, &raw); err != nil {
			return err
		}
		switch bucket {
		case "terms":
			var tm Term
			if json.Unmarshal([]byte(raw), &tm) == nil {
				dst.Terms[key] = tm
			}
		case "menus":
			var mn NavigationMenu
			if json.Unmarshal([]byte(raw), &mn) == nil {
				dst.Menus[key] = mn
			}
		case "settings":
			var rec Record
			if json.Unmarshal([]byte(raw), &rec) == nil {
				dst.Settings[key] = rec
			}
		case "forms":
			var fm FormSpec
			if json.Unmarshal([]byte(raw), &fm) == nil {
				if dst.Forms == nil {
					dst.Forms = make(map[string]FormSpec)
				}
				dst.Forms[key] = fm
			}
		case "form_submissions":
			var sub FormSubmission
			if json.Unmarshal([]byte(raw), &sub) == nil {
				if dst.FormSubmissions == nil {
					dst.FormSubmissions = make(map[string]FormSubmission)
				}
				dst.FormSubmissions[key] = sub
			}
		case "webhooks":
			var wh WebhookEndpoint
			if json.Unmarshal([]byte(raw), &wh) == nil {
				if dst.Webhooks == nil {
					dst.Webhooks = make(map[string]WebhookEndpoint)
				}
				dst.Webhooks[key] = wh
			}
		case "analytics":
			var am ContentAnalyticsMetric
			if json.Unmarshal([]byte(raw), &am) == nil {
				if dst.Analytics == nil {
					dst.Analytics = make(map[string]ContentAnalyticsMetric)
				}
				dst.Analytics[key] = am
			}
		case "autosaves":
			var as ContentAutosave
			if json.Unmarshal([]byte(raw), &as) == nil {
				if dst.Autosaves == nil {
					dst.Autosaves = make(map[string]ContentAutosave)
				}
				dst.Autosaves[key] = as
			}
		case "comments":
			var cm Comment
			if json.Unmarshal([]byte(raw), &cm) == nil {
				if dst.Comments == nil {
					dst.Comments = make(map[string]Comment)
				}
				dst.Comments[key] = cm
			}
		case "users":
			var ua UserAccount
			if json.Unmarshal([]byte(raw), &ua) == nil {
				if dst.Users == nil {
					dst.Users = make(map[string]UserAccount)
				}
				dst.Users[key] = ua
			}
		case "roles":
			var rl RoleSpec
			if json.Unmarshal([]byte(raw), &rl) == nil {
				if dst.Roles == nil {
					dst.Roles = make(map[string]RoleSpec)
				}
				dst.Roles[key] = rl
			}
		case "user_prefs":
			var up ScreenPreference
			if json.Unmarshal([]byte(raw), &up) == nil {
				if dst.UserPrefs == nil {
					dst.UserPrefs = make(map[string]ScreenPreference)
				}
				dst.UserPrefs[key] = up
			}
		}
	}
	return kvRows.Err()
}

func (b *SQLCMSBackend) PersistCMSState(ctx context.Context, src *CMSState) error {
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, "DELETE FROM admin_cms_content"); err != nil {
		return err
	}
	insContent := fmt.Sprintf(
		"INSERT INTO admin_cms_content (id, content_type, tenant_id, slug, status, current_revision, updated_at, payload_json) VALUES (%s, %s, %s, %s, %s, %s, %s, %s)",
		b.bind(1), b.bind(2), b.bind(3), b.bind(4), b.bind(5), b.bind(6), b.bind(7), b.bind(8),
	)
	for id, it := range src.Content {
		raw, _ := json.Marshal(it)
		if _, err := tx.ExecContext(ctx, insContent, id, it.Type, it.TenantID, it.Slug, string(it.Status), it.CurrentRevision, it.UpdatedAt.UTC().Format(time.RFC3339), string(raw)); err != nil {
			return err
		}
	}

	if _, err := tx.ExecContext(ctx, "DELETE FROM admin_cms_revisions"); err != nil {
		return err
	}
	insRev := fmt.Sprintf(
		"INSERT INTO admin_cms_revisions (content_id, revision, author_id, created_at, payload_json) VALUES (%s, %s, %s, %s, %s)",
		b.bind(1), b.bind(2), b.bind(3), b.bind(4), b.bind(5),
	)
	for cid, revs := range src.Revisions {
		for _, rv := range revs {
			raw, _ := json.Marshal(rv)
			if _, err := tx.ExecContext(ctx, insRev, cid, rv.Revision, rv.AuthorID, rv.CreatedAt.UTC().Format(time.RFC3339), string(raw)); err != nil {
				return err
			}
		}
	}

	if _, err := tx.ExecContext(ctx, "DELETE FROM admin_cms_kv"); err != nil {
		return err
	}
	insKV := fmt.Sprintf("INSERT INTO admin_cms_kv (bucket, item_key, payload_json) VALUES (%s, %s, %s)", b.bind(1), b.bind(2), b.bind(3))
	for k, tm := range src.Terms {
		raw, _ := json.Marshal(tm)
		if _, err := tx.ExecContext(ctx, insKV, "terms", k, string(raw)); err != nil {
			return err
		}
	}
	for k, mn := range src.Menus {
		raw, _ := json.Marshal(mn)
		if _, err := tx.ExecContext(ctx, insKV, "menus", k, string(raw)); err != nil {
			return err
		}
	}
	for k, st := range src.Settings {
		raw, _ := json.Marshal(st)
		if _, err := tx.ExecContext(ctx, insKV, "settings", k, string(raw)); err != nil {
			return err
		}
	}
	for k, fm := range src.Forms {
		raw, _ := json.Marshal(fm)
		if _, err := tx.ExecContext(ctx, insKV, "forms", k, string(raw)); err != nil {
			return err
		}
	}
	for k, sub := range src.FormSubmissions {
		raw, _ := json.Marshal(sub)
		if _, err := tx.ExecContext(ctx, insKV, "form_submissions", k, string(raw)); err != nil {
			return err
		}
	}
	for k, wh := range src.Webhooks {
		raw, _ := json.Marshal(wh)
		if _, err := tx.ExecContext(ctx, insKV, "webhooks", k, string(raw)); err != nil {
			return err
		}
	}
	for k, am := range src.Analytics {
		raw, _ := json.Marshal(am)
		if _, err := tx.ExecContext(ctx, insKV, "analytics", k, string(raw)); err != nil {
			return err
		}
	}
	for k, as := range src.Autosaves {
		raw, _ := json.Marshal(as)
		if _, err := tx.ExecContext(ctx, insKV, "autosaves", k, string(raw)); err != nil {
			return err
		}
	}
	for k, cm := range src.Comments {
		raw, _ := json.Marshal(cm)
		if _, err := tx.ExecContext(ctx, insKV, "comments", k, string(raw)); err != nil {
			return err
		}
	}
	for k, ua := range src.Users {
		raw, _ := json.Marshal(ua)
		if _, err := tx.ExecContext(ctx, insKV, "users", k, string(raw)); err != nil {
			return err
		}
	}
	for k, rl := range src.Roles {
		raw, _ := json.Marshal(rl)
		if _, err := tx.ExecContext(ctx, insKV, "roles", k, string(raw)); err != nil {
			return err
		}
	}
	for k, up := range src.UserPrefs {
		raw, _ := json.Marshal(up)
		if _, err := tx.ExecContext(ctx, insKV, "user_prefs", k, string(raw)); err != nil {
			return err
		}
	}
	return tx.Commit()
}
