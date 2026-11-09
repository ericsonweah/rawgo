package roaring

import "testing"

func TestCompactToEliasFanoInRoaring(t *testing.T) {
	bm := Of(10, 45, 120, 500, 1024, 4096, 65540, 131072)
	ef := bm.CompactToEliasFano()
	if ef.Count != 8 {
		t.Fatalf("expected Count=8, got %d", ef.Count)
	}
	want := bm.ToSlice()
	for i, w := range want {
		if got := ef.Get(i); got != w {
			t.Fatalf("ef.Get(%d)=%d, want %d", i, got, w)
		}
	}
	v, ok := ef.NextGEQ(1000)
	if !ok || v != 1024 {
		t.Fatalf("expected NextGEQ(1000)=1024, got (%d, %v)", v, ok)
	}
}
