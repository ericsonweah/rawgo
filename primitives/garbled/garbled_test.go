package garbled

import "testing"

func TestGarbledMillionairesAndSLAReserveAuction(t *testing.T) {
	// 1. Direct Millionaires 16-bit ripple comparator check across edge cases
	cases := [][2]uint64{
		{0, 0}, {0, 1}, {1, 0}, {137, 138}, {138, 138}, {139, 138}, {65534, 65535}, {65535, 65534},
	}
	for _, tc := range cases {
		c := NewCircuit()
		xa := c.AllocInputs(16)
		yb := c.AllocInputs(16)
		out := c.LessOrEqualUnsigned(xa, yb)
		c.OutputWires = []int{out}

		bundle, sec, err := Garble(c)
		if err != nil {
			t.Fatalf("Garble: %v", err)
		}
		if bundle.FreeXORGates < bundle.CiphertextGates {
			t.Fatalf("expected Free-XOR gates (%d) >= ciphertext gates (%d)", bundle.FreeXORGates, bundle.CiphertextGates)
		}
		inMap := make(map[int]WireLabel)
		mA, _ := sec.EncodeUnsignedBits(xa, tc[0])
		mB, _ := sec.EncodeUnsignedBits(yb, tc[1])
		for k, v := range mA {
			inMap[k] = v
		}
		for k, v := range mB {
			inMap[k] = v
		}
		bits, _, err := Evaluate(bundle, inMap)
		if err != nil {
			t.Fatalf("Evaluate(%d <= %d): %v", tc[0], tc[1], err)
		}
		want := uint8(0)
		if tc[0] <= tc[1] {
			want = 1
		}
		if bits[0] != want {
			t.Fatalf("LessOrEqualUnsigned(%d, %d) = %d, want %d", tc[0], tc[1], bits[0], want)
		}
	}

	// 2. Multi-Cloud SLA Reserve Auction presets
	clearRep, err := EvaluateMultiCloudSLAReserveAuction(SLAReserveAuctionSpec{
		Preset: "competitive_baremetal_reserve_clear",
	})
	if err != nil {
		t.Fatalf("competitive_baremetal_reserve_clear: %v", err)
	}
	// Bids effective: 154, 138 (equinix), 173; reserve=185 -> winner equinix, second-price=154!
	if !clearRep.ReserveCleared || clearRep.Verdict != "CLEARED_PRIVATE_RESERVE" ||
		clearRep.WinningProviderID != "equinix-metal-m3-large" || clearRep.ClearedEffectiveCents != 154 ||
		clearRep.LosingBidsRedacted != 2 {
		t.Fatalf("unexpected clearRep: %+v", clearRep)
	}

	rejRep, err := EvaluateMultiCloudSLAReserveAuction(SLAReserveAuctionSpec{
		Preset: "sub_reserve_collusion_reject",
	})
	if err != nil {
		t.Fatalf("sub_reserve_collusion_reject: %v", err)
	}
	if rejRep.ReserveCleared || rejRep.Verdict != "REJECTED_EXCEEDS_PRIVATE_RESERVE" || rejRep.ClearedEffectiveCents != 0 {
		t.Fatalf("expected REJECTED_EXCEEDS_PRIVATE_RESERVE with zeroed price, got %+v", rejRep)
	}

	tamperRep, err := EvaluateMultiCloudSLAReserveAuction(SLAReserveAuctionSpec{
		Preset: "tampered_wire_label_audit",
	})
	if err != nil {
		t.Fatalf("tampered_wire_label_audit: %v", err)
	}
	if tamperRep.AuthenticDecodeOK || tamperRep.Verdict != "TAMPERED_WIRE_REJECTED" {
		t.Fatalf("expected TAMPERED_WIRE_REJECTED, got %+v", tamperRep)
	}
}
