// Package admin provides a zero-third-party-dependency, standalone Application Back-Office
// and Structured CMS/Publishing Admin Panel for Go applications.
//
// Importing package admin never starts background goroutines, opens network sockets,
// or mutates global application state. All state and routes belong to explicit *Panel
// instances constructed via New.
package admin

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"math"
	"net/http"
	"net/mail"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const Version = "v0.5.0"

var (
	ErrUnauthenticated      = errors.New("admin: authentication required")
	ErrForbidden            = errors.New("admin: permission denied")
	ErrInvalidCSRF          = errors.New("admin: invalid or missing CSRF token")
	ErrNotFound             = errors.New("admin: record not found")
	ErrConflict             = errors.New("admin: conflicting record or version")
	ErrConfirmationRequired = errors.New("admin: destructive operation requires explicit confirmation")
	ErrAuditFailed          = errors.New("admin: mandatory audit log failed")
	ErrOverloaded           = errors.New("admin: admission capacity exceeded")
	ErrPayloadTooLarge      = errors.New("admin: request payload exceeds configured limit")
	ErrUnsupportedMediaType = errors.New("admin: media MIME type not permitted")
	ErrInvalidTransition    = errors.New("admin: invalid editorial workflow state transition")
)

// EditConflictError reports an optimistic concurrency mismatch (stale base_revision)
// while preserving the operator's submitted work in a server-side autosave so zero edits are lost.
type EditConflictError struct {
	ContentID        string       `json:"content_id"`
	BaseRevision     int          `json:"base_revision"`
	CurrentRevision  int          `json:"current_revision"`
	CurrentAuthorID  string       `json:"current_author_id,omitempty"`
	CurrentUpdatedAt time.Time    `json:"current_updated_at"`
	AutosaveID       string       `json:"autosave_id,omitempty"`
	Diff             RevisionDiff `json:"diff"`
}

func (e *EditConflictError) Error() string {
	if e == nil {
		return ErrConflict.Error()
	}
	return fmt.Sprintf("admin: stale edit conflict on %s (submitted base revision v%d, server is at v%d by %s)",
		e.ContentID, e.BaseRevision, e.CurrentRevision, e.CurrentAuthorID)
}

func (e *EditConflictError) Unwrap() error {
	return ErrConflict
}

var slugPattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

type principalCtxKey struct{}

// Principal represents an authenticated administrative operator.
type Principal struct {
	ID           string            `json:"id"`
	Name         string            `json:"name,omitempty"`
	Email        string            `json:"email,omitempty"`
	TenantID     string            `json:"tenant_id,omitempty"`
	Roles        []string          `json:"roles,omitempty"`
	Permissions  []string          `json:"permissions,omitempty"`
	IsSuperAdmin bool              `json:"is_super_admin,omitempty"`
	SessionEpoch int               `json:"session_epoch,omitempty"`
	Attributes   map[string]string `json:"attributes,omitempty"`
}

// HasPermission reports whether p holds perm directly, via wildcard "*", or as IsSuperAdmin.
func (p *Principal) HasPermission(perm string) bool {
	if p == nil {
		return false
	}
	if p.IsSuperAdmin {
		return true
	}
	perm = strings.TrimSpace(perm)
	if perm == "" {
		return true
	}
	for _, granted := range p.Permissions {
		g := strings.TrimSpace(granted)
		if g == "*" || g == perm {
			return true
		}
		if strings.HasSuffix(g, ".*") {
			prefix := strings.TrimSuffix(g, "*")
			if strings.HasPrefix(perm, prefix) {
				return true
			}
		}
	}
	for _, r := range p.Roles {
		if strings.EqualFold(strings.TrimSpace(r), "super_admin") ||
			strings.EqualFold(strings.TrimSpace(r), "admin") ||
			strings.EqualFold(strings.TrimSpace(r), "administrator") {
			return true
		}
	}
	return false
}

// HasRole reports whether p holds the named role (case-insensitive).
func (p *Principal) HasRole(role string) bool {
	if p == nil {
		return false
	}
	want := strings.ToLower(strings.TrimSpace(role))
	if want == "" {
		return false
	}
	for _, r := range p.Roles {
		if strings.ToLower(strings.TrimSpace(r)) == want {
			return true
		}
	}
	return false
}

// WithPrincipal attaches Principal p to ctx.
func WithPrincipal(ctx context.Context, p *Principal) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, principalCtxKey{}, p)
}

// PrincipalFromContext retrieves a Principal previously attached via WithPrincipal.
func PrincipalFromContext(ctx context.Context) (*Principal, bool) {
	if ctx == nil {
		return nil, false
	}
	p, ok := ctx.Value(principalCtxKey{}).(*Principal)
	return p, ok && p != nil && strings.TrimSpace(p.ID) != ""
}

// Authenticator resolves the active operator Principal from an incoming HTTP request.
type Authenticator interface {
	Authenticate(r *http.Request) (*Principal, error)
}

// AuthenticatorFunc adapts a function to Authenticator.
type AuthenticatorFunc func(r *http.Request) (*Principal, error)

func (fn AuthenticatorFunc) Authenticate(r *http.Request) (*Principal, error) {
	return fn(r)
}

// Authorizer evaluates fine-grained RBAC/ABAC/ReBAC access for an administrative operation.
type Authorizer interface {
	Authorize(ctx context.Context, principal *Principal, action string, resource string, record Record) (allowed bool, reason string)
}

// AuthorizerFunc adapts a function to Authorizer.
type AuthorizerFunc func(ctx context.Context, principal *Principal, action string, resource string, record Record) (bool, string)

func (fn AuthorizerFunc) Authorize(ctx context.Context, principal *Principal, action string, resource string, record Record) (bool, string) {
	return fn(ctx, principal, action, resource, record)
}

// Record represents a structured administrative entity map.
type Record map[string]any

func cloneAnyValue(v any) any {
	switch tv := v.(type) {
	case []string:
		return slices.Clone(tv)
	case map[string]any:
		return cloneRecord(tv)
	case Record:
		return cloneRecord(tv)
	case []map[string]any:
		out := make([]map[string]any, len(tv))
		for i, m := range tv {
			out[i] = cloneRecord(m)
		}
		return out
	case []any:
		out := make([]any, len(tv))
		for i, elem := range tv {
			out[i] = cloneAnyValue(elem)
		}
		return out
	default:
		return v
	}
}

func cloneRecord(in Record) Record {
	if in == nil {
		return nil
	}
	out := make(Record, len(in))
	for k, v := range in {
		out[k] = cloneAnyValue(v)
	}
	return out
}

// ValidationError collects per-field validation failures for accessible HTML ErrorBags and 422 JSON responses.
type ValidationError struct {
	Errors map[string][]string `json:"errors"`
}

func (e *ValidationError) Error() string {
	if e == nil || len(e.Errors) == 0 {
		return "admin: validation failed"
	}
	keys := make([]string, 0, len(e.Errors))
	for k := range e.Errors {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s: %s", k, strings.Join(e.Errors[k], "; ")))
	}
	return "validation failed: " + strings.Join(parts, ", ")
}

func (e *ValidationError) Add(field, msg string) {
	if e.Errors == nil {
		e.Errors = make(map[string][]string)
	}
	e.Errors[field] = append(e.Errors[field], msg)
}

func (e *ValidationError) HasAny() bool {
	return e != nil && len(e.Errors) > 0
}

// FieldType enumerates supported typed back-office and CMS custom fields.
type FieldType string

const (
	FieldText     FieldType = "text"
	FieldTextarea FieldType = "textarea"
	FieldNumber   FieldType = "number"
	FieldBoolean  FieldType = "boolean"
	FieldSelect   FieldType = "select"
	FieldEmail    FieldType = "email"
	FieldURL      FieldType = "url"
	FieldSlug     FieldType = "slug"
	FieldDate     FieldType = "date"
	FieldDateTime FieldType = "datetime"
	FieldBadge    FieldType = "badge"
	FieldJSON     FieldType = "json"
	FieldMedia    FieldType = "media"
)

// FieldOption defines an allowed option for FieldSelect or FieldBadge.
type FieldOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
	Tone  string `json:"tone,omitempty"` // neutral | success | warning | danger | info
}

// FieldSpec defines a typed, validated field on a ResourceSpec, ContentTypeSpec, or SettingsGroup.
type FieldSpec struct {
	Name          string              `json:"name"`
	Label         string              `json:"label"`
	Type          FieldType           `json:"type"`
	Required      bool                `json:"required,omitempty"`
	ReadOnly      bool                `json:"read_only,omitempty"`
	Sortable      bool                `json:"sortable,omitempty"`
	Searchable    bool                `json:"searchable,omitempty"`
	Filterable    bool                `json:"filterable,omitempty"`
	HiddenOnIndex bool                `json:"hidden_on_index,omitempty"`
	HiddenOnForm  bool                `json:"hidden_on_form,omitempty"`
	Placeholder   string              `json:"placeholder,omitempty"`
	HelpText      string              `json:"help_text,omitempty"`
	Default       any                 `json:"default,omitempty"`
	Options       []FieldOption       `json:"options,omitempty"`
	BelongsTo     *BelongsToSpec      `json:"belongs_to,omitempty"`
	Validator     func(val any) error `json:"-"`
}

// FilterSpec defines a discrete quick-filter control on a Resource index view.
type FilterSpec struct {
	Field   string        `json:"field"`
	Label   string        `json:"label"`
	Options []FieldOption `json:"options"`
}

// ActionScope specifies whether an ActionSpec operates on a single row, a bulk selection, or both.
type ActionScope string

const (
	ActionScopeRow  ActionScope = "row"
	ActionScopeBulk ActionScope = "bulk"
	ActionScopeBoth ActionScope = "both"
)

// ActionSpec declares an audited, permission-checked operation on one or more Resource records.
type ActionSpec struct {
	Name               string                                                                                                     `json:"name"`
	Label              string                                                                                                     `json:"label"`
	Scope              ActionScope                                                                                                `json:"scope"`
	ConfirmDestructive bool                                                                                                       `json:"confirm_destructive,omitempty"`
	RequiredPermission string                                                                                                     `json:"required_permission,omitempty"`
	Handler            func(ctx context.Context, p *Panel, principal *Principal, ids []string, input map[string]any) (any, error) `json:"-"`
}

// ResourceSpec declares a typed Back-Office CRUD resource.
type ResourceSpec struct {
	Slug               string                `json:"slug"`
	Title              string                `json:"title"`
	SingularTitle      string                `json:"singular_title,omitempty"`
	Group              string                `json:"group,omitempty"`
	Description        string                `json:"description,omitempty"`
	Table              string                `json:"table,omitempty"`
	Fields             []FieldSpec           `json:"fields"`
	Filters            []FilterSpec          `json:"filters,omitempty"`
	SavedViews         []SavedViewSpec       `json:"saved_views,omitempty"`
	Workflow           *ResourceWorkflowSpec `json:"workflow,omitempty"`
	HasMany            []HasManySpec         `json:"has_many,omitempty"`
	DefaultSort        string                `json:"default_sort,omitempty"`
	DefaultSortDesc    bool                  `json:"default_sort_desc,omitempty"`
	RequiredPermission string                `json:"required_permission,omitempty"`
	TenantScoped       bool                  `json:"tenant_scoped,omitempty"`
	ConfirmDelete      bool                  `json:"confirm_delete,omitempty"`
	DisableCreate      bool                  `json:"disable_create,omitempty"`
	DisableUpdate      bool                  `json:"disable_update,omitempty"`
	DisableDelete      bool                  `json:"disable_delete,omitempty"`
	Actions            map[string]ActionSpec `json:"actions,omitempty"`
}

// WidgetPoint represents a single data point in an admin dashboard SVG sparkline or bar widget.
type WidgetPoint struct {
	Label string  `json:"label"`
	Value float64 `json:"value"`
}

// WidgetData holds rendered metrics for a dashboard WidgetSpec.
type WidgetData struct {
	ID       string        `json:"id"`
	Title    string        `json:"title"`
	Kind     string        `json:"kind"` // kpi | sparkline | bars | status
	Value    string        `json:"value,omitempty"`
	Subtitle string        `json:"subtitle,omitempty"`
	Delta    string        `json:"delta,omitempty"`
	Tone     string        `json:"tone,omitempty"` // neutral | success | warning | danger | info
	Series   []WidgetPoint `json:"series,omitempty"`
}

// WidgetSpec registers a live KPI, sparkline, bar chart, or health card on the Admin Dashboard.
type WidgetSpec struct {
	ID                 string                                                                        `json:"id"`
	Title              string                                                                        `json:"title"`
	Order              int                                                                           `json:"order"`
	RequiredPermission string                                                                        `json:"required_permission,omitempty"`
	Resolve            func(ctx context.Context, p *Panel, principal *Principal) (WidgetData, error) `json:"-"`
}

// SettingsGroup defines a typed, audited configuration group (e.g., "general", "publishing", "security").
type SettingsGroup struct {
	Slug               string      `json:"slug"`
	Title              string      `json:"title"`
	Description        string      `json:"description,omitempty"`
	RequiredPermission string      `json:"required_permission,omitempty"`
	Fields             []FieldSpec `json:"fields"`
}

// AuditEntry captures an immutable administrative audit event.
type AuditEntry struct {
	ID        string         `json:"id"`
	Timestamp time.Time      `json:"timestamp"`
	ActorID   string         `json:"actor_id"`
	TenantID  string         `json:"tenant_id,omitempty"`
	Event     string         `json:"event"`
	Resource  string         `json:"resource"`
	RecordID  string         `json:"record_id,omitempty"`
	Summary   string         `json:"summary,omitempty"`
	Changes   map[string]any `json:"changes,omitempty"`
}

// AuditSink persists and queries administrative audit trails.
type AuditSink interface {
	Record(ctx context.Context, entry AuditEntry) error
	List(ctx context.Context, tenantID string, limit int, filterResource string) ([]AuditEntry, error)
}

// MemoryAuditSink stores audit entries in a bounded thread-safe circular buffer.
type MemoryAuditSink struct {
	mu       sync.RWMutex
	capacity int
	entries  []AuditEntry
}

// NewMemoryAuditSink creates a bounded in-memory AuditSink (default capacity 2048).
func NewMemoryAuditSink(capacity int) *MemoryAuditSink {
	if capacity <= 0 {
		capacity = 2048
	}
	return &MemoryAuditSink{
		capacity: capacity,
		entries:  make([]AuditEntry, 0, min(capacity, 256)),
	}
}

func (s *MemoryAuditSink) Record(_ context.Context, entry AuditEntry) error {
	if entry.ID == "" {
		entry.ID = newRandomID("aud")
	}
	if entry.Timestamp.IsZero() {
		entry.Timestamp = time.Now().UTC()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.entries) >= s.capacity {
		copy(s.entries, s.entries[1:])
		s.entries[len(s.entries)-1] = entry
	} else {
		s.entries = append(s.entries, entry)
	}
	return nil
}

func (s *MemoryAuditSink) List(_ context.Context, tenantID string, limit int, filterResource string) ([]AuditEntry, error) {
	if limit <= 0 {
		limit = 100
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]AuditEntry, 0, min(limit, len(s.entries)))
	for i := len(s.entries) - 1; i >= 0 && len(out) < limit; i-- {
		e := s.entries[i]
		if tenantID != "" && e.TenantID != "" && e.TenantID != tenantID {
			continue
		}
		if filterResource != "" && !strings.EqualFold(e.Resource, filterResource) {
			continue
		}
		out = append(out, e)
	}
	return out, nil
}

type fileAuditFrame struct {
	CRC   uint32     `json:"crc"`
	Entry AuditEntry `json:"entry"`
}

// FileAuditSink persists CRC32-verified NDJSON audit frames to disk alongside an in-memory index.
type FileAuditSink struct {
	mu   sync.Mutex
	path string
	mem  *MemoryAuditSink
}

// NewFileAuditSink opens or creates a durable CRC32-verified NDJSON audit log file with 0600 permissions.
func NewFileAuditSink(path string, maxMemoryEntries int) (*FileAuditSink, error) {
	clean := filepath.Clean(strings.TrimSpace(path))
	if clean == "" || clean == "." {
		return nil, errors.New("admin: invalid FileAuditSink path")
	}
	if err := os.MkdirAll(filepath.Dir(clean), 0o700); err != nil {
		return nil, err
	}
	mem := NewMemoryAuditSink(maxMemoryEntries)
	if f, err := os.Open(clean); err == nil {
		defer f.Close()
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			var frame fileAuditFrame
			if err := json.Unmarshal([]byte(line), &frame); err != nil {
				return nil, fmt.Errorf("admin: corrupt audit frame: %w", err)
			}
			payload, err := json.Marshal(frame.Entry)
			if err != nil || crc32.ChecksumIEEE(payload) != frame.CRC {
				return nil, errors.New("admin: audit frame CRC32 mismatch")
			}
			_ = mem.Record(context.Background(), frame.Entry)
		}
		if err := sc.Err(); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return &FileAuditSink{path: clean, mem: mem}, nil
}

func (s *FileAuditSink) Record(ctx context.Context, entry AuditEntry) error {
	if entry.ID == "" {
		entry.ID = newRandomID("aud")
	}
	if entry.Timestamp.IsZero() {
		entry.Timestamp = time.Now().UTC()
	}
	payload, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	frameBytes, err := json.Marshal(fileAuditFrame{
		CRC:   crc32.ChecksumIEEE(payload),
		Entry: entry,
	})
	if err != nil {
		return err
	}
	frameBytes = append(frameBytes, '\n')

	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := os.OpenFile(s.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(frameBytes)
	syncErr := f.Sync()
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	if syncErr != nil {
		return syncErr
	}
	if closeErr != nil {
		return closeErr
	}
	return s.mem.Record(ctx, entry)
}

func (s *FileAuditSink) List(ctx context.Context, tenantID string, limit int, filterResource string) ([]AuditEntry, error) {
	return s.mem.List(ctx, tenantID, limit, filterResource)
}

func newRandomID(prefix string) string {
	var buf [12]byte
	_, _ = rand.Read(buf[:])
	if prefix == "" {
		return hex.EncodeToString(buf[:])
	}
	return prefix + "_" + hex.EncodeToString(buf[:])
}

// Slugify converts an arbitrary title into a clean URL/identifier slug.
func Slugify(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	lastDash := false
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash && b.Len() > 0 {
			b.WriteByte('-')
			lastDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

// ValidateAndCoerceFields validates and coerces raw input fields against specs.
// If partial is true (e.g. PATCH), omitted fields are not checked for Required unless present and empty.
func ValidateAndCoerceFields(specs []FieldSpec, raw map[string]any, partial bool) (Record, *ValidationError) {
	out := make(Record)
	verr := &ValidationError{}

	for _, f := range specs {
		if f.ReadOnly {
			continue
		}
		rawVal, present := raw[f.Name]
		if !present {
			if !partial {
				if f.Default != nil {
					out[f.Name] = f.Default
					continue
				}
				if f.Required && f.Type != FieldBoolean {
					verr.Add(f.Name, fmt.Sprintf("%s is required", fieldLabel(f)))
				} else if f.Type == FieldBoolean {
					out[f.Name] = false
				}
			}
			continue
		}

		strVal := strings.TrimSpace(fmt.Sprint(rawVal))
		if rawVal == nil || strVal == "" {
			if f.Type == FieldBoolean {
				out[f.Name] = false
				continue
			}
			if f.Required {
				verr.Add(f.Name, fmt.Sprintf("%s is required", fieldLabel(f)))
				continue
			}
			out[f.Name] = ""
			continue
		}

		var coerced any
		switch f.Type {
		case FieldBoolean:
			switch tv := rawVal.(type) {
			case bool:
				coerced = tv
			default:
				low := strings.ToLower(strVal)
				coerced = low == "true" || low == "1" || low == "on" || low == "yes"
			}
		case FieldNumber:
			switch tv := rawVal.(type) {
			case float64:
				if math.IsNaN(tv) || math.IsInf(tv, 0) {
					verr.Add(f.Name, fmt.Sprintf("%s must be a finite number", fieldLabel(f)))
					continue
				}
				coerced = tv
			case int:
				coerced = float64(tv)
			case int64:
				coerced = float64(tv)
			default:
				num, err := strconv.ParseFloat(strVal, 64)
				if err != nil || math.IsNaN(num) || math.IsInf(num, 0) {
					verr.Add(f.Name, fmt.Sprintf("%s must be a valid number", fieldLabel(f)))
					continue
				}
				coerced = num
			}
		case FieldEmail:
			addr, err := mail.ParseAddress(strVal)
			if err != nil || addr.Address != strVal {
				verr.Add(f.Name, fmt.Sprintf("%s must be a valid email address", fieldLabel(f)))
				continue
			}
			coerced = strings.ToLower(strVal)
		case FieldURL:
			u, err := url.Parse(strVal)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				verr.Add(f.Name, fmt.Sprintf("%s must be an http:// or https:// URL", fieldLabel(f)))
				continue
			}
			coerced = strVal
		case FieldSlug:
			slug := Slugify(strVal)
			if slug == "" || !slugPattern.MatchString(slug) {
				verr.Add(f.Name, fmt.Sprintf("%s must contain letters, numbers, or hyphens", fieldLabel(f)))
				continue
			}
			coerced = slug
		case FieldSelect, FieldBadge:
			if len(f.Options) > 0 {
				validOpt := false
				for _, opt := range f.Options {
					if opt.Value == strVal {
						validOpt = true
						break
					}
				}
				if !validOpt {
					verr.Add(f.Name, fmt.Sprintf("%s has an unsupported selection", fieldLabel(f)))
					continue
				}
			}
			coerced = strVal
		case FieldDate:
			if _, err := time.Parse("2006-01-02", strVal); err != nil {
				verr.Add(f.Name, fmt.Sprintf("%s must be YYYY-MM-DD", fieldLabel(f)))
				continue
			}
			coerced = strVal
		case FieldDateTime:
			if _, err := parseFlexibleTime(strVal); err != nil {
				verr.Add(f.Name, fmt.Sprintf("%s must be RFC3339 or YYYY-MM-DDTHH:MM", fieldLabel(f)))
				continue
			}
			coerced = strVal
		case FieldJSON:
			switch rawVal.(type) {
			case map[string]any, []any:
				rawJSON, err := json.Marshal(rawVal)
				if err != nil {
					verr.Add(f.Name, fmt.Sprintf("%s must be valid JSON", fieldLabel(f)))
					continue
				}
				coerced = string(rawJSON)
			default:
				var tmp any
				if err := json.Unmarshal([]byte(strVal), &tmp); err != nil {
					verr.Add(f.Name, fmt.Sprintf("%s must be valid JSON", fieldLabel(f)))
					continue
				}
				coerced = strVal
			}
		default:
			coerced = strVal
		}

		if f.Validator != nil {
			if err := f.Validator(coerced); err != nil {
				verr.Add(f.Name, err.Error())
				continue
			}
		}
		out[f.Name] = coerced
	}

	if verr.HasAny() {
		return nil, verr
	}
	return out, nil
}

func fieldLabel(f FieldSpec) string {
	if strings.TrimSpace(f.Label) != "" {
		return f.Label
	}
	return f.Name
}

func parseFlexibleTime(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	for _, layout := range []string{
		time.RFC3339,
		time.RFC3339Nano,
		"2006-01-02T15:04:05",
		"2006-01-02T15:04",
		"2006-01-02 15:04:05",
		"2006-01-02",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid datetime %q", s)
}

// SanitizeCSVCell neutralizes spreadsheet formula injection (OWASP CSV Injection)
// by prefixing leading '=', '+', '-', '@', '\t', or '\r' characters with a single quote.
func SanitizeCSVCell(val string) string {
	if val == "" {
		return ""
	}
	switch val[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + val
	default:
		return val
	}
}
