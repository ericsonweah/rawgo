'use strict';

import { LiveClientComponent } from '#reactive/live';

export default class PairedCounterClient extends LiveClientComponent {
  static key = 'paired-counter-client';
  static serverComponent = 'paired-counter';
  static serverActions = ['increment', 'decrement', 'reset'];
  static actions = ['incrementServer', 'decrementServer', 'resetServer'];
  static props = {
    title: { type: String, default: 'Reactive client companion' },
  };

  state(props = {}) {
    return {
      localCalls: 0,
      lastServerRevision: null,
      title: String(props.title || 'Reactive client companion'),
    };
  }

  async incrementServer() {
    await this.serverAction('increment');
    this.state.localCalls += 1;
  }

  async decrementServer() {
    await this.serverAction('decrement');
    this.state.localCalls += 1;
  }

  async resetServer() {
    await this.serverAction('reset');
    this.state.localCalls += 1;
  }

  async reconcileServer(response) {
    this.state.lastServerRevision = response?.snapshot?.rev ?? response?.data?.rev ?? null;
  }

  render() {
    const document = this.host.ownerDocument;
    const section = document.createElement('aside');
    section.className = 'border rounded p-3 mt-3 bg-body-tertiary';
    section.setAttribute('aria-label', 'Live client companion controls');

    const title = document.createElement('h4');
    title.className = 'h6';
    title.setAttribute('r-bind:text', 'title');

    const connection = document.createElement('p');
    connection.className = 'small mb-2';
    connection.append(document.createTextNode('Connection: '));
    const connectionValue = document.createElement('strong');
    connectionValue.setAttribute('r-bind:text', 'liveConnection');
    connection.appendChild(connectionValue);

    const calls = document.createElement('p');
    calls.className = 'small mb-2';
    calls.append(document.createTextNode('Local bridge calls: '));
    const callsValue = document.createElement('strong');
    callsValue.setAttribute('r-bind:text', 'localCalls');
    calls.appendChild(callsValue);

    const controls = document.createElement('div');
    controls.className = 'd-flex gap-2';
    controls.append(
      button(document, 'decrementServer', 'Server −'),
      button(document, 'incrementServer', 'Server +'),
      button(document, 'resetServer', 'Server reset'),
    );

    const pending = document.createElement('p');
    pending.className = 'text-info small mt-2 mb-0';
    pending.setAttribute('r-show', 'livePending');
    pending.textContent = 'Waiting for the signed server response…';

    const error = document.createElement('p');
    error.className = 'text-danger small mt-2 mb-0';
    error.setAttribute('role', 'alert');
    error.setAttribute('r-show', 'liveError');
    error.setAttribute('r-bind:text', 'liveError');

    section.append(title, connection, calls, controls, pending, error);
    return section;
  }
}

function button(document, action, label) {
  const element = document.createElement('button');
  element.type = 'button';
  element.className = 'btn btn-sm btn-outline-primary';
  element.textContent = label;
  element.setAttribute('r-on:click', action);
  element.setAttribute('r-bind:disabled', 'livePending');
  return element;
}
