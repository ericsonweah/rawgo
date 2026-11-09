package crypto

import (
	"bytes"
	"testing"
)

func TestShamirGF256SplitAndCombine(t *testing.T) {
	master := []byte("0123456789abcdef0123456789abcdef")
	shares, err := ShamirSplit(master, 3, 5)
	if err != nil {
		t.Fatalf("ShamirSplit failed: %v", err)
	}
	recovered, err := ShamirCombine([]ShamirShare{shares[4], shares[0], shares[2]})
	if err != nil || !bytes.Equal(recovered, master) {
		t.Fatalf("ShamirCombine mismatch: got %x want %x (err=%v)", recovered, master, err)
	}
}
