package payment

import "testing"

func TestSettleVCGCombinatorialBidsInPayment(t *testing.T) {
	rep, err := SettleVCGCombinatorialBids(2, []CombinatorialBid{
		{BidderID: "tenant-alpha", BundleMask: 1, AmountCents: 6000},
		{BidderID: "tenant-beta", BundleMask: 2, AmountCents: 7000},
		{BidderID: "tenant-gamma", BundleMask: 3, AmountCents: 11000},
	})
	if err != nil {
		t.Fatalf("SettleVCGCombinatorialBids failed: %v", err)
	}
	if rep.SocialWelfareCents != 13000 || rep.TotalClearingCents != 9000 {
		t.Fatalf("expected welfare=13000 and clearing=9000, got %+v", rep)
	}
}
