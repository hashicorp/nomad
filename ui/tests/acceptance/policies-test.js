/**
 * Copyright IBM Corp. 2015, 2026
 * SPDX-License-Identifier: BUSL-1.1
 */

import { module, test } from 'qunit';
import { a11yAudit } from 'ember-a11y-testing/test-support';
import {
  visit,
  currentURL,
  click,
  typeIn,
  fillIn,
  findAll,
  find,
} from '@ember/test-helpers';
import { setupApplicationTest } from 'ember-qunit';
import { allScenarios } from '../../mirage/scenarios/default';
import { setupMirage } from 'ember-cli-mirage/test-support';
import { Response } from 'miragejs';
import faker from 'nomad-ui/mirage/faker';
import setupAuthenticatedAcceptance from 'nomad-ui/tests/helpers/setup-authenticated-acceptance';

module('Acceptance | policies', function (hooks) {
  setupApplicationTest(hooks);
  setupMirage(hooks);

  hooks.beforeEach(function () {
    faker.seed(1);
  });

  test('it passes an accessibility audit', async function (assert) {
    allScenarios.policiesTestCluster(this.server);
    window.localStorage.nomadTokenSecret = this.server.db.tokens[0].secretId;
    await visit('/administration/policies');
    await a11yAudit({
      include: [['#ember-testing-container']],
      exclude: [['[disabled]']],
    });
    assert.ok(true, 'no a11y errors found');
    window.localStorage.nomadTokenSecret = null;
  });

  test('administration.policies.new passes an accessibility audit', async function (assert) {
    allScenarios.policiesTestCluster(this.server);
    window.localStorage.nomadTokenSecret = this.server.db.tokens[0].secretId;
    await visit('/administration/policies/new');
    await click('[data-test-add-job-acl]');
    await a11yAudit({
      include: [['#ember-testing-container']],
      exclude: [['[disabled]']],
    });
    assert.ok(true, 'no a11y errors found');
    window.localStorage.nomadTokenSecret = null;
  });

  test('administration.policies.policy passes an accessibility audit', async function (assert) {
    allScenarios.policiesTestCluster(this.server);
    window.localStorage.nomadTokenSecret = this.server.db.tokens[0].secretId;
    const policy = this.server.db.policies[0];
    await visit(`/administration/policies/${policy.name}`);
    await a11yAudit({
      include: [['#ember-testing-container']],
      exclude: [['[disabled]']],
    });
    assert.ok(true, 'no a11y errors found');
    window.localStorage.nomadTokenSecret = null;
  });

  test('Policies index route looks good', async function (assert) {
    allScenarios.policiesTestCluster(this.server);
    window.localStorage.nomadTokenSecret = this.server.db.tokens[0].secretId;
    await visit('/administration/policies');
    assert.dom('[data-test-gutter-link="administration"]').exists();
    assert.deepEqual(currentURL(), '/administration/policies');
    assert
      .dom('[data-test-policy-row]')
      .exists({ count: this.server.db.policies.length });
    // Reset Token
    window.localStorage.nomadTokenSecret = null;
  });

  test('Prevents policies access if you lack a management token', async function (assert) {
    allScenarios.policiesTestCluster(this.server);
    window.localStorage.nomadTokenSecret = this.server.db.tokens[1].secretId;
    await visit('/administration/policies');
    assert.deepEqual(currentURL(), '/jobs');
    assert.dom('[data-test-gutter-link="administration"]').doesNotExist();
    // Reset Token
    window.localStorage.nomadTokenSecret = null;
  });

  test('Modifying an existing policy', async function (assert) {
    allScenarios.policiesTestCluster(this.server);
    window.localStorage.nomadTokenSecret = this.server.db.tokens[0].secretId;
    await visit('/administration/policies');
    await click('[data-test-policy-row]:first-child a');
    // Table sorts by name by default
    let firstPolicy = this.server.db.policies.sort((a, b) => {
      return a.name.localeCompare(b.name);
    })[0];
    assert.deepEqual(
      currentURL(),
      `/administration/policies/${firstPolicy.name}`,
    );
    assert.dom('[data-test-policy-editor]').exists();
    assert.dom('[data-test-title]').includesText(firstPolicy.name);
    await click('button[data-test-save-policy]');
    assert.dom('.flash-message.alert-success').exists();
    assert.deepEqual(
      currentURL(),
      `/administration/policies/${firstPolicy.name}`,
      'remain on page after save',
    );
    // Reset Token
    window.localStorage.nomadTokenSecret = null;
  });

  module('Workload identity associations', function (hooks) {
    setupAuthenticatedAcceptance(hooks);

    hooks.afterEach(function () {
      window.localStorage.removeItem('nomadTokenSecret');
    });

    const jobACL = {
      Namespace: 'default',
      JobID: 'example',
      Group: 'cache',
      Task: 'redis',
    };

    test('creates a task policy and expands it to the whole job', async function (assert) {
      await visit('/administration/policies/new');
      await fillIn('[data-test-policy-name-input]', 'cache-reader');
      await click('[data-test-add-job-acl]');
      await fillIn('[data-test-job-acl="Namespace"]', jobACL.Namespace);
      await fillIn('[data-test-job-acl="JobID"]', jobACL.JobID);
      await fillIn('[data-test-job-acl="Group"]', jobACL.Group);
      await fillIn('[data-test-job-acl="Task"]', jobACL.Task);
      await click('[data-test-save-policy]');

      assert.strictEqual(currentURL(), '/administration/policies/cache-reader');
      const policy = this.server.schema.policies.find('cache-reader');
      assert.deepEqual(policy.jobACL, jobACL);

      await fillIn('[data-test-job-acl="Group"]', '');
      assert.dom('[data-test-job-acl="Task"]').hasValue('').isDisabled();
      await click('[data-test-save-policy]');
      assert.deepEqual(policy.reload().jobACL, {
        ...jobACL,
        Group: '',
        Task: '',
      });
    });

    test('discards unsaved association edits when switching policies', async function (assert) {
      const policy = this.server.create('policy', { jobACL });
      const other = this.server.create('policy', {
        jobACL: { Namespace: 'production', JobID: 'web', Group: '', Task: '' },
      });

      await visit(`/administration/policies/${policy.name}`);
      await fillIn('[data-test-job-acl="JobID"]', '');
      await visit(`/administration/policies/${other.name}`);
      assert.dom('[data-test-job-acl="JobID"]').hasValue('web');

      await visit(`/administration/policies/${policy.name}`);
      assert.dom('[data-test-job-acl="Namespace"]').hasValue(jobACL.Namespace);
      assert.dom('[data-test-job-acl="JobID"]').hasValue(jobACL.JobID);
      assert.dom('[data-test-job-acl="Group"]').hasValue(jobACL.Group);
      assert.dom('[data-test-job-acl="Task"]').hasValue(jobACL.Task);

      await fillIn('[data-test-policy-description]', 'Read cache entries');
      await click('[data-test-save-policy]');
      policy.reload();
      assert.strictEqual(policy.description, 'Read cache entries');
      assert.deepEqual(policy.jobACL, jobACL);
    });

    test('adds and removes a namespace-wide association', async function (assert) {
      const policy = this.server.create('policy', {
        jobACL: { Namespace: '', JobID: '', Group: '', Task: '' },
      });
      await visit(`/administration/policies/${policy.name}`);
      assert.dom('[data-test-job-acl]').doesNotExist();

      await click('[data-test-add-job-acl]');
      await fillIn('[data-test-job-acl="Namespace"]', 'default');
      await click('[data-test-save-policy]');
      assert.deepEqual(policy.reload().jobACL, {
        Namespace: 'default',
        JobID: '',
        Group: '',
        Task: '',
      });

      await click('[data-test-remove-job-acl]');
      await click('[data-test-save-policy]');
      assert.strictEqual(policy.reload().jobACL, null);
      await visit('/administration/policies');
      await visit(`/administration/policies/${policy.name}`);
      assert.dom('[data-test-add-job-acl]').exists();
    });

    test('keeps a rejected edit in the form only until the user leaves', async function (assert) {
      const policy = this.server.create('policy', { jobACL });
      this.server.put(
        '/acl/policy/:id',
        () => new Response(400, {}, 'Invalid policy'),
      );

      await visit(`/administration/policies/${policy.name}`);
      await click('[data-test-remove-job-acl]');
      await click('[data-test-save-policy]');
      assert.dom('.flash-message.alert-critical').exists();
      assert.dom('[data-test-add-job-acl]').exists();

      await visit('/administration/policies');
      await visit(`/administration/policies/${policy.name}`);
      assert.dom('[data-test-job-acl="Task"]').hasValue(jobACL.Task);
    });

    test('requires a namespace before saving an association', async function (assert) {
      const policy = this.server.create('policy', { jobACL });
      await visit(`/administration/policies/${policy.name}`);
      await fillIn('[data-test-job-acl="Namespace"]', '   ');
      assert.dom('[data-test-job-acl="JobID"]').isDisabled();
      await click('[data-test-save-policy]');

      assert.dom('[data-test-job-acl="Namespace"]:invalid').isFocused();
      assert.deepEqual(policy.reload().jobACL, jobACL);
    });
  });

  test('Creating a test token', async function (assert) {
    allScenarios.policiesTestCluster(this.server);
    window.localStorage.nomadTokenSecret = this.server.db.tokens[0].secretId;
    await visit('/administration/policies');
    await click('[data-test-policy-name="Variable-Maker"]');
    assert.deepEqual(currentURL(), '/administration/policies/Variable-Maker');
    await click('[data-test-create-test-token]');
    assert.dom('.flash-message.alert-success').exists();
    assert
      .dom('[data-test-token-name="Example Token for Variable-Maker"]')
      .exists('Test token is created and visible');
    const newTokenRow = [
      ...findAll('[data-test-token-name="Example Token for Variable-Maker"]'),
    ][0].parentElement;
    const newTokenDeleteButton = newTokenRow.querySelector(
      '[data-test-delete-token-button]',
    );
    await click(newTokenDeleteButton);
    assert
      .dom('[data-test-token-name="Example Token for Variable-Maker"]')
      .doesNotExist('Token is deleted');
    // Reset Token
    window.localStorage.nomadTokenSecret = null;
  });

  test('Creating a new policy', async function (assert) {
    allScenarios.policiesTestCluster(this.server);
    window.localStorage.nomadTokenSecret = this.server.db.tokens[0].secretId;
    await visit('/administration/policies');
    await click('[data-test-create-policy]');
    assert.deepEqual(currentURL(), '/administration/policies/new');
    await typeIn('[data-test-policy-name-input]', 'My Fun Policy');
    await click('button[data-test-save-policy]');
    assert
      .dom('.flash-message.alert-critical')
      .exists('Doesnt let you save a bad name');
    assert.deepEqual(currentURL(), '/administration/policies/new');
    document.querySelector('[data-test-policy-name-input]').value = ''; // clear
    await typeIn('[data-test-policy-name-input]', 'My-Fun-Policy');
    await click('button[data-test-save-policy]');
    assert.dom('.flash-message.alert-success').exists();
    assert.deepEqual(
      currentURL(),
      '/administration/policies/My-Fun-Policy',
      'redirected to the now-created policy',
    );
    await visit('/administration/policies');
    const newPolicy = [...findAll('[data-test-policy-name]')].filter((a) =>
      a.textContent.includes('My-Fun-Policy'),
    )[0];
    assert.ok(newPolicy, 'Policy is in the list');
    await click(newPolicy);
    assert.deepEqual(currentURL(), '/administration/policies/My-Fun-Policy');
    // Reset Token
    window.localStorage.nomadTokenSecret = null;
  });

  test('Deleting a policy', async function (assert) {
    allScenarios.policiesTestCluster(this.server);
    window.localStorage.nomadTokenSecret = this.server.db.tokens[0].secretId;
    await visit('/administration/policies');
    let firstPolicy = this.server.db.policies.sort((a, b) => {
      return a.name.localeCompare(b.name);
    })[0];

    const firstPolicyName = firstPolicy.name;
    const firstPolicyLink = [...findAll('[data-test-policy-name]')].filter(
      (row) => row.textContent.includes(firstPolicyName),
    )[0];
    await click(firstPolicyLink);
    assert.deepEqual(
      currentURL(),
      `/administration/policies/${firstPolicyName}`,
    );

    const deleteButton = find('[data-test-delete-policy] button');
    assert.dom(deleteButton).exists('delete button is present');
    await click(deleteButton);
    assert
      .dom('[data-test-confirmation-message]')
      .exists('confirmation message is present');
    await click(find('[data-test-confirm-button]'));

    assert.dom('.flash-message.alert-success').exists();
    assert.deepEqual(currentURL(), '/administration/policies');
    assert.dom(`[data-test-policy-name="${firstPolicyName}"]`).doesNotExist();
    // Reset Token
    window.localStorage.nomadTokenSecret = null;
  });

  test('Policies Index', async function (assert) {
    allScenarios.policiesTestCluster(this.server);
    window.localStorage.nomadTokenSecret = this.server.db.tokens[0].secretId;
    await visit('/administration/policies');
    // Table contains every policy in db
    assert
      .dom('[data-test-policy-row]')
      .exists({ count: this.server.db.policies.length });

    assert.dom('[data-test-empty-policies-list-headline]').doesNotExist();

    // Deleting all policies results in a message
    const policyRows = findAll('[data-test-policy-row]');
    for (const row of policyRows) {
      const deleteButton = row.querySelector('[data-test-delete-policy]');
      await click(deleteButton);
    }
    assert.dom('[data-test-empty-policies-list-headline]').exists();
    // Reset Token
    window.localStorage.nomadTokenSecret = null;
  });
});
