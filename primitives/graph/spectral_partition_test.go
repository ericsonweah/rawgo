package graph

import (
	"reflect"
	"testing"
)

func TestSpectralGraphPartitionerInGraph(t *testing.T) {
	p, err := NewSpectralGraphPartitioner(6)
	if err != nil {
		t.Fatalf("NewSpectralGraphPartitioner failed: %v", err)
	}
	p.AddLink(0, 1, 3.0)
	p.AddLink(1, 2, 3.0)
	p.AddLink(0, 2, 3.0)
	p.AddLink(3, 4, 3.0)
	p.AddLink(4, 5, 3.0)
	p.AddLink(3, 5, 3.0)
	p.AddLink(2, 3, 0.1)

	rep := p.Partition()
	if rep.Lambda2 <= 0 {
		t.Fatalf("expected positive lambda2, got %f", rep.Lambda2)
	}
	a, b := []int{0, 1, 2}, []int{3, 4, 5}
	if !(reflect.DeepEqual(rep.ShardA, a) && reflect.DeepEqual(rep.ShardB, b)) &&
		!(reflect.DeepEqual(rep.ShardA, b) && reflect.DeepEqual(rep.ShardB, a)) {
		t.Fatalf("unexpected spectral partition: %v vs %v", rep.ShardA, rep.ShardB)
	}
}
