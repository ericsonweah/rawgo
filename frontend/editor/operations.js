// resources/assets/js/editor/operations.js

let seq = 0;

export function createClientId(prefix = 'op') {
  seq = (seq + 1) >>> 0;
  return `${prefix}_${Date.now().toString(36)}_${seq.toString(36)}_${Math.floor(Math.random() * 0xfffff).toString(36)}`;
}

export function updateBlockOperation(document, blockId, patch) {
  return {
    id: createClientId('op'),
    type: 'update_block',
    documentId: document.id,
    blockId,
    baseVersion: document.version,
    patch,
    timestamp: Date.now(),
  };
}

export function insertBlockOperation(document, index, block) {
  return {
    id: createClientId('op'),
    type: 'insert_block',
    documentId: document.id,
    baseVersion: document.version,
    index,
    block,
    timestamp: Date.now(),
  };
}

export function removeBlockOperation(document, blockId) {
  return {
    id: createClientId('op'),
    type: 'remove_block',
    documentId: document.id,
    blockId,
    baseVersion: document.version,
    timestamp: Date.now(),
  };
}

export function moveBlockOperation(document, blockId, toIndex) {
  return {
    id: createClientId('op'),
    type: 'move_block',
    documentId: document.id,
    blockId,
    toIndex,
    baseVersion: document.version,
    timestamp: Date.now(),
  };
}

export function applyClientOperation(document, operation, version = null) {
  if (!document || !operation) return document;

  const op = operation;

  const next = {
    ...document,
    blocks: Array.isArray(document.blocks) ? [...document.blocks] : [],
    meta: document.meta && typeof document.meta === 'object' ? { ...document.meta } : {},
  };

  const findIndex = (blockId) => {
    const id = String(blockId || '');
    return next.blocks.findIndex((block) => String(block.id) === id);
  };

  if (op.type === 'replace_document' && op.document) {
    return {
      ...op.document,
      id: document.id,
      version: version ?? ((Number(document.version) || 0) + 1),
      updatedAt: new Date().toISOString(),
    };
  }

  if (op.type === 'insert_block' && op.block) {
    const index = Number.isFinite(Number(op.index))
      ? Math.max(0, Math.min(next.blocks.length, Math.trunc(Number(op.index))))
      : next.blocks.length;

    next.blocks.splice(index, 0, op.block);
  }

  if (op.type === 'update_block' && op.blockId) {
    const index = findIndex(op.blockId);

    if (index !== -1) {
      const current = next.blocks[index];
      const patch = op.patch && typeof op.patch === 'object' ? op.patch : {};

      next.blocks[index] = {
        ...current,
        ...patch,
        id: current.id,
        type: patch.type || current.type,
      };
    }
  }

  if (op.type === 'remove_block' && op.blockId) {
    const index = findIndex(op.blockId);
    if (index !== -1) next.blocks.splice(index, 1);
  }

  if (op.type === 'move_block' && op.blockId) {
    const from = findIndex(op.blockId);

    if (from !== -1) {
      const [block] = next.blocks.splice(from, 1);
      const to = Number.isFinite(Number(op.toIndex))
        ? Math.max(0, Math.min(next.blocks.length, Math.trunc(Number(op.toIndex))))
        : next.blocks.length;

      next.blocks.splice(to, 0, block);
    }
  }

  if (op.type === 'set_meta' && op.meta && typeof op.meta === 'object') {
    next.meta = {
      ...next.meta,
      ...op.meta,
    };
  }

  if (!next.blocks.length) {
    next.blocks.push({
      id: createClientId('blk'),
      type: 'paragraph',
      children: [{ text: '' }],
    });
  }

  next.version = version ?? ((Number(document.version) || 0) + 1);
  next.updatedAt = new Date().toISOString();

  return next;
}