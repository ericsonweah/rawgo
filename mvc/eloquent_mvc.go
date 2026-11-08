package mvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"

	"rawgo.local/primitives/store"
	rawunified "rawgo.local/primitives/unified"
)

// Model starts a new Eloquent v2.0 *store.ModelQuery[T] bound to app.DB through the
// standalone rawgo.local/primitives/store public API.
func Model[T any](app *App) *store.ModelQuery[T] {
	if app == nil || app.DB == nil {
		return store.Model[T](nil)
	}
	return store.Model[T](app.DB)
}

// ModelTx starts a new Eloquent v2.0 *store.ModelQuery[T] bound to an active *store.Tx transaction.
func ModelTx[T any](tx *store.Tx) *store.ModelQuery[T] {
	return store.ModelTx[T](tx)
}

// Observe registers a dedicated store.Observer[T] (or store.FuncObserver[T]) on app.DB for model T.
// All 13 lifecycle stages also automatically publish telemetry events ("eloquent.<table>.<stage>")
// onto app.Events and increment rawgo_store_events_total on app.Metrics.
func Observe[T any](app *App, observer store.Observer[T]) {
	if app == nil || app.DB == nil || observer == nil {
		return
	}
	store.Observe[T](app.DB, observer)
}

// RegisterGlobalScope registers a named store.ModelScope[T] on app.DB that is automatically
// applied to all queries for model T unless bypassed with .WithoutGlobalScopes(...).
func RegisterGlobalScope[T any](app *App, name string, scope store.ModelScope[T]) {
	if app == nil || app.DB == nil || scope == nil {
		return
	}
	store.RegisterGlobalScope[T](app.DB, name, scope)
}

// AutoMigrate creates or evolves the database table for struct model T in app.DB based on its `db:"..."` tags.
func AutoMigrate[T any](ctx context.Context, app *App) error {
	if app == nil || app.DB == nil {
		return errors.New("mvc: app.DB is not initialized")
	}
	return store.AutoMigrate[T](ctx, app.DB)
}

// NewFactory creates a deterministic model *store.Factory[T] bound to app.DB.
func NewFactory[T any](app *App, definition func(seq int) T) *store.Factory[T] {
	if app == nil {
		return store.NewFactory[T](nil, definition)
	}
	return store.NewFactory[T](app.DB, definition)
}

// Pivot returns a *store.PivotQuery[T] for managing a BelongsToMany pivot relationship
// (Attach, Detach, Sync, Toggle, UpdateExistingPivot, PivotRecords) on app.DB.
func Pivot[T any](app *App, parentModelOrID any, relation string) *store.PivotQuery[T] {
	if app == nil {
		return store.Pivot[T](nil, parentModelOrID, relation)
	}
	return store.Pivot[T](app.DB, parentModelOrID, relation)
}

// ToMap serializes model T to a map[string]any, omitting `db:"hidden"` fields and merging Appends().
func ToMap[T any](model T) map[string]any {
	return store.ToMap(model)
}

// SliceToMaps serializes a slice of models T to []map[string]any, omitting `db:"hidden"` fields and merging Appends().
func SliceToMaps[T any](models []T) []map[string]any {
	return store.SliceToMaps(models)
}

// ToJSON serializes model T to JSON bytes while omitting `db:"hidden"` fields and merging Appends().
func ToJSON[T any](model T) ([]byte, error) {
	return store.ToJSON(model)
}

// DiffModels computes the column-level *store.DirtyChanges between oldModel and newModel.
func DiffModels[T any](oldModel, newModel T) *store.DirtyChanges {
	return store.DiffModels(oldModel, newModel)
}

// ============================================================================
// Multiprotocol Realtime ModelObserver Hub (WebSocket + TCP + UDP on Shared Port)
// ============================================================================

type wsModelSubscriber struct {
	key     string
	pattern string
	session *rawunified.WSSession
	conn    *rawunified.WSConn
}

type tcpModelSubscriber struct {
	key     string
	pattern string
	conn    *rawunified.TCPConn
}

type udpModelSubscriber struct {
	key        string
	pattern    string
	packetConn net.PacketConn
	remoteAddr net.Addr
}

// MultiprotocolModelEventHub bridges committed Eloquent model lifecycle events
// from app.DB.ModelEvents() in real time across WebSocket, TCP (Envelope v1),
// and UDP (Envelope v1) subscribers connected to the unified server's shared host:port.
type MultiprotocolModelEventHub struct {
	app              *App
	mu               sync.RWMutex
	wsSubs           map[string]wsModelSubscriber
	tcpSubs          map[string]tcpModelSubscriber
	udpSubs          map[string]udpModelSubscriber
	unsubscribeStore func()
}

// NewMultiprotocolModelEventHub constructs a MultiprotocolModelEventHub bound to app.DB.
func NewMultiprotocolModelEventHub(app *App) *MultiprotocolModelEventHub {
	h := &MultiprotocolModelEventHub{
		app:     app,
		wsSubs:  make(map[string]wsModelSubscriber),
		tcpSubs: make(map[string]tcpModelSubscriber),
		udpSubs: make(map[string]udpModelSubscriber),
	}
	if app != nil && app.DB != nil {
		h.unsubscribeStore = app.DB.ModelEvents().Subscribe("eloquent.*", func(ctx context.Context, ev store.ModelEvent) {
			h.Broadcast(ctx, ev)
		})
	}
	return h
}

// Close detaches the hub from app.DB.ModelEvents() and clears all active subscribers.
func (h *MultiprotocolModelEventHub) Close() {
	if h == nil {
		return
	}
	if h.unsubscribeStore != nil {
		h.unsubscribeStore()
	}
	h.mu.Lock()
	clear(h.wsSubs)
	clear(h.tcpSubs)
	clear(h.udpSubs)
	h.mu.Unlock()
}

func normalizeModelPattern(pattern string) string {
	clean := strings.TrimSpace(pattern)
	if clean == "" {
		return "eloquent.*"
	}
	return clean
}

// SubscribeWS registers a WebSocket session/connection to receive realtime Eloquent ModelEvents matching pattern.
func (h *MultiprotocolModelEventHub) SubscribeWS(session *rawunified.WSSession, conn *rawunified.WSConn, pattern string) string {
	if h == nil || (session == nil && conn == nil) {
		return ""
	}
	pat := normalizeModelPattern(pattern)
	peerID := ""
	if session != nil {
		peerID = session.ID()
	} else if conn != nil {
		peerID = conn.RemoteAddr()
	}
	key := peerID + "|" + pat
	h.mu.Lock()
	h.wsSubs[key] = wsModelSubscriber{
		key:     key,
		pattern: pat,
		session: session,
		conn:    conn,
	}
	h.mu.Unlock()
	return pat
}

// UnsubscribeWS removes WebSocket subscriptions for the given session/connection (matching pattern, or all if pattern is empty).
func (h *MultiprotocolModelEventHub) UnsubscribeWS(session *rawunified.WSSession, conn *rawunified.WSConn, pattern string) {
	if h == nil {
		return
	}
	peerID := ""
	if session != nil {
		peerID = session.ID()
	} else if conn != nil {
		peerID = conn.RemoteAddr()
	}
	clean := strings.TrimSpace(pattern)
	h.mu.Lock()
	defer h.mu.Unlock()
	if clean != "" {
		delete(h.wsSubs, peerID+"|"+clean)
		return
	}
	prefix := peerID + "|"
	for k := range h.wsSubs {
		if strings.HasPrefix(k, prefix) {
			delete(h.wsSubs, k)
		}
	}
}

// SubscribeTCP registers a persistent TCP Envelope v1 connection to receive server-pushed ModelEvents matching pattern.
func (h *MultiprotocolModelEventHub) SubscribeTCP(conn *rawunified.TCPConn, pattern string) string {
	if h == nil || conn == nil {
		return ""
	}
	pat := normalizeModelPattern(pattern)
	key := fmt.Sprintf("%d|%s", conn.ID(), pat)
	h.mu.Lock()
	h.tcpSubs[key] = tcpModelSubscriber{
		key:     key,
		pattern: pat,
		conn:    conn,
	}
	h.mu.Unlock()
	return pat
}

// UnsubscribeTCP removes TCP subscriptions for conn (matching pattern, or all if pattern is empty).
func (h *MultiprotocolModelEventHub) UnsubscribeTCP(conn *rawunified.TCPConn, pattern string) {
	if h == nil || conn == nil {
		return
	}
	clean := strings.TrimSpace(pattern)
	prefix := fmt.Sprintf("%d|", conn.ID())
	h.mu.Lock()
	defer h.mu.Unlock()
	if clean != "" {
		delete(h.tcpSubs, prefix+clean)
		return
	}
	for k := range h.tcpSubs {
		if strings.HasPrefix(k, prefix) {
			delete(h.tcpSubs, k)
		}
	}
}

// SubscribeUDP registers a UDP peer address on pc to receive UDP Envelope v1 datagrams for ModelEvents matching pattern.
func (h *MultiprotocolModelEventHub) SubscribeUDP(pc net.PacketConn, remoteAddr net.Addr, pattern string) string {
	if h == nil || pc == nil || remoteAddr == nil {
		return ""
	}
	pat := normalizeModelPattern(pattern)
	key := remoteAddr.String() + "|" + pat
	h.mu.Lock()
	h.udpSubs[key] = udpModelSubscriber{
		key:        key,
		pattern:    pat,
		packetConn: pc,
		remoteAddr: remoteAddr,
	}
	h.mu.Unlock()
	return pat
}

// UnsubscribeUDP removes UDP subscriptions for remoteAddr (matching pattern, or all if pattern is empty).
func (h *MultiprotocolModelEventHub) UnsubscribeUDP(remoteAddr net.Addr, pattern string) {
	if h == nil || remoteAddr == nil {
		return
	}
	clean := strings.TrimSpace(pattern)
	prefix := remoteAddr.String() + "|"
	h.mu.Lock()
	defer h.mu.Unlock()
	if clean != "" {
		delete(h.udpSubs, prefix+clean)
		return
	}
	for k := range h.udpSubs {
		if strings.HasPrefix(k, prefix) {
			delete(h.udpSubs, k)
		}
	}
}

// Broadcast fans out a committed store.ModelEvent to all matching WebSocket, TCP, and UDP subscribers.
func (h *MultiprotocolModelEventHub) Broadcast(ctx context.Context, ev store.ModelEvent) {
	if h == nil || !ev.Committed {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}

	h.mu.RLock()
	var matchedWS []wsModelSubscriber
	for _, sub := range h.wsSubs {
		if store.MatchModelEventPattern(sub.pattern, ev.EventName) {
			matchedWS = append(matchedWS, sub)
		}
	}
	var matchedTCP []tcpModelSubscriber
	for _, sub := range h.tcpSubs {
		if store.MatchModelEventPattern(sub.pattern, ev.EventName) {
			matchedTCP = append(matchedTCP, sub)
		}
	}
	var matchedUDP []udpModelSubscriber
	for _, sub := range h.udpSubs {
		if store.MatchModelEventPattern(sub.pattern, ev.EventName) {
			matchedUDP = append(matchedUDP, sub)
		}
	}
	h.mu.RUnlock()

	if len(matchedWS) == 0 && len(matchedTCP) == 0 && len(matchedUDP) == 0 {
		return
	}

	rawJSON, err := json.Marshal(ev)
	if err != nil {
		return
	}
	meta := map[string]string{
		"event_name": ev.EventName,
		"table":      ev.Table,
		"stage":      ev.Stage,
		"model_id":   ev.ModelID,
	}

	// 1. WebSocket fan-out (Envelope route: "eloquent.event")
	if len(matchedWS) > 0 {
		wsEnv, envErr := rawunified.NewWSEventEnvelope("eloquent.event", ev)
		if envErr == nil {
			var deadWS []string
			for _, sub := range matchedWS {
				var sendErr error
				if sub.session != nil {
					sendErr = sub.session.SendEnvelope(wsEnv)
				} else if sub.conn != nil {
					sendErr = sub.conn.WriteText(ctx, string(rawJSON))
				}
				if sendErr != nil {
					deadWS = append(deadWS, sub.key)
				} else if h.app != nil && h.app.Metrics != nil {
					h.app.Metrics.Counter("rawgo_eloquent_realtime_ws_sent_total").Inc()
				}
			}
			if len(deadWS) > 0 {
				h.mu.Lock()
				for _, k := range deadWS {
					delete(h.wsSubs, k)
				}
				h.mu.Unlock()
			}
		}
	}

	// 2. TCP fan-out (TCP Envelope v1 MsgServerPush frame on persistent TCP connection)
	if len(matchedTCP) > 0 {
		var deadTCP []string
		for _, sub := range matchedTCP {
			if err := sub.conn.SendPush(ev.EventName, rawJSON, meta); err != nil {
				deadTCP = append(deadTCP, sub.key)
			} else if h.app != nil && h.app.Metrics != nil {
				h.app.Metrics.Counter("rawgo_eloquent_realtime_tcp_sent_total").Inc()
			}
		}
		if len(deadTCP) > 0 {
			h.mu.Lock()
			for _, k := range deadTCP {
				delete(h.tcpSubs, k)
			}
			h.mu.Unlock()
		}
	}

	// 3. UDP fan-out (UDP Envelope v1 MsgDatagram frame on shared PacketConn)
	if len(matchedUDP) > 0 {
		udpWire, encErr := rawunified.EncodeUDPEnvelope(&rawunified.UDPEnvelope{
			Version:    1,
			Type:       rawunified.UDPMsgDatagram,
			StatusCode: rawunified.UDPStatusOK,
			Route:      ev.EventName,
			Metadata:   meta,
			Payload:    rawJSON,
		})
		if encErr == nil {
			for _, sub := range matchedUDP {
				if _, wErr := sub.packetConn.WriteTo(udpWire, sub.remoteAddr); wErr == nil {
					if h.app != nil && h.app.Metrics != nil {
						h.app.Metrics.Counter("rawgo_eloquent_realtime_udp_sent_total").Inc()
					}
				}
			}
		}
	}
}

