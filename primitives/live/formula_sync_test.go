package live

import (
	"strings"
	"testing"
)

func TestFormulaLiveSync(t *testing.T) {
	bridge := NewFormulaLiveBridge()
	var captured string
	bridge.OnBroadcast(func(sheetID string, deltas []LiveFormulaCellDelta, htmlFragment string) {
		captured = htmlFragment
	})

	frag := bridge.PublishDeltas("fin-model", []LiveFormulaCellDelta{
		{Cell: "A1", Value: 500, Formatted: "500.00"},
		{Cell: "B1", Formula: "=A1*2", Value: 1000, Formatted: "1000.00"},
	})
	if !strings.Contains(frag, `id="cell-fin-model-B1"`) || captured != frag {
		t.Fatalf("unexpected live formula fragment: %s", frag)
	}
}
