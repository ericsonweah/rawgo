package arithcode

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"testing"
)

func buildSkewedH010Payload(n int) []byte {
	// ~98.75% 0x00, ~0.85% 0x01, ~0.30% 0x02, ~0.10% 0x03 => H0 ~ 0.106 bits/byte.
	buf := make([]byte, n)
	for i := 0; i < n; i++ {
		r := (i*7919 + 31) % 2000
		switch {
		case r < 1975:
			buf[i] = 0x00
		case r < 1992:
			buf[i] = 0x01
		case r < 1998:
			buf[i] = 0x02
		default:
			buf[i] = 0x03
		}
	}
	return buf
}

func buildStructuredEnglishJSONISO20022XMLCorpus() (english, jsonDoc, xmlDoc []byte) {
	engUnit := "Asymmetric Numeral Systems and conditional context arithmetic coding approach the fundamental Shannon conditional entropy limit on structured natural language texts without requiring dictionary external dependencies. "
	english = []byte(strings.Repeat(engUnit, 28))

	var jb strings.Builder
	jb.WriteString(`{"batch_id":"BATCH-2026-11-16","currency":"USD","entries":[`)
	for i := 0; i < 60; i++ {
		if i > 0 {
			jb.WriteByte(',')
		}
		fmt.Fprintf(&jb, `{"seq":%d,"account":"acct:nostro:usd:%02d","direction":"CRDT","amount_minor":%d,"status":"BOOKED"}`,
			i+1, i%8, 100000+(i*2500))
	}
	jb.WriteString(`]}`)
	jsonDoc = []byte(jb.String())

	var xb strings.Builder
	xb.WriteString(`<?xml version="1.0" encoding="UTF-8"?><Document xmlns="urn:iso:std:iso:20022:tech:xsd:camt.053.001.10"><BkToCstmrStmt><GrpHdr><MsgId>MSG-20261116-001</MsgId></GrpHdr><Stmt>`)
	for i := 0; i < 45; i++ {
		fmt.Fprintf(&xb, `<Ntry><Amt Ccy="USD">%d.00</Amt><CdtDbtInd>CRDT</CdtDbtInd><Sts><Cd>BOOK</Cd></Sts><NtryDtls><TxDtls><Refs><EndToEndId>E2E-%04d</EndToEndId></Refs></TxDtls></NtryDtls></Ntry>`,
			1500+i*25, i+1)
	}
	xb.WriteString(`</Stmt></BkToCstmrStmt></Document>`)
	xmlDoc = []byte(xb.String())
	return english, jsonDoc, xmlDoc
}

func TestBuildNormalizedANSTableInvariantsAndExtremeSkew(t *testing.T) {
	if Version != "v0.2.0" {
		t.Fatalf("Version = %q, want v0.2.0", Version)
	}

	// 256 active symbols where 255 symbols have count=1 and symbol 0 has count=1,000,000.
	counts := make([]uint32, 256)
	counts[0] = 1_000_000
	for s := 1; s < 256; s++ {
		counts[s] = 1
	}

	for _, sb := range []uint{8, 10, 12, 14, 16} {
		tbl, err := BuildNormalizedANSTable(counts, sb)
		if err != nil {
			t.Fatalf("BuildNormalizedANSTable(scaleBits=%d) failed: %v", sb, err)
		}
		var sum uint32
		for s := 0; s < 256; s++ {
			if tbl.Freqs[s] < 1 {
				t.Fatalf("scaleBits=%d symbol %d got zero frequency despite counts[%d]=%d", sb, s, s, counts[s])
			}
			if tbl.Cum[s] != sum {
				t.Fatalf("scaleBits=%d Cum[%d]=%d, want %d", sb, s, tbl.Cum[s], sum)
			}
			sum += tbl.Freqs[s]
		}
		if sum != (uint32(1) << sb) {
			t.Fatalf("scaleBits=%d sum=%d, want %d", sb, sum, uint32(1)<<sb)
		}
	}

	if _, err := BuildNormalizedANSTable(make([]uint32, 256), 12); !errors.Is(err, ErrEmptyANSDistribution) {
		t.Fatalf("expected ErrEmptyANSDistribution, got %v", err)
	}
	if _, err := BuildNormalizedANSTable(counts, 7); !errors.Is(err, ErrInvalidANSScaleBits) {
		t.Fatalf("expected ErrInvalidANSScaleBits for scaleBits=7, got %v", err)
	}
}

func TestRANSInterleavedAndTANSShannonGapAndEdgeCases(t *testing.T) {
	skewed := buildSkewedH010Payload(16384)
	h0 := ComputeShannonEntropy(skewed)
	if h0 < 0.08 || h0 > 0.14 {
		t.Fatalf("expected skewed benchmark H0 ~ 0.10 bits/byte, got %.4f", h0)
	}

	rans32, err := NewRANSCodec(14, 32)
	if err != nil {
		t.Fatalf("NewRANSCodec(14, 32) failed: %v", err)
	}
	rans64, err := NewRANSCodec(14, 64)
	if err != nil {
		t.Fatalf("NewRANSCodec(14, 64) failed: %v", err)
	}
	tans, err := NewTANSCodec(12)
	if err != nil {
		t.Fatalf("NewTANSCodec(12) failed: %v", err)
	}

	// Verify Shannon entropy gap < 0.03 bits/symbol across 32-bit rANS, 64-bit rANS, 4-way Interleaved rANS, and tANS!
	enc32, err := rans32.Encode(skewed)
	if err != nil {
		t.Fatalf("rans32.Encode failed: %v", err)
	}
	dec32, err := rans32.Decode(enc32)
	if err != nil || !bytes.Equal(dec32, skewed) {
		t.Fatalf("rans32 round-trip failed: %v", err)
	}
	gap32 := float64(len(enc32)*8)/float64(len(skewed)) - h0
	if gap32 >= 0.03 {
		t.Fatalf("expected 32-bit rANS Shannon entropy gap < 0.03 bits/sym, got %.5f (H0=%.5f)", gap32, h0)
	}

	enc64, err := rans64.Encode(skewed)
	if err != nil {
		t.Fatalf("rans64.Encode failed: %v", err)
	}
	dec64, err := rans64.Decode(enc64)
	if err != nil || !bytes.Equal(dec64, skewed) {
		t.Fatalf("rans64 round-trip failed: %v", err)
	}
	gap64 := float64(len(enc64)*8)/float64(len(skewed)) - h0
	if gap64 >= 0.03 {
		t.Fatalf("expected 64-bit rANS Shannon entropy gap < 0.03 bits/sym, got %.5f (H0=%.5f)", gap64, h0)
	}

	encInter, err := InterleavedRANSEncode(skewed, 14)
	if err != nil {
		t.Fatalf("InterleavedRANSEncode failed: %v", err)
	}
	decInter, err := InterleavedRANSDecode(encInter)
	if err != nil || !bytes.Equal(decInter, skewed) {
		t.Fatalf("InterleavedRANSDecode failed: %v", err)
	}
	gapInter := float64(len(encInter)*8)/float64(len(skewed)) - h0
	if gapInter >= 0.03 {
		t.Fatalf("expected 4-way interleaved rANS Shannon entropy gap < 0.03 bits/sym, got %.5f (H0=%.5f)", gapInter, h0)
	}

	encTANS, err := tans.Encode(skewed)
	if err != nil {
		t.Fatalf("tans.Encode failed: %v", err)
	}
	decTANS, err := tans.Decode(encTANS)
	if err != nil || !bytes.Equal(decTANS, skewed) {
		t.Fatalf("tans.Decode failed: %v", err)
	}
	gapTANS := float64(len(encTANS)*8)/float64(len(skewed)) - h0
	if gapTANS >= 0.03 {
		t.Fatalf("expected tANS Shannon entropy gap < 0.03 bits/sym, got %.5f (H0=%.5f)", gapTANS, h0)
	}

	// Test Uniform Random (non-multiple-of-4 lengths), Single-Symbol Degenerate, 1-byte, and Empty payloads across all codecs.
	rng := rand.New(rand.NewSource(20261116))
	uniformOdd := make([]byte, 8195)
	_, _ = rng.Read(uniformOdd)

	payloads := [][]byte{
		{},
		{0x7F},
		{0xAA, 0xBB},
		{0x01, 0x02, 0x03},
		bytes.Repeat([]byte{0x42}, 5000), // single-symbol degenerate
		uniformOdd,
	}
	for idx, p := range payloads {
		for _, c := range []*RANSCodec{rans32, rans64} {
			s, errE := c.Encode(p)
			if errE != nil {
				t.Fatalf("case %d RANS(%d) Encode failed: %v", idx, c.WordBits, errE)
			}
			got, errD := c.Decode(s)
			if errD != nil || !bytes.Equal(got, p) {
				t.Fatalf("case %d RANS(%d) round-trip mismatch: err=%v", idx, c.WordBits, errD)
			}
		}

		si, errI := InterleavedRANSEncode(p, 12)
		if errI != nil {
			t.Fatalf("case %d InterleavedRANSEncode failed: %v", idx, errI)
		}
		goti, errID := InterleavedRANSDecode(si)
		if errID != nil || !bytes.Equal(goti, p) {
			t.Fatalf("case %d InterleavedRANSDecode mismatch: err=%v", idx, errID)
		}

		st, errT := tans.Encode(p)
		if errT != nil {
			t.Fatalf("case %d TANS Encode failed: %v", idx, errT)
		}
		gott, errTD := tans.Decode(st)
		if errTD != nil || !bytes.Equal(gott, p) {
			t.Fatalf("case %d TANS Decode mismatch: err=%v", idx, errTD)
		}
	}

	// Corruption checks.
	if _, err := InterleavedRANSDecode(encInter[:len(encInter)-2]); !errors.Is(err, ErrCorruptRANSStream) {
		t.Fatalf("expected ErrCorruptRANSStream on truncated interleaved stream, got %v", err)
	}
	if _, err := tans.Decode(encTANS[:len(encTANS)-2]); !errors.Is(err, ErrCorruptTANSStream) {
		t.Fatalf("expected ErrCorruptTANSStream on truncated tANS stream, got %v", err)
	}
}

func TestAdaptiveOrder1BeatsOrder0OnEnglishJSONAndISO20022XML(t *testing.T) {
	english, jsonDoc, xmlDoc := buildStructuredEnglishJSONISO20022XMLCorpus()

	cases := []struct {
		name string
		data []byte
	}{
		{"EnglishProse", english},
		{"StructuredJSON", jsonDoc},
		{"ISO20022Camt053XML", xmlDoc},
	}

	for _, tc := range cases {
		h0 := ComputeShannonEntropy(tc.data)
		h1 := ComputeOrder1ConditionalEntropy(tc.data)
		if h1 >= h0 {
			t.Fatalf("%s: expected H1 (%.3f) < H0 (%.3f)", tc.name, h1, h0)
		}

		order0Adap := EncodeAdaptiveArithmetic(tc.data)
		order0Stat, _ := EncodeStaticArithmetic(tc.data)
		order0RANS, err := InterleavedRANSEncode(tc.data, 12)
		if err != nil {
			t.Fatalf("%s InterleavedRANSEncode failed: %v", tc.name, err)
		}

		order1 := EncodeAdaptiveOrder1(tc.data)
		dec, err := DecodeAdaptiveOrder1(order1)
		if err != nil || !bytes.Equal(dec, tc.data) {
			t.Fatalf("%s DecodeAdaptiveOrder1 round-trip failed: err=%v", tc.name, err)
		}

		if len(order1) >= len(order0Adap) || len(order1) >= len(order0Stat) || len(order1) >= len(order0RANS) {
			t.Fatalf("%s: expected Order-1 (%d B) strictly smaller than Order-0 adaptive (%d B), static (%d B), and rANS (%d B)",
				tc.name, len(order1), len(order0Adap), len(order0Stat), len(order0RANS))
		}
	}

	// Empty + rescaling binary stress test for Order-1.
	emptyEnc := EncodeAdaptiveOrder1(nil)
	emptyDec, err := DecodeAdaptiveOrder1(emptyEnc)
	if err != nil || len(emptyDec) != 0 {
		t.Fatalf("Order-1 empty round-trip failed: %v", err)
	}

	stress := make([]byte, 32768)
	for i := range stress {
		if i%3 == 0 {
			stress[i] = byte(i & 0xFF)
		} else {
			stress[i] = stress[i-1] ^ 0x5A // strong Markov transition X_t = X_{t-1} ^ 0x5A
		}
	}
	stressEnc := EncodeAdaptiveOrder1(stress)
	stressDec, err := DecodeAdaptiveOrder1(stressEnc)
	if err != nil || !bytes.Equal(stressDec, stress) {
		t.Fatalf("Order-1 rescaling binary stress round-trip failed: %v", err)
	}
}

func BenchmarkInterleavedRANS4Way_Encode(b *testing.B) {
	 _, _, xmlDoc := buildStructuredEnglishJSONISO20022XMLCorpus()
	data := bytes.Repeat(xmlDoc, 4)
	b.SetBytes(int64(len(data)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := InterleavedRANSEncode(data, 12)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkInterleavedRANS4Way_Decode(b *testing.B) {
	_, _, xmlDoc := buildStructuredEnglishJSONISO20022XMLCorpus()
	data := bytes.Repeat(xmlDoc, 4)
	stream, err := InterleavedRANSEncode(data, 12)
	if err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(len(data)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		dec, err := InterleavedRANSDecode(stream)
		if err != nil || len(dec) != len(data) {
			b.Fatal(err)
		}
	}
}

func BenchmarkTANSCodec_Decode(b *testing.B) {
	_, _, xmlDoc := buildStructuredEnglishJSONISO20022XMLCorpus()
	data := bytes.Repeat(xmlDoc, 4)
	codec, _ := NewTANSCodec(12)
	stream, err := codec.Encode(data)
	if err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(len(data)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		dec, err := codec.Decode(stream)
		if err != nil || len(dec) != len(data) {
			b.Fatal(err)
		}
	}
}

func BenchmarkAdaptiveOrder1_EncodeISO20022XML(b *testing.B) {
	_, _, xmlDoc := buildStructuredEnglishJSONISO20022XMLCorpus()
	b.SetBytes(int64(len(xmlDoc)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		enc := EncodeAdaptiveOrder1(xmlDoc)
		if len(enc) == 0 {
			b.Fatal("empty")
		}
	}
}

func BenchmarkAdaptiveOrder1_DecodeISO20022XML(b *testing.B) {
	_, _, xmlDoc := buildStructuredEnglishJSONISO20022XMLCorpus()
	enc := EncodeAdaptiveOrder1(xmlDoc)
	b.SetBytes(int64(len(xmlDoc)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		dec, err := DecodeAdaptiveOrder1(enc)
		if err != nil || len(dec) != len(xmlDoc) {
			b.Fatal(err)
		}
	}
}
