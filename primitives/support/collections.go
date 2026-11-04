package support

import (
	"iter"
	"slices"
)

// Version is the semantic version of rawgo-support (primitives/support).
const Version = "v0.2.0"

// Set is a generic, deterministic-capable mathematical set over comparable elements.
type Set[T comparable] struct {
	items map[T]struct{}
}

// NewSet creates a Set initialized with the provided elements.
func NewSet[T comparable](initial ...T) *Set[T] {
	s := &Set[T]{
		items: make(map[T]struct{}, len(initial)),
	}
	for _, v := range initial {
		s.items[v] = struct{}{}
	}
	return s
}

// Add inserts one or more elements into the set.
func (s *Set[T]) Add(vals ...T) *Set[T] {
	if s.items == nil {
		s.items = make(map[T]struct{}, len(vals))
	}
	for _, v := range vals {
		s.items[v] = struct{}{}
	}
	return s
}

// Remove deletes one or more elements from the set.
func (s *Set[T]) Remove(vals ...T) *Set[T] {
	if len(s.items) == 0 {
		return s
	}
	for _, v := range vals {
		delete(s.items, v)
	}
	return s
}

// Has reports whether v is a member of the set.
func (s *Set[T]) Has(v T) bool {
	if s == nil || len(s.items) == 0 {
		return false
	}
	_, ok := s.items[v]
	return ok
}

// Len returns the number of elements in the set.
func (s *Set[T]) Len() int {
	if s == nil {
		return 0
	}
	return len(s.items)
}

// Clone returns an independent shallow copy of the set.
func (s *Set[T]) Clone() *Set[T] {
	if s == nil {
		return NewSet[T]()
	}
	out := &Set[T]{items: make(map[T]struct{}, len(s.items))}
	for k := range s.items {
		out.items[k] = struct{}{}
	}
	return out
}

// Values returns all elements in the set as a slice.
func (s *Set[T]) Values() []T {
	if s == nil || len(s.items) == 0 {
		return nil
	}
	out := make([]T, 0, len(s.items))
	for k := range s.items {
		out = append(out, k)
	}
	return out
}

// SortedValues returns all elements in the set sorted using cmpFn.
func (s *Set[T]) SortedValues(cmpFn func(a, b T) int) []T {
	vals := s.Values()
	if len(vals) > 1 && cmpFn != nil {
		slices.SortFunc(vals, cmpFn)
	}
	return vals
}

// Union returns a new Set containing elements present in either s or other.
func (s *Set[T]) Union(other *Set[T]) *Set[T] {
	out := s.Clone()
	if other != nil {
		for k := range other.items {
			out.items[k] = struct{}{}
		}
	}
	return out
}

// Intersect returns a new Set containing elements present in both s and other.
func (s *Set[T]) Intersect(other *Set[T]) *Set[T] {
	if s == nil || other == nil || len(s.items) == 0 || len(other.items) == 0 {
		return NewSet[T]()
	}
	smaller, larger := s, other
	if len(other.items) < len(s.items) {
		smaller, larger = other, s
	}
	out := NewSet[T]()
	for k := range smaller.items {
		if _, ok := larger.items[k]; ok {
			out.items[k] = struct{}{}
		}
	}
	return out
}

// Difference returns a new Set containing elements in s that are not in other.
func (s *Set[T]) Difference(other *Set[T]) *Set[T] {
	if s == nil || len(s.items) == 0 {
		return NewSet[T]()
	}
	out := NewSet[T]()
	for k := range s.items {
		if other == nil || !other.Has(k) {
			out.items[k] = struct{}{}
		}
	}
	return out
}

// SymmetricDifference returns a new Set containing elements present in exactly one of s or other.
func (s *Set[T]) SymmetricDifference(other *Set[T]) *Set[T] {
	out := s.Difference(other)
	if other != nil {
		for k := range other.items {
			if s == nil || !s.Has(k) {
				out.items[k] = struct{}{}
			}
		}
	}
	return out
}

// IsSubset reports whether every element of s is also in other.
func (s *Set[T]) IsSubset(other *Set[T]) bool {
	if s == nil || len(s.items) == 0 {
		return true
	}
	if other == nil || len(s.items) > len(other.items) {
		return false
	}
	for k := range s.items {
		if !other.Has(k) {
			return false
		}
	}
	return true
}

// Equal reports whether s and other contain the exact same elements.
func (s *Set[T]) Equal(other *Set[T]) bool {
	return s.Len() == other.Len() && s.IsSubset(other)
}

// Filter returns a new slice containing elements of items for which pred returns true.
func Filter[T any](items []T, pred func(T) bool) []T {
	if len(items) == 0 || pred == nil {
		return nil
	}
	out := make([]T, 0, len(items)/2+1)
	for _, v := range items {
		if pred(v) {
			out = append(out, v)
		}
	}
	return out
}

// Map transforms each element of items into R using fn, pre-allocating the exact output capacity.
func Map[T any, R any](items []T, fn func(T) R) []R {
	if len(items) == 0 || fn == nil {
		return nil
	}
	out := make([]R, len(items))
	for i, v := range items {
		out[i] = fn(v)
	}
	return out
}

// FilterMap performs filtering and mapping in a single pass, appending r whenever fn(v) returns (r, true).
func FilterMap[T any, R any](items []T, fn func(T) (R, bool)) []R {
	if len(items) == 0 || fn == nil {
		return nil
	}
	out := make([]R, 0, len(items)/2+1)
	for _, v := range items {
		if r, ok := fn(v); ok {
			out = append(out, r)
		}
	}
	return out
}

// FlatMap maps each element of items to a slice of R and flattens the results into a single slice.
func FlatMap[T any, R any](items []T, fn func(T) []R) []R {
	if len(items) == 0 || fn == nil {
		return nil
	}
	out := make([]R, 0, len(items))
	for _, v := range items {
		out = append(out, fn(v)...)
	}
	return out
}

// Reduce folds items into an accumulator of type Acc starting from initial.
func Reduce[T any, Acc any](items []T, initial Acc, fn func(Acc, T) Acc) Acc {
	acc := initial
	for _, v := range items {
		acc = fn(acc, v)
	}
	return acc
}

// GroupBy partitions items into a map keyed by keyFn(item), preserving slice order within each group.
func GroupBy[T any, K comparable](items []T, keyFn func(T) K) map[K][]T {
	if len(items) == 0 || keyFn == nil {
		return nil
	}
	out := make(map[K][]T)
	for _, v := range items {
		k := keyFn(v)
		out[k] = append(out[k], v)
	}
	return out
}

// IndexBy indexes items into a map keyed by keyFn(item). If duplicate keys exist, later items overwrite earlier ones.
func IndexBy[T any, K comparable](items []T, keyFn func(T) K) map[K]T {
	if len(items) == 0 || keyFn == nil {
		return nil
	}
	out := make(map[K]T, len(items))
	for _, v := range items {
		out[keyFn(v)] = v
	}
	return out
}

// Partition splits items into two slices: matched (where pred(v) is true) and unmatched (where pred(v) is false).
func Partition[T any](items []T, pred func(T) bool) (matched []T, unmatched []T) {
	if len(items) == 0 || pred == nil {
		return nil, items
	}
	matched = make([]T, 0, len(items)/2+1)
	unmatched = make([]T, 0, len(items)/2+1)
	for _, v := range items {
		if pred(v) {
			matched = append(matched, v)
		} else {
			unmatched = append(unmatched, v)
		}
	}
	return matched, unmatched
}

// Unique returns a new slice with duplicate comparable elements removed, preserving first-seen order.
func Unique[T comparable](items []T) []T {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[T]struct{}, len(items))
	out := make([]T, 0, len(items))
	for _, v := range items {
		if _, exists := seen[v]; !exists {
			seen[v] = struct{}{}
			out = append(out, v)
		}
	}
	return out
}

// UniqueBy returns a new slice with elements deduplicated by keyFn(v), preserving first-seen order.
func UniqueBy[T any, K comparable](items []T, keyFn func(T) K) []T {
	if len(items) == 0 || keyFn == nil {
		return nil
	}
	seen := make(map[K]struct{}, len(items))
	out := make([]T, 0, len(items))
	for _, v := range items {
		k := keyFn(v)
		if _, exists := seen[k]; !exists {
			seen[k] = struct{}{}
			out = append(out, v)
		}
	}
	return out
}

// Chunk divides items into zero-copy sub-slices of at most size elements.
// If size <= 0, Chunk returns nil.
func Chunk[T any](items []T, size int) [][]T {
	if len(items) == 0 || size <= 0 {
		return nil
	}
	numChunks := (len(items) + size - 1) / size
	out := make([][]T, 0, numChunks)
	for i := 0; i < len(items); i += size {
		end := i + size
		if end > len(items) {
			end = len(items)
		}
		out = append(out, items[i:end:end])
	}
	return out
}

// Window returns sliding windows of length size advancing by step elements.
func Window[T any](items []T, size, step int) [][]T {
	if len(items) == 0 || size <= 0 || step <= 0 || size > len(items) {
		return nil
	}
	var out [][]T
	for i := 0; i+size <= len(items); i += step {
		end := i + size
		out = append(out, items[i:end:end])
	}
	return out
}

// Page represents a paginated slice window with navigation metadata.
type Page[T any] struct {
	Items      []T  `json:"items"`
	Page       int  `json:"page"`
	PerPage    int  `json:"per_page"`
	TotalItems int  `json:"total_items"`
	TotalPages int  `json:"total_pages"`
	HasNext    bool `json:"has_next"`
	HasPrev    bool `json:"has_prev"`
}

// PaginateSlice extracts a 1-indexed page of size perPage from items with safe bounds checking.
func PaginateSlice[T any](items []T, page, perPage int) Page[T] {
	if perPage <= 0 {
		perPage = 20
	}
	if page <= 0 {
		page = 1
	}
	total := len(items)
	totalPages := (total + perPage - 1) / perPage
	if totalPages == 0 {
		totalPages = 1
	}
	start := (page - 1) * perPage
	var slice []T
	if start < total {
		end := start + perPage
		if end > total {
			end = total
		}
		slice = items[start:end:end]
	}
	return Page[T]{
		Items:      slice,
		Page:       page,
		PerPage:    perPage,
		TotalItems: total,
		TotalPages: totalPages,
		HasNext:    page < totalPages && total > 0,
		HasPrev:    page > 1 && total > 0,
	}
}

// SeqFromSlice returns a lazy iter.Seq[T] over items.
func SeqFromSlice[T any](items []T) iter.Seq[T] {
	return func(yield func(T) bool) {
		for _, v := range items {
			if !yield(v) {
				return
			}
		}
	}
}

// FilterSeq returns a lazy iter.Seq[T] yielding only elements of seq that satisfy pred.
func FilterSeq[T any](seq iter.Seq[T], pred func(T) bool) iter.Seq[T] {
	return func(yield func(T) bool) {
		for v := range seq {
			if pred(v) {
				if !yield(v) {
					return
				}
			}
		}
	}
}

// MapSeq returns a lazy iter.Seq[R] transforming elements of seq on demand with zero intermediate slice allocations.
func MapSeq[T any, R any](seq iter.Seq[T], fn func(T) R) iter.Seq[R] {
	return func(yield func(R) bool) {
		for v := range seq {
			if !yield(fn(v)) {
				return
			}
		}
	}
}

// TakeSeq returns a lazy iter.Seq[T] yielding at most n elements from seq.
func TakeSeq[T any](seq iter.Seq[T], n int) iter.Seq[T] {
	return func(yield func(T) bool) {
		if n <= 0 {
			return
		}
		count := 0
		for v := range seq {
			if !yield(v) {
				return
			}
			count++
			if count >= n {
				return
			}
		}
	}
}

// CollectSeq materializes an iter.Seq[T] into a slice.
func CollectSeq[T any](seq iter.Seq[T]) []T {
	var out []T
	for v := range seq {
		out = append(out, v)
	}
	return out
}
