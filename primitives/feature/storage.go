package feature

import (
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

type walRecord struct {
	Op   string `json:"op"` // "upsert" or "delete"
	Key  string `json:"key"`
	Flag *Flag  `json:"flag,omitempty"`
}

// Engine manages feature flag definitions, evaluations, and optional crash-safe WAL persistence.
type Engine struct {
	mu      sync.RWMutex
	flags   map[string]Flag
	dir     string
	walFile *os.File
	closed  bool
}

// NewMemory creates an in-memory feature flag Engine.
func NewMemory() *Engine {
	return &Engine{
		flags: make(map[string]Flag),
	}
}

// Open opens or creates a crash-safe durable feature flag Engine in dir using a CRC32-framed WAL
// and atomic snapshot files.
func Open(dir string) (*Engine, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	eng := &Engine{
		flags: make(map[string]Flag),
		dir:   dir,
	}
	if err := eng.loadSnapshotAndWAL(); err != nil {
		return nil, err
	}
	walPath := filepath.Join(dir, "flags.wal")
	f, err := os.OpenFile(walPath, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	eng.walFile = f
	return eng, nil
}

func (e *Engine) loadSnapshotAndWAL() error {
	snapPath := filepath.Join(e.dir, "flags.snapshot.json")
	if raw, err := os.ReadFile(snapPath); err == nil && len(raw) > 0 {
		var list []Flag
		if err := json.Unmarshal(raw, &list); err != nil {
			return err
		}
		for _, fl := range list {
			e.flags[fl.Key] = fl
		}
	}

	walPath := filepath.Join(e.dir, "flags.wal")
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
	var offset int64
	header := make([]byte, 8)
	for offset < fileSize {
		_, err := io.ReadFull(f, header)
		if err != nil {
			// Torn tail at EOF: truncate to last valid frame boundary
			_ = f.Truncate(offset)
			return nil
		}
		length := binary.BigEndian.Uint32(header[:4])
		expectedCRC := binary.BigEndian.Uint32(header[4:8])
		if length == 0 || length > 4<<20 {
			return ErrCorruptWAL
		}
		payload := make([]byte, length)
		n, err := io.ReadFull(f, payload)
		if err != nil || uint32(n) < length {
			// Torn tail payload at EOF: truncate cleanly
			_ = f.Truncate(offset)
			return nil
		}
		if crc32.ChecksumIEEE(payload) != expectedCRC {
			// If additional bytes follow, this is interior corruption -> fail closed
			if offset+8+int64(length) < fileSize {
				return ErrCorruptWAL
			}
			_ = f.Truncate(offset)
			return nil
		}
		var rec walRecord
		if err := json.Unmarshal(payload, &rec); err != nil {
			return ErrCorruptWAL
		}
		switch rec.Op {
		case "upsert":
			if rec.Flag != nil {
				e.flags[rec.Flag.Key] = *rec.Flag
			}
		case "delete":
			delete(e.flags, rec.Key)
		}
		offset += 8 + int64(length)
	}
	return nil
}

func (e *Engine) appendWAL(rec walRecord) error {
	if e.walFile == nil {
		return nil
	}
	payload, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	crc := crc32.ChecksumIEEE(payload)
	frame := make([]byte, 8+len(payload))
	binary.BigEndian.PutUint32(frame[:4], uint32(len(payload)))
	binary.BigEndian.PutUint32(frame[4:8], crc)
	copy(frame[8:], payload)
	if _, err := e.walFile.Write(frame); err != nil {
		return err
	}
	return e.walFile.Sync()
}

// Upsert registers or updates a Flag definition.
func (e *Engine) Upsert(flag Flag) error {
	if err := flag.Validate(); err != nil {
		return err
	}
	if flag.UpdatedAt.IsZero() {
		flag.UpdatedAt = time.Now().UTC()
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return ErrEngineClosed
	}
	if err := e.appendWAL(walRecord{Op: "upsert", Key: flag.Key, Flag: &flag}); err != nil {
		return err
	}
	e.flags[flag.Key] = flag
	return nil
}

// Delete removes a Flag by key.
func (e *Engine) Delete(key string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return ErrEngineClosed
	}
	if err := e.appendWAL(walRecord{Op: "delete", Key: key}); err != nil {
		return err
	}
	delete(e.flags, key)
	return nil
}

// Get retrieves a Flag definition by key.
func (e *Engine) Get(key string) (Flag, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	fl, ok := e.flags[key]
	return fl, ok
}

// ListKeys returns sorted registered flag keys.
func (e *Engine) ListKeys() []string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]string, 0, len(e.flags))
	for k := range e.flags {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Evaluate computes the deterministic EvaluationResult for flagKey under ctx.
func (e *Engine) Evaluate(flagKey string, ctx EvalContext) EvaluationResult {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.evaluateLocked(flagKey, ctx, make(map[string]bool))
}

func (e *Engine) evaluateLocked(flagKey string, ctx EvalContext, visited map[string]bool) EvaluationResult {
	now := ctx.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	fl, exists := e.flags[flagKey]
	if !exists {
		return EvaluationResult{
			FlagKey:     flagKey,
			Enabled:     false,
			Reason:      ReasonNotFound,
			EvaluatedAt: now,
		}
	}
	bucket := ComputeBucket(fl.Key, fl.Salt, ctx.SubjectKey)
	if fl.KillSwitch {
		return EvaluationResult{
			FlagKey:     fl.Key,
			Enabled:     false,
			Variant:     fl.DefaultVariant,
			Bucket:      bucket,
			Reason:      ReasonKillSwitch,
			EvaluatedAt: now,
		}
	}
	if !fl.Enabled {
		return EvaluationResult{
			FlagKey:     fl.Key,
			Enabled:     false,
			Variant:     fl.DefaultVariant,
			Bucket:      bucket,
			Reason:      ReasonDisabled,
			EvaluatedAt: now,
		}
	}
	if fl.ActiveFrom != nil && now.Before(*fl.ActiveFrom) {
		return EvaluationResult{
			FlagKey:     fl.Key,
			Enabled:     false,
			Variant:     fl.DefaultVariant,
			Bucket:      bucket,
			Reason:      ReasonScheduleInactive,
			EvaluatedAt: now,
		}
	}
	if fl.ActiveUntil != nil && now.After(*fl.ActiveUntil) {
		return EvaluationResult{
			FlagKey:     fl.Key,
			Enabled:     false,
			Variant:     fl.DefaultVariant,
			Bucket:      bucket,
			Reason:      ReasonScheduleInactive,
			EvaluatedAt: now,
		}
	}

	// Check prerequisites with cycle protection
	visited[flagKey] = true
	for _, prereqKey := range fl.Prerequisites {
		if visited[prereqKey] {
			return EvaluationResult{
				FlagKey:     fl.Key,
				Enabled:     false,
				Bucket:      bucket,
				Reason:      ReasonPrerequisiteFailed,
				EvaluatedAt: now,
			}
		}
		preRes := e.evaluateLocked(prereqKey, ctx, visited)
		if !preRes.Enabled {
			return EvaluationResult{
				FlagKey:     fl.Key,
				Enabled:     false,
				Variant:     fl.DefaultVariant,
				Bucket:      bucket,
				Reason:      ReasonPrerequisiteFailed,
				EvaluatedAt: now,
			}
		}
	}

	// Evaluate targeting rules in order
	for _, rule := range fl.Rules {
		if matchesRule(rule, ctx) {
			enabled := rule.ServeEnabled
			if rule.RolloutBasisPoints != nil {
				enabled = bucket < *rule.RolloutBasisPoints
			}
			variant := rule.ServeVariant
			var payload map[string]any
			if enabled && variant == "" {
				variant, payload = selectVariant(fl, ctx.SubjectKey)
			}
			return EvaluationResult{
				FlagKey:     fl.Key,
				Enabled:     enabled,
				Variant:     variant,
				Payload:     payload,
				Bucket:      bucket,
				Reason:      ReasonRuleMatch,
				RuleID:      rule.ID,
				EvaluatedAt: now,
			}
		}
	}

	// Evaluate percentage rollout
	if fl.RolloutBasisPoints >= 10000 {
		v, p := selectVariant(fl, ctx.SubjectKey)
		return EvaluationResult{
			FlagKey:     fl.Key,
			Enabled:     true,
			Variant:     v,
			Payload:     p,
			Bucket:      bucket,
			Reason:      ReasonDefault,
			EvaluatedAt: now,
		}
	}
	if bucket < fl.RolloutBasisPoints {
		v, p := selectVariant(fl, ctx.SubjectKey)
		return EvaluationResult{
			FlagKey:     fl.Key,
			Enabled:     true,
			Variant:     v,
			Payload:     p,
			Bucket:      bucket,
			Reason:      ReasonRolloutIncluded,
			EvaluatedAt: now,
		}
	}
	return EvaluationResult{
		FlagKey:     fl.Key,
		Enabled:     false,
		Variant:     fl.DefaultVariant,
		Bucket:      bucket,
		Reason:      ReasonRolloutExcluded,
		EvaluatedAt: now,
	}
}

// Compact writes an atomic snapshot of all flags and truncates the WAL.
func (e *Engine) Compact() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return ErrEngineClosed
	}
	if e.dir == "" {
		return nil
	}
	list := make([]Flag, 0, len(e.flags))
	for _, fl := range e.flags {
		list = append(list, fl)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Key < list[j].Key })
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	tmpPath := filepath.Join(e.dir, "flags.snapshot.json.tmp")
	finalPath := filepath.Join(e.dir, "flags.snapshot.json")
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
	if e.walFile != nil {
		if err := e.walFile.Truncate(0); err != nil {
			return err
		}
		_, _ = e.walFile.Seek(0, 0)
		return e.walFile.Sync()
	}
	return nil
}

// Close closes any underlying WAL file descriptor.
func (e *Engine) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil
	}
	e.closed = true
	if e.walFile != nil {
		err := e.walFile.Close()
		e.walFile = nil
		return err
	}
	return nil
}
