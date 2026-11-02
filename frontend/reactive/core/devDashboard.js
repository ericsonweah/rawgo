
"use strict";

/**
 * resources/assets/js/reactive/core/devDashboard.js
 * -----------------------------------------------------------------------------
 * Developer Diagnostics Panel (DevHUD) for RawNode-Reactive.
 *
 * ✅ Cache + Queue stats
 * ✅ Online/offline status
 * ✅ CPU + Memory usage
 * ✅ Expand/collapse (click or Ctrl+Shift+D)
 * ✅ Live event log (onEnqueue, onFlush, onRevalidate, onError, etc.)
 * ✅ Zero dependencies, build-free, scheduler-aware
 */

import { signal, effect } from "../libs/reactivity.js";

export function mountDevDashboard(env = {}) {
  const {
    cache,
    offlineQueue,
    schedule = "microtask",
    pollInterval = 2000,
    maxLogs = 15,
  } = env;

  if (typeof document === "undefined") return;
  if (document.getElementById("RawNodeDevDashboard")) return; // prevent duplicates

  // ───────────────────────────────────────────────────────────────
  // DOM
  // ───────────────────────────────────────────────────────────────
  const el = document.createElement("div");
  el.id = "RawNodeDevDashboard";
  Object.assign(el.style, {
    position: "fixed",
    right: "8px",
    bottom: "8px",
    zIndex: 999999,
    background: "rgba(17,17,17,0.9)",
    color: "#0f0",
    font: "12px/1.4 monospace",
    padding: "6px 8px",
    borderRadius: "6px",
    minWidth: "180px",
    whiteSpace: "pre",
    userSelect: "none",
    cursor: "pointer",
    transition: "all 0.25s ease-out",
  });
  document.body.appendChild(el);

  // ───────────────────────────────────────────────────────────────
  // Signals
  // ───────────────────────────────────────────────────────────────
  const online = signal(navigator.onLine);
  const queueSize = signal(offlineQueue ? offlineQueue.info().pending : 0);
  const cacheSize = signal(cache && cache.size ? cache.size() : 0);
  const staleCount = signal(0);
  const cpu = signal(0);
  const memUsed = signal(0);
  const memLimit = signal(0);
  const expanded = signal(false);
  const logs = signal([]); // array of log strings

  // ───────────────────────────────────────────────────────────────
  // Event listeners
  // ───────────────────────────────────────────────────────────────
  addEventListener("online", () => online.set(true));
  addEventListener("offline", () => online.set(false));

  el.addEventListener("click", () => expanded.set(!expanded()));
  addEventListener("keydown", (e) => {
    if (e.ctrlKey && e.shiftKey && e.code === "KeyD") {
      expanded.set(!expanded());
    }
  });

  window.RawNodeHUD = {
    toggle: () => expanded.set(!expanded()),
    hide: () => (el.style.display = "none"),
    show: () => (el.style.display = "block"),
    log: (msg) => addLog(msg, "manual"),
  };

  // ───────────────────────────────────────────────────────────────
  // Log helpers
  // ───────────────────────────────────────────────────────────────
  function addLog(message, type = "info") {
    const ts = new Date().toISOString().split("T")[1].split(".")[0];
    const prefix =
      type === "error" ? "❌" : type === "warn" ? "⚠️" : type === "ok" ? "✅" : "•";
    const line = `${prefix} [${ts}] ${message}`;
    const arr = logs();
    arr.push(line);
    if (arr.length > maxLogs) arr.shift();
    logs.set([...arr]);
  }

  // Attach hooks
  // if (offlineQueue?.hooks) {
  //   offlineQueue.hooks.use({
  // Attach hooks (Standardized .use API)
  if (offlineQueue && typeof offlineQueue.use === 'function') {
    offlineQueue.use({
      onEnqueue: (job) => addLog(`Queued job ${job.id}`, "warn"),
      onFlush: (job) => addLog(`Flushed job ${job.id}`, "ok"),
      onError: (job, err) => addLog(`Error job ${job.id}: ${err.message}`, "error"),
      onReplay: (id, status) => addLog(`Replayed ${id} (${status})`, "ok"),
      onInit: (count) => addLog(`Restored ${count} queued jobs`, "info"),
    });
  }

  // if (cache?.observers) {
  //   cache.observers.use({
  if (cache && typeof cache.use === 'function') {
    cache.use({
      onSet: (k) => addLog(`Cache set: ${k}`, "ok"),
      onEvict: (k) => addLog(`Cache evicted: ${k}`, "warn"),
      onRevalidate: (k) => addLog(`Cache revalidated: ${k}`, "ok"),
    });
  }

  // ───────────────────────────────────────────────────────────────
  // Polling (cooperative)
  // ───────────────────────────────────────────────────────────────
  async function poll() {
    if (offlineQueue) queueSize.set(offlineQueue.info().pending);
    if (cache && cache.size) cacheSize.set(cache.size());
    if (cache && cache.info) {
      const info = cache.info();
      staleCount.set(
        info.keys
          ? info.keys.filter((k) => {
              const rec = cache.get ? cache.get(k) : null;
              return rec && rec.stale;
            }).length
          : 0
      );
    }

    // CPU + memory
    try {
      if (performance && performance.now) {
        const t0 = performance.now();
        await Promise.resolve();
        const t1 = performance.now();
        const lag = Math.min(100, Math.max(0, t1 - t0));
        cpu.set(Math.round((lag / 16.6) * 100));
      }
      if (performance.memory) {
        const m = performance.memory;
        memUsed.set(Math.round(m.usedJSHeapSize / 1048576));
        memLimit.set(Math.round(m.jsHeapSizeLimit / 1048576));
      }
    } catch {}

    if (schedule === "raf") requestAnimationFrame(poll);
    else setTimeout(poll, pollInterval);
  }
  poll();

  // ───────────────────────────────────────────────────────────────
  // Render
  // ───────────────────────────────────────────────────────────────
  effect(() => {
    const state = online() ? "🟢 online" : "🔴 offline";
    const base =
`RawNode-Reactive HUD
state: ${state}
cache: ${cacheSize()} (stale ${staleCount()})
queue: ${queueSize()} pending`;

    if (!expanded()) {
      el.textContent = base;
      el.style.opacity = "0.9";
      el.style.fontSize = "12px";
      return;
    }

    const adv =
`${base}
cpu: ${cpu()}%
mem: ${memUsed()}${memLimit() ? "/" + memLimit() : ""} MB
mode: ${schedule}
logs:
${logs().slice(-maxLogs).join("\n")}
[click or Ctrl+Shift+D to toggle]`;

    el.textContent = adv;
    el.style.opacity = "1";
    el.style.fontSize = "13px";
  });

  console.log("[RawNode] Dev Dashboard mounted");
}
