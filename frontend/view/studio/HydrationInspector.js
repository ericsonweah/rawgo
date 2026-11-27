'use strict';

export class HydrationInspector {
  inspect(root = document) {
    const markers =
      root.querySelectorAll?.(
        '[data-rn-hydrate], [data-rn-island], [data-rn-companion]',
      ) || [];

    return [...markers].map(
      (node) => ({
        tag:
          node.tagName
            .toLowerCase(),
        hydrate:
          node.getAttribute(
            'data-rn-hydrate',
          ),
        island:
          node.getAttribute(
            'data-rn-island',
          ),
        companion:
          node.getAttribute(
            'data-rn-companion',
          ),
      }),
    );
  }
}

export default HydrationInspector;
