'use strict';
export default Object.freeze({
  id: 'collaborative-document', version: 1, mode: 'collaborative', documentSchemaVersion: 1,
  blocks: [{"type": "paragraph"}, {"type": "heading"}, {"type": "quote"}, {"type": "code"}, {"type": "image"}],
  marks: [{"type": "bold"}, {"type": "italic"}, {"type": "code"}, {"type": "link"}],
  toolbar: ['history.undo','history.redo','mark.bold','mark.italic','block.link','studio.insert'],
  panels: ['outline','block','definition','comments','history','workflow','presence','preview'],
});
