/**
 * Copyright IBM Corp. 2015, 2026
 * SPDX-License-Identifier: BUSL-1.1
 */

import { module, test } from 'qunit';
import { setupRenderingTest } from 'ember-qunit';
import { click, fillIn, render } from '@ember/test-helpers';
import { hbs } from 'ember-cli-htmlbars';

module('Integration | Component | policy-editor', function (hooks) {
  setupRenderingTest(hooks);

  test('it renders', async function (assert) {
    assert.expect(0);
    await render(hbs`<PolicyEditor />`);
  });

  test('Only has editable name if new', async function (assert) {
    const newMockPolicy = {
      isNew: true,
      name: 'New Policy',
    };

    const oldMockPolicy = {
      isNew: false,
      name: 'Old Policy',
    };

    this.set('newMockPolicy', newMockPolicy);
    this.set('oldMockPolicy', oldMockPolicy);

    await render(hbs`<PolicyEditor @policy={{this.newMockPolicy}} />`);
    assert.dom('[data-test-policy-name-input]').exists();
    await render(hbs`<PolicyEditor @policy={{this.oldMockPolicy}} />`);
    assert.dom('[data-test-policy-name-input]').doesNotExist();
  });

  test('clearing a workload field clears and disables its dependents', async function (assert) {
    const store = this.owner.lookup('service:store');
    this.set('policy', store.createRecord('policy'));
    await render(hbs`<PolicyEditor @policy={{this.policy}} />`);
    await click('[data-test-add-job-acl]');

    const namespace = '[data-test-job-acl="Namespace"]';
    const job = '[data-test-job-acl="JobID"]';
    const group = '[data-test-job-acl="Group"]';
    const task = '[data-test-job-acl="Task"]';

    assert.dom(namespace).isRequired().isFocused();
    assert.dom(job).isDisabled();
    assert.dom(group).isDisabled();
    assert.dom(task).isDisabled();

    await fillIn(namespace, 'default');
    await fillIn(job, 'example');
    await fillIn(group, 'cache');
    await fillIn(task, 'redis');

    await fillIn(job, '');
    assert.dom(group).hasValue('').isDisabled();
    assert.dom(task).hasValue('').isDisabled();

    await fillIn(job, 'example');
    await fillIn(namespace, '');
    assert.dom(job).hasValue('').isDisabled();

    await click('[data-test-remove-job-acl]');
    assert.dom('[data-test-add-job-acl]').isFocused();
  });
});
