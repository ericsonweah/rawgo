package tsdb

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

var (
	// ErrInvalidRollupRule indicates a RollupRule is missing a name, source metric, or positive step_ms.
	ErrInvalidRollupRule = errors.New("tsdb: invalid rollup rule")
)

// RollupRule defines a materialized multi-resolution downsampling rule over matching raw series.
// Sealed windows of width StepMs are aggregated into Gorilla-compressed target series
// (<TargetPrefix>:<agg>{...,__rollup_step="<StepMs>ms"}) and persisted via the WAL when enabled.
type RollupRule struct {
	Name           string         `json:"name"`
	SourceMetric   string         `json:"source_metric"`
	Matchers       []LabelMatcher `json:"matchers,omitempty"`
	StepMs         int64          `json:"step_ms"`
	TargetPrefix   string         `json:"target_prefix,omitempty"`
	Aggregations   []string       `json:"aggregations,omitempty"`
	RawRetentionMs int64          `json:"raw_retention_ms,omitempty"`
}

// RollupCompactionResult summarizes an incremental MaterializeRollups execution pass.
type RollupCompactionResult struct {
	RulesEvaluated    int `json:"rules_evaluated"`
	WindowsMaterialized int `json:"windows_materialized"`
	SamplesWritten    int `json:"samples_written"`
	RawSamplesPruned  int `json:"raw_samples_pruned"`
}

// CompactionReport summarizes out-of-order Gorilla chunk compaction across an Engine.
type CompactionReport struct {
	SeriesCompacted   int `json:"series_compacted"`
	ChunksBefore      int `json:"chunks_before"`
	ChunksAfter       int `json:"chunks_after"`
	BytesBefore       int `json:"bytes_before"`
	BytesAfter        int `json:"bytes_after"`
	DuplicatesRemoved int `json:"duplicates_removed"`
}

type rollupRuleState struct {
	rule              RollupRule
	watermarkBySeries map[string]int64 // sourceSeriesKey -> next unmaterialized bucket start ms
}

var defaultRollupAggs = []string{"min", "max", "sum", "count", "avg"}

func normalizeRollupRule(r RollupRule) (RollupRule, error) {
	r.Name = strings.TrimSpace(r.Name)
	r.SourceMetric = strings.TrimSpace(r.SourceMetric)
	r.TargetPrefix = strings.TrimSpace(r.TargetPrefix)
	if r.Name == "" || r.SourceMetric == "" || r.StepMs <= 0 {
		return RollupRule{}, ErrInvalidRollupRule
	}
	if r.TargetPrefix == "" {
		r.TargetPrefix = r.SourceMetric + ":rollup"
	}
	if len(r.Aggregations) == 0 {
		r.Aggregations = append([]string(nil), defaultRollupAggs...)
	} else {
		cleaned := make([]string, 0, len(r.Aggregations))
		seen := make(map[string]struct{}, len(r.Aggregations))
		for _, a := range r.Aggregations {
			na := strings.ToLower(strings.TrimSpace(a))
			switch na {
			case "min", "max", "sum", "count", "avg":
				if _, dup := seen[na]; !dup {
					seen[na] = struct{}{}
					cleaned = append(cleaned, na)
				}
			default:
				return RollupRule{}, fmt.Errorf("%w: unsupported aggregation %q", ErrInvalidRollupRule, a)
			}
		}
		if len(cleaned) == 0 {
			return RollupRule{}, ErrInvalidRollupRule
		}
		r.Aggregations = cleaned
	}
	return r, nil
}

// RegisterRollupRule registers or updates a named multi-resolution RollupRule on the Engine.
func (e *Engine) RegisterRollupRule(rule RollupRule) error {
	if e.closed.Load() {
		return ErrEngineClosed
	}
	norm, err := normalizeRollupRule(rule)
	if err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.rollupRules == nil {
		e.rollupRules = make(map[string]*rollupRuleState)
	}
	if existing, ok := e.rollupRules[norm.Name]; ok {
		existing.rule = norm
		return nil
	}
	e.rollupRules[norm.Name] = &rollupRuleState{
		rule:              norm,
		watermarkBySeries: make(map[string]int64),
	}
	return nil
}

// ListRollupRules returns all registered RollupRules sorted by name.
func (e *Engine) ListRollupRules() []RollupRule {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if len(e.rollupRules) == 0 {
		return nil
	}
	names := make([]string, 0, len(e.rollupRules))
	for name := range e.rollupRules {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]RollupRule, len(names))
	for i, n := range names {
		out[i] = e.rollupRules[n].rule
	}
	return out
}

// MaterializeRollups incrementally materializes all sealed rollup buckets with window end <= upToMs
// across every registered RollupRule, writing Gorilla-compressed rollup series (and WAL records if enabled),
// and optionally pruning raw samples older than upToMs - RawRetentionMs on each source metric.
func (e *Engine) MaterializeRollups(upToMs int64) (RollupCompactionResult, error) {
	if e.closed.Load() {
		return RollupCompactionResult{}, ErrEngineClosed
	}

	type pendingRollupBatch struct {
		ruleName   string
		sourceKey  string
		newWM      int64
		windowsCnt int
		samples    []BatchSample
	}

	e.mu.RLock()
	if len(e.rollupRules) == 0 {
		e.mu.RUnlock()
		return RollupCompactionResult{}, nil
	}
	ruleNames := make([]string, 0, len(e.rollupRules))
	for name := range e.rollupRules {
		ruleNames = append(ruleNames, name)
	}
	sort.Strings(ruleNames)

	var pending []pendingRollupBatch
	var retentionTargets []struct {
		metric   string
		cutoffMs int64
	}

	for _, rName := range ruleNames {
		st := e.rollupRules[rName]
		rule := st.rule
		// Only materialize sealed windows [bStart, bStart+StepMs) where bStart+StepMs <= upToMs.
		maxSealedStart := ((upToMs / rule.StepMs) - 1) * rule.StepMs
		if upToMs < rule.StepMs {
			continue
		}
		stepLabel := strconv.FormatInt(rule.StepMs, 10) + "ms"
		matched := e.selectSeriesLocked(rule.SourceMetric, rule.Matchers)
		for _, srcTS := range matched {
			wm, hasWM := st.watermarkBySeries[srcTS.SeriesKey]
			if !hasWM {
				// Recover watermark automatically from existing materialized target series after WAL restart.
				probeMetric := rule.TargetPrefix + ":" + rule.Aggregations[0]
				probeLabels := make(map[string]string, len(srcTS.Labels)+1)
				for k, v := range srcTS.Labels {
					probeLabels[k] = v
				}
				probeLabels["__rollup_step"] = stepLabel
				probeKey, _ := canonicalSeriesKey(probeMetric, probeLabels)
				if existingTarget, ok := e.seriesByKey[probeKey]; ok && existingTarget.hasLast {
					wm = existingTarget.lastSample.TimestampMs + rule.StepMs
					hasWM = true
				}
			}
			minQueryMs := int64(math.MinInt64)
			if hasWM {
				minQueryMs = wm
			}
			maxQueryMs := maxSealedStart + rule.StepMs - 1
			if minQueryMs > maxQueryMs {
				continue
			}

			rawSamples, err := srcTS.allSamplesBoundedLocked(minQueryMs, maxQueryMs, nil)
			if err != nil || len(rawSamples) == 0 {
				continue
			}

			buckets := make(map[int64]*RollupPoint)
			var bKeys []int64
			for _, s := range rawSamples {
				bStart := (s.TimestampMs / rule.StepMs) * rule.StepMs
				if hasWM && bStart < wm {
					continue
				}
				if bStart > maxSealedStart {
					continue
				}
				rp, ok := buckets[bStart]
				if !ok {
					rp = &RollupPoint{
						WindowStartMs: bStart,
						Min:           s.Value,
						Max:           s.Value,
					}
					buckets[bStart] = rp
					bKeys = append(bKeys, bStart)
				}
				if s.Value < rp.Min {
					rp.Min = s.Value
				}
				if s.Value > rp.Max {
					rp.Max = s.Value
				}
				rp.Sum += s.Value
				rp.Count++
				rp.Avg = rp.Sum / float64(rp.Count)
			}
			if len(bKeys) == 0 {
				continue
			}
			sort.Slice(bKeys, func(i, j int) bool { return bKeys[i] < bKeys[j] })

			targetLabels := make(map[string]string, len(srcTS.Labels)+1)
			for k, v := range srcTS.Labels {
				targetLabels[k] = v
			}
			targetLabels["__rollup_step"] = stepLabel

			outBatch := make([]BatchSample, 0, len(bKeys)*len(rule.Aggregations))
			for _, bk := range bKeys {
				rp := buckets[bk]
				for _, agg := range rule.Aggregations {
					var val float64
					switch agg {
					case "min":
						val = rp.Min
					case "max":
						val = rp.Max
					case "sum":
						val = rp.Sum
					case "count":
						val = float64(rp.Count)
					case "avg":
						val = rp.Avg
					}
					outBatch = append(outBatch, BatchSample{
						Metric:      rule.TargetPrefix + ":" + agg,
						Labels:      targetLabels,
						TimestampMs: bk,
						Value:       val,
					})
				}
			}
			lastBucket := bKeys[len(bKeys)-1]
			pending = append(pending, pendingRollupBatch{
				ruleName:   rName,
				sourceKey:  srcTS.SeriesKey,
				newWM:      lastBucket + rule.StepMs,
				windowsCnt: len(bKeys),
				samples:    outBatch,
			})
		}

		if rule.RawRetentionMs > 0 && upToMs > rule.RawRetentionMs {
			retentionTargets = append(retentionTargets, struct {
				metric   string
				cutoffMs int64
			}{
				metric:   rule.SourceMetric,
				cutoffMs: upToMs - rule.RawRetentionMs,
			})
		}
	}
	e.mu.RUnlock()

	res := RollupCompactionResult{
		RulesEvaluated: len(ruleNames),
	}

	var allWrites []BatchSample
	for _, p := range pending {
		res.WindowsMaterialized += p.windowsCnt
		allWrites = append(allWrites, p.samples...)
	}
	if len(allWrites) > 0 {
		if err := e.IngestBatch(allWrites); err != nil {
			return res, err
		}
		res.SamplesWritten = len(allWrites)
	}

	e.mu.Lock()
	for _, p := range pending {
		if st, ok := e.rollupRules[p.ruleName]; ok {
			if p.newWM > st.watermarkBySeries[p.sourceKey] {
				st.watermarkBySeries[p.sourceKey] = p.newWM
			}
		}
	}
	for _, rt := range retentionTargets {
		res.RawSamplesPruned += e.applyMetricRetentionLocked(rt.metric, rt.cutoffMs)
	}
	e.mu.Unlock()

	return res, nil
}

// CompactMetricRetention prunes samples older than cutoffMs ONLY for series belonging to metric,
// preserving downsampled rollup series on sibling metric names.
func (e *Engine) CompactMetricRetention(metric string, cutoffMs int64) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.applyMetricRetentionLocked(strings.TrimSpace(metric), cutoffMs)
}

func (e *Engine) applyMetricRetentionLocked(metric string, cutoffMs int64) int {
	sKeys := e.metricSeries[metric]
	if len(sKeys) == 0 {
		return 0
	}
	dropped := 0
	for sKey := range sKeys {
		ts := e.seriesByKey[sKey]
		if ts == nil {
			continue
		}
		var keptChunks []GorillaChunk
		for _, ch := range ts.Chunks {
			if ch.MaxTimestamp < cutoffMs {
				dropped += ch.Count
				continue
			}
			if ch.MinTimestamp < cutoffMs {
				decoded, _ := DecodeGorillaChunk(ch)
				var filtered []Sample
				for _, s := range decoded {
					if s.TimestampMs >= cutoffMs {
						filtered = append(filtered, s)
					} else {
						dropped++
					}
				}
				if len(filtered) > 0 {
					keptChunks = append(keptChunks, EncodeGorillaChunk(filtered))
				}
			} else {
				keptChunks = append(keptChunks, ch)
			}
		}
		ts.Chunks = keptChunks

		var keptSamples []Sample
		for _, s := range ts.Samples {
			if s.TimestampMs >= cutoffMs {
				keptSamples = append(keptSamples, s)
			} else {
				dropped++
			}
		}
		ts.Samples = keptSamples

		if ts.hasLast && ts.lastSample.TimestampMs < cutoffMs {
			ts.hasLast = false
			ts.lastSample = Sample{}
		}
	}
	return dropped
}

// CompactChunks merges overlapping, out-of-order, or fragmented Gorilla chunks across all series
// into sorted, timestamp-deduplicated (last-write-wins) chunks of Options.ChunkSize.
func (e *Engine) CompactChunks() CompactionReport {
	e.mu.Lock()
	defer e.mu.Unlock()

	chunkCap := e.opts.ChunkSize
	if chunkCap <= 0 {
		chunkCap = 64
	}

	var rep CompactionReport
	for _, ts := range e.seriesByKey {
		beforeChunks := len(ts.Chunks)
		beforeBytes := 0
		for _, ch := range ts.Chunks {
			beforeBytes += len(ch.Data)
		}
		rep.ChunksBefore += beforeChunks
		rep.BytesBefore += beforeBytes

		needsCompaction := len(ts.Samples) > 0
		if !needsCompaction && len(ts.Chunks) > 1 {
			for i := 0; i < len(ts.Chunks); i++ {
				if i < len(ts.Chunks)-1 && ts.Chunks[i].Count < chunkCap {
					needsCompaction = true
					break
				}
				if i > 0 && ts.Chunks[i].MinTimestamp <= ts.Chunks[i-1].MaxTimestamp {
					needsCompaction = true
					break
				}
			}
		}
		if !needsCompaction {
			rep.ChunksAfter += beforeChunks
			rep.BytesAfter += beforeBytes
			continue
		}

		var merged []Sample
		for _, ch := range ts.Chunks {
			dec, err := DecodeGorillaChunk(ch)
			if err != nil {
				continue
			}
			merged = append(merged, dec...)
		}
		merged = append(merged, ts.Samples...)
		if len(merged) == 0 {
			ts.Chunks = nil
			ts.Samples = nil
			continue
		}

		// Stable sort preserves arrival order so duplicate timestamps retain the latest write.
		sort.SliceStable(merged, func(i, j int) bool {
			return merged[i].TimestampMs < merged[j].TimestampMs
		})
		dedup := merged[:0]
		for _, s := range merged {
			if len(dedup) > 0 && dedup[len(dedup)-1].TimestampMs == s.TimestampMs {
				dedup[len(dedup)-1].Value = s.Value
				rep.DuplicatesRemoved++
			} else {
				dedup = append(dedup, s)
			}
		}

		var newChunks []GorillaChunk
		afterBytes := 0
		for off := 0; off < len(dedup); off += chunkCap {
			end := off + chunkCap
			if end > len(dedup) {
				end = len(dedup)
			}
			ch := EncodeGorillaChunk(dedup[off:end])
			afterBytes += len(ch.Data)
			newChunks = append(newChunks, ch)
		}
		ts.Chunks = newChunks
		ts.Samples = nil
		ts.lastSample = dedup[len(dedup)-1]
		ts.hasLast = true

		rep.SeriesCompacted++
		rep.ChunksAfter += len(newChunks)
		rep.BytesAfter += afterBytes
	}
	return rep
}
