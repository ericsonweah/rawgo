package stream

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	// ErrTopicNotFound indicates the requested topic does not exist.
	ErrTopicNotFound = errors.New("stream: topic not found")
	// ErrPartitionOutOfRange indicates a partition ID is invalid for the topic.
	ErrPartitionOutOfRange = errors.New("stream: partition out of range")
	// ErrFencedProducerEpoch indicates a producer attempted to write with a stale epoch.
	ErrFencedProducerEpoch = errors.New("stream: producer epoch fenced")
	// ErrTransactionNotFound indicates an unknown or already finalized transaction ID.
	ErrTransactionNotFound = errors.New("stream: transaction not found or not active")
	// ErrIllegalGeneration indicates a consumer group offset commit used a stale GenerationID.
	ErrIllegalGeneration = errors.New("stream: illegal consumer group generation")
	// ErrNotPartitionOwner indicates a consumer member attempted to poll/commit a partition not assigned to it.
	ErrNotPartitionOwner = errors.New("stream: member is not assigned to partition")
	// ErrBrokerClosed indicates an operation was attempted after Broker.Close.
	ErrBrokerClosed = errors.New("stream: broker is closed")
	// ErrRecordTooLarge indicates a publish request exceeded BrokerOptions.MaxRecordBytes.
	ErrRecordTooLarge = errors.New("stream: record exceeds max_record_bytes")
	// ErrPartitionFull indicates a partition reached MaxPartitionRecords or MaxPartitionBytes under OverflowReject.
	ErrPartitionFull = errors.New("stream: partition capacity exceeded")
	// ErrTooManyTransactions indicates active in-flight transactions reached BrokerOptions.MaxActiveTransactions.
	ErrTooManyTransactions = errors.New("stream: max active transactions exceeded")
)

// IsolationLevel controls whether consumers observe uncommitted/aborted transactional records.
type IsolationLevel string

const (
	IsolationReadUncommitted IsolationLevel = "read_uncommitted"
	IsolationReadCommitted   IsolationLevel = "read_committed"
)

// TxStatus represents the lifecycle state of a transactional producer batch.
type TxStatus string

const (
	TxStatusNone      TxStatus = ""
	TxStatusInFlight  TxStatus = "in_flight"
	TxStatusCommitted TxStatus = "committed"
	TxStatusAborted   TxStatus = "aborted"
)

// OverflowPolicy governs partition admission when MaxPartitionRecords or MaxPartitionBytes is reached.
type OverflowPolicy string

const (
	// OverflowReject rejects writes with ErrPartitionFull, applying explicit backpressure to producers.
	OverflowReject OverflowPolicy = "reject"
	// OverflowDropOldest evicts the oldest retained records from the partition head and advances BaseOffset.
	OverflowDropOldest OverflowPolicy = "drop_oldest"
)

// Record represents an immutable message appended to a topic partition log.
type Record struct {
	Topic          string            `json:"topic"`
	Partition      int               `json:"partition"`
	Offset         int64             `json:"offset"`
	Key            string            `json:"key,omitempty"`
	Value          []byte            `json:"value"`
	Headers        map[string]string `json:"headers,omitempty"`
	Timestamp      time.Time         `json:"timestamp"`
	ProducerID     string            `json:"producer_id,omitempty"`
	ProducerEpoch  uint64            `json:"producer_epoch,omitempty"`
	SequenceNumber uint64            `json:"sequence_number,omitempty"`
	TransactionID  string            `json:"transaction_id,omitempty"`
	TxStatus       TxStatus          `json:"tx_status,omitempty"`
}

// PublishRequest defines a message to be published to a topic.
type PublishRequest struct {
	Topic          string            `json:"topic"`
	Partition      *int              `json:"partition,omitempty"`
	Key            string            `json:"key,omitempty"`
	Value          []byte            `json:"value"`
	Headers        map[string]string `json:"headers,omitempty"`
	ProducerID     string            `json:"producer_id,omitempty"`
	ProducerEpoch  uint64            `json:"producer_epoch,omitempty"`
	SequenceNumber uint64            `json:"sequence_number,omitempty"`
	TransactionID  string            `json:"transaction_id,omitempty"`
}

// PublishAck reports the assigned partition and offset of a published record.
type PublishAck struct {
	Topic         string `json:"topic"`
	Partition     int    `json:"partition"`
	Offset        int64  `json:"offset"`
	Deduplicated  bool   `json:"deduplicated"`
	TransactionID string `json:"transaction_id,omitempty"`
}

type producerState struct {
	epoch     uint64
	seenSeq   map[uint64]PublishAck
	seqRing   []uint64
	ringHead  int
	ringCount int
}

func (ps *producerState) resetEpoch(epoch uint64) {
	ps.epoch = epoch
	ps.seenSeq = nil
	ps.seqRing = nil
	ps.ringHead = 0
	ps.ringCount = 0
}

func (ps *producerState) recordSeq(seq uint64, ack PublishAck, maxWindow int) bool {
	if seq == 0 {
		return false
	}
	if maxWindow <= 0 {
		maxWindow = 1024
	}
	if ps.seenSeq == nil {
		ps.seenSeq = make(map[uint64]PublishAck)
	}
	if _, exists := ps.seenSeq[seq]; exists {
		ps.seenSeq[seq] = ack
		return false
	}
	evicted := false
	if ps.ringCount >= maxWindow {
		if len(ps.seqRing) == maxWindow {
			oldSeq := ps.seqRing[ps.ringHead]
			delete(ps.seenSeq, oldSeq)
			ps.seqRing[ps.ringHead] = seq
			ps.ringHead = (ps.ringHead + 1) % maxWindow
			ps.seenSeq[seq] = ack
			return true
		}
	}
	if len(ps.seqRing) < maxWindow {
		ps.seqRing = append(ps.seqRing, seq)
		ps.ringCount++
	} else {
		idx := (ps.ringHead + ps.ringCount) % maxWindow
		ps.seqRing[idx] = seq
		ps.ringCount++
	}
	ps.seenSeq[seq] = ack
	return evicted
}

func (ps *producerState) orderedSeqs() []snapshotSeqAck {
	if ps.ringCount == 0 || len(ps.seqRing) == 0 {
		return nil
	}
	out := make([]snapshotSeqAck, 0, ps.ringCount)
	capLen := len(ps.seqRing)
	for i := 0; i < ps.ringCount; i++ {
		seq := ps.seqRing[(ps.ringHead+i)%capLen]
		if ack, ok := ps.seenSeq[seq]; ok {
			out = append(out, snapshotSeqAck{Seq: seq, Ack: ack})
		}
	}
	return out
}

type txPendingRef struct {
	topic     string
	partition int
	offset    int64
}

type activeTransaction struct {
	txID       string
	producerID string
	epoch      uint64
	status     TxStatus
	records    []txPendingRef
	startedAt  time.Time
}

// Partition is an append-only ordered log within a Topic.
type Partition struct {
	ID         int
	BaseOffset int64
	NextOffset int64
	Bytes      int64
	sparse     bool
	records    []Record
}

func recordPayloadBytes(key string, value []byte, headers map[string]string) int {
	n := len(key) + len(value)
	for k, v := range headers {
		n += len(k) + len(v)
	}
	return n
}

func (p *Partition) refreshBounds() {
	if len(p.records) == 0 {
		p.BaseOffset = p.NextOffset
		p.Bytes = 0
		p.sparse = false
		return
	}
	p.BaseOffset = p.records[0].Offset
	lastOff := p.records[len(p.records)-1].Offset
	if lastOff+1 > p.NextOffset {
		p.NextOffset = lastOff + 1
	}
	p.sparse = (lastOff - p.BaseOffset) != int64(len(p.records)-1)
	var b int64
	for i := range p.records {
		b += int64(recordPayloadBytes(p.records[i].Key, p.records[i].Value, p.records[i].Headers))
	}
	p.Bytes = b
}

func (p *Partition) indexOfOffset(offset int64) (int, bool) {
	if len(p.records) == 0 || offset < p.BaseOffset || offset >= p.NextOffset {
		return -1, false
	}
	if !p.sparse {
		idx := int(offset - p.BaseOffset)
		if idx >= 0 && idx < len(p.records) && p.records[idx].Offset == offset {
			return idx, true
		}
	}
	idx := sort.Search(len(p.records), func(i int) bool {
		return p.records[i].Offset >= offset
	})
	if idx < len(p.records) && p.records[idx].Offset == offset {
		return idx, true
	}
	return -1, false
}

func (p *Partition) firstIndexAtOrAfter(startOffset int64) int {
	if len(p.records) == 0 || startOffset <= p.BaseOffset {
		return 0
	}
	if startOffset >= p.NextOffset {
		return len(p.records)
	}
	if !p.sparse {
		idx := int(startOffset - p.BaseOffset)
		if idx < 0 {
			return 0
		}
		if idx > len(p.records) {
			return len(p.records)
		}
		return idx
	}
	return sort.Search(len(p.records), func(i int) bool {
		return p.records[i].Offset >= startOffset
	})
}

func (p *Partition) dropHeadRecords(count int) {
	if count <= 0 || len(p.records) == 0 {
		return
	}
	if count >= len(p.records) {
		clear(p.records)
		p.records = p.records[:0]
		p.BaseOffset = p.NextOffset
		p.Bytes = 0
		p.sparse = false
		return
	}
	var removedBytes int64
	for i := 0; i < count; i++ {
		removedBytes += int64(recordPayloadBytes(p.records[i].Key, p.records[i].Value, p.records[i].Headers))
		p.records[i] = Record{}
	}
	p.records = p.records[count:]
	p.Bytes -= removedBytes
	if p.Bytes < 0 {
		p.Bytes = 0
	}
	p.BaseOffset = p.records[0].Offset
	lastOff := p.records[len(p.records)-1].Offset
	p.sparse = (lastOff - p.BaseOffset) != int64(len(p.records)-1)
}

// Topic is a named stream divided into N ordered Partitions.
type Topic struct {
	Name       string
	Partitions []*Partition
	rrCounter  atomic.Uint64
}

// ConsumerGroupState describes the current generation, members, Assignments, and committed offsets of a ConsumerGroup.
type ConsumerGroupState struct {
	GroupID          string           `json:"group_id"`
	Topic            string           `json:"topic"`
	GenerationID     uint64           `json:"generation_id"`
	Members          []string         `json:"members"`
	Assignments      map[string][]int `json:"assignments"`
	PartitionOwners  map[int]string   `json:"partition_owners"`
	CommittedOffsets map[int]int64    `json:"committed_offsets"`
	UpdatedAt        time.Time        `json:"updated_at"`
}

type consumerGroup struct {
	groupID          string
	topic            string
	generationID     uint64
	members          map[string]time.Time
	assignments      map[string][]int
	partitionOwners  map[int]string
	committedOffsets map[int]int64
	deliveryAttempts map[string]int // "part:offset" -> attempts
	updatedAt        time.Time
}

// BrokerOptions configures the distributed Pub/Sub commit-log broker.
type BrokerOptions struct {
	DefaultPartitions         int            `json:"default_partitions"`
	MaxDeliveryAttempts       int            `json:"max_delivery_attempts"`
	DataDir                   string         `json:"data_dir,omitempty"`
	SyncPolicy                SyncPolicy     `json:"sync_policy,omitempty"`
	MaxPublishBatchSize       int            `json:"max_publish_batch_size,omitempty"`
	DisablePublishBatching    bool           `json:"disable_publish_batching,omitempty"`
	MaxRecordBytes            int            `json:"max_record_bytes,omitempty"`
	MaxPartitionRecords       int            `json:"max_partition_records,omitempty"`
	MaxPartitionBytes         int64          `json:"max_partition_bytes,omitempty"`
	OverflowPolicy            OverflowPolicy `json:"overflow_policy,omitempty"`
	MaxProducerSequenceWindow int            `json:"max_producer_sequence_window,omitempty"`
	MaxActiveTransactions     int            `json:"max_active_transactions,omitempty"`
	TransactionTimeout        time.Duration  `json:"transaction_timeout,omitempty"`
}

func (o BrokerOptions) withDefaults() BrokerOptions {
	if o.DefaultPartitions <= 0 {
		o.DefaultPartitions = 4
	}
	if o.MaxDeliveryAttempts <= 0 {
		o.MaxDeliveryAttempts = 3
	}
	if o.SyncPolicy == "" {
		o.SyncPolicy = SyncAlways
	}
	if o.MaxPublishBatchSize <= 0 {
		o.MaxPublishBatchSize = 64
	}
	if o.MaxRecordBytes <= 0 {
		o.MaxRecordBytes = 4 << 20
	}
	if o.OverflowPolicy == "" {
		o.OverflowPolicy = OverflowReject
	}
	if o.MaxProducerSequenceWindow <= 0 {
		o.MaxProducerSequenceWindow = 1024
	}
	if o.MaxActiveTransactions <= 0 {
		o.MaxActiveTransactions = 4096
	}
	if o.TransactionTimeout <= 0 {
		o.TransactionTimeout = 5 * time.Minute
	}
	return o
}

type publishTicket struct {
	ctx  context.Context
	req  PublishRequest
	ack  PublishAck
	err  error
	done chan struct{}
}

// BrokerStats reports operational telemetry, backpressure counters, and durable WAL status.
type BrokerStats struct {
	Topics                   int            `json:"topics"`
	ConsumerGroups           int            `json:"consumer_groups"`
	Producers                int            `json:"producers"`
	ActiveTransactions       int            `json:"active_transactions"`
	PublishedTotal           int64          `json:"published_total"`
	DeduplicatedTotal        int64          `json:"deduplicated_total"`
	RejectedRecordsTotal     int64          `json:"rejected_records_total"`
	DroppedOldestTotal       int64          `json:"dropped_oldest_total"`
	EvictedProducerSeqsTotal int64          `json:"evicted_producer_seqs_total"`
	ExpiredTransactionsTotal int64          `json:"expired_transactions_total"`
	DLQRoutedTotal           int64          `json:"dlq_routed_total"`
	Durable                  bool           `json:"durable"`
	WAL                      StreamWALStats `json:"wal"`
}

// Broker coordinates partitioned commit logs, idempotent/transactional producers,
// cooperative sticky consumer groups, retention/compaction, and dead-letter routing.
type Broker struct {
	mu                        sync.RWMutex
	opts                      BrokerOptions
	closed                    bool
	wal                       *streamWAL
	topics                    map[string]*Topic
	producers                 map[string]*producerState
	transactions              map[string]*activeTransaction
	groups                    map[string]*consumerGroup
	notifyCh                  chan struct{}
	onAppend                  func(Record)
	lastRecoveredAbortedTxIDs []string

	pubBatchMu       sync.Mutex
	pubFlushRunning  bool
	pendingPublishes []*publishTicket

	publishedTotal           atomic.Int64
	deduplicatedTotal        atomic.Int64
	rejectedRecordsTotal     atomic.Int64
	droppedOldestTotal       atomic.Int64
	evictedProducerSeqsTotal atomic.Int64
	expiredTransactionsTotal atomic.Int64
	dlqRoutedTotal           atomic.Int64
}

func newInMemoryBroker(cfg BrokerOptions) *Broker {
	return &Broker{
		opts:         cfg,
		topics:       make(map[string]*Topic),
		producers:    make(map[string]*producerState),
		transactions: make(map[string]*activeTransaction),
		groups:       make(map[string]*consumerGroup),
		notifyCh:     make(chan struct{}),
	}
}

// OpenBroker opens or creates a stream Broker, replaying durable WAL/snapshot state when opts.DataDir is non-empty.
func OpenBroker(opts ...BrokerOptions) (*Broker, error) {
	var cfg BrokerOptions
	if len(opts) > 0 {
		cfg = opts[0]
	}
	cfg = cfg.withDefaults()
	b := newInMemoryBroker(cfg)
	if strings.TrimSpace(cfg.DataDir) == "" {
		return b, nil
	}

	wal, err := openStreamWAL(cfg.DataDir, cfg.SyncPolicy, false)
	if err != nil {
		return nil, err
	}
	if _, err := wal.loadIntoBroker(b); err != nil {
		_ = wal.close()
		return nil, err
	}
	b.wal = wal
	return b, nil
}

// NewBroker creates a new stream Broker. For file-backed DataDir error handling, prefer OpenBroker.
func NewBroker(opts ...BrokerOptions) *Broker {
	var cfg BrokerOptions
	if len(opts) > 0 {
		cfg = opts[0]
	}
	cfg = cfg.withDefaults()
	if strings.TrimSpace(cfg.DataDir) != "" {
		if b, err := OpenBroker(cfg); err == nil {
			return b
		}
	}
	return newInMemoryBroker(cfg)
}

func (b *Broker) signalWaitersLocked() {
	close(b.notifyCh)
	b.notifyCh = make(chan struct{})
}

// Close flushes durable WAL state, wakes any blocked PollContext callers, and releases single-writer directory locks.
func (b *Broker) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	b.signalWaitersLocked()
	wal := b.wal
	b.mu.Unlock()

	if wal != nil {
		return wal.close()
	}
	return nil
}

// Sync flushes any buffered WAL frames to stable storage when SyncBatch is used.
func (b *Broker) Sync() error {
	b.mu.RLock()
	if b.closed {
		b.mu.RUnlock()
		return ErrBrokerClosed
	}
	wal := b.wal
	b.mu.RUnlock()
	if wal == nil {
		return nil
	}
	return wal.sync()
}

// CompactWAL writes an atomic CRC32C-verified snapshot.json of current broker state and truncates stream.wal.
func (b *Broker) CompactWAL() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return ErrBrokerClosed
	}
	if b.wal == nil {
		return nil
	}
	snap := b.captureSnapshotLocked()
	return b.wal.saveSnapshotAndCompact(snap)
}

// Stats returns a point-in-time snapshot of broker metrics, capacity counters, and WAL health.
func (b *Broker) Stats() BrokerStats {
	b.mu.RLock()
	defer b.mu.RUnlock()

	activeTx := 0
	for _, tx := range b.transactions {
		if tx.status == TxStatusInFlight {
			activeTx++
		}
	}
	var walStats StreamWALStats
	durable := false
	if b.wal != nil {
		durable = true
		walStats = b.wal.stats()
	}
	return BrokerStats{
		Topics:                   len(b.topics),
		ConsumerGroups:           len(b.groups),
		Producers:                len(b.producers),
		ActiveTransactions:       activeTx,
		PublishedTotal:           b.publishedTotal.Load(),
		DeduplicatedTotal:        b.deduplicatedTotal.Load(),
		RejectedRecordsTotal:     b.rejectedRecordsTotal.Load(),
		DroppedOldestTotal:       b.droppedOldestTotal.Load(),
		EvictedProducerSeqsTotal: b.evictedProducerSeqsTotal.Load(),
		ExpiredTransactionsTotal: b.expiredTransactionsTotal.Load(),
		DLQRoutedTotal:           b.dlqRoutedTotal.Load(),
		Durable:                  durable,
		WAL:                      walStats,
	}
}

// Topics returns summaries of all existing topics and partition offset bounds.
func (b *Broker) Topics() []TopicSummary {
	b.mu.RLock()
	defer b.mu.RUnlock()
	names := make([]string, 0, len(b.topics))
	for name := range b.topics {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]TopicSummary, 0, len(names))
	for _, name := range names {
		out = append(out, summarizeTopicLocked(b.topics[name]))
	}
	return out
}

// OnAppend registers a callback invoked whenever a record is appended (or committed for transactional records).
func (b *Broker) OnAppend(fn func(Record)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.onAppend = fn
}

// CreateTopic creates a partitioned topic if it does not already exist.
func (b *Broker) CreateTopic(name string, numPartitions int) (*Topic, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, errors.New("stream: topic name is required")
	}
	if numPartitions <= 0 {
		numPartitions = b.opts.DefaultPartitions
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, ErrBrokerClosed
	}
	if existing, ok := b.topics[name]; ok {
		return existing, nil
	}
	if b.wal != nil {
		if err := b.wal.appendEvent(walKindCreateTopic, walCreateTopicPayload{
			Name:          name,
			NumPartitions: numPartitions,
		}); err != nil {
			return nil, err
		}
	}
	return b.ensureTopicLocked(name, numPartitions), nil
}

func (b *Broker) ensureTopicLocked(name string, numPartitions int) *Topic {
	if t, ok := b.topics[name]; ok {
		return t
	}
	if numPartitions <= 0 {
		numPartitions = b.opts.DefaultPartitions
	}
	parts := make([]*Partition, numPartitions)
	for i := 0; i < numPartitions; i++ {
		parts[i] = &Partition{ID: i}
	}
	t := &Topic{
		Name:       name,
		Partitions: parts,
	}
	b.topics[name] = t
	return t
}

// RegisterProducerEpoch registers or bumps the monotonic epoch for an idempotent/transactional producer,
// fencing any older producer instances with the same producerID.
func (b *Broker) RegisterProducerEpoch(producerID string, epoch uint64) error {
	producerID = strings.TrimSpace(producerID)
	if producerID == "" {
		return errors.New("stream: producer_id is required")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return ErrBrokerClosed
	}

	ps, ok := b.producers[producerID]
	if ok && epoch < ps.epoch {
		return ErrFencedProducerEpoch
	}
	if b.wal != nil && (!ok || epoch > ps.epoch) {
		if err := b.wal.appendEvent(walKindRegisterProducer, walRegisterProducerPayload{
			ProducerID: producerID,
			Epoch:      epoch,
		}); err != nil {
			return err
		}
	}
	if !ok {
		b.producers[producerID] = &producerState{epoch: epoch}
		return nil
	}
	if epoch > ps.epoch {
		ps.resetEpoch(epoch)
	}
	return nil
}

// ExpireStaleTransactions aborts active transactions whose age exceeds BrokerOptions.TransactionTimeout.
func (b *Broker) ExpireStaleTransactions(now time.Time) int {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return 0
	}
	return b.expireStaleTransactionsLocked(now)
}

func (b *Broker) expireStaleTransactionsLocked(now time.Time) int {
	if b.opts.TransactionTimeout <= 0 || len(b.transactions) == 0 {
		return 0
	}
	var staleIDs []string
	for txID, tx := range b.transactions {
		if tx.status == TxStatusInFlight && now.Sub(tx.startedAt) > b.opts.TransactionTimeout {
			staleIDs = append(staleIDs, txID)
		}
	}
	sort.Strings(staleIDs)
	expired := 0
	for _, txID := range staleIDs {
		if b.wal != nil {
			if err := b.wal.appendEvent(walKindAbortTx, walAbortTxPayload{TxID: txID}); err != nil {
				continue
			}
		}
		b.abortTransactionInMemLocked(txID)
		b.expiredTransactionsTotal.Add(1)
		expired++
	}
	if expired > 0 {
		b.signalWaitersLocked()
	}
	return expired
}

// BeginTransaction starts an atomic multi-partition transaction.
func (b *Broker) BeginTransaction(txID, producerID string, epoch uint64) error {
	txID = strings.TrimSpace(txID)
	producerID = strings.TrimSpace(producerID)
	if txID == "" || producerID == "" {
		return errors.New("stream: transaction_id and producer_id are required")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return ErrBrokerClosed
	}

	now := time.Now().UTC()
	b.expireStaleTransactionsLocked(now)

	if ps, ok := b.producers[producerID]; ok && epoch < ps.epoch {
		return ErrFencedProducerEpoch
	}

	activeCount := 0
	for id, tx := range b.transactions {
		if id != txID && tx.status == TxStatusInFlight {
			activeCount++
		}
	}
	if b.opts.MaxActiveTransactions > 0 && activeCount >= b.opts.MaxActiveTransactions {
		return ErrTooManyTransactions
	}

	if b.wal != nil {
		if err := b.wal.appendEvent(walKindBeginTx, walBeginTxPayload{
			TxID:       txID,
			ProducerID: producerID,
			Epoch:      epoch,
			StartedAt:  now,
		}); err != nil {
			return err
		}
	}

	if ps, ok := b.producers[producerID]; ok {
		if epoch > ps.epoch {
			ps.resetEpoch(epoch)
		}
	} else {
		b.producers[producerID] = &producerState{epoch: epoch}
	}

	b.transactions[txID] = &activeTransaction{
		txID:       txID,
		producerID: producerID,
		epoch:      epoch,
		status:     TxStatusInFlight,
		startedAt:  now,
	}
	return nil
}

// PublishContext appends a record while honoring context cancellation before committing the write.
func (b *Broker) PublishContext(ctx context.Context, req PublishRequest) (PublishAck, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return PublishAck{}, err
	}
	return b.publishInternal(ctx, req)
}

// Publish appends a record to a topic partition with idempotent deduplication, admission limits, and optional transaction staging.
// On durable brokers using SyncAlways or SyncGroupCommit, concurrent Publish callers automatically coalesce into a single
// batched binary WAL write + fsync before visibility or acknowledgement unless DisablePublishBatching is set.
func (b *Broker) Publish(req PublishRequest) (PublishAck, error) {
	return b.publishInternal(context.Background(), req)
}

// PublishBatch appends multiple PublishRequests in a single atomic lock + binary WAL write + fsync transition.
func (b *Broker) PublishBatch(reqs []PublishRequest) ([]PublishAck, error) {
	return b.PublishBatchContext(context.Background(), reqs)
}

// PublishBatchContext appends multiple PublishRequests while honoring context cancellation before committing.
func (b *Broker) PublishBatchContext(ctx context.Context, reqs []PublishRequest) ([]PublishAck, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(reqs) == 0 {
		return nil, nil
	}
	tickets := make([]*publishTicket, len(reqs))
	for i := range reqs {
		tickets[i] = &publishTicket{
			ctx: ctx,
			req: reqs[i],
		}
	}
	b.executePublishWave(tickets)
	acks := make([]PublishAck, len(reqs))
	var firstErr error
	for i, t := range tickets {
		acks[i] = t.ack
		if t.err != nil && firstErr == nil {
			firstErr = t.err
		}
	}
	return acks, firstErr
}

func fnvPartition(key string, numPartitions int) int {
	var h uint32 = 2166136261
	for i := 0; i < len(key); i++ {
		h ^= uint32(key[i])
		h *= 16777619
	}
	return int(h) % numPartitions
}

func (b *Broker) publishInternal(ctx context.Context, req PublishRequest) (PublishAck, error) {
	topicName := strings.TrimSpace(req.Topic)
	if topicName == "" {
		return PublishAck{}, errors.New("stream: topic is required")
	}
	recBytes := recordPayloadBytes(req.Key, req.Value, req.Headers)
	if b.opts.MaxRecordBytes > 0 && recBytes > b.opts.MaxRecordBytes {
		b.rejectedRecordsTotal.Add(1)
		return PublishAck{}, ErrRecordTooLarge
	}

	// Fast path when volatile, batch-unsynced, or batching explicitly disabled.
	if b.wal == nil || !b.opts.SyncPolicy.requiresSyncPerWrite() || b.opts.DisablePublishBatching || b.opts.MaxPublishBatchSize <= 1 {
		single := publishTicket{ctx: ctx, req: req}
		var arr [1]*publishTicket
		arr[0] = &single
		b.executePublishWave(arr[:])
		return single.ack, single.err
	}

	maxBatch := b.opts.MaxPublishBatchSize
	b.pubBatchMu.Lock()
	if !b.pubFlushRunning {
		b.pubFlushRunning = true
		followers := b.popPendingPublishesLocked(maxBatch - 1)
		b.pubBatchMu.Unlock()

		self := publishTicket{ctx: ctx, req: req}
		var wave []*publishTicket
		if len(followers) == 0 {
			var arr [1]*publishTicket
			arr[0] = &self
			wave = arr[:]
		} else {
			wave = make([]*publishTicket, 0, 1+len(followers))
			wave = append(wave, &self)
			wave = append(wave, followers...)
		}

		b.executePublishWave(wave)
		for _, f := range followers {
			close(f.done)
		}

		b.drainPublishWaves(maxBatch)
		return self.ack, self.err
	}

	ticket := &publishTicket{
		ctx:  ctx,
		req:  req,
		done: make(chan struct{}),
	}
	b.pendingPublishes = append(b.pendingPublishes, ticket)
	b.pubBatchMu.Unlock()

	select {
	case <-ticket.done:
		return ticket.ack, ticket.err
	case <-ctx.Done():
		b.pubBatchMu.Lock()
		removed := false
		for i, cand := range b.pendingPublishes {
			if cand == ticket {
				copy(b.pendingPublishes[i:], b.pendingPublishes[i+1:])
				b.pendingPublishes[len(b.pendingPublishes)-1] = nil
				b.pendingPublishes = b.pendingPublishes[:len(b.pendingPublishes)-1]
				removed = true
				break
			}
		}
		b.pubBatchMu.Unlock()
		if removed {
			return PublishAck{}, ctx.Err()
		}
		<-ticket.done
		return ticket.ack, ticket.err
	}
}

func (b *Broker) popPendingPublishesLocked(limit int) []*publishTicket {
	if limit <= 0 || len(b.pendingPublishes) == 0 {
		return nil
	}
	var out []*publishTicket
	readIdx := 0
	for readIdx < len(b.pendingPublishes) && len(out) < limit {
		t := b.pendingPublishes[readIdx]
		b.pendingPublishes[readIdx] = nil
		readIdx++
		if t.ctx != nil {
			if cErr := t.ctx.Err(); cErr != nil {
				t.err = cErr
				close(t.done)
				continue
			}
		}
		out = append(out, t)
	}
	if readIdx >= len(b.pendingPublishes) {
		b.pendingPublishes = b.pendingPublishes[:0]
	} else {
		rem := len(b.pendingPublishes) - readIdx
		copy(b.pendingPublishes[:rem], b.pendingPublishes[readIdx:])
		for k := rem; k < len(b.pendingPublishes); k++ {
			b.pendingPublishes[k] = nil
		}
		b.pendingPublishes = b.pendingPublishes[:rem]
	}
	return out
}

func (b *Broker) drainPublishWaves(maxBatch int) {
	for {
		b.pubBatchMu.Lock()
		wave := b.popPendingPublishesLocked(maxBatch)
		if len(wave) == 0 {
			if len(b.pendingPublishes) == 0 {
				b.pubFlushRunning = false
				b.pubBatchMu.Unlock()
				return
			}
			b.pubBatchMu.Unlock()
			continue
		}
		b.pubBatchMu.Unlock()

		b.executePublishWave(wave)
		for _, t := range wave {
			close(t.done)
		}
	}
}

type stagedPartitionState struct {
	headIdx    int
	recCount   int
	bytes      int64
	nextOffset int64
	pending    []Record
}

type stagedPublishOp struct {
	ticket     *publishTicket
	topicName  string
	newTopic   bool
	numParts   int
	partIdx    int
	dropCount  int
	recBytes   int
	rec        Record
	ack        PublishAck
	activeTx   *activeTransaction
}

func (b *Broker) executePublishWave(wave []*publishTicket) {
	if len(wave) == 0 {
		return
	}
	_ = fnv.New32a

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		for _, t := range wave {
			t.err = ErrBrokerClosed
		}
		return
	}

	nowUTC := time.Now().UTC()

	// Fast single-item path avoids staging maps completely.
	if len(wave) == 1 {
		t := wave[0]
		if t.ctx != nil {
			if cErr := t.ctx.Err(); cErr != nil {
				b.mu.Unlock()
				t.err = cErr
				return
			}
		}
		req := t.req
		topicName := strings.TrimSpace(req.Topic)
		if topicName == "" {
			b.mu.Unlock()
			t.err = errors.New("stream: topic is required")
			return
		}
		recBytes := recordPayloadBytes(req.Key, req.Value, req.Headers)
		if b.opts.MaxRecordBytes > 0 && recBytes > b.opts.MaxRecordBytes {
			b.mu.Unlock()
			b.rejectedRecordsTotal.Add(1)
			t.err = ErrRecordTooLarge
			return
		}

		_, topicExisted := b.topics[topicName]
		numParts := b.opts.DefaultPartitions
		var top *Topic
		if topicExisted {
			top = b.topics[topicName]
			numParts = len(top.Partitions)
		}

		var existingPS *producerState
		if req.ProducerID != "" {
			if ps, ok := b.producers[req.ProducerID]; ok {
				if req.ProducerEpoch < ps.epoch {
					b.mu.Unlock()
					t.err = ErrFencedProducerEpoch
					return
				}
				if req.ProducerEpoch == ps.epoch && req.SequenceNumber > 0 && ps.seenSeq != nil {
					if prevAck, dup := ps.seenSeq[req.SequenceNumber]; dup {
						b.mu.Unlock()
						b.deduplicatedTotal.Add(1)
						prevAck.Deduplicated = true
						t.ack = prevAck
						return
					}
				}
				existingPS = ps
			}
		}

		txStatus := TxStatusNone
		var activeTx *activeTransaction
		if req.TransactionID != "" {
			tx, ok := b.transactions[req.TransactionID]
			if !ok || tx.status != TxStatusInFlight {
				b.mu.Unlock()
				t.err = ErrTransactionNotFound
				return
			}
			if req.ProducerID != "" && tx.producerID != req.ProducerID {
				b.mu.Unlock()
				t.err = ErrFencedProducerEpoch
				return
			}
			activeTx = tx
			txStatus = TxStatusInFlight
		}

		partIdx := 0
		if req.Partition != nil {
			partIdx = *req.Partition
			if partIdx < 0 || partIdx >= numParts {
				b.mu.Unlock()
				t.err = ErrPartitionOutOfRange
				return
			}
		} else if req.Key != "" {
			partIdx = fnvPartition(req.Key, numParts)
		} else if top != nil {
			partIdx = int(top.rrCounter.Add(1)-1) % numParts
		}

		var part *Partition
		var curCount int
		var curBytes int64
		var offset int64
		if top != nil {
			part = top.Partitions[partIdx]
			curCount = len(part.records)
			curBytes = part.Bytes
			offset = part.NextOffset
		}

		if b.opts.MaxPartitionBytes > 0 && int64(recBytes) > b.opts.MaxPartitionBytes {
			b.mu.Unlock()
			b.rejectedRecordsTotal.Add(1)
			t.err = ErrPartitionFull
			return
		}
		dropCount := 0
		if b.opts.MaxPartitionRecords > 0 && curCount >= b.opts.MaxPartitionRecords {
			dropCount = curCount - b.opts.MaxPartitionRecords + 1
		}
		if part != nil && b.opts.MaxPartitionBytes > 0 && curBytes+int64(recBytes) > b.opts.MaxPartitionBytes && curCount > 0 {
			var freed int64
			idx := 0
			for idx < curCount && (curBytes-freed+int64(recBytes)) > b.opts.MaxPartitionBytes {
				freed += int64(recordPayloadBytes(part.records[idx].Key, part.records[idx].Value, part.records[idx].Headers))
				idx++
			}
			if idx > dropCount {
				dropCount = idx
			}
		}
		if dropCount > 0 && b.opts.OverflowPolicy != OverflowDropOldest {
			b.mu.Unlock()
			b.rejectedRecordsTotal.Add(1)
			t.err = ErrPartitionFull
			return
		}

		rec := buildClonedPublishRecord(topicName, partIdx, offset, req, txStatus, nowUTC)

		if b.wal != nil {
			walBuf := streamWALBufPool.Get().(*bytes.Buffer)
			walBuf.Reset()
			var frameCount int64
			if !topicExisted {
				ctRaw, _ := json.Marshal(walCreateTopicPayload{Name: topicName, NumPartitions: numParts})
				appendStreamFrameToBuf(walBuf, walKindCreateTopic, ctRaw)
				frameCount++
			}
			pubPayload := encodePublishBinPayload(rec, dropCount)
			if uint32(len(pubPayload)) > b.wal.maxFrameBytes {
				streamWALBufPool.Put(walBuf)
				b.mu.Unlock()
				t.err = fmt.Errorf("%w: frame size %d exceeds max %d", ErrRecordTooLarge, len(pubPayload), b.wal.maxFrameBytes)
				return
			}
			appendStreamFrameToBuf(walBuf, walKindPublishBin, pubPayload)
			frameCount++

			wErr := b.wal.appendRawFrames(walBuf.Bytes(), frameCount, 1)
			streamWALBufPool.Put(walBuf)
			if wErr != nil {
				b.mu.Unlock()
				t.err = wErr
				return
			}
		}

		if top == nil {
			top = b.ensureTopicLocked(topicName, numParts)
			part = top.Partitions[partIdx]
		}
		if dropCount > 0 {
			part.dropHeadRecords(dropCount)
			b.droppedOldestTotal.Add(int64(dropCount))
		}
		if len(part.records) == 0 {
			part.BaseOffset = offset
			part.sparse = false
		}
		part.records = append(part.records, rec)
		part.NextOffset = offset + 1
		part.Bytes += int64(recBytes)

		ack := PublishAck{
			Topic:         topicName,
			Partition:     partIdx,
			Offset:        offset,
			TransactionID: req.TransactionID,
		}
		b.commitProducerSeqLocked(req, existingPS, ack)
		if activeTx != nil {
			activeTx.records = append(activeTx.records, txPendingRef{
				topic:     topicName,
				partition: partIdx,
				offset:    offset,
			})
		}
		b.publishedTotal.Add(1)
		b.signalWaitersLocked()
		hook := b.onAppend
		b.mu.Unlock()

		t.ack = ack
		if hook != nil && txStatus == TxStatusNone {
			hook(rec)
		}
		return
	}

	// Multi-item batch path: stage offsets & WAL frames without mutating broker state until WAL sync succeeds!
	type partKey struct {
		topic string
		part  int
	}
	type seqKey struct {
		prod  string
		epoch uint64
		seq   uint64
	}

	stagedTopics := make(map[string]int)
	stagedRR := make(map[string]uint64)
	stagedParts := make(map[partKey]*stagedPartitionState)
	stagedEpochs := make(map[string]uint64)
	stagedSeqs := make(map[seqKey]PublishAck)
	stagedOps := make([]stagedPublishOp, 0, len(wave))

	var walBuf *bytes.Buffer
	var frameCount int64
	if b.wal != nil {
		walBuf = streamWALBufPool.Get().(*bytes.Buffer)
		walBuf.Reset()
		defer streamWALBufPool.Put(walBuf)
	}

	for _, t := range wave {
		if t.ctx != nil {
			if cErr := t.ctx.Err(); cErr != nil {
				t.err = cErr
				continue
			}
		}
		req := t.req
		topicName := strings.TrimSpace(req.Topic)
		if topicName == "" {
			t.err = errors.New("stream: topic is required")
			continue
		}
		recBytes := recordPayloadBytes(req.Key, req.Value, req.Headers)
		if b.opts.MaxRecordBytes > 0 && recBytes > b.opts.MaxRecordBytes {
			b.rejectedRecordsTotal.Add(1)
			t.err = ErrRecordTooLarge
			continue
		}

		top, topicExisted := b.topics[topicName]
		numParts := b.opts.DefaultPartitions
		newTopic := false
		if topicExisted {
			numParts = len(top.Partitions)
		} else if sp, seenNew := stagedTopics[topicName]; seenNew {
			numParts = sp
		} else {
			newTopic = true
		}

		if req.ProducerID != "" {
			curEpoch := uint64(0)
			hasEpoch := false
			if stEp, ok := stagedEpochs[req.ProducerID]; ok {
				curEpoch = stEp
				hasEpoch = true
			} else if ps, ok := b.producers[req.ProducerID]; ok {
				curEpoch = ps.epoch
				hasEpoch = true
			}
			if hasEpoch && req.ProducerEpoch < curEpoch {
				t.err = ErrFencedProducerEpoch
				continue
			}
			if req.SequenceNumber > 0 {
				sk := seqKey{prod: req.ProducerID, epoch: req.ProducerEpoch, seq: req.SequenceNumber}
				if prevAck, dup := stagedSeqs[sk]; dup {
					b.deduplicatedTotal.Add(1)
					prevAck.Deduplicated = true
					t.ack = prevAck
					continue
				}
				if ps, ok := b.producers[req.ProducerID]; ok && ps.epoch == req.ProducerEpoch && ps.seenSeq != nil {
					if prevAck, dup := ps.seenSeq[req.SequenceNumber]; dup {
						b.deduplicatedTotal.Add(1)
						prevAck.Deduplicated = true
						t.ack = prevAck
						continue
					}
				}
			}
		}

		txStatus := TxStatusNone
		var activeTx *activeTransaction
		if req.TransactionID != "" {
			tx, ok := b.transactions[req.TransactionID]
			if !ok || tx.status != TxStatusInFlight {
				t.err = ErrTransactionNotFound
				continue
			}
			if req.ProducerID != "" && tx.producerID != req.ProducerID {
				t.err = ErrFencedProducerEpoch
				continue
			}
			activeTx = tx
			txStatus = TxStatusInFlight
		}

		partIdx := 0
		if req.Partition != nil {
			partIdx = *req.Partition
			if partIdx < 0 || partIdx >= numParts {
				t.err = ErrPartitionOutOfRange
				continue
			}
		} else if req.Key != "" {
			partIdx = fnvPartition(req.Key, numParts)
		} else if top != nil {
			partIdx = int(top.rrCounter.Add(1)-1) % numParts
		} else {
			rr := stagedRR[topicName]
			stagedRR[topicName] = rr + 1
			partIdx = int(rr) % numParts
		}

		if b.opts.MaxPartitionBytes > 0 && int64(recBytes) > b.opts.MaxPartitionBytes {
			b.rejectedRecordsTotal.Add(1)
			t.err = ErrPartitionFull
			continue
		}

		pk := partKey{topic: topicName, part: partIdx}
		spState, hasSP := stagedParts[pk]
		if !hasSP {
			spState = &stagedPartitionState{}
			if top != nil {
				p := top.Partitions[partIdx]
				spState.recCount = len(p.records)
				spState.bytes = p.Bytes
				spState.nextOffset = p.NextOffset
			}
			stagedParts[pk] = spState
		}

		recAt := func(logicalIdx int) Record {
			actual := spState.headIdx + logicalIdx
			var baseLen int
			if top != nil {
				baseLen = len(top.Partitions[partIdx].records)
			}
			if actual < baseLen {
				return top.Partitions[partIdx].records[actual]
			}
			return spState.pending[actual-baseLen]
		}

		dropCount := 0
		if b.opts.MaxPartitionRecords > 0 && spState.recCount >= b.opts.MaxPartitionRecords {
			dropCount = spState.recCount - b.opts.MaxPartitionRecords + 1
		}
		if b.opts.MaxPartitionBytes > 0 && spState.bytes+int64(recBytes) > b.opts.MaxPartitionBytes && spState.recCount > 0 {
			var freed int64
			idx := 0
			for idx < spState.recCount && (spState.bytes-freed+int64(recBytes)) > b.opts.MaxPartitionBytes {
				rOld := recAt(idx)
				freed += int64(recordPayloadBytes(rOld.Key, rOld.Value, rOld.Headers))
				idx++
			}
			if idx > dropCount {
				dropCount = idx
			}
		}
		if dropCount > 0 && b.opts.OverflowPolicy != OverflowDropOldest {
			b.rejectedRecordsTotal.Add(1)
			t.err = ErrPartitionFull
			continue
		}

		offset := spState.nextOffset
		rec := buildClonedPublishRecord(topicName, partIdx, offset, req, txStatus, nowUTC)

		if walBuf != nil {
			pubPayload := encodePublishBinPayload(rec, dropCount)
			if uint32(len(pubPayload)) > b.wal.maxFrameBytes {
				t.err = fmt.Errorf("%w: frame size %d exceeds max %d", ErrRecordTooLarge, len(pubPayload), b.wal.maxFrameBytes)
				continue
			}
			if newTopic {
				ctRaw, _ := json.Marshal(walCreateTopicPayload{Name: topicName, NumPartitions: numParts})
				appendStreamFrameToBuf(walBuf, walKindCreateTopic, ctRaw)
				frameCount++
			}
			appendStreamFrameToBuf(walBuf, walKindPublishBin, pubPayload)
			frameCount++
		}

		if newTopic {
			stagedTopics[topicName] = numParts
		}
		if dropCount > 0 {
			var removedBytes int64
			for d := 0; d < dropCount; d++ {
				rOld := recAt(d)
				removedBytes += int64(recordPayloadBytes(rOld.Key, rOld.Value, rOld.Headers))
			}
			spState.headIdx += dropCount
			spState.recCount -= dropCount
			spState.bytes -= removedBytes
			if spState.bytes < 0 {
				spState.bytes = 0
			}
		}
		spState.pending = append(spState.pending, rec)
		spState.recCount++
		spState.bytes += int64(recBytes)
		spState.nextOffset = offset + 1

		ack := PublishAck{
			Topic:         topicName,
			Partition:     partIdx,
			Offset:        offset,
			TransactionID: req.TransactionID,
		}
		if req.ProducerID != "" {
			stagedEpochs[req.ProducerID] = req.ProducerEpoch
			if req.SequenceNumber > 0 {
				stagedSeqs[seqKey{prod: req.ProducerID, epoch: req.ProducerEpoch, seq: req.SequenceNumber}] = ack
			}
		}

		stagedOps = append(stagedOps, stagedPublishOp{
			ticket:    t,
			topicName: topicName,
			newTopic:  newTopic,
			numParts:  numParts,
			partIdx:   partIdx,
			dropCount: dropCount,
			recBytes:  recBytes,
			rec:       rec,
			ack:       ack,
			activeTx:  activeTx,
		})
	}

	if len(stagedOps) == 0 {
		b.mu.Unlock()
		return
	}

	if b.wal != nil {
		if wErr := b.wal.appendRawFrames(walBuf.Bytes(), frameCount, len(stagedOps)); wErr != nil {
			b.mu.Unlock()
			for i := range stagedOps {
				stagedOps[i].ticket.err = wErr
			}
			return
		}
	}

	// Durable WAL sync succeeded: commit all staged publishes to in-memory broker state atomically!
	var notifyHooks []Record
	hook := b.onAppend
	for i := range stagedOps {
		op := &stagedOps[i]
		top := b.ensureTopicLocked(op.topicName, op.numParts)
		part := top.Partitions[op.partIdx]
		if op.dropCount > 0 {
			part.dropHeadRecords(op.dropCount)
			b.droppedOldestTotal.Add(int64(op.dropCount))
		}
		if len(part.records) == 0 {
			part.BaseOffset = op.rec.Offset
			part.sparse = false
		}
		part.records = append(part.records, op.rec)
		part.NextOffset = op.rec.Offset + 1
		part.Bytes += int64(op.recBytes)

		var existingPS *producerState
		if op.ticket.req.ProducerID != "" {
			existingPS = b.producers[op.ticket.req.ProducerID]
		}
		b.commitProducerSeqLocked(op.ticket.req, existingPS, op.ack)

		if op.activeTx != nil {
			op.activeTx.records = append(op.activeTx.records, txPendingRef{
				topic:     op.topicName,
				partition: op.partIdx,
				offset:    op.rec.Offset,
			})
		}
		op.ticket.ack = op.ack
		if hook != nil && op.rec.TxStatus == TxStatusNone {
			notifyHooks = append(notifyHooks, op.rec)
		}
	}

	b.publishedTotal.Add(int64(len(stagedOps)))
	b.signalWaitersLocked()
	b.mu.Unlock()

	if hook != nil {
		for i := range notifyHooks {
			hook(notifyHooks[i])
		}
	}
}

func buildClonedPublishRecord(topicName string, partIdx int, offset int64, req PublishRequest, txStatus TxStatus, nowUTC time.Time) Record {
	var hdrs map[string]string
	if len(req.Headers) > 0 {
		hdrs = make(map[string]string, len(req.Headers))
		for k, v := range req.Headers {
			hdrs[k] = v
		}
	}
	var valCopy []byte
	if len(req.Value) > 0 {
		valCopy = make([]byte, len(req.Value))
		copy(valCopy, req.Value)
	} else if req.Value != nil {
		valCopy = []byte{}
	}
	return Record{
		Topic:          topicName,
		Partition:      partIdx,
		Offset:         offset,
		Key:            req.Key,
		Value:          valCopy,
		Headers:        hdrs,
		Timestamp:      nowUTC,
		ProducerID:     req.ProducerID,
		ProducerEpoch:  req.ProducerEpoch,
		SequenceNumber: req.SequenceNumber,
		TransactionID:  req.TransactionID,
		TxStatus:       txStatus,
	}
}

func (b *Broker) commitProducerSeqLocked(req PublishRequest, existingPS *producerState, ack PublishAck) {
	if req.ProducerID == "" {
		return
	}
	if existingPS == nil {
		existingPS = &producerState{epoch: req.ProducerEpoch}
		b.producers[req.ProducerID] = existingPS
	} else if req.ProducerEpoch > existingPS.epoch {
		existingPS.resetEpoch(req.ProducerEpoch)
	}
	if req.SequenceNumber > 0 {
		if existingPS.recordSeq(req.SequenceNumber, ack, b.opts.MaxProducerSequenceWindow) {
			b.evictedProducerSeqsTotal.Add(1)
		}
	}
}

// CommitTransaction atomically marks all records in txID as committed.
func (b *Broker) CommitTransaction(txID string) error {
	return b.CommitTransactionWithOffsets(txID, "", 0, nil)
}

// CommitTransactionWithOffsets atomically commits all produced records in txID and advances consumer group offsets
// in a single coordinator transition.
func (b *Broker) CommitTransactionWithOffsets(txID, groupID string, generationID uint64, offsets map[int]int64) error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return ErrBrokerClosed
	}
	tx, ok := b.transactions[txID]
	if !ok || tx.status != TxStatusInFlight {
		b.mu.Unlock()
		return ErrTransactionNotFound
	}
	var cg *consumerGroup
	if groupID != "" && len(offsets) > 0 {
		found, exists := b.groups[groupID]
		if !exists || (generationID > 0 && found.generationID != generationID) {
			b.mu.Unlock()
			return ErrIllegalGeneration
		}
		cg = found
	}

	now := time.Now().UTC()
	if b.wal != nil {
		if err := b.wal.appendEvent(walKindCommitTx, walCommitTxPayload{
			TxID:         txID,
			GroupID:      groupID,
			GenerationID: generationID,
			Offsets:      offsets,
			UpdatedAt:    now,
		}); err != nil {
			b.mu.Unlock()
			return err
		}
	}

	if cg != nil {
		for part, off := range offsets {
			cg.committedOffsets[part] = off
		}
		cg.updatedAt = now
	}

	var committedRecords []Record
	for _, ref := range tx.records {
		if t, ok := b.topics[ref.topic]; ok && ref.partition >= 0 && ref.partition < len(t.Partitions) {
			p := t.Partitions[ref.partition]
			if idx, ok := p.indexOfOffset(ref.offset); ok {
				p.records[idx].TxStatus = TxStatusCommitted
				committedRecords = append(committedRecords, p.records[idx])
			}
		}
	}
	tx.status = TxStatusCommitted
	delete(b.transactions, txID)
	b.signalWaitersLocked()
	hook := b.onAppend
	b.mu.Unlock()

	if hook != nil {
		for _, r := range committedRecords {
			hook(r)
		}
	}
	return nil
}

// AbortTransaction marks all records in txID as aborted so ReadCommitted consumers never observe them.
func (b *Broker) AbortTransaction(txID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return ErrBrokerClosed
	}

	tx, ok := b.transactions[txID]
	if !ok || tx.status != TxStatusInFlight {
		return ErrTransactionNotFound
	}
	if b.wal != nil {
		if err := b.wal.appendEvent(walKindAbortTx, walAbortTxPayload{TxID: txID}); err != nil {
			return err
		}
	}
	b.abortTransactionInMemLocked(txID)
	b.signalWaitersLocked()
	return nil
}

func (b *Broker) abortTransactionInMemLocked(txID string) {
	tx, ok := b.transactions[txID]
	if !ok {
		return
	}
	for _, ref := range tx.records {
		if t, ok := b.topics[ref.topic]; ok && ref.partition >= 0 && ref.partition < len(t.Partitions) {
			p := t.Partitions[ref.partition]
			if idx, ok := p.indexOfOffset(ref.offset); ok {
				p.records[idx].TxStatus = TxStatusAborted
			}
		}
	}
	tx.status = TxStatusAborted
	delete(b.transactions, txID)
}

func (b *Broker) abortAllInFlightTransactionsLocked() int {
	var ids []string
	for txID, tx := range b.transactions {
		if tx.status == TxStatusInFlight {
			ids = append(ids, txID)
		}
	}
	sort.Strings(ids)
	for _, txID := range ids {
		b.abortTransactionInMemLocked(txID)
	}
	b.lastRecoveredAbortedTxIDs = ids
	return len(ids)
}

// TruncateBefore removes retained records strictly before minOffset in (topic, partition) and advances BaseOffset.
func (b *Broker) TruncateBefore(topic string, partition int, minOffset int64) (int, error) {
	topic = strings.TrimSpace(topic)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return 0, ErrBrokerClosed
	}

	t, ok := b.topics[topic]
	if !ok {
		return 0, ErrTopicNotFound
	}
	if partition < 0 || partition >= len(t.Partitions) {
		return 0, ErrPartitionOutOfRange
	}
	p := t.Partitions[partition]
	if minOffset <= p.BaseOffset {
		return 0, nil
	}
	if b.wal != nil {
		if err := b.wal.appendEvent(walKindTruncateBefore, walTruncatePayload{
			Topic:     topic,
			Partition: partition,
			MinOffset: minOffset,
		}); err != nil {
			return 0, err
		}
	}
	return b.truncateBeforeInMemLocked(p, minOffset), nil
}

func (b *Broker) truncateBeforeInMemLocked(p *Partition, minOffset int64) int {
	cut := p.firstIndexAtOrAfter(minOffset)
	removed := cut
	if cut > 0 {
		p.dropHeadRecords(cut)
	}
	if len(p.records) == 0 && minOffset > p.BaseOffset {
		if minOffset > p.NextOffset {
			p.BaseOffset = p.NextOffset
		} else {
			p.BaseOffset = minOffset
		}
	}
	return removed
}

// CompactPartition performs key-based log compaction on (topic, partition):
// aborted records and older committed records sharing a non-empty Key are removed,
// while each surviving record preserves its original monotonic Offset and NextOffset never regresses.
func (b *Broker) CompactPartition(topic string, partition int) (int, error) {
	topic = strings.TrimSpace(topic)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return 0, ErrBrokerClosed
	}

	t, ok := b.topics[topic]
	if !ok {
		return 0, ErrTopicNotFound
	}
	if partition < 0 || partition >= len(t.Partitions) {
		return 0, ErrPartitionOutOfRange
	}
	if b.wal != nil {
		if err := b.wal.appendEvent(walKindCompactPartition, walCompactPayload{
			Topic:     topic,
			Partition: partition,
		}); err != nil {
			return 0, err
		}
	}
	return b.compactPartitionInMemLocked(t.Partitions[partition]), nil
}

func (b *Broker) compactPartitionInMemLocked(p *Partition) int {
	if len(p.records) == 0 {
		return 0
	}
	latestOffsetByKey := make(map[string]int64)
	for i := range p.records {
		rec := &p.records[i]
		if rec.TxStatus == TxStatusAborted || rec.TxStatus == TxStatusInFlight {
			continue
		}
		if rec.Key != "" {
			latestOffsetByKey[rec.Key] = rec.Offset
		}
	}

	compacted := make([]Record, 0, len(p.records))
	for i := range p.records {
		rec := p.records[i]
		if rec.TxStatus == TxStatusAborted {
			continue
		}
		if rec.TxStatus == TxStatusInFlight {
			compacted = append(compacted, rec)
			continue
		}
		if rec.Key != "" && latestOffsetByKey[rec.Key] != rec.Offset {
			continue
		}
		compacted = append(compacted, rec)
	}
	removed := len(p.records) - len(compacted)
	p.records = compacted
	p.refreshBounds()
	return removed
}

// JoinGroup registers memberID in groupID for topic and triggers a Cooperative Sticky partition rebalance.
func (b *Broker) JoinGroup(groupID, topic, memberID string) (ConsumerGroupState, error) {
	groupID = strings.TrimSpace(groupID)
	topic = strings.TrimSpace(topic)
	memberID = strings.TrimSpace(memberID)
	if groupID == "" || topic == "" || memberID == "" {
		return ConsumerGroupState{}, errors.New("stream: group_id, topic, and member_id are required")
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return ConsumerGroupState{}, ErrBrokerClosed
	}

	now := time.Now().UTC()
	_, topicExisted := b.topics[topic]
	t := b.ensureTopicLocked(topic, b.opts.DefaultPartitions)
	if b.wal != nil {
		if !topicExisted {
			if err := b.wal.appendEvent(walKindCreateTopic, walCreateTopicPayload{
				Name:          topic,
				NumPartitions: len(t.Partitions),
			}); err != nil {
				delete(b.topics, topic)
				return ConsumerGroupState{}, err
			}
		}
		if err := b.wal.appendEvent(walKindJoinGroup, walJoinGroupPayload{
			GroupID:  groupID,
			Topic:    topic,
			MemberID: memberID,
			JoinedAt: now,
		}); err != nil {
			return ConsumerGroupState{}, err
		}
	}

	cg := b.joinGroupInMemLocked(groupID, topic, memberID, now)
	b.signalWaitersLocked()
	return b.snapshotGroupLocked(cg), nil
}

func (b *Broker) joinGroupInMemLocked(groupID, topic, memberID string, now time.Time) *consumerGroup {
	t := b.ensureTopicLocked(topic, b.opts.DefaultPartitions)
	cg, ok := b.groups[groupID]
	if !ok {
		cg = &consumerGroup{
			groupID:          groupID,
			topic:            topic,
			members:          make(map[string]time.Time),
			assignments:      make(map[string][]int),
			partitionOwners:  make(map[int]string),
			committedOffsets: make(map[int]int64),
			deliveryAttempts: make(map[string]int),
		}
		b.groups[groupID] = cg
	}
	cg.members[memberID] = now
	b.rebalanceCooperativeStickyLocked(cg, len(t.Partitions), now)
	return cg
}

// LeaveGroup removes memberID from groupID and rebalances remaining members using Cooperative Sticky assignment.
func (b *Broker) LeaveGroup(groupID, memberID string) (ConsumerGroupState, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return ConsumerGroupState{}, ErrBrokerClosed
	}

	cg, ok := b.groups[groupID]
	if !ok {
		return ConsumerGroupState{}, errors.New("stream: consumer group not found")
	}
	now := time.Now().UTC()
	if b.wal != nil {
		if err := b.wal.appendEvent(walKindLeaveGroup, walLeaveGroupPayload{
			GroupID:  groupID,
			MemberID: memberID,
			LeftAt:   now,
		}); err != nil {
			return ConsumerGroupState{}, err
		}
	}
	delete(cg.members, memberID)
	delete(cg.assignments, memberID)
	t := b.ensureTopicLocked(cg.topic, b.opts.DefaultPartitions)
	b.rebalanceCooperativeStickyLocked(cg, len(t.Partitions), now)
	b.signalWaitersLocked()
	return b.snapshotGroupLocked(cg), nil
}

// rebalanceCooperativeStickyLocked preserves existing partition ownership wherever possible while balancing load.
func (b *Broker) rebalanceCooperativeStickyLocked(cg *consumerGroup, numPartitions int, now time.Time) {
	cg.generationID++
	cg.updatedAt = now

	members := make([]string, 0, len(cg.members))
	for m := range cg.members {
		members = append(members, m)
	}
	sort.Strings(members)

	newAssign := make(map[string][]int, len(members))
	newOwners := make(map[int]string, numPartitions)
	if len(members) == 0 {
		cg.assignments = newAssign
		cg.partitionOwners = newOwners
		return
	}

	minQuota := numPartitions / len(members)
	extra := numPartitions % len(members)
	maxQuotaForMember := func(idx int) int {
		if idx < extra {
			return minQuota + 1
		}
		return minQuota
	}
	memberIndex := make(map[string]int, len(members))
	for i, m := range members {
		memberIndex[m] = i
	}

	unassigned := make([]int, 0, numPartitions)
	for p := 0; p < numPartitions; p++ {
		prevOwner := cg.partitionOwners[p]
		if idx, active := memberIndex[prevOwner]; active && len(newAssign[prevOwner]) < maxQuotaForMember(idx) {
			newAssign[prevOwner] = append(newAssign[prevOwner], p)
			newOwners[p] = prevOwner
		} else {
			unassigned = append(unassigned, p)
		}
	}

	uIdx := 0
	for i, m := range members {
		quota := maxQuotaForMember(i)
		for len(newAssign[m]) < quota && uIdx < len(unassigned) {
			p := unassigned[uIdx]
			uIdx++
			newAssign[m] = append(newAssign[m], p)
			newOwners[p] = m
		}
		sort.Ints(newAssign[m])
	}

	cg.assignments = newAssign
	cg.partitionOwners = newOwners
}

func (b *Broker) snapshotGroupLocked(cg *consumerGroup) ConsumerGroupState {
	members := make([]string, 0, len(cg.members))
	for m := range cg.members {
		members = append(members, m)
	}
	sort.Strings(members)
	assignCopy := make(map[string][]int, len(cg.assignments))
	for m, parts := range cg.assignments {
		assignCopy[m] = append([]int(nil), parts...)
	}
	ownersCopy := make(map[int]string, len(cg.partitionOwners))
	for p, m := range cg.partitionOwners {
		ownersCopy[p] = m
	}
	offsetsCopy := make(map[int]int64, len(cg.committedOffsets))
	for p, off := range cg.committedOffsets {
		offsetsCopy[p] = off
	}
	return ConsumerGroupState{
		GroupID:          cg.groupID,
		Topic:            cg.topic,
		GenerationID:     cg.generationID,
		Members:          members,
		Assignments:      assignCopy,
		PartitionOwners:  ownersCopy,
		CommittedOffsets: offsetsCopy,
		UpdatedAt:        cg.updatedAt,
	}
}

// GroupState returns the current state of groupID.
func (b *Broker) GroupState(groupID string) (ConsumerGroupState, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	cg, ok := b.groups[groupID]
	if !ok {
		return ConsumerGroupState{}, false
	}
	return b.snapshotGroupLocked(cg), true
}

// Poll fetches up to maxRecords unread records across all partitions assigned to memberID in groupID.
func (b *Broker) Poll(groupID, memberID string, maxRecords int, isolation IsolationLevel) ([]Record, error) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.closed {
		return nil, ErrBrokerClosed
	}
	recs, _, err := b.pollLocked(groupID, memberID, maxRecords, isolation)
	return recs, err
}

// PollContext waits up to maxWait (without busy-polling) until at least one visible record is available
// for memberID in groupID, or until ctx is cancelled / maxWait elapses.
func (b *Broker) PollContext(ctx context.Context, groupID, memberID string, maxRecords int, maxWait time.Duration, isolation IsolationLevel) ([]Record, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}

	b.mu.RLock()
	if b.closed {
		b.mu.RUnlock()
		return nil, ErrBrokerClosed
	}
	recs, waitCh, err := b.pollLocked(groupID, memberID, maxRecords, isolation)
	b.mu.RUnlock()
	if err != nil || len(recs) > 0 || maxWait <= 0 {
		return recs, err
	}

	timer := time.NewTimer(maxWait)
	defer timer.Stop()

	for {
		var ctxDone <-chan struct{}
		if ctx != nil {
			ctxDone = ctx.Done()
		}
		select {
		case <-ctxDone:
			return nil, ctx.Err()
		case <-timer.C:
			return nil, nil
		case <-waitCh:
			b.mu.RLock()
			if b.closed {
				b.mu.RUnlock()
				return nil, ErrBrokerClosed
			}
			recs, waitCh, err = b.pollLocked(groupID, memberID, maxRecords, isolation)
			b.mu.RUnlock()
			if err != nil || len(recs) > 0 {
				return recs, err
			}
		}
	}
}

func (b *Broker) pollLocked(groupID, memberID string, maxRecords int, isolation IsolationLevel) ([]Record, chan struct{}, error) {
	if maxRecords <= 0 {
		maxRecords = 32
	}
	if isolation == "" {
		isolation = IsolationReadCommitted
	}

	cg, ok := b.groups[groupID]
	if !ok {
		return nil, nil, errors.New("stream: consumer group not found")
	}
	t, ok := b.topics[cg.topic]
	if !ok {
		return nil, nil, ErrTopicNotFound
	}
	assignedParts := cg.assignments[memberID]
	if len(assignedParts) == 0 {
		return nil, b.notifyCh, nil
	}

	var out []Record
	for _, partID := range assignedParts {
		if partID < 0 || partID >= len(t.Partitions) {
			continue
		}
		p := t.Partitions[partID]
		startOffset := cg.committedOffsets[partID]
		startIdx := p.firstIndexAtOrAfter(startOffset)
		if startIdx >= len(p.records) {
			continue
		}
		if out == nil {
			capHint := len(p.records) - startIdx
			if capHint > maxRecords {
				capHint = maxRecords
			}
			out = make([]Record, 0, capHint)
		}
		for i := startIdx; i < len(p.records); i++ {
			rec := p.records[i]
			if isolation == IsolationReadCommitted && (rec.TxStatus == TxStatusInFlight || rec.TxStatus == TxStatusAborted) {
				continue
			}
			out = append(out, rec)
			if len(out) >= maxRecords {
				return out, b.notifyCh, nil
			}
		}
	}
	return out, b.notifyCh, nil
}

// CommitOffset commits nextOffset (typically lastProcessedOffset + 1) for a partition owned by memberID.
func (b *Broker) CommitOffset(groupID, memberID string, generationID uint64, partition int, nextOffset int64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return ErrBrokerClosed
	}

	cg, ok := b.groups[groupID]
	if !ok {
		return errors.New("stream: consumer group not found")
	}
	if generationID > 0 && cg.generationID != generationID {
		return ErrIllegalGeneration
	}
	if owner := cg.partitionOwners[partition]; owner != memberID {
		return ErrNotPartitionOwner
	}
	now := time.Now().UTC()
	if b.wal != nil && nextOffset > cg.committedOffsets[partition] {
		if err := b.wal.appendEvent(walKindCommitOffset, walCommitOffsetPayload{
			GroupID:    groupID,
			Partition:  partition,
			NextOffset: nextOffset,
			UpdatedAt:  now,
		}); err != nil {
			return err
		}
	}
	if nextOffset > cg.committedOffsets[partition] {
		cg.committedOffsets[partition] = nextOffset
	}
	cg.updatedAt = now
	return nil
}

// NackRecord records a failed delivery attempt for (partition, offset) in groupID.
// When attempts reach MaxDeliveryAttempts, the record is automatically routed to `<topic>.dlq` and the offset advances.
func (b *Broker) NackRecord(groupID, memberID string, partition int, offset int64, reason string) (bool, *Record, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return false, nil, ErrBrokerClosed
	}

	cg, ok := b.groups[groupID]
	if !ok {
		return false, nil, errors.New("stream: consumer group not found")
	}
	if owner := cg.partitionOwners[partition]; owner != memberID {
		return false, nil, ErrNotPartitionOwner
	}
	t, ok := b.topics[cg.topic]
	if !ok || partition < 0 || partition >= len(t.Partitions) {
		return false, nil, ErrPartitionOutOfRange
	}
	p := t.Partitions[partition]
	idx, ok := p.indexOfOffset(offset)
	if !ok {
		return false, nil, errors.New("stream: offset out of range")
	}

	key := fmt.Sprintf("%d:%d", partition, offset)
	nextAttempts := cg.deliveryAttempts[key] + 1
	if nextAttempts < b.opts.MaxDeliveryAttempts {
		if b.wal != nil {
			if err := b.wal.appendEvent(walKindNackRecord, walNackPayload{
				GroupID:   groupID,
				Partition: partition,
				Offset:    offset,
				RoutedDLQ: false,
			}); err != nil {
				return false, nil, err
			}
		}
		cg.deliveryAttempts[key] = nextAttempts
		return false, nil, nil
	}

	orig := p.records[idx]
	dlqTopicName := cg.topic + ".dlq"
	dlqTopic := b.ensureTopicLocked(dlqTopicName, 1)
	dlqPart := dlqTopic.Partitions[0]
	dlqHeaders := make(map[string]string, len(orig.Headers)+5)
	for k, v := range orig.Headers {
		dlqHeaders[k] = v
	}
	dlqHeaders["dlq.original_topic"] = orig.Topic
	dlqHeaders["dlq.original_partition"] = fmt.Sprintf("%d", orig.Partition)
	dlqHeaders["dlq.original_offset"] = fmt.Sprintf("%d", orig.Offset)
	dlqHeaders["dlq.group_id"] = groupID
	dlqHeaders["dlq.reason"] = reason

	dlqRec := Record{
		Topic:     dlqTopicName,
		Partition: 0,
		Offset:    dlqPart.NextOffset,
		Key:       orig.Key,
		Value:     append([]byte(nil), orig.Value...),
		Headers:   dlqHeaders,
		Timestamp: time.Now().UTC(),
	}

	if b.wal != nil {
		if err := b.wal.appendEvent(walKindNackRecord, walNackPayload{
			GroupID:   groupID,
			Partition: partition,
			Offset:    offset,
			RoutedDLQ: true,
			DLQRecord: &dlqRec,
		}); err != nil {
			return false, nil, err
		}
	}

	cg.deliveryAttempts[key] = nextAttempts
	if len(dlqPart.records) == 0 {
		dlqPart.BaseOffset = dlqRec.Offset
	}
	dlqPart.records = append(dlqPart.records, dlqRec)
	dlqPart.NextOffset = dlqRec.Offset + 1
	dlqPart.Bytes += int64(recordPayloadBytes(dlqRec.Key, dlqRec.Value, dlqRec.Headers))

	if offset+1 > cg.committedOffsets[partition] {
		cg.committedOffsets[partition] = offset + 1
	}
	b.dlqRoutedTotal.Add(1)
	b.signalWaitersLocked()
	return true, &dlqRec, nil
}

// ReplayDeadLetter republishes a dead-letter record from `<topic>.dlq` back into its original topic.
func (b *Broker) ReplayDeadLetter(topic string, dlqOffset int64) (PublishAck, error) {
	dlqTopicName := strings.TrimSpace(topic)
	if !strings.HasSuffix(dlqTopicName, ".dlq") {
		dlqTopicName += ".dlq"
	}
	b.mu.RLock()
	if b.closed {
		b.mu.RUnlock()
		return PublishAck{}, ErrBrokerClosed
	}
	dlqTopic, ok := b.topics[dlqTopicName]
	if !ok || len(dlqTopic.Partitions) == 0 {
		b.mu.RUnlock()
		return PublishAck{}, errors.New("stream: dead-letter record not found")
	}
	idx, ok := dlqTopic.Partitions[0].indexOfOffset(dlqOffset)
	if !ok {
		b.mu.RUnlock()
		return PublishAck{}, errors.New("stream: dead-letter record not found")
	}
	dlqRec := dlqTopic.Partitions[0].records[idx]
	origTopic := dlqRec.Headers["dlq.original_topic"]
	if origTopic == "" {
		origTopic = strings.TrimSuffix(dlqTopicName, ".dlq")
	}
	b.mu.RUnlock()

	return b.Publish(PublishRequest{
		Topic:   origTopic,
		Key:     dlqRec.Key,
		Value:   dlqRec.Value,
		Headers: dlqRec.Headers,
	})
}

// ReadPartition reads records directly from (topic, partition) starting at startOffset.
func (b *Broker) ReadPartition(topic string, partition int, startOffset int64, limit int, isolation IsolationLevel) ([]Record, error) {
	if limit <= 0 {
		limit = 50
	}
	if isolation == "" {
		isolation = IsolationReadCommitted
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.closed {
		return nil, ErrBrokerClosed
	}

	t, ok := b.topics[strings.TrimSpace(topic)]
	if !ok {
		return nil, ErrTopicNotFound
	}
	if partition < 0 || partition >= len(t.Partitions) {
		return nil, ErrPartitionOutOfRange
	}
	p := t.Partitions[partition]
	if startOffset < p.BaseOffset {
		startOffset = p.BaseOffset
	}
	startIdx := p.firstIndexAtOrAfter(startOffset)
	var out []Record
	for i := startIdx; i < len(p.records); i++ {
		rec := p.records[i]
		if isolation == IsolationReadCommitted && (rec.TxStatus == TxStatusInFlight || rec.TxStatus == TxStatusAborted) {
			continue
		}
		out = append(out, rec)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

// --- Snapshot & WAL Replay Helpers ---

func (b *Broker) captureSnapshotLocked() brokerSnapshot {
	topicNames := make([]string, 0, len(b.topics))
	for name := range b.topics {
		topicNames = append(topicNames, name)
	}
	sort.Strings(topicNames)

	topics := make([]snapshotTopic, 0, len(topicNames))
	for _, name := range topicNames {
		t := b.topics[name]
		sp := make([]snapshotPartition, len(t.Partitions))
		for i, p := range t.Partitions {
			recs := make([]Record, len(p.records))
			copy(recs, p.records)
			sp[i] = snapshotPartition{
				ID:         p.ID,
				BaseOffset: p.BaseOffset,
				NextOffset: p.NextOffset,
				Sparse:     p.sparse,
				Records:    recs,
			}
		}
		topics = append(topics, snapshotTopic{
			Name:       t.Name,
			Partitions: sp,
		})
	}

	prodIDs := make([]string, 0, len(b.producers))
	for id := range b.producers {
		prodIDs = append(prodIDs, id)
	}
	sort.Strings(prodIDs)
	prods := make([]snapshotProducer, 0, len(prodIDs))
	for _, id := range prodIDs {
		ps := b.producers[id]
		prods = append(prods, snapshotProducer{
			ProducerID: id,
			Epoch:      ps.epoch,
			Sequences:  ps.orderedSeqs(),
		})
	}

	txIDs := make([]string, 0, len(b.transactions))
	for id := range b.transactions {
		txIDs = append(txIDs, id)
	}
	sort.Strings(txIDs)
	txs := make([]snapshotTransaction, 0, len(txIDs))
	for _, id := range txIDs {
		tx := b.transactions[id]
		refs := make([]snapshotTxRef, len(tx.records))
		for i, r := range tx.records {
			refs[i] = snapshotTxRef{Topic: r.topic, Partition: r.partition, Offset: r.offset}
		}
		txs = append(txs, snapshotTransaction{
			TxID:       tx.txID,
			ProducerID: tx.producerID,
			Epoch:      tx.epoch,
			Status:     tx.status,
			Records:    refs,
			StartedAt:  tx.startedAt,
		})
	}

	gIDs := make([]string, 0, len(b.groups))
	for id := range b.groups {
		gIDs = append(gIDs, id)
	}
	sort.Strings(gIDs)
	groups := make([]snapshotGroup, 0, len(gIDs))
	for _, id := range gIDs {
		cg := b.groups[id]
		st := b.snapshotGroupLocked(cg)
		members := make(map[string]time.Time, len(cg.members))
		for m, ts := range cg.members {
			members[m] = ts
		}
		attempts := make(map[string]int, len(cg.deliveryAttempts))
		for k, v := range cg.deliveryAttempts {
			attempts[k] = v
		}
		groups = append(groups, snapshotGroup{
			GroupID:          st.GroupID,
			Topic:            st.Topic,
			GenerationID:     st.GenerationID,
			Members:          members,
			Assignments:      st.Assignments,
			PartitionOwners:  st.PartitionOwners,
			CommittedOffsets: st.CommittedOffsets,
			DeliveryAttempts: attempts,
			UpdatedAt:        st.UpdatedAt,
		})
	}

	return brokerSnapshot{
		Topics:       topics,
		Producers:    prods,
		Transactions: txs,
		Groups:       groups,
	}
}

func (b *Broker) restoreFromSnapshotLocked(snap brokerSnapshot) {
	b.topics = make(map[string]*Topic, len(snap.Topics))
	for _, st := range snap.Topics {
		parts := make([]*Partition, len(st.Partitions))
		for i, sp := range st.Partitions {
			p := &Partition{
				ID:         sp.ID,
				BaseOffset: sp.BaseOffset,
				NextOffset: sp.NextOffset,
				sparse:     sp.Sparse,
				records:    sp.Records,
			}
			p.refreshBounds()
			parts[i] = p
		}
		b.topics[st.Name] = &Topic{
			Name:       st.Name,
			Partitions: parts,
		}
	}

	b.producers = make(map[string]*producerState, len(snap.Producers))
	for _, sp := range snap.Producers {
		ps := &producerState{epoch: sp.Epoch}
		for _, item := range sp.Sequences {
			ps.recordSeq(item.Seq, item.Ack, b.opts.MaxProducerSequenceWindow)
		}
		b.producers[sp.ProducerID] = ps
	}

	b.transactions = make(map[string]*activeTransaction, len(snap.Transactions))
	for _, stx := range snap.Transactions {
		refs := make([]txPendingRef, len(stx.Records))
		for i, r := range stx.Records {
			refs[i] = txPendingRef{topic: r.Topic, partition: r.Partition, offset: r.Offset}
		}
		b.transactions[stx.TxID] = &activeTransaction{
			txID:       stx.TxID,
			producerID: stx.ProducerID,
			epoch:      stx.Epoch,
			status:     stx.Status,
			records:    refs,
			startedAt:  stx.StartedAt,
		}
	}

	b.groups = make(map[string]*consumerGroup, len(snap.Groups))
	for _, sg := range snap.Groups {
		members := sg.Members
		if members == nil {
			members = make(map[string]time.Time)
		}
		assign := sg.Assignments
		if assign == nil {
			assign = make(map[string][]int)
		}
		owners := sg.PartitionOwners
		if owners == nil {
			owners = make(map[int]string)
		}
		offsets := sg.CommittedOffsets
		if offsets == nil {
			offsets = make(map[int]int64)
		}
		attempts := sg.DeliveryAttempts
		if attempts == nil {
			attempts = make(map[string]int)
		}
		b.groups[sg.GroupID] = &consumerGroup{
			groupID:          sg.GroupID,
			topic:            sg.Topic,
			generationID:     sg.GenerationID,
			members:          members,
			assignments:      assign,
			partitionOwners:  owners,
			committedOffsets: offsets,
			deliveryAttempts: attempts,
			updatedAt:        sg.UpdatedAt,
		}
	}
}

func (b *Broker) applyWALFrameLocked(kind byte, payload []byte) error {
	switch kind {
	case walKindCreateTopic:
		var ev walCreateTopicPayload
		if err := json.Unmarshal(payload, &ev); err != nil {
			return err
		}
		b.ensureTopicLocked(ev.Name, ev.NumPartitions)

	case walKindRegisterProducer:
		var ev walRegisterProducerPayload
		if err := json.Unmarshal(payload, &ev); err != nil {
			return err
		}
		if ps, ok := b.producers[ev.ProducerID]; ok {
			if ev.Epoch > ps.epoch {
				ps.resetEpoch(ev.Epoch)
			}
		} else {
			b.producers[ev.ProducerID] = &producerState{epoch: ev.Epoch}
		}

	case walKindBeginTx:
		var ev walBeginTxPayload
		if err := json.Unmarshal(payload, &ev); err != nil {
			return err
		}
		if ps, ok := b.producers[ev.ProducerID]; ok {
			if ev.Epoch > ps.epoch {
				ps.resetEpoch(ev.Epoch)
			}
		} else {
			b.producers[ev.ProducerID] = &producerState{epoch: ev.Epoch}
		}
		b.transactions[ev.TxID] = &activeTransaction{
			txID:       ev.TxID,
			producerID: ev.ProducerID,
			epoch:      ev.Epoch,
			status:     TxStatusInFlight,
			startedAt:  ev.StartedAt,
		}

	case walKindPublish, walKindPublishBin:
		var ev walPublishPayload
		if kind == walKindPublishBin {
			var err error
			ev, err = decodePublishBinPayload(payload)
			if err != nil {
				return err
			}
		} else {
			if err := json.Unmarshal(payload, &ev); err != nil {
				return err
			}
		}
		rec := ev.Record
		minParts := b.opts.DefaultPartitions
		if rec.Partition+1 > minParts {
			minParts = rec.Partition + 1
		}
		t := b.ensureTopicLocked(rec.Topic, minParts)
		for len(t.Partitions) <= rec.Partition {
			t.Partitions = append(t.Partitions, &Partition{ID: len(t.Partitions)})
		}
		part := t.Partitions[rec.Partition]
		if ev.DroppedOld > 0 {
			part.dropHeadRecords(ev.DroppedOld)
		}
		if len(part.records) == 0 {
			part.BaseOffset = rec.Offset
			part.sparse = false
		}
		part.records = append(part.records, rec)
		if rec.Offset+1 > part.NextOffset {
			part.NextOffset = rec.Offset + 1
		}
		part.refreshBounds()

		ack := PublishAck{
			Topic:         rec.Topic,
			Partition:     rec.Partition,
			Offset:        rec.Offset,
			TransactionID: rec.TransactionID,
		}
		if rec.ProducerID != "" {
			ps, ok := b.producers[rec.ProducerID]
			if !ok {
				ps = &producerState{epoch: rec.ProducerEpoch}
				b.producers[rec.ProducerID] = ps
			} else if rec.ProducerEpoch > ps.epoch {
				ps.resetEpoch(rec.ProducerEpoch)
			}
			if rec.SequenceNumber > 0 {
				ps.recordSeq(rec.SequenceNumber, ack, b.opts.MaxProducerSequenceWindow)
			}
		}
		if rec.TransactionID != "" {
			if tx, ok := b.transactions[rec.TransactionID]; ok {
				tx.records = append(tx.records, txPendingRef{
					topic:     rec.Topic,
					partition: rec.Partition,
					offset:    rec.Offset,
				})
			}
		}
		b.publishedTotal.Add(1)

	case walKindCommitTx:
		var ev walCommitTxPayload
		if err := json.Unmarshal(payload, &ev); err != nil {
			return err
		}
		if ev.GroupID != "" && len(ev.Offsets) > 0 {
			if cg, ok := b.groups[ev.GroupID]; ok {
				for part, off := range ev.Offsets {
					cg.committedOffsets[part] = off
				}
				cg.updatedAt = ev.UpdatedAt
			}
		}
		if tx, ok := b.transactions[ev.TxID]; ok {
			for _, ref := range tx.records {
				if t, ok := b.topics[ref.topic]; ok && ref.partition >= 0 && ref.partition < len(t.Partitions) {
					p := t.Partitions[ref.partition]
					if idx, ok := p.indexOfOffset(ref.offset); ok {
						p.records[idx].TxStatus = TxStatusCommitted
					}
				}
			}
			delete(b.transactions, ev.TxID)
		}

	case walKindAbortTx:
		var ev walAbortTxPayload
		if err := json.Unmarshal(payload, &ev); err != nil {
			return err
		}
		b.abortTransactionInMemLocked(ev.TxID)

	case walKindJoinGroup:
		var ev walJoinGroupPayload
		if err := json.Unmarshal(payload, &ev); err != nil {
			return err
		}
		b.joinGroupInMemLocked(ev.GroupID, ev.Topic, ev.MemberID, ev.JoinedAt)

	case walKindLeaveGroup:
		var ev walLeaveGroupPayload
		if err := json.Unmarshal(payload, &ev); err != nil {
			return err
		}
		if cg, ok := b.groups[ev.GroupID]; ok {
			delete(cg.members, ev.MemberID)
			delete(cg.assignments, ev.MemberID)
			t := b.ensureTopicLocked(cg.topic, b.opts.DefaultPartitions)
			b.rebalanceCooperativeStickyLocked(cg, len(t.Partitions), ev.LeftAt)
		}

	case walKindCommitOffset:
		var ev walCommitOffsetPayload
		if err := json.Unmarshal(payload, &ev); err != nil {
			return err
		}
		if cg, ok := b.groups[ev.GroupID]; ok {
			if ev.NextOffset > cg.committedOffsets[ev.Partition] {
				cg.committedOffsets[ev.Partition] = ev.NextOffset
			}
			cg.updatedAt = ev.UpdatedAt
		}

	case walKindNackRecord:
		var ev walNackPayload
		if err := json.Unmarshal(payload, &ev); err != nil {
			return err
		}
		if cg, ok := b.groups[ev.GroupID]; ok {
			key := fmt.Sprintf("%d:%d", ev.Partition, ev.Offset)
			cg.deliveryAttempts[key]++
			if ev.RoutedDLQ && ev.DLQRecord != nil {
				dlqTopic := b.ensureTopicLocked(ev.DLQRecord.Topic, 1)
				dlqPart := dlqTopic.Partitions[0]
				if len(dlqPart.records) == 0 {
					dlqPart.BaseOffset = ev.DLQRecord.Offset
				}
				dlqPart.records = append(dlqPart.records, *ev.DLQRecord)
				if ev.DLQRecord.Offset+1 > dlqPart.NextOffset {
					dlqPart.NextOffset = ev.DLQRecord.Offset + 1
				}
				dlqPart.refreshBounds()
				if ev.Offset+1 > cg.committedOffsets[ev.Partition] {
					cg.committedOffsets[ev.Partition] = ev.Offset + 1
				}
				b.dlqRoutedTotal.Add(1)
			}
		}

	case walKindTruncateBefore:
		var ev walTruncatePayload
		if err := json.Unmarshal(payload, &ev); err != nil {
			return err
		}
		if t, ok := b.topics[ev.Topic]; ok && ev.Partition >= 0 && ev.Partition < len(t.Partitions) {
			b.truncateBeforeInMemLocked(t.Partitions[ev.Partition], ev.MinOffset)
		}

	case walKindCompactPartition:
		var ev walCompactPayload
		if err := json.Unmarshal(payload, &ev); err != nil {
			return err
		}
		if t, ok := b.topics[ev.Topic]; ok && ev.Partition >= 0 && ev.Partition < len(t.Partitions) {
			b.compactPartitionInMemLocked(t.Partitions[ev.Partition])
		}

	default:
		return fmt.Errorf("unknown stream WAL record kind %d", kind)
	}
	return nil
}
