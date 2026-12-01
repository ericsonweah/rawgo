package mvc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ericsonweah/rawgo/primitives/event"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/store"
	"github.com/ericsonweah/rawgo/primitives/stream"
	rawunified "github.com/ericsonweah/rawgo/primitives/unified"
)

// StreamManager integrates primitives/stream (Kafka/JetStream-style partitioned append-only commit log,
// consumer group cooperative sticky rebalancing, transactional idempotent producers, durable CRC32C WAL, and DLQ routing)
// with store.DB and multiprotocol HTTP/WS/TCP/UDP streaming.
type StreamManager struct {
	mu      sync.RWMutex
	app     *App
	Broker  *stream.Broker
	DataDir string
}

func (app *App) configureStreamIntegration(opts Options) error {
	ctx := context.Background()
	if app.DB != nil {
		_ = app.DB.EnsureStreamTables(ctx)
	}
	brokerOpts := stream.BrokerOptions{
		DefaultPartitions:   4,
		MaxDeliveryAttempts: 3,
		SyncPolicy:          stream.SyncGroupCommit,
	}
	persistentWAL := opts.EnablePersistentStreams || strings.EqualFold(app.Config.String("STREAM_PERSISTENT", ""), "true")
	var streamDir string
	if persistentWAL && strings.TrimSpace(app.DataDir) != "" {
		streamDir = filepath.Join(app.DataDir, "streams")
		brokerOpts.DataDir = streamDir
	}
	broker, err := stream.OpenBroker(brokerOpts)
	if err != nil {
		return err
	}
	_, _ = broker.CreateTopic("events", 4)

	mgr := &StreamManager{
		app:     app,
		Broker:  broker,
		DataDir: streamDir,
	}
	broker.OnAppend(func(rec stream.Record) {
		mgr.persistRecord(context.Background(), rec)
		mgr.broadcastLive("stream.published", map[string]any{
			"topic":     rec.Topic,
			"partition": rec.Partition,
			"offset":    rec.Offset,
			"key":       rec.Key,
		})
	})

	app.Streams = mgr
	app.registerStreamRoutes()
	return nil
}

// Close flushes durable stream WAL state and releases single-writer directory locks.
func (m *StreamManager) Close() error {
	if m == nil || m.Broker == nil {
		return nil
	}
	return m.Broker.Close()
}

// CreateTopic creates a partitioned commit-log topic.
func (m *StreamManager) CreateTopic(name string, numPartitions int) (*stream.Topic, error) {
	return m.Broker.CreateTopic(name, numPartitions)
}

// RegisterProducerEpoch registers or bumps the fencing epoch for an idempotent/transactional producer.
func (m *StreamManager) RegisterProducerEpoch(producerID string, epoch uint64) error {
	return m.Broker.RegisterProducerEpoch(producerID, epoch)
}

// BeginTransaction starts an atomic multi-partition stream transaction.
func (m *StreamManager) BeginTransaction(txID, producerID string, epoch uint64) error {
	return m.Broker.BeginTransaction(txID, producerID, epoch)
}

// Publish appends a record to a partitioned topic, persists to store.DB (when non-transactional via OnAppend),
// and broadcasts live stream events over /ws/live.
func (m *StreamManager) Publish(ctx context.Context, req stream.PublishRequest) (stream.PublishAck, error) {
	return m.Broker.PublishContext(ctx, req)
}

// PublishBatch appends multiple records in a single atomic binary WAL group-commit transition.
func (m *StreamManager) PublishBatch(ctx context.Context, reqs []stream.PublishRequest) ([]stream.PublishAck, error) {
	return m.Broker.PublishBatchContext(ctx, reqs)
}

// CommitTransaction atomically commits all staged records in txID, persists them to store.DB,
// and broadcasts a transaction commit event.
func (m *StreamManager) CommitTransaction(ctx context.Context, txID string) error {
	return m.CommitTransactionWithOffsets(ctx, txID, "", 0, nil)
}

// CommitTransactionWithOffsets atomically commits all staged records in txID along with consumer group offsets.
func (m *StreamManager) CommitTransactionWithOffsets(ctx context.Context, txID, groupID string, generationID uint64, offsets map[int]int64) error {
	if err := m.Broker.CommitTransactionWithOffsets(txID, groupID, generationID, offsets); err != nil {
		return err
	}
	if groupID != "" && m.app != nil && m.app.DB != nil {
		st, ok := m.Broker.GroupState(groupID)
		topic := ""
		if ok {
			topic = st.Topic
		}
		for part, off := range offsets {
			_ = m.app.DB.SaveStreamConsumerOffset(ctx, store.StreamConsumerOffsetRecord{
				GroupID:      groupID,
				Topic:        topic,
				Partition:    part,
				GenerationID: generationID,
				NextOffset:   off,
				UpdatedAt:    time.Now().UTC(),
			})
		}
	}
	m.broadcastLive("stream.tx_committed", map[string]any{
		"tx_id": txID,
		"group": groupID,
	})
	return nil
}

// AbortTransaction discards staged records in txID.
func (m *StreamManager) AbortTransaction(txID string) error {
	return m.Broker.AbortTransaction(txID)
}

// JoinGroup joins a consumer group and triggers cooperative sticky partition assignment.
func (m *StreamManager) JoinGroup(groupID, topic, memberID string) (stream.ConsumerGroupState, error) {
	snap, err := m.Broker.JoinGroup(groupID, topic, memberID)
	if err != nil {
		return stream.ConsumerGroupState{}, err
	}
	m.broadcastLive("stream.rebalanced", snap)
	return snap, nil
}

// LeaveGroup removes a member from a consumer group and rebalances partitions.
func (m *StreamManager) LeaveGroup(groupID, memberID string) (stream.ConsumerGroupState, error) {
	snap, err := m.Broker.LeaveGroup(groupID, memberID)
	if err != nil {
		return stream.ConsumerGroupState{}, err
	}
	m.broadcastLive("stream.rebalanced", snap)
	return snap, nil
}

// Poll fetches uncommitted records from partitions assigned to memberID.
func (m *StreamManager) Poll(groupID, memberID string, maxRecords int) ([]stream.Record, error) {
	return m.Broker.Poll(groupID, memberID, maxRecords, stream.IsolationReadCommitted)
}

// CommitOffset commits the next offset to read for (groupID, partition) in Broker and store.DB.
func (m *StreamManager) CommitOffset(ctx context.Context, groupID, memberID string, generationID uint64, partition int, nextOffset int64) error {
	if err := m.Broker.CommitOffset(groupID, memberID, generationID, partition, nextOffset); err != nil {
		return err
	}
	if m.app != nil && m.app.DB != nil {
		st, _ := m.Broker.GroupState(groupID)
		_ = m.app.DB.SaveStreamConsumerOffset(ctx, store.StreamConsumerOffsetRecord{
			GroupID:      groupID,
			Topic:        st.Topic,
			Partition:    partition,
			GenerationID: st.GenerationID,
			MemberID:     memberID,
			NextOffset:   nextOffset,
			UpdatedAt:    time.Now().UTC(),
		})
	}
	return nil
}

// NackRecord records a delivery failure and routes the message to the DLQ topic once MaxDeliveryAttempts is reached.
func (m *StreamManager) NackRecord(ctx context.Context, groupID, memberID string, partition int, offset int64, reason string) (bool, *stream.Record, error) {
	routed, dlqRec, err := m.Broker.NackRecord(groupID, memberID, partition, offset, reason)
	if err != nil {
		return false, nil, err
	}
	if routed && dlqRec != nil {
		m.persistRecord(ctx, *dlqRec)
		m.broadcastLive("stream.dlq", dlqRec)
	}
	return routed, dlqRec, nil
}

// ReplayDeadLetter replays a dead-letter record back to its original topic.
func (m *StreamManager) ReplayDeadLetter(ctx context.Context, topic string, dlqOffset int64) (stream.PublishAck, error) {
	return m.Broker.ReplayDeadLetter(topic, dlqOffset)
}

func (m *StreamManager) persistRecord(ctx context.Context, rec stream.Record) {
	if m.app == nil || m.app.DB == nil {
		return
	}
	_ = m.app.DB.AppendStreamRecord(ctx, store.StreamLogRecord{
		Topic:          rec.Topic,
		Partition:      rec.Partition,
		Offset:         rec.Offset,
		Key:            rec.Key,
		ValueJSON:      append([]byte(nil), rec.Value...),
		Headers:        rec.Headers,
		ProducerID:     rec.ProducerID,
		ProducerEpoch:  rec.ProducerEpoch,
		SequenceNumber: rec.SequenceNumber,
		TransactionID:  rec.TransactionID,
		TxStatus:       string(rec.TxStatus),
		CreatedAt:      rec.Timestamp,
	})
}

func (m *StreamManager) broadcastLive(eventName string, payload any) {
	if m.app == nil {
		return
	}
	ctx := context.Background()
	if m.app.Events != nil {
		_ = m.app.Events.Publish(ctx, event.Event{
			Name:    eventName,
			Payload: payload,
		})
	}
	m.app.PublishLiveEnvelope(ctx, "streams", eventName, "streams", payload)
}

func (app *App) registerStreamRoutes() {
	if app == nil || app.Router == nil || app.Streams == nil {
		return
	}
	decodeStreamJSON := func(w http.ResponseWriter, r *http.Request, dst any) bool {
		reader := http.MaxBytesReader(w, r.Body, 1<<20)
		defer func() { _ = reader.Close() }()
		raw, err := io.ReadAll(reader)
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				_ = rawhttp.JSON(w, http.StatusRequestEntityTooLarge, map[string]any{"ok": false, "error": "request body exceeds 1 MiB limit"})
				return false
			}
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return false
		}
		if err := json.Unmarshal(raw, dst); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return false
		}
		return true
	}
	mapStreamHTTPStatus := func(err error) int {
		switch {
		case errors.Is(err, stream.ErrRecordTooLarge):
			return http.StatusRequestEntityTooLarge
		case errors.Is(err, stream.ErrPartitionFull), errors.Is(err, stream.ErrTooManyTransactions):
			return http.StatusTooManyRequests
		case errors.Is(err, stream.ErrFencedProducerEpoch), errors.Is(err, stream.ErrIllegalGeneration), errors.Is(err, stream.ErrNotPartitionOwner):
			return http.StatusConflict
		case errors.Is(err, stream.ErrBrokerClosed), errors.Is(err, stream.ErrStorageSync):
			return http.StatusServiceUnavailable
		default:
			return http.StatusConflict
		}
	}
	statusHandler := func(w http.ResponseWriter, r *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"stats":    app.Streams.Broker.Stats(),
			"topics":   app.Streams.Broker.Topics(),
			"data_dir": app.Streams.DataDir,
		})
	}
	topicHandler := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Name          string `json:"name"`
			NumPartitions int    `json:"num_partitions"`
		}
		if !decodeStreamJSON(w, r, &req) {
			return
		}
		if _, err := app.Streams.CreateTopic(req.Name, req.NumPartitions); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "topic": req.Name})
	}
	publishHandler := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Topic          string            `json:"topic"`
			Partition      *int              `json:"partition,omitempty"`
			Key            string            `json:"key"`
			Value          string            `json:"value"`
			Headers        map[string]string `json:"headers,omitempty"`
			ProducerID     string            `json:"producer_id,omitempty"`
			ProducerEpoch  uint64            `json:"producer_epoch,omitempty"`
			SequenceNumber uint64            `json:"sequence_number,omitempty"`
			TransactionID  string            `json:"transaction_id,omitempty"`
		}
		if !decodeStreamJSON(w, r, &req) {
			return
		}
		ack, err := app.Streams.Publish(r.Context(), stream.PublishRequest{
			Topic:          req.Topic,
			Partition:      req.Partition,
			Key:            req.Key,
			Value:          []byte(req.Value),
			Headers:        req.Headers,
			ProducerID:     req.ProducerID,
			ProducerEpoch:  req.ProducerEpoch,
			SequenceNumber: req.SequenceNumber,
			TransactionID:  req.TransactionID,
		})
		if err != nil {
			_ = rawhttp.JSON(w, mapStreamHTTPStatus(err), map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "ack": ack})
	}
	joinHandler := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			GroupID  string `json:"group_id"`
			Topic    string `json:"topic"`
			MemberID string `json:"member_id"`
		}
		if !decodeStreamJSON(w, r, &req) {
			return
		}
		snap, err := app.Streams.JoinGroup(req.GroupID, req.Topic, req.MemberID)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "group": snap})
	}
	pollHandler := func(w http.ResponseWriter, r *http.Request) {
		groupID := r.URL.Query().Get("group_id")
		memberID := r.URL.Query().Get("member_id")
		var waitDur time.Duration
		if ms, err := strconv.ParseInt(strings.TrimSpace(r.URL.Query().Get("max_wait_ms")), 10, 64); err == nil && ms > 0 {
			if ms > 15000 {
				ms = 15000
			}
			waitDur = time.Duration(ms) * time.Millisecond
		}
		recs, err := app.Streams.Broker.PollContext(r.Context(), groupID, memberID, 50, waitDur, stream.IsolationReadCommitted)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "records": recs, "count": len(recs)})
	}
	commitHandler := func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			GroupID      string `json:"group_id"`
			MemberID     string `json:"member_id"`
			GenerationID uint64 `json:"generation_id"`
			Partition    int    `json:"partition"`
			NextOffset   int64  `json:"next_offset"`
		}
		if !decodeStreamJSON(w, r, &req) {
			return
		}
		if err := app.Streams.CommitOffset(r.Context(), req.GroupID, req.MemberID, req.GenerationID, req.Partition, req.NextOffset); err != nil {
			_ = rawhttp.JSON(w, mapStreamHTTPStatus(err), map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true})
	}

	for _, prefix := range []string{"/_rawgo/streams", "/api/streams"} {
		app.Router.Get(prefix+"/status", statusHandler)
		app.Router.Post(prefix+"/topics", topicHandler)
		app.Router.Post(prefix+"/publish", publishHandler)
		app.Router.Post(prefix+"/groups/join", joinHandler)
		app.Router.Get(prefix+"/poll", pollHandler)
		app.Router.Post(prefix+"/commit", commitHandler)
	}

	if app.UnifiedServer != nil {
		app.UnifiedServer.WS().On("stream.status", func(c *rawunified.WSContext) error {
			return c.Reply(200, map[string]any{"ok": true})
		})
		app.UnifiedServer.TCP().Route("STREAM.STATUS", func(c *rawunified.TCPContext) error {
			return c.ReplyJSON(200, map[string]any{"ok": true})
		})
		app.UnifiedServer.UDP().Route("STREAM.STATUS", func(c *rawunified.UDPContext) error {
			c.MarkPeerVerified()
			return c.ReplyJSON(rawunified.UDPStatusOK, map[string]any{"ok": true})
		})
	}
}
