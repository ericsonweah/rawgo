
'use strict';
// resources/assets/js/reactive/libs/ws/applyDomPatch.js
/**
 * applyDomPatch
 * -------------
 * Applies a DOM patch by updating the innerHTML of a target element.
 *
 * @param {Object} param0 - The parameters object.
 * @param {string} param0.target - The CSS selector of the target element.
 * @param {string} param0.html - The HTML string to set as innerHTML.
 */

export function applyDomPatch({ target, html }) {
  const el = document.querySelector(target);
  if (el) el.innerHTML = html;
}
