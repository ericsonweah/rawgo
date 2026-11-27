'use strict';

import { LiveClientComponent } from '#reactive/live';
import {
  reactiveComponents,
} from '#reactive/component';
import { WorkspaceTaskModel } from '../models/WorkspaceTaskModel.js';

export class WorkspaceCompanionClient extends LiveClientComponent {
  static key = 'workspace-companion-client';
  static serverComponent = 'examples.reactive-workspace';
  static serverActions = [
    'createTask',
    'submitTaskForm',
    'toggleTask',
    'setCategory',
    'purgeCompleted',
    'runDiagnostics',
    'streamAuditLog',
    'refreshWorkspace',
  ];
  static actions = [
    'updateSharedNote',
    'createOptimisticTask',
    'attemptOptimisticPurge',
    'triggerCompanionStream',
  ];

  state() {
    return {
      sharedNote: '',
      optimisticPreview: null,
      optimisticStatus: 'idle',
      lastError: '',
      serverRevision: 1,
      reconciliations: 0,
      transportOnline: true,
    };
  }

  async initialize(context) {
    await super.initialize(context);
    const workspaceId = String(this.host?.dataset?.workspaceId || 'ops-main').trim();
    const storeRoom = String(
      this.host?.dataset?.storeRoom || `public.examples.workspace.${workspaceId}.store`,
    ).trim();

    this.workspaceStore = this.useStore({
      sharedNote: '',
      updatedBy: '',
    });

    this.taskForm = this.useForm('taskForm', {
      rules: WorkspaceTaskModel.rules,
      labels: WorkspaceTaskModel.labels,
    });
    this.auditStream = this.useStream('auditStream');

    const liveEngine = globalThis.RawNode?.Live || null;
    if (liveEngine && typeof liveEngine.room === 'function') {
      this._liveSyncHandle = this.workspaceStore.enableLiveSync({
        live: liveEngine,
        room: storeRoom,
        allowKeys: ['sharedNote', 'updatedBy'],
      });
      this.scope.defer(() => {
        this.workspaceStore.disableLiveSync(this._liveSyncHandle);
      }, { type: 'workspace-companion-live-sync' });
    }

    const unsubStore = this.workspaceStore.subscribe('*', (evt) => {
      if (evt?.key === 'sharedNote') {
        const nextVal = String(this.workspaceStore.get('sharedNote', '') || '');
        if (this.state.sharedNote !== nextVal) {
          this.state.sharedNote = nextVal;
        }
      }
    });
    this.scope.defer(unsubStore, { type: 'workspace-companion-store-sub' });

    const snap = this.serverState?.() || {};
    if (typeof snap.workspaceRevision === 'number') {
      this.state.serverRevision = snap.workspaceRevision;
    }

    if (typeof document !== 'undefined') {
      const onConn = () => { this.state.transportOnline = true; };
      const onDisc = () => { this.state.transportOnline = false; };
      this.scope.event(document, 'raw:live:connected', onConn);
      this.scope.event(document, 'raw:connected', onConn);
      this.scope.event(document, 'raw:live:disconnected', onDisc);
      this.scope.event(document, 'raw:disconnected', onDisc);
      this.state.transportOnline = Boolean(globalThis.RawNode?.Live?.isConnected?.() ?? true);
    }
  }

  updateSharedNote(text = '') {
    const clean = String(text ?? '').slice(0, 240);
    this.state.sharedNote = clean;
    this.workspaceStore?.set('sharedNote', clean);
    return clean;
  }

  async triggerCompanionStream(topic = 'companion-check') {
    return await this.callServer('streamAuditLog', topic);
  }

  async createOptimisticTask(input = {}) {
    const title = String(input?.title || '').trim();
    const priority = String(input?.priority || 'high').trim();
    const category = String(input?.category || 'platform').trim();

    return await this.optimisticAction('createTask', [{ title, priority, category }], {
      apply: () => {
        const previous = {
          preview: this.state.optimisticPreview,
          status: this.state.optimisticStatus,
        };
        this.state.optimisticPreview = title || '(untitled)';
        this.state.optimisticStatus = 'pending';
        this.state.lastError = '';
        return previous;
      },
      commit: () => {
        this.state.optimisticPreview = null;
        this.state.optimisticStatus = 'committed';
      },
      rollback: (previous, err) => {
        this.state.optimisticPreview = previous?.preview ?? null;
        this.state.optimisticStatus = 'rolled-back';
        this.state.lastError = err?.message || 'Task creation rolled back.';
      },
    });
  }

  async attemptOptimisticPurge() {
    return await this.optimisticAction('purgeCompleted', [], {
      apply: () => {
        const previous = {
          preview: this.state.optimisticPreview,
          status: this.state.optimisticStatus,
        };
        this.state.optimisticPreview = 'Purging completed tasks...';
        this.state.optimisticStatus = 'pending-purge';
        this.state.lastError = '';
        return previous;
      },
      commit: () => {
        this.state.optimisticPreview = null;
        this.state.optimisticStatus = 'committed';
      },
      rollback: (previous, err) => {
        this.state.optimisticPreview = previous?.preview ?? null;
        this.state.optimisticStatus = 'rolled-back';
        this.state.lastError = err?.message || 'Purge denied by server policy.';
      },
    });
  }

  reconcileServer(detail) {
    const nextRev = detail?.snapshot?.data?.workspaceRevision
      ?? this.serverState?.()?.workspaceRevision
      ?? null;
    if (typeof nextRev === 'number') {
      this.state.serverRevision = nextRev;
    }
    this.state.reconciliations += 1;
  }

  render() {
    const doc = this.host?.ownerDocument || document;
    const aside = doc.createElement('aside');
    aside.className = 'rn-ws-companion';
    aside.setAttribute('data-companion-ready', 'true');
    aside.setAttribute('aria-label', 'Paired Reactive client companion');

    const header = doc.createElement('div');
    header.className = 'rn-ws-companion__head';

    const titleStrong = doc.createElement('strong');
    titleStrong.textContent = 'Paired Reactive Companion (LiveClientComponent + Store/Form/Stream Signals)';

    const connPill = doc.createElement('span');
    connPill.className = 'rn-ws-pill';
    connPill.setAttribute('data-companion-conn', '');
    this.effect(() => {
      connPill.textContent = this.state.transportOnline ? 'Online' : 'Offline';
    });

    const revPill = doc.createElement('span');
    revPill.className = 'rn-ws-pill';
    revPill.appendChild(doc.createTextNode('Server rev: '));
    const revStrong = doc.createElement('strong');
    revStrong.setAttribute('data-companion-rev', '');
    this.effect(() => {
      revStrong.textContent = String(this.state.serverRevision ?? 1);
    });
    revPill.appendChild(revStrong);

    const recPill = doc.createElement('span');
    recPill.className = 'rn-ws-pill';
    recPill.appendChild(doc.createTextNode('Reconciliations: '));
    const recStrong = doc.createElement('strong');
    recStrong.setAttribute('data-companion-reconciles', '');
    this.effect(() => {
      recStrong.textContent = String(this.state.reconciliations ?? 0);
    });
    recPill.appendChild(recStrong);

    const optPill = doc.createElement('span');
    optPill.className = 'rn-ws-pill';
    optPill.appendChild(doc.createTextNode('Optimistic: '));
    const optStrong = doc.createElement('strong');
    optStrong.setAttribute('data-companion-opt-status', '');
    this.effect(() => {
      optStrong.textContent = String(this.state.optimisticStatus || 'idle');
    });
    optPill.appendChild(optStrong);

    const formPill = doc.createElement('span');
    formPill.className = 'rn-ws-pill';
    formPill.appendChild(doc.createTextNode('Form: '));
    const formStrong = doc.createElement('strong');
    formStrong.setAttribute('data-companion-form-state', '');
    this.effect(() => {
      const valid = this.taskForm ? this.taskForm.valid() : true;
      formStrong.textContent = valid ? 'valid' : 'invalid';
    });
    formPill.appendChild(formStrong);

    const streamPill = doc.createElement('span');
    streamPill.className = 'rn-ws-pill';
    streamPill.appendChild(doc.createTextNode('Stream: '));
    const streamStrong = doc.createElement('strong');
    streamStrong.setAttribute('data-companion-stream-state', '');
    this.effect(() => {
      const s = this.auditStream;
      if (!s) {
        streamStrong.textContent = 'idle';
        return;
      }
      if (s.active()) streamStrong.textContent = `streaming (${s.items().length})`;
      else if (s.done()) streamStrong.textContent = `complete (${s.items().length})`;
      else streamStrong.textContent = 'idle';
    });
    streamPill.appendChild(streamStrong);

    header.append(titleStrong, connPill, revPill, recPill, optPill, formPill, streamPill);
    aside.appendChild(header);

    const noteRow = doc.createElement('div');
    noteRow.className = 'rn-ws-companion__row';

    const noteInputId = `rn-ws-companion-note-${this.id || 'default'}`;
    const noteLabel = doc.createElement('label');
    noteLabel.className = 'rn-ws-field rn-ws-field--grow';
    noteLabel.htmlFor = noteInputId;
    const span = doc.createElement('span');
    span.textContent = 'Cross-tab room-synced scratchpad (Store.enableLiveSync):';
    const noteInput = doc.createElement('input');
    noteInput.id = noteInputId;
    noteInput.type = 'text';
    noteInput.placeholder = 'Type shift handoff note synced across tabs...';
    noteInput.setAttribute('data-companion-note-input', '');
    noteInput.value = this.state.sharedNote || '';
    noteInput.addEventListener('input', (evt) => {
      this.updateSharedNote(evt.target.value);
    });
    this.effect(() => {
      const current = this.state.sharedNote || '';
      if (doc.activeElement !== noteInput && noteInput.value !== current) {
        noteInput.value = current;
      }
    });
    noteLabel.appendChild(span);
    noteLabel.appendChild(noteInput);
    noteRow.appendChild(noteLabel);

    const noteMirror = doc.createElement('output');
    noteMirror.setAttribute('data-companion-note-output', '');
    noteMirror.className = 'rn-ws-companion__note-mirror';
    this.effect(() => {
      noteMirror.textContent = this.state.sharedNote || '(empty)';
    });
    noteRow.appendChild(noteMirror);
    aside.appendChild(noteRow);

    const streamMirror = doc.createElement('div');
    streamMirror.className = 'rn-ws-companion__stream';
    streamMirror.setAttribute('data-companion-stream-text', '');
    this.effect(() => {
      const text = this.auditStream?.text?.() || '';
      streamMirror.textContent = text || 'Awaiting live audit stream…';
    });
    aside.appendChild(streamMirror);

    const actionsRow = doc.createElement('div');
    actionsRow.className = 'rn-ws-companion__actions';

    const quickAddBtn = doc.createElement('button');
    quickAddBtn.type = 'button';
    quickAddBtn.className = 'rn-ws-btn rn-ws-btn--primary';
    quickAddBtn.setAttribute('data-companion-optimistic-add', '');
    quickAddBtn.textContent = 'Optimistic Quick Task';
    quickAddBtn.addEventListener('click', () => {
      void this.createOptimisticTask({
        title: `Optimistic check #${Date.now() % 10000}`,
        priority: 'high',
        category: 'platform',
      }).catch(() => {});
    });

    const optPurgeBtn = doc.createElement('button');
    optPurgeBtn.type = 'button';
    optPurgeBtn.className = 'rn-ws-btn rn-ws-btn--danger';
    optPurgeBtn.setAttribute('data-companion-optimistic-purge', '');
    optPurgeBtn.textContent = 'Optimistic Purge Completed';
    optPurgeBtn.addEventListener('click', () => {
      void this.attemptOptimisticPurge().catch(() => {});
    });

    const previewOut = doc.createElement('span');
    previewOut.setAttribute('data-companion-preview', '');
    this.effect(() => {
      previewOut.textContent = this.state.optimisticPreview || '';
    });

    const errOut = doc.createElement('span');
    errOut.className = 'rn-ws-companion__error';
    errOut.setAttribute('role', 'alert');
    errOut.setAttribute('data-companion-error', '');
    this.effect(() => {
      errOut.textContent = this.state.lastError || '';
    });

    actionsRow.appendChild(quickAddBtn);
    actionsRow.appendChild(optPurgeBtn);
    actionsRow.appendChild(previewOut);
    actionsRow.appendChild(errOut);
    aside.appendChild(actionsRow);

    return aside;
  }
}

export function registerWorkspaceCompanion(registry = reactiveComponents) {
  registry.register('workspace-companion-client', WorkspaceCompanionClient, {
    duplicate: 'ignore',
  });
  return WorkspaceCompanionClient;
}

if (typeof document !== 'undefined') {
  registerWorkspaceCompanion();
}

export default WorkspaceCompanionClient;
