package search

import (
	"math/bits"
	"sort"
	"sync"
)

// Origin: RawGo Roaring Bitmap Accelerator (synchronized with primitives/roaring).
// Maintains standalone independence of primitives/search while providing native
// compressed 64-bit word chunked roaring bitmaps for high-speed term/facet filtering.

type roaringChunk struct {
	key   uint16
	words [1024]uint64
	card  int
}

// RoaringPostingBitmap is a compressed 32-bit document ordinal bitmap partitioned into 16-bit chunks.
type RoaringPostingBitmap struct {
	chunks []roaringChunk
}

// Add inserts docOrdinal into the bitmap.
func (b *RoaringPostingBitmap) Add(docOrdinal uint32) {
	hi := uint16(docOrdinal >> 16)
	lo := uint16(docOrdinal & 0xFFFF)
	idx := sort.Search(len(b.chunks), func(i int) bool { return b.chunks[i].key >= hi })
	if idx < len(b.chunks) && b.chunks[idx].key == hi {
		w := lo >> 6
		mask := uint64(1) << (lo & 63)
		if b.chunks[idx].words[w]&mask == 0 {
			b.chunks[idx].words[w] |= mask
			b.chunks[idx].card++
		}
		return
	}
	var c roaringChunk
	c.key = hi
	c.words[lo>>6] = uint64(1) << (lo & 63)
	c.card = 1
	b.chunks = append(b.chunks, roaringChunk{})
	copy(b.chunks[idx+1:], b.chunks[idx:])
	b.chunks[idx] = c
}

// Cardinality returns the exact number of set document ordinals.
func (b *RoaringPostingBitmap) Cardinality() int {
	if b == nil {
		return 0
	}
	total := 0
	for i := range b.chunks {
		total += b.chunks[i].card
	}
	return total
}

// AndCardinality returns the exact intersection cardinality |b ∩ other| without allocating
// intermediate bitmaps or cloning 8 KiB bitset containers.
func (b *RoaringPostingBitmap) AndCardinality(other *RoaringPostingBitmap) uint64 {
	if b == nil || other == nil {
		return 0
	}
	var total uint64
	i, j := 0, 0
	ac, bc := b.chunks, other.chunks
	for i < len(ac) && j < len(bc) {
		ka, kb := ac[i].key, bc[j].key
		if ka < kb {
			i++
		} else if kb < ka {
			j++
		} else {
			wa := &ac[i].words
			wb := &bc[j].words
			for w := 0; w < 1024; w++ {
				total += uint64(bits.OnesCount64(wa[w] & wb[w]))
			}
			i++
			j++
		}
	}
	return total
}

// And computes the intersection of two RoaringPostingBitmaps.
func (b *RoaringPostingBitmap) And(other *RoaringPostingBitmap) *RoaringPostingBitmap {
	out := &RoaringPostingBitmap{}
	if b == nil || other == nil {
		return out
	}
	i, j := 0, 0
	for i < len(b.chunks) && j < len(other.chunks) {
		ka, kb := b.chunks[i].key, other.chunks[j].key
		if ka < kb {
			i++
		} else if kb < ka {
			j++
		} else {
			var c roaringChunk
			c.key = ka
			card := 0
			for w := 0; w < 1024; w++ {
				v := b.chunks[i].words[w] & other.chunks[j].words[w]
				c.words[w] = v
				card += bits.OnesCount64(v)
			}
			if card > 0 {
				c.card = card
				out.chunks = append(out.chunks, c)
			}
			i++
			j++
		}
	}
	return out
}

// Or computes the union of two RoaringPostingBitmaps.
func (b *RoaringPostingBitmap) Or(other *RoaringPostingBitmap) *RoaringPostingBitmap {
	out := &RoaringPostingBitmap{}
	if b == nil && other == nil {
		return out
	}
	if b == nil {
		out.chunks = append(out.chunks, other.chunks...)
		return out
	}
	if other == nil {
		out.chunks = append(out.chunks, b.chunks...)
		return out
	}
	i, j := 0, 0
	for i < len(b.chunks) && j < len(other.chunks) {
		ka, kb := b.chunks[i].key, other.chunks[j].key
		if ka < kb {
			out.chunks = append(out.chunks, b.chunks[i])
			i++
		} else if kb < ka {
			out.chunks = append(out.chunks, other.chunks[j])
			j++
		} else {
			var c roaringChunk
			c.key = ka
			card := 0
			for w := 0; w < 1024; w++ {
				v := b.chunks[i].words[w] | other.chunks[j].words[w]
				c.words[w] = v
				card += bits.OnesCount64(v)
			}
			c.card = card
			out.chunks = append(out.chunks, c)
			i++
			j++
		}
	}
	for ; i < len(b.chunks); i++ {
		out.chunks = append(out.chunks, b.chunks[i])
	}
	for ; j < len(other.chunks); j++ {
		out.chunks = append(out.chunks, other.chunks[j])
	}
	return out
}

// AndNot computes the difference b \ other.
func (b *RoaringPostingBitmap) AndNot(other *RoaringPostingBitmap) *RoaringPostingBitmap {
	out := &RoaringPostingBitmap{}
	if b == nil {
		return out
	}
	if other == nil {
		out.chunks = append(out.chunks, b.chunks...)
		return out
	}
	i, j := 0, 0
	for i < len(b.chunks) && j < len(other.chunks) {
		ka, kb := b.chunks[i].key, other.chunks[j].key
		if ka < kb {
			out.chunks = append(out.chunks, b.chunks[i])
			i++
		} else if kb < ka {
			j++
		} else {
			var c roaringChunk
			c.key = ka
			card := 0
			for w := 0; w < 1024; w++ {
				v := b.chunks[i].words[w] &^ other.chunks[j].words[w]
				c.words[w] = v
				card += bits.OnesCount64(v)
			}
			if card > 0 {
				c.card = card
				out.chunks = append(out.chunks, c)
			}
			i++
			j++
		}
	}
	for ; i < len(b.chunks); i++ {
		out.chunks = append(out.chunks, b.chunks[i])
	}
	return out
}

// ToSlice materializes the sorted document ordinals in the bitmap.
func (b *RoaringPostingBitmap) ToSlice() []uint32 {
	if b == nil {
		return nil
	}
	out := make([]uint32, 0, b.Cardinality())
	for i := range b.chunks {
		base := uint32(b.chunks[i].key) << 16
		for w, word := range b.chunks[i].words {
			for word != 0 {
				tz := bits.TrailingZeros64(word)
				out = append(out, base|uint32((w<<6)+tz))
				word &= word - 1
			}
		}
	}
	return out
}

// RoaringFacetAccelerator accelerates boolean term intersections and multi-facet drill-downs on an Engine.
type RoaringFacetAccelerator struct {
	mu          sync.RWMutex
	docIDs      []string
	docOrdinals map[string]uint32
	terms       map[string]*RoaringPostingBitmap
	facets      map[string]map[string]*RoaringPostingBitmap
	allDocs     *RoaringPostingBitmap
}

// BuildRoaringFacetAccelerator snapshots the Engine's inverted index and facets into compressed Roaring bitmaps.
func (e *Engine) BuildRoaringFacetAccelerator() *RoaringFacetAccelerator {
	e.mu.RLock()
	defer e.mu.RUnlock()

	acc := &RoaringFacetAccelerator{
		docIDs:      make([]string, 0, len(e.docs)),
		docOrdinals: make(map[string]uint32, len(e.docs)),
		terms:       make(map[string]*RoaringPostingBitmap, len(e.postings)),
		facets:      make(map[string]map[string]*RoaringPostingBitmap),
		allDocs:     &RoaringPostingBitmap{},
	}

	for id := range e.docs {
		acc.docIDs = append(acc.docIDs, id)
	}
	sort.Strings(acc.docIDs)
	for idx, id := range acc.docIDs {
		ord := uint32(idx)
		acc.docOrdinals[id] = ord
		acc.allDocs.Add(ord)
		doc := e.docs[id]
		for facetField, vals := range doc.facetLookup {
			fm := acc.facets[facetField]
			if fm == nil {
				fm = make(map[string]*RoaringPostingBitmap)
				acc.facets[facetField] = fm
			}
			for val := range vals {
				bm := fm[val]
				if bm == nil {
					bm = &RoaringPostingBitmap{}
					fm[val] = bm
				}
				bm.Add(ord)
			}
		}
	}

	for term, docMap := range e.postings {
		bm := &RoaringPostingBitmap{}
		for docID := range docMap {
			if ord, ok := acc.docOrdinals[docID]; ok {
				bm.Add(ord)
			}
		}
		acc.terms[term] = bm
	}
	return acc
}

// FilterDocs executes a fast Roaring bitmap intersection across required terms, facet filters, and excluded terms.
func (a *RoaringFacetAccelerator) FilterDocs(mustTerms []string, filters []TermFilter, notTerms []string) ([]string, map[string][]FacetBucket) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	var current *RoaringPostingBitmap
	if len(mustTerms) == 0 {
		current = a.allDocs
	} else {
		var mustBMs []*RoaringPostingBitmap
		var mustStack [8]*RoaringPostingBitmap
		if len(mustTerms) <= len(mustStack) {
			mustBMs = mustStack[:0]
		} else {
			mustBMs = make([]*RoaringPostingBitmap, 0, len(mustTerms))
		}
		for _, t := range mustTerms {
			bm := a.terms[t]
			if bm == nil || len(bm.chunks) == 0 {
				return nil, nil
			}
			mustBMs = append(mustBMs, bm)
		}
		// Intersect rarest term bitmap first to minimize intermediate chunk allocations.
		sort.Slice(mustBMs, func(i, j int) bool {
			return mustBMs[i].Cardinality() < mustBMs[j].Cardinality()
		})
		current = mustBMs[0]
		for i := 1; i < len(mustBMs); i++ {
			current = current.And(mustBMs[i])
			if len(current.chunks) == 0 {
				return nil, nil
			}
		}
	}

	for _, tf := range filters {
		fm := a.facets[tf.Field]
		if fm == nil {
			return nil, nil
		}
		var union *RoaringPostingBitmap
		for _, v := range tf.Values {
			if bm := fm[v]; bm != nil {
				if union == nil {
					union = bm
				} else {
					union = union.Or(bm)
				}
			}
		}
		if union == nil {
			return nil, nil
		}
		current = current.And(union)
	}

	for _, nt := range notTerms {
		if bm := a.terms[nt]; bm != nil {
			current = current.AndNot(bm)
		}
	}

	ordinals := current.ToSlice()
	matchedIDs := make([]string, 0, len(ordinals))
	for _, ord := range ordinals {
		if int(ord) < len(a.docIDs) {
			matchedIDs = append(matchedIDs, a.docIDs[ord])
		}
	}

	facetCounts := make(map[string][]FacetBucket, len(a.facets))
	for field, valMap := range a.facets {
		var buckets []FacetBucket
		for val, bm := range valMap {
			cnt := int(current.AndCardinality(bm))
			if cnt > 0 {
				buckets = append(buckets, FacetBucket{Value: val, Count: cnt})
			}
		}
		sort.Slice(buckets, func(i, j int) bool {
			if buckets[i].Count != buckets[j].Count {
				return buckets[i].Count > buckets[j].Count
			}
			return buckets[i].Value < buckets[j].Value
		})
		facetCounts[field] = buckets
	}

	return matchedIDs, facetCounts
}
