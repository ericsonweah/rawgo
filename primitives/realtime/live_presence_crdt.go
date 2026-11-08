package realtime

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"reflect"
	"sort"
	"strings"
)

// LivePresenceSpec describes a collaborative presence & CRDT channel binding on a LiveComponent.
type LivePresenceSpec struct {
	Channel  string         `json:"channel"`
	As       string         `json:"as,omitempty"`
	Doc      string         `json:"doc,omitempty"`
	CRDTType string         `json:"crdt_type,omitempty"` // "all", "lww", "counter", "orset", "rga", "text"
	AutoJoin bool           `json:"auto_join,omitempty"`
	ClientID string         `json:"client_id,omitempty"`
	UserID   string         `json:"user_id,omitempty"`
	Name     string         `json:"name,omitempty"`
	Role     string         `json:"role,omitempty"`
	Avatar   string         `json:"avatar,omitempty"`
	Color    string         `json:"color,omitempty"`
	Status   string         `json:"status,omitempty"`
	Meta     map[string]any `json:"meta,omitempty"`
}

// LivePresenceProvider is implemented by any LiveComponent (including DeclarativePresenceComponent
// and DeclarativeCRDTComponent) that binds one or more collaborative PresenceHub channels to its
// server-rendered Blade template.
type LivePresenceProvider interface {
	LivePresenceChannels() []LivePresenceSpec
}

// LivePresenceDeltaObserver is an optional lifecycle hook called on a LiveComponent whenever an
// initial channel snapshot or real-time PresenceChannelDelta arrives for one of its channels.
type LivePresenceDeltaObserver interface {
	OnPresenceDelta(ctx context.Context, channel string, delta PresenceChannelDelta) error
}

// LiveFallbackRenderer is an optional interface allowing a built-in component to render semantic HTML
// even when LiveHub is constructed without an external Blade TemplateRenderer.
type LiveFallbackRenderer interface {
	FallbackRender(viewData map[string]any) string
}

type livePresenceHubKey struct{}

func withPresenceHubContext(ctx context.Context, p *PresenceHub) context.Context {
	if p == nil {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, livePresenceHubKey{}, p)
}

// PresenceHubFromContext returns the active *PresenceHub from a LiveComponent action or mount context.
func PresenceHubFromContext(ctx context.Context) *PresenceHub {
	if ctx != nil {
		if p, ok := ctx.Value(livePresenceHubKey{}).(*PresenceHub); ok && p != nil {
			return p
		}
	}
	sc := currentLiveActionScope(ctx)
	if sc != nil && sc.session != nil && sc.session.hub != nil {
		return sc.session.hub.PresenceHub()
	}
	return nil
}

// PresenceHub returns the *PresenceHub bound to this LiveHub.
func (h *LiveHub) PresenceHub() *PresenceHub {
	if h == nil {
		return nil
	}
	h.mu.RLock()
	p := h.presence
	h.mu.RUnlock()
	return p
}

// SetPresenceHub binds a *PresenceHub (such as app.Presence synchronized across ClusterMesh) to this LiveHub.
func (h *LiveHub) SetPresenceHub(p *PresenceHub) {
	if h == nil || p == nil {
		return
	}
	h.mu.Lock()
	h.presence = p
	h.mu.Unlock()
}

var defaultPresencePalette = []string{
	"#0b57d0",
	"#0d9488",
	"#7c3aed",
	"#db2777",
	"#ea580c",
	"#16a34a",
	"#2563eb",
	"#9333ea",
}

func computePresenceColor(seed, explicit string) string {
	if c := strings.TrimSpace(explicit); c != "" {
		return c
	}
	if seed == "" {
		return defaultPresencePalette[0]
	}
	var sum uint32
	for i := 0; i < len(seed); i++ {
		sum = sum*31 + uint32(seed[i])
	}
	return defaultPresencePalette[int(sum)%len(defaultPresencePalette)]
}

func computeMemberInitials(name, userID, clientID string) string {
	label := strings.TrimSpace(name)
	if label == "" {
		label = strings.TrimSpace(userID)
	}
	if label == "" {
		label = strings.TrimSpace(clientID)
	}
	if label == "" {
		return "?"
	}
	parts := strings.FieldsFunc(label, func(r rune) bool {
		return r == ' ' || r == '-' || r == '_' || r == '.' || r == '(' || r == ')' || r == '[' || r == ']'
	})
	if len(parts) >= 2 {
		r1 := []rune(parts[0])
		r2 := []rune(parts[1])
		if len(r1) > 0 && len(r2) > 0 {
			return strings.ToUpper(string(r1[0]) + string(r2[0]))
		}
	}
	runes := []rune(label)
	if len(runes) >= 2 {
		return strings.ToUpper(string(runes[:2]))
	}
	return strings.ToUpper(string(runes[0]))
}

func resolvePresenceSpecName(spec LivePresenceSpec, idx int) string {
	if as := strings.TrimSpace(spec.As); as != "" {
		return as
	}
	if idx == 0 {
		return "presence"
	}
	return fmt.Sprintf("presence_%d", idx)
}

func buildMemberFromSpec(spec LivePresenceSpec, fallbackClientID string) (PresenceMember, bool) {
	cid := strings.TrimSpace(spec.ClientID)
	uid := strings.TrimSpace(spec.UserID)
	name := strings.TrimSpace(spec.Name)
	if cid == "" {
		if uid != "" {
			cid = "client-" + sanitizeLiveID(uid)
		} else if name != "" {
			cid = "client-" + sanitizeLiveID(strings.ToLower(name))
		} else if spec.AutoJoin && fallbackClientID != "" {
			cid = fallbackClientID
		}
	}
	if cid == "" {
		return PresenceMember{}, false
	}
	if name == "" {
		if uid != "" {
			name = uid
		} else {
			name = cid
		}
	}
	status := strings.TrimSpace(spec.Status)
	if status == "" {
		status = "online"
	}
	color := computePresenceColor(cid, spec.Color)
	meta := make(map[string]any, len(spec.Meta)+1)
	for k, v := range spec.Meta {
		meta[k] = v
	}
	if color != "" {
		meta["color"] = color
	}
	return PresenceMember{
		ClientID:  cid,
		UserID:    uid,
		Name:      name,
		Role:      strings.TrimSpace(spec.Role),
		Avatar:    strings.TrimSpace(spec.Avatar),
		Transport: "ws",
		Status:    status,
		Meta:      meta,
	}, true
}

func (h *LiveHub) evaluateInstancePresenceOnce(ctx context.Context, inst *mountedInstance) {
	pHub := h.PresenceHub()
	if pHub == nil || inst == nil || inst.comp == nil {
		return
	}
	bindHubToDeclarativeComponent(inst.comp, pHub)
	pp, ok := inst.comp.(LivePresenceProvider)
	if !ok {
		return
	}
	specs := pp.LivePresenceChannels()
	if len(specs) == 0 {
		return
	}
	if inst.presenceData == nil {
		inst.presenceData = make(map[string]ChannelStateSnapshot, len(specs))
	}
	if inst.presenceSpecs == nil {
		inst.presenceSpecs = make(map[string]LivePresenceSpec, len(specs))
	}
	for idx, spec := range specs {
		ch := strings.TrimSpace(spec.Channel)
		if ch == "" {
			continue
		}
		pName := resolvePresenceSpecName(spec, idx)
		if spec.AutoJoin {
			if member, ok := buildMemberFromSpec(spec, ""); ok {
				_, _, _ = pHub.Join(ctx, ch, member)
			}
		}
		snap := pHub.ChannelSnapshot(ch)
		inst.presenceData[pName] = snap
		inst.presenceSpecs[pName] = spec
		inst.lastPresenceChan = ch
	}
}

func (s *liveSession) syncInstancePresenceLocked(ctx context.Context, inst *mountedInstance) {
	if s == nil || s.hub == nil || inst == nil || inst.comp == nil || inst.closed {
		return
	}
	pHub := s.hub.PresenceHub()
	if pHub == nil {
		return
	}
	bindHubToDeclarativeComponent(inst.comp, pHub)
	pp, ok := inst.comp.(LivePresenceProvider)
	if !ok {
		return
	}
	specs := pp.LivePresenceChannels()
	if inst.presenceData == nil {
		inst.presenceData = make(map[string]ChannelStateSnapshot)
	}
	if inst.presenceSpecs == nil {
		inst.presenceSpecs = make(map[string]LivePresenceSpec)
	}
	if inst.presenceSpecKeys == nil {
		inst.presenceSpecKeys = make(map[string]string)
	}
	if inst.presenceUnsubs == nil {
		inst.presenceUnsubs = make(map[string]func())
	}
	if inst.presenceJoinedIDs == nil {
		inst.presenceJoinedIDs = make(map[string]string)
	}

	seen := make(map[string]bool, len(specs))
	for idx, spec := range specs {
		ch := strings.TrimSpace(spec.Channel)
		if ch == "" {
			continue
		}
		pName := resolvePresenceSpecName(spec, idx)
		seen[pName] = true
		specBytes, _ := json.Marshal(spec)
		specKey := string(specBytes)
		if inst.presenceSpecKeys[pName] == specKey && inst.presenceUnsubs[pName] != nil {
			inst.presenceData[pName] = pHub.ChannelSnapshot(ch)
			inst.presenceSpecs[pName] = spec
			continue
		}
		if oldUnsub := inst.presenceUnsubs[pName]; oldUnsub != nil {
			oldUnsub()
			delete(inst.presenceUnsubs, pName)
		}

		if spec.AutoJoin {
			fallbackCID := fmt.Sprintf("live-%d-%s", s.id, sanitizeLiveID(inst.id))
			if member, ok := buildMemberFromSpec(spec, fallbackCID); ok {
				alreadyJoined := false
				curSnap := pHub.ChannelSnapshot(ch)
				for _, existing := range curSnap.Members {
					if existing.ClientID == member.ClientID && existing.Status != "offline" {
						alreadyJoined = true
						break
					}
				}
				if !alreadyJoined {
					_, _, _ = pHub.Join(ctx, ch, member)
				}
				inst.presenceJoinedIDs[ch] = member.ClientID
			}
		}

		pNameCopy := pName
		snap, unsub, err := pHub.Subscribe(s.sessionContext(), ch, nil, func(evCtx context.Context, delta PresenceChannelDelta) {
			s.handleInstancePresenceDelta(evCtx, inst, pNameCopy, delta)
		})
		if err != nil {
			continue
		}
		inst.presenceData[pName] = snap
		inst.presenceSpecs[pName] = spec
		inst.presenceSpecKeys[pName] = specKey
		inst.presenceUnsubs[pName] = unsub
		inst.lastPresenceChan = ch
	}

	for oldName, oldUnsub := range inst.presenceUnsubs {
		if !seen[oldName] {
			if oldSpec, ok := inst.presenceSpecs[oldName]; ok {
				if cid := inst.presenceJoinedIDs[oldSpec.Channel]; cid != "" {
					pHub.Leave(ctx, oldSpec.Channel, cid)
					delete(inst.presenceJoinedIDs, oldSpec.Channel)
				}
			}
			if oldUnsub != nil {
				oldUnsub()
			}
			delete(inst.presenceUnsubs, oldName)
			delete(inst.presenceSpecKeys, oldName)
			delete(inst.presenceData, oldName)
			delete(inst.presenceSpecs, oldName)
		}
	}
}

func (s *liveSession) handleInstancePresenceDelta(ctx context.Context, inst *mountedInstance, pName string, delta PresenceChannelDelta) {
	if s == nil || s.hub == nil || inst == nil {
		return
	}
	if inst.inAction.Load() {
		inst.recordPendingPresenceDelta(pName, delta)
		return
	}

	pHub := s.hub.PresenceHub()
	inst.mu.Lock()
	if inst.closed {
		inst.mu.Unlock()
		return
	}
	if inst.presenceData == nil {
		inst.presenceData = make(map[string]ChannelStateSnapshot)
	}
	if delta.Snapshot != nil {
		inst.presenceData[pName] = *delta.Snapshot
	} else if pHub != nil {
		inst.presenceData[pName] = pHub.ChannelSnapshot(delta.Channel)
	}
	dCopy := delta
	inst.lastPresenceDelta = &dCopy
	inst.lastPresenceChan = delta.Channel
	if obs, ok := inst.comp.(LivePresenceDeltaObserver); ok {
		_ = obs.OnPresenceDelta(ctx, delta.Channel, delta)
	}
	inst.sequence++
	seq := inst.sequence
	gen := inst.generation
	fullHTML, newState, newSnap, newSig, err := s.hub.renderInstance(ctx, inst)
	inst.mu.Unlock()
	if err != nil {
		return
	}

	s.hub.patchesTotal.Add(1)
	_ = s.sendEnvelope(LiveEnvelope{
		Type:        "patch",
		ComponentID: inst.id,
		Generation:  &gen,
		Sequence:    &seq,
		Payload: map[string]any{
			"componentId":     inst.id,
			"name":            inst.name,
			"html":            fullHTML,
			"state":           newState,
			"snapshot":        newSnap,
			"signature":       newSig,
			"generation":      gen,
			"sequence":        seq,
			"presenceChannel": delta.Channel,
			"presenceDelta":   delta,
		},
	})
	s.hub.emitEvent(ctx, "live.presence_patch", map[string]any{
		"component_id":   inst.id,
		"component_name": inst.name,
		"channel":        delta.Channel,
		"kind":           delta.Kind,
		"clock":          delta.Clock,
		"sequence":       seq,
	})
}

func formatTypingSummary(typingNames []string) string {
	switch len(typingNames) {
	case 0:
		return ""
	case 1:
		return typingNames[0] + " is typing..."
	case 2:
		return typingNames[0] + " and " + typingNames[1] + " are typing..."
	default:
		return fmt.Sprintf("%s, %s, and %d others are typing...", typingNames[0], typingNames[1], len(typingNames)-2)
	}
}

func rgaValuesToText(vals []any) string {
	if len(vals) == 0 {
		return ""
	}
	var sb strings.Builder
	for _, v := range vals {
		if v == nil {
			continue
		}
		sb.WriteString(fmt.Sprint(v))
	}
	return sb.String()
}

func populatePresenceViewData(viewData map[string]any, inst *mountedInstance) string {
	if len(inst.presenceData) == 0 {
		return ""
	}
	var channels []string
	var primarySnap *ChannelStateSnapshot
	var primarySpec LivePresenceSpec

	for pName, snap := range inst.presenceData {
		spec := inst.presenceSpecs[pName]
		viewData[pName] = snap
		if snap.Channel != "" {
			channels = append(channels, snap.Channel)
		}
		if primarySnap == nil || pName == "presence" || snap.Channel == inst.lastPresenceChan {
			sCopy := snap
			primarySnap = &sCopy
			primarySpec = spec
		}
	}
	sort.Strings(channels)
	if primarySnap == nil {
		return ""
	}

	membersMaps := make([]map[string]any, 0, len(primarySnap.Members))
	typingMembers := make([]map[string]any, 0)
	var typingNames []string
	cursors := make([]map[string]any, 0)

	for _, m := range primarySnap.Members {
		metaColor := ""
		if m.Meta != nil {
			if c, ok := m.Meta["color"].(string); ok {
				metaColor = c
			}
		}
		if m.Cursor != nil && m.Cursor.Color != "" {
			metaColor = m.Cursor.Color
		}
		color := computePresenceColor(m.ClientID, metaColor)
		initials := computeMemberInitials(m.Name, m.UserID, m.ClientID)
		displayName := m.Name
		if strings.TrimSpace(displayName) == "" {
			displayName = firstNonEmptyStr(m.UserID, m.ClientID)
		}
		status := m.Status
		if status == "" {
			status = "online"
		}

		hasCursor := m.Cursor != nil
		var curX, curY float64
		var curLine, curCol, selStart, selEnd int
		var curElem string
		if m.Cursor != nil {
			curX = m.Cursor.X
			curY = m.Cursor.Y
			curLine = m.Cursor.Line
			curCol = m.Cursor.Column
			selStart = m.Cursor.SelectionStart
			selEnd = m.Cursor.SelectionEnd
			curElem = m.Cursor.ElementID
		}

		mm := map[string]any{
			"client_id":       m.ClientID,
			"ClientID":        m.ClientID,
			"user_id":         m.UserID,
			"UserID":          m.UserID,
			"name":            displayName,
			"Name":            displayName,
			"initials":        initials,
			"Initials":        initials,
			"role":            m.Role,
			"Role":            m.Role,
			"avatar":          m.Avatar,
			"Avatar":          m.Avatar,
			"color":           color,
			"Color":           color,
			"status":          status,
			"Status":          status,
			"node_id":         m.NodeID,
			"NodeID":          m.NodeID,
			"transport":       m.Transport,
			"Transport":       m.Transport,
			"clock":           m.Clock,
			"Clock":           m.Clock,
			"is_typing":       m.Typing.IsTyping,
			"IsTyping":        m.Typing.IsTyping,
			"typing_field":    m.Typing.Field,
			"TypingField":     m.Typing.Field,
			"draft_preview":   m.Typing.DraftPreview,
			"DraftPreview":    m.Typing.DraftPreview,
			"typing":          m.Typing,
			"Typing":          m.Typing,
			"has_cursor":      hasCursor,
			"HasCursor":       hasCursor,
			"cursor":          m.Cursor,
			"Cursor":          m.Cursor,
			"cursor_x":        curX,
			"CursorX":         curX,
			"cursor_y":        curY,
			"CursorY":         curY,
			"cursor_line":     curLine,
			"CursorLine":      curLine,
			"cursor_column":   curCol,
			"CursorColumn":    curCol,
			"selection_start": selStart,
			"SelectionStart":  selStart,
			"selection_end":   selEnd,
			"SelectionEnd":    selEnd,
			"cursor_element":  curElem,
			"CursorElement":   curElem,
			"meta":            m.Meta,
			"Meta":            m.Meta,
		}
		membersMaps = append(membersMaps, mm)
		if m.Typing.IsTyping {
			typingMembers = append(typingMembers, mm)
			typingNames = append(typingNames, displayName)
		}
		if hasCursor {
			cursors = append(cursors, mm)
		}
	}

	typingSummary := formatTypingSummary(typingNames)

	crdtMap := primarySnap.CRDT.Map
	if crdtMap == nil {
		crdtMap = make(map[string]any)
	}
	crdtCounters := primarySnap.CRDT.Counters
	if crdtCounters == nil {
		crdtCounters = make(map[string]int64)
	}
	crdtSets := primarySnap.CRDT.Sets
	if crdtSets == nil {
		crdtSets = make(map[string][]string)
	}
	crdtLists := primarySnap.CRDT.Lists
	if crdtLists == nil {
		crdtLists = make(map[string][]any)
	}
	crdtTexts := make(map[string]string, len(crdtLists))
	crdtElements := make(map[string][]map[string]any, len(primarySnap.CRDT.RGALists))

	for k, vals := range crdtLists {
		crdtTexts[k] = rgaValuesToText(vals)
	}
	for k, rgaState := range primarySnap.CRDT.RGALists {
		ordered := rgaState.OrderedElements(false)
		elemMaps := make([]map[string]any, 0, len(ordered))
		for _, el := range ordered {
			elemMaps = append(elemMaps, map[string]any{
				"id":        el.ID,
				"ID":        el.ID,
				"after_id":  el.AfterID,
				"AfterID":   el.AfterID,
				"value":     el.Value,
				"Value":     el.Value,
				"clock":     el.Clock,
				"Clock":     el.Clock,
				"node_id":   el.NodeID,
				"NodeID":    el.NodeID,
				"client_id": el.ClientID,
				"ClientID":  el.ClientID,
			})
		}
		crdtElements[k] = elemMaps
	}

	viewData["presence"] = *primarySnap
	viewData["Presence"] = *primarySnap
	viewData["channel"] = primarySnap.Channel
	viewData["Channel"] = primarySnap.Channel
	viewData["clock"] = primarySnap.Clock
	viewData["Clock"] = primarySnap.Clock
	if _, hasRev := viewData["revision"]; !hasRev {
		viewData["revision"] = primarySnap.Revision
		viewData["Revision"] = primarySnap.Revision
	}
	viewData["members"] = membersMaps
	viewData["Members"] = membersMaps
	viewData["members_typed"] = primarySnap.Members
	viewData["online_count"] = len(membersMaps)
	viewData["OnlineCount"] = len(membersMaps)
	viewData["member_count"] = len(membersMaps)
	viewData["MemberCount"] = len(membersMaps)
	viewData["typing_members"] = typingMembers
	viewData["TypingMembers"] = typingMembers
	viewData["typing_summary"] = typingSummary
	viewData["TypingSummary"] = typingSummary
	viewData["cursors"] = cursors
	viewData["Cursors"] = cursors
	viewData["crdt"] = primarySnap.CRDT
	viewData["CRDT"] = primarySnap.CRDT
	viewData["crdt_map"] = crdtMap
	viewData["CRDTMap"] = crdtMap
	viewData["crdt_counters"] = crdtCounters
	viewData["CRDTCounters"] = crdtCounters
	viewData["crdt_sets"] = crdtSets
	viewData["CRDTSets"] = crdtSets
	viewData["crdt_lists"] = crdtLists
	viewData["CRDTLists"] = crdtLists
	viewData["crdt_texts"] = crdtTexts
	viewData["CRDTTexts"] = crdtTexts
	viewData["crdt_elements"] = crdtElements
	viewData["CRDTElements"] = crdtElements

	docKey := strings.TrimSpace(primarySpec.Doc)
	if docKey != "" {
		docVal := crdtMap[docKey]
		docCnt := crdtCounters[docKey]
		docSet := crdtSets[docKey]
		if docSet == nil {
			docSet = []string{}
		}
		docList := crdtLists[docKey]
		if docList == nil {
			docList = []any{}
		}
		docElems := crdtElements[docKey]
		if docElems == nil {
			docElems = []map[string]any{}
		}
		docText := crdtTexts[docKey]
		if docText == "" && docVal != nil {
			docText = fmt.Sprint(docVal)
		}

		viewData["doc_key"] = docKey
		viewData["DocKey"] = docKey
		viewData["doc_value"] = docVal
		viewData["DocValue"] = docVal
		viewData["doc_counter"] = docCnt
		viewData["DocCounter"] = docCnt
		viewData["doc_set"] = docSet
		viewData["DocSet"] = docSet
		viewData["doc_list"] = docList
		viewData["DocList"] = docList
		viewData["doc_elements"] = docElems
		viewData["DocElements"] = docElems
		viewData["doc_text"] = docText
		viewData["DocText"] = docText

		var resolvedDoc any
		switch strings.ToLower(strings.TrimSpace(primarySpec.CRDTType)) {
		case "counter", "pn_counter":
			resolvedDoc = docCnt
		case "orset", "set":
			resolvedDoc = docSet
		case "rga", "list":
			resolvedDoc = docList
		case "text":
			resolvedDoc = docText
		case "lww", "map":
			if docVal != nil {
				resolvedDoc = docVal
			} else {
				resolvedDoc = crdtMap
			}
		default:
			resolvedDoc = map[string]any{
				"key":      docKey,
				"value":    docVal,
				"counter":  docCnt,
				"set":      docSet,
				"list":     docList,
				"text":     docText,
				"elements": docElems,
				"map":      crdtMap,
			}
		}
		viewData["doc"] = resolvedDoc
		viewData["Doc"] = resolvedDoc
		if as := strings.TrimSpace(primarySpec.As); as != "" && as != "presence" {
			viewData[as] = resolvedDoc
		}
	}

	var attrBuilder strings.Builder
	attrBuilder.WriteString(fmt.Sprintf(
		` data-rn-presence-channel="%s" data-rn-presence-clock="%d" data-rn-presence-members="%d"`,
		html.EscapeString(strings.Join(channels, ",")),
		primarySnap.Clock,
		len(membersMaps),
	))
	if docKey != "" {
		attrBuilder.WriteString(fmt.Sprintf(` data-rn-crdt-doc="%s"`, html.EscapeString(docKey)))
	}
	return attrBuilder.String()
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

// ─────────────────────────────────────────────────────────────────────────────
// Built-In Declarative @presence('room') and @crdt('room', 'doc') Components
// ─────────────────────────────────────────────────────────────────────────────

// DefaultPresenceBladeTemplate is the built-in zero-boilerplate Blade template rendered by
// @presence('room') and <x-presence channel="room" /> when no custom view/slot is supplied.
const DefaultPresenceBladeTemplate = `<section class="raw-presence-widget" data-raw-presence-room="{{ $channel }}" aria-label="Collaborators in {{ $channel }}">
  <div class="raw-presence-header">
    <span class="raw-presence-channel-badge">{{ $channel }}</span>
    <span class="raw-presence-count" data-raw-presence-count="{{ $online_count }}">{{ $online_count }} online</span>
  </div>
  <div class="raw-presence-avatars" role="list" aria-label="Online participants">
    @foreach($members as $m)
      <div class="raw-presence-avatar" role="listitem" data-client-id="{{ $m.client_id }}" data-user-id="{{ $m.user_id }}" data-status="{{ $m.status }}" style="--presence-color: {{ $m.color }}" title="{{ $m.name }}">
        @if($m.avatar)
          <img class="raw-presence-avatar-img" src="{{ $m.avatar }}" alt="{{ $m.name }}">
        @else
          <span class="raw-presence-initials" aria-hidden="true">{{ $m.initials }}</span>
        @endif
        <span class="raw-presence-name">{{ $m.name }}</span>
        @if($m.role)
          <span class="raw-presence-role">{{ $m.role }}</span>
        @endif
        @if($m.is_typing)
          <span class="raw-presence-member-typing-badge" data-typing-field="{{ $m.typing_field }}">typing...</span>
        @endif
      </div>
    @endforeach
  </div>
  @if($typing_summary)
    <div class="raw-presence-typing" aria-live="polite" data-raw-typing-summary="{{ $typing_summary }}">
      <span class="raw-typing-text">{{ $typing_summary }}</span>
      @foreach($typing_members as $tm)
        @if($tm.draft_preview)
          <em class="raw-typing-preview" data-typing-client="{{ $tm.client_id }}">{{ $tm.draft_preview }}</em>
        @endif
      @endforeach
    </div>
  @endif
  <div class="raw-presence-cursors" aria-hidden="true">
    @foreach($cursors as $cm)
      <div class="raw-remote-cursor" data-cursor-client="{{ $cm.client_id }}" data-cursor-x="{{ $cm.cursor_x }}" data-cursor-y="{{ $cm.cursor_y }}" data-cursor-element="{{ $cm.cursor_element }}" data-cursor-line="{{ $cm.cursor_line }}" data-cursor-col="{{ $cm.cursor_column }}" style="left: {{ $cm.cursor_x }}px; top: {{ $cm.cursor_y }}px; --cursor-color: {{ $cm.color }}">
        <span class="raw-remote-cursor-caret"></span>
        <span class="raw-remote-cursor-label">{{ $cm.name }}@if($cm.cursor_line > 0) ({{ $cm.cursor_line }}:{{ $cm.cursor_column }})@endif</span>
      </div>
    @endforeach
  </div>
</section>`

// DefaultCRDTBladeTemplate is the built-in zero-boilerplate Blade template rendered by
// @crdt('room', 'doc') and <x-crdt channel="room" doc="doc" /> when no custom view/slot is supplied.
const DefaultCRDTBladeTemplate = `<section class="raw-crdt-widget" data-raw-crdt-room="{{ $channel }}" data-raw-crdt-doc="{{ $doc_key }}" data-raw-crdt-clock="{{ $clock }}">
  <header class="raw-crdt-header">
    <div class="raw-crdt-meta">
      <strong class="raw-crdt-title">{{ $doc_key }}</strong>
      <span class="raw-crdt-channel">{{ $channel }}</span>
      <span class="raw-presence-count" data-raw-presence-count="{{ $online_count }}">{{ $online_count }} online</span>
    </div>
    <div class="raw-presence-avatars" role="list">
      @foreach($members as $m)
        <span class="raw-presence-avatar" role="listitem" data-client-id="{{ $m.client_id }}" style="--presence-color: {{ $m.color }}" title="{{ $m.name }}">
          <span class="raw-presence-initials">{{ $m.initials }}</span>
          <span class="raw-presence-name">{{ $m.name }}</span>
        </span>
      @endforeach
    </div>
  </header>
  @if($typing_summary)
    <div class="raw-presence-typing" aria-live="polite" data-raw-typing-summary="{{ $typing_summary }}">
      <span class="raw-typing-text">{{ $typing_summary }}</span>
      @foreach($typing_members as $tm)
        @if($tm.draft_preview)
          <em class="raw-typing-preview" data-typing-client="{{ $tm.client_id }}">{{ $tm.draft_preview }}</em>
        @endif
      @endforeach
    </div>
  @endif
  <div class="raw-crdt-body" data-raw-presence-cursor-surface="{{ $doc_key }}">
    <div class="raw-crdt-lww" data-crdt-lww-value="{{ $doc_value }}">
      @if($doc_value)
        <div class="raw-crdt-doc-value" data-crdt-doc-value>{{ $doc_value }}</div>
      @endif
      @foreach($crdt_map as $k => $v)
        <div class="raw-crdt-map-entry" data-crdt-map-key="{{ $k }}"><span class="raw-crdt-key">{{ $k }}</span>: <span class="raw-crdt-val">{{ $v }}</span></div>
      @endforeach
    </div>
    <div class="raw-crdt-counter-bar" data-crdt-counter="{{ $doc_key }}" data-crdt-counter-value="{{ $doc_counter }}">
      <button type="button" class="raw-btn secondary" raw:click="Decrement(1)">-1</button>
      <span class="raw-crdt-counter-value">{{ $doc_counter }}</span>
      <button type="button" class="raw-btn secondary" raw:click="Increment(1)">+1</button>
    </div>
    <div class="raw-crdt-orset" data-crdt-orset="{{ $doc_key }}">
      @foreach($doc_set as $item)
        <span class="raw-crdt-set-item" data-crdt-set-item="{{ $item }}">{{ $item }} <button type="button" class="raw-crdt-remove-btn" raw:click="RemoveItem('{{ $item }}')">&times;</button></span>
      @endforeach
    </div>
    <div class="raw-crdt-rga" data-crdt-rga="{{ $doc_key }}">
      @if($doc_text)
        <div class="raw-crdt-rga-text" data-crdt-rga-text="{{ $doc_key }}">{{ $doc_text }}</div>
      @endif
      <ol class="raw-crdt-rga-list">
        @foreach($doc_elements as $el)
          <li class="raw-crdt-rga-item" data-rga-id="{{ $el.id }}">{{ $el.value }}</li>
        @endforeach
      </ol>
    </div>
  </div>
  <div class="raw-presence-cursors" aria-hidden="true">
    @foreach($cursors as $cm)
      <div class="raw-remote-cursor" data-cursor-client="{{ $cm.client_id }}" data-cursor-x="{{ $cm.cursor_x }}" data-cursor-y="{{ $cm.cursor_y }}" data-cursor-element="{{ $cm.cursor_element }}" data-cursor-line="{{ $cm.cursor_line }}" data-cursor-col="{{ $cm.cursor_column }}" style="left: {{ $cm.cursor_x }}px; top: {{ $cm.cursor_y }}px; --cursor-color: {{ $cm.color }}">
        <span class="raw-remote-cursor-caret"></span>
        <span class="raw-remote-cursor-label">{{ $cm.name }}@if($cm.cursor_line > 0) ({{ $cm.cursor_line }}:{{ $cm.cursor_column }})@endif</span>
      </div>
    @endforeach
  </div>
</section>`

// DeclarativePresenceComponent is the built-in LiveComponent backing @presence('room')
// and <x-presence channel="room" /> in Blade templates.
type DeclarativePresenceComponent struct {
	LiveComponentBase `json:"-" live:"-"`
	hub               *PresenceHub   `json:"-" live:"-"`
	Template          string         `json:"template,omitempty" live:"readonly"`
	Channel           string         `json:"channel" live:"readonly"`
	As                string         `json:"as,omitempty" live:"readonly"`
	ClientID          string         `json:"client_id,omitempty"`
	UserID            string         `json:"user_id,omitempty"`
	UserName          string         `json:"user_name,omitempty"`
	Role              string         `json:"role,omitempty"`
	Avatar            string         `json:"avatar,omitempty"`
	Color             string         `json:"color,omitempty"`
	Status            string         `json:"status,omitempty"`
	AutoJoin          bool           `json:"auto_join,omitempty"`
	Meta              map[string]any `json:"meta,omitempty"`
}

func bindHubToDeclarativeComponent(comp LiveComponent, pHub *PresenceHub) {
	switch c := comp.(type) {
	case *DeclarativePresenceComponent:
		c.hub = pHub
	case *DeclarativeCRDTComponent:
		c.hub = pHub
	}
}

func (c *DeclarativePresenceComponent) View() string {
	if strings.TrimSpace(c.Template) != "" {
		return c.Template
	}
	return DefaultPresenceBladeTemplate
}

func (c *DeclarativePresenceComponent) Mount(_ context.Context, props map[string]any) error {
	if len(props) == 0 {
		if c.As == "" {
			c.As = "presence"
		}
		return nil
	}
	if v := firstNonEmptyString(props, "view", "template"); v != "" {
		c.Template = v
	}
	if ch := firstNonEmptyString(props, "channel", "room"); ch != "" {
		c.Channel = ch
	}
	if a := firstNonEmptyString(props, "as"); a != "" {
		c.As = a
	}
	if c.As == "" {
		c.As = "presence"
	}
	if cid := firstNonEmptyString(props, "client_id", "client-id", "clientId"); cid != "" {
		c.ClientID = cid
	}
	if uid := firstNonEmptyString(props, "user_id", "user-id", "userId"); uid != "" {
		c.UserID = uid
	}
	if name := firstNonEmptyString(props, "name", "user_name", "user-name", "userName"); name != "" {
		c.UserName = name
	}
	if role := firstNonEmptyString(props, "role"); role != "" {
		c.Role = role
	}
	if av := firstNonEmptyString(props, "avatar"); av != "" {
		c.Avatar = av
	}
	if col := firstNonEmptyString(props, "color"); col != "" {
		c.Color = col
	}
	if st := firstNonEmptyString(props, "status"); st != "" {
		c.Status = st
	}
	if m, ok := props["meta"].(map[string]any); ok {
		c.Meta = cloneAnyMap(m)
	}
	if aj, ok := props["auto_join"]; ok {
		if rv, err := coerceValue(aj, reflect.TypeOf(false)); err == nil {
			c.AutoJoin = rv.Bool()
		}
	} else if aj, ok := props["auto-join"]; ok {
		if rv, err := coerceValue(aj, reflect.TypeOf(false)); err == nil {
			c.AutoJoin = rv.Bool()
		}
	} else if c.ClientID != "" || c.UserID != "" || c.UserName != "" {
		c.AutoJoin = true
	}
	return nil
}

func (c *DeclarativePresenceComponent) resolvedClientID() string {
	if cid := strings.TrimSpace(c.ClientID); cid != "" {
		return cid
	}
	if uid := strings.TrimSpace(c.UserID); uid != "" {
		return "client-" + sanitizeLiveID(uid)
	}
	if name := strings.TrimSpace(c.UserName); name != "" {
		return "client-" + sanitizeLiveID(strings.ToLower(name))
	}
	return "client-live"
}

func (c *DeclarativePresenceComponent) resolveHub(ctx context.Context) *PresenceHub {
	if h := PresenceHubFromContext(ctx); h != nil {
		return h
	}
	return c.hub
}

func (c *DeclarativePresenceComponent) LivePresenceChannels() []LivePresenceSpec {
	if strings.TrimSpace(c.Channel) == "" {
		return nil
	}
	return []LivePresenceSpec{{
		Channel:  c.Channel,
		As:       c.As,
		AutoJoin: c.AutoJoin,
		ClientID: c.ClientID,
		UserID:   c.UserID,
		Name:     c.UserName,
		Role:     c.Role,
		Avatar:   c.Avatar,
		Color:    c.Color,
		Status:   c.Status,
		Meta:     c.Meta,
	}}
}

// JoinPresence joins or updates a participant in the bound presence channel.
func (c *DeclarativePresenceComponent) JoinPresence(ctx context.Context, clientID, userID, name, role, color string) (map[string]any, error) {
	pHub := c.resolveHub(ctx)
	if pHub == nil {
		return nil, ErrInvalidChannel
	}
	if strings.TrimSpace(clientID) != "" {
		c.ClientID = strings.TrimSpace(clientID)
	}
	if strings.TrimSpace(userID) != "" {
		c.UserID = strings.TrimSpace(userID)
	}
	if strings.TrimSpace(name) != "" {
		c.UserName = strings.TrimSpace(name)
	}
	if strings.TrimSpace(role) != "" {
		c.Role = strings.TrimSpace(role)
	}
	if strings.TrimSpace(color) != "" {
		c.Color = strings.TrimSpace(color)
	}
	c.AutoJoin = true
	cid := c.resolvedClientID()
	c.ClientID = cid
	meta := cloneAnyMap(c.Meta)
	if meta == nil {
		meta = make(map[string]any)
	}
	resolvedColor := computePresenceColor(cid, c.Color)
	meta["color"] = resolvedColor
	member, delta, err := pHub.Join(ctx, c.Channel, PresenceMember{
		ClientID:  cid,
		UserID:    c.UserID,
		Name:      firstNonEmptyStr(c.UserName, c.UserID, cid),
		Role:      c.Role,
		Avatar:    c.Avatar,
		Transport: "ws",
		Status:    firstNonEmptyStr(c.Status, "online"),
		Meta:      meta,
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"member": member, "clock": delta.Clock}, nil
}

// LeavePresence removes a participant from the bound presence channel.
func (c *DeclarativePresenceComponent) LeavePresence(ctx context.Context, clientID string) (map[string]any, error) {
	pHub := c.resolveHub(ctx)
	if pHub == nil {
		return nil, ErrInvalidChannel
	}
	cid := strings.TrimSpace(clientID)
	if cid == "" {
		cid = c.resolvedClientID()
	}
	c.AutoJoin = false
	delta, ok := pHub.Leave(ctx, c.Channel, cid)
	return map[string]any{"left": ok, "client_id": cid, "clock": delta.Clock}, nil
}

// SetTyping updates the typing indicator state for the current participant in the channel.
func (c *DeclarativePresenceComponent) SetTyping(ctx context.Context, isTyping bool, field, draftPreview string) (map[string]any, error) {
	pHub := c.resolveHub(ctx)
	if pHub == nil {
		return nil, ErrInvalidChannel
	}
	cid := c.resolvedClientID()
	delta, err := pHub.UpdateTyping(ctx, c.Channel, cid, field, isTyping, draftPreview)
	if err != nil {
		// Auto-join if not yet a member, then retry UpdateTyping
		if _, _, jErr := pHub.Join(ctx, c.Channel, PresenceMember{
			ClientID:  cid,
			UserID:    c.UserID,
			Name:      firstNonEmptyStr(c.UserName, c.UserID, cid),
			Role:      c.Role,
			Avatar:    c.Avatar,
			Transport: "ws",
			Status:    "online",
			Meta:      map[string]any{"color": computePresenceColor(cid, c.Color)},
		}); jErr == nil {
			delta, err = pHub.UpdateTyping(ctx, c.Channel, cid, field, isTyping, draftPreview)
		}
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"client_id": cid, "is_typing": isTyping, "field": field, "clock": delta.Clock}, nil
}

// HandleAction dispatches variable-arity presence/cursor actions cleanly before reflection lookup.
func (c *DeclarativePresenceComponent) HandleAction(ctx context.Context, action string, params []any) (bool, any, error) {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "movecursor", "move_cursor":
		x, y, line, column, selStart, selEnd, elementID := parseMoveCursorParams(params)
		res, err := c.MoveCursor(ctx, x, y, line, column, selStart, selEnd, elementID)
		return true, res, err
	}
	return false, nil, nil
}

func parseMoveCursorParams(params []any) (x, y float64, line, column, selStart, selEnd int, elementID string) {
	toFloat := func(v any) float64 {
		if rv, err := coerceValue(v, reflect.TypeOf(float64(0))); err == nil {
			return rv.Float()
		}
		return 0
	}
	toInt := func(v any) int {
		if rv, err := coerceValue(v, reflect.TypeOf(int(0))); err == nil {
			return int(rv.Int())
		}
		return 0
	}
	toStr := func(v any) string {
		if v == nil {
			return ""
		}
		return strings.TrimSpace(fmt.Sprint(v))
	}
	switch len(params) {
	case 0:
		return 0, 0, 0, 0, 0, 0, ""
	case 1:
		if m, ok := params[0].(map[string]any); ok {
			return toFloat(m["x"]), toFloat(m["y"]), toInt(m["line"]), toInt(m["column"]), toInt(m["selection_start"]), toInt(m["selection_end"]), firstNonEmptyString(m, "element_id", "elementId", "field")
		}
		return toFloat(params[0]), 0, 0, 0, 0, 0, ""
	case 2:
		return toFloat(params[0]), toFloat(params[1]), 0, 0, 0, 0, ""
	case 3:
		return toFloat(params[0]), toFloat(params[1]), 0, 0, 0, 0, toStr(params[2])
	case 4:
		return toFloat(params[0]), toFloat(params[1]), toInt(params[2]), toInt(params[3]), 0, 0, ""
	case 5:
		return toFloat(params[0]), toFloat(params[1]), 0, 0, toInt(params[2]), toInt(params[3]), toStr(params[4])
	case 6:
		return toFloat(params[0]), toFloat(params[1]), toInt(params[2]), toInt(params[3]), toInt(params[4]), toInt(params[5]), ""
	default:
		return toFloat(params[0]), toFloat(params[1]), toInt(params[2]), toInt(params[3]), toInt(params[4]), toInt(params[5]), toStr(params[6])
	}
}

// MoveCursor updates the remote cursor/selection coordinates for the current participant in the channel.
func (c *DeclarativePresenceComponent) MoveCursor(ctx context.Context, x, y float64, line, column, selStart, selEnd int, elementID string) (map[string]any, error) {
	pHub := c.resolveHub(ctx)
	if pHub == nil {
		return nil, ErrInvalidChannel
	}
	cid := c.resolvedClientID()
	pos := CursorPosition{
		X:              x,
		Y:              y,
		Line:           line,
		Column:         column,
		SelectionStart: selStart,
		SelectionEnd:   selEnd,
		ElementID:      elementID,
		Color:          computePresenceColor(cid, c.Color),
	}
	delta, err := pHub.UpdateCursor(ctx, c.Channel, cid, pos)
	if err != nil {
		if _, _, jErr := pHub.Join(ctx, c.Channel, PresenceMember{
			ClientID:  cid,
			UserID:    c.UserID,
			Name:      firstNonEmptyStr(c.UserName, c.UserID, cid),
			Role:      c.Role,
			Avatar:    c.Avatar,
			Transport: "ws",
			Status:    "online",
			Meta:      map[string]any{"color": pos.Color},
		}); jErr == nil {
			delta, err = pHub.UpdateCursor(ctx, c.Channel, cid, pos)
		}
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"client_id": cid, "cursor": pos, "clock": delta.Clock}, nil
}

// SetStatus updates the participant's online/away/busy status in the channel.
func (c *DeclarativePresenceComponent) SetStatus(ctx context.Context, status string) (map[string]any, error) {
	c.Status = strings.TrimSpace(status)
	return c.JoinPresence(ctx, c.ClientID, c.UserID, c.UserName, c.Role, c.Color)
}

// UpdateMeta updates a metadata key-value pair on the participant in the channel.
func (c *DeclarativePresenceComponent) UpdateMeta(ctx context.Context, key, value string) (map[string]any, error) {
	pHub := c.resolveHub(ctx)
	if pHub == nil {
		return nil, ErrInvalidChannel
	}
	if c.Meta == nil {
		c.Meta = make(map[string]any)
	}
	c.Meta[strings.TrimSpace(key)] = value
	cid := c.resolvedClientID()
	delta, err := pHub.UpdateMemberMeta(ctx, c.Channel, cid, c.Status, c.Meta)
	if err != nil {
		return nil, err
	}
	return map[string]any{"client_id": cid, "meta": c.Meta, "clock": delta.Clock}, nil
}

// FallbackRender renders semantic HTML for DeclarativePresenceComponent when LiveHub has no external Blade renderer.
func (c *DeclarativePresenceComponent) FallbackRender(viewData map[string]any) string {
	ch, _ := viewData["channel"].(string)
	count, _ := viewData["online_count"].(int)
	typingSummary, _ := viewData["typing_summary"].(string)
	members, _ := viewData["members"].([]map[string]any)
	cursors, _ := viewData["cursors"].([]map[string]any)

	var b strings.Builder
	b.WriteString(fmt.Sprintf(`<section class="raw-presence-widget" data-raw-presence-room="%s"><span class="raw-presence-count" data-raw-presence-count="%d">%d online</span><div class="raw-presence-avatars">`,
		html.EscapeString(ch), count, count))
	for _, m := range members {
		b.WriteString(fmt.Sprintf(`<div class="raw-presence-avatar" data-client-id="%s" style="--presence-color: %s"><span class="raw-presence-initials">%s</span><span class="raw-presence-name">%s</span></div>`,
			html.EscapeString(fmt.Sprint(m["client_id"])),
			html.EscapeString(fmt.Sprint(m["color"])),
			html.EscapeString(fmt.Sprint(m["initials"])),
			html.EscapeString(fmt.Sprint(m["name"])),
		))
	}
	b.WriteString(`</div>`)
	if typingSummary != "" {
		b.WriteString(fmt.Sprintf(`<div class="raw-presence-typing" data-raw-typing-summary="%s">%s</div>`,
			html.EscapeString(typingSummary), html.EscapeString(typingSummary)))
	}
	b.WriteString(`<div class="raw-presence-cursors">`)
	for _, cm := range cursors {
		b.WriteString(fmt.Sprintf(`<div class="raw-remote-cursor" data-cursor-client="%s" data-cursor-x="%v" data-cursor-y="%v" style="left: %vpx; top: %vpx"><span class="raw-remote-cursor-label">%s</span></div>`,
			html.EscapeString(fmt.Sprint(cm["client_id"])),
			cm["cursor_x"],
			cm["cursor_y"],
			cm["cursor_x"],
			cm["cursor_y"],
			html.EscapeString(fmt.Sprint(cm["name"])),
		))
	}
	b.WriteString(`</div></section>`)
	return b.String()
}

// DeclarativeCRDTComponent is the built-in LiveComponent backing @crdt('room', 'doc')
// and <x-crdt channel="room" doc="doc" /> in Blade templates.
type DeclarativeCRDTComponent struct {
	LiveComponentBase `json:"-" live:"-"`
	hub               *PresenceHub   `json:"-" live:"-"`
	Template          string         `json:"template,omitempty" live:"readonly"`
	Channel           string         `json:"channel" live:"readonly"`
	Doc               string         `json:"doc" live:"readonly"`
	CRDTType          string         `json:"crdt_type,omitempty"`
	As                string         `json:"as,omitempty" live:"readonly"`
	ClientID          string         `json:"client_id,omitempty"`
	UserID            string         `json:"user_id,omitempty"`
	UserName          string         `json:"user_name,omitempty"`
	Role              string         `json:"role,omitempty"`
	Avatar            string         `json:"avatar,omitempty"`
	Color             string         `json:"color,omitempty"`
	Status            string         `json:"status,omitempty"`
	AutoJoin          bool           `json:"auto_join,omitempty"`
	Meta              map[string]any `json:"meta,omitempty"`
}

func (c *DeclarativeCRDTComponent) View() string {
	if strings.TrimSpace(c.Template) != "" {
		return c.Template
	}
	return DefaultCRDTBladeTemplate
}

func (c *DeclarativeCRDTComponent) Mount(_ context.Context, props map[string]any) error {
	if len(props) == 0 {
		if c.Doc == "" {
			c.Doc = "default"
		}
		if c.As == "" {
			c.As = "doc"
		}
		return nil
	}
	if v := firstNonEmptyString(props, "view", "template"); v != "" {
		c.Template = v
	}
	if ch := firstNonEmptyString(props, "channel", "room"); ch != "" {
		c.Channel = ch
	}
	if d := firstNonEmptyString(props, "doc", "key", "document"); d != "" {
		c.Doc = d
	}
	if c.Doc == "" {
		c.Doc = "default"
	}
	if ct := firstNonEmptyString(props, "type", "crdt_type", "crdt-type", "crdtType"); ct != "" {
		c.CRDTType = ct
	}
	if a := firstNonEmptyString(props, "as"); a != "" {
		c.As = a
	}
	if c.As == "" {
		c.As = "doc"
	}
	if cid := firstNonEmptyString(props, "client_id", "client-id", "clientId"); cid != "" {
		c.ClientID = cid
	}
	if uid := firstNonEmptyString(props, "user_id", "user-id", "userId"); uid != "" {
		c.UserID = uid
	}
	if name := firstNonEmptyString(props, "name", "user_name", "user-name", "userName"); name != "" {
		c.UserName = name
	}
	if role := firstNonEmptyString(props, "role"); role != "" {
		c.Role = role
	}
	if av := firstNonEmptyString(props, "avatar"); av != "" {
		c.Avatar = av
	}
	if col := firstNonEmptyString(props, "color"); col != "" {
		c.Color = col
	}
	if st := firstNonEmptyString(props, "status"); st != "" {
		c.Status = st
	}
	if m, ok := props["meta"].(map[string]any); ok {
		c.Meta = cloneAnyMap(m)
	}
	if aj, ok := props["auto_join"]; ok {
		if rv, err := coerceValue(aj, reflect.TypeOf(false)); err == nil {
			c.AutoJoin = rv.Bool()
		}
	} else if aj, ok := props["auto-join"]; ok {
		if rv, err := coerceValue(aj, reflect.TypeOf(false)); err == nil {
			c.AutoJoin = rv.Bool()
		}
	} else if c.ClientID != "" || c.UserID != "" || c.UserName != "" {
		c.AutoJoin = true
	}
	return nil
}

func (c *DeclarativeCRDTComponent) resolvedClientID() string {
	if cid := strings.TrimSpace(c.ClientID); cid != "" {
		return cid
	}
	if uid := strings.TrimSpace(c.UserID); uid != "" {
		return "client-" + sanitizeLiveID(uid)
	}
	if name := strings.TrimSpace(c.UserName); name != "" {
		return "client-" + sanitizeLiveID(strings.ToLower(name))
	}
	return "client-live"
}

func (c *DeclarativeCRDTComponent) resolveHub(ctx context.Context) *PresenceHub {
	if h := PresenceHubFromContext(ctx); h != nil {
		return h
	}
	return c.hub
}

func (c *DeclarativeCRDTComponent) LivePresenceChannels() []LivePresenceSpec {
	if strings.TrimSpace(c.Channel) == "" {
		return nil
	}
	return []LivePresenceSpec{{
		Channel:  c.Channel,
		As:       c.As,
		Doc:      c.Doc,
		CRDTType: c.CRDTType,
		AutoJoin: c.AutoJoin,
		ClientID: c.ClientID,
		UserID:   c.UserID,
		Name:     c.UserName,
		Role:     c.Role,
		Avatar:   c.Avatar,
		Color:    c.Color,
		Status:   c.Status,
		Meta:     c.Meta,
	}}
}

func (c *DeclarativeCRDTComponent) presenceDelegate() *DeclarativePresenceComponent {
	return &DeclarativePresenceComponent{
		hub:      c.hub,
		Channel:  c.Channel,
		ClientID: c.ClientID,
		UserID:   c.UserID,
		UserName: c.UserName,
		Role:     c.Role,
		Avatar:   c.Avatar,
		Color:    c.Color,
		Status:   c.Status,
		AutoJoin: c.AutoJoin,
		Meta:     c.Meta,
	}
}

// JoinPresence joins or updates a participant in the bound CRDT channel.
func (c *DeclarativeCRDTComponent) JoinPresence(ctx context.Context, clientID, userID, name, role, color string) (map[string]any, error) {
	p := c.presenceDelegate()
	res, err := p.JoinPresence(ctx, clientID, userID, name, role, color)
	c.ClientID = p.ClientID
	c.UserID = p.UserID
	c.UserName = p.UserName
	c.Role = p.Role
	c.Color = p.Color
	c.AutoJoin = p.AutoJoin
	return res, err
}

// LeavePresence removes a participant from the bound CRDT channel.
func (c *DeclarativeCRDTComponent) LeavePresence(ctx context.Context, clientID string) (map[string]any, error) {
	p := c.presenceDelegate()
	res, err := p.LeavePresence(ctx, clientID)
	c.AutoJoin = p.AutoJoin
	return res, err
}

// SetTyping updates the typing indicator state in the bound CRDT channel.
func (c *DeclarativeCRDTComponent) SetTyping(ctx context.Context, isTyping bool, field, draftPreview string) (map[string]any, error) {
	if strings.TrimSpace(field) == "" {
		field = c.Doc
	}
	return c.presenceDelegate().SetTyping(ctx, isTyping, field, draftPreview)
}

// HandleAction dispatches variable-arity presence/cursor actions cleanly before reflection lookup.
func (c *DeclarativeCRDTComponent) HandleAction(ctx context.Context, action string, params []any) (bool, any, error) {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "movecursor", "move_cursor":
		x, y, line, column, selStart, selEnd, elementID := parseMoveCursorParams(params)
		res, err := c.MoveCursor(ctx, x, y, line, column, selStart, selEnd, elementID)
		return true, res, err
	}
	return false, nil, nil
}

// MoveCursor updates the remote cursor/selection coordinates in the bound CRDT channel.
func (c *DeclarativeCRDTComponent) MoveCursor(ctx context.Context, x, y float64, line, column, selStart, selEnd int, elementID string) (map[string]any, error) {
	if strings.TrimSpace(elementID) == "" {
		elementID = c.Doc
	}
	return c.presenceDelegate().MoveCursor(ctx, x, y, line, column, selStart, selEnd, elementID)
}

// SetValue sets the LWW-Element-Map entry for the bound Doc key.
func (c *DeclarativeCRDTComponent) SetValue(ctx context.Context, value any) (map[string]any, error) {
	return c.SetField(ctx, c.Doc, value)
}

// SetField sets a key-value entry in the channel's LWW-Element-Map CRDT.
func (c *DeclarativeCRDTComponent) SetField(ctx context.Context, key string, value any) (map[string]any, error) {
	pHub := c.resolveHub(ctx)
	if pHub == nil {
		return nil, ErrInvalidChannel
	}
	k := strings.TrimSpace(key)
	if k == "" {
		k = c.Doc
	}
	snap, delta, err := pHub.MutateCRDT(ctx, c.Channel, CRDTOperation{
		Op:       "lww_set",
		Key:      k,
		Value:    value,
		ClientID: c.resolvedClientID(),
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"key": k, "value": snap.CRDT.Map[k], "clock": delta.Clock}, nil
}

// DeleteField tombstones a key in the channel's LWW-Element-Map CRDT.
func (c *DeclarativeCRDTComponent) DeleteField(ctx context.Context, key string) (map[string]any, error) {
	pHub := c.resolveHub(ctx)
	if pHub == nil {
		return nil, ErrInvalidChannel
	}
	k := strings.TrimSpace(key)
	if k == "" {
		k = c.Doc
	}
	_, delta, err := pHub.MutateCRDT(ctx, c.Channel, CRDTOperation{
		Op:       "lww_delete",
		Key:      k,
		ClientID: c.resolvedClientID(),
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"key": k, "deleted": true, "clock": delta.Clock}, nil
}

// Increment increments the PN-Counter for the bound Doc key by delta (defaults to +1 if delta == 0).
func (c *DeclarativeCRDTComponent) Increment(ctx context.Context, delta int64) (map[string]any, error) {
	if delta == 0 {
		delta = 1
	}
	return c.IncrementCounter(ctx, c.Doc, delta)
}

// Decrement decrements the PN-Counter for the bound Doc key by delta (defaults to 1 if delta == 0).
func (c *DeclarativeCRDTComponent) Decrement(ctx context.Context, delta int64) (map[string]any, error) {
	if delta == 0 {
		delta = 1
	}
	if delta > 0 {
		delta = -delta
	}
	return c.IncrementCounter(ctx, c.Doc, delta)
}

// IncrementCounter increments the named PN-Counter CRDT by delta.
func (c *DeclarativeCRDTComponent) IncrementCounter(ctx context.Context, key string, delta int64) (map[string]any, error) {
	pHub := c.resolveHub(ctx)
	if pHub == nil {
		return nil, ErrInvalidChannel
	}
	k := strings.TrimSpace(key)
	if k == "" {
		k = c.Doc
	}
	snap, d, err := pHub.MutateCRDT(ctx, c.Channel, CRDTOperation{
		Op:       "pn_increment",
		Key:      k,
		Delta:    delta,
		ClientID: c.resolvedClientID(),
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"key": k, "value": snap.CRDT.Counters[k], "clock": d.Clock}, nil
}

// AddItem adds an element to the Observed-Remove Set (OR-Set) CRDT for the bound Doc key.
func (c *DeclarativeCRDTComponent) AddItem(ctx context.Context, item string) (map[string]any, error) {
	pHub := c.resolveHub(ctx)
	if pHub == nil {
		return nil, ErrInvalidChannel
	}
	snap, d, err := pHub.MutateCRDT(ctx, c.Channel, CRDTOperation{
		Op:       "orset_add",
		Key:      c.Doc,
		Element:  strings.TrimSpace(item),
		ClientID: c.resolvedClientID(),
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"key": c.Doc, "items": snap.CRDT.Sets[c.Doc], "clock": d.Clock}, nil
}

// RemoveItem removes an observed element from the OR-Set CRDT for the bound Doc key.
func (c *DeclarativeCRDTComponent) RemoveItem(ctx context.Context, item string) (map[string]any, error) {
	pHub := c.resolveHub(ctx)
	if pHub == nil {
		return nil, ErrInvalidChannel
	}
	snap, d, err := pHub.MutateCRDT(ctx, c.Channel, CRDTOperation{
		Op:       "orset_remove",
		Key:      c.Doc,
		Element:  strings.TrimSpace(item),
		ClientID: c.resolvedClientID(),
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"key": c.Doc, "items": snap.CRDT.Sets[c.Doc], "clock": d.Clock}, nil
}

// AppendItem appends a new RGA vertex at the tail of the bound Doc RGA sequence CRDT.
func (c *DeclarativeCRDTComponent) AppendItem(ctx context.Context, value any) (map[string]any, error) {
	pHub := c.resolveHub(ctx)
	if pHub == nil {
		return nil, ErrInvalidChannel
	}
	curSnap := pHub.ChannelSnapshot(c.Channel)
	afterID := ""
	if rgaState, ok := curSnap.CRDT.RGALists[c.Doc]; ok {
		ordered := rgaState.OrderedElements(false)
		if len(ordered) > 0 {
			afterID = ordered[len(ordered)-1].ID
		}
	}
	return c.InsertAfter(ctx, afterID, "", value)
}

// InsertAfter inserts an element into the bound Doc RGA sequence CRDT after afterID.
func (c *DeclarativeCRDTComponent) InsertAfter(ctx context.Context, afterID, elementID string, value any) (map[string]any, error) {
	pHub := c.resolveHub(ctx)
	if pHub == nil {
		return nil, ErrInvalidChannel
	}
	snap, d, err := pHub.MutateCRDT(ctx, c.Channel, CRDTOperation{
		Op:        "rga_insert",
		Key:       c.Doc,
		AfterID:   strings.TrimSpace(afterID),
		ElementID: strings.TrimSpace(elementID),
		Value:     value,
		ClientID:  c.resolvedClientID(),
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"key": c.Doc, "list": snap.CRDT.Lists[c.Doc], "clock": d.Clock}, nil
}

// DeleteElement tombstones an element by ID in the bound Doc RGA sequence CRDT.
func (c *DeclarativeCRDTComponent) DeleteElement(ctx context.Context, elementID string) (map[string]any, error) {
	pHub := c.resolveHub(ctx)
	if pHub == nil {
		return nil, ErrInvalidChannel
	}
	snap, d, err := pHub.MutateCRDT(ctx, c.Channel, CRDTOperation{
		Op:        "rga_delete",
		Key:       c.Doc,
		ElementID: strings.TrimSpace(elementID),
		ClientID:  c.resolvedClientID(),
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"key": c.Doc, "list": snap.CRDT.Lists[c.Doc], "clock": d.Clock}, nil
}

// Mutate executes an arbitrary CRDTOperation on the bound channel.
func (c *DeclarativeCRDTComponent) Mutate(ctx context.Context, op CRDTOperation) (map[string]any, error) {
	pHub := c.resolveHub(ctx)
	if pHub == nil {
		return nil, ErrInvalidChannel
	}
	if strings.TrimSpace(op.Key) == "" {
		op.Key = c.Doc
	}
	if strings.TrimSpace(op.ClientID) == "" {
		op.ClientID = c.resolvedClientID()
	}
	snap, d, err := pHub.MutateCRDT(ctx, c.Channel, op)
	if err != nil {
		return nil, err
	}
	return map[string]any{"crdt": snap, "clock": d.Clock}, nil
}

// FallbackRender renders semantic HTML for DeclarativeCRDTComponent when LiveHub has no external Blade renderer.
func (c *DeclarativeCRDTComponent) FallbackRender(viewData map[string]any) string {
	ch, _ := viewData["channel"].(string)
	docKey, _ := viewData["doc_key"].(string)
	clock, _ := viewData["clock"].(uint64)
	count, _ := viewData["online_count"].(int)
	docVal := viewData["doc_value"]
	docCnt, _ := viewData["doc_counter"].(int64)
	docSet, _ := viewData["doc_set"].([]string)
	docText, _ := viewData["doc_text"].(string)

	var b strings.Builder
	b.WriteString(fmt.Sprintf(`<section class="raw-crdt-widget" data-raw-crdt-room="%s" data-raw-crdt-doc="%s" data-raw-crdt-clock="%d">`,
		html.EscapeString(ch), html.EscapeString(docKey), clock))
	b.WriteString(fmt.Sprintf(`<span class="raw-presence-count" data-raw-presence-count="%d">%d online</span>`, count, count))
	if docVal != nil {
		b.WriteString(fmt.Sprintf(`<div class="raw-crdt-doc-value" data-crdt-doc-value>%s</div>`, html.EscapeString(fmt.Sprint(docVal))))
	}
	b.WriteString(fmt.Sprintf(`<span class="raw-crdt-counter-value" data-crdt-counter-value="%d">%d</span>`, docCnt, docCnt))
	if len(docSet) > 0 {
		b.WriteString(`<div class="raw-crdt-orset">`)
		for _, item := range docSet {
			b.WriteString(fmt.Sprintf(`<span class="raw-crdt-set-item" data-crdt-set-item="%s">%s</span>`, html.EscapeString(item), html.EscapeString(item)))
		}
		b.WriteString(`</div>`)
	}
	if docText != "" {
		b.WriteString(fmt.Sprintf(`<div class="raw-crdt-rga-text" data-crdt-rga-text="%s">%s</div>`, html.EscapeString(docKey), html.EscapeString(docText)))
	}
	b.WriteString(`</section>`)
	return b.String()
}

func (s *liveSession) handlePresenceEnvelope(ctx context.Context, env LiveEnvelope) {
	if s == nil || s.hub == nil {
		return
	}
	pHub := s.hub.PresenceHub()
	if pHub == nil {
		return
	}
	pm, _ := env.Payload.(map[string]any)
	channel := firstNonEmptyString(pm, "channel", "room")
	ackID := env.AckID
	if ackID == "" {
		ackID = env.ID
	}

	switch env.Type {
	case "presence_join", "presence.join":
		cid := firstNonEmptyString(pm, "client_id", "clientId")
		uid := firstNonEmptyString(pm, "user_id", "userId")
		name := firstNonEmptyString(pm, "name")
		if cid == "" {
			if uid != "" {
				cid = "client-" + sanitizeLiveID(uid)
			} else {
				cid = fmt.Sprintf("live-%d", s.id)
			}
		}
		member := PresenceMember{
			ClientID:  cid,
			UserID:    uid,
			Name:      name,
			Role:      firstNonEmptyString(pm, "role"),
			Avatar:    firstNonEmptyString(pm, "avatar"),
			Transport: "ws",
			Status:    firstNonEmptyString(pm, "status"),
		}
		if rawMeta, ok := pm["meta"].(map[string]any); ok {
			member.Meta = rawMeta
		}
		_, delta, err := pHub.Join(ctx, channel, member)
		if ackID != "" {
			if err != nil {
				_ = s.sendEnvelope(LiveEnvelope{
					Type:    "ack",
					AckID:   ackID,
					Payload: map[string]any{"ok": false, "error": err.Error()},
				})
			} else {
				_ = s.sendEnvelope(LiveEnvelope{
					Type:    "ack",
					AckID:   ackID,
					Payload: map[string]any{"ok": true, "channel": channel, "presenceDelta": delta},
				})
			}
		}

	case "presence_leave", "presence.leave":
		cid := firstNonEmptyString(pm, "client_id", "clientId", "user_id", "userId")
		if cid == "" {
			cid = fmt.Sprintf("live-%d", s.id)
		}
		delta, ok := pHub.Leave(ctx, channel, cid)
		if ackID != "" {
			_ = s.sendEnvelope(LiveEnvelope{
				Type:    "ack",
				AckID:   ackID,
				Payload: map[string]any{"ok": ok, "channel": channel, "presenceDelta": delta},
			})
		}

	case "presence_typing", "presence.typing":
		cid := firstNonEmptyString(pm, "client_id", "clientId", "user_id", "userId")
		if cid == "" {
			cid = fmt.Sprintf("live-%d", s.id)
		}
		isTyping, _ := pm["is_typing"].(bool)
		if !isTyping {
			isTyping, _ = pm["typing"].(bool)
		}
		field := firstNonEmptyString(pm, "field")
		draft := firstNonEmptyString(pm, "draft_preview", "draftPreview")
		delta, err := pHub.UpdateTyping(ctx, channel, cid, field, isTyping, draft)
		if ackID != "" {
			if err != nil {
				_ = s.sendEnvelope(LiveEnvelope{
					Type:    "ack",
					AckID:   ackID,
					Payload: map[string]any{"ok": false, "error": err.Error()},
				})
			} else {
				_ = s.sendEnvelope(LiveEnvelope{
					Type:    "ack",
					AckID:   ackID,
					Payload: map[string]any{"ok": true, "channel": channel, "presenceDelta": delta},
				})
			}
		}

	case "presence_cursor", "presence.cursor":
		cid := firstNonEmptyString(pm, "client_id", "clientId", "user_id", "userId")
		if cid == "" {
			cid = fmt.Sprintf("live-%d", s.id)
		}
		var cursor CursorPosition
		if rawCur, ok := pm["cursor"]; ok && rawCur != nil {
			if b, err := json.Marshal(rawCur); err == nil {
				_ = json.Unmarshal(b, &cursor)
			}
		} else if b, err := json.Marshal(pm); err == nil {
			_ = json.Unmarshal(b, &cursor)
		}
		delta, err := pHub.UpdateCursor(ctx, channel, cid, cursor)
		if ackID != "" {
			if err != nil {
				_ = s.sendEnvelope(LiveEnvelope{
					Type:    "ack",
					AckID:   ackID,
					Payload: map[string]any{"ok": false, "error": err.Error()},
				})
			} else {
				_ = s.sendEnvelope(LiveEnvelope{
					Type:    "ack",
					AckID:   ackID,
					Payload: map[string]any{"ok": true, "channel": channel, "presenceDelta": delta},
				})
			}
		}

	case "crdt_mutate", "crdt.mutate":
		var op CRDTOperation
		if rawOp, ok := pm["op"].(map[string]any); ok {
			if b, err := json.Marshal(rawOp); err == nil {
				_ = json.Unmarshal(b, &op)
			}
		} else if b, err := json.Marshal(pm); err == nil {
			_ = json.Unmarshal(b, &op)
		}
		if strings.TrimSpace(op.ClientID) == "" {
			op.ClientID = fmt.Sprintf("live-%d", s.id)
		}
		snap, delta, err := pHub.MutateCRDT(ctx, channel, op)
		if ackID != "" {
			if err != nil {
				_ = s.sendEnvelope(LiveEnvelope{
					Type:    "ack",
					AckID:   ackID,
					Payload: map[string]any{"ok": false, "error": err.Error()},
				})
			} else {
				_ = s.sendEnvelope(LiveEnvelope{
					Type:    "ack",
					AckID:   ackID,
					Payload: map[string]any{"ok": true, "channel": channel, "crdt": snap, "presenceDelta": delta},
				})
			}
		}
	}
}

