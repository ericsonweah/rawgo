'use strict';

import { Model } from '#reactive/mvc';

export class WorkspaceTaskModel extends Model {
  static primaryKey = 'id';

  static defaults = {
    title: '',
    priority: 'normal',
    category: 'ops',
    assignee: 'Operator',
  };

  static labels = {
    title: 'Task title',
    priority: 'Priority',
    category: 'Category',
    assignee: 'Assignee',
  };

  static rules = {
    title: ['required', 'min:3', 'max:120'],
    priority: ['required', 'in:low,normal,high,critical'],
    category: ['required', 'in:ops,security,platform,docs'],
  };
}

export default WorkspaceTaskModel;
