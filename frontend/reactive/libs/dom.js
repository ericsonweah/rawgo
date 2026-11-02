
"use strict";

// resources/assets/js/reactive/libs/dom.js

/**
 * rawnodelivedom – high‑performance DOM morphing with state‑safe updates,
 * keyed diffing, and rich lifecycle hooks. UMD build (no deps).
 *
 * API:
 *   const morph = rawnodelivedom(fromNode, toNodeOrHtml, options?)
 *
 * Options (all optional):
 *   - childrenOnly?: boolean                        (default: false)
 *   - getNodeKey?: (node) => string|null            (default: id || data-key)
 *   - ignore?: (el) => boolean                      (skip subtree if true)
 *   - staticAttr?: string                           (default: 'data-rn-nomorph')
 *   - preserveFocus?: boolean                       (default: true)
 *   - preserveActiveValue?: boolean                 (default: true)
 *   - preserveScroll?: boolean                      (default: false)
 *   - diffClass?: boolean                           (default: true)
 *   - diffStyle?: boolean                           (default: false)
 *   - onBeforeMatch?: (fromEl, toEl) => boolean     (return false to stop)
 *   - onBeforeMorphEl?: (fromEl, toEl) => boolean   (return false to skip)
 *   - onAfterMorphEl?:  (fromEl, toEl) => void
 *   - onNodeMoved?: (fromEl, toEl) => void
 *   - onBeforeNodeAdded?: (node) => Node|false|void
 *   - onNodeAdded?: (node) => void
 *   - onBeforeElUpdated?: (fromEl, toEl) => boolean (return false to skip)
 *   - onElUpdated?: (fromEl) => void
 *   - onBeforeElChildrenUpdated?: (fromEl, toEl) => boolean
 *   - onBeforeNodeDiscarded?: (node) => boolean     (return false to cancel)
 *   - onNodeDiscarded?: (node) => void
 *
 * Exposed helpers:
 *   rawnodelivedom.toElement(html)
 *   rawnodelivedom.utils: { toElement, isEqualNodeShallow, getNodeKeyDefault }
 *   rawnodelivedom.version
 */

// (function (global, factory) {
//     typeof exports === "object" && typeof module !== "undefined" ? (module.exports = factory()) : typeof define === "function" && define.amd ? define(factory) : ((global = global || self), (global.rawnodelivedom = factory()));
// })(this, function () {
//     "use strict";
"use strict";

    /* ────────────────────────────── environment guards ────────────────────────────── */
    var doc = typeof document === "undefined" ? undefined : document;
    var HAS_DOC = !!doc;
    var DOCUMENT_FRAGMENT_NODE = 11;
    var ELEMENT_NODE = 1;
    var TEXT_NODE = 3;
    var COMMENT_NODE = 8;
    var NS_XHTML = "http://www.w3.org/1999/xhtml";

    var HAS_TEMPLATE_SUPPORT = HAS_DOC && "content" in doc.createElement("template");
    var HAS_RANGE_SUPPORT = HAS_DOC && doc.createRange && "createContextualFragment" in doc.createRange();

    /* ──────────────────────────────── utils: fragments ────────────────────────────── */
    var _range;
    function createFragmentFromTemplate(str) {
        var t = doc.createElement("template");
        t.innerHTML = str;
        return t.content.childNodes[0];
    }
    function createFragmentFromRange(str) {
        if (!_range) {
            _range = doc.createRange();
            _range.selectNode(doc.body);
        }
        var frag = _range.createContextualFragment(str);
        return frag.childNodes[0];
    }
    function createFragmentFromWrap(str) {
        var body = doc.createElement("body");
        body.innerHTML = str;
        return body.childNodes[0];
    }
    function toElement(str) {
        if (!HAS_DOC) throw new Error("toElement requires a DOM");
        str = String(str == null ? "" : str).trim();
        if (!str) return doc.createTextNode("");
        if (HAS_TEMPLATE_SUPPORT) return createFragmentFromTemplate(str);
        if (HAS_RANGE_SUPPORT) return createFragmentFromRange(str);
        return createFragmentFromWrap(str);
    }

    /* ──────────────────────────────── utils: keys & names ─────────────────────────── */
    function getNodeKeyDefault(node) {
        if (!node) return null;
        // Prefer attribute to avoid detached .id mutation surprises
        var k = (node.getAttribute && (node.getAttribute("data-key") || node.getAttribute("id"))) || node.id;
        return k || null;
    }
    function compareNodeNames(a, b) {
        var an = a.nodeName,
            bn = b.nodeName;
        if (an === bn) return true;
        // Fast case-insensitive compare for HTML (SVG is case-sensitive and must match above)
        var ac = an.charCodeAt(0),
            bc = bn.charCodeAt(0);
        if (ac <= 90 && bc >= 97) return an === bn.toUpperCase();
        if (bc <= 90 && ac >= 97) return bn === an.toUpperCase();
        return false;
    }
    function createElementNS(name, ns) {
        return !ns || ns === NS_XHTML ? doc.createElement(name) : doc.createElementNS(ns, name);
    }
    function moveChildren(fromEl, toEl) {
        var c = fromEl.firstChild;
        while (c) {
            var n = c.nextSibling;
            toEl.appendChild(c);
            c = n;
        }
        return toEl;
    }

    /* ──────────────────────────────── utils: attrs & style ────────────────────────── */
    function parseStyle(s) {
        var out = Object.create(null);
        if (!s) return out;
        var parts = s.split(";");
        for (var i = 0; i < parts.length; i++) {
            var kv = parts[i].trim();
            if (!kv) continue;
            var p = kv.indexOf(":");
            if (p === -1) continue;
            var k = kv.slice(0, p).trim().toLowerCase();
            var v = kv.slice(p + 1).trim();
            out[k] = v;
        }
        return out;
    }
    function syncBooleanAttrProp(fromEl, toEl, name) {
        if (fromEl[name] !== toEl[name]) {
            fromEl[name] = toEl[name];
        }
        if (fromEl[name]) {
            if (!fromEl.hasAttribute(name)) fromEl.setAttribute(name, "");
        } else if (fromEl.hasAttribute(name)) {
            fromEl.removeAttribute(name);
        }
    }

    // Hot path: find a compatible 'from' for current 'to'
    function matchChild(curFrom, curTo, fromLookup, getKey) {
        // exact node?
        if (curTo.isSameNode && curTo.isSameNode(curFrom)) return curFrom;

        const toKey = getKey(curTo);
        const fromKey = getKey(curFrom);

        // keyed move?
        if (toKey && toKey !== fromKey) {
            const mf = fromLookup[toKey];
            if (mf && compareNodeNames(mf, curTo)) return mf; // reuse/move
        }

        // unkeyed: tag + nodeType must match (HTML case-insensitive, SVG case-sensitive)
        return curFrom.nodeType === curTo.nodeType && compareNodeNames(curFrom, curTo) ? curFrom : null;
    }

    // Attribute diff (class/style as deltas if configured)
    function morphAttrs(fromEl, toEl, opt) {
        if (fromEl.nodeType === DOCUMENT_FRAGMENT_NODE || toEl.nodeType === DOCUMENT_FRAGMENT_NODE) return;

        var options = opt || {};
        var diffClass = options.diffClass !== false; // default true
        var diffStyle = !!options.diffStyle; // default false

        // 1) Add / update attributes from target
        var toAttrs = toEl.attributes;
        for (var i = toAttrs.length - 1; i >= 0; i--) {
            var a = toAttrs[i];
            var ns = a.namespaceURI;
            var name = a.name;
            var value = a.value;

            // Class as delta (optional)
            if (!ns && diffClass && (name === "class" || name === "className")) {
                // Avoid full string churn when possible
                var toList = toEl.classList;
                var fromList = fromEl.classList;
                if (fromList && toList) {
                    // add missing
                    for (var j = 0; j < toList.length; j++) {
                        if (!fromList.contains(toList[j])) fromList.add(toList[j]);
                    }
                    // remove extra
                    for (var k = 0; k < fromList.length; k++) {
                        var cn = fromList.item(k);
                        if (!toList.contains(cn)) fromList.remove(cn), k--;
                    }
                    continue;
                }
                // fallback to attribute set
            }

            // Style as delta (optional)
            if (!ns && diffStyle && name === "style") {
                var fromMap = parseStyle(fromEl.getAttribute("style"));
                var toMap = parseStyle(value);
                // apply/overwrite
                for (var s in toMap) {
                    if (fromMap[s] !== toMap[s]) fromEl.style.setProperty(s, toMap[s]);
                }
                // remove extras
                for (var s2 in fromMap) {
                    if (!(s2 in toMap)) fromEl.style.removeProperty(s2);
                }
                continue;
            }

            if (ns) {
                var ln = a.localName || name;
                var cur = fromEl.getAttributeNS(ns, ln);
                if (cur !== value) fromEl.setAttributeNS(ns, ln, value);
            } else {
                var cur2 = fromEl.getAttribute(name);
                if (cur2 !== value) fromEl.setAttribute(name, value);
            }
        }

        // 2) Remove attributes not present on target
        var fromAttrs = fromEl.attributes;
        for (var d = fromAttrs.length - 1; d >= 0; d--) {
            var attr = fromAttrs[d];
            var ns2 = attr.namespaceURI;
            var nm = attr.name;
            if (ns2) {
                var ln2 = attr.localName || nm;
                if (!toEl.hasAttributeNS(ns2, ln2)) fromEl.removeAttributeNS(ns2, ln2);
            } else {
                if (!toEl.hasAttribute(nm)) fromEl.removeAttribute(nm);
            }
        }
    }

    function morphAsync(from, to, opts = {}) {
        const mode = opts.mode || "microtask";
        const budget = opts.budgetMs > 0 ? opts.budgetMs : 7;
        const maxOps = opts.maxOps > 0 ? opts.maxOps : 1024;

        // Pre – snapshot scroll+selection once
        const scrollSnap = snapshotScroll(from, opts);
        const selSnap = snapshotSelection(from, opts);

        const it = createMorphIterator(from, normalizeToNode(to), opts);
        return new Promise((resolve) => {
            function slice() {
                const start = now();
                let ops = 0;
                while (ops < maxOps && now() - start < budget) {
                    if (it.next() === true) {
                        ops++;
                        continue;
                    } // did a unit of work
                    // done
                    restoreScroll(scrollSnap, opts);
                    restoreSelection(selSnap);
                    return resolve();
                }
                // more work pending → schedule next slice
                emitOnSlice({ dtMs: now() - start, ops, queued: it.remaining() }); // dev‑only
                scheduleNext(mode, slice); // microtask | rAF | idle
            }
            slice();
        });
    }
    function snapshotSelection(root, opt) {
        if (opt.preserveSelection === false) return null;
        const doc = root.ownerDocument || document;
        const active = opt.preserveFocus !== false ? doc.activeElement : null;

        // Text inputs/textarea – keep current code path
        if (active && (active.tagName === "INPUT" || active.tagName === "TEXTAREA")) {
            try {
                return { kind: "input", el: active, s: active.selectionStart, e: active.selectionEnd, d: active.selectionDirection };
            } catch {
                return { kind: "focus", el: active };
            }
        }

        // contenteditable selection
        const sel = doc.getSelection && doc.getSelection();
        if (!sel || sel.rangeCount === 0) return active ? { kind: "focus", el: active } : null;

        const r = sel.getRangeAt(0).cloneRange();
        // compute a durable path by walking up to a keyed ancestor (id/data-key) + offsets
        const anchor = findKeyedAncestor(r.startContainer);
        return anchor ? { kind: "ce", anchor, start: charOffset(anchor, r.startContainer, r.startOffset), end: charOffset(anchor, r.endContainer, r.endOffset) } : null;
    }
    function restoreSelection(snap) {
        if (!snap) return;
        const doc = document;
        try {
            if (snap.kind === "input" && snap.el && doc.body.contains(snap.el)) {
                snap.el.focus({ preventScroll: true });
                if (snap.s != null && snap.e != null && snap.el.setSelectionRange) snap.el.setSelectionRange(snap.s, snap.e, snap.d || "none");
                return;
            }
            if (snap.kind === "focus" && snap.el && doc.body.contains(snap.el)) {
                snap.el.focus({ preventScroll: true });
                return;
            }
            if (snap.kind === "ce") {
                const root = resolveKeyedAncestor(snap.anchor);
                if (!root) return;
                const sel = doc.getSelection();
                const r = doc.createRange();
                const [sc, so] = nodeAtCharOffset(root, snap.start);
                const [ec, eo] = nodeAtCharOffset(root, snap.end);
                r.setStart(sc, so);
                r.setEnd(ec, eo);
                sel.removeAllRanges();
                sel.addRange(r);
            }
        } catch {}
    }

    /* ─────────────────────────────── special element handlers ─────────────────────── */
    var specialElHandlers = {
        OPTION: function (fromEl, toEl) {
            syncBooleanAttrProp(fromEl, toEl, "selected");
        },
        INPUT: function (fromEl, toEl, options) {
            syncBooleanAttrProp(fromEl, toEl, "checked");
            syncBooleanAttrProp(fromEl, toEl, "disabled");

            var preserve = options.preserveActiveValue !== false; // default true
            var active = HAS_DOC ? doc.activeElement : null;
            var sameActive = active && active === fromEl;

            // Preserve user typing in the focused input unless the *target* value differs meaningfully
            if (sameActive && preserve) {
                // If target explicitly forces a value change (data-rn-force or different type), update anyway
                var force = toEl.hasAttribute("data-rn-force-value");
                if (force) {
                    if (fromEl.value !== toEl.value) fromEl.value = toEl.value;
                } else {
                    // Avoid resetting selection by skipping value set when only attribute differs
                    if (toEl.value !== fromEl.value && toEl.getAttribute("value") !== fromEl.value) {
                        // If both diverged from attribute, prefer current live value (user input)
                        // else, if target value diverged materially, apply
                        if (String(toEl.value) !== String(fromEl.value)) fromEl.value = toEl.value;
                    }
                }
            } else {
                if (fromEl.value !== toEl.value) fromEl.value = toEl.value;
            }

            if (!toEl.hasAttribute("value")) fromEl.removeAttribute("value");
        },
        TEXTAREA: function (fromEl, toEl, options) {
            var preserve = options.preserveActiveValue !== false;
            var active = HAS_DOC ? doc.activeElement : null;
            var sameActive = active && active === fromEl;

            var next = toEl.value;
            if (sameActive && preserve) {
                // Keep caret position by avoiding pointless reset
                if (fromEl.value !== next) fromEl.value = next;
            } else {
                if (fromEl.value !== next) fromEl.value = next;
            }

            // Keep child text node in sync (legacy reflection)
            var fc = fromEl.firstChild;
            if (fc && fc.nodeValue !== next) fc.nodeValue = next;
        },
        SELECT: function (fromEl, toEl) {
            // single-select: use selectedIndex for best behavior
            if (!toEl.hasAttribute("multiple")) {
                var idx = -1,
                    i = 0,
                    c = toEl.firstChild;
                while (c) {
                    if (c.nodeName && c.nodeName.toUpperCase() === "OPTION") {
                        if (c.hasAttribute("selected")) {
                            idx = i;
                            break;
                        }
                        i++;
                    }
                    c = c.nextSibling;
                }
                if (fromEl.selectedIndex !== idx) fromEl.selectedIndex = idx;
            }
        },
    };

    /* ──────────────────────────────── tiny helpers ────────────────────────────────── */
    function noop() {}
    function sameNodeType(a, b) {
        return !!a && !!b && a.nodeType === b.nodeType && compareNodeNames(a, b);
    }
    function isEqualNodeShallow(a, b) {
        // quick “shape” check (nodeType + tag + attr counts)
        if (!sameNodeType(a, b)) return false;
        if (a.nodeType !== ELEMENT_NODE) return a.nodeValue === b.nodeValue;
        var aa = a.attributes,
            bb = b.attributes;
        if (!aa || !bb) return false;
        if (aa.length !== bb.length) return false;
        // Hint: do not deep compare values here (full morphAttrs will catch changes)
        return true;
    }
    function shouldSkip(el, options) {
        if (!el || el.nodeType !== ELEMENT_NODE) return false;
        if (options.staticAttr && el.hasAttribute(options.staticAttr)) return true;
        if (typeof options.ignore === "function" && options.ignore(el)) return true;
        return false;
    }

    /* ─────────────────────────────── main factory & algorithm ─────────────────────── */
    function rawnodelivedomFactory() {
        return function rawnodelivedom(fromNode, toNode, options) {
            if (!HAS_DOC) throw new Error("rawnodelivedom requires a browser DOM");

            var opt = Object.assign(
                {
                    // sensible defaults
                    childrenOnly: false,
                    getNodeKey: getNodeKeyDefault,
                    staticAttr: "data-rn-nomorph",
                    preserveFocus: true,
                    preserveActiveValue: true,
                    preserveScroll: false,
                    diffClass: true,
                    diffStyle: false,
                },
                options || {}
            );

            if (typeof toNode === "string") {
                toNode = toElement(toNode);
            }

            // Focus & selection preservation
            var activeEl = opt.preserveFocus && HAS_DOC ? doc.activeElement : null;
            var selInfo = null;
            if (activeEl && (activeEl.nodeName === "INPUT" || activeEl.nodeName === "TEXTAREA")) {
                try {
                    selInfo = {
                        el: activeEl,
                        start: activeEl.selectionStart,
                        end: activeEl.selectionEnd,
                        dir: activeEl.selectionDirection,
                    };
                } catch (_) {
                    /* some input types don't support selection */
                }
            }

            // (Opt‑in) scroll preservation (best effort)
            var scrollSnap = null;
            if (opt.preserveScroll) {
                scrollSnap = new Map();
                var walkScroll = function (node) {
                    if (!node || node.nodeType !== ELEMENT_NODE) return;
                    var st = node.scrollTop || 0,
                        sl = node.scrollLeft || 0;
                    if (st || sl || node.hasAttribute("data-rn-preserve-scroll")) {
                        scrollSnap.set(node, { st: st, sl: sl });
                    }
                    var c = node.firstChild;
                    while (c) {
                        walkScroll(c);
                        c = c.nextSibling;
                    }
                };
                walkScroll(fromNode);
            }

            var getNodeKey = opt.getNodeKey || getNodeKeyDefault;
            var onBeforeNodeAdded = opt.onBeforeNodeAdded || noop;
            var onNodeAdded = opt.onNodeAdded || noop;
            var onBeforeElUpdated = opt.onBeforeElUpdated || noop;
            var onElUpdated = opt.onElUpdated || noop;
            var onBeforeNodeDiscarded = opt.onBeforeNodeDiscarded || noop;
            var onNodeDiscarded = opt.onNodeDiscarded || noop;
            var onBeforeElChildrenUpdated = opt.onBeforeElChildrenUpdated || noop;
            var onBeforeMorphEl = opt.onBeforeMorphEl || noop;
            var onAfterMorphEl = opt.onAfterMorphEl || noop;
            var onNodeMoved = opt.onNodeMoved || noop;
            var onBeforeMatch = opt.onBeforeMatch || null;
            var onBeforeNodeReuse = opt.onBeforeNodeReuse || null;

            // Index keyed nodes from the “from” tree
            var fromLookup = Object.create(null);
            var keyedRemove = [];

            function addKeyedRemoval(k) {
                keyedRemove.push(k);
            }

            function indexTree(node) {
                if (!node) return;
                if (node.nodeType === ELEMENT_NODE || node.nodeType === DOCUMENT_FRAGMENT_NODE) {
                    var c = node.firstChild;
                    while (c) {
                        var key = getNodeKey(c);
                        if (key) fromLookup[key] = c;
                        indexTree(c);
                        c = c.nextSibling;
                    }
                }
            }
            indexTree(fromNode);

            function walkDiscarded(node, skipKeyed) {
                if (!node || node.nodeType !== ELEMENT_NODE) return;
                var c = node.firstChild;
                while (c) {
                    var nxt = c.nextSibling;
                    var k = getNodeKey(c);
                    if (skipKeyed && k) addKeyedRemoval(k);
                    else {
                        onNodeDiscarded(c);
                        if (c.firstChild) walkDiscarded(c, skipKeyed);
                    }
                    c = nxt;
                }
            }

            function removeNode(node, parent, skipKeyed) {
                if (onBeforeNodeDiscarded(node) === false) return;
                if (parent) parent.removeChild(node);
                onNodeDiscarded(node);
                walkDiscarded(node, skipKeyed);
            }

            function handleNodeAdded(el) {
                onNodeAdded(el);
                var c = el.firstChild;
                while (c) {
                    var nxt = c.nextSibling;
                    var key = getNodeKey(c);
                    if (key) {
                        var fromMatch = fromLookup[key];
                        if (fromMatch && compareNodeNames(c, fromMatch)) {
                            // Reuse and morph the keyed original in place
                            c.parentNode.replaceChild(fromMatch, c);
                            morphEl(fromMatch, c);
                        } else {
                            handleNodeAdded(c);
                        }
                    } else {
                        handleNodeAdded(c);
                    }
                    c = nxt;
                }
            }

            function cleanupFromEl(fromEl, curFrom, curKey) {
                while (curFrom) {
                    var fnxt = curFrom.nextSibling;
                    curKey = getNodeKey(curFrom);
                    if (curKey) addKeyedRemoval(curKey);
                    else removeNode(curFrom, fromEl, true);
                    curFrom = fnxt;
                }
            }

            function morphEl(fromEl, toEl, childrenOnly) {
                if (toEl == null) return;

                // Skip static/ignored subtrees on the **target**
                if (!childrenOnly && shouldSkip(toEl, opt)) return;

                var toKey = getNodeKey(toEl);
                if (toKey) delete fromLookup[toKey];

                if (typeof onBeforeMorphEl === "function") {
                    var keep = onBeforeMorphEl(fromEl, toEl);
                    if (keep === false) return;
                }

                // Optional quick reject before doing any work
                if (typeof onBeforeMatch === "function") {
                    if (onBeforeMatch(fromEl, toEl) === false) return;
                }

                if (!childrenOnly) {
                    if (onBeforeElUpdated(fromEl, toEl) !== false) {
                        morphAttrs(fromEl, toEl, opt);
                        onElUpdated(fromEl);
                    }
                    if (onBeforeElChildrenUpdated(fromEl, toEl) === false) {
                        if (typeof onAfterMorphEl === "function") onAfterMorphEl(fromEl, toEl);
                        return;
                    }
                }

                // TEXTAREA special-case
                if (fromEl.nodeName === "TEXTAREA") {
                    specialElHandlers.TEXTAREA(fromEl, toEl, opt);
                    if (typeof onAfterMorphEl === "function") onAfterMorphEl(fromEl, toEl);
                    return;
                }

                morphChildren(fromEl, toEl);

                // Post-children specials (e.g., SELECT)
                var handler = specialElHandlers[fromEl.nodeName.toUpperCase()];
                if (handler && handler !== specialElHandlers.TEXTAREA) handler(fromEl, toEl, opt);

                if (typeof onAfterMorphEl === "function") onAfterMorphEl(fromEl, toEl);
            }

            function morphChildren(fromEl, toEl) {
                var curTo = toEl.firstChild;
                var curFrom = fromEl.firstChild;
                var toKey, fromKey, nextFrom, nextTo, matchingFrom;

                outer: while (curTo) {
                    nextTo = curTo.nextSibling;
                    toKey = getNodeKey(curTo);

                    // Skip “static” subtrees on the target: just ensure presence
                    if (shouldSkip(curTo, opt)) {
                        if (!curFrom) {
                            // append as-is
                            var addRes = onBeforeNodeAdded(curTo);
                            if (addRes !== false) {
                                if (addRes) curTo = addRes;
                                fromEl.appendChild(curTo);
                                handleNodeAdded(curTo);
                            }
                        } else {
                            // advance “from” pointer without mutation to leave it intact
                        }
                        curTo = nextTo;
                        curFrom = curFrom ? curFrom.nextSibling : curFrom;
                        continue;
                    }

                    // Find a compatible “from” node
                    while (curFrom) {
                        nextFrom = curFrom.nextSibling;

                        if (curTo.isSameNode && curTo.isSameNode(curFrom)) {
                            curTo = nextTo;
                            curFrom = nextFrom;
                            continue outer;
                        }

                        fromKey = getNodeKey(curFrom);
                        var compat = false;

                        if (curFrom.nodeType === curTo.nodeType) {
                            if (curFrom.nodeType === ELEMENT_NODE) {
                                // Keyed target and mismatched from: try global keyed lookup
                                if (toKey && toKey !== fromKey) {
                                    matchingFrom = fromLookup[toKey];
                                    if (matchingFrom) {
                                        // Move existing keyed node in place
                                        if (matchingFrom !== nextFrom) {
                                            fromEl.insertBefore(matchingFrom, curFrom);
                                            onNodeMoved(matchingFrom, curTo);
                                            nextFrom = curFrom.nextSibling;
                                        }
                                        if (fromKey) addKeyedRemoval(fromKey);
                                        else removeNode(curFrom, fromEl, true);
                                        curFrom = matchingFrom;
                                        fromKey = getNodeKey(curFrom);
                                    }
                                } else if (!toKey && fromKey) {
                                    // Unkeyed target vs keyed from -> not compatible
                                    compat = false;
                                }

                                compat = compat || compareNodeNames(curFrom, curTo);

                                if (compat) {
                                    // Optional pre‑reuse veto
                                    if (typeof onBeforeNodeReuse === "function") {
                                        if (onBeforeNodeReuse(curFrom, curTo) === false) {
                                            // Replace instead
                                            var addRes2 = onBeforeNodeAdded(curTo);
                                            if (addRes2 !== false) {
                                                if (addRes2) curTo = addRes2;
                                                fromEl.replaceChild(curTo, curFrom);
                                                handleNodeAdded(curTo);
                                                curTo = nextTo;
                                                curFrom = nextFrom;
                                                continue outer;
                                            }
                                        }
                                    }
                                    morphEl(curFrom, curTo);
                                }
                            } else if (curFrom.nodeType === TEXT_NODE || curFrom.nodeType === COMMENT_NODE) {
                                compat = true;
                                if (curFrom.nodeValue !== curTo.nodeValue) curFrom.nodeValue = curTo.nodeValue;
                            }
                        }

                        if (compat) {
                            curTo = nextTo;
                            curFrom = nextFrom;
                            continue outer;
                        }

                        // Not compatible: remove current from
                        if (fromKey) addKeyedRemoval(fromKey);
                        else removeNode(curFrom, fromEl, true);
                        curFrom = nextFrom;
                    }

                    // No more from nodes: append new ones (or move existing keyed)
                    if (toKey && (matchingFrom = fromLookup[toKey]) && compareNodeNames(matchingFrom, curTo)) {
                        fromEl.appendChild(matchingFrom);
                        onNodeMoved(matchingFrom, curTo);
                        morphEl(matchingFrom, curTo);
                    } else {
                        var addRes = onBeforeNodeAdded(curTo);
                        if (addRes !== false) {
                            if (addRes) curTo = addRes;
                            fromEl.appendChild(curTo);
                            handleNodeAdded(curTo);
                        }
                    }

                    curTo = nextTo;
                    curFrom = nextFrom;
                }

                // Remove remaining from children (unmatched)
                cleanupFromEl(fromEl, curFrom, fromKey);
            }

            // Root reconciliation
            var root = fromNode;
            var rootType = root.nodeType;
            var toType = toNode.nodeType;

            if (!opt.childrenOnly) {
                if (rootType === ELEMENT_NODE) {
                    if (toType === ELEMENT_NODE) {
                        if (!compareNodeNames(root, toNode)) {
                            onNodeDiscarded(root);
                            root = moveChildren(root, createElementNS(toNode.nodeName, toNode.namespaceURI));
                        }
                    } else {
                        // Replace element with text/comment
                        root = toNode;
                    }
                } else if (rootType === TEXT_NODE || rootType === COMMENT_NODE) {
                    if (toType === rootType) {
                        if (root.nodeValue !== toNode.nodeValue) root.nodeValue = toNode.nodeValue;
                        return root;
                    } else {
                        root = toNode;
                    }
                }
            }

            if (root === toNode) {
                onNodeDiscarded(fromNode);
            } else {
                if (!(toNode.isSameNode && toNode.isSameNode(root))) {
                    // Early no‑op: if shape equal and no childrenOnly, we can skip attrs
                    morphEl(root, toNode, opt.childrenOnly);
                    // Remove any leftover keyed nodes
                    if (keyedRemove && keyedRemove.length) {
                        for (var i = 0; i < keyedRemove.length; i++) {
                            var doomed = fromLookup[keyedRemove[i]];
                            if (doomed) removeNode(doomed, doomed.parentNode, false);
                        }
                    }
                }
            }

            // If root changed, swap it in the parent
            if (!opt.childrenOnly && root !== fromNode && fromNode.parentNode) {
                fromNode.parentNode.replaceChild(root, fromNode);
            }

            // Restore scroll
            if (opt.preserveScroll && scrollSnap && scrollSnap.size) {
                scrollSnap.forEach(function (pos, el) {
                    try {
                        el.scrollTop = pos.st;
                        el.scrollLeft = pos.sl;
                    } catch (_) {}
                });
            }

            // Restore focus & selection
            if (opt.preserveFocus && activeEl && doc.body.contains(activeEl)) {
                try {
                    if (activeEl.focus) activeEl.focus({ preventScroll: true });
                    if (selInfo && selInfo.el === activeEl && activeEl.setSelectionRange) {
                        activeEl.setSelectionRange(selInfo.start, selInfo.end, selInfo.dir || "none");
                    }
                } catch (_) {}
            }

            return root;
        };
    }


    var rawnodelivedom = rawnodelivedomFactory();

// Public helpers
rawnodelivedom.toElement = function (html) {
    return toElement(html);
};
rawnodelivedom.createFragmentFromTemplate = createFragmentFromTemplate;
rawnodelivedom.createFragmentFromRange = createFragmentFromRange;
rawnodelivedom.createFragmentFromWrap = createFragmentFromWrap;

// Version & utils (handy for debugging and tests)
rawnodelivedom.version = "2.0.0";
rawnodelivedom.utils = {
    toElement: toElement,
    isEqualNodeShallow: isEqualNodeShallow,
    getNodeKeyDefault: getNodeKeyDefault,
};

// Global attachment for backward compatibility
if (typeof window !== "undefined") {
    window.rawnodelivedom = rawnodelivedom;
}

export default rawnodelivedom;
export { rawnodelivedom };
