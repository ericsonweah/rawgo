package main

import (
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/lsm"
)

func runLSMShowcase(dir string) (lsm.Stats, int, error) {
	eng, err := lsm.Open(lsm.Options{
		Dir:                    dir,
		MemTableFlushThreshold: 1024,
		BlockKeys:              8,
		BloomBitsPerKey:        10,
		L0CompactionTrigger:    2,
	})
	if err != nil {
		return lsm.Stats{}, 0, err
	}
	defer func() { _ = eng.Close() }()

	for i := 0; i < 64; i++ {
		k := []byte(fmt.Sprintf("acct:us-east:%04d", i))
		v := []byte(fmt.Sprintf(`{"id":%d,"balance":%d}`, i, (i+1)*100))
		if err := eng.Put(k, v); err != nil {
			return lsm.Stats{}, 0, err
		}
	}
	if err := eng.CompactAll(); err != nil {
		return lsm.Stats{}, 0, err
	}
	scanned, err := eng.ScanPrefix([]byte("acct:us-east:001"), 20)
	if err != nil {
		return lsm.Stats{}, 0, err
	}
	return eng.Stats(), len(scanned), nil
}

func main() {
	tmp, err := os.MkdirTemp("", "rawgo-lsm-showcase-*")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(tmp)

	st, count, err := runLSMShowcase(tmp)
	if err != nil {
		panic(err)
	}
	fmt.Printf("LSM showcase ok: compactions=%d prefix_matches=%d\n", st.CompactionsTotal, count)
}
