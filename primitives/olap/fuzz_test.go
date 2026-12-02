package olap

import (
	"bytes"
	"context"
	"encoding/binary"
	"math"
	"testing"
)

func FuzzOLAPSketchesAndQuery(f *testing.F) {
	f.Add([]byte("US\x00Enterprise\x00100\x00EU\x00Pro\x00250"), uint8(10), uint8(1))
	f.Add([]byte{}, uint8(4), uint8(0))
	f.Add([]byte{0xff, 0x00, 0x7f, 0x80, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08}, uint8(12), uint8(2))

	ops := []string{"=", "!=", ">", ">=", "<", "<="}
	aggFuncs := []string{"SUM", "COUNT", "AVG", "MIN", "MAX"}
	modes := []GroupByMode{GroupStandard, GroupRollup, GroupCube}

	f.Fuzz(func(t *testing.T, data []byte, prec byte, modeSel byte) {
		p := (prec % 9) + 4 // [4..12] keeps per-iteration fuzz fast
		h1 := NewHLLSketch(p)
		h2 := NewHLLSketch(p)
		d1 := NewDDSketch(0.01)
		d2 := NewDDSketch(0.01)

		var rows []Row
		regions := []string{"US", "EU", "APAC", "LATAM"}
		tiers := []string{"Free", "Pro", "Enterprise"}

		for i := 0; i < len(data); i += 8 {
			chunk := data[i:min(len(data), i+8)]
			s := string(chunk)
			if (i/8)%2 == 0 {
				h1.AddString(s)
			} else {
				h2.AddBytes(chunk)
			}
			var u uint64
			var buf [8]byte
			copy(buf[:], chunk)
			u = binary.LittleEndian.Uint64(buf[:])
			val := float64(int16(u&0xffff)) * 0.25
			if (i/8)%2 == 0 {
				d1.Add(val)
			} else {
				d2.Add(val)
			}
			if len(rows) < 32 {
				rows = append(rows, Row{
					"id":     int(i / 8),
					"region": regions[int(buf[0])%len(regions)],
					"tier":   tiers[int(buf[1])%len(tiers)],
					"amount": val,
				})
			}
		}

		if err := h1.Merge(h2); err != nil {
			t.Fatalf("unexpected HLL merge error: %v", err)
		}
		_ = h1.Estimate()

		if err := d1.Merge(d2); err != nil {
			t.Fatalf("unexpected DDSketch merge error: %v", err)
		}
		for _, q := range []float64{-0.1, 0.0, 0.5, 0.95, 0.99, 1.0, math.NaN()} {
			v := d1.Quantile(q)
			if math.IsNaN(v) || math.IsInf(v, 0) {
				t.Fatalf("unexpected non-finite quantile for q=%v: %v", q, v)
			}
		}

		eng := NewEngine()
		eng.LoadTable("fact", rows)
		eng.LoadTable("dim_region", []Row{
			{"region": "US", "zone": "amer"},
			{"region": "EU", "zone": "emea"},
			{"region": "APAC", "zone": "apac"},
		})

		op := ops[int(modeSel)%len(ops)]
		fn := aggFuncs[int(prec)%len(aggFuncs)]
		gm := modes[int(modeSel)%len(modes)]

		_, _, err := eng.Execute(QuerySpec{
			FromTable: "fact",
			Joins: []JoinClause{
				{RightTable: "dim_region", LeftCol: "region", RightCol: "region", JoinType: "LEFT"},
			},
			Where: []Predicate{
				{Column: "amount", Op: op, Value: 10.0},
			},
			GroupBy:   []string{"region", "tier"},
			GroupMode: gm,
			Aggregates: []AggSpec{
				{Func: fn, Column: "amount", Alias: "metric"},
				{Func: "COUNT", Column: "id", Alias: "cnt"},
			},
			OrderBy:   "metric",
			OrderDesc: modeSel%2 == 0,
			Limit:     10,
		})
		if err != nil {
			t.Fatalf("Engine.Execute failed: %v", err)
		}
	})
}

func TestHLLAddStringZeroAllocAndHashParity(t *testing.T) {
	samples := []string{
		"",
		"a",
		"ab",
		"abcdefg",
		"abcdefgh",
		"abcdefghi",
		"tenant-event-00012345-longer-string-payload",
	}
	for _, s := range samples {
		got := hashString64(s)
		want := hashBytes64([]byte(s))
		if got != want {
			t.Fatalf("hashString64(%q) = %#x, want %#x", s, got, want)
		}
	}

	h := NewHLLSketch(10)
	input := "zero-alloc-distinct-trace-key-123456"
	allocs := testing.AllocsPerRun(200, func() {
		h.AddString(input)
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs for HLLSketch.AddString, got %v", allocs)
	}
}

func TestOLAPCLISelfTestJSON(t *testing.T) {
	var out, errBuf bytes.Buffer
	code := RunCLI(context.Background(), []string{"self-test", "--json"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("expected exit code 0, got %d (stderr=%s, stdout=%s)", code, errBuf.String(), out.String())
	}
	if !bytes.Contains(out.Bytes(), []byte(`"ok":true`)) {
		t.Fatalf("expected ok:true in JSON output, got %s", out.String())
	}
}
