package vector

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// Record represents a stored vector embedding and its associated metadata.
type Record struct {
	ID       string            `json:"id"`
	Vector   []float32         `json:"vector"`
	Metadata map[string]string `json:"metadata,omitempty"`
}

// Options configures a vector Index.
type Options struct {
	Dimension      int    `json:"dimension"`
	Metric         Metric `json:"metric"`
	M              int    `json:"m"`
	EfConstruction int    `json:"ef_construction"`
	EfSearch       int    `json:"ef_search"`
	QuantizeSQ8    bool   `json:"quantize_sq8"`
}

// SearchRequest specifies a nearest-neighbor query.
type SearchRequest struct {
	Vector   []float32         `json:"vector"`
	TopK     int               `json:"top_k"`
	Filter   map[string]string `json:"filter,omitempty"`
	MinScore float32           `json:"min_score,omitempty"`
	Exact    bool              `json:"exact,omitempty"`
}

// Hit represents a ranked vector search result.
type Hit struct {
	ID           string            `json:"id"`
	Score        float32           `json:"score"`
	Shard        int               `json:"shard,omitempty"`
	OriginNodeID string            `json:"origin_node_id,omitempty"`
	Metadata     map[string]string `json:"metadata,omitempty"`
}

// Stats reports the state of a vector Index.
type Stats struct {
	Count       int    `json:"count"`
	Dimension   int    `json:"dimension"`
	Metric      Metric `json:"metric"`
	MaxLayer    int    `json:"max_layer"`
	QuantizeSQ8 bool   `json:"quantize_sq8"`
	Persistent  bool   `json:"persistent"`
}

type hnswNode struct {
	ID       string            `json:"id"`
	Vector   []float32         `json:"vector,omitempty"`
	SQ8      *QuantizedSQ8     `json:"sq8,omitempty"`
	Metadata map[string]string `json:"metadata,omitempty"`
	Level    int               `json:"level"`
	Links    [][]string        `json:"links"` // Links[layer] = neighbor IDs
}

func (n *hnswNode) effectiveVector() []float32 {
	if len(n.Vector) > 0 {
		return n.Vector
	}
	if n.SQ8 != nil {
		return n.SQ8.Dequantize()
	}
	return nil
}

func (n *hnswNode) similarityTo(metric Metric, query []float32) float32 {
	if n == nil {
		return 0
	}
	if len(n.Vector) > 0 {
		return ComputeSimilarity(metric, query, n.Vector)
	}
	if n.SQ8 != nil {
		return ComputeSimilaritySQ8(metric, query, n.SQ8)
	}
	return 0
}

type walEntry struct {
	Op     string  `json:"op"` // "upsert" or "delete"
	ID     string  `json:"id"`
	Record *Record `json:"record,omitempty"`
}

// Index is a thread-safe HNSW and exact vector similarity search index with optional CRC32 WAL persistence.
type Index struct {
	mu         sync.RWMutex
	opts       Options
	nodes      map[string]*hnswNode
	entryID    string
	maxLayer   int
	dir        string
	walFile    *os.File
	closed     bool
	nodeID     string
	seq        uint64
	shardCfg   ShardConfig
	versions   map[string]RecordVersion
	tombstones map[string]RecordVersion
	watermarks map[string]uint64
	replHub    *VectorReplicationHub
	bm25       *bm25Index
}

func normalizeOptions(opts Options) Options {
	if opts.Metric == "" {
		opts.Metric = MetricCosine
	}
	if opts.M <= 0 {
		opts.M = 16
	}
	if opts.EfConstruction <= 0 {
		opts.EfConstruction = 64
	}
	if opts.EfSearch <= 0 {
		opts.EfSearch = 32
	}
	return opts
}

// NewMemory creates an in-memory HNSW vector Index.
func NewMemory(opts Options) *Index {
	return &Index{
		opts:       normalizeOptions(opts),
		nodes:      make(map[string]*hnswNode),
		nodeID:     "node-local",
		shardCfg:   ShardConfig{TotalShards: 1, ReplicaAll: true},
		versions:   make(map[string]RecordVersion),
		tombstones: make(map[string]RecordVersion),
		watermarks: make(map[string]uint64),
		replHub:    newVectorReplicationHub(512),
		bm25:       newBM25Index(),
	}
}

// Open opens or creates a crash-safe durable HNSW vector Index in dir.
func Open(dir string, opts Options) (*Index, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	idx := &Index{
		opts:       normalizeOptions(opts),
		nodes:      make(map[string]*hnswNode),
		dir:        dir,
		nodeID:     "node-local",
		shardCfg:   ShardConfig{TotalShards: 1, ReplicaAll: true},
		versions:   make(map[string]RecordVersion),
		tombstones: make(map[string]RecordVersion),
		watermarks: make(map[string]uint64),
		replHub:    newVectorReplicationHub(512),
		bm25:       newBM25Index(),
	}
	if err := idx.loadSnapshotAndWAL(); err != nil {
		return nil, err
	}
	now := time.Now().UnixNano()
	for id := range idx.nodes {
		idx.seq++
		idx.versions[id] = RecordVersion{
			Clock:             idx.seq,
			UpdatedAtUnixNano: now,
			OriginNodeID:      idx.nodeID,
			Shard:             ShardForID(id, idx.shardCfg.TotalShards),
		}
		idx.watermarks[idx.nodeID] = idx.seq
	}
	walPath := filepath.Join(dir, "vectors.wal")
	f, err := os.OpenFile(walPath, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	idx.walFile = f
	return idx, nil
}

const (
	walBinaryMagic  = byte(0xB1)
	walOpUpsertBin  = byte(1)
	walOpDeleteBin  = byte(2)
	maxWALFrameSize = 8 << 20
)

var vectorWALBufPool = sync.Pool{
	New: func() any {
		return bytes.NewBuffer(make([]byte, 0, 4096))
	},
}

func canEncodeBinaryWAL(entry walEntry) bool {
	if len(entry.ID) > 65535 {
		return false
	}
	if entry.Op == "upsert" {
		if entry.Record == nil || len(entry.Record.Metadata) > 65535 {
			return false
		}
		for k, v := range entry.Record.Metadata {
			if len(k) > 65535 || len(v) > 65535 {
				return false
			}
		}
	}
	return entry.Op == "upsert" || entry.Op == "delete"
}

func appendFramedWALEntry(dst *bytes.Buffer, entry walEntry) error {
	if !canEncodeBinaryWAL(entry) {
		payload, err := json.Marshal(entry)
		if err != nil {
			return err
		}
		var hdr [8]byte
		binary.BigEndian.PutUint32(hdr[:4], uint32(len(payload)))
		binary.BigEndian.PutUint32(hdr[4:8], crc32.ChecksumIEEE(payload))
		_, _ = dst.Write(hdr[:])
		_, _ = dst.Write(payload)
		return nil
	}

	frameStart := dst.Len()
	var hdr [8]byte
	_, _ = dst.Write(hdr[:]) // reserve [len][crc32]
	payloadStart := dst.Len()

	_ = dst.WriteByte(walBinaryMagic)
	var scratch [4]byte
	if entry.Op == "delete" {
		_ = dst.WriteByte(walOpDeleteBin)
		binary.BigEndian.PutUint16(scratch[:2], uint16(len(entry.ID)))
		_, _ = dst.Write(scratch[:2])
		_, _ = dst.WriteString(entry.ID)
	} else {
		rec := entry.Record
		_ = dst.WriteByte(walOpUpsertBin)
		binary.BigEndian.PutUint16(scratch[:2], uint16(len(entry.ID)))
		_, _ = dst.Write(scratch[:2])
		_, _ = dst.WriteString(entry.ID)

		binary.BigEndian.PutUint32(scratch[:4], uint32(len(rec.Vector)))
		_, _ = dst.Write(scratch[:4])
		for _, f := range rec.Vector {
			binary.LittleEndian.PutUint32(scratch[:4], math.Float32bits(f))
			_, _ = dst.Write(scratch[:4])
		}

		binary.BigEndian.PutUint16(scratch[:2], uint16(len(rec.Metadata)))
		_, _ = dst.Write(scratch[:2])
		for k, v := range rec.Metadata {
			binary.BigEndian.PutUint16(scratch[:2], uint16(len(k)))
			_, _ = dst.Write(scratch[:2])
			_, _ = dst.WriteString(k)
			binary.BigEndian.PutUint16(scratch[:2], uint16(len(v)))
			_, _ = dst.Write(scratch[:2])
			_, _ = dst.WriteString(v)
		}
	}

	raw := dst.Bytes()
	payload := raw[payloadStart:]
	binary.BigEndian.PutUint32(raw[frameStart:frameStart+4], uint32(len(payload)))
	binary.BigEndian.PutUint32(raw[frameStart+4:frameStart+8], crc32.ChecksumIEEE(payload))
	return nil
}

func decodeBinaryWALPayload(payload []byte) (walEntry, error) {
	if len(payload) < 4 || payload[0] != walBinaryMagic {
		return walEntry{}, ErrCorruptWAL
	}
	op := payload[1]
	idLen := int(binary.BigEndian.Uint16(payload[2:4]))
	pos := 4
	if pos+idLen > len(payload) {
		return walEntry{}, ErrCorruptWAL
	}
	id := string(payload[pos : pos+idLen])
	pos += idLen

	switch op {
	case walOpDeleteBin:
		if pos != len(payload) {
			return walEntry{}, ErrCorruptWAL
		}
		return walEntry{Op: "delete", ID: id}, nil

	case walOpUpsertBin:
		if pos+4 > len(payload) {
			return walEntry{}, ErrCorruptWAL
		}
		dim := int(binary.BigEndian.Uint32(payload[pos : pos+4]))
		pos += 4
		if dim <= 0 || dim > (maxWALFrameSize/4) || pos+dim*4+2 > len(payload) {
			return walEntry{}, ErrCorruptWAL
		}
		vec := make([]float32, dim)
		for i := 0; i < dim; i++ {
			vec[i] = math.Float32frombits(binary.LittleEndian.Uint32(payload[pos : pos+4]))
			pos += 4
		}
		metaCount := int(binary.BigEndian.Uint16(payload[pos : pos+2]))
		pos += 2
		var meta map[string]string
		if metaCount > 0 {
			meta = make(map[string]string, metaCount)
			for i := 0; i < metaCount; i++ {
				if pos+2 > len(payload) {
					return walEntry{}, ErrCorruptWAL
				}
				kLen := int(binary.BigEndian.Uint16(payload[pos : pos+2]))
				pos += 2
				if pos+kLen+2 > len(payload) {
					return walEntry{}, ErrCorruptWAL
				}
				k := string(payload[pos : pos+kLen])
				pos += kLen
				vLen := int(binary.BigEndian.Uint16(payload[pos : pos+2]))
				pos += 2
				if pos+vLen > len(payload) {
					return walEntry{}, ErrCorruptWAL
				}
				v := string(payload[pos : pos+vLen])
				pos += vLen
				meta[k] = v
			}
		}
		if pos != len(payload) {
			return walEntry{}, ErrCorruptWAL
		}
		return walEntry{
			Op: "upsert",
			ID: id,
			Record: &Record{
				ID:       id,
				Vector:   vec,
				Metadata: meta,
			},
		}, nil

	default:
		return walEntry{}, ErrCorruptWAL
	}
}

func (idx *Index) loadSnapshotAndWAL() error {
	snapPath := filepath.Join(idx.dir, "vectors.snapshot.json")
	if raw, err := os.ReadFile(snapPath); err == nil && len(raw) > 0 {
		var records []Record
		if err := json.Unmarshal(raw, &records); err != nil {
			return err
		}
		for _, r := range records {
			_ = idx.insertInMemory(r)
		}
	}

	walPath := filepath.Join(idx.dir, "vectors.wal")
	f, err := os.OpenFile(walPath, os.O_RDWR, 0o644)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	defer f.Close()

	stat, err := f.Stat()
	if err != nil {
		return err
	}
	fileSize := stat.Size()
	br := bufio.NewReaderSize(f, 64*1024)
	var offset int64
	var hdr [8]byte
	var payloadBuf []byte

	for offset < fileSize {
		if _, err := io.ReadFull(br, hdr[:]); err != nil {
			_ = f.Truncate(offset)
			return nil
		}
		length := binary.BigEndian.Uint32(hdr[:4])
		expectedCRC := binary.BigEndian.Uint32(hdr[4:8])
		if length == 0 || length > maxWALFrameSize {
			return ErrCorruptWAL
		}
		if cap(payloadBuf) < int(length) {
			payloadBuf = make([]byte, length)
		} else {
			payloadBuf = payloadBuf[:length]
		}
		n, err := io.ReadFull(br, payloadBuf)
		if err != nil || uint32(n) < length {
			_ = f.Truncate(offset)
			return nil
		}
		if crc32.ChecksumIEEE(payloadBuf) != expectedCRC {
			if offset+8+int64(length) < fileSize {
				return ErrCorruptWAL
			}
			_ = f.Truncate(offset)
			return nil
		}
		var entry walEntry
		if payloadBuf[0] == walBinaryMagic {
			entry, err = decodeBinaryWALPayload(payloadBuf)
			if err != nil {
				return ErrCorruptWAL
			}
		} else if err := json.Unmarshal(payloadBuf, &entry); err != nil {
			return ErrCorruptWAL
		}
		switch entry.Op {
		case "upsert":
			if entry.Record != nil {
				_ = idx.insertInMemory(*entry.Record)
			}
		case "delete":
			idx.deleteInMemory(entry.ID)
		}
		offset += 8 + int64(length)
	}
	return nil
}

func (idx *Index) appendWAL(entry walEntry) error {
	if idx.walFile == nil {
		return nil
	}
	buf := vectorWALBufPool.Get().(*bytes.Buffer)
	buf.Reset()
	defer func() {
		if buf.Cap() <= 1<<20 {
			vectorWALBufPool.Put(buf)
		}
	}()
	if err := appendFramedWALEntry(buf, entry); err != nil {
		return err
	}
	if _, err := idx.walFile.Write(buf.Bytes()); err != nil {
		return err
	}
	return idx.walFile.Sync()
}

func deterministicLevel(id string, m int) int {
	sum := sha256.Sum256([]byte("hnsw-level:" + id))
	u := binary.BigEndian.Uint32(sum[:4])
	if u == 0 {
		u = 1
	}
	prob := float64(u) / float64(math.MaxUint32)
	mult := 1.0 / math.Log(float64(maxInt(m, 2)))
	lvl := int(-math.Log(prob) * mult)
	if lvl > 8 {
		lvl = 8
	}
	return lvl
}

// Upsert inserts or updates a vector Record in the Index.
func (idx *Index) Upsert(rec Record) error {
	id := strings.TrimSpace(rec.ID)
	if id == "" {
		return ErrEmptyRecordID
	}
	if len(rec.Vector) == 0 {
		return ErrInvalidDimension
	}
	rec.ID = id

	idx.mu.Lock()
	if idx.closed {
		idx.mu.Unlock()
		return ErrIndexClosed
	}
	if idx.opts.Dimension > 0 && len(rec.Vector) != idx.opts.Dimension {
		idx.mu.Unlock()
		return ErrInvalidDimension
	}
	if err := idx.appendWAL(walEntry{Op: "upsert", ID: id, Record: &rec}); err != nil {
		idx.mu.Unlock()
		return err
	}
	if err := idx.insertInMemory(rec); err != nil {
		idx.mu.Unlock()
		return err
	}
	idx.seq++
	now := time.Now().UnixNano()
	shard := ShardForID(id, idx.shardCfg.TotalShards)
	idx.versions[id] = RecordVersion{
		Clock:             idx.seq,
		UpdatedAtUnixNano: now,
		OriginNodeID:      idx.nodeID,
		Shard:             shard,
	}
	delete(idx.tombstones, id)
	idx.watermarks[idx.nodeID] = idx.seq
	recCopy := cloneRecord(rec)
	delta := VectorReplicationDelta{
		OriginNodeID:      idx.nodeID,
		Seq:               idx.seq,
		Op:                "upsert",
		ID:                id,
		Record:            &recCopy,
		Shard:             shard,
		UpdatedAtUnixNano: now,
	}
	delta.Checksum = ComputeVectorDeltaChecksum(delta)
	hub := idx.replHub
	idx.mu.Unlock()

	if hub != nil {
		hub.publish(context.Background(), delta)
	}
	return nil
}

// UpsertBatch inserts or updates multiple Records atomically under a single WAL write and fsync.
func (idx *Index) UpsertBatch(records []Record) error {
	if len(records) == 0 {
		return nil
	}

	cleaned := make([]Record, len(records))
	batchDim := 0
	for i, rec := range records {
		id := strings.TrimSpace(rec.ID)
		if id == "" {
			return ErrEmptyRecordID
		}
		if len(rec.Vector) == 0 {
			return ErrInvalidDimension
		}
		if batchDim == 0 {
			batchDim = len(rec.Vector)
		} else if len(rec.Vector) != batchDim {
			return ErrInvalidDimension
		}
		rec.ID = id
		cleaned[i] = rec
	}

	idx.mu.Lock()
	if idx.closed {
		idx.mu.Unlock()
		return ErrIndexClosed
	}
	if idx.opts.Dimension > 0 && batchDim != idx.opts.Dimension {
		idx.mu.Unlock()
		return ErrInvalidDimension
	}

	if idx.walFile != nil {
		buf := vectorWALBufPool.Get().(*bytes.Buffer)
		buf.Reset()
		for i := range cleaned {
			if err := appendFramedWALEntry(buf, walEntry{Op: "upsert", ID: cleaned[i].ID, Record: &cleaned[i]}); err != nil {
				idx.mu.Unlock()
				return err
			}
		}
		_, writeErr := idx.walFile.Write(buf.Bytes())
		if buf.Cap() <= 1<<20 {
			vectorWALBufPool.Put(buf)
		}
		if writeErr != nil {
			idx.mu.Unlock()
			return writeErr
		}
		if syncErr := idx.walFile.Sync(); syncErr != nil {
			idx.mu.Unlock()
			return syncErr
		}
	}

	now := time.Now().UnixNano()
	hub := idx.replHub
	var deltas []VectorReplicationDelta
	if hub != nil {
		deltas = make([]VectorReplicationDelta, 0, len(cleaned))
	}

	for _, rec := range cleaned {
		if err := idx.insertInMemory(rec); err != nil {
			idx.mu.Unlock()
			return err
		}
		idx.seq++
		shard := ShardForID(rec.ID, idx.shardCfg.TotalShards)
		idx.versions[rec.ID] = RecordVersion{
			Clock:             idx.seq,
			UpdatedAtUnixNano: now,
			OriginNodeID:      idx.nodeID,
			Shard:             shard,
		}
		delete(idx.tombstones, rec.ID)
		idx.watermarks[idx.nodeID] = idx.seq
		if hub != nil {
			recCopy := cloneRecord(rec)
			d := VectorReplicationDelta{
				OriginNodeID:      idx.nodeID,
				Seq:               idx.seq,
				Op:                "upsert",
				ID:                rec.ID,
				Record:            &recCopy,
				Shard:             shard,
				UpdatedAtUnixNano: now,
			}
			d.Checksum = ComputeVectorDeltaChecksum(d)
			deltas = append(deltas, d)
		}
	}
	idx.mu.Unlock()

	if hub != nil {
		for _, d := range deltas {
			hub.publish(context.Background(), d)
		}
	}
	return nil
}

// Get returns a cloned Record by ID if present.
func (idx *Index) Get(id string) (Record, bool) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	n, ok := idx.nodes[strings.TrimSpace(id)]
	if !ok || n == nil {
		return Record{}, false
	}
	vec := n.effectiveVector()
	vecCopy := make([]float32, len(vec))
	copy(vecCopy, vec)
	metaCopy := make(map[string]string, len(n.Metadata))
	for k, v := range n.Metadata {
		metaCopy[k] = v
	}
	return Record{
		ID:       n.ID,
		Vector:   vecCopy,
		Metadata: metaCopy,
	}, true
}

func (idx *Index) insertInMemory(rec Record) error {
	if idx.opts.Dimension == 0 {
		idx.opts.Dimension = len(rec.Vector)
	} else if len(rec.Vector) != idx.opts.Dimension {
		return ErrInvalidDimension
	}
	if _, exists := idx.nodes[rec.ID]; exists {
		idx.deleteInMemory(rec.ID)
	}

	vecCopy := make([]float32, len(rec.Vector))
	copy(vecCopy, rec.Vector)
	metaCopy := make(map[string]string, len(rec.Metadata))
	for k, v := range rec.Metadata {
		metaCopy[k] = v
	}

	lvl := deterministicLevel(rec.ID, idx.opts.M)
	node := &hnswNode{
		ID:       rec.ID,
		Metadata: metaCopy,
		Level:    lvl,
		Links:    make([][]string, lvl+1),
	}
	if idx.opts.QuantizeSQ8 {
		sq := QuantizeSQ8(vecCopy)
		node.SQ8 = &sq
	} else {
		node.Vector = vecCopy
	}

	if idx.entryID == "" || len(idx.nodes) == 0 {
		idx.nodes[node.ID] = node
		idx.entryID = node.ID
		idx.maxLayer = lvl
		return nil
	}

	currID := idx.entryID
	currSim := idx.nodes[currID].similarityTo(idx.opts.Metric, vecCopy)

	// Greedy descent from top layer down to lvl+1
	for l := idx.maxLayer; l > lvl; l-- {
		changed := true
		for changed {
			changed = false
			curNode := idx.nodes[currID]
			if curNode == nil || l >= len(curNode.Links) {
				break
			}
			for _, nbID := range curNode.Links[l] {
				nb := idx.nodes[nbID]
				if nb == nil {
					continue
				}
				sim := nb.similarityTo(idx.opts.Metric, vecCopy)
				if sim > currSim {
					currSim = sim
					currID = nbID
					changed = true
				}
			}
		}
	}

	// Connect neighbors on layers min(lvl, maxLayer) .. 0
	topConnect := lvl
	if idx.maxLayer < topConnect {
		topConnect = idx.maxLayer
	}
	idx.nodes[node.ID] = node
	for l := topConnect; l >= 0; l-- {
		candidates := idx.searchLayerLocked(vecCopy, currID, idx.opts.EfConstruction, l)
		maxM := idx.opts.M
		if len(candidates) > maxM {
			candidates = candidates[:maxM]
		}
		for _, c := range candidates {
			if c.ID == node.ID {
				continue
			}
			node.Links[l] = appendUnique(node.Links[l], c.ID, maxM*2)
			if nb := idx.nodes[c.ID]; nb != nil && l < len(nb.Links) {
				nb.Links[l] = appendUnique(nb.Links[l], node.ID, maxM*2)
			}
		}
		if len(candidates) > 0 {
			currID = candidates[0].ID
		}
	}

	if lvl > idx.maxLayer {
		idx.maxLayer = lvl
		idx.entryID = node.ID
	}
	return nil
}

func appendUnique(list []string, id string, capLimit int) []string {
	for _, existing := range list {
		if existing == id {
			return list
		}
	}
	if len(list) >= capLimit {
		return list
	}
	return append(list, id)
}

func (idx *Index) searchLayerLocked(query []float32, entryID string, ef int, layer int) []Hit {
	visited := make(map[string]bool, ef*2)
	var frontier []Hit
	var results []Hit

	entryNode := idx.nodes[entryID]
	if entryNode == nil {
		return nil
	}
	startSim := entryNode.similarityTo(idx.opts.Metric, query)
	visited[entryID] = true
	startHit := Hit{ID: entryID, Score: startSim, Metadata: entryNode.Metadata}
	frontier = append(frontier, startHit)
	results = append(results, startHit)

	cmpHitDesc := func(a, b Hit) int {
		if a.Score != b.Score {
			if a.Score > b.Score {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.ID, b.ID)
	}

	for len(frontier) > 0 {
		// Pop highest similarity from frontier without reflect.Swapper allocations
		bestIdx := 0
		for i := 1; i < len(frontier); i++ {
			if frontier[i].Score > frontier[bestIdx].Score {
				bestIdx = i
			}
		}
		curr := frontier[bestIdx]
		frontier[bestIdx] = frontier[len(frontier)-1]
		frontier = frontier[:len(frontier)-1]

		if len(results) >= ef {
			slices.SortFunc(results, cmpHitDesc)
			if curr.Score < results[ef-1].Score {
				break
			}
		}

		curNode := idx.nodes[curr.ID]
		if curNode == nil || layer >= len(curNode.Links) {
			continue
		}
		for _, nbID := range curNode.Links[layer] {
			if visited[nbID] {
				continue
			}
			visited[nbID] = true
			nb := idx.nodes[nbID]
			if nb == nil {
				continue
			}
			sim := nb.similarityTo(idx.opts.Metric, query)
			h := Hit{ID: nbID, Score: sim, Metadata: nb.Metadata}
			frontier = append(frontier, h)
			results = append(results, h)
		}
	}

	slices.SortFunc(results, cmpHitDesc)
	if len(results) > ef {
		results = results[:ef]
	}
	return results
}

// Delete removes a vector Record by ID.
func (idx *Index) Delete(id string) error {
	cleanID := strings.TrimSpace(id)
	if cleanID == "" {
		return nil
	}
	idx.mu.Lock()
	if idx.closed {
		idx.mu.Unlock()
		return ErrIndexClosed
	}
	if _, exists := idx.nodes[cleanID]; !exists {
		idx.mu.Unlock()
		return nil
	}
	if err := idx.appendWAL(walEntry{Op: "delete", ID: cleanID}); err != nil {
		idx.mu.Unlock()
		return err
	}
	idx.deleteInMemory(cleanID)
	idx.seq++
	now := time.Now().UnixNano()
	shard := ShardForID(cleanID, idx.shardCfg.TotalShards)
	delete(idx.versions, cleanID)
	idx.tombstones[cleanID] = RecordVersion{
		Clock:             idx.seq,
		UpdatedAtUnixNano: now,
		OriginNodeID:      idx.nodeID,
		Shard:             shard,
		Removed:           true,
	}
	idx.watermarks[idx.nodeID] = idx.seq
	delta := VectorReplicationDelta{
		OriginNodeID:      idx.nodeID,
		Seq:               idx.seq,
		Op:                "delete",
		ID:                cleanID,
		Shard:             shard,
		UpdatedAtUnixNano: now,
	}
	delta.Checksum = ComputeVectorDeltaChecksum(delta)
	hub := idx.replHub
	idx.mu.Unlock()

	if hub != nil {
		hub.publish(context.Background(), delta)
	}
	return nil
}

func (idx *Index) deleteInMemory(id string) {
	delete(idx.nodes, id)
	if idx.bm25 != nil {
		idx.bm25.removeDoc(id)
	}
	for _, n := range idx.nodes {
		for l := range n.Links {
			filtered := n.Links[l][:0]
			for _, nbID := range n.Links[l] {
				if nbID != id {
					filtered = append(filtered, nbID)
				}
			}
			n.Links[l] = filtered
		}
	}
	if idx.entryID == id {
		idx.entryID = ""
		idx.maxLayer = 0
		for k, n := range idx.nodes {
			if idx.entryID == "" || n.Level > idx.maxLayer {
				idx.entryID = k
				idx.maxLayer = n.Level
			}
		}
	}
}

// Search executes an HNSW or exact nearest-neighbor search with optional metadata filtering.
func (idx *Index) Search(req SearchRequest) ([]Hit, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if idx.closed {
		return nil, ErrIndexClosed
	}
	if len(req.Vector) == 0 || (idx.opts.Dimension > 0 && len(req.Vector) != idx.opts.Dimension) {
		return nil, ErrInvalidDimension
	}
	topK := req.TopK
	if topK <= 0 {
		topK = 10
	}
	if len(idx.nodes) == 0 {
		return nil, nil
	}

	// Use HNSW graph traversal when unfiltered and index is larger than EfSearch,
	// falling back to exact scan when filtered or small so filtered recall is 100%.
	var candidates []Hit
	if !req.Exact && len(req.Filter) == 0 && len(idx.nodes) > idx.opts.EfSearch*2 && idx.entryID != "" {
		currID := idx.entryID
		currSim := idx.nodes[currID].similarityTo(idx.opts.Metric, req.Vector)
		for l := idx.maxLayer; l > 0; l-- {
			changed := true
			for changed {
				changed = false
				curNode := idx.nodes[currID]
				if curNode == nil || l >= len(curNode.Links) {
					break
				}
				for _, nbID := range curNode.Links[l] {
					nb := idx.nodes[nbID]
					if nb == nil {
						continue
					}
					sim := nb.similarityTo(idx.opts.Metric, req.Vector)
					if sim > currSim {
						currSim = sim
						currID = nbID
						changed = true
					}
				}
			}
		}
		ef := maxInt(idx.opts.EfSearch, topK*2)
		candidates = idx.searchLayerLocked(req.Vector, currID, ef, 0)
	} else {
		candidates = make([]Hit, 0, len(idx.nodes))
		for _, node := range idx.nodes {
			if !matchesFilter(node.Metadata, req.Filter) {
				continue
			}
			sim := node.similarityTo(idx.opts.Metric, req.Vector)
			if req.MinScore != 0 && sim < req.MinScore {
				continue
			}
			candidates = append(candidates, Hit{
				ID:       node.ID,
				Score:    sim,
				Metadata: node.Metadata,
			})
		}
		sort.Slice(candidates, func(i, j int) bool {
			if candidates[i].Score != candidates[j].Score {
				return candidates[i].Score > candidates[j].Score
			}
			return candidates[i].ID < candidates[j].ID
		})
	}

	out := make([]Hit, 0, minInt(topK, len(candidates)))
	for _, h := range candidates {
		if !matchesFilter(h.Metadata, req.Filter) {
			continue
		}
		if req.MinScore != 0 && h.Score < req.MinScore {
			continue
		}
		ver := idx.versions[h.ID]
		h.Shard = ver.Shard
		if ver.OriginNodeID != "" {
			h.OriginNodeID = ver.OriginNodeID
		} else if idx.nodeID != "node-local" {
			h.OriginNodeID = idx.nodeID
		}
		out = append(out, h)
		if len(out) >= topK {
			break
		}
	}
	return out, nil
}

func matchesFilter(meta, filter map[string]string) bool {
	if len(filter) == 0 {
		return true
	}
	if len(meta) == 0 {
		return false
	}
	for k, want := range filter {
		if meta[k] != want {
			return false
		}
	}
	return true
}

// Stats returns a snapshot of the Index's current metrics.
func (idx *Index) Stats() Stats {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return Stats{
		Count:       len(idx.nodes),
		Dimension:   idx.opts.Dimension,
		Metric:      idx.opts.Metric,
		MaxLayer:    idx.maxLayer,
		QuantizeSQ8: idx.opts.QuantizeSQ8,
		Persistent:  idx.dir != "",
	}
}

// Compact writes an atomic snapshot of all stored vectors and truncates the WAL.
func (idx *Index) Compact() error {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	if idx.closed {
		return ErrIndexClosed
	}
	if idx.dir == "" {
		return nil
	}
	records := make([]Record, 0, len(idx.nodes))
	for _, n := range idx.nodes {
		records = append(records, Record{
			ID:       n.ID,
			Vector:   n.effectiveVector(),
			Metadata: n.Metadata,
		})
	}
	sort.Slice(records, func(i, j int) bool { return records[i].ID < records[j].ID })
	raw, err := json.Marshal(records)
	if err != nil {
		return err
	}
	tmpPath := filepath.Join(idx.dir, "vectors.snapshot.json.tmp")
	finalPath := filepath.Join(idx.dir, "vectors.snapshot.json")
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		return err
	}
	if idx.walFile != nil {
		if err := idx.walFile.Truncate(0); err != nil {
			return err
		}
		_, _ = idx.walFile.Seek(0, 0)
		return idx.walFile.Sync()
	}
	return nil
}

// Close closes the underlying WAL file if open.
func (idx *Index) Close() error {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	if idx.closed {
		return nil
	}
	idx.closed = true
	if idx.walFile != nil {
		err := idx.walFile.Close()
		idx.walFile = nil
		return err
	}
	return nil
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
