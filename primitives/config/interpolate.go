package config

import (
	"os"
	"sort"
	"strings"
)

// DefaultMaxInterpolationDepth bounds recursive ${key} expansion chains.
const DefaultMaxInterpolationDepth = 32

type interpNodeState uint8

const (
	interpUnvisited interpNodeState = iota
	interpVisiting
	interpVisited
)

// applyInterpolation resolves ${key} and ${key:-fallback} placeholders across
// string and slice-of-string entries in st, detecting cycles, enforcing max depth,
// optionally disallowing unresolved placeholders, and propagating sensitivity
// taint from referenced entries to referencing entries.
func applyInterpolation(st *buildState, opts InterpolationOptions) error {
	maxDepth := opts.MaxDepth
	if maxDepth <= 0 {
		maxDepth = DefaultMaxInterpolationDepth
	}
	lookupEnv := opts.LookupEnv
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}

	keys := make([]string, 0, len(st.flat))
	for k := range st.flat {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	states := make(map[string]interpNodeState, len(keys))
	resolvedStr := make(map[string]string, len(keys))
	resolvedSens := make(map[string]bool, len(keys))
	resolvedDepth := make(map[string]int, len(keys))

	var resolveKey func(flatKey string, stack []string) (string, bool, int, error)
	resolveKey = func(flatKey string, stack []string) (string, bool, int, error) {
		switch states[flatKey] {
		case interpVisited:
			return resolvedStr[flatKey], resolvedSens[flatKey], resolvedDepth[flatKey], nil
		case interpVisiting:
			chain := append(append([]string(nil), stack...), flatKey)
			return "", false, 0, &InterpolationError{
				Key:   flatKey,
				Chain: chain,
				Code:  ErrCodeCycle,
			}
		}

		e, ok := st.flat[flatKey]
		if !ok {
			return "", false, 0, nil
		}
		if e.kind != KindString && e.kind != KindSlice {
			states[flatKey] = interpVisited
			resolvedStr[flatKey] = e.str
			resolvedSens[flatKey] = e.sensitive
			resolvedDepth[flatKey] = 0
			return e.str, e.sensitive, 0, nil
		}

		states[flatKey] = interpVisiting
		nextStack := append(stack, flatKey)

		if e.kind == KindSlice {
			sens := e.sensitive
			maxChildDepth := 0
			changed := false
			for i, item := range e.sliceVal {
				if item.kind != KindString || !strings.Contains(item.str, "$") {
					continue
				}
				exp, itemSens, d, err := expandTemplate(item.str, flatKey, nextStack, maxDepth, opts, lookupEnv, st, resolveKey)
				if err != nil {
					return "", false, 0, err
				}
				if exp != item.str || itemSens != item.sensitive {
					changed = true
				}
				e.sliceVal[i].str = exp
				e.sliceVal[i].sensitive = item.sensitive || itemSens
				if itemSens {
					sens = true
				}
				if d > maxChildDepth {
					maxChildDepth = d
				}
			}
			if changed || sens != e.sensitive {
				e.sensitive = sens
				e.str = formatSliceString(e.sliceVal)
				updateStateEntry(st, e)
			}
			states[flatKey] = interpVisited
			resolvedStr[flatKey] = e.str
			resolvedSens[flatKey] = e.sensitive
			resolvedDepth[flatKey] = maxChildDepth
			return e.str, e.sensitive, maxChildDepth, nil
		}

		if !strings.Contains(e.str, "$") {
			states[flatKey] = interpVisited
			resolvedStr[flatKey] = e.str
			resolvedSens[flatKey] = e.sensitive
			resolvedDepth[flatKey] = 0
			return e.str, e.sensitive, 0, nil
		}

		exp, tainted, childDepth, err := expandTemplate(e.str, flatKey, nextStack, maxDepth, opts, lookupEnv, st, resolveKey)
		if err != nil {
			return "", false, 0, err
		}
		if childDepth > maxDepth {
			return "", false, 0, &InterpolationError{Key: flatKey, Code: ErrCodeMaxDepth}
		}

		e.str = exp
		if tainted {
			e.sensitive = true
			st.explicitSens[flatKey] = true
		}
		updateStateEntry(st, e)

		states[flatKey] = interpVisited
		resolvedStr[flatKey] = e.str
		resolvedSens[flatKey] = e.sensitive
		resolvedDepth[flatKey] = childDepth
		return e.str, e.sensitive, childDepth, nil
	}

	for _, k := range keys {
		if _, _, _, err := resolveKey(k, nil); err != nil {
			return err
		}
	}
	return nil
}

func expandTemplate(
	raw string,
	ownerKey string,
	stack []string,
	maxDepth int,
	opts InterpolationOptions,
	lookupEnv func(string) (string, bool),
	st *buildState,
	resolveKey func(flatKey string, stack []string) (string, bool, int, error),
) (string, bool, int, error) {
	var b strings.Builder
	b.Grow(len(raw))
	tainted := false
	maxChildDepth := 0

	for i := 0; i < len(raw); i++ {
		if raw[i] != '$' {
			b.WriteByte(raw[i])
			continue
		}
		// Escape $$ -> literal $
		if i+1 < len(raw) && raw[i+1] == '$' {
			b.WriteByte('$')
			i++
			continue
		}
		if i+1 >= len(raw) || raw[i+1] != '{' {
			b.WriteByte('$')
			continue
		}
		closeIdx := strings.IndexByte(raw[i+2:], '}')
		if closeIdx < 0 {
			b.WriteByte('$')
			continue
		}
		expr := raw[i+2 : i+2+closeIdx]
		i = i + 2 + closeIdx

		refName := expr
		hasDefault := false
		defaultVal := ""
		if defIdx := strings.Index(expr, ":-"); defIdx >= 0 {
			refName = expr[:defIdx]
			hasDefault = true
			defaultVal = expr[defIdx+2:]
		}
		refName = strings.TrimSpace(refName)
		if refName == "" {
			continue
		}

		// Explicit ${env:VAR} lookup if enabled
		if strings.HasPrefix(strings.ToLower(refName), "env:") {
			if !opts.AllowEnvReferences {
				if hasDefault {
					b.WriteString(defaultVal)
					continue
				}
				return "", false, 0, &InterpolationError{Key: ownerKey, Reference: refName, Code: ErrCodeUnresolvedRef}
			}
			envName := strings.TrimSpace(refName[4:])
			if IsSensitiveKey(envName) {
				tainted = true
			}
			if ev, ok := lookupEnv(envName); ok && ev != "" {
				b.WriteString(ev)
			} else if hasDefault {
				b.WriteString(defaultVal)
			} else if opts.StrictUnresolved {
				return "", false, 0, &InterpolationError{Key: ownerKey, Reference: refName, Code: ErrCodeUnresolvedRef}
			}
			if 1 > maxChildDepth {
				maxChildDepth = 1
			}
			continue
		}

		// Config reference (${database.password} or ${DB_HOST:-localhost})
		if strings.HasPrefix(strings.ToLower(refName), "config:") {
			refName = strings.TrimSpace(refName[7:])
		}
		targetFlat := resolveTargetFlatKey(st, refName)
		if IsSensitiveKey(refName) || IsSensitiveKey(targetFlat) {
			tainted = true
		}

		if targetEntry, exists := st.flat[targetFlat]; exists && targetEntry.kind != KindNull {
			val, refSens, refDepth, err := resolveKey(targetFlat, stack)
			if err != nil {
				return "", false, 0, err
			}
			if refDepth+1 > maxDepth {
				return "", false, 0, &InterpolationError{Key: ownerKey, Code: ErrCodeMaxDepth}
			}
			if refDepth+1 > maxChildDepth {
				maxChildDepth = refDepth + 1
			}
			if refSens {
				tainted = true
			}
			if val == "" && hasDefault {
				b.WriteString(defaultVal)
			} else {
				b.WriteString(val)
			}
			continue
		}

		if hasDefault {
			b.WriteString(defaultVal)
			if 1 > maxChildDepth {
				maxChildDepth = 1
			}
			continue
		}
		if opts.StrictUnresolved {
			return "", false, 0, &InterpolationError{
				Key:       ownerKey,
				Reference: refName,
				Code:      ErrCodeUnresolvedRef,
			}
		}
	}

	return b.String(), tainted, maxChildDepth, nil
}

func resolveTargetFlatKey(st *buildState, refName string) string {
	if strings.IndexByte(refName, '.') >= 0 {
		segs := splitPathSegments(refName)
		dotPath := joinCanonicalPath(segs)
		if e, ok := st.paths[dotPath]; ok {
			return e.flatKey
		}
		return segmentsToFlatKey(segs)
	}
	return normalizeFlatKey(refName)
}

func updateStateEntry(st *buildState, updated entry) {
	st.flat[updated.flatKey] = updated
	if updated.dotPath != "" {
		st.paths[updated.dotPath] = updated
		segs := splitPathSegments(updated.dotPath)
		if len(segs) > 0 {
			cur := st.root
			for i := 0; i < len(segs)-1; i++ {
				next, ok := cur[segs[i]]
				if !ok || next.kind != KindMap {
					return
				}
				cur = next.mapVal
			}
			cur[segs[len(segs)-1]] = updated
		}
	}
}
