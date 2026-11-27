// resources/assets/js/editor/RawEditorState.js

export class RawEditorState {
  constructor(document = null) {
    this.document = document;
    this.subscribers = new Set();
  }

  get() {
    return this.document;
  }

  set(document) {
    this.document = document;
    this.emit();
  }

  update(fn) {
    this.set(fn(this.document));
  }

  subscribe(fn) {
    if (typeof fn !== 'function') return () => {};
    this.subscribers.add(fn);
    fn(this.document);
    return () => this.subscribers.delete(fn);
  }

  emit() {
    for (const fn of this.subscribers) {
      try {
        fn(this.document);
      } catch (error) {
        console.error('[RawEditorState] subscriber error', error);
      }
    }
  }

  block(blockId) {
    return this.document?.blocks?.find((block) => block.id === blockId) || null;
  }

    replaceBlock(blockId, nextBlock, options = {}) {
    if (!this.document) return;

    const nextDocument = {
      ...this.document,
      blocks: this.document.blocks.map((block) => block.id === blockId ? nextBlock : block),
    };

    if (options.emit === false) {
      this.document = nextDocument;
      return;
    }

    this.set(nextDocument);
  }

  // replaceBlock(blockId, nextBlock) {
  //   if (!this.document) return;

  //   this.update((doc) => ({
  //     ...doc,
  //     blocks: doc.blocks.map((block) => block.id === blockId ? nextBlock : block),
  //   }));
  // }
}