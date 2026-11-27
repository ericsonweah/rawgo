package main

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/roaring"
)

func runDemo() ([]uint32, int, error) {
	idx := roaring.NewFacetIndex()
	idx.IndexDocument(1, map[string]string{"tier": "enterprise", "active": "true"})
	idx.IndexDocument(2, map[string]string{"tier": "enterprise", "active": "false"})
	idx.IndexDocument(3, map[string]string{"tier": "enterprise", "active": "true"})

	hits := idx.QueryAnd(map[string]string{"tier": "enterprise"}, map[string]string{"active": "false"})
	bm := roaring.Of(hits...)
	bm.AddRange(1000, 1100)
	return hits, bm.Cardinality(), nil
}

func main() {
	hits, card, err := runDemo()
	if err != nil {
		panic(err)
	}
	fmt.Printf("FacetHits=%v Cardinality=%d\n", hits, card)
}
