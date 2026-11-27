package waf

import "testing"

func TestScorePayloadKolmogorovNCDAnomalyInWAF(t *testing.T) {
	baselines := [][]byte{
		[]byte(`{"action":"list_items","page":1,"limit":20,"sort":"created_at"}`),
		[]byte(`{"action":"get_item","id":"item_1024","include_meta":true}`),
	}
	benign := []byte(`{"action":"list_items","page":2,"limit":20,"sort":"created_at"}`)
	exploit := []byte("X9!qK#7mP$2vL@4zR&8wN%1tY^5bF*3hJ(6dG)0cM_9qW+2eR-7uI=4oP[8aS]3")

	sBenign, err := ScorePayloadKolmogorovNCDAnomaly(benign, baselines, 0.75)
	if err != nil {
		t.Fatalf("ScorePayloadKolmogorovNCDAnomaly failed: %v", err)
	}
	sExploit, err := ScorePayloadKolmogorovNCDAnomaly(exploit, baselines, 0.75)
	if err != nil {
		t.Fatalf("ScorePayloadKolmogorovNCDAnomaly failed: %v", err)
	}
	if sBenign.MinBaselineNCD >= sExploit.MinBaselineNCD || !sExploit.IsAnomalous {
		t.Fatalf("expected benign NCD (%.4f) < exploit NCD (%.4f) and exploit flagged, got benign=%+v exploit=%+v",
			sBenign.MinBaselineNCD, sExploit.MinBaselineNCD, sBenign, sExploit)
	}
}
