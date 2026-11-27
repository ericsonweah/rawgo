package live

import (
	"encoding/json"
	"fmt"
	"html"
	"sync"
)

// Origin: RawGo Reactive Formula Cell Sync over Live (synchronized with primitives/formula).
// Maintains standalone independence of primitives/live while enabling fine-grained reactive
// spreadsheet cell DOM morph patches over /ws/live channels.

// LiveFormulaCellDelta represents a reactive cell update pushed over a Live channel.
type LiveFormulaCellDelta struct {
	SheetID   string  `json:"sheet_id"`
	Cell      string  `json:"cell"`
	Formula   string  `json:"formula,omitempty"`
	Value     float64 `json:"value"`
	Formatted string  `json:"formatted"`
}

// FormulaLiveBridge tracks reactive cell state and emits DOM morph HTML fragments & JSON deltas.
type FormulaLiveBridge struct {
	mu        sync.RWMutex
	sheets    map[string]map[string]LiveFormulaCellDelta
	listeners []func(sheetID string, deltas []LiveFormulaCellDelta, htmlFragment string)
}

// NewFormulaLiveBridge creates a reactive spreadsheet bridge for Live rooms.
func NewFormulaLiveBridge() *FormulaLiveBridge {
	return &FormulaLiveBridge{
		sheets: make(map[string]map[string]LiveFormulaCellDelta),
	}
}

// OnBroadcast registers a callback invoked with the rendered `<td data-cell="...">` morph fragment when cells change.
func (b *FormulaLiveBridge) OnBroadcast(fn func(sheetID string, deltas []LiveFormulaCellDelta, htmlFragment string)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.listeners = append(b.listeners, fn)
}

// PublishDeltas applies topological cell deltas to sheetID and broadcasts a Live DOM morph patch.
func (b *FormulaLiveBridge) PublishDeltas(sheetID string, deltas []LiveFormulaCellDelta) string {
	b.mu.Lock()
	sm := b.sheets[sheetID]
	if sm == nil {
		sm = make(map[string]LiveFormulaCellDelta)
		b.sheets[sheetID] = sm
	}
	var patchHTML string
	for i := range deltas {
		deltas[i].SheetID = sheetID
		if deltas[i].Formatted == "" {
			deltas[i].Formatted = fmt.Sprintf("%.2f", deltas[i].Value)
		}
		sm[deltas[i].Cell] = deltas[i]
		patchHTML += fmt.Sprintf(
			`<td id="cell-%s-%s" data-cell="%s" data-formula="%s" data-value="%.4f">%s</td>`,
			html.EscapeString(sheetID),
			html.EscapeString(deltas[i].Cell),
			html.EscapeString(deltas[i].Cell),
			html.EscapeString(deltas[i].Formula),
			deltas[i].Value,
			html.EscapeString(deltas[i].Formatted),
		)
	}
	listeners := make([]func(string, []LiveFormulaCellDelta, string), len(b.listeners))
	copy(listeners, b.listeners)
	b.mu.Unlock()

	for _, fn := range listeners {
		fn(sheetID, deltas, patchHTML)
	}
	return patchHTML
}

// MarshalSheetState returns the JSON-encoded snapshot of all cells in sheetID.
func (b *FormulaLiveBridge) MarshalSheetState(sheetID string) ([]byte, error) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return json.Marshal(b.sheets[sheetID])
}
