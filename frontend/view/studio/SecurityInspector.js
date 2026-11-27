'use strict';

export class SecurityInspector {
  inspect(root = document) {
    return {
      scripts:
        root.querySelectorAll?.(
          'script:not([type="text/plain"]):not([type="application/json"]):not([type="application/ld+json"])',
        ).length || 0,
      inlineHandlers:
        [...(
          root.querySelectorAll?.('*')
          || []
        )].reduce(
          (
            count,
            node,
          ) => (
            count
            + [...node.attributes]
              .filter(
                (attribute) => (
                  /^on/i.test(
                    attribute.name,
                  )
                ),
              ).length
          ),
          0,
        ),
    };
  }
}

export default SecurityInspector;
