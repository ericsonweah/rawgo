'use strict';

export class MarkdownInspector {
  inspect(source = '') {
    const text =
      String(source);

    return {
      frontMatter:
        text.startsWith('---\n'),
      fences:
        Math.floor(
          (
            text.match(/^```/gm)
            || []
          ).length / 2,
        ),
      headings:
        [...text.matchAll(
          /^(#{1,6})\s+(.+)$/gm,
        )].map(
          (match) => ({
            depth:
              match[1].length,
            title:
              match[2].trim(),
          }),
        ),
    };
  }
}

export default MarkdownInspector;
