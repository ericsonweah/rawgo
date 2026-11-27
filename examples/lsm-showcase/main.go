package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"

	"github.com/ericsonweah/rawgo/primitives/lsm"
)

type ShowcaseSummary struct {
	Stats            lsm.Stats
	PrefixMatches    int
	SnapshotIsolated bool
	TornTailTrimmed  bool
	ManifestValid    bool
	HTTPStatus       int
}

func runLSMShowcase(dir string) (ShowcaseSummary, error) {
	eng, err := lsm.Open(lsm.Options{
		Dir:                    dir,
		MemTableFlushThreshold: 1024,
		BlockKeys:              8,
		BloomBitsPerKey:        10,
		L0CompactionTrigger:    2,
		SyncMode:               lsm.SyncAlways,
	})
	if err != nil {
		return ShowcaseSummary{}, err
	}

	for i := 0; i < 64; i++ {
		k := []byte(fmt.Sprintf("acct:us-east:%04d", i))
		v := []byte(fmt.Sprintf(`{"id":%d,"balance":%d}`, i, (i+1)*100))
		if err := eng.Put(k, v); err != nil {
			_ = eng.Close()
			return ShowcaseSummary{}, err
		}
	}

	// Capture point-in-time MVCC snapshot before mutating key 0000 and compacting.
	snap := eng.NewSnapshot()
	if err := eng.Put([]byte("acct:us-east:0000"), []byte(`{"id":0,"balance":999999}`)); err != nil {
		_ = snap.Close()
		_ = eng.Close()
		return ShowcaseSummary{}, err
	}
	if err := eng.CompactAll(); err != nil {
		_ = snap.Close()
		_ = eng.Close()
		return ShowcaseSummary{}, err
	}

	snapVal, snapOK, err := snap.Get([]byte("acct:us-east:0000"))
	_ = snap.Close()
	if err != nil {
		_ = eng.Close()
		return ShowcaseSummary{}, err
	}
	snapIsolated := snapOK && string(snapVal) == `{"id":0,"balance":100}`

	scanned, err := eng.ScanPrefix([]byte("acct:us-east:001"), 20)
	if err != nil {
		_ = eng.Close()
		return ShowcaseSummary{}, err
	}

	// Verify standalone HTTPHandler endpoint.
	srv := httptest.NewServer(eng.HTTPHandler())
	resp, err := http.Get(srv.URL + "/get?key=acct:us-east:0000")
	httpStatus := 0
	if err == nil {
		httpStatus = resp.StatusCode
		_ = resp.Body.Close()
	}
	srv.Close()
	if err != nil {
		_ = eng.Close()
		return ShowcaseSummary{}, err
	}

	// Write one un-flushed WAL key, close engine, append a simulated torn tail to wal.log, and reopen.
	if err := eng.Put([]byte("acct:us-east:9999"), []byte(`{"id":9999,"balance":500}`)); err != nil {
		_ = eng.Close()
		return ShowcaseSummary{}, err
	}
	stBeforeClose := eng.Stats()
	if err := eng.Close(); err != nil {
		return ShowcaseSummary{}, err
	}

	walPath := filepath.Join(dir, "wal.log")
	wf, err := os.OpenFile(walPath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return ShowcaseSummary{}, err
	}
	_, _ = wf.Write([]byte{0x01, 0xaa, 0xbb}) // simulated crash mid-record
	_ = wf.Close()

	inspBefore, err := lsm.InspectDir(dir)
	if err != nil {
		return ShowcaseSummary{}, err
	}

	reopened, err := lsm.Open(lsm.Options{Dir: dir, SyncMode: lsm.SyncAlways})
	if err != nil {
		return ShowcaseSummary{}, err
	}
	recoveredVal, recoveredOK, err := reopened.Get([]byte("acct:us-east:9999"))
	_ = reopened.Close()
	if err != nil || !recoveredOK || string(recoveredVal) != `{"id":9999,"balance":500}` {
		return ShowcaseSummary{}, fmt.Errorf("expected WAL key acct:us-east:9999 after torn-tail recovery, ok=%v err=%v", recoveredOK, err)
	}

	inspAfter, err := lsm.InspectDir(dir)
	if err != nil {
		return ShowcaseSummary{}, err
	}

	return ShowcaseSummary{
		Stats:            stBeforeClose,
		PrefixMatches:    len(scanned),
		SnapshotIsolated: snapIsolated,
		TornTailTrimmed:  inspBefore.WALTornTailBytes == 3 && inspAfter.WALTornTailBytes == 0,
		ManifestValid:    inspAfter.ManifestValid && inspAfter.AllSSTablesCRCValid,
		HTTPStatus:       httpStatus,
	}, nil
}

func main() {
	tmp, err := os.MkdirTemp("", "rawgo-lsm-showcase-*")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(tmp)

	sum, err := runLSMShowcase(tmp)
	if err != nil {
		panic(err)
	}
	fmt.Printf("LSM v0.2.0 showcase ok: compactions=%d prefix_matches=%d snapshot_isolated=%v torn_tail_trimmed=%v manifest_valid=%v http_status=%d\n",
		sum.Stats.CompactionsTotal, sum.PrefixMatches, sum.SnapshotIsolated, sum.TornTailTrimmed, sum.ManifestValid, sum.HTTPStatus)
}
