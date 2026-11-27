
'use strict';


// resources/assets/js/reactive/libs/utils/morph-defer.js
// Wrap rawnodelivedom / rawnodelivedomLIS with deferEffects to avoid effect thrash mid-morph.

import { deferEffects } from "../effect-shim.js";

export function morphDefer(fromNode, toNodeOrHtml, options) {
    const morph = (typeof window !== "undefined" && window.rawnodelivedom) || null;
    if (!morph) throw new Error("[morphDefer] window.rawnodelivedom not found");
    return deferEffects(() => morph(fromNode, toNodeOrHtml, options));
}

export function morphDeferLIS(fromNode, toNodeOrHtml, options) {
    const morphLIS = (typeof window !== "undefined" && window.rawnodelivedomLIS) || null;
    if (!morphLIS) throw new Error("[morphDefer] window.rawnodelivedomLIS not found");
    return deferEffects(() => morphLIS(fromNode, toNodeOrHtml, options));
}

export function morphDeferLISAsync(fromNode, toNodeOrHtml, options) {
    const morphLISAsync = (typeof window !== "undefined" && window.rawnodelivedomLISAsync) || null;
    if (!morphLISAsync) throw new Error("[morphDefer] window.rawnodelivedomLISAsync not found");
    return deferEffects(() => morphLISAsync(fromNode, toNodeOrHtml, options));
}
