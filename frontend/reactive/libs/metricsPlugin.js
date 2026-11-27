
'use strict';

// resources/assets/js/reactive/libs/metricsPlugin.js
/**
 * Queue Metrics Plugin
 * Logs queue events to the console for monitoring purposes.
 */

export const metricsPlugin = {
  onInit(count) {
    console.log(`[Queue] restored ${count} jobs from IndexedDB`);
  },
  onEnqueue(job) {
    console.log("[Queue] job enqueued", job.id, job.priority);
  },
  onFlush(job) {
    console.log("[Queue] job executed", job.id);
  },
  onError(job, err) {
    console.error("[Queue] job failed", job.id, err.message);
  },
  onReplay(id, status) {
    console.log("[Queue] API replayed", id, status);
  },
};
