package config

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"
	"time"
)

// LayerBuilder collects configuration entries emitted by a single Source layer.
type LayerBuilder struct {
	sourceName     string
	state          *buildState
	asDefaultsOnly bool
}

// SourceName returns the diagnostic name of the current configuration source layer.
func (b *LayerBuilder) SourceName() string {
	return b.sourceName
}

// Set writes a configuration value (scalar, SecretValue, nil, slice, or nested map)
// at key inside the current layer.
func (b *LayerBuilder) Set(key string, val any) error {
	return b.setInternal(key, val, false)
}

// SetSensitive writes a configuration value and explicitly marks it sensitive.
func (b *LayerBuilder) SetSensitive(key string, val any) error {
	return b.setInternal(key, val, true)
}

func (b *LayerBuilder) setInternal(key string, val any, forceSens bool) error {
	if strings.TrimSpace(key) == "" {
		return nil
	}
	if b.asDefaultsOnly {
		flat := normalizeFlatKey(key)
		if _, exists := b.state.flat[flat]; exists {
			return nil
		}
	}
	return b.state.putKey(b.sourceName, key, val, forceSens)
}

type buildState struct {
	seq             uint64
	mapMerge        MapMergeStrategy
	sliceMerge      SliceMergeStrategy
	strictHierarchy bool
	envMapper       EnvKeyMapper

	root           map[string]entry
	flat           map[string]entry
	paths          map[string]entry
	flatToPath     map[string]string
	explicitSens   map[string]bool
	ambiguousFlats map[string]bool
}

func newBuildState(opts LoadOptions) *buildState {
	return &buildState{
		mapMerge:        opts.MapMerge,
		sliceMerge:      opts.SliceMerge,
		strictHierarchy: opts.StrictHierarchy,
		envMapper:       opts.EnvKeyMapper,
		root:            make(map[string]entry),
		flat:            make(map[string]entry),
		paths:           make(map[string]entry),
		flatToPath:      make(map[string]string),
		explicitSens:    make(map[string]bool),
		ambiguousFlats:  make(map[string]bool),
	}
}

func cloneFromSnapshot(prev *Snapshot, opts LoadOptions) *buildState {
	st := newBuildState(opts)
	if prev == nil {
		return st
	}
	for k, e := range prev.root {
		st.root[k] = e.clone()
	}
	for k, e := range prev.flat {
		st.flat[k] = e.clone()
		if e.seq > st.seq {
			st.seq = e.seq
		}
		if e.sensitive {
			st.explicitSens[k] = true
		}
	}
	for k, e := range prev.paths {
		st.paths[k] = e.clone()
	}
	for k, p := range prev.flatToPath {
		st.flatToPath[k] = p
	}
	return st
}

func (st *buildState) nextSeq() uint64 {
	st.seq++
	return st.seq
}

func (st *buildState) putKey(source, rawKey string, val any, forceSens bool) error {
	start, end := trimBoundsASCII(rawKey)
	if start >= end {
		return nil
	}
	trimmed := rawKey[start:end]

	// Fast path for flat single-segment scalar keys (e.g. "HTTP_PORT" from WithDefaults/WithEnv/WithJSONFile)
	// when no structured multi-segment path was registered for that flat key.
	if strings.IndexByte(trimmed, '.') < 0 {
		if _, isMap := toStringAnyMap(val); !isMap {
			flat := normalizeFlatKey(trimmed)
			if existingPath, ok := st.flatToPath[flat]; !ok || strings.IndexByte(existingPath, '.') < 0 {
				return st.putSingleSegmentScalar(source, flat, val, forceSens)
			} else if !st.ambiguousFlats[flat] {
				return st.mergeAtSegments(source, splitPathSegments(existingPath), val, forceSens)
			}
		}
	}

	// Hierarchical or structured path
	var segs []string
	if strings.IndexByte(trimmed, '.') >= 0 {
		segs = splitPathSegments(trimmed)
	} else {
		flat := normalizeFlatKey(trimmed)
		if existingPath, ok := st.flatToPath[flat]; ok && !st.ambiguousFlats[flat] {
			segs = splitPathSegments(existingPath)
		} else {
			segs = []string{asciiLower(flat)}
		}
	}
	if len(segs) == 0 {
		return nil
	}
	return st.mergeAtSegments(source, segs, val, forceSens)
}

func asciiLower(s string) string {
	hasUpper := false
	for i := 0; i < len(s); i++ {
		if s[i] >= 'A' && s[i] <= 'Z' {
			hasUpper = true
			break
		}
	}
	if !hasUpper {
		return s
	}
	b := make([]byte, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		b[i] = c
	}
	return string(b)
}

func (st *buildState) putSingleSegmentScalar(source, flatKey string, val any, forceSens bool) error {
	dotPath, hasPath := st.flatToPath[flatKey]
	if !hasPath {
		dotPath = asciiLower(flatKey)
	}
	if st.envMapper != nil {
		if mapped := normalizeFlatKey(st.envMapper(dotPath)); mapped != "" {
			flatKey = mapped
		}
	}
	sens := forceSens || st.explicitSens[flatKey] || IsSensitiveKey(flatKey)
	e, err := st.valueToEntry(source, dotPath, flatKey, val, sens)
	if err != nil {
		return err
	}
	if e.sensitive {
		st.explicitSens[flatKey] = true
	}
	if existing, ok := st.root[dotPath]; ok {
		if existing.kind == KindMap {
			if st.strictHierarchy {
				return &ConflictError{
					Path:           dotPath,
					ExistingKind:   KindMap,
					ExistingSource: existing.source,
					IncomingKind:   e.kind,
					IncomingSource: source,
				}
			}
			st.pruneNamespace([]string{dotPath})
		} else if existing.kind == KindSlice && e.kind == KindSlice && st.sliceMerge == SliceAppend {
			merged := make([]entry, 0, len(existing.sliceVal)+len(e.sliceVal))
			merged = append(merged, existing.sliceVal...)
			merged = append(merged, e.sliceVal...)
			e.sliceVal = merged
			e.str = formatSliceString(merged)
		}
		if existing.sensitive {
			e.sensitive = true
		}
	}
	st.root[dotPath] = e
	if !hasPath {
		st.flatToPath[flatKey] = dotPath
	}
	st.paths[dotPath] = e
	st.flat[flatKey] = e
	return nil
}

func (st *buildState) mergeAtSegments(source string, segs []string, val any, forceSens bool) error {
	dotPath := joinCanonicalPath(segs)
	flatKey := segmentsToFlatKey(segs)
	if st.envMapper != nil {
		if mapped := normalizeFlatKey(st.envMapper(dotPath)); mapped != "" {
			flatKey = mapped
		}
	}
	sens := forceSens || st.explicitSens[flatKey] || IsSensitiveKey(dotPath) || IsSensitiveKey(flatKey)

	// Handle nested map values
	if m, isMap := toStringAnyMap(val); isMap {
		if err := st.ensureMapPath(source, segs, dotPath); err != nil {
			return err
		}
		if st.mapMerge == MapMergeReplace {
			st.pruneNamespace(segs)
		}
		if len(m) == 0 {
			st.setMapNode(segs, entry{
				kind:    KindMap,
				mapVal:  make(map[string]entry),
				source:  source,
				dotPath: dotPath,
				flatKey: flatKey,
				seq:     st.nextSeq(),
			})
			return nil
		}
		for childKey, childVal := range m {
			childSegs := splitPathSegments(childKey)
			if len(childSegs) == 0 {
				continue
			}
			combined := make([]string, 0, len(segs)+len(childSegs))
			combined = append(combined, segs...)
			combined = append(combined, childSegs...)
			if err := st.mergeAtSegments(source, combined, childVal, sens); err != nil {
				return err
			}
		}
		return nil
	}

	e, err := st.valueToEntry(source, dotPath, flatKey, val, sens)
	if err != nil {
		return err
	}
	if e.sensitive {
		st.explicitSens[flatKey] = true
	}

	// Check for strict hierarchy conflicts along ancestor path and at target node
	if err := st.insertLeafIntoTree(source, segs, e); err != nil {
		return err
	}

	// Track flat <-> dotPath correspondence and detect underscore-vs-dot collisions
	if prevPath, exists := st.flatToPath[flatKey]; exists && prevPath != dotPath {
		st.ambiguousFlats[flatKey] = true
	} else {
		st.flatToPath[flatKey] = dotPath
	}

	st.paths[dotPath] = e
	st.flat[flatKey] = e
	return nil
}

func (st *buildState) ensureMapPath(source string, segs []string, fullDotPath string) error {
	cur := st.root
	for i, seg := range segs {
		curPath := joinCanonicalPath(segs[:i+1])
		existing, ok := cur[seg]
		if !ok {
			nextMap := make(map[string]entry)
			cur[seg] = entry{
				kind:    KindMap,
				mapVal:  nextMap,
				source:  source,
				dotPath: curPath,
				flatKey: segmentsToFlatKey(segs[:i+1]),
				seq:     st.nextSeq(),
			}
			cur = nextMap
			continue
		}
		if existing.kind != KindMap {
			if st.strictHierarchy {
				return &ConflictError{
					Path:           curPath,
					ExistingKind:   existing.kind,
					ExistingSource: existing.source,
					IncomingKind:   KindMap,
					IncomingSource: source,
				}
			}
			// Non-strict mode: replace former scalar with map and remove obsolete scalar leaf
			delete(st.paths, existing.dotPath)
			delete(st.flat, existing.flatKey)
			nextMap := make(map[string]entry)
			cur[seg] = entry{
				kind:    KindMap,
				mapVal:  nextMap,
				source:  source,
				dotPath: curPath,
				flatKey: segmentsToFlatKey(segs[:i+1]),
				seq:     st.nextSeq(),
			}
			cur = nextMap
			continue
		}
		cur = existing.mapVal
	}
	_ = fullDotPath
	return nil
}

func (st *buildState) setMapNode(segs []string, node entry) {
	if len(segs) == 0 {
		return
	}
	cur := st.root
	for i := 0; i < len(segs)-1; i++ {
		cur = cur[segs[i]].mapVal
	}
	cur[segs[len(segs)-1]] = node
}

func (st *buildState) pruneNamespace(segs []string) {
	prefix := joinCanonicalPath(segs)
	dotPrefix := prefix + "."
	for p, e := range st.paths {
		if p == prefix || strings.HasPrefix(p, dotPrefix) {
			delete(st.paths, p)
			delete(st.flat, e.flatKey)
			delete(st.flatToPath, e.flatKey)
		}
	}
	cur := st.root
	for i := 0; i < len(segs)-1; i++ {
		next, ok := cur[segs[i]]
		if !ok || next.kind != KindMap {
			return
		}
		cur = next.mapVal
	}
	delete(cur, segs[len(segs)-1])
}

func (st *buildState) insertLeafIntoTree(source string, segs []string, leaf entry) error {
	if len(segs) > 1 {
		if err := st.ensureMapPath(source, segs[:len(segs)-1], leaf.dotPath); err != nil {
			return err
		}
	}
	cur := st.root
	for i := 0; i < len(segs)-1; i++ {
		cur = cur[segs[i]].mapVal
	}
	last := segs[len(segs)-1]
	if existing, ok := cur[last]; ok {
		if existing.kind == KindMap {
			if st.strictHierarchy {
				return &ConflictError{
					Path:           leaf.dotPath,
					ExistingKind:   KindMap,
					ExistingSource: existing.source,
					IncomingKind:   leaf.kind,
					IncomingSource: source,
				}
			}
			st.pruneNamespace(segs)
		} else if existing.kind == KindSlice && leaf.kind == KindSlice && st.sliceMerge == SliceAppend {
			merged := make([]entry, 0, len(existing.sliceVal)+len(leaf.sliceVal))
			merged = append(merged, existing.sliceVal...)
			merged = append(merged, leaf.sliceVal...)
			leaf.sliceVal = merged
			leaf.str = formatSliceString(merged)
		}
		if existing.sensitive {
			leaf.sensitive = true
		}
	}
	cur[last] = leaf
	return nil
}

func (st *buildState) valueToEntry(source, dotPath, flatKey string, val any, sens bool) (entry, error) {
	seq := st.nextSeq()
	base := entry{
		sensitive: sens,
		source:    source,
		dotPath:   dotPath,
		flatKey:   flatKey,
		seq:       seq,
	}

	if val == nil {
		base.kind = KindNull
		return base, nil
	}

	switch typed := val.(type) {
	case SecretValue:
		base.kind = KindString
		base.str = typed.Expose()
		base.sensitive = true
		return base, nil
	case *SecretValue:
		if typed == nil {
			base.kind = KindNull
			base.sensitive = true
			return base, nil
		}
		base.kind = KindString
		base.str = typed.Expose()
		base.sensitive = true
		return base, nil
	case string:
		base.kind = KindString
		base.str = typed
		return base, nil
	case bool:
		base.kind = KindBool
		base.boolVal = typed
		base.str = strconv.FormatBool(typed)
		return base, nil
	case int:
		base.kind = KindInt
		base.intVal = int64(typed)
		base.floatVal = float64(typed)
		base.str = strconv.FormatInt(int64(typed), 10)
		return base, nil
	case int64:
		base.kind = KindInt
		base.intVal = typed
		base.floatVal = float64(typed)
		base.str = strconv.FormatInt(typed, 10)
		return base, nil
	case int32:
		base.kind = KindInt
		base.intVal = int64(typed)
		base.floatVal = float64(typed)
		base.str = strconv.FormatInt(int64(typed), 10)
		return base, nil
	case uint:
		if uint64(typed) <= math.MaxInt64 {
			base.kind = KindInt
			base.intVal = int64(typed)
			base.floatVal = float64(typed)
		} else {
			base.kind = KindString
		}
		base.str = strconv.FormatUint(uint64(typed), 10)
		return base, nil
	case uint64:
		if typed <= math.MaxInt64 {
			base.kind = KindInt
			base.intVal = int64(typed)
			base.floatVal = float64(typed)
		} else {
			base.kind = KindString
		}
		base.str = strconv.FormatUint(typed, 10)
		return base, nil
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) {
			return entry{}, fmt.Errorf("config key %q: non-finite float value", dotPath)
		}
		if typed == math.Trunc(typed) && typed >= -9007199254740992 && typed <= 9007199254740992 {
			base.kind = KindInt
			base.intVal = int64(typed)
			base.floatVal = typed
			base.str = strconv.FormatInt(int64(typed), 10)
			return base, nil
		}
		base.kind = KindFloat
		base.floatVal = typed
		base.str = strconv.FormatFloat(typed, 'f', -1, 64)
		return base, nil
	case float32:
		f64 := float64(typed)
		if math.IsNaN(f64) || math.IsInf(f64, 0) {
			return entry{}, fmt.Errorf("config key %q: non-finite float value", dotPath)
		}
		base.kind = KindFloat
		base.floatVal = f64
		base.str = strconv.FormatFloat(f64, 'f', -1, 32)
		return base, nil
	case json.Number:
		s := typed.String()
		if !strings.ContainsAny(s, ".eE") {
			if iv, err := typed.Int64(); err == nil {
				base.kind = KindInt
				base.intVal = iv
				base.floatVal = float64(iv)
				base.str = s
				return base, nil
			}
		}
		if fv, err := typed.Float64(); err == nil && !math.IsNaN(fv) && !math.IsInf(fv, 0) {
			base.kind = KindFloat
			base.floatVal = fv
			base.str = s
			return base, nil
		}
		base.kind = KindString
		base.str = s
		return base, nil
	case time.Duration:
		base.kind = KindString
		base.str = typed.String()
		return base, nil
	case []string:
		items := make([]entry, len(typed))
		for i, item := range typed {
			items[i] = entry{
				kind:      KindString,
				str:       item,
				sensitive: sens,
				source:    source,
				seq:       seq,
			}
		}
		base.kind = KindSlice
		base.sliceVal = items
		base.str = strings.Join(typed, ",")
		return base, nil
	case []any:
		items := make([]entry, len(typed))
		for i, rawItem := range typed {
			elemDot := fmt.Sprintf("%s[%d]", dotPath, i)
			if childMap, ok := toStringAnyMap(rawItem); ok {
				subMap := make(map[string]entry, len(childMap))
				for ck, cv := range childMap {
					cSeg := EscapePathSegment(ck)
					ce, err := st.valueToEntry(source, elemDot+"."+cSeg, flatKey, cv, sens || IsSensitiveKey(ck))
					if err != nil {
						return entry{}, err
					}
					subMap[strings.ToLower(strings.TrimSpace(ck))] = ce
				}
				items[i] = entry{
					kind:      KindMap,
					mapVal:    subMap,
					sensitive: sens,
					source:    source,
					dotPath:   elemDot,
					seq:       seq,
				}
				continue
			}
			ie, err := st.valueToEntry(source, elemDot, flatKey, rawItem, sens)
			if err != nil {
				return entry{}, err
			}
			items[i] = ie
		}
		base.kind = KindSlice
		base.sliceVal = items
		base.str = formatSliceString(items)
		return base, nil
	}

	rv := reflect.ValueOf(val)
	if rv.Kind() == reflect.Slice {
		items := make([]entry, rv.Len())
		for i := 0; i < rv.Len(); i++ {
			ie, err := st.valueToEntry(source, fmt.Sprintf("%s[%d]", dotPath, i), flatKey, rv.Index(i).Interface(), sens)
			if err != nil {
				return entry{}, err
			}
			items[i] = ie
		}
		base.kind = KindSlice
		base.sliceVal = items
		base.str = formatSliceString(items)
		return base, nil
	}

	base.kind = KindString
	base.str = fmt.Sprint(val)
	return base, nil
}

func formatSliceString(items []entry) string {
	if len(items) == 0 {
		return ""
	}
	parts := make([]string, 0, len(items))
	for _, it := range items {
		if it.kind == KindNull {
			continue
		}
		parts = append(parts, it.str)
	}
	return strings.Join(parts, ",")
}

func toStringAnyMap(val any) (map[string]any, bool) {
	if val == nil {
		return nil, false
	}
	if m, ok := val.(map[string]any); ok {
		return m, true
	}
	if m, ok := val.(map[string]string); ok {
		out := make(map[string]any, len(m))
		for k, v := range m {
			out[k] = v
		}
		return out, true
	}
	return nil, false
}

func (st *buildState) freeze(version uint64) *Snapshot {
	return &Snapshot{
		version:           version,
		loadedAt:          time.Now().UTC(),
		flat:              st.flat,
		paths:             st.paths,
		root:              st.root,
		flatToPath:        st.flatToPath,
		envMapper:         st.envMapper,
		hasAmbiguousPaths: len(st.ambiguousFlats) > 0,
	}
}
