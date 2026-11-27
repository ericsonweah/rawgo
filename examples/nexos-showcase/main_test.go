package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestStandaloneShowcaseAndBrowserRuntimeEndToEnd(t *testing.T) {
	app, err := NewShowcaseApp(t.TempDir())
	if err != nil {
		t.Fatalf("NewShowcaseApp failed: %v", err)
	}

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/__test/rewind" && r.Method == http.MethodPost {
			gen, _, err := app.RewindToSnapshot(4, "r1-49-restored")
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"ok":true,"buildId":%q,"runtimeId":%q,"epoch":%q}`, gen.BuildID, gen.RuntimeID, gen.Epoch)
			return
		}
		app.Server.ServeHTTP(w, r)
	}))
	defer ts.Close()

	// Exercise the actual JavaScript NexosBrowserRuntime, ActionClient, and ClientRecoveryCoordinator against the live Go server!
	frontendNexosPath, err := filepath.Abs("../../frontend/nexos/index.js")
	if err != nil {
		t.Fatal(err)
	}

	script := fmt.Sprintf(`
import assert from 'node:assert/strict';
import {
  NexosBrowserRuntime,
  createActionClient,
} from %q;

const baseUrl = %q;

// 1. Fetch initial SSR document GET / (count starts at 9)
const ssrRes = await fetch(baseUrl + '/');
assert.equal(ssrRes.status, 200);
const html = await ssrRes.text();
assert.ok(html.includes('Count: 9'), 'SSR HTML must contain Count: 9');

const stateMatch = html.match(/<script type="application\/json" id="nexos-state"[^>]*>([^<]+)<\/script>/);
assert.ok(stateMatch, 'SSR HTML must contain #nexos-state script');
const initialEnvelope = JSON.parse(stateMatch[1]);
assert.equal(initialEnvelope.loaderData.count, 9);

const stateNode = {
  textContent: stateMatch[1],
  getAttribute(name) { return name === 'nonce' ? 'nexos-nonce-default' : null; },
};
const islandEl = {
  attributes: new Map([['data-nexos-island', 'counter-island']]),
  getAttribute(n) { return this.attributes.get(n) ?? null; },
  setAttribute(n, v) { this.attributes.set(n, String(v)); },
};
const outletEl = {
  innerHTML: '<div data-nexos-island="counter-island">Count: 9</div>',
  attributes: new Map(),
  getAttribute(n) { return this.attributes.get(n) ?? null; },
  setAttribute(n, v) { this.attributes.set(n, String(v)); },
  querySelector(sel) {
    if (sel.includes('counter-island')) return islandEl;
    return this;
  },
};
const headEl = { innerHTML: '' };
const mockDoc = {
  title: '',
  head: headEl,
  body: outletEl,
  documentElement: outletEl,
  querySelector(sel) {
    if (sel === '#nexos-state') return stateNode;
    if (sel === '[data-nexos-outlet]') return outletEl;
    if (sel === 'head') return headEl;
    return outletEl.querySelector(sel);
  },
  querySelectorAll() { return []; },
  addEventListener() {},
  removeEventListener() {},
};

const mountedCounts = [];
let disposedIslands = 0;

const runtime = new NexosBrowserRuntime({
  document: mockDoc,
  window: { location: { origin: baseUrl }, history: { pushState() {} } },
  fetch: globalThis.fetch,
  moduleLoader: async (spec) => ({
    mount({ state }) {
      mountedCounts.push(state.loaderData.count);
      return () => { disposedIslands += 1; };
    },
  }),
});

const bootRes = await runtime.boot();
assert.equal(bootRes.ok, true);
assert.equal(mountedCounts[0], 9);

// 2. Invoke durable named action 'increment' via ActionClient -> count becomes 10
const actions = createActionClient(
  [{ id: 'action.counter.increment', actionName: 'increment', path: '/__nexos/mutations/actions/increment', parameters: [] }],
  { baseUrl, recovery: runtime.recovery, fetch: globalThis.fetch },
);
const act1 = await actions.increment({ body: { delta: 1 }, idempotencyKey: 'e2e-idem-key-001' });
assert.equal(act1.status, 200);
assert.equal(act1.data.count, 10);
assert.equal(act1.replayed, false);

// Replay with same Idempotency-Key -> replayed: true, count stays 10
const actReplay = await actions.increment({ body: { delta: 1 }, idempotencyKey: 'e2e-idem-key-001' });
assert.equal(actReplay.replayed, true);
assert.equal(actReplay.data.count, 10);

// 3. Trigger server-side operational snapshot rewind back to count 4 (epoch r1-49-restored)
const rewindRes = await fetch(baseUrl + '/__test/rewind', { method: 'POST' });
const rewindMeta = await rewindRes.json();
assert.equal(rewindMeta.ok, true);
assert.equal(rewindMeta.epoch, 'r1-49-restored');

// 4. Stale client navigation with old epoch must fail closed with NEXOS_RECOVERY_EPOCH_MISMATCH and retire old generation
await assert.rejects(
  () => runtime.navigate('/'),
  { code: 'NEXOS_RECOVERY_EPOCH_MISMATCH' },
);
assert.ok(disposedIslands >= 1, 'Stale island must be disposed on epoch mismatch');

// 5. Fetch fresh bootstrap document for restored epoch and recover runtime -> state is replaced by 4 (not merged with 9/10)
const restoredSsrRes = await fetch(baseUrl + '/');
const restoredHtml = await restoredSsrRes.text();
const restoredMatch = restoredHtml.match(/<script type="application\/json" id="nexos-state"[^>]*>([^<]+)<\/script>/);
const restoredEnvelope = JSON.parse(restoredMatch[1]);
assert.equal(restoredEnvelope.loaderData.count, 4);

const recRes = await runtime.recover({
  state: restoredEnvelope,
  outletHtml: '<div data-nexos-island="counter-island">Count: 4</div>',
  reason: 'snapshot-restore',
});
assert.equal(recRes.ok, true);
assert.equal(recRes.loaderData.count, 4);
assert.equal(recRes.generation.epoch, 'r1-49-restored');
assert.equal(mountedCounts[mountedCounts.length - 1], 4);

await runtime.dispose();
`, frontendNexosPath, ts.URL)

	cmd := exec.Command("node", "--input-type=module", "-e", script)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("End-to-end browser runtime + Go server verification failed: %v\nOutput:\n%s", err, string(out))
	}

	// Also verify static and stream routes on the standalone server
	staticResp, err := http.Get(ts.URL + "/guides/rendering")
	if err != nil {
		t.Fatal(err)
	}
	staticResp.Body.Close()
	if staticResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK for /guides/rendering, got %d", staticResp.StatusCode)
	}

	streamResp, err := http.Get(ts.URL + "/stream")
	if err != nil {
		t.Fatal(err)
	}
	var sb strings.Builder
	buf := make([]byte, 2048)
	for {
		n, rErr := streamResp.Body.Read(buf)
		if n > 0 {
			sb.Write(buf[:n])
		}
		if rErr != nil {
			break
		}
	}
	streamResp.Body.Close()
	if !strings.Contains(sb.String(), `data-nexos-stream-chunk="s1"`) {
		t.Fatalf("expected streamed chunk s1 in /stream response: %s", sb.String())
	}
}
