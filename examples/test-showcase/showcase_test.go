package testshowcase

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ericsonweah/rawgo/primitives/test"
)

func TestInventoryServiceWithRawGoTest(t *testing.T) {
	t.Parallel()

	clock := test.NewFakeClock(time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC))
	auditSpy := test.NewSpy(func(rc OrderReceipt) (string, error) {
		return "audit-" + rc.OrderID, nil
	})

	svc := NewInventoryService(map[string]int{
		"SKU-BOLT":   20,
		"SKU-GASKET": 5,
	}, clock.Now, auditSpy.Call)

	// 1. Table-driven domain assertions + ErrorIs
	cases := []struct {
		name      string
		req       OrderRequest
		wantStock int
		wantErr   error
	}{
		{
			name:      "valid bolt order",
			req:       OrderRequest{OrderID: "ord-1", SKU: "SKU-BOLT", Quantity: 5},
			wantStock: 15,
		},
		{
			name:    "duplicate order id rejected",
			req:     OrderRequest{OrderID: "ord-1", SKU: "SKU-BOLT", Quantity: 1},
			wantErr: ErrDuplicateOrder,
		},
		{
			name:    "insufficient stock rejected",
			req:     OrderRequest{OrderID: "ord-2", SKU: "SKU-GASKET", Quantity: 99},
			wantErr: ErrInsufficientStock,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rc, err := svc.PlaceOrder(tc.req)
			if tc.wantErr != nil {
				test.RequireErrorIs(t, err, tc.wantErr)
				return
			}
			test.RequireNoError(t, err)
			test.RequireEqual(t, rc.RemainingStock, tc.wantStock)
		})
	}

	// Wait deterministically for the async audit notification spy without blind sleeps
	test.RequireNoError(t, auditSpy.WaitForCalls(t.Context(), 1))
	test.RequireEqual(t, auditSpy.Calls()[0].Input.OrderID, "ord-1")

	// 2. HTTP Handler Client & Loopback Server Client
	for _, loopback := range []bool{false, true} {
		modeName := "in-process"
		if loopback {
			modeName = "loopback-server"
		}
		t.Run(modeName, func(t *testing.T) {
			var client *test.HTTPClient
			if loopback {
				client = test.NewLoopbackServerClient(t, svc.Handler())
			} else {
				client = test.NewHandlerClient(t, svc.Handler())
			}

			client.Get("/form").
				RequireStatus(http.StatusOK).
				AssertCookie("inv_session", "active")
			test.RequireEqual(t, client.LastCSRFToken(), "showcase-csrf-token-2026")

			resStock := client.GetJSON("/api/stock").RequireStatus(http.StatusOK)
			test.RequireTrue(t, resStock.AssertJSONPath("status", "ok"))
			test.RequireTrue(t, resStock.AssertJSONPath("items.0.sku", "SKU-BOLT"))

			orderID := "ord-http-" + modeName
			resOrder := client.PostJSON("/api/orders", OrderRequest{
				OrderID:  orderID,
				SKU:      "SKU-BOLT",
				Quantity: 2,
			}, true).RequireStatus(http.StatusCreated)
			test.RequireTrue(t, resOrder.AssertJSONPath("order_id", orderID))
		})
	}

	// 3. Golden JSON Snapshot with timestamp scrubber
	goldenDir := t.TempDir()
	rc, err := svc.PlaceOrder(OrderRequest{OrderID: "ord-golden", SKU: "SKU-GASKET", Quantity: 2})
	test.RequireNoError(t, err)
	rawJSON, err := json.Marshal(rc)
	test.RequireNoError(t, err)

	test.RequireTrue(t, test.AssertGoldenJSON(t, "receipt.golden.json", rawJSON,
		test.WithGoldenDir(goldenDir),
		test.WithUpdateGolden(true),
		test.WithAllowUpdateInCI(true),
		test.WithTimestampScrubber(),
	))

	// Advance clock by 2 hours; scrubbed golden comparison still matches deterministically
	clock.Advance(2 * time.Hour)
	rc.CommittedAt = clock.Now()
	rawJSONLater, err := json.Marshal(rc)
	test.RequireNoError(t, err)
	test.RequireTrue(t, test.AssertGoldenJSON(t, "receipt.golden.json", rawJSONLater,
		test.WithGoldenDir(goldenDir),
		test.WithTimestampScrubber(),
	))

	// 4. Go 1.27 testing/synctest bubble via RunSyncBubble
	test.RunSyncBubble(t, func(bt *testing.T) {
		err := WaitReady(bt.Context(), 5*time.Second)
		test.RequireNoError(bt, err)
	})

	// 5. Property-based check: stock conservation invariant
	test.RequireTrue(t, test.CheckProperty(t, test.GenSlice(test.GenIntRange(1, 5), 10), func(quantities []int) error {
		const initial = 100
		s := NewInventoryService(map[string]int{"ITEM": initial}, clock.Now, nil)
		deducted := 0
		for i, q := range quantities {
			_, err := s.PlaceOrder(OrderRequest{
				OrderID:  fmt.Sprintf("p-%d", i),
				SKU:      "ITEM",
				Quantity: q,
			})
			if err == nil {
				deducted += q
			}
		}
		rem := s.stock["ITEM"]
		if rem+deducted != initial {
			return fmt.Errorf("stock invariant violated: rem=%d + deducted=%d != %d", rem, deducted, initial)
		}
		return nil
	}, test.WithIterations(40), test.WithPropertySeed(20261106)))

	// 6. Report stream parsing
	stream := strings.Join([]string{
		`{"Action":"start","Package":"github.com/ericsonweah/rawgo/examples/test-showcase"}`,
		`{"Action":"run","Package":"github.com/ericsonweah/rawgo/examples/test-showcase","Test":"TestInventory"}`,
		`{"Action":"pass","Package":"github.com/ericsonweah/rawgo/examples/test-showcase","Test":"TestInventory","Elapsed":0.004}`,
		`{"Action":"pass","Package":"github.com/ericsonweah/rawgo/examples/test-showcase","Elapsed":0.005}`,
	}, "\n")
	rep, err := test.ParseTestJSONStream(strings.NewReader(stream), test.ReportParseOptions{ProcessExitCode: 0})
	test.RequireNoError(t, err)
	test.RequireTrue(t, rep.OverallPassed)
	var summary bytes.Buffer
	test.RequireNoError(t, rep.WriteHumanSummary(&summary))
	test.ContainsSubstring(t, summary.String(), "PASS")
}
