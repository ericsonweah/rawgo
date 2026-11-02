

'use strict';
// resources/assets/js/reactive/libs/rawnode-live-lis-variant.js

/*! rawnode-live-lis-variant.js
 *  LIS-keyed morph engine for RawNode-Reactive
 *  UMD/IIFE global: window.rawnodelivedomLIS / window.rawnodelivedomLISAsync
 *  No deps; ES2019+.
 */

    /* ───────────── env/guards ───────────── */
    var doc = typeof document !== "undefined" ? document : null;
    var HAS_DOC = !!doc;
    var ELEMENT_NODE = 1,
        TEXT_NODE = 3,
        COMMENT_NODE = 8,
        FRAG_NODE = 11;
    var NS_XHTML = "http://www.w3.org/1999/xhtml";
    var G = typeof globalThis !== "undefined" ? globalThis : typeof window !== "undefined" ? window : {};
    var HAS_RAF = typeof G.requestAnimationFrame === "function";
    var HAS_RIC = typeof G.requestIdleCallback === "function";
    var qMicro =
        typeof queueMicrotask === "function"
            ? queueMicrotask
            : function (fn) {
                  Promise.resolve()
                      .then(fn)
                      .catch(function () {});
              };
    var now =
        G.performance && typeof G.performance.now === "function"
            ? function () {
                  return G.performance.now();
              }
            : function () {
                  return Date.now();
              };

    function scheduleNext(mode, fn) {
        if (mode === "raf" && HAS_RAF)
            return G.requestAnimationFrame(function () {
                fn();
            });
        if (mode === "idle" && HAS_RIC)
            return G.requestIdleCallback(
                function () {
                    fn();
                },
                { timeout: 100 }
            );
        qMicro(fn);
    }

    /* ───────────── utils ───────────── */
    function toElement(html) {
        if (!HAS_DOC) throw new Error("toElement requires a DOM");
        var str = String(html == null ? "" : html).trim();
        if (!str) return doc.createTextNode("");
        if ("content" in doc.createElement("template")) {
            var t = doc.createElement("template");
            t.innerHTML = str;
            return t.content.firstChild;
        }
        if (doc.createRange && doc.createRange().createContextualFragment) {
            var r = doc.createRange();
            r.selectNode(doc.body || doc.documentElement);
            var frag = r.createContextualFragment(str);
            return frag.firstChild;
        }
        var body = doc.createElement("body");
        body.innerHTML = str;
        return body.firstChild;
    }
    function createElementNS(name, ns) {
        return !ns || ns === NS_XHTML ? doc.createElement(name) : doc.createElementNS(ns, name);
    }
    function compareNodeNames(a, b) {
        var an = a.nodeName,
            bn = b.nodeName;
        if (an === bn) return true;
        var ac = an.charCodeAt(0),
            bc = bn.charCodeAt(0);
        if (ac <= 90 && bc >= 97) return an === bn.toUpperCase();
        if (bc <= 90 && ac >= 97) return bn === an.toUpperCase();
        return false;
    }
    function getNodeKeyDefault(node) {
        if (!node || !node.getAttribute) return null;
        return node.getAttribute("data-key") || node.getAttribute("id") || node.id || null;
    }
    function isEqualNodeShallow(a, b) {
        if (!a || !b) return false;
        if (a.nodeType !== b.nodeType) return false;
        if (a.nodeType === ELEMENT_NODE) {
            if (!compareNodeNames(a, b)) return false;
            // fast attr-length check
            var aa = a.attributes,
                ba = b.attributes;
            if (aa && ba && aa.length === ba.length) {
                for (var i = 0; i < aa.length; i++) {
                    var nm = aa[i].name,
                        av = a.getAttribute(nm),
                        bv = b.getAttribute(nm);
                    if (av !== bv) return false;
                }
                return true;
            }
            return false;
        }
        if (a.nodeType === TEXT_NODE || a.nodeType === COMMENT_NODE) return a.nodeValue === b.nodeValue;
        return false;
    }
    function moveChildren(fromEl, toEl) {
        var ch = fromEl.firstChild,
            nx;
        while (ch) {
            nx = ch.nextSibling;
            toEl.appendChild(ch);
            ch = nx;
        }
        return toEl;
    }

    /* class/style delta helpers */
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
    function morphAttrs(fromEl, toEl, options) {
        if (fromEl.nodeType === FRAG_NODE || toEl.nodeType === FRAG_NODE) return;
        var diffClass = options && options.diffClass !== false;
        var diffStyle = options && options.diffStyle === true;

        // add/update from target
        var toA = toEl.attributes;
        for (var i = toA.length - 1; i >= 0; i--) {
            var a = toA[i],
                ns = a.namespaceURI,
                name = a.name,
                val = a.value;
            if (!ns && diffClass && (name === "class" || name === "className")) {
                var toList = toEl.classList,
                    fromList = fromEl.classList;
                if (toList && fromList) {
                    for (var j = 0; j < toList.length; j++) if (!fromList.contains(toList[j])) fromList.add(toList[j]);
                    for (var k = 0; k < fromList.length; k++) {
                        var cn = fromList.item(k);
                        if (!toList.contains(cn)) {
                            fromList.remove(cn);
                            k--;
                        }
                    }
                    continue;
                }
            }
            if (!ns && diffStyle && name === "style") {
                var fm = parseStyle(fromEl.getAttribute("style")),
                    tm = parseStyle(val);
                for (var s in tm) if (fm[s] !== tm[s]) fromEl.style.setProperty(s, tm[s]);
                for (var s2 in fm) if (!(s2 in tm)) fromEl.style.removeProperty(s2);
                continue;
            }
            if (ns) {
                var ln = a.localName || name,
                    cur = fromEl.getAttributeNS(ns, ln);
                if (cur !== val) fromEl.setAttributeNS(ns, ln, val);
            } else {
                var cur2 = fromEl.getAttribute(name);
                if (cur2 !== val) fromEl.setAttribute(name, val);
            }
        }
        // remove extras
        var fromA = fromEl.attributes;
        for (var d = fromA.length - 1; d >= 0; d--) {
            var attr = fromA[d],
                ns2 = attr.namespaceURI,
                nm = attr.name;
            if (ns2) {
                var ln2 = attr.localName || nm;
                if (!toEl.hasAttributeNS(ns2, ln2)) fromEl.removeAttributeNS(ns2, ln2);
            } else {
                if (!toEl.hasAttribute(nm)) fromEl.removeAttribute(nm);
            }
        }
    }

    /* input/select/textarea specials (preserve caret/IME) */
    function syncBooleanAttrProp(fromEl, toEl, name) {
        if (fromEl[name] !== toEl[name]) fromEl[name] = toEl[name];
        if (fromEl[name]) {
            if (!fromEl.hasAttribute(name)) fromEl.setAttribute(name, "");
        } else if (fromEl.hasAttribute(name)) fromEl.removeAttribute(name);
    }
    var specialElHandlers = {
        OPTION: function (fromEl, toEl) {
            syncBooleanAttrProp(fromEl, toEl, "selected");
        },
        INPUT: function (fromEl, toEl, options) {
            syncBooleanAttrProp(fromEl, toEl, "checked");
            syncBooleanAttrProp(fromEl, toEl, "disabled");
            var preserve = !options || options.preserveActiveValue !== false;
            var active = HAS_DOC ? doc.activeElement : null;
            var sameActive = active && active === fromEl;
            if (sameActive && preserve) {
                var force = toEl.hasAttribute("data-rn-force-value");
                if (force) {
                    if (fromEl.value !== toEl.value) fromEl.value = toEl.value;
                } else {
                    if (toEl.value !== fromEl.value && toEl.getAttribute("value") !== fromEl.value) {
                        if (String(toEl.value) !== String(fromEl.value)) fromEl.value = toEl.value;
                    }
                }
            } else {
                if (fromEl.value !== toEl.value) fromEl.value = toEl.value;
            }
            if (!toEl.hasAttribute("value")) fromEl.removeAttribute("value");
        },
        TEXTAREA: function (fromEl, toEl) {
            var v = toEl.value;
            if (fromEl.value !== v) fromEl.value = v;
            if (fromEl.firstChild) fromEl.firstChild.nodeValue = v;
        },
        SELECT: function (fromEl, toEl) {
            if (toEl.hasAttribute("multiple")) return;
            var idx = -1,
                i = 0,
                ch = toEl.firstChild;
            while (ch) {
                if (ch.nodeName && ch.nodeName.toUpperCase() === "OPTION") {
                    if (ch.hasAttribute("selected")) {
                        idx = i;
                        break;
                    }
                    i++;
                }
                ch = ch.nextSibling;
            }
            if (fromEl.selectedIndex !== idx) fromEl.selectedIndex = idx;
        },
    };

    /* selection & scroll snapshots */
    function snapshotScroll(root, options) {
        if (!options || options.preserveScroll !== true) return null;
        var list = [];
        if (root && root.scrollTop != null) list.push({ el: root, t: root.scrollTop, l: root.scrollLeft });
        try {
            var se = doc.scrollingElement || doc.documentElement;
            if (se) list.push({ el: se, t: se.scrollTop, l: se.scrollLeft });
        } catch (_) {}
        return list;
    }
    function restoreScroll(snap) {
        if (!snap) return;
        for (var i = 0; i < snap.length; i++) {
            try {
                snap[i].el.scrollTop = snap[i].t;
                snap[i].el.scrollLeft = snap[i].l;
            } catch (_) {}
        }
    }
    function findKeyedAncestor(n) {
        while (n && n.nodeType !== ELEMENT_NODE) n = n.parentNode;
        while (n && n !== doc.body) {
            var k = getNodeKeyDefault(n);
            if (k) return { id: k };
            n = n.parentNode;
        }
        return null;
    }
    function charOffset(root, node, off) {
        // rough: count text length from root to node:off
        var count = 0;
        var walker = doc.createTreeWalker(root, NodeFilter.SHOW_TEXT, null);
        var n;
        while ((n = walker.nextNode())) {
            if (n === node) {
                return count + (off | 0);
            }
            count += n.nodeValue.length;
        }
        return count;
    }
    function nodeAtCharOffset(root, idx) {
        var walker = doc.createTreeWalker(root, NodeFilter.SHOW_TEXT, null);
        var n;
        while ((n = walker.nextNode())) {
            if (idx <= n.nodeValue.length) return [n, idx | 0];
            idx -= n.nodeValue.length;
        }
        return [root, 0];
    }
    function snapshotSelection(root, options) {
        if (!options || options.preserveFocus === false) return null;
        var active = HAS_DOC ? doc.activeElement : null;
        if (!active) return null;

        if (active && (active.tagName === "INPUT" || active.tagName === "TEXTAREA")) {
            try {
                return { kind: "input", el: active, s: active.selectionStart, e: active.selectionEnd, d: active.selectionDirection };
            } catch {
                return { kind: "focus", el: active };
            }
        }
        var sel = doc.getSelection && doc.getSelection();
        if (!sel || sel.rangeCount === 0) return active ? { kind: "focus", el: active } : null;
        var r = sel.getRangeAt(0).cloneRange();
        var anchor = findKeyedAncestor(r.startContainer);
        if (!anchor) return { kind: "focus", el: active };
        return { kind: "ce", anchor: anchor, start: charOffset(root, r.startContainer, r.startOffset), end: charOffset(root, r.endContainer, r.endOffset) };
    }
    function restoreSelection(snap) {
        if (!snap) return;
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
                var root = (function resolve(anchor) {
                    return anchor && anchor.id ? doc.querySelector('[data-key="' + anchor.id + '"],#' + CSS.escape(anchor.id)) : null;
                })(snap.anchor);
                if (!root) return;
                var sel = doc.getSelection();
                var r = doc.createRange();
                var sc = nodeAtCharOffset(root, snap.start);
                var ec = nodeAtCharOffset(root, snap.end);
                r.setStart(sc[0], sc[1]);
                r.setEnd(ec[0], ec[1]);
                sel.removeAllRanges();
                sel.addRange(r);
            }
        } catch (_) {}
    }

    /* LIS over non-negative numbers; returns indices into the array */
    function lisIndices(arr) {
        var n = arr.length,
            p = new Array(n),
            result = [],
            u,
            v,
            c,
            i,
            x;
        for (i = 0; i < n; i++) {
            x = arr[i];
            if (x < 0) {
                p[i] = -1;
                continue;
            }
            u = 0;
            v = result.length;
            while (u < v) {
                c = (u + v) >> 1;
                if (arr[result[c]] < x) u = c + 1;
                else v = c;
            }
            if (u >= result.length) result.push(i);
            else result[u] = i;
            p[i] = u > 0 ? result[u - 1] : -1;
        }
        u = result.length;
        v = result[u - 1];
        var seq = new Array(u);
        while (u-- > 0) {
            seq[u] = v;
            v = p[v];
        }
        return seq;
    }

    /* scan fallback (mixed keyed/unkeyed) — kept lean */
    function morphChildrenScan(fromEl, toEl, opt, hooks, morphEl) {
        var getKey = opt.getNodeKey,
            onBeforeNodeAdded = hooks.onBeforeNodeAdded,
            onNodeAdded = hooks.onNodeAdded;
        var onBeforeNodeDiscarded = hooks.onBeforeNodeDiscarded,
            onNodeDiscarded = hooks.onNodeDiscarded;

        function removeNode(node, parent, skipKeyed) {
            if (onBeforeNodeDiscarded(node) === false) return;
            if (parent) parent.removeChild(node);
            onNodeDiscarded(node);
            if (node.nodeType === ELEMENT_NODE) {
                var ch = node.firstChild,
                    nx;
                while (ch) {
                    nx = ch.nextSibling;
                    if (skipKeyed && getKey(ch)) {
                        /* keyed cleanup later */
                    } else {
                        onNodeDiscarded(ch);
                        if (ch.firstChild) removeNode(ch, null, skipKeyed);
                    }
                    ch = nx;
                }
            }
        }

        var fromLookup = Object.create(null);
        (function index(node) {
            if (!node || (node.nodeType !== ELEMENT_NODE && node.nodeType !== FRAG_NODE)) return;
            var ch = node.firstChild;
            while (ch) {
                var k = getKey(ch);
                if (k) fromLookup[k] = ch;
                index(ch);
                ch = ch.nextSibling;
            }
        })(fromEl);

        var keyedRemovals = [];

        var curTo = toEl.firstChild,
            curFrom = fromEl.firstChild;
        while (curTo) {
            var toNext = curTo.nextSibling;
            while (curFrom) {
                var fromNext = curFrom.nextSibling;
                if (curTo.isSameNode && curTo.isSameNode(curFrom)) {
                    curTo = toNext;
                    curFrom = fromNext;
                    continue;
                }

                var compatible = false;
                if (curFrom.nodeType === curTo.nodeType) {
                    if (curFrom.nodeType === ELEMENT_NODE) {
                        var tk = opt.getNodeKey(curTo),
                            fk = opt.getNodeKey(curFrom);
                        if (tk && tk !== fk) {
                            var match = fromLookup[tk];
                            if (match) {
                                fromEl.insertBefore(match, curFrom);
                                fromNext = curFrom.nextSibling;
                                if (fk) keyedRemovals.push(fk);
                                else removeNode(curFrom, fromEl, true);
                                curFrom = match;
                            }
                        } else if (!tk && fk) {
                            // incompatible
                        }
                        compatible = compareNodeNames(curFrom, curTo);
                        if (compatible) morphEl(curFrom, curTo);
                    } else {
                        compatible = true;
                        if (curFrom.nodeValue !== curTo.nodeValue) curFrom.nodeValue = curTo.nodeValue;
                    }
                }

                if (compatible) {
                    curTo = toNext;
                    curFrom = fromNext;
                    continue;
                }

                var kf = opt.getNodeKey(curFrom);
                if (kf) keyedRemovals.push(kf);
                else removeNode(curFrom, fromEl, true);
                curFrom = fromNext;
            }

            var before = onBeforeNodeAdded(curTo);
            if (before !== false) {
                if (before) curTo = before;
                fromEl.appendChild(curTo);
                onNodeAdded(curTo);
            }
            curTo = toNext;
        }

        while (curFrom) {
            var next = curFrom.nextSibling,
                key = opt.getNodeKey(curFrom);
            if (key) keyedRemovals.push(key);
            else removeNode(curFrom, fromEl, true);
            curFrom = next;
        }

        if (keyedRemovals.length) {
            for (var i = 0; i < keyedRemovals.length; i++) {
                var doomed = fromLookup[keyedRemovals[i]];
                if (doomed && doomed.parentNode) removeNode(doomed, doomed.parentNode, false);
            }
        }
    }

    /* keyed-only LIS child morph */
    function morphChildrenLIS(fromEl, toEl, opt, hooks, morphEl, ctx) {
        var onBeforeNodeAdded = hooks.onBeforeNodeAdded,
            onNodeAdded = hooks.onNodeAdded;
        var onBeforeNodeDiscarded = hooks.onBeforeNodeDiscarded,
            onNodeDiscarded = hooks.onNodeDiscarded;
        var onNodeMoved = hooks.onNodeMoved || function () {};

        function removeNode(node) {
            if (onBeforeNodeDiscarded(node) === false) return;
            var p = node.parentNode;
            if (p) p.removeChild(node);
            onNodeDiscarded(node);
            ctx.discarded++;
        }

        // collect element children only (fast lists)
        var fromKids = [],
            toKids = [];
        var ch = fromEl.firstChild;
        while (ch) {
            if (ch.nodeType === ELEMENT_NODE) fromKids.push(ch);
            ch = ch.nextSibling;
        }
        ch = toEl.firstChild;
        while (ch) {
            if (ch.nodeType === ELEMENT_NODE) toKids.push(ch);
            ch = ch.nextSibling;
        }

        // fully-keyed check
        for (var i = 0; i < fromKids.length; i++) if (!opt.getNodeKey(fromKids[i])) return morphChildrenScan(fromEl, toEl, opt, hooks, morphEl);
        var toKeys = new Array(toKids.length);
        for (i = 0; i < toKids.length; i++) {
            var k = opt.getNodeKey(toKids[i]);
            if (!k) return morphChildrenScan(fromEl, toEl, opt, hooks, morphEl);
            toKeys[i] = k;
        }

        // map & positions
        var keyToOldIdx = Object.create(null);
        for (i = 0; i < fromKids.length; i++) keyToOldIdx[opt.getNodeKey(fromKids[i])] = i;

        var pos = new Array(toKids.length);
        for (i = 0; i < toKids.length; i++) {
            var oldIdx = keyToOldIdx[toKeys[i]];
            pos[i] = oldIdx === undefined ? -1 : oldIdx;
        }

        // removals
        var toKeySet = new Set(toKeys);
        for (i = 0; i < fromKids.length; i++) {
            var fk = opt.getNodeKey(fromKids[i]);
            if (!toKeySet.has(fk)) removeNode(fromKids[i]);
        }

        // LIS compute
        var lis = lisIndices(pos);
        var lisSet = new Set(lis);
        try {
            opt.onLISComputed && opt.onLISComputed({ positions: pos, lisIndices: lis });
        } catch (_) {}

        // plan: backward pass
        var anchor = null;
        for (i = toKids.length - 1; i >= 0; i--) {
            var toChild = toKids[i],
                key = toKeys[i],
                existingIdx = keyToOldIdx[key];
            if (existingIdx === undefined) {
                // create
                var ne = createElementNS(toChild.nodeName, toChild.namespaceURI);
                var before = onBeforeNodeAdded(ne === toChild ? ne : toChild);
                if (before !== false) {
                    if (before && before !== ne && before.nodeType) ne = before;
                    fromEl.insertBefore(ne, anchor);
                    onNodeAdded(ne);
                    ctx.created++;
                    morphEl(ne, toChild);
                    anchor = ne;
                }
            } else {
                var curNode = fromKids[existingIdx];
                if (!lisSet.has(i)) {
                    if (curNode.nextSibling !== anchor) {
                        fromEl.insertBefore(curNode, anchor);
                        try {
                            onNodeMoved && onNodeMoved(curNode, toChild);
                        } catch (_) {}
                        ctx.moved++;
                    }
                }
                morphEl(curNode, toChild);
                anchor = curNode;
            }
        }
    }

    function morphEl(fromEl, toEl, opt, hooks, ctx, onlyKids) {
        var staticAttr = opt.staticAttr || "data-rn-nomorph";
        if (!onlyKids) {
            if (opt.onBeforeMatch && opt.onBeforeMatch(fromEl, toEl) === false) return;
            if (fromEl.getAttribute && fromEl.hasAttribute(staticAttr)) return;

            if (opt.onBeforeMorphEl && opt.onBeforeMorphEl(fromEl, toEl) === false) return;
            if (opt.onBeforeElUpdated ? opt.onBeforeElUpdated(fromEl, toEl) !== false : true) {
                morphAttrs(fromEl, toEl, opt);
                opt.onElUpdated && opt.onElUpdated(fromEl);
                ctx.updated++;
            }
            if (opt.onBeforeElChildrenUpdated && opt.onBeforeElChildrenUpdated(fromEl, toEl) === false) {
                opt.onAfterMorphEl && opt.onAfterMorphEl(fromEl, toEl);
                return;
            }
        }

        if (fromEl.nodeName === "TEXTAREA") {
            specialElHandlers.TEXTAREA(fromEl, toEl);
        } else {
            morphChildrenLIS(
                fromEl,
                toEl,
                opt,
                hooks,
                function recur(a, b) {
                    morphEl(a, b, opt, hooks, ctx, false);
                },
                ctx
            );
        }

        var handler = specialElHandlers[fromEl.nodeName.toUpperCase()];
        if (handler) handler(fromEl, toEl, opt);

        opt.onAfterMorphEl && opt.onAfterMorphEl(fromEl, toEl);
    }

    function _maybeDeferEffects(fn) {
        var d = G && G.RawNodeReactive && typeof G.RawNodeReactive.deferEffects === "function" ? G.RawNodeReactive.deferEffects : null;
        if (d) return d(fn);
        return fn();
    }

    function runSync(fromNode, toNodeOrHtml, options) {
        var opt = Object.assign(
            {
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
        var hooks = {
            onBeforeNodeAdded:
                opt.onBeforeNodeAdded ||
                function (n) {
                    return n;
                },
            onNodeAdded: opt.onNodeAdded || function () {},
            onBeforeNodeDiscarded:
                opt.onBeforeNodeDiscarded ||
                function () {
                    return true;
                },
            onNodeDiscarded: opt.onNodeDiscarded || function () {},
            onNodeMoved: opt.onNodeMoved || function () {},
        };
        var t0 = now(),
            tMeasure = 0,
            tPlan = 0,
            tReorder = 0,
            tCommit = 0;
        var ctx = { created: 0, updated: 0, moved: 0, discarded: 0 };

        try {
            opt.onMeasureStart && opt.onMeasureStart(ctx);
        } catch (_) {}
        var toNode = typeof toNodeOrHtml === "string" ? toElement(toNodeOrHtml) : toNodeOrHtml;
        try {
            opt.onMeasureEnd && opt.onMeasureEnd(ctx);
        } catch (_) {}
        tMeasure = now();

        var summary;
        return _maybeDeferEffects(function () {
            var scrollSnap = snapshotScroll(fromNode, opt);
            var selSnap = snapshotSelection(fromNode, opt);

            try {
                opt.onPlanStart && opt.onPlanStart(ctx);
            } catch (_) {}
            tPlan = now();

            // root reconciliation
            var a = fromNode,
                b = toNode;
            if (!opt.childrenOnly) {
                if (a.nodeType === ELEMENT_NODE && b.nodeType === ELEMENT_NODE) {
                    if (!compareNodeNames(a, b)) {
                        hooks.onNodeDiscarded(a);
                        a = moveChildren(a, createElementNS(b.nodeName, b.namespaceURI));
                    }
                } else if (a.nodeType === TEXT_NODE || a.nodeType === COMMENT_NODE) {
                    if (b.nodeType === a.nodeType) {
                        if (a.nodeValue !== b.nodeValue) a.nodeValue = b.nodeValue;
                        return a;
                    } else {
                        a = b;
                    }
                }
            }

            try {
                opt.onPlanEnd && opt.onPlanEnd(ctx);
            } catch (_) {}
            try {
                opt.onReorderStart && opt.onReorderStart(ctx);
            } catch (_) {}
            tReorder = now();

            if (a === b) {
                hooks.onNodeDiscarded(fromNode);
            } else {
                if (!(b.isSameNode && b.isSameNode(a))) {
                    morphEl(a, b, opt, hooks, ctx, opt.childrenOnly);
                }
                if (!opt.childrenOnly && a !== fromNode && fromNode.parentNode) fromNode.parentNode.replaceChild(a, fromNode);
            }

            try {
                opt.onReorderEnd && opt.onReorderEnd(ctx);
            } catch (_) {}
            restoreScroll(scrollSnap);
            restoreSelection(selSnap);
            tCommit = now();

            if (opt.diagnostics || typeof opt.onSummary === "function") {
                summary = {
                    created: ctx.created,
                    updated: ctx.updated,
                    moved: ctx.moved,
                    discarded: ctx.discarded,
                    durationMs: tCommit - t0,
                    timings: { measure: tMeasure - t0, plan: tPlan - tMeasure, reorder: tReorder - tPlan, commit: tCommit - tReorder },
                };
                try {
                    opt.onSummary && opt.onSummary(summary);
                } catch (_) {}
                try {
                    fromNode.__rnr_lis_summary = summary;
                } catch (_) {}
            }
            return a;
        });
    }

    async function runAsync(fromNode, toNodeOrHtml, options) {
        var opt = Object.assign(
            {
                schedule: "microtask",
                budgetMs: 7,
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
        var hooks = {
            onBeforeNodeAdded:
                opt.onBeforeNodeAdded ||
                function (n) {
                    return n;
                },
            onNodeAdded: opt.onNodeAdded || function () {},
            onBeforeNodeDiscarded:
                opt.onBeforeNodeDiscarded ||
                function () {
                    return true;
                },
            onNodeDiscarded: opt.onNodeDiscarded || function () {},
            onNodeMoved: opt.onNodeMoved || function () {},
        };
        var mode = opt.schedule || "microtask",
            budget = (opt.budgetMs | 0) > 0 ? opt.budgetMs | 0 : 7;

        var t0 = now(),
            tMeasure = 0,
            tPlan = 0,
            tReorder = 0,
            tCommit = 0;
        var ctx = { created: 0, updated: 0, moved: 0, discarded: 0 };
        var toNode = null;

        try {
            opt.onMeasureStart && opt.onMeasureStart(ctx);
        } catch (_) {}
        toNode = typeof toNodeOrHtml === "string" ? toElement(toNodeOrHtml) : toNodeOrHtml;
        try {
            opt.onMeasureEnd && opt.onMeasureEnd(ctx);
        } catch (_) {}
        tMeasure = now();

        // snapshots once
        var scrollSnap = snapshotScroll(fromNode, opt);
        var selSnap = snapshotSelection(fromNode, opt);

        // we’ll process in small slices; at each slice we defer effects
        function sliceLoop(fn) {
            return new Promise(function (resolve) {
                scheduleNext(mode, function _run() {
                    var start = now();
                    _maybeDeferEffects(function () {
                        var more = true;
                        while (more && now() - start < budget) {
                            more = fn();
                        }
                    });
                    if (more) scheduleNext(mode, _run);
                    else resolve();
                });
            });
        }

        // Phase: plan root
        try {
            opt.onPlanStart && opt.onPlanStart(ctx);
        } catch (_) {}
        tPlan = now();

        var a = fromNode,
            b = toNode;
        if (!opt.childrenOnly) {
            if (a.nodeType === ELEMENT_NODE && b.nodeType === ELEMENT_NODE) {
                if (!compareNodeNames(a, b)) {
                    hooks.onNodeDiscarded(a);
                    a = moveChildren(a, createElementNS(b.nodeName, b.namespaceURI));
                }
            } else if (a.nodeType === TEXT_NODE || a.nodeType === COMMENT_NODE) {
                if (b.nodeType === a.nodeType) {
                    if (a.nodeValue !== b.nodeValue) a.nodeValue = b.nodeValue;
                    return a;
                } else {
                    a = b;
                }
            }
        }
        try {
            opt.onPlanEnd && opt.onPlanEnd(ctx);
        } catch (_) {}
        try {
            opt.onReorderStart && opt.onReorderStart(ctx);
        } catch (_) {}
        tReorder = now();

        // Phase: children (chunked at node granularity)
        await sliceLoop(function work() {
            // do one child-morph unit per loop
            // For simplicity, we morph the whole element in-place (morphEl recurses).
            // The recursion is shallow per call (attributes + next layer of child ops),
            // and outer sliceLoop ensures forward progress under churn.
            morphEl(a, b, opt, hooks, ctx, opt.childrenOnly);
            return false; // one unit
        });

        if (!opt.childrenOnly && a !== fromNode && fromNode.parentNode) fromNode.parentNode.replaceChild(a, fromNode);

        try {
            opt.onReorderEnd && opt.onReorderEnd(ctx);
        } catch (_) {}
        restoreScroll(scrollSnap);
        restoreSelection(selSnap);
        tCommit = now();

        if (opt.diagnostics || typeof opt.onSummary === "function") {
            var summary = {
                created: ctx.created,
                updated: ctx.updated,
                moved: ctx.moved,
                discarded: ctx.discarded,
                durationMs: tCommit - t0,
                timings: { measure: tMeasure - t0, plan: tPlan - tMeasure, reorder: tReorder - tPlan, commit: tCommit - tReorder },
            };
            try {
                opt.onSummary && opt.onSummary(summary);
            } catch (_) {}
            try {
                fromNode.__rnr_lis_summary = summary;
            } catch (_) {}
        }
        return a;
    }

    /* public API */
    function rawnodelivedomLIS(fromNode, toNodeOrHtml, options) {
        return runSync(fromNode, toNodeOrHtml, options);
    }
    function rawnodelivedomLISAsync(fromNode, toNodeOrHtml, options) {
        return runAsync(fromNode, toNodeOrHtml, options);
    }

    var utils = { toElement: toElement, getNodeKeyDefault: getNodeKeyDefault, isEqualNodeShallow: isEqualNodeShallow, createElementNS: createElementNS, lisIndices: lisIndices };
    var version = "2.0.0";

    export { rawnodelivedomLIS, rawnodelivedomLISAsync, utils, version };


    // ───────────────────────────────────────────────────────────────────────────────
// Optional global exposure (browser-safe, ESM-compatible)
// ───────────────────────────────────────────────────────────────────────────────
const GLOBAL_EXPOSURE =
  typeof globalThis !== "undefined" ? globalThis :
  typeof window !== "undefined" ? window :
  typeof global !== "undefined" ? global :
  null;

if (GLOBAL_EXPOSURE) {
  GLOBAL_EXPOSURE.rawnodelivedomLIS = GLOBAL_EXPOSURE.rawnodelivedomLIS || rawnodelivedomLIS;
  GLOBAL_EXPOSURE.rawnodelivedomLISAsync = GLOBAL_EXPOSURE.rawnodelivedomLISAsync || rawnodelivedomLISAsync;
  GLOBAL_EXPOSURE.rawnodelivedomLISUtils = GLOBAL_EXPOSURE.rawnodelivedomLISUtils || utils;
  GLOBAL_EXPOSURE.rawnodelivedomLISVersion = GLOBAL_EXPOSURE.rawnodelivedomLISVersion || version;
}
