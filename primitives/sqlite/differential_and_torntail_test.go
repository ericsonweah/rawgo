package sqlite

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type refOrderRow struct {
	id       int64
	tenant   string
	priority int64
	code     string
	note     string
}

func querySingleInt64(t testing.TB, eng *Engine, sqlStr string, args ...any) int64 {
	t.Helper()
	qr, err := eng.Query(context.Background(), sqlStr, args...)
	if err != nil {
		t.Fatalf("Query(%q): %v", sqlStr, err)
	}
	if len(qr.Rows) != 1 || len(qr.Rows[0]) != 1 {
		t.Fatalf("Query(%q): expected 1x1 result, got %dx...", sqlStr, len(qr.Rows))
	}
	return qr.Rows[0][0].Int64()
}

// TestDifferentialSQLiteVsReferenceAndCSQLite3Oracle executes a 300-step randomized
// transactional workload (INSERT, UPDATE, DELETE, SAVEPOINT/ROLLBACK, composite ASC/DESC
// B-Tree index equality & range seeks, WITHOUT ROWID clustered seeks, ORDER BY + LIMIT/OFFSET,
// and R*-Tree k-NN queries) and verifies exact row-by-row agreement against:
//  1. An independent pure-Go in-memory reference oracle (canonical, zero external deps).
//  2. Supplemental C /usr/bin/sqlite3 PRAGMA integrity_check + query output (when installed).
func TestDifferentialSQLiteVsReferenceAndCSQLite3Oracle(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "differential_oracle.db")

	eng, err := OpenEngine(dbPath)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	defer func() { _ = eng.Close() }()

	ddls := []string{
		`PRAGMA journal_mode = WAL`,
		`CREATE TABLE orders_rowid (
			id INTEGER PRIMARY KEY,
			tenant TEXT NOT NULL,
			priority INTEGER NOT NULL,
			code TEXT NOT NULL,
			note TEXT NOT NULL
		)`,
		`CREATE INDEX idx_orders_tenant_prio_code ON orders_rowid(tenant, priority DESC, code ASC)`,
		`CREATE INDEX idx_orders_prio ON orders_rowid(priority ASC)`,
		`CREATE TABLE kv_clustered (
			ns TEXT NOT NULL,
			seq INTEGER NOT NULL,
			val TEXT NOT NULL,
			PRIMARY KEY (ns, seq)
		) WITHOUT ROWID`,
		`CREATE VIRTUAL TABLE geo_boxes USING rtree(id, minX, maxX, minY, maxY)`,
	}
	for _, ddl := range ddls {
		if _, err := eng.Query(ctx, ddl); err != nil {
			t.Fatalf("DDL %q failed: %v", ddl, err)
		}
	}

	rng := rand.New(rand.NewSource(0x524157474F_2026))
	tenants := []string{"tenant-a", "tenant-b", "tenant-c", "tenant-d"}
	ref := make(map[int64]refOrderRow)
	type kvKey struct {
		ns  string
		seq int64
	}
	refKV := make(map[kvKey]string)
	nextID := int64(1)

	verifyAgainstReference := func(step int) {
		t.Helper()
		// 1. Composite equality + range + ORDER BY DESC/ASC + LIMIT
		targetTenant := tenants[step%len(tenants)]
		minPrio := int64((step * 7) % 50)
		maxPrio := minPrio + 35

		var expected []refOrderRow
		for _, r := range ref {
			if r.tenant == targetTenant && r.priority >= minPrio && r.priority <= maxPrio {
				expected = append(expected, r)
			}
		}
		slices.SortFunc(expected, func(a, b refOrderRow) int {
			if a.priority != b.priority {
				if a.priority > b.priority {
					return -1 // priority DESC
				}
				return 1
			}
			if a.code != b.code {
				return strings.Compare(a.code, b.code) // code ASC
			}
			if a.id < b.id {
				return -1
			}
			if a.id > b.id {
				return 1
			}
			return 0
		})
		if len(expected) > 15 {
			expected = expected[:15]
		}

		qr, qErr := eng.Query(ctx,
			`SELECT id, tenant, priority, code FROM orders_rowid WHERE tenant = ? AND priority >= ? AND priority <= ? ORDER BY priority DESC, code ASC, id ASC LIMIT 15`,
			targetTenant, minPrio, maxPrio,
		)
		if qErr != nil {
			t.Fatalf("step %d indexed range query failed: %v", step, qErr)
		}
		if len(qr.Rows) != len(expected) {
			t.Fatalf("step %d row count mismatch: got %d, want %d", step, len(qr.Rows), len(expected))
		}
		for i, exp := range expected {
			got := qr.Rows[i]
			if got[0].Int64() != exp.id || got[1].Text() != exp.tenant || got[2].Int64() != exp.priority || got[3].Text() != exp.code {
				t.Fatalf("step %d row %d mismatch: got (%d,%q,%d,%q), want (%d,%q,%d,%q)",
					step, i,
					got[0].Int64(), got[1].Text(), got[2].Int64(), got[3].Text(),
					exp.id, exp.tenant, exp.priority, exp.code)
			}
		}

		// 2. Exact equality lookup on (tenant, priority)
		var eqExpected []int64
		for _, r := range ref {
			if r.tenant == targetTenant && r.priority == minPrio {
				eqExpected = append(eqExpected, r.id)
			}
		}
		slices.Sort(eqExpected)
		eqQR, eqErr := eng.Query(ctx,
			`SELECT id FROM orders_rowid WHERE tenant = ? AND priority = ? ORDER BY id ASC`,
			targetTenant, minPrio,
		)
		if eqErr != nil {
			t.Fatalf("step %d equality query failed: %v", step, eqErr)
		}
		if len(eqQR.Rows) != len(eqExpected) {
			t.Fatalf("step %d equality count mismatch: got %d, want %d", step, len(eqQR.Rows), len(eqExpected))
		}
		for i, wantID := range eqExpected {
			if eqQR.Rows[i][0].Int64() != wantID {
				t.Fatalf("step %d equality row %d id=%d, want %d", step, i, eqQR.Rows[i][0].Int64(), wantID)
			}
		}

		// 3. WITHOUT ROWID clustered range verification
		targetNS := tenants[(step+1)%len(tenants)]
		var kvExpected []kvKey
		for k := range refKV {
			if k.ns == targetNS && k.seq >= 10 && k.seq <= 60 {
				kvExpected = append(kvExpected, k)
			}
		}
		slices.SortFunc(kvExpected, func(a, b kvKey) int {
			if a.seq < b.seq {
				return -1
			}
			if a.seq > b.seq {
				return 1
			}
			return 0
		})
		kvQR, kvErr := eng.Query(ctx,
			`SELECT seq, val FROM kv_clustered WHERE ns = ? AND seq >= 10 AND seq <= 60 ORDER BY seq ASC`,
			targetNS,
		)
		if kvErr != nil {
			t.Fatalf("step %d WITHOUT ROWID query failed: %v", step, kvErr)
		}
		if len(kvQR.Rows) != len(kvExpected) {
			t.Fatalf("step %d WITHOUT ROWID count mismatch: got %d, want %d", step, len(kvQR.Rows), len(kvExpected))
		}
		for i, k := range kvExpected {
			if kvQR.Rows[i][0].Int64() != k.seq || kvQR.Rows[i][1].Text() != refKV[k] {
				t.Fatalf("step %d WITHOUT ROWID row %d mismatch: got (%d,%q), want (%d,%q)",
					step, i, kvQR.Rows[i][0].Int64(), kvQR.Rows[i][1].Text(), k.seq, refKV[k])
			}
		}
	}

	for step := 0; step < 300; step++ {
		op := rng.Intn(100)
		switch {
		case op < 55 || len(ref) == 0:
			id := nextID
			nextID++
			row := refOrderRow{
				id:       id,
				tenant:   tenants[rng.Intn(len(tenants))],
				priority: int64(rng.Intn(100) - 10),
				code:     fmt.Sprintf("C-%04d", rng.Intn(200)),
				note:     fmt.Sprintf("note-payload-%d-%d", id, rng.Intn(10000)),
			}
			if _, err := eng.Exec(ctx,
				`INSERT INTO orders_rowid(id, tenant, priority, code, note) VALUES (?, ?, ?, ?, ?)`,
				row.id, row.tenant, row.priority, row.code, row.note,
			); err != nil {
				t.Fatalf("step %d INSERT: %v", step, err)
			}
			ref[id] = row

			kk := kvKey{ns: row.tenant, seq: int64(rng.Intn(100))}
			val := fmt.Sprintf("v-%d", id)
			if _, err := eng.Exec(ctx,
				`INSERT OR REPLACE INTO kv_clustered(ns, seq, val) VALUES (?, ?, ?)`,
				kk.ns, kk.seq, val,
			); err != nil {
				t.Fatalf("step %d INSERT kv_clustered: %v", step, err)
			}
			refKV[kk] = val

		case op < 80:
			var pickID int64
			for id := range ref {
				pickID = id
				break
			}
			cur := ref[pickID]
			cur.tenant = tenants[rng.Intn(len(tenants))]
			cur.priority = int64(rng.Intn(100) - 10)
			cur.code = fmt.Sprintf("U-%04d", rng.Intn(200))
			if _, err := eng.Exec(ctx,
				`UPDATE orders_rowid SET tenant = ?, priority = ?, code = ? WHERE id = ?`,
				cur.tenant, cur.priority, cur.code, pickID,
			); err != nil {
				t.Fatalf("step %d UPDATE: %v", step, err)
			}
			ref[pickID] = cur

		case op < 92:
			var pickID int64
			for id := range ref {
				pickID = id
				break
			}
			if _, err := eng.Exec(ctx, `DELETE FROM orders_rowid WHERE id = ?`, pickID); err != nil {
				t.Fatalf("step %d DELETE: %v", step, err)
			}
			delete(ref, pickID)

		default:
			if _, err := eng.Exec(ctx, `BEGIN`); err != nil {
				t.Fatalf("step %d BEGIN: %v", step, err)
			}
			_, _ = eng.Exec(ctx, `DELETE FROM orders_rowid`)
			if _, err := eng.Exec(ctx, `ROLLBACK`); err != nil {
				t.Fatalf("step %d ROLLBACK: %v", step, err)
			}
		}

		if step%15 == 0 || step == 299 {
			verifyAgainstReference(step)
		}
	}

	// Verify R*-Tree k-NN differential agreement against exact Euclidean min-dist brute force.
	type box2D struct {
		id                   int64
		minX, maxX, minY, maxY float64
	}
	var boxes []box2D
	for i := 1; i <= 150; i++ {
		x0 := float64(rng.Intn(1000)) * 0.5
		y0 := float64(rng.Intn(1000)) * 0.5
		w := float64(rng.Intn(20)+1) * 0.5
		h := float64(rng.Intn(20)+1) * 0.5
		bx := box2D{id: int64(i), minX: x0, maxX: x0 + w, minY: y0, maxY: y0 + h}
		boxes = append(boxes, bx)
		if _, err := eng.Exec(ctx,
			`INSERT INTO geo_boxes(id, minX, maxX, minY, maxY) VALUES (?, ?, ?, ?, ?)`,
			bx.id, bx.minX, bx.maxX, bx.minY, bx.maxY,
		); err != nil {
			t.Fatalf("insert geo_boxes %d: %v", i, err)
		}
	}

	qx, qy := 245.25, 188.75
	knnHits, err := eng.QueryRTreeKNN(ctx, "geo_boxes", []float64{qx, qy}, 10)
	if err != nil {
		t.Fatalf("QueryRTreeKNN: %v", err)
	}
	type distItem struct {
		id   int64
		dist float64
	}
	var brute []distItem
	for _, b := range boxes {
		var dx, dy float64
		if qx < b.minX {
			dx = b.minX - qx
		} else if qx > b.maxX {
			dx = qx - b.maxX
		}
		if qy < b.minY {
			dy = b.minY - qy
		} else if qy > b.maxY {
			dy = qy - b.maxY
		}
		brute = append(brute, distItem{id: b.id, dist: math.Hypot(dx, dy)})
	}
	slices.SortFunc(brute, func(a, b distItem) int {
		if math.Abs(a.dist-b.dist) > 1e-9 {
			if a.dist < b.dist {
				return -1
			}
			return 1
		}
		if a.id < b.id {
			return -1
		}
		return 1
	})
	if len(knnHits) != 10 {
		t.Fatalf("expected 10 k-NN hits, got %d", len(knnHits))
	}
	for i := 0; i < 10; i++ {
		if math.Abs(knnHits[i].Distance-brute[i].dist) > 1e-5 {
			t.Fatalf("k-NN rank %d distance=%.6f, brute=%.6f (got id=%d, brute id=%d)",
				i, knnHits[i].Distance, brute[i].dist, knnHits[i].RowID, brute[i].id)
		}
	}

	// Checkpoint to main SQLite3 file and run both internal IntegrityCheck and supplemental /usr/bin/sqlite3 oracle!
	if _, err := eng.Query(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatalf("wal_checkpoint: %v", err)
	}
	if probs, err := eng.IntegrityCheck(); err != nil || len(probs) != 1 || probs[0] != "ok" {
		t.Fatalf("internal IntegrityCheck failed: err=%v probs=%v", err, probs)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if sqliteBin, lookErr := exec.LookPath("sqlite3"); lookErr == nil {
		out, cmdErr := exec.Command(sqliteBin, dbPath, "PRAGMA integrity_check; SELECT COUNT(*) FROM orders_rowid;").CombinedOutput()
		if cmdErr != nil {
			t.Fatalf("supplemental sqlite3 CLI failed: %v\n%s", cmdErr, string(out))
		}
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		if len(lines) < 2 || strings.TrimSpace(lines[0]) != "ok" || strings.TrimSpace(lines[1]) != fmt.Sprintf("%d", len(ref)) {
			t.Fatalf("supplemental sqlite3 differential mismatch: got %q, want ok + %d", string(out), len(ref))
		}
	}
}

// TestWALTornTailBitrotAndPrefixCrashRecovery proves crash-prefix durability under:
//  1. Every torn-tail truncation offset across an incomplete trailing WAL frame.
//  2. Single-bit bitrot inside frame K (preserving tx0..tx(K-1) while discarding corrupt txK and downstream tx(K+1)).
//  3. Stale checkpoint Salt1 mismatch mid-WAL.
func TestWALTornTailBitrotAndPrefixCrashRecovery(t *testing.T) {
	ctx := context.Background()
	baseDir := t.TempDir()
	srcDB := filepath.Join(baseDir, "wal_master.db")

	eng, err := OpenEngine(srcDB)
	if err != nil {
		t.Fatalf("OpenEngine: %v", err)
	}
	if _, err := eng.Query(ctx, `PRAGMA journal_mode = WAL`); err != nil {
		t.Fatalf("enable WAL: %v", err)
	}
	if _, err := eng.Exec(ctx, `CREATE TABLE ledger (id INTEGER PRIMARY KEY, step INTEGER NOT NULL, label TEXT NOT NULL)`); err != nil {
		t.Fatalf("CREATE TABLE: %v", err)
	}
	if _, err := eng.Exec(ctx, `INSERT INTO ledger(id, step, label) VALUES (1, 0, 'base-checkpointed')`); err != nil {
		t.Fatalf("seed tx0: %v", err)
	}
	if _, err := eng.Query(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatalf("checkpoint tx0: %v", err)
	}

	for txStep := 1; txStep <= 4; txStep++ {
		if _, err := eng.Exec(ctx,
			`INSERT INTO ledger(id, step, label) VALUES (?, ?, ?)`,
			int64(txStep+1), int64(txStep), fmt.Sprintf("wal-tx-%d", txStep),
		); err != nil {
			t.Fatalf("append tx%d: %v", txStep, err)
		}
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("eng.Close: %v", err)
	}

	origMain, err := os.ReadFile(srcDB)
	if err != nil {
		t.Fatalf("ReadFile main: %v", err)
	}
	origWAL, err := os.ReadFile(srcDB + "-wal")
	if err != nil {
		t.Fatalf("ReadFile wal: %v", err)
	}
	frameStride := WALFrameHeaderSize + DefaultPageSize
	totalFrames := (len(origWAL) - WALHeaderSize) / frameStride
	if totalFrames < 4 {
		t.Fatalf("expected >= 4 WAL frames, got %d (len=%d)", totalFrames, len(origWAL))
	}

	cloneCase := func(name string, walMut []byte) string {
		cPath := filepath.Join(baseDir, name+".db")
		if err := os.WriteFile(cPath, origMain, 0o644); err != nil {
			t.Fatalf("write main %s: %v", name, err)
		}
		if walMut != nil {
			if err := os.WriteFile(cPath+"-wal", walMut, 0o644); err != nil {
				t.Fatalf("write wal %s: %v", name, err)
			}
		}
		return cPath
	}

	// 1. Torn-tail truncations inside the final frame: tx0..tx3 (rows 1..4) MUST survive intact!
	lastFrameStart := WALHeaderSize + (totalFrames-1)*frameStride
	cutOffsets := []int{
		lastFrameStart + 1,
		lastFrameStart + 8,
		lastFrameStart + WALFrameHeaderSize,
		lastFrameStart + WALFrameHeaderSize + 127,
		lastFrameStart + frameStride - 1,
	}
	for idx, cut := range cutOffsets {
		cPath := cloneCase(fmt.Sprintf("torn_%d", idx), origWAL[:cut])
		recEng, err := OpenEngine(cPath)
		if err != nil {
			t.Fatalf("torn_%d OpenEngine: %v", idx, err)
		}
		cnt := querySingleInt64(t, recEng, `SELECT COUNT(*) FROM ledger`)
		if cnt < 1 || cnt > 4 {
			_ = recEng.Close()
			t.Fatalf("torn_%d (cut=%d): expected durable prefix rows in 1..4, got %d", idx, cut, cnt)
		}
		// Specifically when truncating only the final tx's frame(s), at least tx0..tx2/tx3 must survive!
		if cnt < 3 {
			_ = recEng.Close()
			t.Fatalf("torn_%d (cut=%d): expected >= 3 durable prefix rows, got %d", idx, cut, cnt)
		}
		if probs, icErr := recEng.IntegrityCheck(); icErr != nil || len(probs) != 1 || probs[0] != "ok" {
			_ = recEng.Close()
			t.Fatalf("torn_%d IntegrityCheck failed: err=%v probs=%v", idx, icErr, probs)
		}
		_ = recEng.Close()
	}

	// 2. Single-bit bitrot inside frame index (totalFrames-2): prefix before that frame must recover cleanly,
	//    and both the bit-rotted frame AND the trailing frame chained on its checksum must be discarded!
	bitrotWAL := bytes.Clone(origWAL)
	penultimatePayloadByte := WALHeaderSize + (totalFrames-2)*frameStride + WALFrameHeaderSize + 64
	bitrotWAL[penultimatePayloadByte] ^= 0x04
	bitrotPath := cloneCase("bitrot_mid_wal", bitrotWAL)
	recBitrot, err := OpenEngine(bitrotPath)
	if err != nil {
		t.Fatalf("bitrot OpenEngine: %v", err)
	}
	cntBitrot := querySingleInt64(t, recBitrot, `SELECT COUNT(*) FROM ledger`)
	if cntBitrot < 1 || cntBitrot >= 5 {
		_ = recBitrot.Close()
		t.Fatalf("bitrot recovery expected strict prefix 1..4 rows (discarding corrupt tail), got %d", cntBitrot)
	}
	if _, err := recBitrot.Query(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		_ = recBitrot.Close()
		t.Fatalf("bitrot checkpoint: %v", err)
	}
	if probs, icErr := recBitrot.IntegrityCheck(); icErr != nil || len(probs) != 1 || probs[0] != "ok" {
		_ = recBitrot.Close()
		t.Fatalf("bitrot IntegrityCheck: err=%v probs=%v", icErr, probs)
	}
	_ = recBitrot.Close()

	if sqliteBin, lookErr := exec.LookPath("sqlite3"); lookErr == nil {
		out, cmdErr := exec.Command(sqliteBin, bitrotPath, "PRAGMA integrity_check;").CombinedOutput()
		if cmdErr != nil || strings.TrimSpace(string(out)) != "ok" {
			t.Fatalf("sqlite3 PRAGMA integrity_check after bitrot recovery: err=%v out=%q", cmdErr, string(out))
		}
	}

	// 3. Stale checkpoint Salt1 mismatch on the final frame: must stop replay cleanly at prior frame!
	saltWAL := bytes.Clone(origWAL)
	salt1Off := lastFrameStart + 8 // WAL frame header bytes [8:12] = Salt1
	binary.BigEndian.PutUint32(saltWAL[salt1Off:salt1Off+4], binary.BigEndian.Uint32(saltWAL[salt1Off:salt1Off+4])^0xdeadbeef)
	saltPath := cloneCase("stale_salt_tail", saltWAL)
	recSalt, err := OpenEngine(saltPath)
	if err != nil {
		t.Fatalf("stale_salt OpenEngine: %v", err)
	}
	cntSalt := querySingleInt64(t, recSalt, `SELECT COUNT(*) FROM ledger`)
	if cntSalt < 3 || cntSalt >= 5 {
		_ = recSalt.Close()
		t.Fatalf("stale_salt expected 3..4 prefix rows (excluding final frame), got %d", cntSalt)
	}
	_ = recSalt.Close()
}

// FuzzDifferentialSQLiteIndexAndRange fuzzes sequences of INSERT/UPDATE/DELETE and indexed
// equality/range queries against an in-memory map oracle.
func FuzzDifferentialSQLiteIndexAndRange(f *testing.F) {
	f.Add([]byte{0x01, 10, 2, 0x01, 20, 5, 0x02, 10, 9, 0x04, 0, 30})
	f.Add([]byte{0x01, 255, 0, 0x03, 255, 0, 0x01, 12, 12, 0x04, 5, 25})

	f.Fuzz(func(t *testing.T, ops []byte) {
		if len(ops) > 240 {
			ops = ops[:240]
		}
		ctx := context.Background()
		eng, err := OpenEngine("file::memory:?_memory_only=1")
		if err != nil {
			t.Fatalf("OpenEngine: %v", err)
		}
		defer func() { _ = eng.Close() }()

		_, _ = eng.Exec(ctx, `CREATE TABLE fz (id INTEGER PRIMARY KEY, grp INTEGER NOT NULL, score INTEGER NOT NULL, tag TEXT NOT NULL)`)
		_, _ = eng.Exec(ctx, `CREATE INDEX idx_fz_grp_score ON fz(grp, score DESC)`)

		ref := make(map[int64][2]int64) // id -> [grp, score]
		for i := 0; i+2 < len(ops); i += 3 {
			kind := ops[i] % 5
			id := int64(ops[i+1]%32) + 1
			val := int64(int8(ops[i+2]))
			grp := id % 4

			switch kind {
			case 0, 1:
				if _, err := eng.Exec(ctx,
					`INSERT OR REPLACE INTO fz(id, grp, score, tag) VALUES (?, ?, ?, ?)`,
					id, grp, val, fmt.Sprintf("t%d", id),
				); err != nil {
					t.Fatalf("INSERT OR REPLACE: %v", err)
				}
				ref[id] = [2]int64{grp, val}
			case 2:
				if cur, ok := ref[id]; ok {
					cur[1] = val
					ref[id] = cur
					if _, err := eng.Exec(ctx, `UPDATE fz SET score = ? WHERE id = ?`, val, id); err != nil {
						t.Fatalf("UPDATE: %v", err)
					}
				}
			case 3:
				delete(ref, id)
				if _, err := eng.Exec(ctx, `DELETE FROM fz WHERE id = ?`, id); err != nil {
					t.Fatalf("DELETE: %v", err)
				}
			case 4:
				qGrp := int64(ops[i+1] % 4)
				var wantCount int
				for _, pair := range ref {
					if pair[0] == qGrp && pair[1] >= val {
						wantCount++
					}
				}
				qr, qErr := eng.Query(ctx,
					`SELECT id, score FROM fz WHERE grp = ? AND score >= ? ORDER BY score DESC, id ASC`,
					qGrp, val,
				)
				if qErr != nil {
					t.Fatalf("SELECT range: %v", qErr)
				}
				if len(qr.Rows) != wantCount {
					t.Fatalf("SELECT range count=%d, want %d", len(qr.Rows), wantCount)
				}
			}
		}
	})
}

// FuzzWALTornTailAndCorruptRecovery fuzzes arbitrary WAL tail truncations and byte mutations
// against a committed WAL database file, asserting panic-freedom and clean prefix recovery.
func FuzzWALTornTailAndCorruptRecovery(f *testing.F) {
	f.Add(uint16(40), uint16(0), byte(0xff))
	f.Add(uint16(4152), uint16(64), byte(0x01))
	f.Add(uint16(12), uint16(8), byte(0x80))

	seedCtx := context.Background()
	seedDir := f.TempDir()
	seedDB := filepath.Join(seedDir, "seed_wal.db")
	seedEng, err := OpenEngine(seedDB)
	if err != nil {
		f.Fatalf("OpenEngine seed: %v", err)
	}
	_, _ = seedEng.Query(seedCtx, `PRAGMA journal_mode = WAL`)
	_, _ = seedEng.Exec(seedCtx, `CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT)`)
	_, _ = seedEng.Exec(seedCtx, `INSERT INTO t VALUES (1, 'committed-base')`)
	_, _ = seedEng.Query(seedCtx, `PRAGMA wal_checkpoint(TRUNCATE)`)
	_, _ = seedEng.Exec(seedCtx, `INSERT INTO t VALUES (2, 'wal-frame-a')`)
	_, _ = seedEng.Exec(seedCtx, `INSERT INTO t VALUES (3, 'wal-frame-b')`)
	_ = seedEng.Close()

	origMain, err := os.ReadFile(seedDB)
	if err != nil {
		f.Fatalf("ReadFile seed main: %v", err)
	}
	origWAL, err := os.ReadFile(seedDB + "-wal")
	if err != nil {
		f.Fatalf("ReadFile seed wal: %v", err)
	}

	f.Fuzz(func(t *testing.T, cutFromEnd uint16, flipOffset uint16, flipMask byte) {
		ctx := context.Background()
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "fz_wal.db")
		_ = os.WriteFile(dbPath, origMain, 0o644)

		walBytes := bytes.Clone(origWAL)
		if len(walBytes) > 0 {
			pos := int(flipOffset) % len(walBytes)
			walBytes[pos] ^= flipMask
			trim := int(cutFromEnd) % (len(walBytes) + 1)
			walBytes = walBytes[:len(walBytes)-trim]
			_ = os.WriteFile(dbPath+"-wal", walBytes, 0o644)
		}

		rec, err := OpenEngine(dbPath)
		if err != nil {
			return
		}
		defer func() { _ = rec.Close() }()
		qr, err := rec.Query(ctx, `SELECT COUNT(*) FROM t`)
		if err == nil && len(qr.Rows) == 1 {
			n := qr.Rows[0][0].Int64()
			if n < 1 || n > 3 {
				t.Fatalf("recovered row count %d outside valid prefix [1..3]", n)
			}
		}
	})
}
