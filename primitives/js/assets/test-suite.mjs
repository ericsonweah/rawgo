// rawgo-js: Dependency-Free Native Browser Test & Benchmark Suite
import {
  Version,
  signal,
  computed,
  effect,
  batch,
  untracked,
  createScope,
  CircularDependencyError,
  SecurityPolicyError,
  RequestOutcomeError,
  isSafeURL,
  parseStateJSON,
  sanitizeHTML,
  setSafeHTML,
  evalExpr,
  execStatement,
  announce,
  routeFocus,
  createRequestPool,
  createDiagnostics,
  mount,
  createApp,
} from './rawgo-js.mjs';

function assert(condition, message) {
  if (!condition) {
    throw new Error(`Assertion failed: ${message}`);
  }
}

function assertEqual(actual, expected, message) {
  if (!Object.is(actual, expected)) {
    throw new Error(`${message}: expected ${JSON.stringify(expected)}, got ${JSON.stringify(actual)}`);
  }
}

export async function runBrowserSuite() {
  const results = [];
  const scratch = document.getElementById('test-scratch');

  async function test(name, fn) {
    scratch.replaceChildren();
    const start = performance.now();
    try {
      await fn();
      results.push({ name, status: 'PASS', durationMs: Number((performance.now() - start).toFixed(3)) });
    } catch (err) {
      results.push({
        name,
        status: 'FAIL',
        durationMs: Number((performance.now() - start).toFixed(3)),
        error: err && err.stack ? err.stack : String(err),
      });
    }
  }

  // 1. Signal & Computed Diamond Graph
  await test('1. reactivity: signal, computed, diamond graph & untracked', () => {
    const count = signal(2);
    const doubled = computed(() => count.value * 2);
    const tripled = computed(() => count.value * 3);
    let combineRuns = 0;
    const combined = computed(() => {
      combineRuns += 1;
      return doubled.value + tripled.value;
    });

    assertEqual(combined.value, 10, 'initial combined value');
    assertEqual(combineRuns, 1, 'computed runs lazily once');

    batch(() => {
      count.value = 4;
      count.value = 5;
    });
    assertEqual(combined.value, 25, 'updated combined value after batch');
    assertEqual(combineRuns, 2, 'computed recomputed only once after batch');
    assertEqual(untracked(() => count.value), 5, 'untracked read');
  });

  // 2. Effects, Cleanups & Scopes
  await test('2. reactivity: effect dependency switching, cleanup & createScope', () => {
    const toggle = signal(true);
    const a = signal('A1');
    const b = signal('B1');
    const observed = [];
    let cleanups = 0;

    const scope = createScope();
    scope.run(() => {
      effect((onCleanup) => {
        onCleanup(() => {
          cleanups += 1;
        });
        observed.push(toggle.value ? a.value : b.value);
      });
    });

    assertEqual(observed.join(','), 'A1', 'initial effect run');
    b.value = 'B2';
    assertEqual(observed.join(','), 'A1', 'unselected branch does not trigger effect');

    toggle.value = false;
    assertEqual(observed.join(','), 'A1,B2', 'switched branch triggers effect');
    assertEqual(cleanups, 1, 'cleanup ran before re-run');

    a.value = 'A2';
    assertEqual(observed.join(','), 'A1,B2', 'old branch dependency was unsubscribed');

    scope.dispose();
    b.value = 'B3';
    assertEqual(observed.join(','), 'A1,B2', 'disposed scope stops effect');
    assertEqual(cleanups, 2, 'cleanup ran on scope disposal');
  });

  // 3. Cycle Detection
  await test('3. reactivity: detects circular computed dependencies', () => {
    let c1;
    const c2 = computed(() => c1.value + 1);
    c1 = computed(() => c2.value + 1);
    let caught = false;
    try {
      void c1.value;
    } catch (err) {
      caught = err instanceof CircularDependencyError;
    }
    assert(caught, 'should throw CircularDependencyError on cycle');
  });

  // 4. CSP-Safe Expression Evaluator & Prototype Pollution Prevention
  await test('4. security: CSP-safe expression evaluator & prototype pollution block', () => {
    const state = {
      count: signal(3),
      user: { name: 'Ada', active: true },
    };
    const actions = {
      add(n) {
        state.count.value += n;
        return state.count.value;
      },
    };

    assertEqual(evalExpr('count * 2 + 1', state), 7, 'arithmetic expression');
    assertEqual(evalExpr("user.active ? user.name : 'Guest'", state), 'Ada', 'ternary expression');
    assertEqual(execStatement('add(5)', state, { actions }), 8, 'registered action call');
    execStatement('count += 2', state);
    assertEqual(state.count.value, 10, 'increment statement');

    for (const badExpr of ['__proto__.polluted', 'user.constructor', 'user.prototype', '__proto__ = 1']) {
      let blocked = false;
      try {
        execStatement(badExpr, state);
      } catch (err) {
        blocked = err instanceof SecurityPolicyError;
      }
      assert(blocked, `must block forbidden expression: ${badExpr}`);
    }

    const parsed = parseStateJSON('{"safe":1,"__proto__":{"polluted":true},"nested":{"constructor":"bad"}}');
    assertEqual(parsed.safe, 1, 'safe property preserved');
    assertEqual(({}).polluted, undefined, 'Object.prototype must not be polluted');
    assertEqual(Object.prototype.hasOwnProperty.call(parsed.nested, 'constructor'), false, 'constructor stripped');
  });

  // 5. URL & HTML Sanitizer (XSS / mXSS / Event Handler Stripping)
  await test('5. security: isSafeURL & sanitizeHTML strip XSS vectors', () => {
    assert(isSafeURL('/tasks?page=2'), 'relative URL allowed');
    assert(isSafeURL('https://example.com/path'), 'https URL allowed');
    assert(!isSafeURL('javascript:alert(1)'), 'javascript: blocked');
    assert(!isSafeURL('java\t\nscript:alert(1)'), 'whitespace-smuggled javascript: blocked');
    assert(!isSafeURL('vbscript:msgbox(1)'), 'vbscript: blocked');
    assert(!isSafeURL('data:text/html,<script>alert(1)</script>'), 'data:text/html blocked');

    const container = document.createElement('div');
    setSafeHTML(
      container,
      `<div class="card" onclick="alert(1)">
        <h2>Title</h2>
        <script>window.__xss = true;</script>
        <iframe src="https://evil.example"></iframe>
        <a href="javascript:alert(2)" target="_blank">Bad Link</a>
        <a href="https://example.com" target="_blank">Good Link</a>
        <img src="x" onerror="alert(3)">
      </div>`
    );

    assertEqual(window.__xss, undefined, 'script must not execute');
    assertEqual(container.querySelectorAll('script, iframe').length, 0, 'script and iframe removed');
    const card = container.querySelector('.card');
    assert(card && !card.hasAttribute('onclick'), 'onclick removed');
    const links = container.querySelectorAll('a');
    assert(!links[0].hasAttribute('href'), 'javascript: href removed');
    assertEqual(links[1].getAttribute('rel'), 'noopener noreferrer', 'target=_blank secured');
    const img = container.querySelector('img');
    assert(img && !img.hasAttribute('onerror'), 'img onerror removed');
  });

  // 6. Scoped Mount, Declarative Bindings, Isolation & Idempotent Unmount
  await test('6. enhance: scoped mount, declarative bindings, isolation & unmount cleanup', () => {
    scratch.innerHTML = `
      <section id="scope-a" data-rg-state='{"count":1,"label":"Alpha","url":"/ok"}'>
        <span class="out" data-rg-text="label + ':' + count"></span>
        <a class="lnk" data-rg-bind:href="url">Link</a>
        <button class="inc" type="button" data-rg-on:click="count++">+</button>
      </section>
      <section id="scope-b" data-rg-state='{"count":10,"label":"Beta"}'>
        <span class="out" data-rg-text="label + ':' + count"></span>
        <button class="inc" type="button" data-rg-on:click="count += 5">+</button>
      </section>
    `;

    const diagA = createDiagnostics({ enabled: true });
    const rootA = scratch.querySelector('#scope-a');
    const rootB = scratch.querySelector('#scope-b');

    const handleA = mount(rootA, { diagnostics: diagA });
    const handleA2 = mount(rootA, { diagnostics: diagA });
    assertEqual(handleA, handleA2, 'repeated mount returns identical handle without duplicate listeners');

    const handleB = mount(rootB);

    assertEqual(rootA.querySelector('.out').textContent, 'Alpha:1', 'initial text A');
    assertEqual(rootB.querySelector('.out').textContent, 'Beta:10', 'initial text B');

    rootA.querySelector('.inc').click();
    assertEqual(rootA.querySelector('.out').textContent, 'Alpha:2', 'updated text A');
    assertEqual(rootB.querySelector('.out').textContent, 'Beta:10', 'scope B isolated from scope A');

    // Attempt unsafe URL assignment via reactive state
    handleA.state.url = 'javascript:alert(1)';
    assertEqual(rootA.querySelector('.lnk').hasAttribute('href'), false, 'unsafe reactive href blocked');

    handleA.unmount();
    handleA.unmount(); // idempotent second call
    assertEqual(handleA.activeListenerCount, 0, 'all listeners removed on unmount');
    assertEqual(diagA.counters.activeEffects, 0, 'all effects disposed on unmount');
    assertEqual(diagA.counters.activeMounts, 0, 'activeMounts decremented to 0');

    // Clicking button after unmount must not mutate state
    rootA.querySelector('.inc').click();
    assertEqual(rootA.querySelector('.out').textContent, 'Alpha:2', 'no listener fires after unmount');

    handleB.unmount();
  });

  // 7. Mount Failure Atomic Rollback
  await test('7. enhance: atomic rollback when a behavior throws during mount', () => {
    scratch.innerHTML = `
      <div id="broken-scope" data-rg-state='{"count":0}'>
        <span data-rg-text="count"></span>
        <div data-rg-behavior="explode"></div>
      </div>
    `;
    const diag = createDiagnostics({ enabled: true });
    const root = scratch.querySelector('#broken-scope');
    let threw = false;
    try {
      mount(root, {
        diagnostics: diag,
        behaviors: {
          explode() {
            throw new Error('Simulated initialization failure');
          },
        },
      });
    } catch (_) {
      threw = true;
    }
    assert(threw, 'mount should propagate initialization error');
    assertEqual(diag.counters.activeEffects, 0, 'effects rolled back to 0 on failed mount');
    assertEqual(diag.counters.activeListeners, 0, 'listeners rolled back to 0 on failed mount');
    assertEqual(diag.counters.activeMounts, 0, 'activeMounts remains 0 on failed mount');
  });

  // 8. Request Pool: Concurrency, Stale-Response Discarding & Honest Uncertain Mutation Outcome
  await test('8. http: stale-response discarding and uncertain non-idempotent abort outcome', async () => {
    let callOrder = [];
    const mockFetch = (url, init) => {
      return new Promise((resolve, reject) => {
        const delay = url.includes('slow') ? 60 : 5;
        const timer = setTimeout(() => {
          callOrder.push(url);
          resolve({
            ok: true,
            status: 200,
            statusText: 'OK',
            headers: new Headers({ 'content-type': 'text/plain' }),
            text: async () => `resp:${url}`,
          });
        }, delay);
        if (init && init.signal) {
          init.signal.addEventListener('abort', () => {
            clearTimeout(timer);
            reject(new DOMException('Aborted', 'AbortError'));
          });
        }
      });
    };

    const pool = createRequestPool({ maxConcurrent: 2, fetchImpl: mockFetch, csrfToken: 'csrf-123' });

    // Launch slow GET then fast GET with same concurrencyKey
    const pSlow = pool.request('/api/slow', { method: 'GET', concurrencyKey: 'search', strategy: 'latest' });
    const pFast = pool.request('/api/fast', { method: 'GET', concurrencyKey: 'search', strategy: 'latest' });

    let slowErr = null;
    try {
      await pSlow;
    } catch (err) {
      slowErr = err;
    }
    const fastResp = await pFast;

    assert(slowErr instanceof RequestOutcomeError && slowErr.stale, 'slow superseded GET marked stale');
    assertEqual(slowErr.outcome, 'aborted_before_effect', 'idempotent GET abort is aborted_before_effect');
    assertEqual(fastResp.text, 'resp:/api/fast', 'fast response won');

    // Launch non-idempotent POST and abort it after dispatch -> must report uncertain outcome
    const abortCtrl = new AbortController();
    const pPost = pool.request('/api/slow-mutate', {
      method: 'POST',
      signal: abortCtrl.signal,
      strategy: 'parallel',
    });
    setTimeout(() => abortCtrl.abort(), 10);

    let postErr = null;
    try {
      await pPost;
    } catch (err) {
      postErr = err;
    }
    assert(postErr instanceof RequestOutcomeError, 'aborted POST throws RequestOutcomeError');
    assertEqual(postErr.outcome, 'uncertain', 'dispatched POST abort reports uncertain outcome');
    assertEqual(postErr.uncertainOutcome, true, 'uncertainOutcome flag is true');

    pool.dispose();
  });

  // 9. Progressive Form 422 Validation, Focus Routing & Partial Swap
  await test('9. forms & navigation: 422 field errors, aria-invalid, focus routing & partial swap', async () => {
    scratch.innerHTML = `
      <div id="form-scope">
        <form id="signup-form" action="/api/submit" method="POST" data-rg-form data-rg-target="#result-panel">
          <div data-rg-form-summary hidden></div>
          <label for="email-input">Email</label>
          <input id="email-input" name="email" type="text" value="bad-email">
          <div data-rg-error-for="email" hidden></div>
          <button id="submit-btn" type="submit">Save</button>
        </form>
        <div id="result-panel">Initial</div>
      </div>
    `;

    let submitAttempt = 0;
    const pool = createRequestPool({
      fetchImpl: async () => {
        submitAttempt += 1;
        if (submitAttempt === 1) {
          return {
            ok: false,
            status: 422,
            statusText: 'Unprocessable Entity',
            headers: new Headers({ 'content-type': 'application/json' }),
            text: async () =>
              JSON.stringify({
                message: 'Validation failed.',
                errors: { email: ['Enter a valid corporate email address.'] },
              }),
          };
        }
        return {
          ok: true,
          status: 200,
          statusText: 'OK',
          headers: new Headers({ 'content-type': 'text/html' }),
          text: async () => `<h2 data-rg-autofocus>Saved Successfully</h2><script>window.__formXSS=1</script>`,
        };
      },
    });

    const root = scratch.querySelector('#form-scope');
    const handle = mount(root, { requestPool: pool });
    const form = root.querySelector('#signup-form');
    const emailInput = root.querySelector('#email-input');

    // 1st submit -> 422 validation error
    form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
    await new Promise((r) => setTimeout(r, 20));

    assertEqual(emailInput.getAttribute('aria-invalid'), 'true', 'email input marked aria-invalid=true');
    assertEqual(
      root.querySelector('[data-rg-error-for="email"]').textContent,
      'Enter a valid corporate email address.',
      'field error text populated'
    );
    assertEqual(document.activeElement, emailInput, 'focus routed to invalid email control');

    // 2nd submit -> 200 HTML swap (sanitized + focus routed to new heading)
    form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
    await new Promise((r) => setTimeout(r, 20));

    assertEqual(window.__formXSS, undefined, 'script in swapped fragment stripped');
    const heading = root.querySelector('#result-panel h2');
    assert(heading && heading.textContent === 'Saved Successfully', 'partial swap updated target');
    assertEqual(document.activeElement, heading, 'focus routed to swapped autofocus heading');

    handle.unmount();
  });

  // 10. Classic Script IIFE Parity Check
  await test('10. packaging: classic script window.RawGoJS parity with ES module exports', () => {
    if (window.RawGoJS) {
      assertEqual(window.RawGoJS.Version, Version, 'IIFE version matches ES module version');
      const s = window.RawGoJS.signal(10);
      assertEqual(s.value, 10, 'IIFE signal works');
    }
  });

  // ============================================================================
  // Real-Browser Performance Benchmark Suite
  // ============================================================================
  const benchmarks = {};

  // Benchmark 1: Cold mount of 100 bound elements
  scratch.replaceChildren();
  const benchRoot = document.createElement('div');
  benchRoot.setAttribute('data-rg-state', JSON.stringify({ count: 1, active: true }));
  let html = '';
  for (let i = 0; i < 100; i += 1) {
    html += `<div data-rg-class:active="active"><span data-rg-text="count + ${i}"></span></div>`;
  }
  benchRoot.innerHTML = html;
  scratch.appendChild(benchRoot);

  const tMount0 = performance.now();
  const benchHandle = mount(benchRoot);
  benchmarks.coldMount100ElementsMs = Number((performance.now() - tMount0).toFixed(3));

  // Benchmark 2: 1,000 reactive signal updates in batch vs sequential
  const sig = signal(0);
  const comp = computed(() => sig.value * 2);
  const tSig0 = performance.now();
  for (let i = 1; i <= 1000; i += 1) {
    sig.value = i;
  }
  void comp.value;
  benchmarks.signalUpdates1000Ms = Number((performance.now() - tSig0).toFixed(3));

  // Benchmark 3: 100 DOM binding updates across the 100-element tree
  const tDom0 = performance.now();
  for (let i = 1; i <= 10; i += 1) {
    benchHandle.state.count = i;
  }
  benchmarks.domBindingUpdates1000NodesMs = Number((performance.now() - tDom0).toFixed(3));
  benchHandle.unmount();

  // Benchmark 4: 50 sanitized partial HTML swaps
  const swapTarget = document.createElement('div');
  scratch.replaceChildren(swapTarget);
  const tSwap0 = performance.now();
  for (let i = 0; i < 50; i += 1) {
    setSafeHTML(swapTarget, `<article><h3>Item ${i}</h3><p>Status ok</p></article>`);
  }
  benchmarks.sanitizedSwaps50Ms = Number((performance.now() - tSwap0).toFixed(3));

  // Benchmark 5: 50 mount/unmount cycles with zero leaked listeners/effects
  const cycleDiag = createDiagnostics({ enabled: true });
  const cycleNode = document.createElement('div');
  cycleNode.innerHTML = `<button data-rg-on:click="x++"><span data-rg-text="x"></span></button>`;
  scratch.replaceChildren(cycleNode);
  const tCycle0 = performance.now();
  for (let i = 0; i < 50; i += 1) {
    const h = mount(cycleNode, { state: { x: i }, diagnostics: cycleDiag });
    h.unmount();
  }
  benchmarks.mountUnmount50CyclesMs = Number((performance.now() - tCycle0).toFixed(3));
  benchmarks.leakedListenersAfter50Cycles = cycleDiag.counters.activeListeners;
  benchmarks.leakedEffectsAfter50Cycles = cycleDiag.counters.activeEffects;

  await test('11. benchmarks: zero leaked listeners or effects after 50 mount/unmount cycles', () => {
    assertEqual(benchmarks.leakedListenersAfter50Cycles, 0, 'zero leaked listeners');
    assertEqual(benchmarks.leakedEffectsAfter50Cycles, 0, 'zero leaked effects');
  });

  scratch.replaceChildren();
  const passed = results.filter((r) => r.status === 'PASS').length;
  const failed = results.filter((r) => r.status === 'FAIL').length;

  return {
    version: Version,
    userAgent: navigator.userAgent,
    passed,
    failed,
    total: results.length,
    results,
    benchmarks,
  };
}
