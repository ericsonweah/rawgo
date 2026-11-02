
"use strict";

// resources/assets/js/reactive/directives/directives-animate.js

/** Minimal r-animate helper (optional).
 *  Usage:
 *    <div r-animate="fade-in" r-animate:leave="fade-out">...</div>
 *  CSS:
 *    .fade-in   { animation: fadeIn .18s ease-out; }
 *    .fade-out  { animation: fadeOut .14s ease-in; }
 */
export function ranimate(el) {
    const enterClass = el.getAttribute("r-animate:enter") || el.getAttribute("r-animate");
    const leaveClass = el.getAttribute("r-animate:leave") || el.getAttribute("r-animate");

    // Fire enter on next microtask so initial styles apply
    Promise.resolve().then(() => {
        if (enterClass) {
            el.classList.add(enterClass);
            const done = () => el.classList.remove(enterClass);
            el.addEventListener("animationend", done, { once: true });
            el.addEventListener("transitionend", done, { once: true });
        }
    });

    // Animate leave on removal: observe parent for removal of this node
    const parent = el.parentNode;
    if (!parent || typeof MutationObserver === "undefined") return () => {};
    const mo = new MutationObserver((muts) => {
        for (const m of muts) {
            if ([...m.removedNodes].includes(el) && leaveClass) {
                try {
                    parent.insertBefore(el, m.nextSibling || null);
                } catch {}
                el.classList.add(leaveClass);
                const done = () => {
                    try {
                        el.remove();
                    } catch {}
                    mo.disconnect();
                };
                el.addEventListener("animationend", done, { once: true });
                el.addEventListener("transitionend", done, { once: true });
            }
        }
    });
    mo.observe(parent, { childList: true });
    // cleanup
    return () => {
        try {
            mo.disconnect();
        } catch {}
    };
}
