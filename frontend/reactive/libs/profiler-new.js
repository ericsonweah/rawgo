
'use strict';

// resources/assets/js/reactive/libs/profiler-new.js
/**
 * Reactive Profiler Plugin
 * Logs cache events to the console for monitoring purposes.
 */



const profiler = {
  onSet(key, val) { console.log("[Cache:set]", key); },
  onEvict(key) { console.log("[Cache:evict]", key); },
  onRevalidate(key, val) { console.log("[Cache:revalidate]", key); },
};

export { profiler };
