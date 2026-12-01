package observe

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"math"
	"runtime"
	"runtime/pprof"
	"sort"
	"strconv"
	"strings"
	"time"
)

// FlamegraphFrameBar represents a single horizontal stack frame in a normalized icicle/flamegraph view.
type FlamegraphFrameBar struct {
	FrameID      string  `json:"frame_id"`
	Depth        int     `json:"depth"`
	Symbol       string  `json:"symbol"`
	Function     string  `json:"function"`
	FileLine     string  `json:"file_line,omitempty"`
	SelfSamples  int64   `json:"self_samples"`
	TotalSamples int64   `json:"total_samples"`
	OffsetPct    float64 `json:"offset_pct"`
	WidthPct     float64 `json:"width_pct"`
	SelfPct      float64 `json:"self_pct"`
	TotalPct     float64 `json:"total_pct"`
	Hot          bool    `json:"hot"`
}

// GoroutineStateSummary groups live Go runtime goroutines by scheduler wait state and top entry frame.
type GoroutineStateSummary struct {
	State          string `json:"state"`
	TopFunction    string `json:"top_function"`
	Count          int    `json:"count"`
	MaxWaitMinutes int    `json:"max_wait_minutes,omitempty"`
}

// LiveRuntimeProfileSnapshot captures a zero-dependency folded CPU/Heap/Goroutine flamegraph and memory telemetry snapshot.
type LiveRuntimeProfileSnapshot struct {
	ProfileID       string                  `json:"profile_id"`
	Focus           string                  `json:"focus"` // "goroutine", "heap", "cpu"
	CapturedAt      time.Time               `json:"captured_at"`
	NumGoroutine    int                     `json:"num_goroutine"`
	NumCPU          int                     `json:"num_cpu"`
	HeapAllocBytes  uint64                  `json:"heap_alloc_bytes"`
	HeapInuseBytes  uint64                  `json:"heap_inuse_bytes"`
	HeapObjects     uint64                  `json:"heap_objects"`
	StackInuseBytes uint64                  `json:"stack_inuse_bytes"`
	GCPauseTotalNS  uint64                  `json:"gc_pause_total_ns"`
	NumGC           uint32                  `json:"num_gc"`
	TotalSamples    int64                   `json:"total_samples"`
	MaxDepth        int                     `json:"max_depth"`
	TopHotSymbol    string                  `json:"top_hot_symbol"`
	Frames          []FlamegraphFrameBar    `json:"frames"`
	GoroutineGroups []GoroutineStateSummary `json:"goroutine_groups"`
}

type flameTrieNode struct {
	symbol   string
	fileLine string
	self     int64
	total    int64
	children map[string]*flameTrieNode
}

// CaptureLiveRuntimeProfile samples live Go goroutine stacks, heap allocation call trees, or bounded CPU stacks
// using pure Go standard library APIs (`runtime` / `runtime/pprof`) and folds them into icicle/flamegraph coordinates.
func CaptureLiveRuntimeProfile(focus string, cpuSampleWindow time.Duration, maxDepth int) LiveRuntimeProfileSnapshot {
	now := time.Now().UTC()
	mode := strings.ToLower(strings.TrimSpace(focus))
	if mode != "heap" && mode != "cpu" {
		mode = "goroutine"
	}
	if maxDepth <= 0 {
		maxDepth = 6
	} else if maxDepth > 10 {
		maxDepth = 10
	}

	var cpuProfileBytes []byte
	if mode == "cpu" && cpuSampleWindow > 0 {
		if cpuSampleWindow > 250*time.Millisecond {
			cpuSampleWindow = 250 * time.Millisecond
		}
		var cpuBuf bytes.Buffer
		if err := pprof.StartCPUProfile(&cpuBuf); err == nil {
			time.Sleep(cpuSampleWindow)
			pprof.StopCPUProfile()
			cpuProfileBytes = cpuBuf.Bytes()
		}
	}

	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)

	stackBuf := make([]byte, 256*1024)
	nBytes := runtime.Stack(stackBuf, true)
	for nBytes == len(stackBuf) && len(stackBuf) < 2*1024*1024 {
		stackBuf = make([]byte, len(stackBuf)*2)
		nBytes = runtime.Stack(stackBuf, true)
	}
	rawStacks := string(stackBuf[:nBytes])
	groups, goroutineStacks := parseRuntimeGoroutineDump(rawStacks)

	root := &flameTrieNode{
		symbol:   "root",
		children: make(map[string]*flameTrieNode),
	}

	if mode == "cpu" && len(cpuProfileBytes) > 0 {
		foldPprofCPUProfileGz(root, cpuProfileBytes, maxDepth)
	}

	if mode == "heap" {
		nRec, _ := runtime.MemProfile(nil, true)
		if nRec > 0 {
			recs := make([]runtime.MemProfileRecord, nRec+16)
			nFilled, ok := runtime.MemProfile(recs, true)
			if ok && nFilled > 0 {
				for _, rec := range recs[:nFilled] {
					weight := rec.InUseBytes()
					if weight <= 0 {
						weight = rec.AllocBytes
					}
					if weight <= 0 {
						continue
					}
					samples := max(int64(1), weight/1024)
					pcs := rec.Stack()
					if len(pcs) == 0 {
						continue
					}
					frames := runtime.CallersFrames(pcs)
					var callPath []flameFrameToken
					for {
						fr, more := frames.Next()
						if fr.Function != "" {
							callPath = append(callPath, flameFrameToken{
								symbol:   compactSymbol(fr.Function),
								fileLine: fmt.Sprintf("%s:%d", shortFile(fr.File), fr.Line),
							})
						}
						if !more {
							break
						}
					}
					// Reverse leaf->root into root->leaf
					for l, r := 0, len(callPath)-1; l < r; l, r = l+1, r-1 {
						callPath[l], callPath[r] = callPath[r], callPath[l]
					}
					foldFlameStack(root, callPath, samples, maxDepth)
				}
			}
		}
	}

	// Always ensure flamegraph has rich live stacks (for goroutine/cpu focus or if MemProfile had 0 sampled blocks yet)
	if root.total == 0 {
		for _, gs := range goroutineStacks {
			foldFlameStack(root, gs, 1, maxDepth)
		}
	}

	bars, observedDepth, topHot := layoutFlameTrie(root, maxDepth)
	return LiveRuntimeProfileSnapshot{
		ProfileID:       fmt.Sprintf("prof_%s_%d", mode, now.UnixNano()),
		Focus:           mode,
		CapturedAt:      now,
		NumGoroutine:    runtime.NumGoroutine(),
		NumCPU:          runtime.NumCPU(),
		HeapAllocBytes:  ms.HeapAlloc,
		HeapInuseBytes:  ms.HeapInuse,
		HeapObjects:     ms.HeapObjects,
		StackInuseBytes: ms.StackInuse,
		GCPauseTotalNS:  ms.PauseTotalNs,
		NumGC:           ms.NumGC,
		TotalSamples:    root.total,
		MaxDepth:        observedDepth,
		TopHotSymbol:    topHot,
		Frames:          bars,
		GoroutineGroups: groups,
	}
}

type flameFrameToken struct {
	symbol   string
	fileLine string
}

func foldFlameStack(root *flameTrieNode, path []flameFrameToken, weight int64, maxDepth int) {
	if len(path) == 0 || weight <= 0 {
		return
	}
	if len(path) > maxDepth {
		path = path[:maxDepth]
	}
	root.total += weight
	cur := root
	for i, tok := range path {
		sym := tok.symbol
		if sym == "" {
			sym = "unknown"
		}
		child := cur.children[sym]
		if child == nil {
			child = &flameTrieNode{
				symbol:   sym,
				fileLine: tok.fileLine,
				children: make(map[string]*flameTrieNode),
			}
			cur.children[sym] = child
		}
		child.total += weight
		if i == len(path)-1 {
			child.self += weight
		}
		cur = child
	}
}

func layoutFlameTrie(root *flameTrieNode, maxDepth int) ([]FlamegraphFrameBar, int, string) {
	if root == nil || root.total <= 0 {
		return nil, 0, ""
	}
	totalFloat := float64(root.total)
	var bars []FlamegraphFrameBar
	var maxObserved int
	var topHotSym string
	var topHotSelf int64
	seq := 0

	var walk func(node *flameTrieNode, depth int, offset float64)
	walk = func(node *flameTrieNode, depth int, offset float64) {
		if depth > maxDepth || len(bars) >= 32 {
			return
		}
		keys := make([]string, 0, len(node.children))
		for k := range node.children {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			ci := node.children[keys[i]]
			cj := node.children[keys[j]]
			if ci.total != cj.total {
				return ci.total > cj.total
			}
			return keys[i] < keys[j]
		})

		curOff := offset
		for _, k := range keys {
			if len(bars) >= 32 {
				break
			}
			ch := node.children[k]
			wPct := (float64(ch.total) / totalFloat) * 100.0
			if wPct < 2.0 {
				continue
			}
			seq++
			if depth > maxObserved {
				maxObserved = depth
			}
			if ch.self > topHotSelf || (ch.self == topHotSelf && topHotSym == "") {
				topHotSelf = ch.self
				topHotSym = ch.symbol
			}
			selfPct := math.Round((float64(ch.self)/totalFloat)*1000) / 10
			totPct := math.Round(wPct*10) / 10
			bars = append(bars, FlamegraphFrameBar{
				FrameID:      fmt.Sprintf("fg_%d", seq),
				Depth:        depth,
				Symbol:       ch.symbol,
				Function:     shortFuncName(ch.symbol),
				FileLine:     ch.fileLine,
				SelfSamples:  ch.self,
				TotalSamples: ch.total,
				OffsetPct:    math.Round(curOff*10) / 10,
				WidthPct:     max(2.5, math.Min(100.0-curOff, totPct)),
				SelfPct:      selfPct,
				TotalPct:     totPct,
				Hot:          totPct >= 35.0 || selfPct >= 20.0,
			})
			walk(ch, depth+1, curOff)
			curOff += wPct
		}
	}

	walk(root, 1, 0.0)
	if topHotSym == "" && len(bars) > 0 {
		topHotSym = bars[0].Symbol
	}
	return bars, maxObserved, topHotSym
}

func parseRuntimeGoroutineDump(dump string) ([]GoroutineStateSummary, [][]flameFrameToken) {
	blocks := strings.Split(dump, "\n\n")
	type groupKey struct {
		state string
		topFn string
	}
	counts := make(map[groupKey]int)
	maxWait := make(map[groupKey]int)
	var stacks [][]flameFrameToken

	for _, blk := range blocks {
		lines := strings.Split(strings.TrimSpace(blk), "\n")
		if len(lines) < 2 || !strings.HasPrefix(lines[0], "goroutine ") {
			continue
		}
		header := lines[0]
		state := "running"
		waitMin := 0
		if lb := strings.IndexByte(header, '['); lb >= 0 {
			if rb := strings.IndexByte(header[lb:], ']'); rb > 1 {
				inside := header[lb+1 : lb+rb]
				parts := strings.Split(inside, ",")
				state = strings.TrimSpace(parts[0])
				for _, p := range parts[1:] {
					p = strings.TrimSpace(p)
					if strings.HasSuffix(p, " minutes") {
						if m, err := strconv.Atoi(strings.TrimSuffix(p, " minutes")); err == nil {
							waitMin = m
						}
					}
				}
			}
		}

		var frames []flameFrameToken
		for i := 1; i < len(lines); i++ {
			fnLine := strings.TrimSpace(lines[i])
			if fnLine == "" || strings.HasPrefix(fnLine, "created by ") {
				continue
			}
			// Strip argument list `foo(0x...)`
			if idx := strings.LastIndexByte(fnLine, '('); idx > 0 {
				fnLine = fnLine[:idx]
			}
			var fileLine string
			if i+1 < len(lines) && strings.HasPrefix(lines[i+1], "\t") {
				fl := strings.TrimSpace(lines[i+1])
				if sp := strings.IndexByte(fl, ' '); sp > 0 {
					fl = fl[:sp]
				}
				fileLine = shortFile(fl)
				i++
			}
			frames = append(frames, flameFrameToken{
				symbol:   compactSymbol(fnLine),
				fileLine: fileLine,
			})
		}
		if len(frames) == 0 {
			continue
		}
		leafFn := frames[0].symbol
		// Reverse leaf->root into root->leaf for flamegraph trie
		rev := make([]flameFrameToken, len(frames))
		for i := range frames {
			rev[i] = frames[len(frames)-1-i]
		}
		stacks = append(stacks, rev)

		gk := groupKey{state: state, topFn: leafFn}
		counts[gk]++
		if waitMin > maxWait[gk] {
			maxWait[gk] = waitMin
		}
	}

	groups := make([]GoroutineStateSummary, 0, len(counts))
	for k, c := range counts {
		groups = append(groups, GoroutineStateSummary{
			State:          k.state,
			TopFunction:    k.topFn,
			Count:          c,
			MaxWaitMinutes: maxWait[k],
		})
	}
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].Count != groups[j].Count {
			return groups[i].Count > groups[j].Count
		}
		return groups[i].State < groups[j].State
	})
	if len(groups) > 10 {
		groups = groups[:10]
	}
	return groups, stacks
}

func compactSymbol(sym string) string {
	s := strings.TrimSpace(sym)
	s = strings.TrimPrefix(s, "github.com/ericsonweah/rawgo/")
	return s
}

func shortFuncName(sym string) string {
	if idx := strings.LastIndexByte(sym, '/'); idx >= 0 && idx+1 < len(sym) {
		return sym[idx+1:]
	}
	return sym
}

func shortFile(p string) string {
	parts := strings.Split(strings.ReplaceAll(p, "\\", "/"), "/")
	if len(parts) >= 2 {
		return parts[len(parts)-2] + "/" + parts[len(parts)-1]
	}
	return p
}

// foldPprofCPUProfileGz decodes a gzip-compressed Google perftools.profiles.Profile protobuf
// emitted by runtime/pprof.StartCPUProfile using only the Go standard library and folds sampled
// CPU callstacks (root -> leaf) into root.
func foldPprofCPUProfileGz(root *flameTrieNode, gzBytes []byte, maxDepth int) {
	gr, err := gzip.NewReader(bytes.NewReader(gzBytes))
	if err != nil {
		return
	}
	raw, err := io.ReadAll(io.LimitReader(gr, 16<<20))
	_ = gr.Close()
	if err != nil || len(raw) == 0 {
		return
	}

	type pprofFunc struct {
		nameIdx int64
		fileIdx int64
	}
	type pprofLine struct {
		funcID uint64
		line   int64
	}
	type pprofSample struct {
		locIDs []uint64
		count  int64
	}

	var strTable []string
	funcs := make(map[uint64]pprofFunc)
	locs := make(map[uint64][]pprofLine)
	var samples []pprofSample

	pos := 0
	for pos < len(raw) {
		tag, n := readProtoVarint(raw[pos:])
		if n <= 0 {
			break
		}
		pos += n
		fieldNum := tag >> 3
		wireType := tag & 7
		if wireType != 2 {
			pos = skipProtoWire(raw, pos, wireType)
			if pos < 0 {
				break
			}
			continue
		}
		bLen, m := readProtoVarint(raw[pos:])
		if m <= 0 || pos+m+int(bLen) > len(raw) {
			break
		}
		pos += m
		sub := raw[pos : pos+int(bLen)]
		pos += int(bLen)

		switch fieldNum {
		case 2: // Sample
			var smp pprofSample
			sp := 0
			for sp < len(sub) {
				sTag, sn := readProtoVarint(sub[sp:])
				if sn <= 0 {
					break
				}
				sp += sn
				sField := sTag >> 3
				sWire := sTag & 7
				if sField == 1 && sWire == 0 {
					v, vn := readProtoVarint(sub[sp:])
					if vn <= 0 {
						break
					}
					sp += vn
					smp.locIDs = append(smp.locIDs, v)
				} else if sField == 1 && sWire == 2 {
					pLen, pn := readProtoVarint(sub[sp:])
					if pn <= 0 || sp+pn+int(pLen) > len(sub) {
						break
					}
					sp += pn
					end := sp + int(pLen)
					for sp < end {
						v, vn := readProtoVarint(sub[sp:end])
						if vn <= 0 {
							break
						}
						sp += vn
						smp.locIDs = append(smp.locIDs, v)
					}
				} else if sField == 2 && sWire == 0 {
					v, vn := readProtoVarint(sub[sp:])
					if vn <= 0 {
						break
					}
					sp += vn
					if smp.count == 0 && int64(v) > 0 {
						smp.count = int64(v)
					}
				} else if sField == 2 && sWire == 2 {
					pLen, pn := readProtoVarint(sub[sp:])
					if pn <= 0 || sp+pn+int(pLen) > len(sub) {
						break
					}
					sp += pn
					end := sp + int(pLen)
					for sp < end {
						v, vn := readProtoVarint(sub[sp:end])
						if vn <= 0 {
							break
						}
						sp += vn
						if smp.count == 0 && int64(v) > 0 {
							smp.count = int64(v)
						}
					}
				} else {
					sp = skipProtoWire(sub, sp, sWire)
					if sp < 0 {
						break
					}
				}
			}
			if len(smp.locIDs) > 0 {
				if smp.count <= 0 {
					smp.count = 1
				}
				samples = append(samples, smp)
			}

		case 4: // Location
			var locID uint64
			var lines []pprofLine
			lp := 0
			for lp < len(sub) {
				lTag, ln := readProtoVarint(sub[lp:])
				if ln <= 0 {
					break
				}
				lp += ln
				lField := lTag >> 3
				lWire := lTag & 7
				if lField == 1 && lWire == 0 {
					v, vn := readProtoVarint(sub[lp:])
					if vn <= 0 {
						break
					}
					lp += vn
					locID = v
				} else if lField == 4 && lWire == 2 {
					mLen, mn := readProtoVarint(sub[lp:])
					if mn <= 0 || lp+mn+int(mLen) > len(sub) {
						break
					}
					lp += mn
					lineSub := sub[lp : lp+int(mLen)]
					lp += int(mLen)
					var pl pprofLine
					 xp := 0
					for xp < len(lineSub) {
						xTag, xn := readProtoVarint(lineSub[xp:])
						if xn <= 0 {
							break
						}
						xp += xn
						if (xTag>>3) == 1 && (xTag&7) == 0 {
							v, vn := readProtoVarint(lineSub[xp:])
							if vn <= 0 {
								break
							}
							xp += vn
							pl.funcID = v
						} else if (xTag>>3) == 2 && (xTag&7) == 0 {
							v, vn := readProtoVarint(lineSub[xp:])
							if vn <= 0 {
								break
							}
							xp += vn
							pl.line = int64(v)
						} else {
							xp = skipProtoWire(lineSub, xp, xTag&7)
							if xp < 0 {
								break
							}
						}
					}
					if pl.funcID != 0 {
						lines = append(lines, pl)
					}
				} else {
					lp = skipProtoWire(sub, lp, lWire)
					if lp < 0 {
						break
					}
				}
			}
			if locID != 0 && len(lines) > 0 {
				locs[locID] = lines
			}

		case 5: // Function
			var fnID uint64
			var pf pprofFunc
			fp := 0
			for fp < len(sub) {
				fTag, fn := readProtoVarint(sub[fp:])
				if fn <= 0 {
					break
				}
				fp += fn
				fField := fTag >> 3
				fWire := fTag & 7
				if fWire == 0 {
					v, vn := readProtoVarint(sub[fp:])
					if vn <= 0 {
						break
					}
					fp += vn
					switch fField {
					case 1:
						fnID = v
					case 2:
						pf.nameIdx = int64(v)
					case 4:
						pf.fileIdx = int64(v)
					}
				} else {
					fp = skipProtoWire(sub, fp, fWire)
					if fp < 0 {
						break
					}
				}
			}
			if fnID != 0 {
				funcs[fnID] = pf
			}

		case 6: // string_table
			strTable = append(strTable, string(sub))
		}
	}

	getStr := func(idx int64) string {
		if idx >= 0 && int(idx) < len(strTable) {
			return strTable[idx]
		}
		return ""
	}

	for _, smp := range samples {
		var callPath []flameFrameToken
		// pprof stores leaf -> root; iterate backwards for root -> leaf.
		for i := len(smp.locIDs) - 1; i >= 0; i-- {
			ll := locs[smp.locIDs[i]]
			for j := len(ll) - 1; j >= 0; j-- {
				fn, ok := funcs[ll[j].funcID]
				if !ok {
					continue
				}
				name := getStr(fn.nameIdx)
				if name == "" {
					continue
				}
				file := getStr(fn.fileIdx)
				fl := ""
				if file != "" {
					fl = fmt.Sprintf("%s:%d", shortFile(file), ll[j].line)
				}
				callPath = append(callPath, flameFrameToken{
					symbol:   compactSymbol(name),
					fileLine: fl,
				})
			}
		}
		if len(callPath) > 0 {
			foldFlameStack(root, callPath, smp.count, maxDepth)
		}
	}
}

func readProtoVarint(b []byte) (uint64, int) {
	var x uint64
	var s uint
	for i := 0; i < len(b) && i < 10; i++ {
		c := b[i]
		if c < 0x80 {
			return x | uint64(c)<<s, i + 1
		}
		x |= uint64(c&0x7f) << s
		s += 7
	}
	return 0, 0
}

func skipProtoWire(b []byte, pos int, wireType uint64) int {
	switch wireType {
	case 0:
		_, n := readProtoVarint(b[pos:])
		if n <= 0 {
			return -1
		}
		return pos + n
	case 1:
		if pos+8 > len(b) {
			return -1
		}
		return pos + 8
	case 2:
		l, n := readProtoVarint(b[pos:])
		if n <= 0 || pos+n+int(l) > len(b) {
			return -1
		}
		return pos + n + int(l)
	case 5:
		if pos+4 > len(b) {
			return -1
		}
		return pos + 4
	default:
		return -1
	}
}
