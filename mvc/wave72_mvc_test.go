package mvc_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/aaa"
	"github.com/ericsonweah/rawgo/primitives/bannai"
	"github.com/ericsonweah/rawgo/primitives/goldbergtarjan"
	"github.com/ericsonweah/rawgo/primitives/zhutakaoka"
)

func TestWave72MVCComposition(t *testing.T) {
	bundle, err := mvc.VerifyWave72Assurance(
		zhutakaoka.PresetZhuTakaokaSpec("certified_zhutakaoka_clean", "mvc-zt"),
		goldbergtarjan.PresetGoldbergTarjanSpec("certified_goldbergtarjan_hlpp_resilient", "mvc-gt"),
		bannai.PresetBannaiSpec("certified_bannai_lyndon_clean", "mvc-bn"),
		aaa.PresetAAASpec("certified_aaa_rational_optimal", "mvc-aaa"),
	)
	if err != nil {
		t.Fatalf("VerifyWave72Assurance: %v", err)
	}
	if !bundle.AllPassed || bundle.HighestOrdinal != 512 {
		t.Fatalf("unexpected Wave 72 bundle: %+v", bundle)
	}
}
