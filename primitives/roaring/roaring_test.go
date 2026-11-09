package roaring

import (
	"reflect"
	"testing"
)

func TestRoaringBitmapContainersBitwiseOpsAndFacetIndex(t *testing.T) {
	// 1. Array container (sparse) + Run container (contiguous range)
	b1 := Of(5, 10, 20, 70000)
	b1.AddRange(65536*2+100, 65536*2+500) // 401 contiguous elements in chunk 2 -> RunContainer

	arrays, _, runs := b1.ContainerStats()
	if arrays != 2 || runs != 1 {
		t.Fatalf("expected 2 array containers and 1 run container, got arrays=%d runs=%d", arrays, runs)
	}
	if !b1.Contains(10) || !b1.Contains(65536*2+250) || b1.Contains(999) {
		t.Fatalf("unexpected Contains behavior on b1")
	}

	// 2. Bitwise And, Or, AndNot & Binary Serialization
	a := Of(1, 2, 3, 100000)
	b := Of(2, 3, 4, 100000)
	inter := And(a, b)
	if !reflect.DeepEqual(inter.ToSlice(), []uint32{2, 3, 100000}) {
		t.Fatalf("unexpected And: %v", inter.ToSlice())
	}
	diff := AndNot(a, b)
	if !reflect.DeepEqual(diff.ToSlice(), []uint32{1}) {
		t.Fatalf("unexpected AndNot: %v", diff.ToSlice())
	}

	wire := b1.EncodeBinary()
	restored, err := DecodeBinary(wire)
	if err != nil || restored.Cardinality() != b1.Cardinality() {
		t.Fatalf("DecodeBinary failed: card=%d err=%v", restored.Cardinality(), err)
	}

	// 3. Multi-Attribute FacetIndex
	fIdx := NewFacetIndex()
	fIdx.IndexDocument(101, map[string]string{"env": "prod", "region": "us-east", "status": "200"})
	fIdx.IndexDocument(102, map[string]string{"env": "prod", "region": "us-east", "status": "500"})
	fIdx.IndexDocument(103, map[string]string{"env": "staging", "region": "us-east", "status": "200"})

	hits := fIdx.QueryAnd(
		map[string]string{"env": "prod", "region": "us-east"},
		map[string]string{"status": "500"},
	)
	if !reflect.DeepEqual(hits, []uint32{101}) {
		t.Fatalf("expected facet hit [101], got %v", hits)
	}
}
