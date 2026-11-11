package live

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"html/template"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"unicode"
)

// HTML represents server-rendered markup explicitly trusted for Live DOM morphing.
// Always construct HTML using RenderTemplate (html/template) or escaped builders;
// never cast untrusted user strings directly to HTML.
type HTML = template.HTML

// Params holds mount query/route/parent parameters passed into a component.
type Params map[string]any

func (p Params) String(key string) string {
	if p == nil {
		return ""
	}
	v, ok := p[key]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

func (p Params) Int(key string, fallback int) int {
	s := p.String(key)
	if s == "" {
		return fallback
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return fallback
	}
	return n
}

func (p Params) Bool(key string) bool {
	s := strings.ToLower(strings.TrimSpace(p.String(key)))
	return s == "1" || s == "true" || s == "yes" || s == "on"
}

// Component is the core contract implemented by every RawGo Live component.
type Component interface {
	Name() string
	Render(ctx context.Context) (HTML, error)
}

// Factory constructs a fresh instance of a registered Component.
type Factory func() Component

// StatelessComponent may be implemented by components that depend only on Props
// and require no server-side session retention or state mutation.
type StatelessComponent interface {
	Component
	Stateless() bool
}

// Mounter runs once when a component is initially mounted via SSR or WebSocket.
type Mounter interface {
	Mount(ctx context.Context, params Params) error
}

// Hydrater runs immediately after exported state fields are restored from a snapshot.
type Hydrater interface {
	Hydrate(ctx context.Context) error
}

// Dehydrater runs immediately before exported state fields are serialized into a snapshot.
type Dehydrater interface {
	Dehydrate(ctx context.Context) error
}

// Updater intercepts reactive field bindings (live:model / $set) before and after assignment.
type Updater interface {
	Updating(ctx context.Context, field string, value any) error
	Updated(ctx context.Context, field string, value any) error
}

// Unmounter releases component-owned resources when a session closes or unmounts.
type Unmounter interface {
	Unmount(ctx context.Context)
}

// ActionAuthorizer enforces per-action authentication and authorization boundaries.
type ActionAuthorizer interface {
	AuthorizeAction(ctx context.Context, action string, params map[string]any) error
}

// ConflictResolver allows components to resolve concurrent multi-tab or optimistic revision mismatches.
type ConflictResolver interface {
	ResolveConflict(ctx context.Context, clientRev, serverRev uint64, action string, params map[string]any) error
}

// RoomSubscriber declares initial rooms this component wishes to subscribe to (subject to RoomAuthorizer).
type RoomSubscriber interface {
	Rooms() []string
}

// DispatchedEvent describes a browser-targeted custom event emitted during an action.
type DispatchedEvent struct {
	Name   string `json:"name"`
	Detail any    `json:"detail,omitempty"`
}

// ComponentRelay describes a server-side component-to-component message queued during an action.
type ComponentRelay struct {
	TargetID string         `json:"targetId"`
	Action   string         `json:"action"`
	Params   map[string]any `json:"params,omitempty"`
}

// StreamEffect describes an incremental DOM stream fragment (append, prepend, replace, delete, delta).
type StreamEffect struct {
	Target   string         `json:"target"`
	HTML     string         `json:"html,omitempty"`
	Mode     string         `json:"mode"` // "append", "prepend", "replace", "delete", "delta"
	ItemID   string         `json:"itemId,omitempty"`
	Limit    int            `json:"limit,omitempty"`
	StreamID string         `json:"streamId,omitempty"`
	Done     bool           `json:"done,omitempty"`
	Meta     map[string]any `json:"meta,omitempty"`
}

// ModalEffect instructs the client runtime to open or close a native <dialog> element.
type ModalEffect struct {
	DialogID string `json:"dialogId"`
	Action   string `json:"action"` // "open" or "close"
}

// AnnounceEffect drives the centralized polite or assertive ARIA live region on the page.
type AnnounceEffect struct {
	Message   string `json:"message"`
	Assertive bool   `json:"assertive,omitempty"`
}

// asyncTaskSpec queues a background goroutine to launch after the current turn releases its component lock.
type asyncTaskSpec struct {
	name string
	fn   func(ctx context.Context) error
}

// SideEffects bundles non-DOM-tree side effects produced during a single component turn.
type SideEffects struct {
	Events      []DispatchedEvent `json:"events,omitempty"`
	NavigateURL string            `json:"navigate,omitempty"`
	PatchURL    string            `json:"patchUrl,omitempty"`
	ReplaceURL  bool              `json:"replaceUrl,omitempty"`
	Modals      []ModalEffect     `json:"modals,omitempty"`
	Toasts      []Toast           `json:"toasts,omitempty"`
	Announce    *AnnounceEffect   `json:"announce,omitempty"`
	Streams     []StreamEffect    `json:"streams,omitempty"`
	Teleports      []TeleportEffect      `json:"teleports,omitempty"`
	Downloads      []DownloadEffect      `json:"downloads,omitempty"`
	ViewTransition *ViewTransitionEffect `json:"viewTransition,omitempty"`
	Targets        []string              `json:"targets,omitempty"`
	SkipRender  bool              `json:"-"`
	Relays      []ComponentRelay  `json:"-"`
	Tasks       []asyncTaskSpec   `json:"-"`
}

type baseAccessor interface {
	liveBase() *ComponentBase
}

// ComponentBase can be embedded into any Live component struct (`live.ComponentBase` with `live:"-"`)
// to gain zero-boilerplate access to component identity, principal context, validation errors,
// child component composition, modals, toasts, ARIA announcements, streams, and async tasks.
type ComponentBase struct {
	mu          sync.Mutex
	self        Component
	id          string
	revision    uint64
	principal   Principal
	props       Params
	errors      *ErrorBag
	effects     SideEffects
	engine      *Engine
	session     *clientSession
	childStates map[string]string
}

func (b *ComponentBase) liveBase() *ComponentBase { return b }

// ID returns the stable server-assigned or application-assigned component instance ID.
func (b *ComponentBase) ID() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.id
}

// SetID sets the component instance ID before initial mount.
func (b *ComponentBase) SetID(id string) {
	b.mu.Lock()
	b.id = id
	b.mu.Unlock()
}

// Revision returns the current monotonic state revision of this component instance.
func (b *ComponentBase) Revision() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.revision
}

// Principal returns the authenticated/session security context bound to this turn.
func (b *ComponentBase) Principal() Principal {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.principal
}

// Props returns the immutable mount properties supplied to this component.
func (b *ComponentBase) Props() Params {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.props == nil {
		return Params{}
	}
	return b.props
}

// Errors returns the component's field-level validation ErrorBag.
func (b *ComponentBase) Errors() *ErrorBag {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.errors == nil {
		b.errors = NewErrorBag()
	}
	return b.errors
}

// Validate returns a fluent Validator bound to this component's ErrorBag (clearing prior errors first).
func (b *ComponentBase) Validate() *Validator {
	bag := b.Errors()
	bag.Clear()
	return NewValidator(bag)
}

// AddError adds a field validation error.
func (b *ComponentBase) AddError(field, message string) {
	b.Errors().Add(field, message)
}

// ClearErrors clears all field validation errors.
func (b *ComponentBase) ClearErrors() {
	b.Errors().Clear()
}

// Emit dispatches a browser CustomEvent (`live:<name>` and `<name>`) after the patch applies.
func (b *ComponentBase) Emit(name string, detail any) {
	if name == "" {
		return
	}
	b.mu.Lock()
	b.effects.Events = append(b.effects.Events, DispatchedEvent{Name: name, Detail: detail})
	b.mu.Unlock()
}

// EmitTo invokes an action on another Live component mounted in the same client session.
func (b *ComponentBase) EmitTo(targetComponentID, action string, params map[string]any) {
	if targetComponentID == "" || action == "" {
		return
	}
	b.mu.Lock()
	b.effects.Relays = append(b.effects.Relays, ComponentRelay{
		TargetID: targetComponentID,
		Action:   action,
		Params:   params,
	})
	b.mu.Unlock()
}

// Navigate instructs the browser runtime to navigate to url.
func (b *ComponentBase) Navigate(url string) {
	b.mu.Lock()
	b.effects.NavigateURL = url
	b.mu.Unlock()
}

// OpenModal instructs the browser runtime to open a native <dialog id="..."> via .showModal().
func (b *ComponentBase) OpenModal(dialogID string) {
	if dialogID == "" {
		return
	}
	b.mu.Lock()
	b.effects.Modals = append(b.effects.Modals, ModalEffect{DialogID: dialogID, Action: "open"})
	b.mu.Unlock()
}

// CloseModal instructs the browser runtime to close a native <dialog id="..."> via .close().
func (b *ComponentBase) CloseModal(dialogID string) {
	if dialogID == "" {
		return
	}
	b.mu.Lock()
	b.effects.Modals = append(b.effects.Modals, ModalEffect{DialogID: dialogID, Action: "close"})
	b.mu.Unlock()
}

// PushToast enqueues an accessible popover="manual" notification in the client toast stack.
func (b *ComponentBase) PushToast(t Toast) {
	if t.Message == "" {
		return
	}
	b.mu.Lock()
	b.effects.Toasts = append(b.effects.Toasts, t)
	b.mu.Unlock()
}

// Announce sends a polite or assertive message to the page's centralized ARIA live region.
func (b *ComponentBase) Announce(message string, assertive bool) {
	if strings.TrimSpace(message) == "" {
		return
	}
	b.mu.Lock()
	b.effects.Announce = &AnnounceEffect{Message: message, Assertive: assertive}
	b.mu.Unlock()
}

// StreamChunk appends, prepends, or replaces HTML inside a target selector without full re-render.
func (b *ComponentBase) StreamChunk(targetSelector string, chunk HTML, mode string) {
	if targetSelector == "" {
		return
	}
	if mode != "prepend" && mode != "replace" {
		mode = "append"
	}
	b.mu.Lock()
	b.effects.Streams = append(b.effects.Streams, StreamEffect{
		Target: targetSelector,
		HTML:   string(chunk),
		Mode:   mode,
	})
	b.mu.Unlock()
}

// TargetSubtrees restricts DOM morphing on this turn to specific CSS selectors inside the component root.
func (b *ComponentBase) TargetSubtrees(selectors ...string) {
	b.mu.Lock()
	b.effects.Targets = append(b.effects.Targets, selectors...)
	b.mu.Unlock()
}

// SkipRender marks the current action turn as side-effect-only, skipping HTML rendering & DOM patching.
func (b *ComponentBase) SkipRender() {
	b.mu.Lock()
	b.effects.SkipRender = true
	b.mu.Unlock()
}

// PeekUpload inspects a validated file uploaded by the current session without consuming it.
func (b *ComponentBase) PeekUpload(ref string) (UploadedFile, bool) {
	b.mu.Lock()
	eng := b.engine
	sid := b.principal.SessionID
	b.mu.Unlock()
	if eng == nil || eng.uploads == nil {
		return UploadedFile{}, false
	}
	return eng.uploads.Peek(sid, ref)
}

// ConsumeUpload retrieves and removes a validated file uploaded by the current session.
func (b *ComponentBase) ConsumeUpload(ref string) (UploadedFile, bool) {
	b.mu.Lock()
	eng := b.engine
	sid := b.principal.SessionID
	b.mu.Unlock()
	if eng == nil || eng.uploads == nil {
		return UploadedFile{}, false
	}
	return eng.uploads.Consume(sid, ref)
}

// RenderChild mounts or updates a nested child Live component within this parent component.
// The child maintains an independent component ID (`<parentID>:<slotKey>`), its own sealed
// snapshot, and can handle browser actions directly while also receiving updated props from its parent.
func (b *ComponentBase) RenderChild(ctx context.Context, slotKey, childName string, props Params) (HTML, error) {
	b.mu.Lock()
	eng := b.engine
	parentID := b.id
	p := b.principal
	sess := b.session
	if b.childStates == nil {
		b.childStates = make(map[string]string)
	}
	existingSnap := b.childStates[slotKey]
	b.mu.Unlock()

	if eng == nil {
		return "", errors.New("live: RenderChild requires an active Engine")
	}
	childID := parentID + ":" + slotKey
	rendered, newSnap, err := eng.renderNestedChild(ctx, sess, p, childName, childID, existingSnap, props)
	if err != nil {
		return "", err
	}
	b.mu.Lock()
	b.childStates[slotKey] = newSnap
	b.mu.Unlock()
	return rendered, nil
}

// StartTask queues a bounded, cancellable background goroutine owned by this component's session.
// Inside fn, perform slow I/O without holding locks, then call Mutate(func() { ... }) to update
// component fields safely before StartTask automatically re-renders and pushes a DOM patch.
func (b *ComponentBase) StartTask(name string, fn func(ctx context.Context) error) error {
	if fn == nil {
		return nil
	}
	b.mu.Lock()
	sess := b.session
	if sess == nil {
		b.mu.Unlock()
		return errors.New("live: StartTask requires an active persistent session (WebSocket or SSE)")
	}
	b.effects.Tasks = append(b.effects.Tasks, asyncTaskSpec{name: name, fn: fn})
	b.mu.Unlock()
	return nil
}

// Mutate acquires the component instance's serialization lock around fn so asynchronous
// StartTask goroutines can update component struct fields with zero data races.
func (b *ComponentBase) Mutate(fn func()) {
	if fn == nil {
		return
	}
	b.mu.Lock()
	sess := b.session
	id := b.id
	b.mu.Unlock()
	if sess != nil {
		sess.mutateComponentState(id, fn)
		return
	}
	fn()
}

// FallbackInputs renders hidden <input> fields inside a <form method="POST" action="/_live/action" live:submit="...">
// so the exact same Live form works seamlessly across multiple turns even when JavaScript is disabled.
func (b *ComponentBase) FallbackInputs(action, returnTo string) HTML {
	b.mu.Lock()
	eng := b.engine
	comp := b.self
	id := b.id
	rev := b.revision
	p := b.principal
	props := b.props
	var children map[string]string
	if len(b.childStates) > 0 {
		children = make(map[string]string, len(b.childStates))
		for k, v := range b.childStates {
			children[k] = v
		}
	}
	b.mu.Unlock()

	if eng == nil || comp == nil {
		return ""
	}
	snap, err := eng.codec.Seal(SnapshotPayload{
		ID:       id,
		Name:     comp.Name(),
		Revision: rev,
		State:    extractStateMap(comp),
		Props:    props,
		Children: children,
	}, p)
	if err != nil {
		return ""
	}
	csrf := ""
	if p.Meta != nil {
		csrf = p.Meta["csrf"]
	}
	if csrf == "" {
		csrf = GenerateCSRF(eng.cfg.Secret, p.SessionID, eng.now())
	}
	return eng.FormFallbackInputs(MountResult{
		ID:       id,
		Name:     comp.Name(),
		Snapshot: snap,
		Revision: rev,
		CSRF:     csrf,
	}, action, returnTo)
}

// RenderView renders the named template via the Engine's configured ViewRenderer
// (such as rawgo-view / Blade when composed in MVC or an application), falling back
// to RenderTemplate with fallbackTemplate if no ViewRenderer is configured.
func (b *ComponentBase) RenderView(ctx context.Context, viewName string, data any, fallbackTemplate ...string) (HTML, error) {
	b.mu.Lock()
	eng := b.engine
	b.mu.Unlock()
	if eng != nil && eng.cfg.ViewRenderer != nil {
		out, err := eng.cfg.ViewRenderer(ctx, viewName, data)
		if err == nil {
			return out, nil
		}
		if len(fallbackTemplate) == 0 || fallbackTemplate[0] == "" {
			return "", err
		}
	}
	if len(fallbackTemplate) > 0 && fallbackTemplate[0] != "" {
		return RenderTemplate(viewName, fallbackTemplate[0], data)
	}
	return "", fmt.Errorf("live: no ViewRenderer configured for view %q and no fallback template supplied", viewName)
}

func (b *ComponentBase) drainEffects() SideEffects {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := b.effects
	b.effects = SideEffects{}
	return out
}

func (b *ComponentBase) bindRuntime(eng *Engine, sess *clientSession, self Component, id string, rev uint64, p Principal, props Params, children map[string]string) {
	b.mu.Lock()
	b.engine = eng
	b.session = sess
	b.self = self
	b.id = id
	b.revision = rev
	b.principal = p
	if props != nil {
		b.props = props
	} else if b.props == nil {
		b.props = Params{}
	}
	if children != nil {
		cp := make(map[string]string, len(children))
		for k, v := range children {
			cp[k] = v
		}
		b.childStates = cp
	}
	b.mu.Unlock()
}

func (b *ComponentBase) copyChildren() map[string]string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.childStates) == 0 {
		return nil
	}
	cp := make(map[string]string, len(b.childStates))
	for k, v := range b.childStates {
		cp[k] = v
	}
	return cp
}

// Escape HTML-escapes an untrusted string for safe attribute or text interpolation.
func Escape(s string) string {
	return html.EscapeString(s)
}

var templateCache sync.Map // string -> *template.Template

var defaultTemplateFuncs = template.FuncMap{
	"safeHTML": func(s string) HTML { return HTML(s) },
	"ariaInvalid": func(hasErr bool) template.HTMLAttr {
		if hasErr {
			return `aria-invalid="true"`
		}
		return ""
	},
	"jsonAttr": func(v any) string {
		b, _ := json.Marshal(v)
		return string(b)
	},
}

// RenderTemplate compiles (once, cached by name+source) and executes an html/template
// with context-aware auto-escaping, returning trusted HTML.
func RenderTemplate(name, tmplSource string, data any) (HTML, error) {
	cacheKey := name + "\x00" + tmplSource
	var tmpl *template.Template
	if cached, ok := templateCache.Load(cacheKey); ok {
		tmpl = cached.(*template.Template)
	} else {
		parsed, err := template.New(name).Funcs(defaultTemplateFuncs).Parse(tmplSource)
		if err != nil {
			return "", err
		}
		actual, _ := templateCache.LoadOrStore(cacheKey, parsed)
		tmpl = actual.(*template.Template)
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return "", err
	}
	return HTML(buf.String()), nil
}

// --- Cached Reflection Metadata Engine ---

var typeMetaCache sync.Map // reflect.Type -> *componentTypeMeta

type fieldMeta struct {
	index    int
	goName   string
	wireName string
	typ      reflect.Type
}

type methodSigKind uint8

const (
	sigNone methodSigKind = iota
	sigCtxOnly
	sigArgOnly
	sigCtxAndArg
)

type methodMeta struct {
	index   int
	name    string
	sigKind methodSigKind
	argType reflect.Type
	hasErr  bool
}

type componentTypeMeta struct {
	fields      []fieldMeta
	fieldLookup map[string]*fieldMeta // wireName, lowerName, GoName -> *fieldMeta
	methods     map[string]methodMeta // exact, lower, snake_case -> methodMeta
}

var (
	ctxInterfaceType = reflect.TypeFor[context.Context]()
	errInterfaceType = reflect.TypeFor[error]()
	baseStructType   = reflect.TypeFor[ComponentBase]()
	errorBagPtrType  = reflect.TypeFor[*ErrorBag]()
)

var reservedComponentMethods = map[string]bool{
	"Name":            true,
	"Render":          true,
	"Stateless":       true,
	"Mount":           true,
	"Hydrate":         true,
	"Dehydrate":       true,
	"Updating":        true,
	"Updated":         true,
	"Unmount":         true,
	"AuthorizeAction": true,
	"ResolveConflict": true,
	"Rooms":           true,
	// Embedded ComponentBase public methods must not be callable as remote browser actions!
	"ID":             true,
	"SetID":          true,
	"Revision":       true,
	"Principal":      true,
	"Props":          true,
	"Errors":         true,
	"Validate":       true,
	"AddError":       true,
	"ClearErrors":    true,
	"Emit":           true,
	"EmitTo":         true,
	"Navigate":       true,
	"OpenModal":      true,
	"CloseModal":     true,
	"PushToast":      true,
	"Announce":       true,
	"StreamChunk":    true,
	"TargetSubtrees": true,
	"SkipRender":     true,
	"PeekUpload":     true,
	"ConsumeUpload":  true,
	"RenderChild":    true,
	"StartTask":          true,
	"Mutate":             true,
	"FallbackInputs":     true,
	"WithViewTransition": true,
	"RenderView":         true,
}

func getComponentMeta(c Component) *componentTypeMeta {
	ptrType := reflect.TypeOf(c)
	if cached, ok := typeMetaCache.Load(ptrType); ok {
		return cached.(*componentTypeMeta)
	}
	meta := buildComponentMeta(ptrType)
	actual, _ := typeMetaCache.LoadOrStore(ptrType, meta)
	return actual.(*componentTypeMeta)
}

func buildComponentMeta(ptrType reflect.Type) *componentTypeMeta {
	meta := &componentTypeMeta{
		fieldLookup: make(map[string]*fieldMeta),
		methods:     make(map[string]methodMeta),
	}

	elem := ptrType
	if elem.Kind() == reflect.Pointer {
		elem = elem.Elem()
	}
	if elem.Kind() == reflect.Struct {
		for i := 0; i < elem.NumField(); i++ {
			sf := elem.Field(i)
			if !sf.IsExported() {
				continue
			}
			if sf.Type == baseStructType || sf.Type == errorBagPtrType {
				continue
			}
			liveTag := sf.Tag.Get("live")
			jsonTag := sf.Tag.Get("json")
			if liveTag == "-" || jsonTag == "-" {
				continue
			}
			wireName := ""
			if liveTag != "" {
				wireName = strings.Split(liveTag, ",")[0]
			} else if jsonTag != "" {
				wireName = strings.Split(jsonTag, ",")[0]
			}
			if wireName == "" {
				wireName = lowerFirst(sf.Name)
			}
			fm := fieldMeta{
				index:    i,
				goName:   sf.Name,
				wireName: wireName,
				typ:      sf.Type,
			}
			meta.fields = append(meta.fields, fm)
		}
		for i := range meta.fields {
			fp := &meta.fields[i]
			meta.fieldLookup[fp.wireName] = fp
			meta.fieldLookup[fp.goName] = fp
			meta.fieldLookup[strings.ToLower(fp.wireName)] = fp
			meta.fieldLookup[strings.ToLower(fp.goName)] = fp
		}
	}

	for i := 0; i < ptrType.NumMethod(); i++ {
		m := ptrType.Method(i)
		if !m.IsExported() || reservedComponentMethods[m.Name] {
			continue
		}
		mt := m.Type
		// Receiver is arg 0
		numIn := mt.NumIn()
		numOut := mt.NumOut()
		if numOut > 1 {
			continue
		}
		hasErr := false
		if numOut == 1 {
			if !mt.Out(0).Implements(errInterfaceType) {
				continue
			}
			hasErr = true
		}

		var kind methodSigKind
		var argType reflect.Type
		switch numIn {
		case 1:
			kind = sigNone
		case 2:
			if mt.In(1).Implements(ctxInterfaceType) {
				kind = sigCtxOnly
			} else {
				kind = sigArgOnly
				argType = mt.In(1)
			}
		case 3:
			if !mt.In(1).Implements(ctxInterfaceType) {
				continue
			}
			kind = sigCtxAndArg
			argType = mt.In(2)
		default:
			continue
		}

		mm := methodMeta{
			index:   i,
			name:    m.Name,
			sigKind: kind,
			argType: argType,
			hasErr:  hasErr,
		}
		meta.methods[m.Name] = mm
		meta.methods[strings.ToLower(m.Name)] = mm
		meta.methods[toSnakeCase(m.Name)] = mm
		meta.methods[toKebabCase(m.Name)] = mm
	}

	return meta
}

func extractStateMap(c Component) map[string]any {
	meta := getComponentMeta(c)
	if len(meta.fields) == 0 {
		return nil
	}
	rv := reflect.ValueOf(c)
	if rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return nil
		}
		rv = rv.Elem()
	}
	out := make(map[string]any, len(meta.fields))
	for i := range meta.fields {
		fm := &meta.fields[i]
		out[fm.wireName] = rv.Field(fm.index).Interface()
	}
	return extractSchemaVersionedState(c, out)
}

func restoreStateMap(c Component, state map[string]any) error {
	if len(state) == 0 {
		return nil
	}
	var err error
	state, err = maybeMigrateComponentState(c, state)
	if err != nil {
		return err
	}
	meta := getComponentMeta(c)
	rv := reflect.ValueOf(c)
	if rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return nil
		}
		rv = rv.Elem()
	}
	for k, v := range state {
		fm, ok := meta.fieldLookup[k]
		if !ok {
			fm, ok = meta.fieldLookup[strings.ToLower(k)]
		}
		if !ok {
			continue
		}
		fv := rv.Field(fm.index)
		if !fv.CanSet() {
			continue
		}
		if err := assignCoercedValue(fv, v); err != nil {
			return fmt.Errorf("live: restore field %q: %w", fm.wireName, err)
		}
	}
	return nil
}

func setSingleField(ctx context.Context, c Component, fieldPath string, value any) error {
	field := strings.TrimSpace(fieldPath)
	if field == "" {
		return NewPublicError("Field name is required.")
	}
	// Support nested map keys like "Table.Query" or "Filters.status"
	parts := strings.SplitN(field, ".", 2)
	rootField := parts[0]

	meta := getComponentMeta(c)
	fm, ok := meta.fieldLookup[rootField]
	if !ok {
		fm, ok = meta.fieldLookup[strings.ToLower(rootField)]
	}
	if !ok {
		return NewPublicError(fmt.Sprintf("Unknown field %q.", field))
	}

	upd, hasUpdater := c.(Updater)
	if hasUpdater {
		if err := upd.Updating(ctx, field, value); err != nil {
			return err
		}
	}

	rv := reflect.ValueOf(c).Elem()
	fv := rv.Field(fm.index)

	if len(parts) == 2 {
		if err := assignNestedField(fv, parts[1], value); err != nil {
			return err
		}
	} else {
		if err := assignCoercedValue(fv, value); err != nil {
			return NewPublicError(fmt.Sprintf("Invalid value for %s.", fm.wireName))
		}
	}

	if hasUpdater {
		if err := upd.Updated(ctx, field, value); err != nil {
			return err
		}
	}
	return nil
}

func assignNestedField(parent reflect.Value, subKey string, value any) error {
	if parent.Kind() == reflect.Map && parent.Type().Key().Kind() == reflect.String {
		if parent.IsNil() {
			parent.Set(reflect.MakeMap(parent.Type()))
		}
		elemVal := reflect.New(parent.Type().Elem()).Elem()
		if err := assignCoercedValue(elemVal, value); err != nil {
			return err
		}
		parent.SetMapIndex(reflect.ValueOf(subKey), elemVal)
		return nil
	}
	if parent.Kind() == reflect.Struct {
		t := parent.Type()
		for i := 0; i < t.NumField(); i++ {
			sf := t.Field(i)
			if !sf.IsExported() {
				continue
			}
			jTag := strings.Split(sf.Tag.Get("json"), ",")[0]
			if strings.EqualFold(sf.Name, subKey) || (jTag != "" && strings.EqualFold(jTag, subKey)) {
				return assignCoercedValue(parent.Field(i), value)
			}
		}
	}
	return NewPublicError(fmt.Sprintf("Unsupported nested field %q.", subKey))
}

func invokeActionMethod(ctx context.Context, c Component, action string, params map[string]any) error {
	name := strings.TrimSpace(action)
	if name == "" {
		return NewPublicError("Action name is required.")
	}
	if name == "$set" || name == "set" {
		field, _ := params["field"].(string)
		return setSingleField(ctx, c, field, params["value"])
	}
	if name == "$refresh" {
		return nil
	}

	meta := getComponentMeta(c)
	mm, ok := meta.methods[name]
	if !ok {
		mm, ok = meta.methods[strings.ToLower(name)]
	}
	if !ok {
		return NewPublicError(fmt.Sprintf("Unknown component action %q.", name))
	}

	rv := reflect.ValueOf(c)
	fn := rv.Method(mm.index)

	var args []reflect.Value
	switch mm.sigKind {
	case sigNone:
		args = nil
	case sigCtxOnly:
		args = []reflect.Value{reflect.ValueOf(ctx)}
	case sigArgOnly:
		coerced, err := buildMethodArg(mm.argType, params)
		if err != nil {
			return err
		}
		args = []reflect.Value{coerced}
	case sigCtxAndArg:
		coerced, err := buildMethodArg(mm.argType, params)
		if err != nil {
			return err
		}
		args = []reflect.Value{reflect.ValueOf(ctx), coerced}
	}

	outs := fn.Call(args)
	if mm.hasErr && len(outs) == 1 && !outs[0].IsNil() {
		return outs[0].Interface().(error)
	}
	return nil
}

func buildMethodArg(targetType reflect.Type, params map[string]any) (reflect.Value, error) {
	if params == nil {
		params = map[string]any{}
	}
	if targetType == reflect.TypeFor[map[string]any]() {
		return reflect.ValueOf(params), nil
	}
	if targetType == reflect.TypeFor[Params]() {
		return reflect.ValueOf(Params(params)), nil
	}
	dest := reflect.New(targetType).Elem()
	// Scalar parameter methods accept params["value"] or first argument element
	if targetType.Kind() != reflect.Struct && targetType.Kind() != reflect.Map {
		rawVal, exists := params["value"]
		if !exists {
			if argsSlice, ok := params["args"].([]any); ok && len(argsSlice) > 0 {
				rawVal = argsSlice[0]
			}
		}
		if err := assignCoercedValue(dest, rawVal); err != nil {
			return reflect.Value{}, NewPublicError("Invalid action argument.")
		}
		return dest, nil
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return reflect.Value{}, err
	}
	if err := json.Unmarshal(raw, dest.Addr().Interface()); err != nil {
		return reflect.Value{}, NewPublicError("Invalid structured action payload.")
	}
	return dest, nil
}

func assignCoercedValue(fv reflect.Value, val any) error {
	if val == nil {
		fv.Set(reflect.Zero(fv.Type()))
		return nil
	}
	rv := reflect.ValueOf(val)
	if rv.Type().AssignableTo(fv.Type()) {
		fv.Set(rv)
		return nil
	}

	switch fv.Kind() {
	case reflect.String:
		fv.SetString(fmt.Sprint(val))
		return nil
	case reflect.Bool:
		switch x := val.(type) {
		case bool:
			fv.SetBool(x)
			return nil
		case string:
			s := strings.ToLower(strings.TrimSpace(x))
			fv.SetBool(s == "true" || s == "1" || s == "on" || s == "yes")
			return nil
		case float64:
			fv.SetBool(x != 0)
			return nil
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		switch x := val.(type) {
		case float64:
			fv.SetInt(int64(x))
			return nil
		case int:
			fv.SetInt(int64(x))
			return nil
		case int64:
			fv.SetInt(x)
			return nil
		case string:
			s := strings.TrimSpace(x)
			if s == "" {
				fv.SetInt(0)
				return nil
			}
			n, err := strconv.ParseInt(s, 10, 64)
			if err != nil {
				return err
			}
			fv.SetInt(n)
			return nil
		}
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		switch x := val.(type) {
		case float64:
			if x < 0 {
				return errors.New("negative unsigned integer")
			}
			fv.SetUint(uint64(x))
			return nil
		case string:
			s := strings.TrimSpace(x)
			if s == "" {
				fv.SetUint(0)
				return nil
			}
			n, err := strconv.ParseUint(s, 10, 64)
			if err != nil {
				return err
			}
			fv.SetUint(n)
			return nil
		}
	case reflect.Float32, reflect.Float64:
		switch x := val.(type) {
		case float64:
			fv.SetFloat(x)
			return nil
		case string:
			s := strings.TrimSpace(x)
			if s == "" {
				fv.SetFloat(0)
				return nil
			}
			f, err := strconv.ParseFloat(s, 64)
			if err != nil {
				return err
			}
			fv.SetFloat(f)
			return nil
		}
	}

	b, err := json.Marshal(val)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, fv.Addr().Interface())
}

func lowerFirst(s string) string {
	if s == "" {
		return ""
	}
	runes := []rune(s)
	runes[0] = unicode.ToLower(runes[0])
	return string(runes)
}

func toSnakeCase(s string) string {
	var b strings.Builder
	for i, r := range s {
		if unicode.IsUpper(r) {
			if i > 0 {
				b.WriteByte('_')
			}
			b.WriteRune(unicode.ToLower(r))
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func toKebabCase(s string) string {
	return strings.ReplaceAll(toSnakeCase(s), "_", "-")
}
