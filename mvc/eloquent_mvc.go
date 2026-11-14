package mvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/primitives/ai"
	"github.com/ericsonweah/rawgo/primitives/realtime"
	"github.com/ericsonweah/rawgo/primitives/search"
	"github.com/ericsonweah/rawgo/primitives/store"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
	"github.com/ericsonweah/rawgo/primitives/vector"
)

// Model starts a new Eloquent v2.0 *store.ModelQuery[T] bound to app.DB through the
// standalone github.com/ericsonweah/rawgo/primitives/store public API.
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

// Pivot returns a *store.PivotQuery[T] for managing a BelongsToMany, MorphToMany, or MorphedByMany pivot relationship
// (Attach, Detach, Sync, Toggle, UpdateExistingPivot, PivotRecords) on app.DB.
func Pivot[T any](app *App, parentModelOrID any, relation string) *store.PivotQuery[T] {
	if app == nil {
		return store.Pivot[T](nil, parentModelOrID, relation)
	}
	return store.Pivot[T](app.DB, parentModelOrID, relation)
}

// MorphToMany returns a *store.PivotQuery[T] for managing a polymorphic many-to-many relationship
// (`db:"morph_to_many=...,morph=..."`) on app.DB.
func MorphToMany[T any](app *App, parentModelOrID any, relation string) *store.PivotQuery[T] {
	if app == nil {
		return store.MorphToMany[T](nil, parentModelOrID, relation)
	}
	return store.MorphToMany[T](app.DB, parentModelOrID, relation)
}

// MorphedByMany returns a *store.PivotQuery[T] for managing the inverse of a polymorphic many-to-many relationship
// (`db:"morphed_by_many=...,morph=..."`) on app.DB.
func MorphedByMany[T any](app *App, parentModelOrID any, relation string) *store.PivotQuery[T] {
	if app == nil {
		return store.MorphedByMany[T](nil, parentModelOrID, relation)
	}
	return store.MorphedByMany[T](app.DB, parentModelOrID, relation)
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

// ErrStopChunk can be returned by a Chunk, ChunkById, Each, EachById, or Stream callback
// to stop batch iteration early without returning an error to the caller.
var ErrStopChunk = store.ErrStopChunk

// CursorPaginate executes a bidirectional keyset cursor pagination query on app.DB for model T.
func CursorPaginate[T any](ctx context.Context, app *App, cursor string, perPage int) (store.CursorPageResult[T], error) {
	return Model[T](app).CursorPaginate(ctx, cursor, perPage)
}

// CursorPaginateBefore returns the page of up to perPage models T immediately preceding beforeCursor.
func CursorPaginateBefore[T any](ctx context.Context, app *App, beforeCursor string, perPage int) (store.CursorPageResult[T], error) {
	return Model[T](app).CursorPaginateBefore(ctx, beforeCursor, perPage)
}

// Chunk processes models T in bounded pages of size on app.DB.
func Chunk[T any](ctx context.Context, app *App, size int, fn func(batch []T, page int) error) error {
	return Model[T](app).Chunk(ctx, size, fn)
}

// ChunkById processes models T in mutation-safe keyset batches ordered by idColumn on app.DB.
func ChunkById[T any](ctx context.Context, app *App, size int, fn func(batch []T, page int) error, idColumn ...string) error {
	return Model[T](app).ChunkById(ctx, size, fn, idColumn...)
}

// ChunkByIdDesc processes models T in descending mutation-safe keyset batches ordered by idColumn on app.DB.
func ChunkByIdDesc[T any](ctx context.Context, app *App, size int, fn func(batch []T, page int) error, idColumn ...string) error {
	return Model[T](app).ChunkByIdDesc(ctx, size, fn, idColumn...)
}

// Cursor returns a Go iter.Seq2[T, error] streaming iterator for model T on app.DB.
func Cursor[T any](ctx context.Context, app *App) iter.Seq2[T, error] {
	return Model[T](app).Cursor(ctx)
}

// Lazy returns a Go iter.Seq2[T, error] chunk-backed iterator for model T on app.DB.
func Lazy[T any](ctx context.Context, app *App, chunkSize ...int) iter.Seq2[T, error] {
	return Model[T](app).Lazy(ctx, chunkSize...)
}

// LazyById returns a mutation-safe keyset-backed Go iter.Seq2[T, error] iterator for model T on app.DB.
func LazyById[T any](ctx context.Context, app *App, chunkSize int, idColumn ...string) iter.Seq2[T, error] {
	return Model[T](app).LazyById(ctx, chunkSize, idColumn...)
}

// Upsert performs a batch insert-or-update of models T on app.DB matched by uniqueBy columns.
func Upsert[T any](ctx context.Context, app *App, models []T, uniqueBy []string, updateColumns ...string) (store.UpsertResult[T], error) {
	return Model[T](app).Upsert(ctx, models, uniqueBy, updateColumns...)
}

// CreateMany inserts a batch of models T in order on app.DB.
func CreateMany[T any](ctx context.Context, app *App, models []T) ([]T, error) {
	return Model[T](app).CreateMany(ctx, models)
}

// InsertOrIgnore inserts each model T on app.DB only if no existing record matches uniqueBy.
func InsertOrIgnore[T any](ctx context.Context, app *App, models []T, uniqueBy ...string) (int, error) {
	return Model[T](app).InsertOrIgnore(ctx, models, uniqueBy...)
}

// Pluck extracts a strongly typed slice []V for column from all models matching mq.
func Pluck[T any, V any](ctx context.Context, mq *store.ModelQuery[T], column string) ([]V, error) {
	return store.Pluck[T, V](ctx, mq, column)
}

// PluckKeyed extracts a strongly typed map[K]V keyed by keyColumn with values from valueColumn.
func PluckKeyed[T any, K comparable, V any](ctx context.Context, mq *store.ModelQuery[T], keyColumn, valueColumn string) (map[K]V, error) {
	return store.PluckKeyed[T, K, V](ctx, mq, keyColumn, valueColumn)
}

// ============================================================================
// Multiprotocol Realtime ModelObserver Hub (WebSocket + TCP + UDP on Shared Port)
// ============================================================================

type wsModelSubscriber struct {
	key      string
	pattern  string
	tenantID string
	session  *rawunified.WSSession
	conn     *rawunified.WSConn
}

type tcpModelSubscriber struct {
	key      string
	pattern  string
	tenantID string
	conn     *rawunified.TCPConn
}

type udpModelSubscriber struct {
	key        string
	pattern    string
	tenantID   string
	packetConn net.PacketConn
	remoteAddr net.Addr
}

// MultiprotocolModelEventHub bridges committed Eloquent model lifecycle events
// and reactive LiveQuery subscriptions from app.DB in real time across WebSocket,
// TCP (Envelope v1), and UDP (Envelope v1) subscribers on the unified server's shared host:port.
type MultiprotocolModelEventHub struct {
	app                *App
	mu                 sync.RWMutex
	wsSubs             map[string]wsModelSubscriber
	tcpSubs            map[string]tcpModelSubscriber
	udpSubs            map[string]udpModelSubscriber
	liveQueryUnsubs    map[string]func()
	bladeComponentSubs map[string]*realtime.LiveComponentSubscription
	unsubscribeStore   func()
}

// NewMultiprotocolModelEventHub constructs a MultiprotocolModelEventHub bound to app.DB.
func NewMultiprotocolModelEventHub(app *App) *MultiprotocolModelEventHub {
	h := &MultiprotocolModelEventHub{
		app:                app,
		wsSubs:             make(map[string]wsModelSubscriber),
		tcpSubs:            make(map[string]tcpModelSubscriber),
		udpSubs:            make(map[string]udpModelSubscriber),
		liveQueryUnsubs:    make(map[string]func()),
		bladeComponentSubs: make(map[string]*realtime.LiveComponentSubscription),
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
	for _, unsub := range h.liveQueryUnsubs {
		if unsub != nil {
			unsub()
		}
	}
	for _, sub := range h.bladeComponentSubs {
		if sub != nil {
			sub.Close()
		}
	}
	clear(h.liveQueryUnsubs)
	clear(h.bladeComponentSubs)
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
	tenantID := ""
	if session != nil {
		tenantID = extractUnifiedTenantFromMap(session.Metadata())
	}
	return h.SubscribeWSWithTenant(session, conn, pattern, tenantID)
}

// SubscribeWSWithTenant registers a tenant-scoped WebSocket session/connection to receive realtime Eloquent ModelEvents matching pattern.
func (h *MultiprotocolModelEventHub) SubscribeWSWithTenant(session *rawunified.WSSession, conn *rawunified.WSConn, pattern, tenantID string) string {
	if h == nil || (session == nil && conn == nil) {
		return ""
	}
	pat := normalizeModelPattern(pattern)
	peerID := ""
	if session != nil {
		peerID = session.ID()
		if strings.TrimSpace(tenantID) == "" {
			tenantID = extractUnifiedTenantFromMap(session.Metadata())
		}
	} else if conn != nil {
		peerID = conn.RemoteAddr()
	}
	key := peerID + "|" + pat
	h.mu.Lock()
	h.wsSubs[key] = wsModelSubscriber{
		key:      key,
		pattern:  pat,
		tenantID: strings.TrimSpace(tenantID),
		session:  session,
		conn:     conn,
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
	return h.SubscribeTCPWithTenant(conn, pattern, "")
}

// SubscribeTCPWithTenant registers a tenant-scoped persistent TCP Envelope v1 connection to receive server-pushed ModelEvents matching pattern.
func (h *MultiprotocolModelEventHub) SubscribeTCPWithTenant(conn *rawunified.TCPConn, pattern, tenantID string) string {
	if h == nil || conn == nil {
		return ""
	}
	pat := normalizeModelPattern(pattern)
	key := fmt.Sprintf("%d|%s", conn.ID(), pat)
	h.mu.Lock()
	h.tcpSubs[key] = tcpModelSubscriber{
		key:      key,
		pattern:  pat,
		tenantID: strings.TrimSpace(tenantID),
		conn:     conn,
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
	return h.SubscribeUDPWithTenant(pc, remoteAddr, pattern, "")
}

// SubscribeUDPWithTenant registers a tenant-scoped UDP peer address on pc to receive UDP Envelope v1 datagrams for ModelEvents matching pattern.
func (h *MultiprotocolModelEventHub) SubscribeUDPWithTenant(pc net.PacketConn, remoteAddr net.Addr, pattern, tenantID string) string {
	if h == nil || pc == nil || remoteAddr == nil {
		return ""
	}
	pat := normalizeModelPattern(pattern)
	key := remoteAddr.String() + "|" + pat
	h.mu.Lock()
	h.udpSubs[key] = udpModelSubscriber{
		key:        key,
		pattern:    pat,
		tenantID:   strings.TrimSpace(tenantID),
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

func subscriberMatchesEventTenant(subTenant, eventTenant string) bool {
	evT := strings.TrimSpace(eventTenant)
	subT := strings.TrimSpace(subTenant)
	if evT == "" {
		return true
	}
	if subT == "*" {
		return true
	}
	return subT != "" && subT == evT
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
		if store.MatchModelEventPattern(sub.pattern, ev.EventName) && subscriberMatchesEventTenant(sub.tenantID, ev.TenantID) {
			matchedWS = append(matchedWS, sub)
		}
	}
	var matchedTCP []tcpModelSubscriber
	for _, sub := range h.tcpSubs {
		if store.MatchModelEventPattern(sub.pattern, ev.EventName) && subscriberMatchesEventTenant(sub.tenantID, ev.TenantID) {
			matchedTCP = append(matchedTCP, sub)
		}
	}
	var matchedUDP []udpModelSubscriber
	for _, sub := range h.udpSubs {
		if store.MatchModelEventPattern(sub.pattern, ev.EventName) && subscriberMatchesEventTenant(sub.tenantID, ev.TenantID) {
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
	if ev.TenantID != "" {
		meta["tenant_id"] = ev.TenantID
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

// RegisterModel registers model T's schema, relations, casts, and Appends() on app.DB
// so declarative LiveQuerySpec subscriptions for T's table execute through the typed ModelQuery[T] pipeline.
func RegisterModel[T any](app *App) {
	if app == nil || app.DB == nil {
		return
	}
	store.RegisterModel[T](app.DB)
}

func (h *MultiprotocolModelEventHub) registerLiveQueryUnsub(key string, unsub func()) {
	h.mu.Lock()
	if prev, ok := h.liveQueryUnsubs[key]; ok && prev != nil {
		prev()
	}
	h.liveQueryUnsubs[key] = unsub
	h.mu.Unlock()
}

// UnsubscribeLiveQuery stops and removes an active LiveQuery subscription by transport key.
func (h *MultiprotocolModelEventHub) UnsubscribeLiveQuery(keyPrefix, subID string) {
	if h == nil {
		return
	}
	cleanID := strings.TrimSpace(subID)
	h.mu.Lock()
	defer h.mu.Unlock()
	if cleanID != "" {
		k := keyPrefix + "|" + cleanID
		if unsub, ok := h.liveQueryUnsubs[k]; ok {
			if unsub != nil {
				unsub()
			}
			delete(h.liveQueryUnsubs, k)
		}
		return
	}
	for k, unsub := range h.liveQueryUnsubs {
		if strings.HasPrefix(k, keyPrefix+"|") {
			if unsub != nil {
				unsub()
			}
			delete(h.liveQueryUnsubs, k)
		}
	}
}

// SubscribeLiveQueryWS evaluates spec immediately (returning the initial "snapshot" LiveQueryDelta)
// and streams every subsequent committed "delta" to the WebSocket session/connection on route "eloquent.live_query".
func (h *MultiprotocolModelEventHub) SubscribeLiveQueryWS(ctx context.Context, session *rawunified.WSSession, conn *rawunified.WSConn, spec store.LiveQuerySpec) (store.LiveQueryDelta, error) {
	if h == nil || h.app == nil || h.app.DB == nil {
		return store.LiveQueryDelta{}, errors.New("mvc: ModelEventHub is not initialized")
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return store.LiveQueryDelta{}, err
		}
		ctx = context.WithoutCancel(ctx)
	} else {
		ctx = context.Background()
	}
	peerID := ""
	if session != nil {
		peerID = session.ID()
	} else if conn != nil {
		peerID = conn.RemoteAddr()
	}
	keyPrefix := "ws:" + peerID
	var regKey string

	snap, unsub, err := h.app.DB.LiveQueries().Subscribe(ctx, spec, func(evCtx context.Context, delta store.LiveQueryDelta) {
		wsEnv, envErr := rawunified.NewWSEventEnvelope("eloquent.live_query", delta)
		if envErr != nil {
			return
		}
		var sendErr error
		if session != nil {
			sendErr = session.SendEnvelope(wsEnv)
		} else if conn != nil {
			raw, _ := json.Marshal(delta)
			sendErr = conn.WriteText(evCtx, string(raw))
		}
		if sendErr != nil {
			h.UnsubscribeLiveQuery(keyPrefix, delta.SubscriptionID)
		} else if h.app.Metrics != nil {
			h.app.Metrics.Counter("rawgo_eloquent_live_query_ws_sent_total").Inc()
		}
	})
	if err != nil {
		return store.LiveQueryDelta{}, err
	}
	regKey = keyPrefix + "|" + snap.SubscriptionID
	h.registerLiveQueryUnsub(regKey, unsub)
	return snap, nil
}

// SubscribeLiveQueryTCP evaluates spec immediately (returning the initial "snapshot" LiveQueryDelta)
// and pushes MsgServerPush TCPEnvelope frames ("eloquent.live_query.<table>") over conn on every subsequent committed "delta".
func (h *MultiprotocolModelEventHub) SubscribeLiveQueryTCP(ctx context.Context, conn *rawunified.TCPConn, spec store.LiveQuerySpec) (store.LiveQueryDelta, error) {
	if h == nil || h.app == nil || h.app.DB == nil || conn == nil {
		return store.LiveQueryDelta{}, errors.New("mvc: TCP LiveQuery requires active connection and DB")
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return store.LiveQueryDelta{}, err
		}
		ctx = context.WithoutCancel(ctx)
	} else {
		ctx = context.Background()
	}
	keyPrefix := fmt.Sprintf("tcp:%d", conn.ID())

	snap, unsub, err := h.app.DB.LiveQueries().Subscribe(ctx, spec, func(_ context.Context, delta store.LiveQueryDelta) {
		raw, mErr := json.Marshal(delta)
		if mErr != nil {
			return
		}
		meta := map[string]string{
			"subscription_id": delta.SubscriptionID,
			"table":           delta.Table,
			"kind":            delta.Kind,
		}
		if sErr := conn.SendPush("eloquent.live_query."+delta.Table, raw, meta); sErr != nil {
			h.UnsubscribeLiveQuery(keyPrefix, delta.SubscriptionID)
		} else if h.app.Metrics != nil {
			h.app.Metrics.Counter("rawgo_eloquent_live_query_tcp_sent_total").Inc()
		}
	})
	if err != nil {
		return store.LiveQueryDelta{}, err
	}
	h.registerLiveQueryUnsub(keyPrefix+"|"+snap.SubscriptionID, unsub)
	return snap, nil
}

// SubscribeLiveQueryUDP evaluates spec immediately (returning the initial "snapshot" LiveQueryDelta)
// and transmits UDPMsgDatagram UDPEnvelope datagrams ("eloquent.live_query.<table>") to remoteAddr on every subsequent committed "delta".
func (h *MultiprotocolModelEventHub) SubscribeLiveQueryUDP(ctx context.Context, pc net.PacketConn, remoteAddr net.Addr, spec store.LiveQuerySpec) (store.LiveQueryDelta, error) {
	if h == nil || h.app == nil || h.app.DB == nil || pc == nil || remoteAddr == nil {
		return store.LiveQueryDelta{}, errors.New("mvc: UDP LiveQuery requires PacketConn, remoteAddr, and DB")
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return store.LiveQueryDelta{}, err
		}
		ctx = context.WithoutCancel(ctx)
	} else {
		ctx = context.Background()
	}
	keyPrefix := "udp:" + remoteAddr.String()

	snap, unsub, err := h.app.DB.LiveQueries().Subscribe(ctx, spec, func(_ context.Context, delta store.LiveQueryDelta) {
		raw, mErr := json.Marshal(delta)
		if mErr != nil {
			return
		}
		wire, encErr := rawunified.EncodeUDPEnvelope(&rawunified.UDPEnvelope{
			Version:    1,
			Type:       rawunified.UDPMsgDatagram,
			StatusCode: rawunified.UDPStatusOK,
			Route:      "eloquent.live_query." + delta.Table,
			Metadata: map[string]string{
				"subscription_id": delta.SubscriptionID,
				"table":           delta.Table,
				"kind":            delta.Kind,
			},
			Payload: raw,
		})
		if encErr != nil {
			return
		}
		if _, wErr := pc.WriteTo(wire, remoteAddr); wErr == nil && h.app.Metrics != nil {
			h.app.Metrics.Counter("rawgo_eloquent_live_query_udp_sent_total").Inc()
		}
	})
	if err != nil {
		return store.LiveQueryDelta{}, err
	}
	h.registerLiveQueryUnsub(keyPrefix+"|"+snap.SubscriptionID, unsub)
	return snap, nil
}

// ============================================================================
// Reactive Blade Components Adapter (rawview + realtime.LiveHub + store.LiveQueryHub)
// ============================================================================

func newStoreLiveQueryAdapter(db *store.DB) realtime.LiveQueryAdapter {
	if db == nil {
		return nil
	}
	return func(ctx context.Context, spec realtime.LiveQuerySpec, onDelta func(ctx context.Context, delta realtime.LiveQueryDelta)) (realtime.LiveQueryDelta, func(), error) {
		if db.LiveQueries() == nil {
			return realtime.LiveQueryDelta{}, nil, errors.New("mvc: store LiveQueryHub is not initialized")
		}
		snap, unsub, err := db.LiveQueries().Subscribe(ctx, toStoreLiveQuerySpec(spec), func(dCtx context.Context, d store.LiveQueryDelta) {
			if onDelta != nil {
				onDelta(dCtx, toRealtimeLiveQueryDelta(d))
			}
		})
		if err != nil {
			return realtime.LiveQueryDelta{}, nil, err
		}
		return toRealtimeLiveQueryDelta(snap), unsub, nil
	}
}

func toStoreLiveQuerySpec(spec realtime.LiveQuerySpec) store.LiveQuerySpec {
	filters := make([]store.LiveQueryFilter, 0, len(spec.Where))
	for _, f := range spec.Where {
		filters = append(filters, store.LiveQueryFilter{
			Column:   f.Column,
			Operator: f.Op,
			Value:    f.Value,
		})
	}
	orderBy := strings.TrimSpace(spec.OrderBy)
	orderDesc := false
	if strings.HasPrefix(orderBy, "-") {
		orderDesc = true
		orderBy = strings.TrimSpace(strings.TrimPrefix(orderBy, "-"))
	} else if upper := strings.ToUpper(orderBy); strings.HasSuffix(upper, " DESC") {
		orderDesc = true
		orderBy = strings.TrimSpace(orderBy[:len(orderBy)-5])
	} else if strings.HasSuffix(upper, " ASC") {
		orderBy = strings.TrimSpace(orderBy[:len(orderBy)-4])
	}
	return store.LiveQuerySpec{
		SubscriptionID: spec.Name,
		Table:          spec.Table,
		Filters:        filters,
		OrderBy:        orderBy,
		OrderDesc:      orderDesc,
		Limit:          spec.Limit,
		Offset:         spec.Offset,
		With:           append([]string(nil), spec.With...),
		WithCount:      append([]string(nil), spec.WithCount...),
		WithTrashed:    spec.WithTrashed,
	}
}

func toRealtimeLiveQueryDelta(d store.LiveQueryDelta) realtime.LiveQueryDelta {
	removed := make([]any, 0, len(d.RemovedIDs))
	for _, id := range d.RemovedIDs {
		removed = append(removed, id)
	}
	return realtime.LiveQueryDelta{
		SubscriptionID: d.SubscriptionID,
		Table:          d.Table,
		Kind:           d.Kind,
		Revision:       d.Revision,
		Total:          d.Total,
		Items:          d.Items,
		Added:          d.Added,
		Updated:        d.Updated,
		RemovedIDs:     removed,
	}
}

// BladeComponentSubscribeRequest configures a multiprotocol Reactive Blade Component subscription
// over WebSocket, TCP (Envelope v1), or UDP (Envelope v1) on the shared unified port.
type BladeComponentSubscribeRequest struct {
	Component string         `json:"component,omitempty"`
	View      string         `json:"view,omitempty"`
	Props     map[string]any `json:"props,omitempty"`
}

// BladeComponentActionRequest dispatches a LiveComponent action (or state mutation) against an
// active multiprotocol Reactive Blade Component subscription.
type BladeComponentActionRequest struct {
	ComponentID string         `json:"component_id"`
	Action      string         `json:"action,omitempty"`
	Params      []any          `json:"params,omitempty"`
	Models      map[string]any `json:"models,omitempty"`
}

func resolveBladeSubscribeTarget(req BladeComponentSubscribeRequest) (string, map[string]any) {
	props := make(map[string]any, len(req.Props)+1)
	for k, v := range req.Props {
		props[k] = v
	}
	name := strings.TrimSpace(req.Component)
	viewName := strings.TrimSpace(req.View)
	if viewName != "" {
		if _, exists := props["view"]; !exists {
			if _, tExists := props["template"]; !tExists {
				props["view"] = viewName
			}
		}
	}
	if name == "" {
		name = "live-query"
	}
	return name, props
}

func (h *MultiprotocolModelEventHub) registerBladeComponentSub(keyPrefix, componentID string, sub *realtime.LiveComponentSubscription) {
	fullKey := keyPrefix + "|" + componentID
	h.mu.Lock()
	if prev, exists := h.bladeComponentSubs[fullKey]; exists && prev != nil {
		prev.Close()
	}
	h.bladeComponentSubs[fullKey] = sub
	h.mu.Unlock()
}

// UnsubscribeBladeComponent closes and removes one or all active Reactive Blade Component subscriptions for keyPrefix.
func (h *MultiprotocolModelEventHub) UnsubscribeBladeComponent(keyPrefix, componentID string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if strings.TrimSpace(componentID) != "" {
		fullKey := keyPrefix + "|" + strings.TrimSpace(componentID)
		if sub, ok := h.bladeComponentSubs[fullKey]; ok {
			if sub != nil {
				sub.Close()
			}
			delete(h.bladeComponentSubs, fullKey)
		}
		return
	}
	prefix := keyPrefix + "|"
	for k, sub := range h.bladeComponentSubs {
		if strings.HasPrefix(k, prefix) {
			if sub != nil {
				sub.Close()
			}
			delete(h.bladeComponentSubs, k)
		}
	}
}

// ActionBladeComponent invokes an action or property update on a subscribed Reactive Blade Component.
func (h *MultiprotocolModelEventHub) ActionBladeComponent(ctx context.Context, keyPrefix string, req BladeComponentActionRequest) (realtime.LivePatchPacket, error) {
	if h == nil {
		return realtime.LivePatchPacket{}, errors.New("mvc: MultiprotocolModelEventHub is nil")
	}
	fullKey := keyPrefix + "|" + strings.TrimSpace(req.ComponentID)
	h.mu.RLock()
	sub := h.bladeComponentSubs[fullKey]
	h.mu.RUnlock()
	if sub == nil {
		return realtime.LivePatchPacket{}, fmt.Errorf("mvc: reactive blade component subscription %q not found", req.ComponentID)
	}
	pkt, _, err := sub.Action(ctx, req.Action, req.Params, req.Models)
	return pkt, err
}

// SubscribeBladeComponentWS mounts and subscribes a Reactive Blade Component over a unified WebSocket connection,
// returning the initial rendered HTML + signed snapshot and streaming subsequent "eloquent.blade.patch" frames
// whenever a committed Eloquent transaction alters any declared LiveQuery result set.
func (h *MultiprotocolModelEventHub) SubscribeBladeComponentWS(ctx context.Context, session *rawunified.WSSession, conn *rawunified.WSConn, req BladeComponentSubscribeRequest) (realtime.LivePatchPacket, error) {
	if h == nil || h.app == nil || h.app.Live == nil {
		return realtime.LivePatchPacket{}, errors.New("mvc: LiveHub is not initialized")
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return realtime.LivePatchPacket{}, err
		}
		ctx = context.WithoutCancel(ctx)
	} else {
		ctx = context.Background()
	}
	peerID := ""
	if session != nil {
		peerID = session.ID()
	} else if conn != nil {
		peerID = conn.RemoteAddr()
	}
	keyPrefix := "ws:" + peerID
	name, props := resolveBladeSubscribeTarget(req)

	initial, sub, err := h.app.Live.SubscribeComponent(ctx, name, props, func(evCtx context.Context, patch realtime.LivePatchPacket) {
		wsEnv, envErr := rawunified.NewWSEventEnvelope("eloquent.blade.patch", patch)
		if envErr != nil {
			return
		}
		var sendErr error
		if session != nil {
			sendErr = session.SendEnvelope(wsEnv)
		} else if conn != nil {
			raw, _ := json.Marshal(patch)
			sendErr = conn.WriteText(evCtx, string(raw))
		}
		if sendErr != nil {
			h.UnsubscribeBladeComponent(keyPrefix, patch.ComponentID)
		} else if h.app.Metrics != nil {
			h.app.Metrics.Counter("rawgo_eloquent_blade_ws_sent_total").Inc()
		}
	})
	if err != nil {
		return realtime.LivePatchPacket{}, err
	}
	h.registerBladeComponentSub(keyPrefix, initial.ComponentID, sub)
	return initial, nil
}

// SubscribeBladeComponentTCP mounts and subscribes a Reactive Blade Component over a unified TCP connection,
// returning the initial rendered HTML + signed snapshot and pushing subsequent MsgServerPush frames
// ("eloquent.blade.patch.<name>") whenever a committed Eloquent transaction alters any declared LiveQuery result set.
func (h *MultiprotocolModelEventHub) SubscribeBladeComponentTCP(ctx context.Context, conn *rawunified.TCPConn, req BladeComponentSubscribeRequest) (realtime.LivePatchPacket, error) {
	if h == nil || h.app == nil || h.app.Live == nil {
		return realtime.LivePatchPacket{}, errors.New("mvc: LiveHub is not initialized")
	}
	if conn == nil {
		return realtime.LivePatchPacket{}, errors.New("mvc: TCP connection is required")
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return realtime.LivePatchPacket{}, err
		}
		ctx = context.WithoutCancel(ctx)
	} else {
		ctx = context.Background()
	}
	keyPrefix := fmt.Sprintf("tcp:%d", conn.ID())
	name, props := resolveBladeSubscribeTarget(req)

	initial, sub, err := h.app.Live.SubscribeComponent(ctx, name, props, func(_ context.Context, patch realtime.LivePatchPacket) {
		raw, mErr := json.Marshal(patch)
		if mErr != nil {
			return
		}
		meta := map[string]string{
			"component_id": patch.ComponentID,
			"component":    patch.Name,
		}
		if sendErr := conn.SendPush("eloquent.blade.patch."+patch.Name, raw, meta); sendErr != nil {
			h.UnsubscribeBladeComponent(keyPrefix, patch.ComponentID)
		} else if h.app.Metrics != nil {
			h.app.Metrics.Counter("rawgo_eloquent_blade_tcp_sent_total").Inc()
		}
	})
	if err != nil {
		return realtime.LivePatchPacket{}, err
	}
	h.registerBladeComponentSub(keyPrefix, initial.ComponentID, sub)
	return initial, nil
}

func compactBladePatchForUDP(patch realtime.LivePatchPacket) (realtime.LivePatchPacket, []byte, error) {
	raw, err := json.Marshal(patch)
	if err != nil || len(raw) <= 3200 {
		return patch, raw, err
	}
	compact := patch
	compact.Snapshot = ""
	compact.State = nil
	if compact.LiveQueryDelta != nil && len(compact.LiveQueryDelta.Items) > 0 {
		deltaCopy := *compact.LiveQueryDelta
		deltaCopy.Items = nil
		compact.LiveQueryDelta = &deltaCopy
	}
	raw, err = json.Marshal(compact)
	return compact, raw, err
}

// SubscribeBladeComponentUDP mounts and subscribes a Reactive Blade Component over a unified UDP endpoint,
// returning the initial rendered HTML + signed snapshot and transmitting subsequent UDPMsgDatagram packets
// ("eloquent.blade.patch.<name>") whenever a committed Eloquent transaction alters any declared LiveQuery result set.
func (h *MultiprotocolModelEventHub) SubscribeBladeComponentUDP(ctx context.Context, pc net.PacketConn, remoteAddr net.Addr, req BladeComponentSubscribeRequest) (realtime.LivePatchPacket, error) {
	if h == nil || h.app == nil || h.app.Live == nil {
		return realtime.LivePatchPacket{}, errors.New("mvc: LiveHub is not initialized")
	}
	if pc == nil || remoteAddr == nil {
		return realtime.LivePatchPacket{}, errors.New("mvc: UDP packetConn and remoteAddr are required")
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return realtime.LivePatchPacket{}, err
		}
		ctx = context.WithoutCancel(ctx)
	} else {
		ctx = context.Background()
	}
	keyPrefix := "udp:" + remoteAddr.String()
	name, props := resolveBladeSubscribeTarget(req)

	initial, sub, err := h.app.Live.SubscribeComponent(ctx, name, props, func(_ context.Context, patch realtime.LivePatchPacket) {
		_, raw, mErr := compactBladePatchForUDP(patch)
		if mErr != nil {
			return
		}
		wire, encErr := rawunified.EncodeUDPEnvelope(&rawunified.UDPEnvelope{
			Version:    1,
			Type:       rawunified.UDPMsgDatagram,
			Flags:      1, // uudp.FlagCompressed
			StatusCode: rawunified.UDPStatusOK,
			Route:      "eloquent.blade.patch." + patch.Name,
			Metadata: map[string]string{
				"component_id": patch.ComponentID,
				"component":    patch.Name,
			},
			Payload: raw,
		})
		if encErr != nil {
			return
		}
		if _, wErr := pc.WriteTo(wire, remoteAddr); wErr == nil && h.app.Metrics != nil {
			h.app.Metrics.Counter("rawgo_eloquent_blade_udp_sent_total").Inc()
		}
	})
	if err != nil {
		return realtime.LivePatchPacket{}, err
	}
	h.registerBladeComponentSub(keyPrefix, initial.ComponentID, sub)
	compactInit, _, _ := compactBladePatchForUDP(initial)
	return compactInit, nil
}

// CursorPaginateSpec executes a declarative store.CursorPaginateSpec against app.DB.LiveQueries().
func (h *MultiprotocolModelEventHub) CursorPaginateSpec(ctx context.Context, spec store.CursorPaginateSpec) (store.CursorPageResult[map[string]any], error) {
	if h == nil || h.app == nil || h.app.DB == nil {
		return store.CursorPageResult[map[string]any]{}, errors.New("mvc: app.DB is not initialized")
	}
	return h.app.DB.LiveQueries().CursorPaginateSpec(ctx, spec)
}

// PluckSpec executes a declarative store.PluckSpec against app.DB.LiveQueries().
func (h *MultiprotocolModelEventHub) PluckSpec(ctx context.Context, spec store.PluckSpec) (any, error) {
	if h == nil || h.app == nil || h.app.DB == nil {
		return nil, errors.New("mvc: app.DB is not initialized")
	}
	return h.app.DB.LiveQueries().PluckSpec(ctx, spec)
}

// StreamQueryWS streams a query's results in bounded chunks over a unified WebSocket connection,
// sending an "eloquent.query.chunk" envelope for each batch and returning the final store.StreamSummary.
func (h *MultiprotocolModelEventHub) StreamQueryWS(ctx context.Context, session *rawunified.WSSession, conn *rawunified.WSConn, spec store.StreamSpec) (store.StreamSummary, error) {
	if h == nil || h.app == nil || h.app.DB == nil {
		return store.StreamSummary{}, errors.New("mvc: app.DB is not initialized")
	}
	return h.app.DB.LiveQueries().StreamSpec(ctx, spec, func(frame store.StreamChunkFrame) error {
		wsEnv, err := rawunified.NewWSEventEnvelope("eloquent.query.chunk", frame)
		if err != nil {
			return err
		}
		var sendErr error
		if session != nil {
			sendErr = session.SendEnvelope(wsEnv)
		} else if conn != nil {
			raw, _ := json.Marshal(frame)
			sendErr = conn.WriteText(ctx, string(raw))
		}
		if sendErr != nil {
			return sendErr
		}
		if h.app.Metrics != nil {
			h.app.Metrics.Counter("rawgo_eloquent_stream_ws_chunks_total").Inc()
		}
		return nil
	})
}

// StreamQueryTCP streams a query's results in bounded chunks over a unified TCP connection,
// pushing a MsgServerPush frame ("eloquent.query.chunk.<table>") for each batch and returning the final store.StreamSummary.
func (h *MultiprotocolModelEventHub) StreamQueryTCP(ctx context.Context, conn *rawunified.TCPConn, spec store.StreamSpec) (store.StreamSummary, error) {
	if h == nil || h.app == nil || h.app.DB == nil {
		return store.StreamSummary{}, errors.New("mvc: app.DB is not initialized")
	}
	if conn == nil {
		return store.StreamSummary{}, errors.New("mvc: TCP connection is required")
	}
	return h.app.DB.LiveQueries().StreamSpec(ctx, spec, func(frame store.StreamChunkFrame) error {
		raw, err := json.Marshal(frame)
		if err != nil {
			return err
		}
		meta := map[string]string{
			"stream_id": frame.StreamID,
			"table":     frame.Table,
			"page":      fmt.Sprint(frame.Page),
		}
		if err := conn.SendPush("eloquent.query.chunk."+frame.Table, raw, meta); err != nil {
			return err
		}
		if h.app.Metrics != nil {
			h.app.Metrics.Counter("rawgo_eloquent_stream_tcp_chunks_total").Inc()
		}
		return nil
	})
}

// StreamQueryUDP streams a query's results in bounded chunks over a unified UDP endpoint,
// transmitting a UDPMsgDatagram ("eloquent.query.chunk.<table>") for each batch and returning the final store.StreamSummary.
func (h *MultiprotocolModelEventHub) StreamQueryUDP(ctx context.Context, pc net.PacketConn, remoteAddr net.Addr, spec store.StreamSpec) (store.StreamSummary, error) {
	if h == nil || h.app == nil || h.app.DB == nil {
		return store.StreamSummary{}, errors.New("mvc: app.DB is not initialized")
	}
	if pc == nil || remoteAddr == nil {
		return store.StreamSummary{}, errors.New("mvc: UDP packetConn and remoteAddr are required")
	}
	return h.app.DB.LiveQueries().StreamSpec(ctx, spec, func(frame store.StreamChunkFrame) error {
		raw, err := json.Marshal(frame)
		if err != nil {
			return err
		}
		wire, err := rawunified.EncodeUDPEnvelope(&rawunified.UDPEnvelope{
			Version:    1,
			Type:       rawunified.UDPMsgDatagram,
			Flags:      1, // uudp.FlagCompressed
			StatusCode: rawunified.UDPStatusOK,
			Route:      "eloquent.query.chunk." + frame.Table,
			Metadata: map[string]string{
				"stream_id": frame.StreamID,
				"table":     frame.Table,
				"page":      fmt.Sprint(frame.Page),
			},
			Payload: raw,
		})
		if err != nil {
			return err
		}
		if _, err := pc.WriteTo(wire, remoteAddr); err != nil {
			return err
		}
		if h.app.Metrics != nil {
			h.app.Metrics.Counter("rawgo_eloquent_stream_udp_chunks_total").Inc()
		}
		return nil
	})
}

// ============================================================================
// Eloquent v2.1: Automatic AfterCommit Search (BM25F) & Vector (HNSW) RAG Sync
// ============================================================================

// SearchableModel may be implemented by an Eloquent struct model to customize how it is
// indexed into app.Search (Okapi BM25F). If not implemented, ObserveSearchable[T] and
// SyncSearchIndex[T] automatically extract fields, facets, and numeric attributes from ToMap(model).
type SearchableModel interface {
	ToSearchDocument() search.Document
}

// ConditionalSearchable may be implemented by an Eloquent struct model to control whether
// a particular record should be indexed (e.g. only when Status == "published").
// When a previously indexed record transitions to ShouldBeSearchable() == false on Update,
// ObserveSearchable[T] and ObserveHybridRAG[T] automatically remove it from app.Search and app.Vectors.
type ConditionalSearchable interface {
	ShouldBeSearchable() bool
}

// HybridRAGDocument describes a unified lexical (BM25F) + semantic (HNSW) document representation
// derived from an Eloquent model T.
type HybridRAGDocument struct {
	ID       string              `json:"id"`
	Title    string              `json:"title"`
	Body     string              `json:"body"`
	Fields   map[string]string   `json:"fields,omitempty"`
	Facets   map[string][]string `json:"facets,omitempty"`
	Numbers  map[string]float64  `json:"numbers,omitempty"`
	Metadata map[string]string   `json:"metadata,omitempty"`
	Vector   []float32           `json:"vector,omitempty"`
}

// HybridRAGModel may be implemented by an Eloquent struct model to customize how it is
// indexed into both app.Search (BM25F) and app.Vectors (HNSW).
type HybridRAGModel interface {
	ToHybridRAGDocument() HybridRAGDocument
}

type searchableConfig[T any] struct {
	preloads    []string
	idPrefix    string
	mapper      func(T) search.Document
	shouldIndex func(T) bool
}

// SearchableOption configures ObserveSearchable[T] and SyncSearchIndex[T].
type SearchableOption[T any] func(*searchableConfig[T])

// WithSearchPreloads specifies Eloquent relationships (e.g. "Tags", "Author") to eager-load
// before converting model T into a search.Document.
func WithSearchPreloads[T any](relations ...string) SearchableOption[T] {
	return func(c *searchableConfig[T]) {
		c.preloads = append(c.preloads, relations...)
	}
}

// WithSearchIDPrefix prepends prefix to the model primary key when indexing/deleting in app.Search.
func WithSearchIDPrefix[T any](prefix string) SearchableOption[T] {
	return func(c *searchableConfig[T]) {
		c.idPrefix = prefix
	}
}

// WithSearchMapper provides a custom mapping function from model T to search.Document.
func WithSearchMapper[T any](fn func(T) search.Document) SearchableOption[T] {
	return func(c *searchableConfig[T]) {
		c.mapper = fn
	}
}

// WithSearchShouldIndex provides a custom predicate controlling whether model T is indexed.
func WithSearchShouldIndex[T any](fn func(T) bool) SearchableOption[T] {
	return func(c *searchableConfig[T]) {
		c.shouldIndex = fn
	}
}

type hybridRAGConfig[T any] struct {
	preloads    []string
	idPrefix    string
	mapper      func(T) HybridRAGDocument
	shouldIndex func(T) bool
}

// HybridRAGOption configures ObserveHybridRAG[T] and SyncHybridRAGIndex[T].
type HybridRAGOption[T any] func(*hybridRAGConfig[T])

// WithRAGPreloads specifies Eloquent relationships (such as polymorphic "Tags") to eager-load
// before converting model T into a HybridRAGDocument.
func WithRAGPreloads[T any](relations ...string) HybridRAGOption[T] {
	return func(c *hybridRAGConfig[T]) {
		c.preloads = append(c.preloads, relations...)
	}
}

// WithRAGIDPrefix prepends prefix to the model primary key when indexing/deleting in app.Search and app.Vectors.
func WithRAGIDPrefix[T any](prefix string) HybridRAGOption[T] {
	return func(c *hybridRAGConfig[T]) {
		c.idPrefix = prefix
	}
}

// WithRAGMapper provides a custom mapping function from model T to HybridRAGDocument.
func WithRAGMapper[T any](fn func(T) HybridRAGDocument) HybridRAGOption[T] {
	return func(c *hybridRAGConfig[T]) {
		c.mapper = fn
	}
}

// WithRAGShouldIndex provides a custom predicate controlling whether model T is indexed in app.Search and app.Vectors.
func WithRAGShouldIndex[T any](fn func(T) bool) HybridRAGOption[T] {
	return func(c *hybridRAGConfig[T]) {
		c.shouldIndex = fn
	}
}

func checkModelShouldIndex[T any](item T, customFn func(T) bool) bool {
	if customFn != nil && !customFn(item) {
		return false
	}
	if cs, ok := any(item).(ConditionalSearchable); ok {
		return cs.ShouldBeSearchable()
	}
	if cs, ok := any(&item).(ConditionalSearchable); ok {
		return cs.ShouldBeSearchable()
	}
	return true
}

func buildDefaultHybridRAGDocument[T any](item T) HybridRAGDocument {
	if hm, ok := any(item).(HybridRAGModel); ok {
		return hm.ToHybridRAGDocument()
	}
	if hm, ok := any(&item).(HybridRAGModel); ok {
		return hm.ToHybridRAGDocument()
	}
	if sm, ok := any(item).(SearchableModel); ok {
		sdoc := sm.ToSearchDocument()
		meta := make(map[string]string, len(sdoc.Facets))
		for k, vals := range sdoc.Facets {
			if len(vals) > 0 {
				meta[k] = strings.Join(vals, ",")
			}
		}
		return HybridRAGDocument{
			ID:       sdoc.ID,
			Title:    sdoc.Fields["title"],
			Body:     sdoc.Fields["body"],
			Fields:   sdoc.Fields,
			Facets:   sdoc.Facets,
			Numbers:  sdoc.Numbers,
			Metadata: meta,
		}
	}
	if sm, ok := any(&item).(SearchableModel); ok {
		sdoc := sm.ToSearchDocument()
		meta := make(map[string]string, len(sdoc.Facets))
		for k, vals := range sdoc.Facets {
			if len(vals) > 0 {
				meta[k] = strings.Join(vals, ",")
			}
		}
		return HybridRAGDocument{
			ID:       sdoc.ID,
			Title:    sdoc.Fields["title"],
			Body:     sdoc.Fields["body"],
			Fields:   sdoc.Fields,
			Facets:   sdoc.Facets,
			Numbers:  sdoc.Numbers,
			Metadata: meta,
		}
	}

	m := store.ToMap(item)
	id := store.PrimaryKeyValue(item)
	if id == "" {
		if rawID, ok := m["id"]; ok && rawID != nil {
			id = strings.TrimSpace(fmt.Sprint(rawID))
		}
	}

	fields := make(map[string]string)
	facets := make(map[string][]string)
	numbers := make(map[string]float64)
	metadata := make(map[string]string)

	var title, body string
	var bodyParts []string

	for k, v := range m {
		if v == nil || k == "id" || strings.HasSuffix(k, "_at") {
			continue
		}
		switch tv := v.(type) {
		case string:
			clean := strings.TrimSpace(tv)
			if clean == "" {
				continue
			}
			fields[k] = clean
			lk := strings.ToLower(k)
			switch lk {
			case "title", "name", "subject", "headline":
				if title == "" {
					title = clean
				}
			case "body", "content", "description", "summary", "text":
				if body == "" {
					body = clean
				} else {
					bodyParts = append(bodyParts, clean)
				}
			case "status", "category", "type", "role", "tenant_id", "author_id", "slug":
				facets[lk] = []string{clean}
				metadata[lk] = clean
			default:
				if len(clean) <= 64 && !strings.Contains(clean, " ") {
					facets[lk] = []string{clean}
					metadata[lk] = clean
				} else {
					bodyParts = append(bodyParts, clean)
				}
			}
		case int:
			numbers[k] = float64(tv)
		case int64:
			numbers[k] = float64(tv)
		case float64:
			numbers[k] = tv
		case []string:
			if len(tv) > 0 {
				facets[strings.ToLower(k)] = tv
				metadata[strings.ToLower(k)] = strings.Join(tv, ",")
				fields[strings.ToLower(k)] = strings.Join(tv, " ")
				bodyParts = append(bodyParts, strings.Join(tv, " "))
			}
		case []map[string]any:
			extractNestedRelationFacets(strings.ToLower(k), tv, fields, facets, metadata, &bodyParts)
		case []any:
			var nestedMaps []map[string]any
			for _, elem := range tv {
				if em, ok := elem.(map[string]any); ok {
					nestedMaps = append(nestedMaps, em)
				}
			}
			if len(nestedMaps) > 0 {
				extractNestedRelationFacets(strings.ToLower(k), nestedMaps, fields, facets, metadata, &bodyParts)
			}
		}
	}

	if body == "" && len(bodyParts) > 0 {
		body = strings.Join(bodyParts, "\n")
	} else if len(bodyParts) > 0 {
		body = body + "\n" + strings.Join(bodyParts, "\n")
	}
	if title != "" {
		fields["title"] = title
		metadata["title"] = title
	}
	if body != "" {
		fields["body"] = body
		metadata["body"] = body
	}

	return HybridRAGDocument{
		ID:       id,
		Title:    title,
		Body:     body,
		Fields:   fields,
		Facets:   facets,
		Numbers:  numbers,
		Metadata: metadata,
	}
}

func extractNestedRelationFacets(
	relKey string,
	items []map[string]any,
	fields map[string]string,
	facets map[string][]string,
	metadata map[string]string,
	bodyParts *[]string,
) {
	var tokens []string
	var textTokens []string
	for _, item := range items {
		if slug, ok := item["slug"].(string); ok && strings.TrimSpace(slug) != "" {
			tokens = append(tokens, strings.TrimSpace(slug))
		} else if name, ok := item["name"].(string); ok && strings.TrimSpace(name) != "" {
			tokens = append(tokens, strings.TrimSpace(name))
		} else if id, ok := item["id"].(string); ok && strings.TrimSpace(id) != "" {
			tokens = append(tokens, strings.TrimSpace(id))
		}
		if name, ok := item["name"].(string); ok && strings.TrimSpace(name) != "" {
			textTokens = append(textTokens, strings.TrimSpace(name))
		}
		if title, ok := item["title"].(string); ok && strings.TrimSpace(title) != "" {
			textTokens = append(textTokens, strings.TrimSpace(title))
		}
	}
	if len(tokens) > 0 {
		facets[relKey] = tokens
		metadata[relKey] = strings.Join(tokens, ",")
	}
	if len(textTokens) > 0 {
		joined := strings.Join(textTokens, " ")
		fields[relKey] = joined
		*bodyParts = append(*bodyParts, joined)
	}
}

func toSearchDocFromRAGDoc(doc HybridRAGDocument) search.Document {
	fields := make(map[string]string, len(doc.Fields)+2)
	for k, v := range doc.Fields {
		fields[k] = v
	}
	if doc.Title != "" && fields["title"] == "" {
		fields["title"] = doc.Title
	}
	if doc.Body != "" && fields["body"] == "" {
		fields["body"] = doc.Body
	}
	facets := make(map[string][]string, len(doc.Facets)+len(doc.Metadata))
	for k, v := range doc.Facets {
		facets[k] = v
	}
	for k, v := range doc.Metadata {
		if k == "title" || k == "body" || strings.TrimSpace(v) == "" {
			continue
		}
		if _, exists := facets[k]; !exists {
			if strings.Contains(v, ",") {
				facets[k] = strings.Split(v, ",")
			} else {
				facets[k] = []string{v}
			}
		}
	}
	return search.Document{
		ID:      doc.ID,
		Fields:  fields,
		Facets:  facets,
		Numbers: doc.Numbers,
	}
}

func indexSingleSearchModel[T any](ctx context.Context, app *App, item T, cfg searchableConfig[T]) error {
	if app == nil || app.Search == nil {
		return nil
	}
	var doc search.Document
	if cfg.mapper != nil {
		doc = cfg.mapper(item)
	} else if sm, ok := any(item).(SearchableModel); ok {
		doc = sm.ToSearchDocument()
	} else if sm, ok := any(&item).(SearchableModel); ok {
		doc = sm.ToSearchDocument()
	} else {
		doc = toSearchDocFromRAGDoc(buildDefaultHybridRAGDocument(item))
	}
	if doc.ID == "" {
		doc.ID = store.PrimaryKeyValue(item)
	}
	if cfg.idPrefix != "" && !strings.HasPrefix(doc.ID, cfg.idPrefix) {
		doc.ID = cfg.idPrefix + doc.ID
	}
	if doc.ID == "" {
		return nil
	}
	if !checkModelShouldIndex(item, cfg.shouldIndex) {
		_ = app.Search.Delete(ctx, doc.ID)
		return nil
	}
	if rlsTenant := store.ModelTenantID(item); rlsTenant != "" {
		if doc.Facets == nil {
			doc.Facets = make(map[string][]string, 2)
		}
		doc.Facets["tenant_id"] = []string{rlsTenant}
		doc.Facets["rls_tenant_id"] = []string{rlsTenant}
	}
	if err := app.Search.Index(ctx, doc); err != nil {
		return err
	}
	if app.Metrics != nil {
		app.Metrics.Counter("rawgo_eloquent_search_synced_total").Inc()
	}
	return nil
}

func indexSingleHybridRAGModel[T any](ctx context.Context, app *App, item T, cfg hybridRAGConfig[T]) error {
	if app == nil {
		return nil
	}
	var doc HybridRAGDocument
	if cfg.mapper != nil {
		doc = cfg.mapper(item)
	} else {
		doc = buildDefaultHybridRAGDocument(item)
	}
	if doc.ID == "" {
		doc.ID = store.PrimaryKeyValue(item)
	}
	if cfg.idPrefix != "" && !strings.HasPrefix(doc.ID, cfg.idPrefix) {
		doc.ID = cfg.idPrefix + doc.ID
	}
	if doc.ID == "" {
		return nil
	}
	if !checkModelShouldIndex(item, cfg.shouldIndex) {
		if app.Search != nil {
			_ = app.Search.Delete(ctx, doc.ID)
		}
		if app.Vectors != nil {
			_ = app.Vectors.Delete(doc.ID)
		}
		return nil
	}
	rlsTenant := store.ModelTenantID(item)
	if rlsTenant != "" {
		if doc.Facets == nil {
			doc.Facets = make(map[string][]string, 2)
		}
		doc.Facets["tenant_id"] = []string{rlsTenant}
		doc.Facets["rls_tenant_id"] = []string{rlsTenant}
		if doc.Metadata == nil {
			doc.Metadata = make(map[string]string, 2)
		}
		doc.Metadata["tenant_id"] = rlsTenant
		doc.Metadata["rls_tenant_id"] = rlsTenant
	}

	sdoc := toSearchDocFromRAGDoc(doc)
	if app.Search != nil {
		if err := app.Search.Index(ctx, sdoc); err != nil {
			return err
		}
	}

	if app.Vectors != nil {
		vec := doc.Vector
		if len(vec) == 0 && app.AI != nil {
			embedInput := strings.TrimSpace(doc.Title + "\n" + doc.Body)
			if len(doc.Fields) > 0 {
				if tagText, ok := doc.Fields["tags"]; ok && tagText != "" && !strings.Contains(embedInput, tagText) {
					embedInput = strings.TrimSpace(embedInput + "\n" + tagText)
				}
			}
			if embedInput == "" {
				embedInput = doc.ID
			}
			if embRes, err := app.AI.Embed(ctx, &ai.EmbedRequest{Inputs: []string{embedInput}}); err == nil && len(embRes.Embeddings) > 0 && len(embRes.Embeddings[0]) > 0 {
				vec = float64SliceToFloat32(embRes.Embeddings[0])
			}
		}
		if len(vec) > 0 {
			meta := make(map[string]string, len(doc.Metadata)+len(doc.Facets)+2)
			for k, vals := range doc.Facets {
				if len(vals) > 0 {
					meta[k] = strings.Join(vals, ",")
				}
			}
			for k, v := range doc.Metadata {
				meta[k] = v
			}
			if doc.Title != "" {
				meta["title"] = doc.Title
			}
			if doc.Body != "" {
				meta["body"] = doc.Body
			}
			if err := app.Vectors.Upsert(vector.Record{
				ID:       doc.ID,
				Vector:   vec,
				Metadata: meta,
			}); err != nil {
				return err
			}
		}
	}

	if app.Metrics != nil {
		app.Metrics.Counter("rawgo_eloquent_rag_synced_total").Inc()
	}
	return nil
}

// ObserveSearchable registers an AfterCommit observer on app.DB.ModelEvents() for model T
// that automatically keeps app.Search (Okapi BM25F) synchronized whenever a record of T is
// created, updated, restored, deleted, force-deleted, or has a pivot/morph_to_many relation mutated.
// Because it subscribes to app.DB.ModelEvents(), rolled-back transactions never pollute app.Search.
// Returns an unsubscribe function.
func ObserveSearchable[T any](app *App, opts ...SearchableOption[T]) func() {
	if app == nil || app.DB == nil {
		return func() {}
	}
	var cfg searchableConfig[T]
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	store.RegisterModel[T](app.DB)
	table := store.TableNameOf[T]()
	if table == "" {
		return func() {}
	}

	return app.DB.ModelEvents().Subscribe("eloquent."+table+".*", func(ctx context.Context, ev store.ModelEvent) {
		if !ev.Committed || strings.TrimSpace(ev.ModelID) == "" {
			return
		}
		docID := cfg.idPrefix + ev.ModelID
		switch ev.Stage {
		case "deleted", "force_deleted":
			if app.Search != nil {
				_ = app.Search.Delete(ctx, docID)
			}
		case "created", "updated", "restored":
			mq := Model[T](app).WithoutEvents()
			if ev.TenantID != "" {
				mq = mq.ForTenant(ev.TenantID)
			} else {
				mq = mq.WithoutRLS()
			}
			if len(cfg.preloads) > 0 {
				mq = mq.With(cfg.preloads...)
			}
			item, err := mq.Find(ctx, ev.ModelID)
			if err != nil {
				if app.Search != nil {
					_ = app.Search.Delete(ctx, docID)
				}
				return
			}
			_ = indexSingleSearchModel(ctx, app, item, cfg)
		}
	})
}

// ObserveHybridRAG registers an AfterCommit observer on app.DB.ModelEvents() for model T
// that automatically keeps both app.Search (Okapi BM25F) and app.Vectors (HNSW embeddings)
// synchronized whenever a record of T is created, updated, restored, deleted, force-deleted,
// or has a BelongsToMany / MorphToMany / MorphedByMany pivot relation mutated.
// Because it subscribes to app.DB.ModelEvents(), rolled-back transactions never pollute the RAG indices.
// Returns an unsubscribe function.
func ObserveHybridRAG[T any](app *App, opts ...HybridRAGOption[T]) func() {
	if app == nil || app.DB == nil {
		return func() {}
	}
	var cfg hybridRAGConfig[T]
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	store.RegisterModel[T](app.DB)
	table := store.TableNameOf[T]()
	if table == "" {
		return func() {}
	}

	return app.DB.ModelEvents().Subscribe("eloquent."+table+".*", func(ctx context.Context, ev store.ModelEvent) {
		if !ev.Committed || strings.TrimSpace(ev.ModelID) == "" {
			return
		}
		docID := cfg.idPrefix + ev.ModelID
		switch ev.Stage {
		case "deleted", "force_deleted":
			if app.Search != nil {
				_ = app.Search.Delete(ctx, docID)
			}
			if app.Vectors != nil {
				_ = app.Vectors.Delete(docID)
			}
		case "created", "updated", "restored":
			mq := Model[T](app).WithoutEvents()
			if ev.TenantID != "" {
				mq = mq.ForTenant(ev.TenantID)
			} else {
				mq = mq.WithoutRLS()
			}
			if len(cfg.preloads) > 0 {
				mq = mq.With(cfg.preloads...)
			}
			item, err := mq.Find(ctx, ev.ModelID)
			if err != nil {
				if app.Search != nil {
					_ = app.Search.Delete(ctx, docID)
				}
				if app.Vectors != nil {
					_ = app.Vectors.Delete(docID)
				}
				return
			}
			_ = indexSingleHybridRAGModel(ctx, app, item, cfg)
		}
	})
}

// SyncSearchIndex batch-indexes all existing records of model T in app.DB into app.Search (BM25F)
// using mutation-safe keyset batches (ChunkById). Returns the number of indexed records.
func SyncSearchIndex[T any](ctx context.Context, app *App, opts ...SearchableOption[T]) (int, error) {
	if app == nil || app.DB == nil {
		return 0, errors.New("mvc: app.DB is not initialized")
	}
	var cfg searchableConfig[T]
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	mq := Model[T](app).WithoutEvents()
	if store.CurrentTenantID(ctx) == "" {
		mq = mq.WithoutRLS()
	}
	if len(cfg.preloads) > 0 {
		mq = mq.With(cfg.preloads...)
	}
	indexed := 0
	err := mq.ChunkById(ctx, 100, func(batch []T, _ int) error {
		for _, item := range batch {
			if err := indexSingleSearchModel(ctx, app, item, cfg); err != nil {
				return err
			}
			if checkModelShouldIndex(item, cfg.shouldIndex) {
				indexed++
			}
		}
		return nil
	})
	return indexed, err
}

// SyncHybridRAGIndex batch-indexes all existing records of model T in app.DB into both
// app.Search (BM25F) and app.Vectors (HNSW) using mutation-safe keyset batches (ChunkById).
func SyncHybridRAGIndex[T any](ctx context.Context, app *App, opts ...HybridRAGOption[T]) (int, error) {
	if app == nil || app.DB == nil {
		return 0, errors.New("mvc: app.DB is not initialized")
	}
	var cfg hybridRAGConfig[T]
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	mq := Model[T](app).WithoutEvents()
	if store.CurrentTenantID(ctx) == "" {
		mq = mq.WithoutRLS()
	}
	if len(cfg.preloads) > 0 {
		mq = mq.With(cfg.preloads...)
	}
	indexed := 0
	err := mq.ChunkById(ctx, 100, func(batch []T, _ int) error {
		for _, item := range batch {
			if err := indexSingleHybridRAGModel(ctx, app, item, cfg); err != nil {
				return err
			}
			if checkModelShouldIndex(item, cfg.shouldIndex) {
				indexed++
			}
		}
		return nil
	})
	return indexed, err
}

// HybridRAGSearchSpec defines a multiprotocol Hybrid RAG search request over WS, TCP, or UDP.
type HybridRAGSearchSpec struct {
	TenantID       string              `json:"tenant_id,omitempty"`
	Query          string              `json:"query"`
	TopK           int                 `json:"top_k,omitempty"`
	TermFilters    map[string][]string `json:"term_filters,omitempty"`
	MetadataFilter map[string]string   `json:"metadata_filter,omitempty"`
}

// SearchHybridRAGSpec executes a HybridRAGSearchSpec (BM25F + HNSW RRF + AI synthesis) against h.app.
func (h *MultiprotocolModelEventHub) SearchHybridRAGSpec(ctx context.Context, spec HybridRAGSearchSpec) (HybridRAGResponse, error) {
	if h == nil || h.app == nil {
		return HybridRAGResponse{}, errors.New("mvc: app is not initialized")
	}
	if strings.TrimSpace(spec.TenantID) != "" {
		if cur := store.CurrentTenantID(ctx); cur != "" && cur != strings.TrimSpace(spec.TenantID) && !store.IsRLSBypassed(ctx) {
			return HybridRAGResponse{}, store.ErrCrossTenantAccess
		}
		ctx = store.WithTenant(ctx, spec.TenantID)
	}
	return h.app.HybridSearchRAGFiltered(ctx, spec.Query, spec.TopK, spec.TermFilters, spec.MetadataFilter)
}

// ============================================================================
// Time-Travel Queries, Transaction Diff Inspection, Audit Replay & PITR
// ============================================================================

// ErrHistoricalSnapshotNotFound indicates that the requested historical TxID or timestamp
// is not available in the retained MVCC history.
var ErrHistoricalSnapshotNotFound = store.ErrHistoricalSnapshotNotFound

// ErrTimeTravelReadOnly indicates that a write operation was attempted on a time-travel query.
var ErrTimeTravelReadOnly = store.ErrTimeTravelReadOnly

// ModelHistory returns the chronological MVCC version history of record id for model T on app.DB.
func ModelHistory[T any](ctx context.Context, app *App, id string) ([]store.ModelVersion[T], error) {
	return Model[T](app).History(ctx, id)
}

// InspectTxDiff returns the MVCC audit entry and row/column diffs for a specific committed TxID.
func InspectTxDiff(app *App, txID uint64) (store.TxAuditEntry, error) {
	if app == nil || app.DB == nil {
		return store.TxAuditEntry{}, errors.New("mvc: app.DB is not initialized")
	}
	return app.DB.InspectTxDiff(txID)
}

// DiffBetweenTx computes the net record-level and column-level diffs across all tables between fromTxID and toTxID.
func DiffBetweenTx(app *App, fromTxID, toTxID uint64) ([]store.RecordDiff, error) {
	if app == nil || app.DB == nil {
		return nil, errors.New("mvc: app.DB is not initialized")
	}
	return app.DB.DiffBetweenTx(fromTxID, toTxID)
}

// TxHistory returns retained MVCC transaction audit entries with TxID > sinceTxID in chronological order.
func TxHistory(app *App, sinceTxID uint64, limit int) []store.TxAuditEntry {
	if app == nil || app.DB == nil {
		return nil
	}
	return app.DB.TxHistory(sinceTxID, limit)
}

// ReplayAuditLog replays retained MVCC audit entries in chronological order in [fromTxID, toTxID].
func ReplayAuditLog(ctx context.Context, app *App, fromTxID, toTxID uint64, fn func(entry store.TxAuditEntry) error) (int, error) {
	if app == nil || app.DB == nil {
		return 0, errors.New("mvc: app.DB is not initialized")
	}
	return app.DB.ReplayAuditLog(ctx, fromTxID, toTxID, fn)
}

// RecoverToTx performs an atomic Point-in-Time Recovery (PITR) of app.DB to targetTxID,
// committing the restored state as a new durable WAL transaction and broadcasting reactive ModelEvents.
func RecoverToTx(ctx context.Context, app *App, targetTxID uint64) (uint64, error) {
	if app == nil || app.DB == nil {
		return 0, errors.New("mvc: app.DB is not initialized")
	}
	return app.DB.RecoverToTx(ctx, targetTxID)
}

// RecoverToTime performs an atomic Point-in-Time Recovery (PITR) of app.DB to the latest transaction
// committed at or before targetTime.
func RecoverToTime(ctx context.Context, app *App, targetTime time.Time) (uint64, error) {
	if app == nil || app.DB == nil {
		return 0, errors.New("mvc: app.DB is not initialized")
	}
	return app.DB.RecoverToTime(ctx, targetTime)
}

// TxDiffRequest describes a multiprotocol transaction diff inspection request (single TxID or range [FromTxID, ToTxID]).
type TxDiffRequest struct {
	TxID     uint64 `json:"tx_id,omitempty"`
	FromTxID uint64 `json:"from_tx_id,omitempty"`
	ToTxID   uint64 `json:"to_tx_id,omitempty"`
}

// PITRRecoverRequest describes a multiprotocol Point-in-Time Recovery request by target TxID or RFC3339 timestamp.
type PITRRecoverRequest struct {
	TargetTxID uint64 `json:"target_tx_id,omitempty"`
	TargetTime string `json:"target_time,omitempty"`
}

// TimeTravelQuerySpec evaluates a declarative store.LiveQuerySpec (including AsOfTx or AsOfTime, With eager loads,
// WithCount, Where/Filters, OrderBy, Limit, Offset, and WithTrashed) against app.DB.LiveQueries().
func (h *MultiprotocolModelEventHub) TimeTravelQuerySpec(ctx context.Context, spec store.LiveQuerySpec) ([]map[string]any, error) {
	if h == nil || h.app == nil || h.app.DB == nil {
		return nil, errors.New("mvc: app.DB is not initialized")
	}
	return h.app.DB.LiveQueries().QuerySpec(ctx, spec)
}

// InspectDiffSpec evaluates a TxDiffRequest (either a single transaction audit diff or a net diff between two transactions).
func (h *MultiprotocolModelEventHub) InspectDiffSpec(req TxDiffRequest) (map[string]any, error) {
	if h == nil || h.app == nil || h.app.DB == nil {
		return nil, errors.New("mvc: app.DB is not initialized")
	}
	if req.FromTxID > 0 || req.ToTxID > 0 {
		toTx := req.ToTxID
		if toTx == 0 {
			toTx = h.app.DB.LastTxID()
		}
		diffs, err := h.app.DB.DiffBetweenTx(req.FromTxID, toTx)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"mode":       "range",
			"from_tx_id": req.FromTxID,
			"to_tx_id":   toTx,
			"count":      len(diffs),
			"diffs":      diffs,
		}, nil
	}
	entry, err := h.app.DB.InspectTxDiff(req.TxID)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"mode":         "single",
		"tx_id":        entry.TxID,
		"committed_at": entry.CommittedAt,
		"dirty_tables": entry.DirtyTables,
		"count":        len(entry.Diffs),
		"diffs":        entry.Diffs,
		"entry":        entry,
	}, nil
}

// RecoverPointInTime executes Point-in-Time Recovery on app.DB by TargetTxID or TargetTime (RFC3339/RFC3339Nano).
func (h *MultiprotocolModelEventHub) RecoverPointInTime(ctx context.Context, req PITRRecoverRequest) (uint64, uint64, error) {
	if h == nil || h.app == nil || h.app.DB == nil {
		return 0, 0, errors.New("mvc: app.DB is not initialized")
	}
	resolvedTargetTx := req.TargetTxID
	if resolvedTargetTx == 0 && strings.TrimSpace(req.TargetTime) != "" {
		tsStr := strings.TrimSpace(req.TargetTime)
		parsedTS, err := time.Parse(time.RFC3339Nano, tsStr)
		if err != nil {
			parsedTS, err = time.Parse(time.RFC3339, tsStr)
		}
		if err != nil {
			return 0, 0, fmt.Errorf("mvc: invalid target_time %q: %w", tsStr, err)
		}
		txAtTime, err := h.app.DB.ResolveTxAtTime(parsedTS)
		if err != nil {
			return 0, 0, err
		}
		resolvedTargetTx = txAtTime
	}
	if resolvedTargetTx == 0 {
		return 0, 0, errors.New("mvc: target_tx_id or target_time is required for Point-in-Time Recovery")
	}
	newTxID, err := h.app.DB.RecoverToTx(ctx, resolvedTargetTx)
	if err != nil {
		return 0, resolvedTargetTx, err
	}
	return newTxID, resolvedTargetTx, nil
}





