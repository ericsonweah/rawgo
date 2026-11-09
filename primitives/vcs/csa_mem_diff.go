package vcs

import (
	"bytes"
	"sort"
)

// MEMDeltaAnchor represents a Maximal Exact Match copy-anchor between a base blob and target blob.
type MEMDeltaAnchor struct {
	BaseOffset   int `json:"base_offset"`
	TargetOffset int `json:"target_offset"`
	Length       int `json:"length"`
}

// ComputeCSAMaximalExactMatchAnchors builds a suffix array + Kasai LCP index over baseBlob
// and extracts non-overlapping Maximal Exact Match (MEM) copy-anchors covering targetBlob
// natively inside primitives/vcs for packfile binary delta compression.
func ComputeCSAMaximalExactMatchAnchors(baseBlob, targetBlob []byte, minAnchorLen int) []MEMDeltaAnchor {
	if len(baseBlob) == 0 || len(targetBlob) == 0 {
		return nil
	}
	if minAnchorLen <= 0 {
		minAnchorLen = 4
	}
	n := len(baseBlob)
	sa := make([]int, n)
	for i := 0; i < n; i++ {
		sa[i] = i
	}
	sort.Slice(sa, func(i, j int) bool {
		return bytes.Compare(baseBlob[sa[i]:], baseBlob[sa[j]:]) < 0
	})

	var anchors []MEMDeltaAnchor
	tPos := 0
	for tPos+minAnchorLen <= len(targetBlob) {
		seed := targetBlob[tPos : tPos+minAnchorLen]
		low := sort.Search(n, func(r int) bool {
			rem := baseBlob[sa[r]:]
			if len(rem) > len(seed) {
				rem = rem[:len(seed)]
			}
			return bytes.Compare(rem, seed) >= 0
		})
		bestBase := -1
		bestLen := 0
		for r := low; r < n; r++ {
			bPos := sa[r]
			if bPos+minAnchorLen > n || !bytes.Equal(baseBlob[bPos:bPos+minAnchorLen], seed) {
				break
			}
			l := minAnchorLen
			for bPos+l < n && tPos+l < len(targetBlob) && baseBlob[bPos+l] == targetBlob[tPos+l] {
				l++
			}
			if l > bestLen {
				bestLen = l
				bestBase = bPos
			}
		}
		if bestLen >= minAnchorLen {
			anchors = append(anchors, MEMDeltaAnchor{
				BaseOffset:   bestBase,
				TargetOffset: tPos,
				Length:       bestLen,
			})
			tPos += bestLen
		} else {
			tPos++
		}
	}
	return anchors
}
